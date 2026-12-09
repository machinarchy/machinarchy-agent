// Package rootexec is the root executor service (ADR-0007): systemd starts one
// process per connection on the executor socket, which checks one signed
// request against root-owned files and runs it. It takes no key, allow list,
// path or environment from the caller.
package rootexec

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"runtime"
	"syscall"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/capabilities"
	"github.com/machinarchy/machinarchy-agent/internal/ephemeral"
	"github.com/machinarchy/machinarchy-agent/internal/providers"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// Fixed locations of the service (machinarchy ADR-075 §4.1).
const (
	ConfigDir  = "/etc/machinarchy/executor"
	StateDir   = "/var/lib/machinarchy-executor"
	BinaryPath = "/usr/local/libexec/machinarchy/executor"
	// Group is the group whose members may use the socket.
	Group = "machinarchy-exec"
)

const (
	readTimeout  = 30 * time.Second
	writeTimeout = 30 * time.Second
	// uploadTimeout bounds receiving the build of executor.upgrade.
	uploadTimeout = 2 * time.Minute
)

// Service handles one connection.
type Service struct {
	version string
	stop    <-chan struct{}

	// Fixed in production; tests replace them.
	configDir, stateDir, binary string
	owner                       uint32
	allowPeer                   func(*net.UnixConn) bool
	now                         func() time.Time
	readTimeout                 time.Duration
	killGrace, keepAlive        time.Duration
	types                       providers.Types
}

// New returns the service with its fixed locations. stop is closed when the
// process is asked to end.
func New(version string, stop <-chan struct{}) *Service {
	if version == "" {
		version = "unknown"
	}
	return &Service{
		version: version, stop: stop,
		configDir: ConfigDir, stateDir: StateDir, binary: BinaryPath, owner: 0,
		allowPeer: groupPeer, now: time.Now, readTimeout: readTimeout,
		types: providers.NewTypes(),
	}
}

// programEnv is the whole environment of a program, PATH aside. It is fixed:
// systemd adds variables to a socket-activated service, some describing the
// connection in some versions, and none of them belongs to a root program.
func programEnv() []string {
	return []string{"HOME=/root", "USER=root", "LOGNAME=root", "LANG=C.UTF-8"}
}

// request is a verified envelope of either kind.
type request struct {
	commandID, hostID, operationID string
	task                           string
	input                          json.RawMessage
	timeout                        time.Duration
	issued, expires                time.Time
	// ledgerUntil ends the replay-ledger entry; zero means expires. A catalog
	// run is recorded for its slot only (ADR-0015 D5).
	ledgerUntil time.Time
	catalog     bool
}

// Serve reads one request from conn, acts on it and writes one reply. It does
// not close conn.
func (s *Service) Serve(conn *net.UnixConn) error {
	syscall.Umask(0o077)
	if err := conn.SetReadDeadline(time.Now().Add(s.readTimeout)); err != nil {
		return err
	}
	reader := bufio.NewReader(conn)
	reply := s.handle(conn, reader)
	framed, err := agentv1.EncodeExecReply(reply)
	if err != nil {
		return err
	}
	if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	_, err = conn.Write(framed)
	// Unread input would reset the connection under a caller still writing.
	if conn.SetReadDeadline(time.Now().Add(s.readTimeout)) == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(reader, agentv1.MaxExecutorBytes+agentv1.MaxCommandMessageBytes)) //nolint:errcheck // best effort drain
	}
	return err
}

func (s *Service) handle(conn *net.UnixConn, reader *bufio.Reader) *agentv1.ExecReply {
	if !s.allowPeer(conn) {
		return s.refusal("", agentv1.CodePrivilegedExecutorDenied, "this user may not use the root executor service")
	}
	envelope, err := readLine(reader)
	if err != nil {
		return s.refusal("", agentv1.RefusalInvalidRequest, "the request could not be read within its size and time limits")
	}
	task, refused := s.verify(envelope)
	if refused != nil {
		return refused
	}
	input, refused := s.checkInput(task)
	if refused != nil {
		return refused
	}
	if len(input.config.Secrets) > 0 {
		input.secrets = readSecrets(reader, input.config.Secrets)
	}
	ledger, err := ephemeral.OpenLedger(s.stateDir)
	if err != nil {
		return s.refusal(task.commandID, agentv1.RefusalUnavailable, "the state directory is not usable")
	}
	until := task.expires
	if !task.ledgerUntil.IsZero() {
		until = task.ledgerUntil
	}
	switch err := ledger.Record(task.commandID, until, s.now()); {
	case err == nil:
	case errors.Is(err, fs.ErrExist):
		return s.refusal(task.commandID, agentv1.RefusalReplayed, "command ID was already used")
	case errors.Is(err, ephemeral.ErrLedgerFull):
		return s.refusal(task.commandID, agentv1.RefusalBusy, "the replay ledger is full")
	default:
		return s.refusal(task.commandID, agentv1.RefusalUnavailable, "the replay ledger could not be written")
	}
	allowed, scope, grants := s.taskAllowed(task.task)
	if !allowed {
		return s.refusal(task.commandID, agentv1.CodeTaskNotAllowed, "the allow list of this host does not name the task")
	}
	reply := s.reply(task.commandID)
	switch task.task {
	case agentv1.TaskExecRun:
		// The connection is read no more; a failed keep-alive write ends the run.
		if err := conn.SetWriteDeadline(time.Time{}); err != nil {
			return s.refusal(task.commandID, agentv1.RefusalUnavailable, "the connection is not usable")
		}
		ephemeral.RunAttached(ephemeral.Attached{
			Argv: input.argv, Env: programEnv(), Dir: "/", Timeout: task.timeout,
			KillGrace: s.killGrace, KeepAlive: s.keepAlive, Stop: s.stop, Session: conn,
		}, reply)
	case agentv1.CapabilitySystemFacts:
		s.facts(task, reply)
	case agentv1.TaskExecutorProbe:
		output, err := s.probe(task.commandID)
		finish(reply, output, err, "executor.probe failed")
	case agentv1.TaskExecutorUpgrade:
		if err := conn.SetReadDeadline(time.Now().Add(min(task.timeout, uploadTimeout))); err != nil {
			return s.refusal(task.commandID, agentv1.RefusalUnavailable, "the connection is not usable")
		}
		output, err := s.upgrade(input.upgrade, reader)
		if errors.Is(err, errBuildMismatch) {
			return s.refusal(task.commandID, agentv1.RefusalInvalidRequest, "the build sent is not the one the task names")
		}
		finish(reply, output, err, "executor.upgrade failed")
	case agentv1.TaskConfigObserve, agentv1.TaskConfigApply:
		s.configure(conn, task, input.config, input.secrets, scope, grants, reply)
	}
	ledger.LogTask(s.now(), task.task, task.operationID, *reply.ExitCode, reply.TimedOut, reply.Cancelled)
	return reply
}

// readLine reads the envelope: one line of at most MaxCommandMessageBytes.
func readLine(reader *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		line = append(line, part...)
		switch {
		case len(line) > agentv1.MaxCommandMessageBytes:
			return nil, errors.New("request is too large")
		case err == nil:
			return line[:len(line)-1], nil
		case !errors.Is(err, bufio.ErrBufferFull):
			return nil, err
		}
	}
}

// readSecrets reads the line of values that follows a task with bindings. A
// missing, oversized or invalid line delivers nothing, and a value that does not
// match its binding is dropped: the items that need it then fail.
func readSecrets(reader *bufio.Reader, bindings []configv1.SecretBinding) map[configv1.SecretRef][]byte {
	line, err := readLine(reader)
	if err != nil {
		return nil
	}
	values, err := configv1.DecodeSecretValues(line)
	if err != nil {
		slog.Warn("the secret values are not usable")
		return nil
	}
	return configv1.MatchSecrets(bindings, values)
}

// verify checks signature, privilege mark, target and validity window, in that
// order.
func (s *Service) verify(envelope []byte) (request, *agentv1.ExecReply) {
	var out request
	refuse := func(code, message string) (request, *agentv1.ExecReply) {
		return request{}, s.refusal(out.commandID, code, message)
	}
	keys, err := s.trustedKeys()
	if err != nil {
		slog.Error("trusted keys are not usable", "error", err)
		return refuse(agentv1.RefusalUnavailable, "the trusted keys of this host are not usable")
	}
	// The kind only selects the body type: it is part of the signed input.
	var header agentv1.Envelope
	if err := agentv1.DecodeStrict(envelope, &header); err != nil {
		return refuse(agentv1.RefusalInvalidRequest, "the request is not an envelope")
	}
	var command agentv1.Command
	var execution agentv1.ExecRequest
	var catalog agentv1.Catalog
	switch header.Kind {
	case agentv1.KindCatalog:
		err = agentv1.OpenAny(keys, header.Kind, envelope, agentv1.MaxCommandMessageBytes, &catalog)
	case agentv1.KindCommand:
		err = agentv1.OpenAny(keys, header.Kind, envelope, agentv1.MaxCommandMessageBytes, &command)
	case agentv1.KindExecRequest:
		err = agentv1.OpenAny(keys, header.Kind, envelope, agentv1.MaxCommandMessageBytes, &execution)
	default:
		return refuse(agentv1.RefusalInvalidRequest, "this kind of message is not accepted")
	}
	switch {
	case errors.Is(err, agentv1.ErrUnsupportedVersion):
		return refuse(agentv1.RefusalUnsupportedVersion, "this executor speaks another protocol version")
	case errors.Is(err, agentv1.ErrInvalidSignature):
		return refuse(agentv1.RefusalBadSignature, "signature does not verify")
	case err != nil:
		return refuse(agentv1.RefusalInvalidRequest, "the request is not valid")
	}
	var privileged bool
	switch header.Kind {
	case agentv1.KindCatalog:
		// A catalog is applied under its own signature and expiry, never a
		// command's (ADR-0015). One run per slot, whoever asks.
		commandID, slotEnd := catalog.RunSlot(s.now())
		out = request{commandID: commandID, hostID: catalog.HostID, operationID: commandID,
			task: agentv1.TaskConfigApply, input: catalog.Input, timeout: time.Duration(catalog.TimeoutMillis) * time.Millisecond,
			issued: catalog.IssuedAt, expires: catalog.ExpiresAt, ledgerUntil: slotEnd, catalog: true}
		privileged = true
	case agentv1.KindCommand:
		out = request{commandID: command.CommandID, hostID: command.HostID, operationID: command.OperationID,
			task: command.Capability, input: command.Input, timeout: time.Duration(command.TimeoutMillis) * time.Millisecond,
			issued: command.IssuedAt, expires: command.ExpiresAt}
		privileged = command.Privileged && command.Type == agentv1.CommandOperationRequest
	default:
		out = request{commandID: execution.CommandID, hostID: execution.HostID, operationID: execution.OperationID,
			issued: execution.IssuedAt, expires: execution.ExpiresAt}
		if launch := execution.Launch; launch != nil && !launch.Detach {
			out.task, out.input, out.timeout = launch.Task, launch.Input, time.Duration(launch.TimeoutSeconds)*time.Second
			privileged = execution.Privileged
		}
	}
	// A signature issued for an unprivileged run is never used as root.
	if !privileged {
		return refuse(agentv1.RefusalInvalidRequest, "only a privileged, attached launch is accepted")
	}
	host, err := s.hostID()
	if err != nil {
		slog.Error("host ID is not usable", "error", err)
		return refuse(agentv1.RefusalUnavailable, "the host ID of this host is not usable")
	}
	now := s.now()
	switch {
	case out.hostID != host:
		return refuse(agentv1.RefusalWrongTarget, "request is addressed to another host")
	case out.issued.After(now.Add(agentv1.MaxClockSkew)):
		return refuse(agentv1.RefusalClockSkew, "request is issued in the future: check this host's clock")
	case !out.expires.After(now):
		return refuse(agentv1.RefusalExpired, "request has expired")
	}
	// exec.run comes from ephemeral mode only (ADR-0007 D1).
	switch out.task {
	case agentv1.CapabilitySystemFacts, agentv1.TaskExecutorProbe, agentv1.TaskExecutorUpgrade,
		agentv1.TaskConfigObserve, agentv1.TaskConfigApply:
	case agentv1.TaskExecRun:
		if header.Kind != agentv1.KindExecRequest {
			return refuse(agentv1.RefusalUnknownTask, "exec.run is not offered to the resident agent")
		}
	default:
		return refuse(agentv1.RefusalUnknownTask, "the root executor does not offer this task")
	}
	return out, nil
}

// taskInput is the decoded input of the tasks that have one.
type taskInput struct {
	argv    []string
	upgrade agentv1.ExecutorUpgradeInput
	config  configv1.TaskInput
	// secrets are the delivered values that match the signed task. They are
	// held in memory only.
	secrets map[configv1.SecretRef][]byte
}

func (s *Service) checkInput(task request) (taskInput, *agentv1.ExecReply) {
	var input taskInput
	var valid bool
	switch task.task {
	case agentv1.TaskExecRun:
		var run agentv1.ExecRunInput
		valid = agentv1.DecodeStrict(task.input, &run) == nil && run.Validate() == nil
		input.argv = run.Argv
	case agentv1.TaskExecutorUpgrade:
		valid = agentv1.DecodeStrict(task.input, &input.upgrade) == nil && input.upgrade.Validate() == nil
	case agentv1.TaskConfigObserve, agentv1.TaskConfigApply:
		var err error
		if task.catalog {
			// No fingerprints, and no secret bindings: values are not cached.
			input.config, err = configv1.DecodeCatalogInput(task.input)
			valid = err == nil && len(input.config.Secrets) == 0
		} else {
			input.config, err = configv1.DecodeTaskInput(task.input, task.task == agentv1.TaskConfigApply)
			valid = err == nil
		}
	default:
		var fields map[string]json.RawMessage
		valid = agentv1.DecodeStrict(task.input, &fields) == nil && fields != nil && len(fields) == 0
	}
	if !valid {
		return taskInput{}, s.refusal(task.commandID, agentv1.RefusalInvalidRequest, "the task input is invalid")
	}
	return input, nil
}

func (s *Service) facts(task request, reply *agentv1.ExecReply) {
	capability, _ := capabilities.NewEphemeral(s.version, slog.New(slog.DiscardHandler)).Lookup(agentv1.CapabilitySystemFacts)
	ctx, cancel := context.WithTimeout(context.Background(), task.timeout)
	defer cancel()
	go func() {
		select {
		case <-s.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	output, err := capability.Execute(ctx, task.input)
	finish(reply, output, err, "system.facts failed")
	if err != nil {
		reply.TimedOut = errors.Is(ctx.Err(), context.DeadlineExceeded)
		reply.Cancelled = errors.Is(ctx.Err(), context.Canceled)
	}
}

// finish puts the end of a built-in task in reply. The error goes to the
// journal only.
func finish(reply *agentv1.ExecReply, output json.RawMessage, err error, message string) {
	reply.State, reply.ExitCode = agentv1.ExecStateExited, new(int)
	if err != nil {
		slog.Error(message, "error", err)
		*reply.ExitCode = 1
		reply.Stderr = &agentv1.ExecStream{Size: int64(len(message)), Data: []byte(message)}
		return
	}
	reply.Output = output
}

func (s *Service) reply(commandID string) *agentv1.ExecReply {
	return &agentv1.ExecReply{ProtocolVersion: agentv1.ProtocolVersion, ExecutorVersion: s.version, CommandID: commandID}
}

func (s *Service) refusal(commandID, code, message string) *agentv1.ExecReply {
	reply := s.reply(commandID)
	reply.Refusal = &agentv1.ExecRefusal{Code: code, Message: message}
	return reply
}

// Supported reports whether this platform can run the service.
func Supported() bool {
	return runtime.GOOS == "linux" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64")
}

// Package ephemeral is the one-request executor behind
// `machinarchy-agent exec --stdio` (ADR-0006). It needs no enrolment,
// configuration file or broker, and opens no listener. It is the only place
// that can run exec.run (the root executor service of ADR-0007 reuses it
// through Ledger and RunAttached); the resident agent does not import it.
// Privileged requests are forwarded to that service and never run here.
package ephemeral

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/capabilities"
	"github.com/machinarchy/machinarchy-agent/internal/forward"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// Exit codes of the executor process.
const (
	ExitReplied = 0 // a reply, also a refusal, was written
	ExitNoReply = 1
	ExitUsage   = 2
)

const (
	readTimeout   = time.Minute
	killGrace     = 10 * time.Second
	keepAliveStep = 2 * time.Second
)

// Options are the caller's arguments and streams.
type Options struct {
	// HostID is the host the request must be addressed to.
	HostID string
	// StateRoot is "" for ~/.local/state/machinarchy.
	StateRoot string
	Version   string
	Stdin     io.Reader
	Stdout    io.Writer
	// Stop is closed when the session is ending (HUP, TERM or INT).
	Stop <-chan struct{}
}

type executor struct {
	Options
	registry  *capabilities.Registry
	now       func() time.Time
	supported bool
	killGrace time.Duration
	keepAlive time.Duration
	// privileged reaches the root executor service.
	privileged forward.Client
	// selfPath and selectSupervisor serve detached runs.
	selfPath         func() (string, error)
	selectSupervisor func() string
}

func newExecutor(options Options) *executor {
	if options.Version == "" {
		options.Version = "unknown"
	}
	return &executor{
		Options: options,
		// Custom fact files left out are not reported: stderr is not a log.
		registry:         capabilities.NewEphemeral(options.Version, slog.New(slog.DiscardHandler)),
		now:              time.Now,
		supported:        runtime.GOOS == "linux" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64"),
		killGrace:        killGrace,
		keepAlive:        keepAliveStep,
		selfPath:         os.Executable,
		selectSupervisor: selectSupervisor,
	}
}

// Run reads one request from stdin, acts on it and writes one reply. It
// returns the process exit code.
func Run(options Options) int {
	return newExecutor(options).run()
}

func (e *executor) run() int {
	// Everything created from here on, and every program started, is private.
	syscall.Umask(0o077)
	if !ValidStateRoot(e.StateRoot) || !agentv1.ValidIdentifier(e.HostID) {
		e.write(e.refusal("", agentv1.RefusalInvalidRequest, "invalid --host-id or --state-root"))
		return ExitUsage
	}
	reply := e.handle()
	if reply == nil {
		return ExitNoReply // the outcome is unknown
	}
	return e.write(reply)
}

func (e *executor) handle() *agentv1.ExecReply {
	if !e.supported {
		return e.refusal("", agentv1.RefusalUnsupportedHost, "ephemeral mode needs Linux amd64 or arm64")
	}
	input, err := e.readInput()
	if err != nil {
		return e.refusal("", agentv1.RefusalInvalidRequest, "the request could not be read within its size and time limits")
	}
	input, secrets := agentv1.CutExecSecrets(input)
	request, envelope, refused := e.open(input)
	if refused != nil {
		return refused
	}
	if err := request.ValidateAt(e.HostID, e.now()); err != nil {
		switch {
		case errors.Is(err, agentv1.ErrExecWrongHost):
			return e.refusal(request.CommandID, agentv1.RefusalWrongTarget, err.Error())
		case errors.Is(err, agentv1.ErrExecIssuedInFuture):
			return e.refusal(request.CommandID, agentv1.RefusalClockSkew, "request is issued in the future: check this host's clock")
		default:
			return e.refusal(request.CommandID, agentv1.RefusalExpired, err.Error())
		}
	}
	// Before anything local: a privileged request never runs unprivileged.
	if request.Privileged {
		return e.forward(&request, envelope, secrets)
	}
	// Only the root executor service takes secret values.
	if len(secrets) > 0 {
		return e.refusal(request.CommandID, agentv1.RefusalInvalidRequest, "only a privileged request takes secret values")
	}
	var argv []string
	if request.Action == agentv1.ExecActionLaunch {
		if argv, refused = e.checkTask(&request); refused != nil {
			return refused
		}
	}
	dir, err := openStateDir(e.StateRoot)
	if err != nil {
		return e.refusal(request.CommandID, agentv1.RefusalUnavailable, "the state directory is not usable")
	}
	if refused := e.record(dir, &request); refused != nil {
		return refused
	}
	switch request.Action {
	case agentv1.ExecActionStatus:
		return e.status(dir, &request)
	case agentv1.ExecActionCancel:
		return e.cancel(dir, &request)
	case agentv1.ExecActionCleanup:
		return e.cleanup(dir, &request)
	}
	switch {
	case request.Launch.Task == agentv1.CapabilitySystemFacts:
		return e.facts(dir, &request)
	case request.Launch.Detach:
		return e.launchDetached(dir, &request, argv)
	default:
		return e.runAttached(dir, &request, argv)
	}
}

// record puts the command ID in the replay ledger, before anything starts, so
// it is used at most once. A cancel only stops things, so it goes on when its
// ID cannot be recorded (ADR-0006 §7), unless the ledger already has it.
func (e *executor) record(dir *stateDir, request *agentv1.ExecRequest) *agentv1.ExecReply {
	// Looked up first: a failed write may leave an entry of its own.
	_, seen := os.Lstat(filepath.Join(dir.ledgerDir(), request.CommandID))
	err := dir.recordCommand(request.CommandID, request.ExpiresAt, e.now())
	cancel := request.Action == agentv1.ExecActionCancel
	switch {
	case err == nil, cancel && !errors.Is(err, fs.ErrExist) && errors.Is(seen, fs.ErrNotExist):
		return nil
	case errors.Is(err, fs.ErrExist), cancel && seen == nil:
		return e.refusal(request.CommandID, agentv1.RefusalReplayed, "command ID was already used")
	case errors.Is(err, errLedgerFull):
		return e.refusal(request.CommandID, agentv1.RefusalBusy, "the replay ledger is full")
	default:
		return e.refusal(request.CommandID, agentv1.RefusalUnavailable, "the replay ledger could not be written")
	}
}

// maxInput bounds stdin: the request and the line of secret values.
const maxInput = agentv1.MaxCommandMessageBytes + agentv1.MaxSecretValuesBytes + 1

// readInput reads stdin to EOF, bounded in size and time.
func (e *executor) readInput() ([]byte, error) {
	type read struct {
		data []byte
		err  error
	}
	done := make(chan read, 1)
	go func() {
		data, err := io.ReadAll(io.LimitReader(e.Stdin, maxInput+1))
		done <- read{data, err}
	}()
	select {
	case result := <-done:
		if result.err == nil && len(result.data) > maxInput {
			result.err = errors.New("input too large")
		}
		return result.data, result.err
	case <-e.Stop:
		return nil, errors.New("session ended")
	case <-time.After(readTimeout):
		return nil, errors.New("input not closed in time")
	}
}

func (e *executor) open(input []byte) (agentv1.ExecRequest, []byte, *agentv1.ExecReply) {
	var request agentv1.ExecRequest
	var key ed25519.PublicKey
	key, envelope, err := agentv1.SplitExecInput(input)
	if err == nil {
		err = agentv1.Open(key, agentv1.KindExecRequest, envelope, agentv1.MaxCommandMessageBytes, &request)
	}
	switch {
	case err == nil:
		return request, envelope, nil
	case errors.Is(err, agentv1.ErrUnsupportedVersion):
		return request, nil, e.refusal("", agentv1.RefusalUnsupportedVersion, "this executor speaks another protocol version")
	case errors.Is(err, agentv1.ErrInvalidSignature):
		return request, nil, e.refusal("", agentv1.RefusalBadSignature, "signature does not verify")
	default:
		return request, nil, e.refusal("", agentv1.RefusalInvalidRequest, "the request is not a valid exec request")
	}
}

// checkTask is the explicit task list of ephemeral mode. It returns argv for
// exec.run.
func (e *executor) checkTask(request *agentv1.ExecRequest) ([]string, *agentv1.ExecReply) {
	invalid := func(message string) *agentv1.ExecReply {
		return e.refusal(request.CommandID, agentv1.RefusalInvalidRequest, message)
	}
	launch := request.Launch
	if launch.Task == agentv1.TaskExecRun {
		var input agentv1.ExecRunInput
		if agentv1.DecodeStrict(launch.Input, &input) != nil || input.Validate() != nil {
			return nil, invalid("exec.run input is invalid")
		}
		return input.Argv, nil
	}
	if _, ok := e.registry.Lookup(launch.Task); !ok {
		return nil, e.refusal(request.CommandID, agentv1.RefusalUnknownTask, "ephemeral mode offers exec.run and system.facts")
	}
	var fields map[string]json.RawMessage
	switch {
	case launch.Detach:
		return nil, invalid("only exec.run can be detached")
	case agentv1.DecodeStrict(launch.Input, &fields) != nil || fields == nil || len(fields) != 0:
		return nil, invalid("this task takes no input fields")
	}
	return nil, nil
}

func (e *executor) facts(dir *stateDir, request *agentv1.ExecRequest) *agentv1.ExecReply {
	capability, _ := e.registry.Lookup(request.Launch.Task)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(request.Launch.TimeoutSeconds)*time.Second)
	defer cancel()
	go func() {
		select {
		case <-e.Stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	output, err := capability.Execute(ctx, request.Launch.Input)
	reply := e.reply(request.CommandID)
	reply.State, reply.ExitCode = agentv1.ExecStateExited, new(int)
	result := outcomeSucceeded
	if err != nil {
		*reply.ExitCode = 1
		reply.TimedOut = errors.Is(ctx.Err(), context.DeadlineExceeded)
		reply.Cancelled = errors.Is(ctx.Err(), context.Canceled)
		message := []byte("system.facts failed\n")
		reply.Stderr = &agentv1.ExecStream{Size: int64(len(message)), Data: message}
		result = outcome(*reply.ExitCode, reply.TimedOut, reply.Cancelled)
	} else {
		reply.Output = output
	}
	dir.logTask(e.now(), request.Launch.Task, request.OperationID, result)
	return reply
}

func (e *executor) reply(commandID string) *agentv1.ExecReply {
	return &agentv1.ExecReply{ProtocolVersion: agentv1.ProtocolVersion, ExecutorVersion: e.Version, CommandID: commandID}
}

func (e *executor) refusal(commandID, code, message string) *agentv1.ExecReply {
	reply := e.reply(commandID)
	reply.Refusal = &agentv1.ExecRefusal{Code: code, Message: message}
	return reply
}

func (e *executor) write(reply *agentv1.ExecReply) int {
	framed, err := agentv1.EncodeExecReply(reply)
	if err != nil {
		return ExitNoReply
	}
	if _, err := e.Stdout.Write(framed); err != nil {
		return ExitNoReply
	}
	return ExitReplied
}

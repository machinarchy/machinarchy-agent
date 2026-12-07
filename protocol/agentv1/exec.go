package agentv1

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Ephemeral mode (`machinarchy-agent exec --stdio`, ADR-0006): the controller
// starts the executor on a host, writes one request to its stdin and closes it,
// and reads one reply from its stdout.
//
// stdin is the controller public key (base64) on one line followed by a signed
// Envelope of kind exec.request, MaxCommandMessageBytes in all (see SealExec
// and SplitExecInput). stdout carries one framed, unsigned reply (see
// EncodeExecReply and ParseExecReply); every other line is noise to ignore.

// KindExecRequest is deliberately not KindCommand, so a signature never
// crosses between the resident agent and ephemeral mode.
const KindExecRequest Kind = "exec.request"

// Tasks of ephemeral mode. The other one is CapabilitySystemFacts. TaskExecRun
// is not a resident capability: a resident agent refuses it.
const TaskExecRun = "exec.run"

// Bounds of ephemeral requests.
const (
	// MaxExecAttachedTimeout bounds a run that keeps the session open.
	MaxExecAttachedTimeout = MaxOperationTimeout
	// MaxExecDetachedTimeout bounds a detached run.
	MaxExecDetachedTimeout = 24 * time.Hour
	// Per-stream output file cap of a detached run.
	DefaultExecOutputFileBytes = 100 << 20
	MinExecOutputFileBytes     = 1 << 20
	MaxExecOutputFileBytes     = 100 << 30
	// Retention of a finished detached target.
	DefaultExecRetentionDays = 7
	MaxExecRetentionDays     = 365
	MaxExecArgs              = 256
	MaxExecAttempt           = 1_000_000
)

// Bounds of ephemeral replies.
const (
	// MaxExecReplyBytes bounds the whole framed reply.
	MaxExecReplyBytes = MaxResultMessageBytes
	// MaxExecAttachedStreamBytes bounds each stream of an attached run: the
	// first ExecHeadBytes and the last bytes are kept.
	MaxExecAttachedStreamBytes = 128 << 10
	// ExecChunkBytes is the most one status reply returns per stream.
	ExecChunkBytes = 32 << 10
	// ExecHeadBytes is the prefix of a stream that a status reader always gets
	// in full; past it, a reader that has fallen behind skips to the last
	// ExecChunkBytes.
	ExecHeadBytes = 15 << 10
)

// ExecReplyPrefix starts the one reply line on stdout.
const ExecReplyPrefix = "@@machinarchy-exec1 "

// ExecAction is what a request asks for.
type ExecAction string

const (
	ExecActionLaunch  ExecAction = "launch"
	ExecActionStatus  ExecAction = "status"
	ExecActionCancel  ExecAction = "cancel"
	ExecActionCleanup ExecAction = "cleanup"
)

// ExecRequest is the body of an exec.request envelope. CommandID is unique per
// request and protects against replay; OperationID and TargetID name the
// detached run that status, cancel and cleanup act on.
type ExecRequest struct {
	ProtocolVersion int        `json:"protocol_version"`
	CommandID       string     `json:"command_id"`
	HostID          string     `json:"host_id"`
	OperationID     string     `json:"operation_id"`
	TargetID        string     `json:"target_id"`
	Attempt         int        `json:"attempt"`
	Action          ExecAction `json:"action"`
	IssuedAt        time.Time  `json:"issued_at"`
	ExpiresAt       time.Time  `json:"expires_at"`
	// Launch is required for launch and not allowed otherwise.
	Launch *ExecLaunch `json:"launch,omitempty"`
	// Status is optional for status and not allowed otherwise.
	Status *ExecStatusQuery `json:"status,omitempty"`
	// Privileged sends the request to the host's root executor service
	// (ADR-0007). It never runs unprivileged.
	Privileged bool `json:"privileged,omitempty"`
}

// ExecLaunch starts one task.
type ExecLaunch struct {
	// Task is TaskExecRun (input ExecRunInput) or CapabilitySystemFacts
	// (input {}); a privileged request may also name TaskExecutorProbe or
	// TaskExecutorUpgrade.
	Task           string          `json:"task"`
	Input          json.RawMessage `json:"input"`
	TimeoutSeconds int             `json:"timeout_seconds"`
	Detach         bool            `json:"detach,omitempty"`
	// MaxOutputFileBytes and RetentionDays apply to detached runs; zero means
	// the default.
	MaxOutputFileBytes int64 `json:"max_output_file_bytes,omitempty"`
	RetentionDays      int   `json:"retention_days,omitempty"`
}

// ExecStatusQuery gives the output offsets already read.
type ExecStatusQuery struct {
	StdoutFrom int64 `json:"stdout_from,omitempty"`
	StderrFrom int64 `json:"stderr_from,omitempty"`
}

// ExecRunInput is the input of exec.run. Argv reaches execve unchanged: no
// shell is added.
type ExecRunInput struct {
	Argv []string `json:"argv"`
}

// Validate checks the argument list.
func (i *ExecRunInput) Validate() error {
	if len(i.Argv) == 0 || len(i.Argv) > MaxExecArgs || i.Argv[0] == "" {
		return fmt.Errorf("argv needs a program and at most %d arguments", MaxExecArgs)
	}
	for _, argument := range i.Argv {
		if strings.ContainsRune(argument, 0) {
			return errors.New("argv must not contain NUL")
		}
	}
	return nil
}

// Validate checks the static shape. Time and host checks are in ValidateAt.
// An unknown task name is not an error here: the executor refuses it.
func (r *ExecRequest) Validate() error {
	if err := validVersion(r.ProtocolVersion); err != nil {
		return err
	}
	switch {
	case !ValidIdentifier(r.CommandID), !ValidIdentifier(r.HostID), !ValidIdentifier(r.OperationID), !ValidIdentifier(r.TargetID):
		return errors.New("exec identifiers are invalid")
	case r.Attempt < 1 || r.Attempt > MaxExecAttempt:
		return errors.New("attempt is out of range")
	case r.IssuedAt.IsZero() || !r.ExpiresAt.After(r.IssuedAt):
		return errors.New("request validity window is invalid")
	case r.ExpiresAt.Sub(r.IssuedAt) > MaxCommandLifetime:
		return fmt.Errorf("request lifetime exceeds %s", MaxCommandLifetime)
	}
	switch r.Action {
	case ExecActionLaunch:
		if r.Launch == nil || r.Status != nil {
			return errors.New("launch requires launch fields only")
		}
		return r.Launch.validate()
	case ExecActionStatus:
		if r.Launch != nil {
			return errors.New("status carries no launch fields")
		}
		if r.Status != nil && (r.Status.StdoutFrom < 0 || r.Status.StderrFrom < 0) {
			return errors.New("output offsets must not be negative")
		}
	case ExecActionCancel, ExecActionCleanup:
		if r.Launch != nil || r.Status != nil {
			return errors.New("request carries fields not allowed for its action")
		}
	default:
		return errors.New("action is unsupported")
	}
	return nil
}

func (l *ExecLaunch) validate() error {
	maxTimeout := MaxExecAttachedTimeout
	if l.Detach {
		maxTimeout = MaxExecDetachedTimeout
	}
	switch {
	case !ValidCapabilityName(l.Task):
		return errors.New("task name is invalid")
	case len(l.Input) == 0 || len(l.Input) > MaxOperationInput || !json.Valid(l.Input):
		return errors.New("task input must be a JSON value within the size limit")
	case l.TimeoutSeconds < 1 || l.TimeoutSeconds > int(maxTimeout/time.Second):
		return fmt.Errorf("timeout must be 1..%d seconds", int(maxTimeout/time.Second))
	case !l.Detach && (l.MaxOutputFileBytes != 0 || l.RetentionDays != 0):
		return errors.New("output cap and retention apply to detached runs only")
	case l.MaxOutputFileBytes != 0 && (l.MaxOutputFileBytes < MinExecOutputFileBytes || l.MaxOutputFileBytes > MaxExecOutputFileBytes):
		return errors.New("output file cap is out of range")
	case l.RetentionDays < 0 || l.RetentionDays > MaxExecRetentionDays:
		return errors.New("retention is out of range")
	}
	return nil
}

// Errors of ExecRequest.ValidateAt.
var (
	ErrExecWrongHost      = errors.New("request is addressed to another host")
	ErrExecIssuedInFuture = errors.New("request is issued in the future")
	ErrExecExpired        = errors.New("request has expired")
)

// ValidateAt checks the request is addressed to hostID and valid at now.
func (r *ExecRequest) ValidateAt(hostID string, now time.Time) error {
	switch {
	case r.HostID != hostID:
		return ErrExecWrongHost
	case r.IssuedAt.After(now.Add(MaxClockSkew)):
		return ErrExecIssuedInFuture
	case !r.ExpiresAt.After(now):
		return ErrExecExpired
	}
	return nil
}

// SealExec returns the complete stdin of the executor: the signer's public key
// and the signed request.
func SealExec(signer crypto.Signer, request *ExecRequest) ([]byte, error) {
	envelope, err := SealWith(signer, KindExecRequest, request)
	if err != nil {
		return nil, err
	}
	public, ok := signer.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("signing key must be an Ed25519 key")
	}
	input := []byte(EncodePublicKey(public) + "\n")
	input = append(append(input, envelope...), '\n')
	if len(input) > MaxCommandMessageBytes {
		return nil, fmt.Errorf("%w: request exceeds %d bytes", ErrInvalidMessage, MaxCommandMessageBytes)
	}
	return input, nil
}

// SplitExecInput separates the executor's stdin into the controller key and the
// envelope. It verifies nothing: pass both to Open.
func SplitExecInput(input []byte) (ed25519.PublicKey, []byte, error) {
	if len(input) > MaxCommandMessageBytes {
		return nil, nil, fmt.Errorf("%w: input exceeds %d bytes", ErrInvalidMessage, MaxCommandMessageBytes)
	}
	line, envelope, found := bytes.Cut(input, []byte("\n"))
	if !found || len(envelope) == 0 {
		return nil, nil, fmt.Errorf("%w: input must be a key line and an envelope", ErrInvalidMessage)
	}
	key, err := ParsePublicKey(string(line))
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}
	return key, envelope, nil
}

// Refusal codes. A refused request started nothing.
const (
	RefusalBadSignature       = "bad_signature"
	RefusalWrongTarget        = "wrong_target"
	RefusalExpired            = "expired"
	RefusalClockSkew          = "clock_skew" // issued in the future: check the host's clock
	RefusalReplayed           = "replayed"
	RefusalUnknownTask        = "unknown_task"
	RefusalUnsupportedVersion = "unsupported_version"
	RefusalUnsupportedHost    = "unsupported_platform"
	RefusalInvalidRequest     = "invalid_request"
	RefusalBusy               = "busy"
	RefusalUnavailable        = "unavailable" // the state directory or supervisor failed
)

// ExecRefusal says why nothing was done. Message is fixed text for operators
// and never contains request content.
type ExecRefusal struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

// ExecState is the state of a run.
type ExecState string

const (
	ExecStateRunning ExecState = "running"
	ExecStateExited  ExecState = "exited"
	// ExecStateLost: no exit status and the supervisor is gone. The outcome is
	// unknown; the run must never be started again automatically.
	ExecStateLost ExecState = "lost"
	// ExecStateMissing: never launched, attached, or already cleaned up.
	ExecStateMissing ExecState = "missing"
	// ExecStateUnsupported: written by an executor this one does not know.
	ExecStateUnsupported ExecState = "unsupported"
)

// Acknowledgements of cancel (sent, done) and cleanup (done, busy).
const (
	ExecAckSent = "sent"
	ExecAckDone = "done"
	ExecAckBusy = "busy" // still running: nothing was removed
)

// Supervisors of detached runs.
const (
	ExecSupervisorSystemd     = "systemd"
	ExecSupervisorSystemdUser = "systemd-user"
	ExecSupervisorSetsid      = "setsid"
)

// ExecStream is a part of one output stream. Data holds the bytes
// [From, From+len(Data)) of a stream of Size bytes. For an attached run that
// produced more than MaxExecAttachedStreamBytes, Data is the head, Tail the
// end and Dropped the number of bytes between them.
type ExecStream struct {
	Size    int64  `json:"size"`
	From    int64  `json:"from,omitempty"`
	Data    []byte `json:"data,omitempty"`
	Tail    []byte `json:"tail,omitempty"`
	Dropped int64  `json:"dropped,omitempty"`
}

func (s *ExecStream) validate() error {
	if s == nil {
		return nil
	}
	length := int64(len(s.Data) + len(s.Tail))
	if s.Size < 0 || s.From < 0 || s.Dropped < 0 || s.From > s.Size || length > MaxExecAttachedStreamBytes || s.Dropped > s.Size-length-s.From {
		return errors.New("output stream is inconsistent")
	}
	return nil
}

// ExecReply is the executor's answer. It is not signed: the SSH channel that
// carried the request authenticates it. Either Refusal is set, or State (launch
// and status) or Ack (cancel and cleanup).
type ExecReply struct {
	ProtocolVersion int    `json:"protocol_version"`
	ExecutorVersion string `json:"executor_version"`
	// CommandID is empty when the request could not be verified.
	CommandID string       `json:"command_id,omitempty"`
	Refusal   *ExecRefusal `json:"refusal,omitempty"`
	State     ExecState    `json:"state,omitempty"`
	// Existing: a launch found the target already launched and started nothing.
	Existing   bool   `json:"existing,omitempty"`
	Supervisor string `json:"supervisor,omitempty"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	Cancelled  bool   `json:"cancelled,omitempty"`
	// Stdout and Stderr come with an attached launch and with status.
	Stdout *ExecStream `json:"stdout,omitempty"`
	Stderr *ExecStream `json:"stderr,omitempty"`
	// Output is the result of system.facts (SystemFacts).
	Output json.RawMessage `json:"output,omitempty"`
	Ack    string          `json:"ack,omitempty"`
}

// Validate checks the reply is consistent and bounded.
func (r *ExecReply) Validate() error {
	if err := validVersion(r.ProtocolVersion); err != nil {
		return err
	}
	if !validText(r.ExecutorVersion, 64) || (r.CommandID != "" && !ValidIdentifier(r.CommandID)) {
		return errors.New("reply identity is invalid")
	}
	if r.Refusal != nil {
		if r.State != "" || r.Ack != "" || r.ExitCode != nil || r.Stdout != nil || r.Stderr != nil || len(r.Output) != 0 {
			return errors.New("a refusal must not carry a result")
		}
		if !ValidIdentifier(r.Refusal.Code) || len(r.Refusal.Message) > 256 {
			return errors.New("refusal is invalid")
		}
		return nil
	}
	switch r.State {
	case "":
		if r.Ack != ExecAckSent && r.Ack != ExecAckDone && r.Ack != ExecAckBusy {
			return errors.New("reply carries neither a state nor an acknowledgement")
		}
	case ExecStateRunning, ExecStateExited, ExecStateLost, ExecStateMissing, ExecStateUnsupported:
		if r.Ack != "" {
			return errors.New("reply carries both a state and an acknowledgement")
		}
	default:
		return errors.New("state is invalid")
	}
	if r.State == ExecStateExited && r.ExitCode == nil {
		return errors.New("an exited run requires an exit code")
	}
	if r.ExitCode != nil && (*r.ExitCode < 0 || *r.ExitCode > 255) {
		return errors.New("exit code is out of range")
	}
	if len(r.Output) > MaxOperationOutput {
		return errors.New("output exceeds the size limit")
	}
	if err := r.Stdout.validate(); err != nil {
		return err
	}
	return r.Stderr.validate()
}

// EncodeExecReply frames a reply for stdout. The leading newline keeps it on a
// line of its own whatever was written before.
func EncodeExecReply(reply *ExecReply) ([]byte, error) {
	if err := reply.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}
	encoded, err := json.Marshal(reply)
	if err != nil {
		return nil, fmt.Errorf("encode exec reply: %w", err)
	}
	framed := append([]byte("\n"+ExecReplyPrefix), encoded...)
	framed = append(framed, '\n')
	if len(framed) > MaxExecReplyBytes {
		return nil, fmt.Errorf("%w: reply exceeds %d bytes", ErrInvalidMessage, MaxExecReplyBytes)
	}
	return framed, nil
}

// ParseExecReply finds the reply in the executor's stdout, ignoring shell
// start-up output and keep-alive lines. The last reply line wins. A missing
// reply means the outcome is unknown.
func ParseExecReply(output []byte) (ExecReply, error) {
	var found []byte
	for line := range bytes.SplitSeq(output, []byte("\n")) {
		if rest, ok := bytes.CutPrefix(bytes.TrimRight(line, "\r"), []byte(ExecReplyPrefix)); ok {
			found = rest
		}
	}
	var reply ExecReply
	switch {
	case found == nil:
		return reply, fmt.Errorf("%w: no reply in the output", ErrInvalidMessage)
	case len(found) > MaxExecReplyBytes:
		return reply, fmt.Errorf("%w: reply exceeds %d bytes", ErrInvalidMessage, MaxExecReplyBytes)
	}
	if err := decodeBody(found, &reply); err != nil {
		return ExecReply{}, err
	}
	return reply, nil
}

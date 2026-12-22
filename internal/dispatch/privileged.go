package dispatch

import (
	"context"
	"errors"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/forward"
	"github.com/machinarchy/machinarchy-agent/internal/state"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// Forwarder sends a signed privileged command to the root executor service. Its
// errors are those of package forward.
type Forwarder interface {
	Forward(ctx context.Context, envelope []byte, task string, secrets []byte) (agentv1.ExecReply, error)
}

// SecretSource asks the controller for the values of a command this agent
// holds, as an encoded configv1.SecretValues.
type SecretSource interface {
	Secrets(ctx context.Context, commandID string) ([]byte, error)
}

const (
	// maxPrivilegedEnvelope bounds what is kept in the state file for the
	// executor tasks, whose inputs are a few bytes. A configuration task may
	// use a whole command message (ADR-0008 D4); it too is removed when the
	// operation is done.
	maxPrivilegedEnvelope = 16 << 10
	// maxPendingPrivileged bounds the commands of all unfinished privileged
	// operations, so that a long queue of large ones still fits the state file
	// (state.MaxFileBytes) with room for results. A full default queue of
	// largest commands stays below it.
	maxPendingPrivileged = 8 << 20
	// replyMargin is waited beyond the signed timeout, so that the service can
	// report its own.
	replyMargin = 15 * time.Second
)

// admit decides whether a new operation can be queued. It returns the result
// code of a refusal, or "". A privileged operation is only ever forwarded, and
// an unprivileged one only ever runs from the registry.
func (d *Dispatcher) admit(op *state.Operation, cmd agentv1.Command, envelope []byte) string {
	if !cmd.Privileged {
		if _, ok := d.registry.Lookup(cmd.Capability); !ok {
			return agentv1.CodeCapabilityUnavailable
		}
		return ""
	}
	// The resident agent forwards these and nothing else (ADR-0007 D1,
	// ADR-0008 D1).
	limit := maxPrivilegedEnvelope
	switch cmd.Capability {
	case agentv1.TaskExecutorProbe, agentv1.TaskExecutorUpgrade:
	case agentv1.TaskConfigObserve, agentv1.TaskConfigApply:
		limit = agentv1.MaxCommandMessageBytes
	default:
		return agentv1.CodeCapabilityUnavailable
	}
	switch {
	case len(envelope) == 0 || len(envelope) > limit:
		return agentv1.CodeInvalidInput
	case d.opts.Privileged == nil:
		return agentv1.CodePrivilegedExecutorMissing
	}
	// The envelope is what gets forwarded and holds the input: keeping a
	// second copy would only grow the state file.
	if cmd.Capability == agentv1.TaskConfigObserve || cmd.Capability == agentv1.TaskConfigApply {
		// An input the service would refuse needs no values.
		input, err := configv1.DecodeTaskInput(cmd.Input, cmd.Capability == agentv1.TaskConfigApply)
		if err == nil && len(input.Secrets) > 0 {
			op.SecretsCommandID, op.SecretBindings = cmd.CommandID, input.Secrets
		}
	}
	op.Envelope, op.Input = envelope, nil
	return ""
}

// executePrivileged forwards a running privileged operation once and records
// what the service answered. Without an answer the outcome is unknown.
//
// The service enforces the signed timeout. Hanging up earlier, on the limit for
// what the agent runs itself, would leave a change running as root and its
// outcome unknown (MaxOperationTimeout does not apply here).
func (d *Dispatcher) executePrivileged(execCtx, ctx context.Context, exec *execution, op state.Operation) {
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(op.TimeoutMillis)*time.Millisecond+replyMargin)
	defer cancel()
	var reply agentv1.ExecReply
	err := forward.ErrMissing // a queued operation recovered without a forwarder
	if d.opts.Privileged != nil {
		reply, err = d.opts.Privileged.Forward(runCtx, op.Envelope, op.Capability, d.secrets(runCtx, op))
	}
	d.mu.Lock()
	cancelledByOp := exec.cancelledByOp
	d.mu.Unlock()
	status, code := agentv1.StatusSucceeded, ""
	output := reply.Output
	switch {
	case errors.Is(err, forward.ErrMissing):
		status, code = agentv1.StatusRejected, agentv1.CodePrivilegedExecutorMissing
	case errors.Is(err, forward.ErrDenied):
		status, code = agentv1.StatusRejected, agentv1.CodePrivilegedExecutorDenied
	case errors.Is(err, agentv1.ErrInvalidMessage):
		status, code = agentv1.StatusRejected, agentv1.CodeInvalidInput
	case err != nil:
		d.logger.Warn("privileged operation has no reply", "operation_id", op.OperationID, "capability", op.Capability, "error", err)
		status, code = agentv1.StatusUnknown, agentv1.CodePrivilegedReplyLost
		if execCtx.Err() != nil {
			code = agentv1.CodeAgentShutdown
		}
	case reply.Refusal != nil:
		status, code = agentv1.StatusRejected, reply.Refusal.Code
	case reply.State != agentv1.ExecStateExited:
		status, code = agentv1.StatusUnknown, agentv1.CodePrivilegedReplyLost
	case reply.TimedOut:
		status, code = agentv1.StatusTimedOut, agentv1.CodeTimedOut
	case reply.Cancelled && cancelledByOp:
		status, code = agentv1.StatusCancelled, agentv1.CodeCancelled
	case reply.Cancelled || *reply.ExitCode != 0:
		status, code = agentv1.StatusFailed, agentv1.CodeExecutionFailed
	case len(output) > d.opts.MaxOutputBytes:
		status, code = agentv1.StatusFailed, agentv1.CodeOutputTooLarge
	}
	if status != agentv1.StatusSucceeded {
		output = nil
	}
	d.complete(op.OperationID, status, code, output)
	d.notifyOutbox()
}

// secrets fetches the values of a task that binds some, keeping only those that
// match. They are never persisted. Without them the task still runs, and the
// items that need one fail as secret_unavailable.
func (d *Dispatcher) secrets(ctx context.Context, op state.Operation) []byte {
	if len(op.SecretBindings) == 0 || d.opts.Secrets == nil {
		return nil
	}
	message, err := d.opts.Secrets.Secrets(ctx, op.SecretsCommandID)
	if err != nil {
		d.logger.Warn("secret values were not delivered", "operation_id", op.OperationID, "error", err)
		return nil
	}
	filtered, complete := configv1.FilterSecretValues(op.SecretBindings, message)
	if !complete {
		d.logger.Warn("some secret values are missing or do not match the task", "operation_id", op.OperationID)
	}
	return filtered
}

// privilegedBytes is what unfinished privileged operations keep in the state.
func privilegedBytes(doc *state.Document) int {
	total := 0
	for _, op := range doc.Operations {
		if op.Phase != state.PhaseDone && len(op.Envelope) > 0 {
			total += len(op.Envelope)
		}
	}
	return total
}

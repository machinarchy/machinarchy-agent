package ephemeral

import (
	"context"
	"errors"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/forward"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// forwardMargin is how long past its timeout a privileged task may take to
// answer before the executor gives up.
const forwardMargin = 2 * time.Minute

// matching keeps, of the values that came with the request, those that match
// its signed bindings (machinarchy ADR-079 §3). The service checks them again.
func matching(request *agentv1.ExecRequest, secrets []byte) []byte {
	launch := request.Launch
	if len(secrets) == 0 || launch == nil || (launch.Task != agentv1.TaskConfigObserve && launch.Task != agentv1.TaskConfigApply) {
		return nil
	}
	input, err := configv1.DecodeTaskInput(launch.Input, launch.Task == agentv1.TaskConfigApply)
	if err != nil {
		return nil
	}
	filtered, _ := configv1.FilterSecretValues(input.Secrets, secrets)
	return filtered
}

// forward sends the signed envelope, without the caller's key, to the root
// executor service and returns its reply. It returns nil when the request was
// sent and no reply came back.
func (e *executor) forward(request *agentv1.ExecRequest, envelope, secrets []byte) *agentv1.ExecReply {
	task, wait := "", forwardMargin
	if request.Launch != nil {
		task, wait = request.Launch.Task, wait+time.Duration(request.Launch.TimeoutSeconds)*time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	stop, done := e.watchSession()
	go func() {
		select {
		case <-stop:
			cancel() // closing the connection stops the task
		case <-ctx.Done():
		}
	}()
	reply, err := e.privileged.Forward(ctx, envelope, task, matching(request, secrets))
	done()
	switch {
	case err == nil:
		return &reply
	case errors.Is(err, forward.ErrMissing):
		return e.refusal(request.CommandID, agentv1.CodePrivilegedExecutorMissing, "this host has no root executor service")
	case errors.Is(err, forward.ErrDenied):
		return e.refusal(request.CommandID, agentv1.CodePrivilegedExecutorDenied, "this user may not use the root executor service")
	default:
		return nil
	}
}

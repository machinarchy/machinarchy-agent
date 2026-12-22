package dispatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/capabilities"
	"github.com/machinarchy/machinarchy-agent/internal/forward"
	"github.com/machinarchy/machinarchy-agent/internal/state"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

type forwarder struct {
	mu    sync.Mutex
	sent  []string
	reply agentv1.ExecReply
	err   error
	// block, when set, holds every run until it is closed.
	block chan struct{}
}

func (f *forwarder) Forward(_ context.Context, envelope []byte, task string, _ []byte) (agentv1.ExecReply, error) {
	f.mu.Lock()
	f.sent = append(f.sent, task+" "+string(envelope))
	reply, err, block := f.reply, f.err, f.block
	f.mu.Unlock()
	if block != nil {
		<-block
	}
	return reply, err
}

func (f *forwarder) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sent...)
}

// forbidden stands in for a local capability that a privileged operation must
// not reach.
func forbidden(t *testing.T) *capabilities.Registry {
	return capabilities.NewStatic(map[string]capabilities.Capability{
		agentv1.TaskExecutorProbe: capabilities.Func(func(context.Context, json.RawMessage) (json.RawMessage, error) {
			t.Error("a privileged operation ran unprivileged")
			return nil, nil
		}),
		"test.echo": echo,
	})
}

func privileged(operationID, capability string) agentv1.Command {
	cmd := request(operationID, capability, `{}`)
	cmd.Privileged, cmd.HostID = true, "host-1"
	return cmd
}

func (h *harness) forwardCommand(cmd agentv1.Command) {
	h.t.Helper()
	if err := h.disp.HandleEnvelope(context.Background(), cmd, []byte("signed")); err != nil {
		h.t.Fatalf("HandleEnvelope() error = %v", err)
	}
}

func TestPrivilegedOperationsAreForwardedOnce(t *testing.T) {
	zero, one := 0, 1
	exited := func(code *int) agentv1.ExecReply {
		return agentv1.ExecReply{State: agentv1.ExecStateExited, ExitCode: code}
	}
	succeeded := exited(&zero)
	succeeded.Output = json.RawMessage(`{"executor_version":"v1"}`)
	timedOut := exited(&one)
	timedOut.TimedOut = true
	for name, test := range map[string]struct {
		reply  agentv1.ExecReply
		err    error
		status agentv1.OperationStatus
		code   string
	}{
		"succeeded": {reply: succeeded, status: agentv1.StatusSucceeded},
		"failed":    {reply: exited(&one), status: agentv1.StatusFailed, code: agentv1.CodeExecutionFailed},
		"timed out": {reply: timedOut, status: agentv1.StatusTimedOut, code: agentv1.CodeTimedOut},
		"not allowed": {reply: agentv1.ExecReply{Refusal: &agentv1.ExecRefusal{Code: agentv1.CodeTaskNotAllowed}},
			status: agentv1.StatusRejected, code: agentv1.CodeTaskNotAllowed},
		"missing": {err: forward.ErrMissing, status: agentv1.StatusRejected, code: agentv1.CodePrivilegedExecutorMissing},
		"denied":  {err: forward.ErrDenied, status: agentv1.StatusRejected, code: agentv1.CodePrivilegedExecutorDenied},
		"lost":    {err: forward.ErrReplyLost, status: agentv1.StatusUnknown, code: agentv1.CodePrivilegedReplyLost},
		"other":   {err: errors.New("boom"), status: agentv1.StatusUnknown, code: agentv1.CodePrivilegedReplyLost},
	} {
		t.Run(name, func(t *testing.T) {
			f := &forwarder{reply: test.reply, err: test.err}
			h := newHarness(t, forbidden(t), func(o *Options) { o.Privileged = f })
			cmd := privileged("op-1", agentv1.TaskExecutorProbe)
			h.forwardCommand(cmd)
			result := h.pub.waitFor(t, "op-1", test.status)
			if result.Code != test.code || (test.status == agentv1.StatusSucceeded) != (len(result.Output) > 0) {
				t.Fatalf("result = %+v", result)
			}
			h.forwardCommand(cmd)
			h.forwardCommand(privileged("op-1", agentv1.TaskExecutorProbe))
			if calls := f.calls(); len(calls) != 1 || calls[0] != "executor.probe signed" {
				t.Fatalf("forwarded %v", calls)
			}
			if op := h.store.Snapshot().Operations["op-1"]; len(op.Envelope) != 0 {
				t.Fatal("the envelope was kept after the operation")
			}
		})
	}
}

func TestOnlyExecutorAndConfigurationTasksAreForwarded(t *testing.T) {
	f := &forwarder{}
	h := newHarness(t, forbidden(t), func(o *Options) { o.Privileged = f })
	for id, task := range map[string]string{"run": agentv1.TaskExecRun, "echo": "test.echo", "facts": agentv1.CapabilitySystemFacts} {
		h.forwardCommand(privileged(id, task))
		if result := h.pub.waitFor(t, id, agentv1.StatusRejected); result.Code != agentv1.CodeCapabilityUnavailable {
			t.Fatalf("%s: %+v", task, result)
		}
	}
	// Unprivileged: runs here, and the executor tasks are unknown.
	h.handle(request("plain", "test.echo", `{}`))
	h.pub.waitFor(t, "plain", agentv1.StatusSucceeded)
	h.handle(request("upgrade", agentv1.TaskExecutorUpgrade, `{}`))
	h.pub.waitFor(t, "upgrade", agentv1.StatusRejected)
	if calls := f.calls(); len(calls) != 0 {
		t.Fatalf("forwarded %v", calls)
	}
}

func TestPrivilegedWithoutForwarderOrEnvelope(t *testing.T) {
	h := newHarness(t, forbidden(t), nil)
	h.forwardCommand(privileged("op-1", agentv1.TaskExecutorProbe))
	if result := h.pub.waitFor(t, "op-1", agentv1.StatusRejected); result.Code != agentv1.CodePrivilegedExecutorMissing {
		t.Fatalf("result = %+v", result)
	}
	h.handle(privileged("op-2", agentv1.TaskExecutorProbe)) // no envelope
	if result := h.pub.waitFor(t, "op-2", agentv1.StatusRejected); result.Code != agentv1.CodeInvalidInput {
		t.Fatalf("result = %+v", result)
	}
}

// A forwarded operation interrupted by a restart is unknown and not sent again.
func TestInterruptedPrivilegedOperationIsNotForwardedAgain(t *testing.T) {
	f := &forwarder{}
	h := newHarness(t, forbidden(t), func(o *Options) { o.Privileged = f })
	h.stop()
	if err := h.store.Update(func(doc *state.Document) error {
		cmd := privileged("op-1", agentv1.TaskExecutorProbe)
		doc.Operations["op-1"] = &state.Operation{OperationID: "op-1", Capability: cmd.Capability, Input: cmd.Input,
			Envelope: []byte("signed"), TimeoutMillis: 1000, ExpiresAt: cmd.ExpiresAt, AcceptedAt: cmd.IssuedAt, Phase: state.PhaseRunning}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h.start()
	if result := h.pub.waitFor(t, "op-1", agentv1.StatusUnknown); result.Code != agentv1.CodeAgentRestarted {
		t.Fatalf("result = %+v", result)
	}
	if calls := f.calls(); len(calls) != 0 {
		t.Fatalf("forwarded again: %v", calls)
	}
}

func TestConfigurationTasksMayBeLargeAndAreNotKept(t *testing.T) {
	zero := 0
	reply := agentv1.ExecReply{State: agentv1.ExecStateExited, ExitCode: &zero, Output: json.RawMessage(`{"items":[]}`)}
	for _, task := range []string{agentv1.TaskConfigObserve, agentv1.TaskConfigApply} {
		f := &forwarder{reply: reply}
		h := newHarness(t, forbidden(t), func(o *Options) { o.Privileged = f })
		large := bytes.Repeat([]byte{'a'}, 100<<10)
		if err := h.disp.HandleEnvelope(context.Background(), privileged("op-1", task), large); err != nil {
			t.Fatal(err)
		}
		h.pub.waitFor(t, "op-1", agentv1.StatusSucceeded)
		if op := h.store.Snapshot().Operations["op-1"]; len(op.Envelope) != 0 || len(op.Input) != 0 {
			t.Fatal("the command was kept after the operation")
		}
		if err := h.disp.HandleEnvelope(context.Background(), privileged("op-2", task), bytes.Repeat([]byte{'a'}, agentv1.MaxCommandMessageBytes+1)); err != nil {
			t.Fatal(err)
		}
		if result := h.pub.waitFor(t, "op-2", agentv1.StatusRejected); result.Code != agentv1.CodeInvalidInput {
			t.Fatalf("too large: %+v", result)
		}
		// Unprivileged, the agent does not offer it.
		h.handle(request("op-3", task, `{}`))
		if result := h.pub.waitFor(t, "op-3", agentv1.StatusRejected); result.Code != agentv1.CodeCapabilityUnavailable {
			t.Fatalf("unprivileged: %+v", result)
		}
		if calls := f.calls(); len(calls) != 1 {
			t.Fatalf("forwarded %v", calls)
		}
	}
}

// Unfinished privileged commands are bounded in bytes, not only in number.
func TestQueuedPrivilegedCommandsAreBoundedInBytes(t *testing.T) {
	zero := 0
	f := &forwarder{reply: agentv1.ExecReply{State: agentv1.ExecStateExited, ExitCode: &zero}}
	h := newHarness(t, forbidden(t), func(o *Options) { o.Privileged = f })
	// An operation that waits and holds almost the whole budget.
	const room = 1000
	if err := h.store.Update(func(doc *state.Document) error {
		now := time.Now().UTC()
		doc.Operations["held"] = &state.Operation{OperationID: "held", Capability: agentv1.TaskConfigApply,
			Envelope: make([]byte, maxPendingPrivileged-room), Phase: state.PhaseQueued, AcceptedAt: now, ExpiresAt: now.Add(time.Hour)}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send := func(id string, size int) {
		t.Helper()
		if err := h.disp.HandleEnvelope(context.Background(), privileged(id, agentv1.TaskConfigApply), make([]byte, size)); err != nil {
			t.Fatal(err)
		}
	}
	send("over", room+1)
	if result := h.pub.waitFor(t, "over", agentv1.StatusRejected); result.Code != agentv1.CodeQueueFull {
		t.Fatalf("over: %+v", result)
	}
	// Exactly at the bound it is accepted. Its end is not waited for: writing a
	// state file of this size is slow under the race detector.
	send("fits", room)
	if op := h.store.Snapshot().Operations["fits"]; op.Result != nil && op.Result.Code == agentv1.CodeQueueFull {
		t.Fatalf("at the bound: %+v", op.Result)
	}
}

// held answers only when released.
type held struct{ release chan struct{} }

func (h held) Forward(ctx context.Context, _ []byte, _ string, _ []byte) (agentv1.ExecReply, error) {
	select {
	case <-h.release:
	case <-ctx.Done():
	}
	return agentv1.ExecReply{}, forward.ErrReplyLost
}

// timed records how long the agent is prepared to wait, then waits until it
// hangs up.
type timed struct {
	wait   chan time.Duration
	closed chan struct{}
}

func (f timed) Forward(ctx context.Context, _ []byte, _ string, _ []byte) (agentv1.ExecReply, error) {
	deadline, _ := ctx.Deadline()
	f.wait <- time.Until(deadline)
	<-ctx.Done()
	close(f.closed)
	return agentv1.ExecReply{}, forward.ErrReplyLost
}

// The signed timeout applies to a forwarded task, not the agent's own limit,
// and a cancel or a shutdown does not wait for it.
func TestForwardedTaskGetsItsSignedTimeout(t *testing.T) {
	for name, test := range map[string]struct {
		interrupt func(*harness)
		code      string
	}{
		"cancel":   {func(h *harness) { h.handle(control(agentv1.CommandOperationCancel, "op-1")) }, agentv1.CodePrivilegedReplyLost},
		"shutdown": {func(h *harness) { h.stop() }, agentv1.CodeAgentShutdown},
	} {
		t.Run(name, func(t *testing.T) {
			f := timed{wait: make(chan time.Duration, 1), closed: make(chan struct{})}
			h := newHarness(t, forbidden(t), func(o *Options) { o.Privileged, o.MaxOperationTimeout = f, 5*time.Minute })
			cmd := privileged("op-1", agentv1.TaskConfigApply)
			cmd.TimeoutMillis = (900 * time.Second).Milliseconds()
			h.forwardCommand(cmd)
			const want = 915 * time.Second
			select {
			case wait := <-f.wait:
				if wait > want || wait < want-time.Minute {
					t.Fatalf("waits %v, want %v", wait, want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("not forwarded")
			}
			test.interrupt(h)
			select {
			case <-f.closed:
			case <-time.After(10 * time.Second):
				t.Fatal("the connection was not closed")
			}
			deadline := time.Now().Add(10 * time.Second)
			for {
				op := h.store.Snapshot().Operations["op-1"]
				if op != nil && op.Result != nil && op.Result.Status == agentv1.StatusUnknown {
					if op.Result.Code != test.code {
						t.Fatalf("result = %+v", op.Result)
					}
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("operation = %+v", op)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

// Until it is done, a privileged operation is stored once: as its envelope.
func TestPrivilegedInputIsNotStoredTwice(t *testing.T) {
	release := make(chan struct{})
	h := newHarness(t, forbidden(t), func(o *Options) { o.Privileged = held{release} })
	defer close(release)
	cmd := privileged("op-1", agentv1.TaskConfigApply)
	h.forwardCommand(cmd)
	op := h.store.Snapshot().Operations["op-1"]
	if op.Phase == state.PhaseDone || len(op.Input) != 0 || string(op.Envelope) != "signed" {
		t.Fatalf("stored = %+v", op)
	}
}

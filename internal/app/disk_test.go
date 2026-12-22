package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/config"
	"github.com/machinarchy/machinarchy-agent/internal/state"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// writable makes the state file (not) writable, as a full disk would.
func (e *env) writable(ok bool) {
	e.t.Helper()
	mode := os.FileMode(0o500)
	if ok {
		mode = 0o700
	}
	if err := os.Chmod(filepath.Dir(e.stateFile), mode); err != nil {
		e.t.Fatal(err)
	}
}

func skipAsRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write into a read-only directory")
	}
}

func TestAgentOutlivesAnUnwritableState(t *testing.T) {
	skipAsRoot(t)
	for name, offline := range map[string]bool{"online start": false, "offline start": true} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			agentID := e.enrolled()
			if offline {
				e.controller.Stop()
			}
			e.writable(false)
			t.Cleanup(func() { e.writable(true) })
			stored := *e.document().Identity
			agent, err := New(e.config(converging), "test", testLogger(), nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- agent.Run(ctx) }()
			t.Cleanup(func() {
				cancel()
				select {
				case <-done:
				case <-time.After(15 * time.Second):
					t.Error("agent did not stop")
				}
			})
			if offline {
				time.Sleep(200 * time.Millisecond)
				if err := e.controller.Resume(); err != nil {
					t.Fatal(err)
				}
			}
			// Two renewals, at start and one heartbeat later, both unsaved.
			var first int64
			deadline := time.Now().Add(40 * time.Second)
			for first == 0 || agent.leaseExpiry.Load() <= first {
				if first == 0 && agent.leaseValid() {
					first = agent.leaseExpiry.Load()
				}
				select {
				case err := <-done:
					t.Fatalf("agent stopped: %v", err)
				case <-time.After(50 * time.Millisecond):
				}
				if time.Now().After(deadline) {
					t.Fatal("lease was not renewed")
				}
			}
			waitCtx := timeout(t, 120*time.Second)
			op, err := e.controller.Request(waitCtx, agentID, agentv1.CapabilityRuntimeInfo, map[string]any{}, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(2 * time.Second)
			doc := e.document()
			if doc.Identity.LeaseID != stored.LeaseID {
				t.Fatalf("the lease was saved: %+v", doc.Identity)
			}
			if _, ok := doc.Operations[op]; ok {
				t.Fatalf("command %s was taken", op)
			}
			e.writable(true)
			// Never acknowledged, so it is delivered again.
			if _, err := e.controller.Await(waitCtx, op, agentv1.StatusSucceeded); err != nil {
				t.Fatal(err)
			}
			e.eventually("a saved lease", func(doc state.Document) bool { return doc.Identity.LeaseID != stored.LeaseID })
		})
	}
}

func TestRejectionStopsTheAgentWhenTheIdentityCannotBeCleared(t *testing.T) {
	skipAsRoot(t)
	for _, code := range []string{agentv1.ErrorUnknownAgent, agentv1.ErrorLeaseRevoked} {
		t.Run(code, func(t *testing.T) {
			e := newEnv(t)
			r := e.start(e.config(func(c *config.Config) { c.EnrollmentToken = enrollmentToken }))
			e.waitServing(t)
			e.writable(false)
			t.Cleanup(func() { e.writable(true) })
			e.controller.RenewError.Store(&agentv1.Error{Code: code})
			if err := r.exited(t); !errors.Is(err, ErrReenrollmentRequired) || !NeedsOperator(err) {
				t.Fatalf("Run() = %v", err)
			}
		})
	}
}

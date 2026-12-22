package dispatch

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/capabilities"
	"github.com/machinarchy/machinarchy-agent/internal/state"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// writable makes the state file (not) writable, as a full disk would.
func (h *harness) writable(ok bool) {
	h.t.Helper()
	mode := os.FileMode(0o500)
	if ok {
		mode = 0o700
	}
	if err := os.Chmod(filepath.Dir(h.path), mode); err != nil {
		h.t.Fatal(err)
	}
}

func skipAsRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write into a read-only directory")
	}
}

// gated is a capability that counts its runs and ends when told to.
type gated struct {
	runs             atomic.Int32
	started, release chan struct{}
}

func newGated() *gated {
	return &gated{started: make(chan struct{}, 8), release: make(chan struct{})}
}

func (g *gated) harness(t *testing.T) *harness {
	capability := capabilities.Func(func(_ context.Context, in json.RawMessage) (json.RawMessage, error) {
		g.runs.Add(1)
		g.started <- struct{}{}
		<-g.release
		return in, nil
	})
	return newHarness(t, capabilities.NewStatic(map[string]capabilities.Capability{"test.gated": capability}),
		func(o *Options) { o.Workers = 1 })
}

func TestResultThatCannotBeSavedIsSavedLater(t *testing.T) {
	skipAsRoot(t)
	g := newGated()
	h := g.harness(t)
	h.handle(request("op-1", "test.gated", `{"x":1}`))
	<-g.started
	h.writable(false)
	t.Cleanup(func() { h.writable(true) })
	close(g.release)
	time.Sleep(200 * time.Millisecond)
	if n := h.pub.count("op-1", agentv1.StatusSucceeded); n != 0 {
		t.Fatal("an unsaved result was sent")
	}
	h.writable(true)
	if result := h.pub.waitFor(t, "op-1", agentv1.StatusSucceeded); string(result.Output) != `{"x":1}` {
		t.Fatalf("result = %+v", result)
	}
	if g.runs.Load() != 1 {
		t.Fatalf("runs = %d", g.runs.Load())
	}
}

func TestStartThatCannotBeSaved(t *testing.T) {
	skipAsRoot(t)
	for name, expires := range map[string]time.Duration{"runs later": time.Minute, "expires": 300 * time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			g := newGated()
			h := g.harness(t)
			// The only worker is busy while the second command is accepted.
			h.handle(request("first", "test.gated", `{}`))
			<-g.started
			cmd := request("second", "test.gated", `{}`)
			cmd.ExpiresAt = time.Now().UTC().Add(expires)
			h.handle(cmd)
			h.writable(false)
			t.Cleanup(func() { h.writable(true) })
			close(g.release)
			time.Sleep(500 * time.Millisecond)
			if g.runs.Load() != 1 {
				t.Fatal("ran without a saved start")
			}
			h.writable(true)
			if expires == time.Minute {
				h.pub.waitFor(t, "second", agentv1.StatusSucceeded)
				return
			}
			if result := h.pub.waitFor(t, "second", agentv1.StatusRejected); result.Code != agentv1.CodeExpired || g.runs.Load() != 1 {
				t.Fatalf("result = %+v, runs = %d", result, g.runs.Load())
			}
		})
	}
}

func TestShutdownWhileSavingFailsIsBounded(t *testing.T) {
	skipAsRoot(t)
	g := newGated()
	h := g.harness(t)
	h.handle(request("op-1", "test.gated", `{}`))
	<-g.started
	h.handle(request("op-2", "test.gated", `{}`))
	h.writable(false)
	t.Cleanup(func() { h.writable(true) })
	close(g.release)
	time.Sleep(200 * time.Millisecond)
	began := time.Now()
	h.stop()
	if elapsed := time.Since(began); elapsed > 3*time.Second {
		t.Fatalf("shutdown took %s", elapsed)
	}
	h.writable(true)
	store, err := state.Open(h.path)
	if err != nil {
		t.Fatal(err)
	}
	h.store = store
	h.start()
	if result := h.pub.waitFor(t, "op-1", agentv1.StatusUnknown); result.Code != agentv1.CodeAgentRestarted {
		t.Fatalf("code = %s", result.Code)
	}
	h.pub.waitFor(t, "op-2", agentv1.StatusSucceeded)
	if g.runs.Load() != 2 {
		t.Fatalf("runs = %d, want each operation once", g.runs.Load())
	}
}

// blockingForwarder holds a run until released, then answers as forwarder does.
type blockingForwarder struct {
	Forwarder
	started, release chan struct{}
}

func (f blockingForwarder) Forward(ctx context.Context, envelope []byte, task string, secrets []byte) (agentv1.ExecReply, error) {
	f.started <- struct{}{}
	<-f.release
	return f.Forwarder.Forward(ctx, envelope, task, secrets)
}

func TestUnsavedCatalogRunIsCountedOnce(t *testing.T) {
	skipAsRoot(t)
	c := newConvergence(t, true)
	c.fwd.reply.Output = json.RawMessage(`{"items":[{"id":"motd","type":"file","status":"changed","hostMayHaveChanged":true}]}`)
	blocking := blockingForwarder{Forwarder: c.fwd, started: make(chan struct{}, 1), release: make(chan struct{})}
	c.stop()
	c.opts.Privileged = blocking
	c.start()
	c.install(signedCatalog(t, nil))
	c.clock.Advance(time.Hour)
	c.disp.runDue(context.Background())
	<-blocking.started
	c.writable(false)
	t.Cleanup(func() { c.writable(true) })
	close(blocking.release)
	time.Sleep(200 * time.Millisecond)
	c.writable(true)
	c.settle()
	for _, catalog := range c.doc().Catalogs {
		if catalog.ChangedRuns != 1 || catalog.FailedRuns != 0 {
			t.Fatalf("catalog = %+v", catalog)
		}
		return
	}
	t.Fatal("no catalog")
}

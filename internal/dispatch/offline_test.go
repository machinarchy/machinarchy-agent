package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/capabilities"
	"github.com/machinarchy/machinarchy-agent/internal/state"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

func queuedOp(id string, expiry time.Time) *state.Operation {
	return &state.Operation{OperationID: id, Capability: "test.echo", Input: json.RawMessage(`{}`), TimeoutMillis: 1000,
		ExpiresAt: expiry, Phase: state.PhaseQueued, AcceptedAt: catalogEpoch}
}

func (c *convergence) restartOffline() {
	c.stop()
	c.opts.Offline = true
	c.start()
}

func TestOfflineStartRunsOnlyCatalogsAndSendsNothing(t *testing.T) {
	c := newConvergence(t, true)
	c.registry = capabilities.NewStatic(map[string]capabilities.Capability{"test.echo": echo})
	c.opts.QueueSize = 2
	c.install(signedCatalog(t, nil))
	c.stop()
	sent := len(c.pub.results)
	// A full queue of commands accepted before the restart, one of them expired.
	if err := c.store.Update(func(doc *state.Document) error {
		doc.Operations["held"] = queuedOp("held", time.Now().Add(time.Hour))
		doc.Operations["stale"] = queuedOp("stale", time.Now().Add(-time.Hour))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	c.restartOffline()
	c.runs(1) // held commands do not take the room of catalog runs
	time.Sleep(3 * c.opts.RepublishInterval)
	for _, id := range []string{"held", "stale"} {
		if op := c.doc().Operations[id]; op.Phase != state.PhaseQueued {
			t.Fatalf("%s is %s before a renewal", id, op.Phase)
		}
	}
	if n := len(c.pub.results); n != sent {
		t.Fatalf("%d results were sent while offline", n-sent)
	}
	c.disp.Release(context.Background())
	c.pub.waitFor(t, "held", agentv1.StatusSucceeded)
	if r := c.pub.waitFor(t, "stale", agentv1.StatusRejected); r.Code != agentv1.CodeExpired {
		t.Fatalf("stale = %+v", r)
	}
}

func TestOfflineStartSendsNothingAtShutdown(t *testing.T) {
	c := newConvergence(t, true)
	c.restartOffline()
	c.install(signedCatalog(t, nil))
	sent := len(c.pub.results)
	c.runs(1)
	c.stop()
	if n := len(c.pub.results); n != sent {
		t.Fatalf("%d results were sent", n-sent)
	}
}

func TestForgetIdentityStopsEverything(t *testing.T) {
	c := newConvergence(t, true)
	c.install(signedCatalog(t, nil))
	c.stop()
	if err := c.store.Update(func(doc *state.Document) error {
		doc.Operations["queued"] = queuedOp("queued", catalogEpoch.Add(time.Hour))
		running := queuedOp("running", catalogEpoch.Add(time.Hour))
		running.Phase = state.PhaseRunning
		doc.Operations["running"] = running
		ForgetIdentity(doc, false, catalogEpoch)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	doc := c.doc()
	if doc.Identity != nil || len(doc.Catalogs) != 0 {
		t.Fatalf("identity or catalogs kept: %+v %+v", doc.Identity, doc.Catalogs)
	}
	for id, want := range map[string]agentv1.OperationStatus{"queued": agentv1.StatusCancelled, "running": agentv1.StatusUnknown} {
		if r := doc.Operations[id].Result; r == nil || r.Status != want || r.AgentID != "agent-1" {
			t.Fatalf("%s = %+v", id, r)
		}
	}
}

func TestNothingStartsOnceTheIdentityIsForgotten(t *testing.T) {
	c := newConvergence(t, true)
	c.stop()
	c.start() // bound to the stored identity
	if err := c.store.Update(func(doc *state.Document) error { ForgetIdentity(doc, true, catalogEpoch); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := c.disp.Handle(context.Background(), request("late", "test.echo", `{}`)); !errors.Is(err, ErrNotAccepting) {
		t.Fatalf("Handle = %v", err)
	}
	if err := c.store.Update(func(doc *state.Document) error {
		doc.Operations["raced"] = queuedOp("raced", catalogEpoch.Add(time.Hour))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	c.disp.execute(context.Background(), "raced")
	if op := c.doc().Operations["raced"]; op.Phase != state.PhaseQueued {
		t.Fatalf("operation started: %+v", op)
	}
}

// A controller that refuses the results of a previous identity must not block
// the results of the current one.
func TestResultsOfAPreviousIdentityAreSentLast(t *testing.T) {
	h := newHarness(t, capabilities.NewStatic(map[string]capabilities.Capability{}), func(o *Options) { o.RepublishInterval = time.Hour })
	h.stop()
	done := func(id, agentID string) *state.Operation {
		return &state.Operation{OperationID: id, Phase: state.PhaseDone, AcceptedAt: catalogEpoch, ExpiresAt: catalogEpoch.Add(time.Hour),
			Result: &agentv1.Result{OperationID: id, AgentID: agentID, Status: agentv1.StatusSucceeded}}
	}
	if err := h.store.Update(func(doc *state.Document) error {
		for _, id := range []string{"a", "b", "c"} {
			doc.Operations["old-"+id] = done("old-"+id, "agent-0")
			doc.Operations["new-"+id] = done("new-"+id, "agent-1")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h.disp.publishPending(context.Background())
	var order []string
	for _, r := range h.pub.results {
		order = append(order, r.AgentID)
	}
	want := []string{"agent-1", "agent-1", "agent-1", "agent-0", "agent-0", "agent-0"}
	if !slices.Equal(order, want) {
		t.Fatalf("order = %v", order)
	}
}

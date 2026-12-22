package dispatch

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/capabilities"
	"github.com/machinarchy/machinarchy-agent/internal/state"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// within fails the test if f blocks.
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s blocked", what)
	}
}

func TestCancelledOperationsGiveTheirPlaceBack(t *testing.T) {
	started := make(chan struct{}, 1)
	blocking := capabilities.Func(func(ctx context.Context, _ json.RawMessage) (json.RawMessage, error) {
		started <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	})
	h := newHarness(t, capabilities.NewStatic(map[string]capabilities.Capability{"test.block": blocking}),
		func(o *Options) { o.Workers = 1 })
	h.handle(request("running", "test.block", `{}`))
	<-started
	within(t, "queueing and cancelling", func() {
		for i := range 8 {
			id := fmt.Sprintf("op-%d", i)
			for _, cmd := range []agentv1.Command{request(id, "test.block", `{}`), control(agentv1.CommandOperationCancel, id)} {
				if err := h.disp.Handle(context.Background(), cmd); err != nil {
					t.Error(err)
				}
			}
			if queued, running := h.disp.Stats(); queued != 0 || running != 1 {
				t.Errorf("Stats() = %d, %d, want 0, 1", queued, running)
			}
		}
		if err := h.disp.Handle(context.Background(), control(agentv1.CommandOperationCancel, "running")); err != nil {
			t.Error(err)
		}
	})
	h.pub.waitFor(t, "running", agentv1.StatusCancelled)
}

func TestReplacedAndRemovedCatalogsGiveTheirPlaceBack(t *testing.T) {
	c := newConvergence(t, true)
	// Every worker waits for the forwarder, so later runs stay queued.
	block := make(chan struct{})
	c.fwd.block = block
	release := sync.OnceFunc(func() { close(block) })
	t.Cleanup(release)
	catalog := func(id, assignment string, revision int64) []byte {
		return signedCatalog(t, func(c *agentv1.Catalog) { c.CatalogID, c.AssignmentID, c.Revision = id, assignment, revision })
	}
	within(t, "scheduling, replacing and removing", func() {
		for i := range c.opts.Workers {
			c.install(catalog(fmt.Sprintf("busy-%d", i), fmt.Sprintf("busy-%d", i), 1))
		}
		c.disp.runDue()
		for len(c.fwd.calls()) < c.opts.Workers {
			time.Sleep(2 * time.Millisecond)
		}
		for i := range 2 * c.opts.QueueSize {
			id := fmt.Sprintf("cat-%d", i)
			c.install(catalog(id, "replaced", int64(i+1)))
			c.disp.runDue()
			c.install(catalog(id+"-removed", "removed", int64(i+1)))
			c.disp.runDue()
			remove := json.RawMessage(fmt.Sprintf(`{"catalog_id":%q}`, id+"-removed"))
			if r := c.command(agentv1.CommandCatalogRemove, remove); r.Status != agentv1.StatusSucceeded {
				t.Errorf("remove = %+v", r)
			}
			if queued, _ := c.disp.Stats(); queued != 1 {
				t.Errorf("round %d: %d queued, want the run of the current catalog only", i, queued)
			}
		}
	})
	release()
	c.settle()
}

func TestQueueIsFirstInFirstOutAcrossARestart(t *testing.T) {
	var mu sync.Mutex
	var order []string
	record := capabilities.Func(func(_ context.Context, in json.RawMessage) (json.RawMessage, error) {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, string(in))
		return in, nil
	})
	h := newHarness(t, capabilities.NewStatic(map[string]capabilities.Capability{"test.record": record}),
		func(o *Options) { o.Workers = 1 })
	h.stop()
	now := time.Now().UTC()
	want := []string{`{"n":3}`, `{"n":2}`, `{"n":1}`, `{"n":0}`}
	if err := h.store.Update(func(doc *state.Document) error {
		for i, input := range want {
			id := fmt.Sprintf("op-%d", len(want)-i)
			doc.Operations[id] = &state.Operation{OperationID: id, Capability: "test.record", Input: json.RawMessage(input),
				TimeoutMillis: 1000, ExpiresAt: now.Add(time.Minute), Phase: state.PhaseQueued, AcceptedAt: now.Add(time.Duration(i) * time.Millisecond)}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h.start()
	for i := range want {
		h.pub.waitFor(t, fmt.Sprintf("op-%d", i+1), agentv1.StatusSucceeded)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(order, want) {
		t.Fatalf("ran %v, want %v", order, want)
	}
}

func TestMoreOperationsThanWorkersAllRun(t *testing.T) {
	h := newHarness(t, capabilities.NewStatic(map[string]capabilities.Capability{"test.echo": echo}),
		func(o *Options) { o.Workers, o.QueueSize = 4, 16 })
	for range 3 { // the workers go idle between the rounds
		var ids []string
		for range 12 {
			id := fmt.Sprintf("op-%d", commandSeq.Add(1))
			ids = append(ids, id)
			h.handle(request(id, "test.echo", `{}`))
		}
		for _, id := range ids {
			h.pub.waitFor(t, id, agentv1.StatusSucceeded)
		}
	}
}

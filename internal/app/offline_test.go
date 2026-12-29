package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/config"
	"github.com/machinarchy/machinarchy-agent/internal/state"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

func converging(c *config.Config) { c.LocalConvergence = true }

// enrolled enrols an agent, stops it and stores two catalogs for it: one valid
// and one expired. It returns the agent ID.
func (e *env) enrolled() string {
	e.t.Helper()
	first := e.start(e.config(converging))
	agentID := e.waitServing(e.t)
	if err := first.stop(e.t); err != nil {
		e.t.Fatal(err)
	}
	now := time.Now().UTC()
	input := json.RawMessage(fmt.Sprintf(`{"fingerprintKey":%q,"items":[{"id":"motd","type":"file","spec":{}}]}`,
		base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, configv1.FingerprintKeyBytes))))
	catalog := func(name string, expires time.Time) *state.Catalog {
		envelope, err := agentv1.Seal(e.controller.Key, agentv1.KindCatalog, &agentv1.Catalog{
			ProtocolVersion: agentv1.ProtocolVersion, CatalogID: "cat-" + name, AgentID: agentID, HostID: "host-" + agentID,
			AssignmentID: name, Revision: 1, IssuedAt: expires.Add(-time.Hour), ExpiresAt: expires,
			IntervalSeconds: 600, TimeoutMillis: 1000, Input: input,
		})
		if err != nil {
			e.t.Fatal(err)
		}
		return &state.Catalog{CatalogID: "cat-" + name, AssignmentID: name, HostID: "host-" + agentID, Revision: 1,
			ExpiresAt: expires, TimeoutMillis: 1000, IntervalSeconds: 600, Envelope: envelope, InstalledAt: now}
	}
	e.update(func(doc *state.Document) {
		doc.Catalogs["valid"] = catalog("valid", now.Add(30*time.Minute))
		doc.Catalogs["expired"] = catalog("expired", now.Add(-time.Minute))
	})
	return agentID
}

// update changes the state file of a stopped agent.
func (e *env) update(change func(*state.Document)) {
	e.t.Helper()
	store, err := state.Open(e.stateFile)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := store.Update(func(doc *state.Document) error { change(doc); return nil }); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) document() state.Document {
	e.t.Helper()
	store, err := state.Open(e.stateFile)
	if err != nil {
		e.t.Fatal(err)
	}
	return store.Snapshot()
}

func catalogRuns(doc state.Document) map[string]*state.Operation {
	runs := map[string]*state.Operation{}
	for _, op := range doc.Operations {
		if op.CatalogID != "" {
			runs[op.CatalogID] = op
		}
	}
	return runs
}

func (e *env) eventually(what string, ok func(state.Document) bool) {
	e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !ok(e.document()) {
		if time.Now().After(deadline) {
			e.t.Fatal("timed out waiting for " + what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// exited waits for the agent to end by itself.
func (r *running) exited(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		r.cancel = nil
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("agent did not stop")
		return nil
	}
}

func (e *env) awaitCatalogResult(catalogID string) agentv1.Result {
	e.t.Helper()
	ctx := timeout(e.t, 90*time.Second)
	for {
		select {
		case result := <-e.controller.Results():
			if result.CatalogID == catalogID {
				return result
			}
		case <-ctx.Done():
			e.t.Fatal("no result of the catalog run")
		}
	}
}

func TestOfflineRestartRunsDueCatalogs(t *testing.T) {
	e := newEnv(t)
	agentID := e.enrolled()
	e.controller.Stop()
	e.start(e.config(converging))
	e.eventually("a catalog run while offline", func(doc state.Document) bool {
		op := catalogRuns(doc)["cat-valid"]
		return op != nil && op.Phase == state.PhaseDone
	})
	doc := e.document()
	if runs := catalogRuns(doc); len(runs) != 1 || runs["cat-valid"].ResultAcked {
		t.Fatalf("runs = %+v", runs)
	}
	if doc.Identity == nil || len(doc.Catalogs) != 1 {
		t.Fatalf("identity %+v, catalogs %+v", doc.Identity, doc.Catalogs)
	}
	if err := e.controller.Resume(); err != nil {
		t.Fatal(err)
	}
	// The result made offline is delivered, and commands are taken again.
	e.awaitCatalogResult("cat-valid")
	ctx := timeout(t, 90*time.Second)
	op, err := e.controller.Request(ctx, agentID, agentv1.CapabilityRuntimeInfo, map[string]any{}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.controller.Await(ctx, op, agentv1.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
}

func TestRevocationAfterOfflineRestartStopsTheAgent(t *testing.T) {
	e := newEnv(t)
	e.enrolled()
	e.controller.Stop()
	e.controller.RevokeRenewals.Store(true)
	r := e.start(e.config(func(c *config.Config) { converging(c); c.EnrollmentToken = "" }))
	e.eventually("a catalog run while offline", func(doc state.Document) bool { return len(catalogRuns(doc)) == 1 })
	if err := e.controller.Resume(); err != nil {
		t.Fatal(err)
	}
	if err := r.exited(t); !errors.Is(err, ErrReenrollmentRequired) {
		t.Fatalf("Run() = %v", err)
	}
	if doc := e.document(); doc.Identity != nil || len(doc.Catalogs) != 0 {
		t.Fatalf("identity %+v, catalogs %+v", doc.Identity, doc.Catalogs)
	}
}

// A controller that answers at start and rejects the agent gets no run.
func TestRevokedAgentRunsNothingWhenTheControllerAnswers(t *testing.T) {
	e := newEnv(t)
	e.enrolled()
	e.controller.RevokeRenewals.Store(true)
	r := e.start(e.config(func(c *config.Config) { converging(c); c.EnrollmentToken = "" }))
	if err := r.exited(t); !errors.Is(err, ErrReenrollmentRequired) {
		t.Fatalf("Run() = %v", err)
	}
	if doc := e.document(); len(catalogRuns(doc)) != 0 || len(doc.Catalogs) != 0 {
		t.Fatalf("runs %+v, catalogs %+v", catalogRuns(doc), doc.Catalogs)
	}
}

func TestOfflineRestartReenrolsWithTheToken(t *testing.T) {
	e := newEnv(t)
	agentID := e.enrolled()
	e.controller.Stop()
	e.controller.RevokeRenewals.Store(true)
	e.start(e.config(converging))
	e.eventually("a catalog run while offline", func(doc state.Document) bool { return len(catalogRuns(doc)) == 1 })
	before := e.document().Identity.LeaseID
	if err := e.controller.Resume(); err != nil {
		t.Fatal(err)
	}
	e.eventually("a new registration", func(doc state.Document) bool {
		return doc.Identity != nil && doc.Identity.LeaseID != before
	})
	e.controller.RevokeRenewals.Store(false)
	if n := len(e.document().Catalogs); n != 0 {
		t.Fatalf("%d catalogs survived the rejected identity", n)
	}
	// What was recorded under the rejected identity is dropped: its key is
	// gone, so the controller would refuse it (ADR-134 §6 of the controller).
	doc := e.document()
	if doc.Identity.AgentID == agentID || len(catalogRuns(doc)) != 0 {
		t.Fatalf("identity %+v, runs %+v", doc.Identity, catalogRuns(doc))
	}
	ctx := timeout(t, 60*time.Second)
	op, err := e.controller.Request(ctx, doc.Identity.AgentID, agentv1.CapabilityRuntimeInfo, map[string]any{}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.controller.Await(ctx, op, agentv1.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
}

func TestPermanentRenewalErrorKeepsIdentityAndCatalogs(t *testing.T) {
	e := newEnv(t)
	e.enrolled()
	e.controller.Stop()
	e.controller.RenewError.Store(&agentv1.Error{Code: "unsupported_protocol_version"})
	r := e.start(e.config(converging))
	e.eventually("a catalog run while offline", func(doc state.Document) bool { return len(catalogRuns(doc)) == 1 })
	if err := e.controller.Resume(); err != nil {
		t.Fatal(err)
	}
	if err := r.exited(t); err == nil || !strings.Contains(err.Error(), "unsupported_protocol_version") {
		t.Fatalf("Run() = %v", err)
	}
	if doc := e.document(); doc.Identity == nil || len(doc.Catalogs) != 1 {
		t.Fatalf("identity %+v, catalogs %+v", doc.Identity, doc.Catalogs)
	}
}

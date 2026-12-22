package dispatch

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/capabilities"
	"github.com/machinarchy/machinarchy-agent/internal/state"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// The state store prunes by the real clock, so the test clock starts there.
var catalogEpoch = time.Now().UTC().Truncate(time.Second)

type clock struct{ now atomic.Int64 }

func (c *clock) Now() time.Time          { return time.Unix(0, c.now.Load()).UTC() }
func (c *clock) Set(t time.Time)         { c.now.Store(t.UnixNano()) }
func (c *clock) Advance(d time.Duration) { c.now.Add(int64(d)) }

func controllerKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
}

func applyInput(secret bool) json.RawMessage {
	key := base64.StdEncoding.EncodeToString(make([]byte, configv1.FingerprintKeyBytes))
	secrets := ""
	if secret {
		salt := base64.StdEncoding.EncodeToString([]byte("salt-salt-salt-1"))
		secrets = fmt.Sprintf(`,"secrets":[{"id":"0b6c2a8e-1f4d-4c3a-9a51-7d2e8f90ab12","version":1,"salt":%q,"digest":"sha256:%x"}]`, salt, sha256.Sum256([]byte("x")))
	}
	return json.RawMessage(fmt.Sprintf(`{"fingerprintKey":%q,"items":[{"id":"motd","type":"file","spec":{}}]%s}`,
		key, secrets))
}

func signedCatalog(t *testing.T, mutate func(*agentv1.Catalog)) []byte {
	t.Helper()
	catalog := agentv1.Catalog{
		ProtocolVersion: 1, CatalogID: "cat-1", AgentID: "agent-1", HostID: "host-1", AssignmentID: "asg-1", Revision: 1,
		IssuedAt: catalogEpoch, ExpiresAt: catalogEpoch.Add(6 * time.Hour), IntervalSeconds: 600, TimeoutMillis: 60000, Input: applyInput(false),
	}
	if mutate != nil {
		mutate(&catalog)
	}
	raw, err := agentv1.Seal(controllerKey(), agentv1.KindCatalog, &catalog)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

type convergence struct {
	*harness
	clock *clock
	fwd   *forwarder
	n     int
}

func newConvergence(t *testing.T, enabled bool) *convergence {
	t.Helper()
	c := &clock{}
	c.Set(catalogEpoch)
	fwd := &forwarder{}
	zero := 0
	fwd.reply = agentv1.ExecReply{State: agentv1.ExecStateExited, ExitCode: &zero, Output: json.RawMessage(`{"items":[{"id":"motd","type":"file","status":"unchanged","hostMayHaveChanged":false}]}`)}
	h := newHarness(t, capabilities.NewStatic(map[string]capabilities.Capability{}), func(o *Options) {
		o.Now, o.Privileged = c.Now, fwd
		o.LocalConvergence, o.ControllerKeys = enabled, []ed25519.PublicKey{controllerKey().Public().(ed25519.PublicKey)}
		o.QueueSize = 8
		o.ScheduleTick = time.Hour // the tests drive the scheduler
	})
	if err := h.store.Update(func(doc *state.Document) error {
		doc.Identity = &state.Identity{AgentID: "agent-1", HostID: "host-1", LeaseID: "lease-1", LeaseExpiresAt: catalogEpoch.Add(time.Hour), HeartbeatIntervalMillis: 1000}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return &convergence{harness: h, clock: c, fwd: fwd}
}

func (c *convergence) command(kind agentv1.CommandType, input []byte) agentv1.Result {
	c.t.Helper()
	c.n++
	id := fmt.Sprintf("c%d", c.n)
	cmd := agentv1.Command{ProtocolVersion: 1, CommandID: id, AgentID: "agent-1", Type: kind, IssuedAt: c.clock.Now(),
		ExpiresAt: c.clock.Now().Add(5 * time.Minute), OperationID: id, Input: input}
	if err := c.disp.HandleEnvelope(context.Background(), cmd, nil); err != nil {
		c.t.Fatal(err)
	}
	// The result is durable once the command is handled.
	op := c.store.Snapshot().Operations[id]
	if op == nil || op.Result == nil {
		c.t.Fatalf("no result for %s", id)
	}
	return *op.Result
}

func (c *convergence) install(raw []byte) agentv1.Result {
	return c.command(agentv1.CommandCatalogInstall, raw)
}

// runs triggers the scheduler and waits until the forwarder has seen n runs.
func (c *convergence) runs(n int) {
	c.t.Helper()
	c.disp.runDue()
	deadline := time.Now().Add(2 * time.Second)
	for len(c.fwd.calls()) < n {
		if time.Now().After(deadline) {
			c.t.Fatalf("forwarder saw %d runs, want %d", len(c.fwd.calls()), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	c.settle()
	if got := len(c.fwd.calls()); got != n {
		c.t.Fatalf("forwarder saw %d runs, want %d", got, n)
	}
}

func (c *convergence) doc() state.Document { return c.store.Snapshot() }

// settle waits until every local run that was started has ended.
func (c *convergence) settle() {
	c.t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		busy := false
		for _, op := range c.doc().Operations {
			busy = busy || (op.CatalogID != "" && op.Phase != state.PhaseDone)
		}
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			c.t.Fatal("a local run did not end")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// tick moves the clock and runs what is due, to the end.
func (c *convergence) tick(d time.Duration) {
	c.clock.Advance(d)
	c.disp.runDue()
	c.settle()
}

func TestCatalogIsRefusedUnlessEnabled(t *testing.T) {
	c := newConvergence(t, false)
	r := c.install(signedCatalog(t, nil))
	if r.Status != agentv1.StatusRejected || r.Code != agentv1.CodeLocalConvergenceDisabled || len(c.doc().Catalogs) != 0 {
		t.Fatalf("result = %+v", r)
	}
	c.runs(0)
}

func TestCatalogInstallChecks(t *testing.T) {
	c := newConvergence(t, true)
	other := ed25519.NewKeyFromSeed(append(make([]byte, ed25519.SeedSize-1), 9))
	forged, err := agentv1.Seal(other, agentv1.KindCatalog, &agentv1.Catalog{ProtocolVersion: 1, CatalogID: "cat-9", AgentID: "agent-1", HostID: "host-1",
		AssignmentID: "asg-9", Revision: 1, IssuedAt: catalogEpoch, ExpiresAt: catalogEpoch.Add(time.Hour), IntervalSeconds: 600, TimeoutMillis: 1000, Input: applyInput(false)})
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		raw  []byte
		code string
	}{
		"wrong signer":  {forged, agentv1.CodeInvalidInput},
		"another agent": {signedCatalog(t, func(c *agentv1.Catalog) { c.AgentID = "agent-2" }), agentv1.CodeInvalidInput},
		"another host":  {signedCatalog(t, func(c *agentv1.Catalog) { c.HostID = "host-2" }), agentv1.CodeInvalidInput},
		"already expired": {signedCatalog(t, func(c *agentv1.Catalog) {
			c.IssuedAt, c.ExpiresAt = catalogEpoch.Add(-2*time.Hour), catalogEpoch.Add(-time.Hour)
		}), agentv1.CodeExpired},
		"secret references": {signedCatalog(t, func(c *agentv1.Catalog) { c.Input = applyInput(true) }), agentv1.CodeCatalogUnusable},
		"input not a task":  {signedCatalog(t, func(c *agentv1.Catalog) { c.Input = json.RawMessage(`{"items":[]}`) }), agentv1.CodeCatalogUnusable},
		"not a catalog":     {[]byte(`{"v":1}`), agentv1.CodeInvalidInput},
	} {
		if r := c.install(test.raw); r.Status != agentv1.StatusRejected || r.Code != test.code {
			t.Errorf("%s: %s %s, want rejected %s", name, r.Status, r.Code, test.code)
		}
	}
	if len(c.doc().Catalogs) != 0 {
		t.Fatal("a refused catalog was kept")
	}
	if r := c.install(signedCatalog(t, nil)); r.Status != agentv1.StatusSucceeded {
		t.Fatalf("install = %+v", r)
	}
	// Redelivery succeeds, an older or equal revision is stale, a newer one replaces.
	if r := c.install(signedCatalog(t, nil)); r.Status != agentv1.StatusSucceeded {
		t.Fatalf("redelivery = %+v", r)
	}
	if r := c.install(signedCatalog(t, func(c *agentv1.Catalog) { c.CatalogID = "cat-old"; c.Revision = 1 })); r.Code != agentv1.CodeCatalogStale {
		t.Fatalf("stale = %+v", r)
	}
	if r := c.install(signedCatalog(t, func(c *agentv1.Catalog) { c.CatalogID = "cat-2"; c.Revision = 2 })); r.Status != agentv1.StatusSucceeded {
		t.Fatalf("replace = %+v", r)
	}
	if held := c.doc().Catalogs["asg-1"]; held == nil || held.CatalogID != "cat-2" || len(c.doc().Catalogs) != 1 {
		t.Fatalf("held = %+v", c.doc().Catalogs)
	}
}

func TestCatalogCountIsBounded(t *testing.T) {
	c := newConvergence(t, true)
	for i := range agentv1.MaxCatalogsPerAgent {
		id := fmt.Sprintf("a%d", i)
		if r := c.install(signedCatalog(t, func(c *agentv1.Catalog) { c.CatalogID, c.AssignmentID = "cat-"+id, id })); r.Status != agentv1.StatusSucceeded {
			t.Fatalf("install %d = %+v", i, r)
		}
	}
	if r := c.install(signedCatalog(t, func(c *agentv1.Catalog) { c.CatalogID, c.AssignmentID = "cat-x", "x" })); r.Code != agentv1.CodeQueueFull {
		t.Fatalf("one too many = %+v", r)
	}
}

func TestCatalogRunsOncePerSlotAndMissedSlotsAreNotMadeUp(t *testing.T) {
	c := newConvergence(t, true)
	c.install(signedCatalog(t, nil))
	c.runs(1)
	envelope := c.fwd.calls()[0]
	if !strings.HasPrefix(envelope, agentv1.TaskConfigApply+" ") {
		t.Fatalf("forwarded %q", envelope)
	}
	c.clock.Advance(time.Minute)
	c.runs(1)                  // same slot
	c.clock.Advance(time.Hour) // the agent was busy or offline for six intervals
	c.runs(2)
	c.runs(2)
	var local int
	for _, op := range c.doc().Operations {
		if op.CatalogID == "cat-1" {
			local++
			if op.Result == nil || op.Result.CatalogID != "cat-1" || op.Result.CatalogRevision != 1 {
				t.Fatalf("result = %+v", op.Result)
			}
		}
	}
	if local != 2 {
		t.Fatalf("%d local runs", local)
	}
}

func TestExpiredCatalogNeverRuns(t *testing.T) {
	c := newConvergence(t, true)
	c.install(signedCatalog(t, func(c *agentv1.Catalog) { c.ExpiresAt = c.IssuedAt.Add(30 * time.Minute) }))
	c.runs(1)
	c.clock.Advance(31 * time.Minute) // offline past the expiry
	c.runs(1)
	if len(c.doc().Catalogs) != 0 {
		t.Fatal("an expired catalog was kept")
	}
	c.clock.Advance(24 * time.Hour)
	c.runs(1)
}

func TestExpiredRunWaitingInTheQueueIsRefused(t *testing.T) {
	c := newConvergence(t, true)
	c.install(signedCatalog(t, func(c *agentv1.Catalog) { c.ExpiresAt = c.IssuedAt.Add(30 * time.Minute) }))
	c.store.Update(func(doc *state.Document) error { //nolint:errcheck // test
		doc.Operations["late"] = &state.Operation{OperationID: "late", Capability: agentv1.TaskConfigApply, Phase: state.PhaseQueued,
			AcceptedAt: catalogEpoch, ExpiresAt: catalogEpoch.Add(time.Minute), Envelope: []byte("x"), CatalogID: "cat-1", CatalogRevision: 1}
		return nil
	})
	c.clock.Advance(time.Hour)
	c.disp.queueMu.Lock()
	c.disp.push("late")
	c.disp.queueMu.Unlock()
	r := c.pub.waitFor(t, "late", agentv1.StatusRejected)
	if r.Code != agentv1.CodeExpired || len(c.fwd.calls()) != 0 {
		t.Fatalf("result = %+v, forwarded %v", r, c.fwd.calls())
	}
}

func TestResultsSurviveAReconnectAndAreAckedOnce(t *testing.T) {
	c := newConvergence(t, true)
	c.install(signedCatalog(t, nil))
	c.pub.fail.Store(true) // offline
	c.runs(1)
	c.pub.fail.Store(false) // reconnected: the same result goes out again, keyed by its operation ID
	var id string
	for k, op := range c.doc().Operations {
		if op.CatalogID != "" {
			id = k
		}
	}
	got := c.pub.waitFor(t, id, agentv1.StatusSucceeded)
	if got.CatalogID != "cat-1" || got.OperationID != id {
		t.Fatalf("result = %+v", got)
	}
	ack := agentv1.Command{ProtocolVersion: 1, CommandID: "ack-1", AgentID: "agent-1", Type: agentv1.CommandResultAck, IssuedAt: c.clock.Now(),
		ExpiresAt: c.clock.Now().Add(time.Minute), OperationID: id}
	if err := c.disp.HandleEnvelope(context.Background(), ack, nil); err != nil {
		t.Fatal(err)
	}
	if !c.doc().Operations[id].ResultAcked {
		t.Fatal("the result is not acknowledged")
	}
}

func TestFailingCatalogIsSuspendedAndStaysSuspendedUntilReplaced(t *testing.T) {
	c := newConvergence(t, true)
	one := 1
	c.fwd.reply = agentv1.ExecReply{State: agentv1.ExecStateExited, ExitCode: &one}
	c.install(signedCatalog(t, nil))
	runs := 0
	for range 40 {
		c.tick(10 * time.Minute)
		runs = len(c.fwd.calls())
		if c.doc().Catalogs["asg-1"].Suspended {
			break
		}
	}
	held := c.doc().Catalogs["asg-1"]
	if !held.Suspended || runs != MaxFailedRuns {
		t.Fatalf("suspended = %v after %d runs", held.Suspended, runs)
	}
	var marked bool
	for _, op := range c.doc().Operations {
		marked = marked || (op.Result != nil && op.Result.CatalogSuspended)
	}
	if !marked {
		t.Fatal("the last result does not say the catalog was suspended")
	}
	c.clock.Advance(3 * time.Hour) // still valid, but suspended
	c.runs(runs)
	now := c.clock.Now()
	if r := c.install(signedCatalog(t, func(c *agentv1.Catalog) {
		c.CatalogID, c.Revision = "cat-2", 2
		c.IssuedAt, c.ExpiresAt = now, now.Add(6*time.Hour)
	})); r.Status != agentv1.StatusSucceeded {
		t.Fatalf("replace = %+v", r)
	}
	if c.doc().Catalogs["asg-1"].Suspended {
		t.Fatal("a new revision stays suspended")
	}
}

func TestFlappingCatalogIsSuspended(t *testing.T) {
	c := newConvergence(t, true)
	zero := 0
	c.fwd.reply = agentv1.ExecReply{State: agentv1.ExecStateExited, ExitCode: &zero,
		Output: json.RawMessage(`{"items":[{"id":"motd","type":"file","status":"changed","hostMayHaveChanged":true}]}`)}
	c.install(signedCatalog(t, nil))
	for range MaxChangedRuns + 2 {
		c.tick(10 * time.Minute)
	}
	if !c.doc().Catalogs["asg-1"].Suspended || len(c.fwd.calls()) != MaxChangedRuns {
		t.Fatalf("suspended = %v after %d runs", c.doc().Catalogs["asg-1"].Suspended, len(c.fwd.calls()))
	}
}

func TestRemovedCatalogStopsRunning(t *testing.T) {
	c := newConvergence(t, true)
	c.install(signedCatalog(t, nil))
	c.runs(1)
	if r := c.command(agentv1.CommandCatalogRemove, []byte(`{"catalog_id":"cat-1"}`)); r.Status != agentv1.StatusSucceeded {
		t.Fatalf("remove = %+v", r)
	}
	c.clock.Advance(time.Hour)
	c.runs(1)
	if r := c.command(agentv1.CommandCatalogRemove, []byte(`{"catalog_id":"cat-1"}`)); r.Status != agentv1.StatusSucceeded {
		t.Fatalf("second remove = %+v", r)
	}
	if r := c.command(agentv1.CommandCatalogRemove, []byte(`{"catalog_id":"a b"}`)); r.Code != agentv1.CodeInvalidInput {
		t.Fatalf("bad remove = %+v", r)
	}
}

func TestCatalogForAnotherHostIsForgottenAfterRebinding(t *testing.T) {
	c := newConvergence(t, true)
	c.install(signedCatalog(t, nil))
	c.store.Update(func(doc *state.Document) error { doc.Identity.HostID = "host-2"; return nil }) //nolint:errcheck // test
	c.runs(0)
	if len(c.doc().Catalogs) != 0 {
		t.Fatal("a catalog of the previous host is still held")
	}
}

func TestUnreportedLocalResultsAreBoundedAndTheGapIsReported(t *testing.T) {
	c := newConvergence(t, true)
	c.install(signedCatalog(t, func(c *agentv1.Catalog) { c.IntervalSeconds = 300; c.TimeoutMillis = 1000 }))
	c.pub.fail.Store(true)
	for range MaxLocalResults + 5 {
		c.tick(5 * time.Minute)
	}
	local, dropped := 0, 0
	for _, op := range c.doc().Operations {
		if op.CatalogID != "" {
			local++
			if op.DroppedResults > dropped {
				dropped = op.DroppedResults
			}
		}
	}
	if local > MaxLocalResults+1 || dropped == 0 {
		t.Fatalf("%d local operations kept, largest reported gap %d", local, dropped)
	}
}

// The root service runs a catalog once per half interval (its replay window),
// and refuses a second run in it. A run that would fall there waits.
func TestRunsNeverShareAReplayWindow(t *testing.T) {
	c := newConvergence(t, true)
	c.install(signedCatalog(t, nil))
	held := c.doc().Catalogs["asg-1"]
	interval, offset := held.IntervalSeconds, held.OffsetSeconds
	width := interval / 2
	// The next start of a slot that is not also the start of a window.
	now := c.clock.Now().Unix()
	boundary := ((now+offset)/interval+1)*interval - offset
	for boundary%width == 0 {
		boundary += interval
	}
	c.clock.Advance(time.Duration(boundary-1-now) * time.Second)
	c.runs(1)
	c.clock.Advance(time.Second) // the next slot, in the same window
	c.runs(1)
	c.clock.Advance(time.Duration(width-boundary%width) * time.Second)
	c.runs(2) // the slot is run late, not lost
}

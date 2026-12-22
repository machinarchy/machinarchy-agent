package dispatch

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/state"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
	"github.com/machinarchy/machinarchy-agent/protocol/configv1"
)

// Local convergence (ADR-0015). The agent keeps controller-signed catalogs and
// re-applies each on a schedule by forwarding it to the root executor service,
// which verifies it again and refuses it after its expiry.
const (
	// MaxLocalResults bounds the local results kept unreported. When a new run
	// would exceed it, the oldest is dropped and the next result reports a gap.
	MaxLocalResults = 32
	// MaxFailedRuns and MaxChangedRuns suspend a catalog: that many runs in a
	// row failed, or that many in a row changed the host (flapping).
	MaxFailedRuns  = 3
	MaxChangedRuns = 6
)

// installCatalog handles catalog.install inside a state update and returns the
// result of the command.
func (d *Dispatcher) installCatalog(doc *state.Document, cmd agentv1.Command, now time.Time) (agentv1.OperationStatus, string) {
	switch {
	case !d.opts.LocalConvergence || len(d.opts.ControllerKeys) == 0:
		return agentv1.StatusRejected, agentv1.CodeLocalConvergenceDisabled
	case doc.Identity == nil:
		return agentv1.StatusRejected, agentv1.CodeInvalidInput
	}
	var catalog agentv1.Catalog
	if err := agentv1.OpenAny(d.opts.ControllerKeys, agentv1.KindCatalog, cmd.Input, agentv1.MaxCommandMessageBytes, &catalog); err != nil {
		return agentv1.StatusRejected, agentv1.CodeInvalidInput
	}
	if err := catalog.ValidateAt(d.opts.AgentID, doc.Identity.HostID, now); err != nil {
		if !catalog.ExpiresAt.After(now) {
			return agentv1.StatusRejected, agentv1.CodeExpired
		}
		return agentv1.StatusRejected, agentv1.CodeInvalidInput
	}
	// Values of secrets are never kept on the host (ADR-0015 D6).
	if input, err := configv1.DecodeCatalogInput(catalog.Input); err != nil || len(input.Secrets) > 0 {
		return agentv1.StatusRejected, agentv1.CodeCatalogUnusable
	}
	existing := doc.Catalogs[catalog.AssignmentID]
	switch {
	case existing != nil && existing.CatalogID == catalog.CatalogID && existing.Revision == catalog.Revision:
		return agentv1.StatusSucceeded, "" // redelivered
	case existing != nil && existing.Revision >= catalog.Revision:
		return agentv1.StatusRejected, agentv1.CodeCatalogStale
	case existing == nil && len(doc.Catalogs) >= agentv1.MaxCatalogsPerAgent:
		return agentv1.StatusRejected, agentv1.CodeQueueFull
	}
	if existing != nil {
		d.cancelQueuedRuns(doc, existing.CatalogID, now)
	}
	doc.Catalogs[catalog.AssignmentID] = &state.Catalog{
		CatalogID: catalog.CatalogID, AssignmentID: catalog.AssignmentID, HostID: catalog.HostID, Revision: catalog.Revision,
		ExpiresAt: catalog.ExpiresAt, TimeoutMillis: catalog.TimeoutMillis,
		IntervalSeconds: catalog.IntervalSeconds, OffsetSeconds: runOffset(d.opts.AgentID, catalog),
		Envelope: append([]byte(nil), cmd.Input...), InstalledAt: now,
	}
	return agentv1.StatusSucceeded, ""
}

// removeCatalog handles catalog.remove. Removing what is not held succeeds.
func (d *Dispatcher) removeCatalog(doc *state.Document, cmd agentv1.Command, now time.Time) (agentv1.OperationStatus, string) {
	var input agentv1.CatalogRemoveInput
	if agentv1.DecodeStrict(cmd.Input, &input) != nil || input.Validate() != nil {
		return agentv1.StatusRejected, agentv1.CodeInvalidInput
	}
	for id, catalog := range doc.Catalogs {
		if catalog.CatalogID == input.CatalogID {
			d.cancelQueuedRuns(doc, catalog.CatalogID, now)
			delete(doc.Catalogs, id)
		}
	}
	return agentv1.StatusSucceeded, ""
}

// cancelQueuedRuns ends the runs of a catalog that have not started. A run
// that started finishes within its own timeout.
func (d *Dispatcher) cancelQueuedRuns(doc *state.Document, catalogID string, now time.Time) {
	for _, op := range doc.Operations {
		if op.CatalogID == catalogID && op.Phase == state.PhaseQueued {
			d.finish(op, agentv1.StatusCancelled, agentv1.CodeCancelled, nil, now)
		}
	}
}

// runOffset spreads the runs of a fleet over the interval.
func runOffset(agentID string, catalog agentv1.Catalog) int64 {
	sum := sha256.Sum256([]byte(agentID + "/" + catalog.AssignmentID))
	// The interval is validated to be positive; the shift keeps the value below 2^63.
	return int64(binary.BigEndian.Uint64(sum[:8])>>1) % catalog.IntervalSeconds
}

func localOperationID(catalogID string, slot int64) string {
	sum := sha256.Sum256([]byte(catalogID))
	return fmt.Sprintf("local-%s-%d", hex.EncodeToString(sum[:8]), slot)
}

// scheduleLocal starts the runs that are due at now and returns their
// operation IDs. A catalog that is expired, suspended, or for another host is
// not run; one that is expired or for another host is also forgotten.
func (d *Dispatcher) scheduleLocal(now time.Time) ([]string, error) {
	var due []string
	err := d.store.Update(func(doc *state.Document) error {
		due = due[:0]
		d.forgetLastRuns(doc)
		for id, catalog := range doc.Catalogs {
			if doc.Identity == nil || catalog.HostID != doc.Identity.HostID || !catalog.ExpiresAt.After(now) {
				d.cancelQueuedRuns(doc, catalog.CatalogID, now)
				delete(doc.Catalogs, id)
				continue
			}
			interval := catalog.IntervalSeconds
			slot := (now.Unix() + catalog.OffsetSeconds) / interval
			// A failed run delays the next ones, run by run.
			if catalog.Suspended || slot < catalog.LastSlot+1+int64(catalog.FailedRuns) {
				continue
			}
			if last, ran := d.lastRuns[catalog.CatalogID]; ran && replayWindow(catalog, last) == replayWindow(catalog, now) {
				continue // the root service would refuse it; a later tick runs it
			}
			// Held commands do not take the room of catalog runs.
			if pending(doc)-d.heldCount() >= d.opts.QueueSize {
				continue // try again at the next tick
			}
			d.makeRoomForResult(doc)
			op := &state.Operation{
				OperationID: localOperationID(catalog.CatalogID, slot), Capability: agentv1.TaskConfigApply,
				TimeoutMillis: catalog.TimeoutMillis, ExpiresAt: minTime(catalog.ExpiresAt, now.Add(time.Duration(interval)*time.Second)),
				Phase: state.PhaseQueued, AcceptedAt: now, Envelope: catalog.Envelope,
				CatalogID: catalog.CatalogID, CatalogRevision: catalog.Revision, DroppedResults: doc.DroppedResults,
			}
			doc.DroppedResults = 0
			doc.Operations[op.OperationID] = op
			catalog.LastSlot = slot
			d.lastRuns[catalog.CatalogID] = now
			due = append(due, op.OperationID)
		}
		return nil
	})
	return due, err
}

func (d *Dispatcher) heldCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.held)
}

// forgetLastRuns drops the run times of catalogs no longer held.
func (d *Dispatcher) forgetLastRuns(doc *state.Document) {
	held := make(map[string]bool, len(doc.Catalogs))
	for _, catalog := range doc.Catalogs {
		held[catalog.CatalogID] = true
	}
	for id := range d.lastRuns {
		if !held[id] {
			delete(d.lastRuns, id)
		}
	}
}

// replayWindow names the window of the root service's replay ledger that t
// falls in: the service runs a catalog once per window (ADR-0015 D5).
func replayWindow(catalog *state.Catalog, t time.Time) string {
	id, _ := (&agentv1.Catalog{CatalogID: catalog.CatalogID, IntervalSeconds: catalog.IntervalSeconds}).RunSlot(t)
	return id
}

// makeRoomForResult drops the oldest unreported local result when the buffer
// is full, and counts it as a gap.
func (d *Dispatcher) makeRoomForResult(doc *state.Document) {
	for {
		var oldest *state.Operation
		count := 0
		for _, op := range doc.Operations {
			if op.CatalogID == "" || op.Phase != state.PhaseDone || op.ResultAcked {
				continue
			}
			count++
			if oldest == nil || op.AcceptedAt.Before(oldest.AcceptedAt) {
				oldest = op
			}
		}
		if count < MaxLocalResults {
			return
		}
		delete(doc.Operations, oldest.OperationID)
		doc.DroppedResults++
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// noteLocalRun updates the failure and flapping counters of the catalog a
// finished run belongs to, and marks its result when the catalog is suspended.
func (d *Dispatcher) noteLocalRun(doc *state.Document, op *state.Operation) {
	var catalog *state.Catalog
	for _, candidate := range doc.Catalogs {
		if candidate.CatalogID == op.CatalogID && candidate.Revision == op.CatalogRevision {
			catalog = candidate
		}
	}
	if catalog == nil || op.Result == nil {
		return // replaced or removed meanwhile
	}
	// A run that waited in the queue reached the root service after it was
	// scheduled.
	if op.StartedAt != nil {
		d.lastRuns[catalog.CatalogID] = *op.StartedAt
	}
	failed, changed := op.Result.Status != agentv1.StatusSucceeded, false
	if !failed {
		var output configv1.TaskOutput
		if agentv1.DecodeStrict(op.Result.Output, &output) != nil {
			failed = true
		}
		for _, item := range output.Items {
			switch item.Status {
			case configv1.StatusFailed, configv1.StatusUnknown:
				failed = true
			case configv1.StatusChanged:
				changed = true
			}
		}
	}
	switch {
	case failed:
		catalog.FailedRuns++
		catalog.ChangedRuns = 0
	case changed:
		catalog.FailedRuns = 0
		catalog.ChangedRuns++
	default:
		catalog.FailedRuns, catalog.ChangedRuns = 0, 0
	}
	if catalog.FailedRuns >= MaxFailedRuns || catalog.ChangedRuns >= MaxChangedRuns {
		catalog.Suspended = true
		op.Result.CatalogSuspended = true
	}
}

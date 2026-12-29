// Package dispatch executes controller commands against the local capability
// registry with bounded concurrency, durable acceptance, crash-safe recovery
// and an at-least-once result outbox.
//
// Guarantees:
//   - A command is processed at most once (replay ledger keyed by command ID).
//   - An operation runs at most once (idempotency by operation ID). If the
//     agent stops while an operation is running, the operation is reported as
//     "unknown" and never re-executed automatically.
//   - Every terminal result is republished until the controller acknowledges it.
package dispatch

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/machinarchy/machinarchy-agent/internal/capabilities"
	"github.com/machinarchy/machinarchy-agent/internal/state"
	"github.com/machinarchy/machinarchy-agent/protocol/agentv1"
)

// ErrNotAccepting is returned while the dispatcher is starting or stopping.
// The caller must not acknowledge the command so it is redelivered.
var ErrNotAccepting = errors.New("dispatcher is not accepting commands")

// Publisher delivers a result to the controller (signing is its concern).
type Publisher interface {
	PublishResult(ctx context.Context, result agentv1.Result) error
}

// Options configures limits and timing.
type Options struct {
	AgentID   string
	Workers   int
	QueueSize int
	// MaxOperationTimeout limits what the agent runs itself, not forwarded tasks.
	MaxOperationTimeout time.Duration
	MaxOutputBytes      int
	ShutdownTimeout     time.Duration
	RepublishInterval   time.Duration
	Now                 func() time.Time
	// Privileged reaches the root executor service; nil refuses privileged
	// operations as privileged_executor_missing.
	Privileged Forwarder
	// Secrets fetches secret values; nil delivers none.
	Secrets SecretSource
	// LocalConvergence lets the agent keep and run catalogs (ADR-0015). It is
	// off by default. ControllerKeys verify the catalogs it is sent.
	LocalConvergence bool
	ControllerKeys   []ed25519.PublicKey
	// ScheduleTick is how often due catalog runs are looked for.
	ScheduleTick time.Duration
	// Offline starts the dispatcher while the controller has not renewed the
	// lease: only catalog runs execute and nothing is sent until Release
	// (ADR-0015 amendment).
	Offline bool
}

// Dispatcher runs operations. Create with New and drive with Run.
type Dispatcher struct {
	opts      Options
	store     *state.Store
	registry  *capabilities.Registry
	publisher Publisher
	logger    *slog.Logger

	// work wakes an idle worker when the queue has something for it.
	work  chan struct{}
	wake  chan struct{}
	ready chan struct{}

	// stopping is closed when Run begins to shut down.
	stopping chan struct{}

	// queueMu makes a state update and the change of the queue that follows
	// from it one step. It is taken before the store and mu.
	queueMu sync.Mutex

	mu        sync.Mutex
	accepting bool
	// queue holds the IDs of the operations that wait for a worker, oldest
	// first.
	queue   []string
	running map[string]*execution
	// unsaved are the operations cancelled while the cancel could not be
	// recorded (a full disk); they must not start meanwhile. Not persisted.
	unsaved map[string]bool
	// held are the commands recovered by an offline start; they wait for
	// Release.
	held []string

	offline atomic.Bool
	// bound is set when the stored identity is this dispatcher's and catalogs
	// are on: once that identity is forgotten, nothing more starts.
	bound bool

	// lastRuns is when each catalog last ran, by catalog ID. It is read and
	// written only inside store.Update, which serialises its callers. It is not
	// persisted: after a restart one run may be refused as replayed.
	lastRuns map[string]time.Time
}

type execution struct {
	cancel        context.CancelFunc
	cancelledByOp bool
}

// New validates options and constructs a dispatcher.
func New(store *state.Store, registry *capabilities.Registry, publisher Publisher, opts Options, logger *slog.Logger) (*Dispatcher, error) {
	switch {
	case store == nil || registry == nil || publisher == nil:
		return nil, errors.New("dispatcher requires a store, registry and publisher")
	case !agentv1.ValidIdentifier(opts.AgentID):
		return nil, errors.New("dispatcher requires a valid agent ID")
	case opts.Workers < 1 || opts.QueueSize < opts.Workers:
		return nil, errors.New("dispatcher requires 1 <= workers <= queue size")
	case opts.MaxOperationTimeout <= 0 || opts.MaxOutputBytes <= 0 || opts.ShutdownTimeout <= 0:
		return nil, errors.New("dispatcher limits must be positive")
	}
	if opts.RepublishInterval <= 0 {
		opts.RepublishInterval = 10 * time.Second
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.ScheduleTick <= 0 {
		opts.ScheduleTick = 30 * time.Second
	}
	if logger == nil {
		logger = slog.Default()
	}
	identity := store.Snapshot().Identity
	d := &Dispatcher{
		opts: opts, store: store, registry: registry, publisher: publisher,
		logger: logger.With("component", "dispatch"),
		work:   make(chan struct{}, 1), wake: make(chan struct{}, 1), ready: make(chan struct{}),
		stopping: make(chan struct{}),
		running:  map[string]*execution{},
		unsaved:  map[string]bool{}, lastRuns: map[string]time.Time{},
		bound: opts.LocalConvergence && identity != nil && identity.AgentID == opts.AgentID,
	}
	d.offline.Store(opts.Offline)
	return d, nil
}

// Release ends an offline start, after the controller renewed the lease: the
// outbox is sent first, then the held commands are queued. Call it before the
// first command is consumed.
func (d *Dispatcher) Release(ctx context.Context) {
	select {
	case <-d.ready:
	case <-ctx.Done():
		return
	}
	d.offline.Store(false)
	d.publishPending(ctx)
	d.queueMu.Lock()
	defer d.queueMu.Unlock()
	d.mu.Lock()
	held := d.held
	d.held = nil
	d.mu.Unlock()
	d.push(held...)
	d.dropFinished()
}

// push appends operations to the queue. It never blocks: how many operations
// can wait is limited when they are accepted. The caller holds queueMu.
func (d *Dispatcher) push(ids ...string) {
	if len(ids) == 0 {
		return
	}
	d.mu.Lock()
	d.queue = append(d.queue, ids...)
	d.mu.Unlock()
	d.signalWork()
}

// pop takes the oldest operation of the queue.
func (d *Dispatcher) pop() (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.queue) == 0 {
		return "", false
	}
	id := d.queue[0]
	d.queue = slices.Delete(d.queue, 0, 1)
	if len(d.queue) > 0 {
		d.signalWork() // one signal wakes one worker: pass it on
	}
	return id, true
}

func (d *Dispatcher) signalWork() {
	select {
	case d.work <- struct{}{}:
	default:
	}
}

// dropFinished removes from the queue the operations that no longer wait, so a
// cancelled one does not keep its place. The caller holds queueMu, so every
// queued ID is in the stored state.
func (d *Dispatcher) dropFinished() {
	d.mu.Lock()
	empty := len(d.queue) == 0
	d.mu.Unlock()
	if empty {
		return
	}
	operations := d.store.Snapshot().Operations
	d.mu.Lock()
	defer d.mu.Unlock()
	d.queue = slices.DeleteFunc(d.queue, func(id string) bool {
		op := operations[id]
		return op == nil || op.Phase != state.PhaseQueued
	})
}

// forgotten reports that the identity this dispatcher runs for is gone.
func (d *Dispatcher) forgotten(doc *state.Document) bool {
	return d.bound && (doc.Identity == nil || doc.Identity.AgentID != d.opts.AgentID)
}

// ForgetIdentity applies a rejected identity inside a state update (ADR-0015
// amendment A4): the identity and all catalogs go, and queued operations are
// cancelled. Operations marked running are left to a live dispatcher; without
// one they are leftovers of a stop and end as unknown.
func ForgetIdentity(doc *state.Document, live bool, now time.Time) {
	if doc.Identity == nil {
		return
	}
	agentID := doc.Identity.AgentID
	for _, op := range doc.Operations {
		switch {
		case op.Phase == state.PhaseQueued:
			finish(agentID, op, agentv1.StatusCancelled, agentv1.CodeCancelled, nil, now)
		case op.Phase == state.PhaseRunning && !live:
			finish(agentID, op, agentv1.StatusUnknown, agentv1.CodeAgentRestarted, nil, now)
		}
	}
	doc.Identity, doc.Catalogs = nil, map[string]*state.Catalog{}
}

// Run recovers persisted operations, executes queued work and publishes
// results until ctx is cancelled, then drains within ShutdownTimeout.
func (d *Dispatcher) Run(ctx context.Context) error {
	if !d.recoverUntilSaved(ctx) {
		return nil
	}
	execCtx, cancelExec := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelExec()
	var workers sync.WaitGroup
	for range d.opts.Workers {
		workers.Add(1)
		go func() {
			defer workers.Done()
			d.worker(execCtx)
		}()
	}
	outboxCtx, stopOutbox := context.WithCancel(context.WithoutCancel(ctx))
	outboxDone := make(chan struct{})
	go func() {
		defer close(outboxDone)
		d.outbox(outboxCtx)
	}()

	scheduleCtx, stopSchedule := context.WithCancel(context.WithoutCancel(ctx))
	scheduleDone := make(chan struct{})
	go func() {
		defer close(scheduleDone)
		if d.opts.LocalConvergence {
			d.scheduler(scheduleCtx)
		}
	}()

	d.setAccepting(true)
	close(d.ready)
	<-ctx.Done()
	d.setAccepting(false)
	stopSchedule()
	<-scheduleDone
	close(d.stopping)

	// Give running operations the shutdown budget, then cancel them. Their
	// results are recorded as unknown because the side effect may be partial.
	finished := make(chan struct{})
	go func() { workers.Wait(); close(finished) }()
	grace := time.NewTimer(d.opts.ShutdownTimeout)
	defer grace.Stop()
	select {
	case <-finished:
	case <-grace.C:
		d.logger.Warn("shutdown budget exhausted; cancelling running operations")
		cancelExec()
		<-finished
	}
	stopOutbox()
	<-outboxDone
	flushCtx, cancelFlush := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelFlush()
	d.publishPending(flushCtx)
	return nil
}

// Ready is closed once recovery has finished and Handle accepts commands.
// Consumers must not pull commands before then.
func (d *Dispatcher) Ready() <-chan struct{} { return d.ready }

// update is store.Update that logs, once it is saved, one line for every task
// the change ended. Which, how long and how it ended only: never the input or
// the output.
func (d *Dispatcher) update(change func(*state.Document) error) error {
	var ended []agentv1.Result
	err := d.store.Update(func(doc *state.Document) error {
		ended = ended[:0]
		done := map[string]bool{}
		for id, op := range doc.Operations {
			done[id] = op.Phase == state.PhaseDone
		}
		if err := change(doc); err != nil {
			return err
		}
		for id, op := range doc.Operations {
			if op.Phase == state.PhaseDone && !done[id] && op.Result != nil {
				ended = append(ended, *op.Result)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, result := range ended {
		attrs := []any{"operation_id", result.OperationID, "capability", result.Capability, "status", result.Status}
		if result.Code != "" {
			attrs = append(attrs, "code", result.Code)
		}
		// A task that never started took no time, and after a restart the time
		// since the start says nothing about it.
		if result.StartedAt != nil && result.CompletedAt != nil && result.Code != agentv1.CodeAgentRestarted {
			attrs = append(attrs, "duration", result.CompletedAt.Sub(*result.StartedAt).Round(time.Millisecond).String())
		}
		d.logger.Info("operation finished", attrs...)
	}
	return nil
}

// Stats returns how many operations wait for a worker and how many run now.
func (d *Dispatcher) Stats() (queued, running int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.queue), len(d.running)
}

func (d *Dispatcher) setAccepting(value bool) {
	d.mu.Lock()
	d.accepting = value
	d.mu.Unlock()
}

// recoverUntilSaved retries recovery while the state file cannot be written
// (a full disk). Nothing runs before it succeeds. It reports false if ctx
// ended first.
func (d *Dispatcher) recoverUntilSaved(ctx context.Context) bool {
	delay := time.Second
	for warned := false; ; warned = true {
		err := d.recover()
		if err == nil {
			return true
		}
		if !warned {
			d.logger.Warn("cannot recover operations; retrying", "error", err)
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(delay):
		}
		delay = min(delay*2, 30*time.Second)
	}
}

// recover converts operations interrupted by a crash and requeues the rest.
func (d *Dispatcher) recover() error {
	d.queueMu.Lock()
	defer d.queueMu.Unlock()
	now := d.opts.Now().UTC()
	var requeue []string
	var accepted map[string]time.Time
	err := d.update(func(doc *state.Document) error {
		requeue, accepted = nil, map[string]time.Time{}
		for _, op := range doc.Operations {
			switch op.Phase {
			case state.PhaseRunning:
				d.finish(op, agentv1.StatusUnknown, agentv1.CodeAgentRestarted, nil, now)
			case state.PhaseQueued:
				if op.CancelRequested {
					d.finish(op, agentv1.StatusCancelled, agentv1.CodeCancelled, nil, now)
				} else {
					requeue = append(requeue, op.OperationID)
					accepted[op.OperationID] = op.AcceptedAt
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	// The oldest first, as before the restart.
	slices.SortFunc(requeue, func(a, b string) int {
		return cmp.Or(accepted[a].Compare(accepted[b]), cmp.Compare(a, b))
	})
	if len(requeue) > d.opts.QueueSize {
		// Cannot happen while QueueSize is unchanged; if it was lowered, the
		// excess is rejected rather than crash-looping the agent.
		excess := requeue[d.opts.QueueSize:]
		requeue = requeue[:d.opts.QueueSize]
		if err := d.update(func(doc *state.Document) error {
			for _, id := range excess {
				d.finish(doc.Operations[id], agentv1.StatusRejected, agentv1.CodeQueueFull, nil, now)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if d.offline.Load() {
		// Only catalog runs execute before the controller is back.
		operations := d.store.Snapshot().Operations
		runs := requeue[:0]
		d.mu.Lock()
		d.held = nil
		for _, id := range requeue {
			if operations[id].CatalogID == "" {
				d.held = append(d.held, id)
			} else {
				runs = append(runs, id)
			}
		}
		d.mu.Unlock()
		requeue = runs
	}
	d.push(requeue...)
	d.notifyOutbox()
	return nil
}

// Handle applies one verified command. It returns nil when the command was
// durably processed (or is a duplicate) and may be acknowledged; any error
// means it must be redelivered.
func (d *Dispatcher) Handle(ctx context.Context, cmd agentv1.Command) error {
	return d.HandleEnvelope(ctx, cmd, nil)
}

// HandleEnvelope is Handle with the signed envelope cmd came in, which a
// privileged operation needs.
func (d *Dispatcher) HandleEnvelope(ctx context.Context, cmd agentv1.Command, envelope []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	accepting := d.accepting
	d.mu.Unlock()
	if !accepting {
		return ErrNotAccepting
	}
	if cmd.AgentID != d.opts.AgentID {
		return errors.New("command addressed to another agent")
	}
	now := d.opts.Now().UTC()
	var enqueue string
	var cancelRunning bool
	var cancelTarget bool // a cancel names an unfinished operation
	var notice *agentv1.Result
	d.queueMu.Lock()
	err := d.update(func(doc *state.Document) error {
		enqueue, cancelRunning, cancelTarget, notice = "", false, false, nil
		if d.forgotten(doc) {
			return ErrNotAccepting
		}
		if _, seen := doc.SeenCommands[cmd.CommandID]; seen {
			return errDuplicate
		}
		doc.SeenCommands[cmd.CommandID] = cmd.ExpiresAt
		op := doc.Operations[cmd.OperationID]
		switch cmd.Type {
		case agentv1.CommandOperationRequest:
			if op != nil {
				// A waiting privileged operation keeps its envelope, not its input.
				if op.Capability != cmd.Capability || (len(op.Envelope) == 0 && string(op.Input) != string(cmd.Input)) {
					d.logger.Warn("operation ID reused with different content; ignoring", "operation_id", cmd.OperationID)
				}
				return nil // idempotent redelivery; the outbox republishes any result
			}
			op = &state.Operation{
				OperationID: cmd.OperationID, Capability: cmd.Capability, Input: cmd.Input,
				TimeoutMillis: cmd.TimeoutMillis, ExpiresAt: cmd.ExpiresAt, Phase: state.PhaseQueued, AcceptedAt: now,
			}
			doc.Operations[op.OperationID] = op
			if code := d.admit(op, cmd, envelope); code != "" {
				d.finish(op, agentv1.StatusRejected, code, nil, now)
				return nil
			}
			if pending(doc) > d.opts.QueueSize || privilegedBytes(doc) > maxPendingPrivileged {
				d.finish(op, agentv1.StatusRejected, agentv1.CodeQueueFull, nil, now)
				return nil
			}
			enqueue = op.OperationID
			notice = &agentv1.Result{ProtocolVersion: agentv1.ProtocolVersion, AgentID: d.opts.AgentID, OperationID: op.OperationID,
				Capability: op.Capability, Status: agentv1.StatusAccepted, AcceptedAt: now}
		case agentv1.CommandCatalogInstall, agentv1.CommandCatalogRemove:
			if op != nil {
				return nil // redelivered
			}
			op = &state.Operation{OperationID: cmd.OperationID, Phase: state.PhaseQueued, AcceptedAt: now, ExpiresAt: cmd.ExpiresAt}
			doc.Operations[op.OperationID] = op
			var status agentv1.OperationStatus
			var code string
			if cmd.Type == agentv1.CommandCatalogInstall {
				op.Capability = agentv1.CapabilityCatalogInstall
				status, code = d.installCatalog(doc, cmd, now)
			} else {
				op.Capability = agentv1.CapabilityCatalogRemove
				status, code = d.removeCatalog(doc, cmd, now)
			}
			d.finish(op, status, code, nil, now)
		case agentv1.CommandOperationCancel:
			if op == nil || op.Phase == state.PhaseDone {
				return nil
			}
			op.CancelRequested, cancelTarget = true, true
			if op.Phase == state.PhaseQueued {
				d.finish(op, agentv1.StatusCancelled, agentv1.CodeCancelled, nil, now)
			} else {
				cancelRunning = true
			}
		case agentv1.CommandResultAck:
			if op != nil && op.Phase == state.PhaseDone {
				op.ResultAcked = true
				op.Result.Output = nil // no longer needed; keeps the state file small
			}
		}
		return nil
	})
	if err == nil {
		if enqueue != "" {
			d.push(enqueue)
		} else {
			d.dropFinished() // a cancel or a catalog command may have ended some
		}
	}
	d.queueMu.Unlock()
	if errors.Is(err, errDuplicate) {
		return nil
	}
	if err != nil {
		// A cancel acts even if it cannot be recorded: a full disk must not
		// keep work running. The error leaves it unacknowledged, so it comes
		// again and is recorded once there is room.
		if cancelTarget {
			d.mu.Lock()
			d.unsaved[cmd.OperationID] = true
			d.stopRunning(cmd.OperationID)
			d.mu.Unlock()
		}
		return fmt.Errorf("persist command %s: %w", cmd.CommandID, err)
	}
	if cancelTarget {
		d.mu.Lock()
		delete(d.unsaved, cmd.OperationID) // recorded now
		if cancelRunning {
			d.stopRunning(cmd.OperationID)
		}
		d.mu.Unlock()
	}
	if notice != nil {
		if err := d.publisher.PublishResult(ctx, *notice); err != nil {
			d.logger.Debug("acceptance notice not delivered; terminal result is durable", "operation_id", notice.OperationID, "error", err)
		}
	}
	d.notifyOutbox()
	return nil
}

var errDuplicate = errors.New("duplicate command")

// stopRunning cancels the execution of an operation, if it has one. The caller
// holds mu.
func (d *Dispatcher) stopRunning(id string) {
	if exec := d.running[id]; exec != nil {
		exec.cancelledByOp = true
		exec.cancel()
	}
}

// pending counts operations that are queued or running.
func pending(doc *state.Document) int {
	n := 0
	for _, op := range doc.Operations {
		if op.Phase != state.PhaseDone {
			n++
		}
	}
	return n
}

func (d *Dispatcher) finish(op *state.Operation, status agentv1.OperationStatus, code string, output json.RawMessage, now time.Time) {
	finish(d.opts.AgentID, op, status, code, output, now)
}

func finish(agentID string, op *state.Operation, status agentv1.OperationStatus, code string, output json.RawMessage, now time.Time) {
	completed := now
	op.Phase = state.PhaseDone
	op.Input, op.Envelope = nil, nil
	op.SecretsCommandID, op.SecretBindings = "", nil
	op.Result = &agentv1.Result{
		ProtocolVersion: agentv1.ProtocolVersion, AgentID: agentID, OperationID: op.OperationID,
		Capability: op.Capability, Status: status, Code: code, Output: output,
		AcceptedAt: op.AcceptedAt, StartedAt: op.StartedAt, CompletedAt: &completed,
		CatalogID: op.CatalogID, CatalogRevision: op.CatalogRevision, DroppedResults: op.DroppedResults,
	}
}

func (d *Dispatcher) worker(execCtx context.Context) {
	for {
		select {
		case <-d.stopping:
			return // the rest stays queued; it is recovered on next start
		default:
		}
		if id, ok := d.pop(); ok {
			d.execute(execCtx, id)
			continue
		}
		select {
		case <-d.stopping:
			return
		case <-d.work:
		}
	}
}

func (d *Dispatcher) execute(execCtx context.Context, id string) {
	// Register before the running transition: a cancel command that observes
	// "running" in the store is then guaranteed to find this execution. The
	// store serializes the two updates, so no interleaving loses the cancel.
	ctx, cancel := context.WithCancel(execCtx)
	defer cancel()
	exec := &execution{cancel: cancel}
	d.mu.Lock()
	d.running[id] = exec
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.running, id)
		delete(d.unsaved, id) // recorded, or lost with this process
		d.mu.Unlock()
	}()

	var op state.Operation
	var start bool
	if !d.save("operation start", id, func(doc *state.Document) error {
		start = false
		current := doc.Operations[id]
		if current == nil || current.Phase != state.PhaseQueued || d.forgotten(doc) {
			return nil
		}
		now := d.opts.Now().UTC()
		d.mu.Lock()
		cancelled := d.unsaved[id]
		d.mu.Unlock()
		if cancelled {
			d.finish(current, agentv1.StatusCancelled, agentv1.CodeCancelled, nil, now)
			return nil
		}
		if !current.ExpiresAt.After(now) {
			d.finish(current, agentv1.StatusRejected, agentv1.CodeExpired, nil, now)
			return nil
		}
		current.Phase, current.StartedAt = state.PhaseRunning, &now
		op, start = *current, true
		return nil
	}) {
		return // still queued on disk; recovered on the next start
	}
	if !start {
		d.notifyOutbox()
		return
	}
	if len(op.Envelope) > 0 {
		d.executePrivileged(execCtx, ctx, exec, op)
		return
	}
	capability, _ := d.registry.Lookup(op.Capability)
	timeout := min(time.Duration(op.TimeoutMillis)*time.Millisecond, d.opts.MaxOperationTimeout)
	runCtx, cancelRun := context.WithTimeout(ctx, timeout)
	output, runErr := safeExecute(runCtx, capability, op.Input)
	deadlineHit := errors.Is(runCtx.Err(), context.DeadlineExceeded)
	cancelRun()
	status, code := agentv1.StatusSucceeded, ""
	d.mu.Lock()
	cancelledByOp := exec.cancelledByOp
	d.mu.Unlock()
	switch {
	case cancelledByOp:
		status, code, output = agentv1.StatusCancelled, agentv1.CodeCancelled, nil
	case deadlineHit:
		status, code, output = agentv1.StatusTimedOut, agentv1.CodeTimedOut, nil
	case execCtx.Err() != nil:
		status, code, output = agentv1.StatusUnknown, agentv1.CodeAgentShutdown, nil
	case capabilities.IsInvalidInput(runErr):
		status, code, output = agentv1.StatusRejected, agentv1.CodeInvalidInput, nil
	case runErr != nil:
		d.logger.Warn("operation failed", "operation_id", id, "capability", op.Capability, "error", runErr)
		status, code, output = agentv1.StatusFailed, agentv1.CodeExecutionFailed, nil
	case len(output) > d.opts.MaxOutputBytes:
		status, code, output = agentv1.StatusFailed, agentv1.CodeOutputTooLarge, nil
	}
	d.complete(id, status, code, output)
}

// complete records the end of a running operation.
func (d *Dispatcher) complete(id string, status agentv1.OperationStatus, code string, output json.RawMessage) {
	completed := d.opts.Now().UTC()
	change := func(doc *state.Document) error {
		if current := doc.Operations[id]; current != nil && current.Phase == state.PhaseRunning {
			d.finish(current, status, code, output, completed)
			if current.CatalogID != "" {
				d.noteLocalRun(doc, current)
			}
		}
		return nil
	}
	if !d.save("operation result", id, change) {
		// One last attempt. If it fails too, the operation stays "running" on
		// disk and becomes "unknown" on the next start.
		if err := d.update(change); err != nil {
			d.logger.Error("operation result is lost", "operation_id", id, "error", err)
		}
	}
	d.notifyOutbox()
}

// save applies change, trying again every RepublishInterval while the state
// cannot be written (a full disk). The calling worker waits, so at most one
// unsaved change per worker is held. It reports false if the dispatcher stops
// first.
func (d *Dispatcher) save(what, id string, change func(*state.Document) error) bool {
	for warned := false; ; warned = true {
		err := d.update(change)
		if err == nil {
			return true
		}
		if !warned {
			d.logger.Error("cannot record "+what+"; retrying", "operation_id", id, "error", err)
		}
		select {
		case <-d.stopping:
			return false
		case <-time.After(d.opts.RepublishInterval):
		}
		// Both channels may have been ready: never retry after a stop.
		select {
		case <-d.stopping:
			return false
		default:
		}
	}
}

// safeExecute isolates capability panics so one faulty capability cannot
// terminate the agent.
func safeExecute(ctx context.Context, capability capabilities.Capability, input json.RawMessage) (output json.RawMessage, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("capability panicked: %v\n%s", recovered, debug.Stack())
		}
	}()
	return capability.Execute(ctx, input)
}

func (d *Dispatcher) notifyOutbox() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

func (d *Dispatcher) outbox(ctx context.Context) {
	ticker := time.NewTicker(d.opts.RepublishInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.wake:
		case <-ticker.C:
		}
		d.publishPending(ctx)
	}
}

// publishPending sends every unacknowledged terminal result. Delivery is
// at-least-once; the controller must upsert by operation ID. Results of a
// previous identity go last, so a controller that refuses them blocks nothing.
// Nothing is sent after an offline start until Release.
func (d *Dispatcher) publishPending(ctx context.Context) {
	if d.offline.Load() {
		return
	}
	doc := d.store.Snapshot()
	for _, current := range []bool{true, false} {
		for _, op := range doc.Operations {
			if op.Result == nil || op.ResultAcked || (op.Result.AgentID == d.opts.AgentID) != current {
				continue
			}
			if err := d.publisher.PublishResult(ctx, *op.Result); err != nil {
				if ctx.Err() == nil {
					d.logger.Warn("result publish failed; will retry", "operation_id", op.OperationID, "error", err)
				}
				return
			}
		}
	}
}

// scheduler starts the catalog runs that are due, every ScheduleTick.
func (d *Dispatcher) scheduler(ctx context.Context) {
	ticker := time.NewTicker(d.opts.ScheduleTick)
	defer ticker.Stop()
	for {
		d.runDue()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (d *Dispatcher) runDue() {
	d.queueMu.Lock()
	defer d.queueMu.Unlock()
	due, err := d.scheduleLocal(d.opts.Now().UTC())
	if err != nil {
		d.logger.Error("cannot schedule catalog runs", "error", err)
		return
	}
	d.push(due...)
	d.dropFinished() // the runs of an expired catalog were cancelled
	if len(due) > 0 {
		d.notifyOutbox()
	}
}

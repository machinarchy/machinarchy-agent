# ADR-0015: Local convergence from signed catalogs

- Status: Accepted 2026-12-09 (owner, with controller roadmap 71.1; builds on machinarchy ADR-080).
- Date: 2026-12-09
- Amendment: Accepted 2026-12-22 (owner): restart while the controller is
  unreachable (see the last section).

## Context

Machinarchy ADR-080 §2 allows an agent to re-apply configuration on its own only
under rules a later ADR must keep. This is that ADR, for the agent side. The
controller decides, approves and signs; the agent never decides what to apply.

## Decision

1. **Off by default.** `MACHINARCHY_AGENT_LOCAL_CONVERGENCE_ENABLED=true` turns it
   on. Without it `catalog.install` is refused as `local_convergence_disabled`.
   The host's root-executor allow list still has to name `config.apply` for each
   item type and path, as for any apply.
2. **A catalog is its own signed object** (`agentv1.Catalog`, kind `catalog`):
   catalog ID, agent, host, assignment, revision, validity window of at most 24
   hours, interval (5 minutes to 24 hours), per-run timeout and a `config.apply`
   input without fingerprints (D9). It is delivered inside a `catalog.install`
   command and replaced by one of the same assignment with a higher revision.
   `catalog.remove` forgets one. The agent keeps at most 4, and only when the
   signature, agent, host and window check out.
3. **No secrets.** A catalog whose input holds secret bindings is refused
   (`catalog_unusable`) by the agent and by the root service. Values are not
   cached (ADR-080 §2).
4. **Expiry is checked where it matters.** The root executor service opens the
   catalog envelope on every run, with the host's trusted keys, and refuses it
   after `expires_at`. The agent also drops expired catalogs and runs nothing
   for them. Nothing local extends a window. Expiry uses the host clock; a badly
   wrong clock can refuse a valid catalog or, if set back, keep an expired one
   alive. The agent refuses a catalog issued more than two minutes in the future.
5. **Bounded cadence.** The agent starts at most one run per interval, at an
   offset derived from its ID so a fleet does not run at once. Missed intervals
   are not made up. The root service records the run in its replay ledger by
   catalog ID and half-interval slot, so a caller that is not the scheduler gets
   at most two runs per interval. The scheduler itself never starts a run in the
   half-interval slot of the previous one (after installing a catalog, or after
   a late run); it waits for the next slot.
6. **Results carry catalog and revision** (`catalog_id`, `catalog_revision` on
   `Result`, operation ID `local-<hash>-<slot>`). They use the existing outbox,
   republished until acknowledged, so the controller deduplicates by operation
   ID after a reconnect. At most 32 unreported local results are kept; when one
   is dropped, the next result says how many (`dropped_results`): a gap.
7. **Local limits.** After 3 failed runs in a row, or 6 runs in a row that each
   changed the host (flapping), the agent suspends the catalog and says so in
   the result (`catalog_suspended`). After a failure the next runs are delayed
   by one interval per failure. A replacing revision clears the suspension.
8. **Rebinding and revocation.** A catalog of another host is forgotten.
   Revocation, a newer revision and removal reach the agent at its next contact;
   while offline, expiry is the only bound.

9. **No fingerprints in a catalog (amends D2, 2026-12-09).** A planned
   fingerprint is a keyed hash of the state a plan observed, and an apply with
   one refuses with `stale_plan` when the host differs. A catalog carries fixed
   input, so with fingerprints it could only repair drift that recurs in
   exactly the planned state and every other drift would fail. A catalog is the
   approval of a desired state, signed and short-lived, so catalog items carry
   no fingerprint (an item that has one is refused; `configv1.DecodeCatalogInput`)
   and the executor applies them unpinned (`providers.Request.Unpinned`). The
   fingerprint key stays, for the fingerprints that results report. Pushed
   applies keep their fingerprints. A catalog made for agent v0.13.0, which
   requires fingerprints, is refused by this version and the reverse.

## Consequences

- A host that is offline keeps applying the last catalog until it expires, at
  most 24 hours after it was signed. Operators choose shorter windows for
  sensitive configuration; the controller picks the window.
- The state file gains `catalogs` and `dropped_results`, both omitted when
  empty, so an older agent still reads a state file that has none.
- The protocol version is unchanged: new command types, a new kind and optional
  result fields. An older agent refuses `catalog.install` as an unsupported
  command type, so the controller pins a release that has it.

## Alternatives considered

- **Reusing a long-lived command:** commands are limited to 15 minutes by design,
  and a longer life would weaken that for every task.
- **A schedule in the root service:** it is socket-activated and short-lived by
  design (ADR-0007); the resident agent keeps time.
- **Caching secret values:** rejected by ADR-080.

## Amendment (Accepted 2026-12-22): restart while the controller is unreachable

Today an enrolled agent waits for a lease renewal before it creates the
dispatcher, so after a restart no catalog runs until the controller answers.
This contradicts D8, where expiry is the only bound while offline.

This applies only with local convergence on and a stored identity. With it off,
or before the first enrollment, start is unchanged.

A1. **Ask first, then run offline.** At start the agent makes one renewal
   attempt, bounded by the request timeout. A success or a permanent error is
   handled at once, as today (A4 and A5), so a reachable controller that rejects
   the agent gets no run. Only a transient failure (no answer, a retryable
   error, or a response not signed by a pinned key) starts the dispatcher with
   the stored identity, while renewal goes on with backoff. Dialing does not
   block.
A2. **Only catalogs run offline.** Recovery runs as today: an operation that was
   running becomes `unknown` and is never replayed. Due, unexpired catalogs run,
   including a catalog run that was queued at the restart; expired ones never
   do (D4). Commands accepted before the restart stay queued, are not executed,
   and do not take the room of catalog runs; one past its expiry ends
   `rejected`/`expired`, as today. No command is consumed.
A3. **Nothing is sent before a renewal.** Results stay in the outbox, also at
   shutdown. The bound of D6 holds: 32 unreported local results, then a gap.
   After the first successful renewal the outbox is sent, the held commands are
   released, and then the command stream opens.
A4. **Rejected identity** (`unknown_agent` or `lease_revoked`), at start, after
   an offline start or while running. In one state update the agent clears the
   identity, forgets **all** catalogs (amends D8: not only those of another
   host, as approvals of a rejected identity end with it) and cancels every
   queued operation. No run starts after that. A started run has the shutdown
   budget to finish, otherwise it is `unknown`; either way it is recorded and
   never replayed. The agent then ends as today, except in A5.
A5. **Re-enrollment** happens where it does today: at start, with a token
   configured. An offline-started dispatcher is stopped completely first; a new
   one is created with the new agent ID. A running dispatcher never changes
   identity. Recorded results of the previous identity are still sent, after
   those of the new one, so that a controller that refuses them blocks nothing.
   **Changed 2026-12-30** (roadmap 5.3, ADR-134 §6 of the controller): a
   refused identity gets a new key in the same state update as A4, so those
   results can no longer be signed; they are dropped when the agent joins.
A6. **Other permanent renewal errors** end the agent, as today. Running work is
   drained as at any shutdown; identity and catalogs are kept. This means
   errors the controller answers: a renewed lease that cannot be saved is not
   one, and the agent keeps running (approved by the owner, 2026-12-22, with
#55).

Consequences:

- A revoked agent that restarts while offline applies its catalogs until the
  controller answers or they expire, at most 24 hours after signing. This is the
  bound a running agent already has (D8).
- A controller outage and a host reboot together no longer stop convergence.
- A4 means a host that is re-enrolled runs nothing until the controller sends
  its catalogs again.
- No wire or state-file format change.
- The implementation tests an offline restart, revocation on reconnect and
  re-enrollment.

Not chosen: starting the dispatcher without asking first (a revoked agent would
run a due catalog although the controller is reachable); keeping the catalogs of
the same host across re-enrollment (they name the old agent ID).

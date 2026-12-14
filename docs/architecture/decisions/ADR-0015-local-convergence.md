# ADR-0015: Local convergence from signed catalogs

- Status: Accepted 2026-12-09 (owner, with controller roadmap 71.1; builds on machinarchy ADR-080).
- Date: 2026-12-09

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

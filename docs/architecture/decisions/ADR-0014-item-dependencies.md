# ADR-0014: Item dependencies

- Status: Accepted 2026-12-09 (owner, as machinarchy ADR-084).
- Date: 2026-12-09

## Context

Machinarchy ADR-084 lets an item require other items of the same revision and
skips an item whose requirement failed. The agent's part is the field, the
order and the result. The item provider contract and ADR-0008 apply unchanged.

## Decision

1. `configv1.Item` and `TaskItem` get an optional `requires` list of item ids.
   At most 16 per item and 256 per document or task; each names an item of the
   same document or task; no self-reference, duplicate or cycle. The same checks
   run on the controller's write and on the signed input, which an executor
   refuses as a whole when they fail. Errors carry item ids only.
2. `configv1.Order` gives the run order: topological, the earliest item first
   among those that are ready. Items without `requires` run in input order.
   Results stay in input order.
3. In `config.apply`, an item is not started when a required item ended
   `failed`, `unknown`, `not_run` or `skipped`. It reports status `skipped`,
   class `dependency_failed` and `blockedBy` (direct dependencies, at most 16).
   `unchanged` and `changed` allow it to run.
4. A cancelled or timed-out task leaves every unstarted item `not_run`.
   `config.observe` never skips.
5. The protocol version is unchanged: the field is optional and the status and
   class are new values of open-ended sets, but an older executor refuses
   `requires` as `unsupported_item`, so the controller pins a release with it.
6. No parallelism, no conditions, no cross-task references.

## Consequences

- A failed package no longer causes a second, unrelated failure for its service.
- A controller must send `requires` only between the items a task includes.

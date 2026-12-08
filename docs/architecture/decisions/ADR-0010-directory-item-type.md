# ADR-0010: The `directory` item type

- Status: Accepted 2026-12-08 (owner), with D1–D5 as proposed.
- Date: 2026-12-08

## Context

`AGENTS.md` allows file management beyond the `file` type only through an ADR.
The controller roadmap (machinarchy vision E1) adds `directory`, which shares
the path namespace with `file` (machinarchy ADR-076 §5). The item provider
contract and ADR-0008 apply unchanged: the root executor service only, within
the host scope, with the same parent checks and refused paths.

## Decisions the owner took

The owner accepted each proposal; the alternatives were not taken.

### D1. Spec

- **Proposed:** `path`, `state` (`present` by default, or `absent`), `owner`,
  `group`, `mode`; the same path, name and mode rules as `file`. Defaults are
  `root`, `root`, `0755`. `absent` takes `path` and `state` only. As for
  `file`, `mode` cannot express setuid, setgid or sticky, so a directory that
  has one of them loses it when applied, and the plan shows the mode change.
- **Alternative:** allow setgid and sticky for shared directories.

### D2. Parents and existing directories

- **Proposed:** missing parents are never created. An existing directory gets
  owner, group and mode changed in place, on a handle that follows no link.
  Its content is never read or changed: nothing is recursive. A path that is
  not a directory fails with `precondition_failed`.
- **Alternative:** create missing parents, as `mkdir -p` does.

### D3. Removal

- **Proposed:** `absent` removes an empty directory only. One with content
  fails with `precondition_failed`.
- **Alternative:** recursive removal behind an explicit field.

### D4. Paths a `directory` item may never manage

A mode or owner change on a directory above a protected tree (for example
`/etc` given to another user) would undo the protections of ADR-0008.

- **Proposed:** besides the paths refused for `file`, refuse with `not_allowed`
  every directory that contains a refused path, and `/`, `/bin`, `/boot`,
  `/dev`, `/etc`, `/lib`, `/lib64`, `/sbin`, `/usr`, `/usr/bin`, `/usr/lib`,
  `/usr/lib64`, `/usr/local`, `/usr/local/bin`, `/usr/sbin`, `/var`,
  `/var/lib`, `/var/log` and `/run`. Both states are refused, whatever the host
  scope says.
- **Alternative:** rely on the host scope alone.

### D5. Order against `file` items

- **Proposed:** no implicit ordering. A `file` item whose parent is created by
  a `directory` item of the same configuration fails with
  `precondition_failed` until that directory exists, so it takes a second plan
  and apply. Dependencies come later (controller roadmap E5).
- **Alternative:** apply directories first within a task. The plan would still
  fail for the file, so it needs a protocol change too.

## Consequences

- `protocol/configv1` gains the type, its spec and its JSON Schema. The change
  is additive, so `ProtocolVersion` stays 1; older executors answer
  `unsupported_item`.
- A scope line ending in `/` covers what is below it, not the directory itself
  (ADR-0008 D3): managing `/srv/app` needs `config.apply directory /srv/app`.
- The harness needs cases for the type.

## Implementation notes (added after acceptance; not part of D1–D5)

- A new directory is staged beside the target and renamed into place.
- A change of owner or group first narrows the mode to what the old and the new
  mode both grant.
- Whether a directory to remove is empty is checked when applying, so a plan
  shows it as drifted, and `file` items earlier in the task can empty it.
- D4 "contains a refused path" is read as including directories that hold
  systemd units and enablement links (`.../systemd`, and `system`, `user`,
  `*.wants`, `*.requires` below it) and `.local` and `.local/state`, the
  parents of ephemeral mode's ledger.

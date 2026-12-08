# ADR-0008: Configuration tasks and the `file` provider

- Status: Accepted 2026-12-07 (owner), with D1–D6 as proposed (controller roadmap 48.1).
- Date: 2026-12-07

## Context

`AGENTS.md` allows file management only through an ADR. The controller accepted
the design: machinarchy ADR-076 to ADR-079, the item provider contract
(`docs/architecture-provider-contract.md`) and the worked example
`docs/examples/config-file-item.md`. This ADR brings that scope here: a `file`
provider and the tasks `config.observe` and `config.apply`.

Those documents fix the provider methods, results, error classes, bounds,
fingerprints, refusals of the `file` type and the host scope. They do not fix
D1–D6 below.

## Decisions the owner took

The owner accepted each proposal; the alternatives were not taken.

### D1. Where configuration tasks run

- **Proposed:** only in the root executor service (ADR-0007), as privileged
  tasks. The resident agent and `exec --stdio` forward them and never run a
  provider themselves.
- **Why:** the host scope is the host owner's limit, and only the root service
  reads a root-owned allow list. An unprivileged path would bypass it. A host
  without the service answers `privileged_executor_missing`.
- **Alternative:** also run unprivileged items in the agent or SSH user's
  process. Needs a second scope file the host owner controls.

### D2. Paths the service sandbox hides

The unit has `ProtectHome=true`, `PrivateTmp=true` and
`ProtectKernelTunables=true`.

- **Proposed:** keep the sandbox. A `file` item under `/home`, `/root`,
  `/run/user`, `/tmp`, `/var/tmp`, `/proc` or `/sys` is refused with
  `not_allowed`, so a private or empty view is never reported as the host's
  state.
- **Alternative:** relax the unit so items can manage home directories. Every
  other root task would then see them too.

### D3. Host scope entries

machinarchy ADR-078 §2 gives the form `config.apply file /etc/myapp/`.

- **Proposed:** three fields separated by single spaces: task, item type,
  target key prefix. A prefix ending in `/` covers every key below it; any
  other prefix covers that exact key only. The prefix is the rest of the line,
  must be absolute and clean, and `/` alone is allowed. `config.observe` and
  `config.apply` need their own lines. A bare `config.apply` line, or a
  malformed one, allows nothing. An item outside the scope fails with
  `not_allowed`; the other items still run. A host with no line at all for the
  task refuses it as a whole with `task_not_allowed_on_host`.

### D4. Forwarding larger inputs from the resident agent

Today the agent keeps at most 16 KiB of a privileged command in its state file;
a configuration input may reach 64 KiB and holds inline file content and the
fingerprint key.

- **Proposed:** raise the bound to the command message limit for the two
  configuration tasks only, and remove the stored envelope and input when the
  operation completes. The state file is readable by the agent user only.
- **Alternative:** configuration tasks over SSH only, which fails the
  controller's parity check (vision D3).

### D5. Where the wire types live

- **Proposed:** task names in `protocol/agentv1`; task inputs, item results,
  error classes and their bounds in `protocol/configv1`. The change is
  additive, so `ProtocolVersion` stays 1. Older agents refuse the tasks.
  Provider code stays in `internal/providers`: the controller needs the types,
  not the code.

### D6. Secret content before the agent can fetch values

*Superseded by ADR-0009: values can now be delivered.*

Value delivery and the salted digest of machinarchy ADR-079 §3 come later
(controller roadmap 50.2).

- **Proposed:** this release defines no field for a secret value. A `present`
  item with `contentFrom` fails with `secret_unavailable` before the host is
  read or changed.

## Consequences

- The root service gains the ability to write files, within the host scope
  only. A `/` prefix gives the controller's key every file the service can
  reach, apart from the executor's own.
- Linux amd64 and arm64 with systemd only, as for ADR-0007.
- `AGENTS.md` product scope changes when this is accepted.

## Implementation notes (added after acceptance; not part of D1–D6)

- **Apply with nothing to change reports `unchanged` before the fingerprint is
  compared.** Kept by the owner on 2026-12-07; the provider contract (§2 rules
  4 and 5) was amended to match. `stale_plan` applies when something would be
  written. Without this, applying the same plan twice would fail, against rule 5
  and the vision's exit check.
- An existing file over 16 MiB is refused (`precondition_failed`), to bound
  what is read.
- Owners and groups are resolved from local account files only: the release is
  built without cgo.
- POSIX ACLs on parent directories are not checked.

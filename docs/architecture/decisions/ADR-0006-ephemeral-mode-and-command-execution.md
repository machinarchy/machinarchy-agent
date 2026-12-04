# ADR-0006: Ephemeral mode and command execution over `exec --stdio`

- Status: Proposed
- Date: 2026-12-04

## Context

machinarchy ADR-075 (accepted) makes `machinarchy-agent` the only host
executor: the resident agent, and an ephemeral mode, `exec --stdio`, that the
controller starts over SSH to replace its shell runner. Today `exec.run` runs
over SSH only. `AGENTS.md` forbids generic command execution without an ADR,
and ADR-0003 allows only explicit, bounded capabilities.

The owner decided points 1 to 3 on 2026-12-04.

## Decision

### 1. `exec.run` exists in ephemeral mode only

`exec.run` runs a program given as argv. The resident agent does not register,
advertise or accept it. Letting a resident agent opt in would be a later
decision.

### 2. Ephemeral mode offers two capabilities

`exec.run` and `system.facts`. No `service.status`, `service.control`,
`system.packages` or `runtime.info`, and no configuration can add them.

### 3. Wire format, with its own envelope kind

- One request per process on stdin, then EOF, bounded by
  `MaxCommandMessageBytes`: the controller public key, then a signed
  `Envelope` of a new kind. It is not `command`, so a signature never crosses
  modes.
- Body: protocol version, command ID, host ID, Operation ID, target ID,
  attempt, action, issued and expiry times, and per action:
  - `launch`: task name, input, timeout, detach, output cap, retention;
  - `status`: output offsets;
  - `cancel`; `cleanup`.
- The caller passes the expected host ID and the state root as validated
  arguments. No user text goes on the command line.
- Reply on stdout: bounded, framed so shell start-up output is ignored, and
  unsigned. Refusals are typed: bad signature, wrong target, expired,
  replayed, unknown task, unsupported version, busy.
- `--version` (or a version action) prints the executor and protocol versions.

### 4. Rules that follow

- The executor passes argv to `execve` and never adds a shell. It does not
  restrict which program argv names, so a task may name a shell.
- A replay ledger in the `0700` state directory, bounded, pruned by expiry and
  safe with concurrent processes, records a command before its task starts.
  `status` and `cancel` repeat, each with a new command ID.
- A run that may have started is never started again; an unknown outcome is
  reported as `lost`.
- Detached runs use `systemd-run --user` (only with lingering), otherwise
  `setsid`, with one owner-only state directory per target.
- The runner's limits are kept: timeouts, TERM then KILL after 10 s, output
  offsets and caps, adoption of a relaunched target, 7-day sweep.
- One owner-only log line per task: task name, Operation ID, outcome, never
  argv or output.
- Ephemeral mode needs no enrolment, configuration file or broker, and opens no
  listener. No new dependency is expected.

## Required `AGENTS.md` change (made once this ADR is accepted)

"Product scope" becomes, in substance:

> The **resident agent's** only capabilities are `runtime.info`,
> `system.facts`, the read-only `system.packages` inventory (ADR-0005), and
> opt-in `service.status` / `service.control` for exact local systemd unit
> allowlists (start, stop, restart only). **Ephemeral mode** (`exec --stdio`,
> ADR-0006) offers only `exec.run` (argv, no shell added) and `system.facts`.
> The resident agent must refuse `exec.run`. Do not add other command or script
> execution, [rest of the paragraph unchanged].

The package table gains a row for the package that holds ephemeral execution.

## Security

- The controller sends its own public key on the same session, so the
  signature guards against mix-ups and replay only. It gives no protection
  against whoever controls the login account, who can already run commands.
- A task has the login user's privileges, and logging in as root runs it as
  root (machinarchy ADR-075 §4.5). There is no host-side program allow list;
  the controller's execution policy and approvals are the only restriction.
- The privileged executor of machinarchy ADR-075 §4 is not part of this
  decision.

## Consequences

- Command runs stay SSH-only: they do not behave the same over SSH and the
  agent, only the shared capabilities do. machinarchy ADR-075 needs a note,
  and the R6 exit check reads "capabilities give the same results over SSH and
  agent; command runs over SSH give the same results as the old runner".
- argv no longer passes through `sh`, so a shell builtin as `argv[0]` stops
  working, unlike with the runner.
- The binary on agent hosts contains `exec.run`; only the resident mode's
  registry keeps it out, so that refusal needs a negative test.
- ADR-0003 still holds: `exec.run` is explicitly registered, validated, bounded
  and cancellable, and is not enabled in the default (resident) mode.

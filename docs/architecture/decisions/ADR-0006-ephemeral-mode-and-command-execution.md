# ADR-0006: Ephemeral mode and command execution over `exec --stdio`

- Status: Accepted 2026-12-04 (owner)
- Date: 2026-12-04 (amended the same day after review: §4–§8, alternatives)
- Amendment: 2026-12-04, **for owner review**: `cancel` without a ledger entry
  (§7), stopping detached runs (§6)

## Context

machinarchy ADR-075 (accepted) makes `machinarchy-agent` the only host
executor: the resident agent, and an ephemeral mode, `exec --stdio`, that the
controller starts over SSH to replace its shell runner
(`internal/hostaccess/runner/runner.sh` in machinarchy). Today `exec.run`
runs over SSH only. `AGENTS.md` forbids generic command execution without an
ADR, and ADR-0003 allows only explicit, bounded capabilities.

The owner decided points 1 to 3 on 2026-12-04. Shell and script tasks are
planned for later (§8).

## Decision

### 1. `exec.run` exists in ephemeral mode only

`exec.run` runs a program given as argv. The resident agent does not register,
advertise or accept it. Letting a resident agent opt in would be a later
decision.

Two checks keep it out of resident mode: the resident capability registry
does not contain it, and the resident agent accepts only the `command`
envelope kind while ephemeral mode accepts only its own kind (§3). Both have
negative tests.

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
- The new kind and its bodies are additive to `agentv1`.

### 4. Platforms and time

- Linux amd64 and arm64 (machinarchy ADR-075 §6). Elsewhere `exec --stdio`
  refuses every request as unsupported.
- Time checks are the resident agent's: a request issued more than
  `MaxClockSkew` (2 min) in the future is refused, an expired one is refused,
  and the validity window is at most `MaxCommandLifetime` (15 min). SSH hosts
  often have unmanaged clocks, so a skew refusal says so, and the controller
  can report it as a host clock problem.

### 5. How a program runs

- The executor passes argv to `execve` and never adds a shell. It does not
  restrict which program argv names, so argv may name a shell
  (`["sh", "-c", "…"]`).
- An `argv[0]` without `/` is looked up in the session's `PATH` followed by
  `/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin`, as the runner
  does. Not found is a failed run with exit code 127, not a refusal.
- The program inherits the SSH session's environment, starts in the login
  user's home directory, reads stdin from `/dev/null`, runs with umask `077`
  and gets its own process group.
- There is no configuration file, so limits come from the signed request and
  are checked against maximums built into `agentv1`:

  | Limit | Bound | Default |
  |---|---|---|
  | Timeout, attached | 1 s – 3600 s | 60 s (controller) |
  | Timeout, detached | 1 s – 24 h | none, required |
  | Output file cap per stream (detached) | 1 MiB – 100 GiB | 100 MiB |
  | Retention of a finished target (detached) | 1 – 365 days | 7 days |
  | Output returned per status call | 32 KiB per stream, first 15 KiB always kept | — |

- On timeout or cancel: TERM to the process group, KILL after 10 s. The result
  carries the exit code and the `timedout` and `cancelled` flags.

### 6. Attached and detached runs

- **Attached:** the executor runs the program while the SSH session stays
  open and replies once with the exit status and the output, bounded by a
  fixed constant in `agentv1` below `MaxResultMessageBytes` (512 KiB), keeping
  the head and the tail and reporting what was dropped. Attached runs keep no
  target directory; the ledger entry (§7) is their only state. If the session
  ends early (SIGHUP, SIGTERM, stdin or stdout closed), the executor stops the
  program as on timeout. The controller treats a run without a reply as
  unknown and never sends the same command ID again; a retry is a new attempt
  with a new command ID.
- **Detached:** the executor detaches itself and keeps one owner-only target
  directory per Operation and target, as the runner does. The supervisor, in
  order of preference:
  - as root, with a running system manager: `systemd-run` in the system
    manager, as the runner does;
  - as another user, with lingering on and a reachable user manager:
    `systemd-run --user`;
  - otherwise `setsid`.

  The controller never retries a detached run, so a target directory belongs
  to one attempt. A launch for a target that already has a directory adopts
  it and never starts the program twice; a launch in progress is reported
  `busy`. States: running, exited, lost, missing, unsupported. `lost` means the
  outcome is unknown, and is never rerun. A sweep removes finished or lost
  targets older than their retention; `cleanup` refuses a running target.
  *Amended (for owner review):* a `lost` target whose program verifiably still
  runs is refused by `cleanup` and kept by the sweep, so `cancel` can still
  find it. `cancel` of a `lost` target whose supervisor never started deletes
  the spec, so the program can never run.
- **Runs started by the old runner:** the executor keeps its target
  directories under its own subdirectory of the state root and never reads or
  changes the runner's `ops/` directories. The controller keeps `runner.sh`
  for status, cancel and cleanup of runs it launched with the runner, until
  none is left (at most 24 h of run time plus their retention).

### 7. Replay ledger and logging

- A replay ledger in the `0700` state directory, bounded, pruned by expiry and
  safe with concurrent processes, records a command ID before its task starts.
  A command ID already in the ledger is refused as replayed. `status` and
  `cancel` repeat, each with a new command ID.
  *Amended (for owner review):* `cancel` goes on when its command ID cannot be
  recorded because the ledger is full or cannot be written, so a full disk
  does not make a runaway run unstoppable. An ID already in the ledger is still
  refused, and the signature, host and expiry checks still apply. Such a
  `cancel` can be accepted again until it expires (at most 15 minutes); it can
  only stop the run of the Operation and target it names. Every other action
  still needs its entry. If the cancel marker cannot be written either, the
  executor signals the program, only when boot ID and process start time still
  match, or deletes a spec no supervisor has taken; else it refuses.
- An operation that may have started is never started again.
- One owner-only log line per task: task name, Operation ID, outcome, never
  argv or output.
- Ephemeral mode needs no enrolment, configuration file or broker, and opens no
  listener. No new dependency is expected.

### 8. Shell and script tasks later

Shell and script tasks are planned, each with its own ADR as `AGENTS.md`
requires. This design leaves room for them without a new envelope kind:

- `launch` carries a task name and a task input, so a later task (for example
  `exec.shell` or `exec.script`, names the controller already reserves under
  `exec.`) is a new registry entry, not a wire change.
- A script body travels in the signed request on stdin, never on the command
  line, within `MaxCommandMessageBytes`.
- Until then, argv may name a shell explicitly (§5).

That ADR must also decide whether such tasks are available to resident
agents; this ADR does not.

## Required `AGENTS.md` change (made on acceptance; the package row comes with the package)

"Product scope" becomes, in substance:

> The **resident agent's** only capabilities are `runtime.info`,
> `system.facts`, the read-only `system.packages` inventory (ADR-0005), and
> opt-in `service.status` / `service.control` for exact local systemd unit
> allowlists (start, stop, restart only). **Ephemeral mode** (`exec --stdio`,
> ADR-0006) offers only `exec.run` (argv, no shell added) and `system.facts`.
> The resident agent must refuse `exec.run`. Shell, script or any other
> command execution, package or file management, users, firewall, network or
> Kubernetes features need an explicit product decision recorded as an ADR.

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

## Alternatives considered

- **Let resident agents opt in to `exec.run`:** deferred (§1). It would make a
  stolen controller key able to run commands on every agent host that opted in.
- **Reuse the `command` kind:** rejected. A signature for one mode could then
  be presented to the other.
- **Keep `runner.sh`:** rejected by machinarchy ADR-075 (no generated shell).
- **A host-side program allow list:** deferred. It belongs with the privileged
  executor's allow list (machinarchy ADR-075 §4), which the host owner sets.
- **Let the executor take over the runner's directories:** rejected. Two
  implementations would share one on-disk format during the switch.
- **Pin the controller key on the host at upload:** not now. The login
  account could replace it, so it would add little over §Security.

## Consequences

- Command runs stay SSH-only: they do not behave the same over SSH and the
  agent, only the shared capabilities do. machinarchy ADR-075 needs a note,
  and the R6 exit check reads "capabilities give the same results over SSH and
  agent; command runs over SSH give the same results as the old runner".
- argv no longer passes through `sh`, so a shell builtin or shell syntax in
  argv stops working unless argv names a shell. The controller must say so in
  its release note.
- The binary on agent hosts contains `exec.run`; only the resident mode's
  registry and envelope kind keep it out, so both refusals need negative tests.
- ADR-0003 still holds: `exec.run` is explicitly registered, validated, bounded
  and cancellable, and is not enabled in the default (resident) mode.
- Porting the runner's process handling to Go is the largest risk; each runner
  behaviour listed in roadmap 44.1 needs a test, detach on Linux with and
  without a systemd user manager.

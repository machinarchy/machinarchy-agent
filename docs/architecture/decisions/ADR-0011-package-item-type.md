# ADR-0011: The `package` item type

- Status: Accepted 2026-12-08 (owner), with D1–D8 as proposed.
- Date: 2026-12-08

## Context

`AGENTS.md` allows package management only through an ADR. The controller
roadmap (machinarchy vision E2) adds `package` for apt and dnf on the
distributions of machinarchy ADR-067. The item provider contract and ADR-0008
apply: the root executor service only, within the host scope.

A package type differs from `file` and `directory` in three ways. It must run
another program (contract §2 rule 7: fixed path and argv, no shell). Installing
a package runs its maintainer scripts as root, so a scope line trusts the
host's configured repositories for that name. And a change interrupted half-way
can leave the package database broken.

## Decisions the owner took

The owner accepted each proposal; the alternatives were not taken.

### D1. Spec and target key

- **Proposed:** `name` and `state` (`present` by default, or `absent`). No
  version, no "latest", no repository. The key is the name in a new `package`
  namespace. A name is 1–128 characters of `A-Za-z0-9+._-`, starts with a
  letter or digit and does not end in `-`: no architecture, version, glob or
  path.
- **Alternative:** an optional exact `version`, with downgrade rules.

### D2. Only the exact package

apt and dnf read some arguments as patterns, virtual names or "remove this"
suffixes.

- **Proposed:** the provider first checks that the package database or the
  repository metadata has a package of exactly that name, and otherwise fails
  with `precondition_failed` without starting a change. `present` is compliant
  when that name is installed, whatever its version; it never upgrades.
- **Alternative:** pass the name to the package manager and let it resolve it.

### D3. Repository metadata

- **Proposed:** the provider never asks for a refresh (`apt-get update`). With
  stale or missing metadata the item fails. dnf may still refresh expired
  metadata by its own settings.
- **Alternative:** refresh before every apply.

### D4. Other packages

The plan names only the item's package, so anything else that changes is
invisible to the person who approves it.

- **Proposed:** installing may add new dependencies, but a transaction that
  would remove, upgrade or downgrade another package fails with
  `precondition_failed`. `absent` removes that one package and keeps its
  configuration files; if anything else would have to go, it fails. Unused
  dependencies stay.
- **Alternative:** accept whatever the package manager resolves.

### D5. Packages `absent` never removes

- **Proposed:** refuse with `not_allowed` the packages the distribution marks
  essential or protected, and the package manager, `systemd`, the C library,
  `openssh-server`, `sudo` and `machinarchy-agent`, whatever the scope says.
- **Alternative:** rely on the host scope and D4.

### D6. Host scope

Scope lines now require an absolute path prefix, which a package name is not.

- **Proposed:** `config.observe package NAME` and `config.apply package NAME`,
  one exact name per line, no wildcard or prefix.
- **Alternative:** also allow `*` for every package.

### D7. How the program runs

- **Proposed:** `/usr/bin/apt-get` or `/usr/bin/dnf` with fixed options and the
  name after `--` where the program supports it; a minimal fixed environment,
  non-interactive, keeping changed configuration files; umask `022` (the
  service runs with `0077`); output bounded and never returned. The service
  unit keeps its current hardening, so a package whose scripts need `/home`,
  kernel modules or kernel tunables may fail.
- **Alternative:** relax the unit's hardening for package tasks.

### D8. Locks, deadlines and cancellation

- **Proposed:** wait for the package manager's lock only within the task
  deadline, then fail with `timed_out`. Cancellation or the deadline stops the
  item before the change starts. Once it has started, the program is left to
  finish and is not signalled; the result then reports what is observed. If the
  service itself is stopped, the outcome is `unknown`.
- **Alternative:** signal the program at the deadline, as `exec.run` does.

## Consequences

- `protocol/configv1` gains the type, its spec, its JSON Schema and the
  `package` namespace. The change is additive, so `ProtocolVersion` stays 1;
  older executors answer `unsupported_item`.
- `AGENTS.md`, `docs/security.md`, `docs/protocol.md` and the "nothing here
  runs a program" rule of `internal/providers` change with the implementation.
- The harness runs offline with no spare packages, so it needs small test
  packages and a local repository built for each distribution.
- The controller gives configuration tasks its default time limit of 60
  seconds. A package install often needs more, so the controller side
  (machinarchy 53.2) must set a longer limit, within the protocol's one hour.

## Implementation notes (added after acceptance; not part of D1–D8)

- The plan (`config.observe`) runs the same availability check and simulation
  as the apply, so it reports what an apply would refuse.
- dnf has no machine-readable simulation: the counts of its transaction summary
  decide, read in the `C` locale. Installing allows only `Install`, removal only
  `Remove 1`.
- apt matches an unknown name as a regular expression, so the name must head
  the `apt-cache policy` answer exactly.
- A lock is recognised by the tool's message and asked for again every second.
- The fixed list of D5 is refused for `absent` before anything is read.
- `NEEDRESTART_MODE=l` is set, so that an install does not restart other
  services; restarting them stays with the host's administrator.

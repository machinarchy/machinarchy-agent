# ADR-0012: The `service` item type

- Status: Accepted 2026-12-09 (owner), with D1–D8 as proposed, except D3,
  amended the same day to let `enable` and `disable` reload systemd.
- Date: 2026-12-09

## Context

The controller roadmap (machinarchy vision E3) adds `service`: the state of a
systemd unit and whether it is enabled. The item provider contract and
ADR-0008 apply: the root executor service only, within the host scope, with a
fixed program path and argv and no shell, as for `package` (ADR-0011).

A service differs from a package in two ways. Changing one unit can start or
stop others, which a plan for one item does not show. And stopping the wrong
unit can cut off the way back to the host.

The resident agent's `service.status` and `service.control` (ADR-0003) keep
their own allow list and are not changed by this ADR.

## Decisions the owner took

The owner accepted each proposal; the alternatives were not taken. D3 reads as
amended.

### D1. Spec and target key

- **Proposed:** `name`, `state` (`running` or `stopped`) and `enabled` (`true`
  or `false`). At least one of `state` and `enabled` is required; what is left
  out is not managed. The name is an exact `.service` unit name by the rules of
  `agentv1.ValidateServiceName`; a template (`name@.service`) is refused, an
  instance is allowed. The key is the name in a new `service` namespace.
- **Alternative:** `state` defaults to `running`; also allow other unit types.

### D2. What counts as compliant

- **Proposed:** `running` is `ActiveState=active`. `stopped` is `inactive` or
  `failed`. `enabled` is read from `UnitFileState`: `enabled` or `disabled`. A
  unit that does not exist, is masked, is an alias (its `Id` is another name),
  or, when `enabled` is managed, is `static`, `indirect`, `generated`,
  `transient` or enabled only until reboot, fails with `precondition_failed`.
  A unit that ends right after starting (`Type=oneshot` without
  `RemainAfterExit`) cannot be `running` and fails verification.
- **Alternative:** unmask, and follow aliases to the real unit.

### D3. Actions

- **Proposed, as amended:** only `start`, `stop`, `enable` and `disable`. No
  restart or reload of a unit, no mask or unmask. `enable` and `disable` reload
  systemd, as `systemctl` does by default; the provider never runs
  `daemon-reload` otherwise. A unit whose file changed on disk
  (`NeedDaemonReload=yes`) fails with `precondition_failed`. Enabling happens
  before starting, stopping before disabling.
- **Alternative:** run `daemon-reload` first when systemd asks for it.

### D4. Other units

- **Proposed:** starting may start the unit's dependencies. The item fails with
  `precondition_failed`, changing nothing, if starting would stop an active
  unit (`Conflicts=`, `ConflictedBy=`) or stopping would stop one
  (`RequiredBy=`, `RequisiteOf=`, `BoundBy=`, `ConsistsOf=`). `enable` and
  `disable` also act on what the unit's own `[Install]` section names (such as
  `Also=`); the plan does not show that.
- **Alternative:** accept whatever systemd does.

### D5. Units never stopped or disabled

- **Proposed:** refuse `stopped` and `enabled: false` with `not_allowed`,
  whatever the scope says, for the Machinarchy units, `ssh.service`,
  `sshd.service`, `dbus.service`, `dbus-broker.service`,
  `NetworkManager.service` and every `systemd-*.service`.
- **Alternative:** rely on the host scope and D4.

### D6. Host scope

- **Proposed:** `config.observe service NAME` and `config.apply service NAME`,
  one exact unit name per line, no wildcard or prefix. Allowing a unit to be
  started trusts what that unit runs, often as root.
- **Alternative:** also allow a template line covering all its instances.

### D7. How the program runs

- **Proposed:** `/usr/bin/systemctl` with `--no-ask-password`, a fixed verb and
  the name after `--`; a minimal fixed environment; output bounded and never
  returned. Reading uses `systemctl show` with a fixed property list. A host
  not booted with systemd fails with `precondition_failed`.
- **Alternative:** talk to systemd over D-Bus.

### D8. Deadlines and cancellation

- **Proposed:** cancellation or the deadline stops the item before the first
  change. A started `systemctl` job is left to systemd, which applies the
  unit's own timeouts; the provider waits for it and reports what is observed.
  If the service itself is stopped, the outcome is `unknown`.
- **Alternative:** cancel the systemd job at the deadline.

## Consequences

- `protocol/configv1` gains the type, its spec, its JSON Schema and the
  `service` namespace. The change is additive, so `ProtocolVersion` stays 1;
  older executors answer `unsupported_item`.
- `AGENTS.md`, `docs/security.md`, `docs/protocol.md` and the "only package
  items run another program" rule of `internal/providers` change with the
  implementation.
- The distribution tests need containers booted with systemd as PID 1, which
  they do not have today.
- The controller's default time limit for configuration tasks is 60 seconds.
  A slow unit may need more (machinarchy 54.2).

## Implementation notes (added after acceptance; not part of D1–D8)

- Why D3 was amended: with `--no-reload`, systemd 257 (Debian 13) reports the
  unit as changed on disk after `enable`, so the item failed its own
  verification. The reload also makes systemd read other changed unit files.
- D3's reload check applies to units systemd has loaded; an unloaded unit is
  read afresh from disk.
- D4 also counts `PropagatesStopTo=`. Only direct relations are checked: a
  dependency that a start pulls in may itself conflict with an active unit.
- D5's Machinarchy units are those named `machinarchy-*`.
- A hand-made symlink alias makes systemd report its target as `indirect`, so
  `enabled` cannot be managed for that unit.

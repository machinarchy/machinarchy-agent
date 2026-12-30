# Changelog

User-visible changes are documented here. Internal AI-assisted implementation
notes and file-level details belong in `ChangeLogAI.md`.

## Unreleased

### Added

- A script handed out by a Machinarchy server takes the one-time token as an
  argument (`curl … | sudo bash -s -- TOKEN`), asks for it on the terminal when
  a new host has none, and takes allow-list lines as `--allow`. On a joined host
  with the root service, lines without a blob or token change only the list.

### Fixed

- `install.sh` names each placeholder a server fills in only once. Before, a
  server that replaced all of them put checksum lines outside a comment, and the
  shell tried to run them.
- `install.sh` from a server that stopped early (a wrong argument, a missing
  tool) deleted the folder named by the variable `work`, when root's
  environment exported one. It now deletes only its own download folder.
- A join that puts the previous identity back no longer follows a link in the
  agent's state folder. The agent's own user could use one to make the
  installer, as root, move a file into another folder.

## 0.15.0 - 2026-12-30

### Added

- The agent accepts a certificate of the agent port that the controller signed
  with its own signing key, so such a controller needs no certificate files and
  the host no CA file. Other certificates are checked as before (ADR-0016).
- `install.sh` with a blob does everything in one run: it starts the service,
  waits until the host has joined, says in words why not, and leaves no token or
  blob file behind. `--start` is no longer needed with a blob. The host ID is
  found by itself, so `--privileged` needs no `--host-id`. Lines for the root
  executor's allow list can follow the blob on standard input (ADR-0016).
- `install.sh` shows what it does: numbered steps, a download bar and a wait
  counter on a terminal, and why a join is not done yet. A stalled GitHub
  download now ends with an error instead of hanging. It can also be piped
  into `bash`.
- A Machinarchy server can hand out `install.sh` with its address and checksums
  filled in; one paste then installs from that server, root executor included.
- Installing the release that is installed already keeps the earlier rollback
  copy.

## 0.14.0 - 2026-12-30

### Added

- The log has one line for each task, `operation finished`: the operation ID,
  the capability, how it ended and how long it ran. Input and output are never
  logged.

### Fixed

- After an outage of the controller, agents are back within about half a
  minute. Before, an agent could wait up to two minutes for its next
  connection try.
- systemd no longer gives the agent up after five restarts in five minutes. It
  keeps restarting it, with a pause that grows to a minute (systemd 254 and
  newer; older versions try every 5 seconds). Exit code 78 still stops it for
  good.
- A revoked host is joined again with a new token alone. The agent makes a new
  key when the controller refuses its identity, so nobody has to delete the
  state file; unsent results and catalogs of the old identity are dropped. A
  host with a token it can still use joins again at its next start.
- A wrong clock is said in words: with a controller that tells its time, the
  log says how far the host's clock is off.
- `install.sh` with a blob on a host that has run before joins it again, waits
  up to a minute, and puts the previous identity and settings back if the host
  has not joined or the script is interrupted.

## 0.13.5 - 2026-12-23

### Fixed

- A release is made only from a commit that the same run has tested.
- A container image gets its version tag and `latest` only after it has been
  scanned and signed. An image that fails the scan stays untagged.
- A running task can be cancelled while the disk is full. The cancel stops the
  work at once, or keeps a queued task from starting; the result is sent once
  there is room.

## 0.13.4 - 2026-12-22

### Fixed

- A cancelled queued operation gives its place in the queue back. With all
  workers busy, enough cancels made the agent stop reading commands, the cancel
  of the running work among them. The queue depth in the metrics no longer
  counts cancelled operations. Queued operations now start oldest first after a
  restart too.
- A task forwarded to the root executor now gets the timeout it was signed for.
  It was cut at `MACHINARCHY_AGENT_OPERATION_TIMEOUT` (default 5 min) plus
  15 s, so a long package install ended as `privileged_reply_lost` while it went
  on as root. That setting now limits only what the agent runs itself: a host
  that set it low no longer limits forwarded tasks by it.
- A result that cannot be saved when an operation ends is saved and sent once
  the disk has room again, instead of being reported as `unknown` after the next
  restart. An operation whose start cannot be saved now runs later, or ends
  `expired_before_execution`, instead of staying queued until a restart.
- A full disk no longer stops the agent. It keeps renewing its lease in memory,
  takes no command until the state file can be written again, and recovers by
  itself. `--healthcheck` reports the stored lease as expired meanwhile.

## 0.13.3 - 2026-12-22

### Fixed

- Local convergence survives an offline restart: an enrolled agent that starts
  while the controller is unreachable runs its due, unexpired catalogs instead
  of waiting. Commands still wait for a renewed lease. A rejected identity now
  also forgets all catalogs and cancels queued operations (ADR-0015 amendment).

## 0.13.2 - 2026-12-14

### Fixed

- Built with Go 1.27.5 and `golang.org/x/net` 0.64.0, which fix GO-2026-7052,
  GO-2026-7051 and GO-2026-7038.
- Local convergence no longer starts two runs of a catalog within one replay
  window of the root executor service. The second was refused as `replayed` and
  counted as a failed run, which delayed the next one by an interval.

## 0.13.1 - 2026-12-09

### Changed

- Catalogs (local convergence) carry no per-item fingerprints, and their runs
  are not refused as `stale_plan`: a catalog repairs any drift from the approved
  state, not only the state a plan observed. A catalog with item fingerprints is
  now refused, so the controller must send catalogs made for this version.

## 0.13.0 - 2026-12-09

### Added

- Local convergence (ADR-0015), off by default
  (`MACHINARCHY_AGENT_LOCAL_CONVERGENCE_ENABLED`): the agent keeps a
  controller-signed catalog of an approved assignment and re-applies it on a
  schedule until the catalog expires (at most 24 hours), suspends it after
  repeated failure or flapping, and reports its runs with catalog and revision.
  Needs a controller that supports it.

## 0.12.0 - 2026-12-09

### Added

- Item dependencies (ADR-0014): an item may list `requires`; items run in that
  order and an item whose requirement failed is reported `skipped` with the
  items that blocked it. Needs a controller that supports it.

## 0.11.0 - 2026-12-09

### Added

- The `user` and `group` item types (ADR-0013): create, change and remove local
  accounts, without passwords, SSH keys or home directories. Allow them per host
  and name, for example `config.apply user app`; a group a user item gives or
  takes needs its own `config.apply group` line. Needs a controller that
  supports them.

## 0.10.0 - 2026-12-09

### Added

- The `service` item type (ADR-0012): start or stop one systemd service and
  enable or disable it, without stopping other units. Allow it per host and
  unit, for example `config.apply service nginx.service`. Allowing it trusts
  what the unit runs. Needs a controller that supports it.

## 0.9.0 - 2026-12-08

### Added

- The `package` item type (ADR-0011): install or remove one named package with
  apt or dnf, without upgrading or removing others. Allow it per host and
  package, for example `config.apply package nginx`. Installing runs the
  package's scripts as root. Needs a controller that supports it.
- Published container images carry an SBOM and build provenance, are scanned
  for CRITICAL and HIGH findings that have a fix, and are signed with Cosign. They are published
  only after CI passes.
- The container image installs the Debian package fixes available when it is
  built.

## 0.8.0 - 2026-12-08

### Added

- The `directory` item type (ADR-0010): owner, group and mode of one directory,
  creation without missing parents, removal when empty; never recursive. System
  directories are refused. Allow it per host, for example
  `config.apply directory /srv/app`. Needs a controller that supports it.
- Provider tests on Debian 12 and 13, Ubuntu 24.04 and 26.04 and Rocky Linux 9,
  required before a release.

## 0.7.0 - 2026-12-08

### Added

- Secret content for `file` items (ADR-0009): the resident agent fetches the
  values of a command over its client certificate, `exec --stdio` takes them on
  stdin, and the root executor service uses only values that match the signed
  task. Needs a controller that supports it.
- Protocol: the `Secrets` gateway method, `secrets` bindings in
  `configv1.TaskInput` and the exec secret line; additive, `ProtocolVersion`
  stays 1.

## 0.6.0 - 2026-12-07

### Added

- Configuration tasks `config.observe` and `config.apply` with the `file` item
  type (ADR-0008), in the root executor service only, within a per-host scope
  such as `config.apply file /etc/myapp/` in its allow list. The resident agent
  and `exec --stdio` forward them.
- Protocol: types and task names for `config.observe` and `config.apply`
  (`configv1.TaskInput`, `TaskOutput`).

## 0.5.0 - 2026-12-07

### Added

- Protocol: package `configv1`, the `machinarchy.io/config/v1` configuration
  document and the `file` item type with strict decoding, validation, JSON
  Schemas and fixtures. Types only: the agent gains no capability.

## 0.4.0 - 2026-12-07

### Added

- Optional **root executor service** (ADR-0007), systemd Linux amd64/arm64:
  `install.sh --privileged --host-id ID` installs a socket-activated root copy of
  the agent with its own trusted keys, replay ledger and an empty allow list.
  The resident agent and `exec --stdio` forward tasks marked privileged to it;
  the agent unit keeps `NoNewPrivileges=true`. New tasks `executor.probe` and
  `executor.upgrade`. **For the tasks a host allows, the controller signing key
  is root.**
- Protocol: `privileged` and `host_id` on commands, `privileged` on
  `exec.request`, and the codes `privileged_executor_missing`,
  `privileged_executor_denied`, `task_not_allowed_on_host` and
  `privileged_reply_lost`; additive, `ProtocolVersion` stays 1.

## 0.3.0 - 2026-12-04

### Changed

- Protocol: **`nats_user_jwt` is removed** from `register.response` and
  `lease.renew.response`, with `agentv1.NATSUserJWT` and `MaxNATSUserJWTBytes`.
  Controllers before 0.6.0 may still send the field, and this agent then
  refuses the response. Upgrade the controller first.

### Added

- Ephemeral mode `machinarchy-agent exec --stdio` (ADR-0006), Linux
  amd64/arm64: one signed request on stdin, one reply on stdout, no enrolment,
  configuration or broker. `exec.run` (argv, no shell added), attached or
  detached with `status`, `cancel` and `cleanup`, and `system.facts`.
  `cancel` also works when the replay ledger is full or cannot be written.
  The resident agent refuses `exec.run`. A program run this way has the login
  user's privileges.
- Protocol: the `exec.request` envelope kind and reply format of ephemeral mode,
  additive; `ProtocolVersion` stays 1.
- Releases also publish the bare static binaries
  `machinarchy-agent_<version>_linux_{amd64,arm64}`, listed in `checksums.txt`.

## 0.2.2 - 2026-12-03

### Added

- `install.sh` release asset: installs a pinned release after checksum
  verification and applies the controller's install blob. For systemd Linux
  amd64/arm64; no distribution tested.
- A configured enrolment token file that is missing now means no token, so it
  can be deleted after enrolment.

## 0.2.1 - 2026-12-02

### Added

- `system.facts` reports custom facts from root-owned
  `/etc/machinarchy/facts.d/*.facts` files.
- New read-only capability `system.packages` lists installed dpkg or rpm
  packages (not offered in containers). With the default 64 KiB output limit a
  large inventory is truncated; `MACHINARCHY_AGENT_OPERATION_MAX_OUTPUT_BYTES`
  raises it.

## 0.2.0 - 2026-12-02

### Added

- The agent presents a TLS client certificate for its identity key when the
  controller asks for one. No configuration or re-enrolment is needed.

## 0.1.0 - 2026-12-02

### Changed

- **Breaking:** the agent connects to the controller's agent gateway over gRPC
  and TLS, and needs only `MACHINARCHY_AGENT_SERVER_URL` (plus the enrolment
  token and the controller's public key). All `MACHINARCHY_AGENT_NATS_*`
  settings are removed and refused at startup; existing agents must be
  re-enrolled. Metrics `machinarchy_agent_nats_*` are now
  `machinarchy_agent_controller_*`.

### Added

- `system.facts` reports mounted local disks and network interfaces with their
  MAC and IP addresses (Linux, outside containers). The systemd unit now allows
  `AF_NETLINK`; reinstall the unit, or interfaces are not reported.

## 0.0.1 - 2026-11-25

### Changed

- `MACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY[_FILE]` accepts two keys (current
  and next, comma- or line-separated), so the controller's signing key can be
  rotated without stopping agents. The wire protocol is unchanged.

- Enrollment tokens are single-use and issued per host by a machinarchy
  owner; the shared token is for development only.
- With NATS in operator (JWT) mode, the agent connects with its own NATS user
  JWT from the controller after enrolment, limited to its own subjects,
  consumer and inbox. `MACHINARCHY_AGENT_NATS_CREDENTIALS_FILE` then serves
  only as the bootstrap credential. Upgrade agents before enabling JWT
  issuance on the controller.
- The agent exits with code 78 when the controller rejects its enrollment or
  revokes it. The systemd unit no longer restarts it in that case
  (`RestartPreventExitStatus=78`); other failures still exit 1.

### Fixed

- Docker systemd overlay (`compose.systemd.yaml`): `service.status` and
  `service.control` failed with "System has not been booted with systemd",
  because `systemctl` in the container did not see `/run/systemd/system`. The
  overlay now mounts an empty marker directory there.

### Added

- `make systemd-verify`: `systemd-analyze verify` on the unit, in a container
  on hosts without systemd; any diagnostic fails it.
- Metrics as a Prometheus textfile for node_exporter
  (`MACHINARCHY_AGENT_METRICS_FILE`, `MACHINARCHY_AGENT_METRICS_INTERVAL`):
  connection, enrolment, lease, operations, dispatcher load, warnings and
  errors. No listener (ADR-0004).
- `--healthcheck` now needs only the state file, not the full configuration.
- `--healthcheck`: exits 0 when the agent is enrolled and its lease is live;
  the container image uses it as its health check.

### Breaking: protocol v1 and runtime rewrite (audit/agent-fix)

- The agent now builds. The non-existent `machinarchy-protocol` dependency was
  replaced by the in-repository, standard-library-only `protocol/agentv1`
  contract.
- All messages are Ed25519-signed. Agents pin the controller key
  (`MACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY[_FILE]`, required) and enroll with
  proof of possession of their own key. Lease renewal no longer uses a bearer
  token.
- Subjects moved to `machinarchy-agent.v1.*`. The command stream is
  `MACHINARCHY_AGENT_COMMANDS` with consumer `agent-<id>`.
- State is one file, `MACHINARCHY_AGENT_STATE_FILE` (default
  `/var/lib/machinarchy-agent/state.json`). Previous identity, event and
  operation files are not migrated; agents must re-enroll.
- `MACHINARCHY_ENVIRONMENT` now defaults to `production` (TLS and auth
  required). New settings: NATS CA, client certificate and key, enrollment
  token file, `MACHINARCHY_AGENT_SHUTDOWN_TIMEOUT`. Removed settings now cause
  a startup error.
- `service.control` accepts only start, stop and restart locally, and calls
  `systemctl --no-ask-password -- <verb> <unit>`.
- `system.facts` output was renamed to the protocol v1 schema. The kernel
  version is read from `/proc/sys/kernel/osrelease`.
- Added `--public-key`. `--version` now shows the protocol version.

- Added Linux Docker Engine deployment for AMD64 and ARM64 with a non-root,
  read-only, capability-dropped default profile and persistent Agent state.
- Added host OS facts integration without a host-root mount and omitted the
  container overlay filesystem metric from host facts.
- Added an optional systemd D-Bus Compose overlay and host Polkit preparation
  script for exact allowlisted start/stop/restart actions; socket access checks
  support both world-accessible sockets and narrowly scoped non-root groups.
- Added Docker host integration security documentation and static checks.

- Added versioned Linux AMD64/ARM64 release archives containing the Agent
  binary, systemd unit, environment template and installation lifecycle tools.
- Added atomic native installation and upgrade, one-step binary/unit rollback,
  and non-destructive uninstall with an explicit destructive purge option.
- Fixed system account allocation to avoid hard-coded UID/GID collisions and
  corrected configuration-directory group traversal for the unprivileged Agent.
- Added release archive/checksum smoke tests and CI deployment packaging checks.
- Added `machinarchy-agent --check-config` for validating the production
  environment without connecting to NATS or starting the runtime.

- Added opt-in Linux/systemd `service.status` and `service.control` Agent
  capabilities with exact local unit allowlisting and separate control opt-in.
- Added bounded systemd status parsing, fixed-argv lifecycle actions, context
  cancellation, and a minimal child environment that excludes Agent secrets.
- Added shared `services/v1` contracts (protocol module v0.2.3).

- (Superseded) Moved the `system.facts` DTOs into the shared `machinarchy-protocol/hostfacts/v1`
  module and validate collected facts against that contract before publishing.

- Added the read-only `system.facts` capability for host inventory refresh.
  It reports a versioned, bounded snapshot of hostname, OS/kernel, architecture,
  logical CPU count and best-effort Linux memory, uptime and root-filesystem
  metrics. Sensitive details such as IP addresses, usernames, environment
  variables, process lists and machine IDs are intentionally excluded.

- Replaced inbound Core NATS event subscription with a controller-provisioned
  JetStream durable pull consumer using explicit acknowledgement and delayed
  retry for transient local failures.
- Added bounded JetStream stream/consumer binding configuration and Agent-side
  validation that the pre-provisioned consumer is scoped to the assigned Agent.
- Made queue-full terminal rejections durable in the local result outbox so
  the controller can acknowledge every terminal result consistently.
- Added controller integration overlay for JetStream stream/consumer
  provisioning, stable-ID command outbox publication and persist-before-ack
  result processing.

- Added a bounded durable Agent operation store. Accepted work is persisted
  before enqueue, `running` is persisted before execution, and interrupted
  running operations recover as `unknown` rather than being replayed.
- Added a durable result outbox with retry-until-controller-acknowledgement
  behavior and bounded backpressure when results remain unacknowledged.
- Added the Agent protocol v2 result acknowledgement event and `unknown`
  operation status. Controller support is required before deployment.

- Removed Agent-side generic command and shell-script execution from the
  minimal OS-management profile. The shared execution contract remains available
  for the controller's independent SSH transport.

- Extracted the agent runtime into an independent Go module.
- Added standalone build, test, container and systemd deployment scaffolding.
- (Superseded) Moved versioned wire contracts to a separate `machinarchy-protocol` module that was never published.

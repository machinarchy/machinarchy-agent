# ADR-0007: Root executor service and privileged tasks

- Status: Accepted 2026-12-07 (owner), with D1–D4 as proposed (roadmap 46.1).
- Date: 2026-12-07
- **Amended by:** [ADR-0016](ADR-0016-join-with-one-paste.md) (proposed; §5:
  the installer may add lines to the allow list).

## Context

machinarchy ADR-075 §4 (accepted) adds one root-owned copy of this executor,
started by a systemd socket, that the resident agent and `exec --stdio` forward
privileged tasks to. It adds root-running and command-execution scope, which
`AGENTS.md` allows only through an ADR. ADR-0006 leaves it out.

ADR-075 fixes the files, the socket, the order of checks, the two refusal
reasons, the installer option and `executor.upgrade`. It does not fix points
D1–D4 below.

## Decisions the owner took

The owner accepted each proposal; the alternatives were not taken.

### D1. What the resident agent may forward

ADR-0006 §1 and `AGENTS.md`: the resident agent never accepts `exec.run`.
Controller step 46.2 needs a privileged test task that writes a root-owned file
on an agent host, and no existing resident task does that.

- **Proposed:** add `executor.probe` (input `{}`). The root service writes the
  command ID to `/var/lib/machinarchy-executor/probe` and returns its version.
  `exec.run` as root stays SSH only. The resident agent forwards
  `executor.probe` and `executor.upgrade`, nothing else.
- Alternative: the resident agent also forwards privileged `exec.run` (never
  runs it itself). The same on both transports, but a stolen controller key can
  then run root commands on agent hosts that allow `exec.run`, and ADR-0006 §1
  and `AGENTS.md` change.

### D2. How the root service knows it is the target

It must not trust anything `machagent` or the login user can write, and an
agent ID does not exist until after installation.

- **Proposed:** a root-owned `/etc/machinarchy/executor/host-id`, written by
  `install.sh --privileged --host-id ID` or `hosts prepare`. Every privileged
  request carries the host ID in its signed body; the service compares it on
  both transports. Re-enrolment changes nothing on the host. The agent still
  checks the agent ID as today. Binding epochs stay controller-side
  (machinarchy ADR-069 §2).
- Alternative: address resident requests by agent ID only, with a root-owned
  `agent-id` file an operator fills in after each enrolment.

The install blob carries no host ID today, so the operator copies it. Adding it
to the blob is a later controller change.

### D3. How the new build reaches `executor.upgrade`

A build is about 13 MB; a signed envelope is at most 192 KiB, and the resident
agent has no download path.

- **Proposed:** the signed task holds the SHA-256 and size. The forwarding
  process sends **its own executable** after the envelope on the same
  connection. Over SSH that is the build the controller just uploaded
  (ADR-075 §2); on an agent host, the build `install.sh` installed. The service
  reads at most that size (bounded at 64 MiB) into a root-owned temporary file,
  compares the checksum, renames atomically and keeps `executor.previous`.
  Rollback is an operator action (`install.sh --rollback`), not a task.
- Alternative: leave `executor.upgrade` out of this release.

### D4. Detached runs as root

- **Proposed:** not in this release. The service accepts attached launches
  only; a privileged request with `detach`, `status`, `cancel` or `cleanup` is
  refused as `invalid_request`. Controller step 46.2 must not route detached
  tasks as privileged.
- Alternative: support them now, with root-owned target directories and
  `systemd-run` supervisors. Larger root surface.

## Decision

### 1. Wire additions (additive, `ProtocolVersion` stays 1)

- `Command` and `ExecRequest` gain `privileged` and `host_id` (`ExecRequest`
  already has `host_id`). Omitted when false, so existing fixtures are
  unchanged and an older agent or executor refuses a privileged request as
  malformed instead of running it.
- The flag is inside the signed body: the service refuses any request without
  it, so a signature issued for an unprivileged run can never be used as root.
  It accepts only the kinds `command` and `exec.request`.
- Codes, on `Result.Code` (status `rejected`) and `ExecRefusal.Code`:
  `privileged_executor_missing` (no socket), `task_not_allowed_on_host`, and
  `privileged_executor_denied` (socket present, caller not allowed), which
  ADR-075 does not name but 46.2 needs.
- Tasks `executor.probe` and `executor.upgrade`.

### 2. Tasks of the root service

An explicit list: `system.facts`, `executor.probe`, `executor.upgrade`, and
`exec.run` from `exec.request` only (D1). A task must also be in the host's
allow list, one name per line, `#` comments. A missing, unreadable or unsafe
file allows nothing.

### 3. The service

- `machinarchy-agent executor --socket-activated`, run by
  `machinarchy-executor@.service` from `/usr/local/libexec/machinarchy/executor`.
  It takes no path, key or option from the caller; all paths are compiled in.
- One request per connection, bounded in size and read time; one framed reply
  (`ExecReply`).
- Checks in ADR-075 order: peer in `machinarchy-exec` (`SO_PEERCRED` and
  `SO_PEERGROUPS`, which includes supplementary groups; root is also allowed),
  signature against `trusted-keys`, host ID, expiry, ledger, allow list.
- `trusted-keys`, `host-id` and `allow` are read only if each is a regular
  file, root-owned and not writable by group or others. The service never
  receives the caller's key line.
- The ledger is the ephemeral one (`internal/ephemeral`), under
  `/var/lib/machinarchy-executor`.
- A program gets the service's own environment and `/` as its directory,
  nothing from the caller. A closed connection stops it, as for a closed SSH
  session.
- Logs: one line per task, as in ADR-0006 §7.

### 4. Forwarding

- `privileged` selects the path, never the task name or input. A privileged
  request is sent to `/run/machinarchy/executor.sock` and nowhere else; an
  unprivileged one never is. `executor.*` without the flag is an unknown task.
- The sender verifies and checks the request as it does today, then forwards
  the signed envelope unchanged. The resident agent keeps the envelope in its
  state file while the operation is queued.
- Nothing is retried. A failed connect is `missing` or `denied`; a connection
  lost after the request was sent is `unknown`.

### 5. systemd and installation

- `machinarchy-executor.socket`: `ListenStream=/run/machinarchy/executor.sock`,
  `SocketMode=0660`, `SocketGroup=machinarchy-exec`, `Accept=yes`,
  `MaxConnections=8`.
- `machinarchy-executor@.service`: root, `RuntimeMaxSec=3700`,
  `ProtectHome=true`, `PrivateTmp=true`, `ProtectClock=true`,
  `ProtectKernelModules=true`, `ProtectKernelTunables=true`,
  `ProtectControlGroups=true`, `UMask=0077`. No `ProtectSystem` and no
  `NoNewPrivileges`: the tasks must be able to administer the host.
- The agent unit is unchanged and keeps `NoNewPrivileges=true`.
- `install.sh --privileged --host-id ID` creates the group, adds `machagent`,
  installs the binary, units and files, takes `trusted-keys` from the install
  blob (or `--controller-key`), and creates an **empty** allow list. It never
  overwrites an existing allow list. Uninstall removes the units, socket and
  binary; `--purge` also removes the configuration, ledger and group.
- SSH login users are added to the group by the operator or `hosts prepare`.
- systemd Linux amd64 and arm64 only. Docker deployments are unchanged.

## Implementation notes (2026-12-07)

- A privileged operation that is cancelled or times out in the agent before the
  service replies is reported `unknown` (`privileged_reply_lost`, a fourth
  code), never `cancelled`.
- A plain `install.sh` run on a host that has the root executor also upgrades
  its binary; `--rollback --privileged` restores the previous one.
- `MaxConnections` makes systemd close a ninth connection without a reply, which
  the sender reports as unknown although nothing ran.
- Review change to §3: a program does not get the service's environment but a
  fixed one (`HOME`, `USER`, `LOGNAME`, `LANG`, `PATH`), so nothing systemd adds
  for a connection can reach it.
- While a privileged operation is queued or running, the agent's state file has
  a new field: an agent rolled back at that moment cannot read it and does not
  start. Roll back when no privileged operation is outstanding.
- Programs a root `exec.run` leaves behind are killed when its service instance
  ends, and its `/tmp` is private.

## `AGENTS.md` change on acceptance

"Product scope" gains: the **root executor service** (ADR-0007) offers only
`system.facts`, `executor.probe`, `executor.upgrade` and attached `exec.run`
(from ephemeral mode), each only when in the host's allow list. The resident
agent runs none of these as root itself and never forwards `exec.run`. The
package table gains `internal/rootexec`.

## Security

- The controller signing key becomes root for the tasks a host allows. With
  `exec.run` allowed, that is any command as root.
- Whoever controls `machagent` or an SSH login in `machinarchy-exec` can submit
  requests but cannot forge, replay or redirect them. They can observe a
  privileged request they carry and could delay it until it expires.
- The service is a new root-running parser of untrusted input.
- A signed `executor.upgrade` replaces the root binary, including with an older
  one. Leave it off the allow list to prevent that.

## Delivery steps

1. Protocol: fields, codes, task types, fixtures, `docs/protocol.md`.
2. `internal/rootexec`: peer check, files, ledger, tasks, negative tests.
3. Forwarding in `dispatch` and `ephemeral`.
4. Units, `install.sh --privileged`, uninstall, rollback, packaging.
5. Documentation; real systemd host test (install, upgrade, rollback,
   uninstall).

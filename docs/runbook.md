# Agent runbook

Logs are JSON on stdout (`journalctl -u machinarchy-agent` or `docker logs`);
read the `msg` and `error` fields.
Each task ends with one `operation finished` line (`operation_id`,
`capability`, `status`, `code`, `duration`). Controller-side symptoms are in
machinarchy's `docs/operator/runbook.md`.

## The agent exits at startup

| Output | Cause | Fix |
|---|---|---|
| `invalid configuration: ...` (exit 2) | A setting is missing or invalid. | `machinarchy-agent --check-config` names it. Production requires an `https://` server URL. |
| `unsupported settings are set (remove them)` | A setting from an older version is still set. | Remove the listed variables. |
| `agent is not registered and no enrollment token is configured` | No identity in the state file and no token. | Set `MACHINARCHY_AGENT_ENROLLMENT_TOKEN[_FILE]`. |
| `controller rejected enrollment ...` (exit 78) | The token is wrong, used or expired, or this key was revoked. | Use a new token. Agents up to 0.13 keep a revoked key: stop the agent, delete the state file, start again. |
| `controller rejected this agent's identity ...` (exit 78) | An owner revoked the agent, or the controller no longer knows it; the identity is cleared. | Intended after a revocation. The agent has made a new key; to re-admit the host, give it a new token. |
| state file errors (`permission`, `owner-only`) | The state directory is not `0700` and owned by the agent user. | Fix ownership and mode; never make it readable by others (it holds the private key). |

Exit code 78 means a restart cannot help. The systemd unit does not restart
on it (`RestartPreventExitStatus=78`). Docker's restart policy cannot tell
exit codes apart, so under compose stop the service (`docker compose stop`)
until the host is re-enrolled. Every other failure exits 1 and is restarted:
under systemd without a limit, with a pause that grows from 5 seconds to a
minute. The longer pause stays until the unit is stopped or restarted by hand.
systemd older than 254 keeps 5 seconds and logs `Unknown key` for
`RestartSteps` and `RestartMaxDelaySec`; that is harmless.

## Connection to the controller

| Log | Meaning | Action |
|---|---|---|
| `registration failed; retrying` / `lease renewal failed; retrying` with `x509` | The controller's certificate is not trusted. There is no way to skip verification. | Install the controller's CA and set `MACHINARCHY_AGENT_SERVER_CA_FILE`, or fix the certificate. |
| the same with `this is another server` | No pinned controller key signed the certificate of the agent port: the URL leads to another installation, or the controller's signing key changed. | Check `MACHINARCHY_AGENT_SERVER_URL`. After a key change, pin the new controller key. |
| the same with `not valid at this time: check this host's clock` | The controller's own certificate, valid for a few days, is over or not valid yet for this host. | Check `timedatectl` and time synchronisation. If the clock is right, check the controller's clock. |
| the same with `connection refused`, `Unavailable` or a timeout | The server URL is wrong or the controller's agent gateway is unreachable. | Check `MACHINARCHY_AGENT_SERVER_URL`, DNS, firewall and that the controller serves the agent gateway. |
| `lease renewal failed; retrying` with `this host's clock is … behind` (or `ahead of`) `the controller's` | The clock is more than 2 minutes off, so the controller refuses the agent. | Check `timedatectl`; switch time synchronisation on (`timedatectl set-ntp true`) or fix it. The agent goes on by itself. |
| `lease renewal failed; retrying` with only `not authorized` | An older controller does not tell its time; a wrong clock is one cause. | Compare `date -u` with the controller's time, and see the row below. |
| `command stream ended; reopening` with `PermissionDenied` or `Unauthenticated` | The lease is not live yet, or the agent was revoked. | Usually resolves after the next renewal. A revoked agent stops by itself (exit 78). |
| `Unauthenticated` on every call, including registration, with a controller that requires client certificates | A proxy terminates TLS, or the URL is `http://`, so the controller sees no certificate. | Make the proxy pass TLS through and use `https://`, or have the controller set the requirement back to `optional`. |
| `command stream ended; reopening` with `ResourceExhausted` | The controller is limiting calls or streams. | Back off is automatic; check the controller's limits if it persists. |

## Running but unhealthy

`machinarchy-agent --healthcheck` prints why. It reads only the state file
(`MACHINARCHY_AGENT_STATE_FILE`, or the default), so it works without the
agent's configuration or secrets. With metrics on, the textfile shows the same
signals over time (`docs/configuration.md#metrics`).

- `not enrolled`: registration has not succeeded yet. Look for
  `retrying` lines with the cause (controller unreachable or not answering, wrong server URL, untrusted certificate).
- `lease expired at ...`: renewals are failing. Check connectivity
  (`disconnected from the controller; reconnecting`, `command stream ended; reopening`) and that the controller's agent
  gateway is ready (`/healthz/ready` on machinarchy).
  A full disk does the same: the agent keeps running and renews its lease in
  memory, but cannot save it (`cannot save the renewed lease`). Until there is
  room it starts and acknowledges no command; they are delivered again. One
  command still acts: `cancel` stops a running operation at once and keeps a
  queued one from starting; its `cancelled` result is saved and sent once there
  is room. The controller sends the oldest command first, so an older command that
  cannot be saved holds a later `cancel` back until the controller gives that
  command up after 5 sends (up to a few minutes each). The `cancel` is valid for
  5 minutes by default; if it expires first, stop the work on the host. If the agent is restarted before the cancel is saved, a queued
  operation may still start. An
  operation that was already running ends as usual and its result is saved and
  sent once there is room (`cannot record operation result`); if the agent is
  stopped before that, it is reported as `unknown`. Free the space; no restart
  is needed. A lease that was revoked meanwhile may
  stay in the state file; the first renewal after a restart refuses it again.

## Commands are ignored

- `discarding unauthenticated or malformed command`: the command was not
  signed by a pinned controller key. The controller switched to a key this
  agent does not pin: follow the rotation steps below, pinning both keys.
- `discarding command` with an expiry or replay error: clocks differ by more
  than 2 minutes, or the command was already seen. Fix NTP.
- Capability results `rejected` / `capability_unavailable`: the capability is
  not enabled on this host (`service.*` need explicit opt-in and an
  allowlist).

## Ephemeral runs (`exec --stdio`)

The reply's `refusal.code` says why nothing ran ([protocol](protocol.md#ephemeral-mode-exec---stdio)).

| Symptom | Cause and fix |
|---|---|
| `clock_skew` or `expired` on every request | The host clock is wrong; fix its time synchronisation. |
| `unavailable` | The state root (default `~/.local/state/machinarchy`) is not owned by the login user, is a shared directory, or `HOME` is unset. |
| A detached run stops when the session ends | `setsid` is the supervisor and logind kills session processes (`KillUserProcesses=yes`). Run `loginctl enable-linger USER` so the user manager is used. |
| `lost` | The supervisor died (reboot, OOM killer, `kill`). Check what the command did before running it again. |
| `cleanup` answers `busy` for a `lost` run | Its program outlived the supervisor. `cancel` it, then `cleanup`. |
| The host disk is full | `cancel` still works; other requests are refused until space is freed. If `cancel` is `unavailable`, stop the program on the host. |

Task outcomes are in `ROOT/exec/tasks.log`.

## Privileged tasks

| `code` | Cause and fix |
|---|---|
| `privileged_executor_missing` | The service is not installed or its socket is not active: `systemctl status machinarchy-executor.socket`. |
| `privileged_executor_denied` | The agent or SSH login is not in `machinarchy-exec`. Add it, then restart the agent or open a new session. |
| `task_not_allowed_on_host` | Add the task to `/etc/machinarchy/executor/allow`. |
| `wrong_target` | `/etc/machinarchy/executor/host-id` is not this host's ID. |
| `bad_signature` | `trusted-keys` lacks the controller's current key. |
| `unavailable` | `trusted-keys` or `host-id` is missing, malformed, or not root-owned and closed to others; the journal says which. |
| `privileged_reply_lost` | The outcome is unknown: check the host before retrying. Also seen when 8 tasks already run, or when the service did not answer within the signed timeout plus 15 s. |

## Custom facts

Put `key=value` lines in `/etc/machinarchy/facts.d/<name>.facts`, owned by
root, mode 0644, in a root-owned directory that only root can write. They are
reported by `system.facts`. Do not put secrets in them.

- Keys: `[a-z0-9_.-]`, starting and ending with a letter or digit, at most 50
  bytes. Values: 1 to 128 bytes, no quoting or escapes.
- Files are read in name order and a later key wins. Blank lines and `#` lines
  are ignored.
- Limits: 16 files, 8 KiB per file, 32 facts.
- A warning `custom facts input left out` names a file (or the directory) with
  input that was invalid, untrusted or over a limit.

## Controller signing-key rotation

The controller signs everything it sends; agents pin its public key. To
change the key without stopping any agent:

1. **Controller:** create the next key and announce it
   (`MACHINARCHY_AGENT_GATEWAY_NEXT_PUBLIC_KEY`, see machinarchy
   `docs/operator/agents.md`). `GET /api/v1/agents/controller-key` then returns
   both keys. The controller still signs with the current one.
2. **Every agent:** pin both keys and restart (with a root executor, also list
   both keys, one per line, in `/etc/machinarchy/executor/trusted-keys`):
   `MACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY=<current>,<next>`. A restart
   keeps the identity and lease (they are in the state file).
3. **Controller:** sign with the next key (make it current). Agents pinning
   both keys do not notice.
4. **Every agent, later:** pin only the new key.
5. **Controller:** retire the old key.

An agent that skipped step 2 logs `discarding unauthenticated or malformed
command` after step 3; pin both keys on it and restart.

## After a crash

Operations that were running when the agent stopped are reported `unknown`
on restart and never run again: check the host before retrying. Results not
yet acknowledged by the controller are republished.

## Controller unreachable at start

With local convergence on, an enrolled agent asks the controller once. Without
an answer it logs `controller unreachable; running catalogs with the stored
identity` and keeps renewing: stored catalogs run until they expire, commands
accepted before the restart wait, and nothing is sent. `controller reachable
again` marks the first renewal, after which results go out and commands resume.
With local convergence off the agent waits for the controller.

## Revocation

When an owner revokes the agent, its next lease renewal fails with
`lease_revoked`; the agent clears its identity, replaces its key and stops.
To bring the host back, give it a new token: nothing has to be deleted. Run
`install.sh` with the new install blob (it waits for the join and says why it
failed), or set the token and start the service.
A revoked host that still has a token it can use joins again at its next start,
so remove reusable tokens from it. With local convergence on it also forgets every
catalog and cancels queued operations. An agent that is revoked while it
restarts offline applies its catalogs until the controller answers or they
expire, at most 24 hours after signing.

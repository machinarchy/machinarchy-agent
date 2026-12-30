# Security model

## Trust boundaries

| Boundary | Control |
|---|---|
| Controller → agent commands | Ed25519 signature by the pinned controller key, kind-bound signing input, addressee and validity-window checks (max 15 min), durable replay ledger, idempotent operation IDs |
| Replay exception (`operation.cancel`) | A cancel acts even when it cannot be saved (a full disk), and is left unacknowledged. Signature, agent and expiry still apply, and a recorded command ID is still refused. Until it is saved it can be replayed until it expires (at most 15 minutes); it can only stop that one operation. No other command acts without a save. |
| Agent enrollment | One-time enrollment token plus proof of possession of the agent key. The agent accepts only responses signed by the controller key, so a rogue responder cannot assign an identity. |
| Agent → controller | Renewals and results are signed by the agent key recorded at enrollment. No bearer lease token exists. |
| Transport | gRPC over TLS 1.2+ to the controller's agent gateway (https required in production, certificate always verified: a certificate made for the agent port by a pinned controller key, any other by the system roots and an optional private CA). When asked, the agent presents a self-signed client certificate for its identity key; whether one is required is a controller setting. The agent holds no broker address or credential; the gateway binds each command stream to the agent key and a live lease. |
| Agent → host (resident) | Only explicitly enabled capabilities. There is no shell. `systemctl` runs with a fixed argument layout (`--no-ask-password -- <verb> <unit>`), a local allowlist of exact units, the verbs start, stop and restart only, a minimal environment and bounded output. Privilege comes from a host polkit rule, never from the agent. `system.packages` runs `dpkg-query` or `rpm` with fixed arguments and takes no input. Custom facts are read, never executed, only from root-owned files that others cannot write. |
| Local state | One state file: 0600 file, 0700 directory, not a symlink, schema-validated, written atomically with fsync. It contains the agent private key. |

## Ephemeral mode (`exec --stdio`)

ADR-0006. Whoever can log in over SSH starts the executor and sends it the
controller key along with the request.

| Property | Detail |
|---|---|
| What the signature protects | Against mix-ups (wrong host, wrong kind, stale request) and replay **only**. It gives no protection against whoever controls the login account, who can sign requests with their own key and can already run commands. |
| Privilege | A task has the login user's privileges; logging in as root runs it as root. There is no host-side program allow list: the controller's execution policy and approvals are the only restriction. |
| What can run | `exec.run` (argv to `execve`, no shell added, though argv may name one) and `system.facts`. The resident agent has neither the `exec.run` task nor the `exec.request` kind. |
| Replay | A command ID is written durably to a ledger before anything starts. The ledger is pruned once a request is 2 minutes past expiry, so a host clock set back can make a pruned request valid again. A detached target that exists is adopted, never started again. |
| Replay exception (`cancel`) | ADR-0006 §7 amendment: `cancel` is accepted when the ledger is full or cannot be written. A recorded ID is still refused, and signature, host and expiry still apply. A `cancel` accepted this way can be replayed until it expires (at most 15 minutes); it can only stop that Operation and target. |
| Local state | `ROOT/exec` and everything below is owner-only. Detached runs keep program output there until cleanup or the retention sweep. argv and the session environment are written only until the supervisor takes them; they stay if it never does. |
| Logs | One line per task in `ROOT/exec/tasks.log`: time, task, Operation ID, outcome. Never argv, environment or output. `systemd` logs the unit name of a detached run, and the program is visible in the process list. |
| Lost runs | If a supervisor is killed, the run is `lost` and is never rerun; under `setsid` its program may still be running until `cancel`; `cleanup` and the sweep keep the target while it does. A program is identified by its first process (boot ID and start time): once that has exited, others left in its group are neither found nor signalled. |

## Root executor service (privileged tasks)

ADR-0007, machinarchy ADR-075 §4. Off unless installed
(`install.sh --privileged`), with an empty allow list. `install.sh` adds the
lines a person pasted on standard input, into a marked block; it refuses
folders, `exec.run` and `executor.upgrade`. A paste decides what the root
executor may do, so read it (ADR-0016).

| Property | Detail |
|---|---|
| Trust | **The controller signing key is root** for every task the host's allow list names. With `exec.run` listed, that is any command as root. |
| Local veto | `/etc/machinarchy/executor/allow`. The controller cannot change it, except by running a root command or upload the host already allows (`exec.run`, `executor.upgrade`), or through a `config.apply` scope that lets it write a file with that effect. |
| Configuration scope | `config.observe` and `config.apply` act only on targets a scope line of the allow list names (ADR-0008). The executor's and agent's binaries, rollback copies, keys, allow list, ledger, state, units and polkit rule are refused whatever the scope. Other files can still weaken them (for example a drop-in for every service, `sudoers`, `ld.so.preload`): **a broad write scope is root.** |
| File content | The text is never returned: a result names the differing properties, with old and new values for mode, owner and group only. **Content is still testable.** Whoever can submit tasks for a path learns whether a guessed content matches, and whether it exists and its owner, group and mode. The controller also holds the plan's fingerprint key, so it can try guesses against a fingerprint offline: a short or predictable file is not secret from it. A `config.apply` scope reveals all this without an observe line. |
| Secret content | Values come apart from the signed task, which binds each by a salted SHA-256, so whoever carries the task cannot swap one (ADR-0009). They are held in memory and written only to the item's file, mode `0600` by default and never world-readable. **The agent account, the SSH login and root on the host can read the values sent to it.** Someone who can read a stored task can test guesses against its digest, so use generated secrets. |
| File safety | Every parent directory must be root-owned, not writable by group or others and not a link, so no other user can redirect a write. POSIX ACLs are not checked: one that lets another user write such a directory defeats this. Replacement is a new root-only file renamed into place. One apply runs at a time; a change by anything else between the check and the write is overwritten. |
| Directory items | The same parent checks. Content is never read or changed, and removal takes an empty directory only. System directories, directories that hold protected paths or systemd units, and `.local` and `.local/state` are refused. Giving a directory to a user lets that user control everything later created in it, and no item can manage a path below it (ADR-0010). |
| Package items | Installing runs the package's scripts as root, so **a `config.apply package NAME` line trusts the host's repositories for that name** and for the new dependencies they give it. The tools run by fixed path and argv with a fixed environment and no shell; their output is not returned. Only the exact name is accepted, another package is never removed, upgraded or downgraded, and essential or protected packages are never removed. The check is a simulation just before the change: a change by anything else in between is not seen. dnf may import a repository's configured signing key when installing. `needrestart` is told to list only, so services are not restarted to pick up a change (ADR-0011). |
| Service items | **A `config.apply service NAME` line trusts what that unit runs**, often as root. `systemctl` runs by fixed path and argv with a fixed environment and no shell; its output is not returned. A change that would stop another directly related active unit is refused, and the way back to the host (SSH, D-Bus, NetworkManager, `systemd-*`, Machinarchy units) is never stopped or disabled. The check precedes the change: anything starting in between is not seen. `enable` and `disable` also act on what the unit's `[Install]` section names, and reload systemd (ADR-0012). |
| User and group items | **A `config.apply group` line for a privileged group (`sudo`, `wheel`, `docker`) is a path to root** for an account the controller may manage. The shadow tools run by fixed path and argv with a fixed environment and no shell; their output is not returned. UID 0, the agent and the controller's SSH logins are never changed; other administrators are not protected, so leave them off the allow list. No password, key or home directory is touched. A removed account's files stay, and a later account can get its number. The check precedes the change: anything in between is not seen (ADR-0013). |
| Who can reach it | root and members of `machinarchy-exec` (socket mode `0660`, plus a kernel peer-credential check). `machagent` and chosen SSH logins. |
| What they can do | Submit requests the controller signed. Not forge, change, replay or redirect them: the service verifies with its own `trusted-keys`, compares its own `host-id` and keeps its own ledger. They can see a request they carry, drop it, or delay it until it expires. |
| Replies | Unsigned. A compromised carrier can report any outcome, also `privileged_executor_missing` or `..._denied`, and still submit the request until it expires: such an answer is not proof that the task will not run. |
| From the caller | Only the envelope (the secret values it binds, the upgrade build, checked against the signed SHA-256). No key, path, allow list, environment or working directory. |
| Files | `trusted-keys`, `host-id` and `allow` are used only if they and their directory are root-owned and not writable by group or others; otherwise nothing runs. |
| Never mixed | The privileged mark is inside the signed body, so a signature for an unprivileged run is refused as root. A privileged request never falls back to the sender's privileges. |
| Agent sandbox | Unchanged: `NoNewPrivileges=true`, no setuid program. |
| Service sandbox | Deliberately small (`ProtectHome`, `PrivateTmp`, kernel and clock protections, bounded runtime): tasks must be able to administer the host. |
| Upgrade | A signed `executor.upgrade` replaces the root binary, with an older one too. Leave it off the allow list to prevent that. It keeps one previous build. |
| Replay | As in ephemeral mode: the ledger is pruned 2 minutes after expiry, so a clock set back can revive a pruned request. |
| Denial of service | At most 8 connections; a member of the group can occupy them. |
| Logs | One line per task in `/var/lib/machinarchy-executor/exec/tasks.log`; refusals are only in the replies. |

Logging in over SSH as root and running the uploaded executor without the
service has none of these host-side controls. Prefer the service.

## Threats addressed

- **Forged or replayed commands from anyone on the network path or inside the controller's queue.** The agent
  rejects them (signature, ledger, expiry).
- **Enrollment token replay.** The token is single-use; the registration call
  is unauthenticated by design, so the controller rate-limits it. Lease
  renewal carries no secret.
- **Agent impersonation.** Results and renewals must be signed with the key
  recorded at enrollment.
- **Crash during execution.** An operation that was running when the agent
  stopped is reported `unknown` and never replayed.
- **Resource exhaustion.** The queue, workers, input and output sizes, message
  sizes, the state file and the ledger are all bounded.

## Residual risks

- A compromised controller signing key can command every agent, and is root on
  hosts for the tasks their root executor allows. Keep it in an
  HSM or KMS where possible, and rotate it by redeploying the public key to
  agents.
- The root executor service is a root process that parses input from
  unprivileged callers.
- The gateway must limit streams, message sizes and call rates to bound denial of service.
- The Docker image uses Debian slim plus the `systemd` package to provide
  `systemctl`. Talking to D-Bus directly would allow a distroless image.

## Reporting

See [SECURITY.md](../SECURITY.md).

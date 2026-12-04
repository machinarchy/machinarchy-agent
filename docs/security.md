# Security model

## Trust boundaries

| Boundary | Control |
|---|---|
| Controller → agent commands | Ed25519 signature by the pinned controller key, kind-bound signing input, addressee and validity-window checks (max 15 min), durable replay ledger, idempotent operation IDs |
| Agent enrollment | One-time enrollment token plus proof of possession of the agent key. The agent accepts only responses signed by the controller key, so a rogue responder cannot assign an identity. |
| Agent → controller | Renewals and results are signed by the agent key recorded at enrollment. No bearer lease token exists. |
| Transport | gRPC over TLS 1.2+ to the controller's agent gateway (https required in production, certificate always verified, optional private CA). When asked, the agent presents a self-signed client certificate for its identity key; whether one is required is a controller setting. The agent holds no broker address or credential; the gateway binds each command stream to the agent key and a live lease. |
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
| Replay exception (`cancel`) | For review (ADR-0006 §7 amendment): `cancel` is accepted when the ledger is full or cannot be written. A recorded ID is still refused, and signature, host and expiry still apply. A `cancel` accepted this way can be replayed until it expires (at most 15 minutes); it can only stop that Operation and target. |
| Local state | `ROOT/exec` and everything below is owner-only. Detached runs keep program output there until cleanup or the retention sweep. argv and the session environment are written only until the supervisor takes them; they stay if it never does. |
| Logs | One line per task in `ROOT/exec/tasks.log`: time, task, Operation ID, outcome. Never argv, environment or output. `systemd` logs the unit name of a detached run, and the program is visible in the process list. |
| Lost runs | If a supervisor is killed, the run is `lost` and is never rerun; under `setsid` its program may still be running until `cancel`; `cleanup` and the sweep keep the target while it does. A program is identified by its first process (boot ID and start time): once that has exited, others left in its group are neither found nor signalled. |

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

- A compromised controller signing key can command every agent. Keep it in an
  HSM or KMS where possible, and rotate it by redeploying the public key to
  agents.
- The gateway must limit streams, message sizes and call rates to bound denial of service.
- The Docker image uses Debian slim plus the `systemd` package to provide
  `systemctl`. Talking to D-Bus directly would allow a distroless image.

## Reporting

See [SECURITY.md](../SECURITY.md).

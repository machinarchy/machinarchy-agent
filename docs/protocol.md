# Agent protocol v1

The contract lives in [`protocol/agentv1`](../protocol/agentv1) and is the single source
of truth for both sides. It depends only on the Go standard library, so the
controller can import `github.com/machinarchy/machinarchy-agent/protocol/agentv1`
directly. The golden fixtures in `protocol/agentv1/testdata` pin the wire format.

## Transport

The agent reaches the controller only through its **agent gateway**, a gRPC
service over TLS (ADR-059 in the machinarchy repository). The agent holds a
server URL, its enrolment token and its own keys; it knows no broker address
and holds no broker credential. What the controller uses internally to queue
commands is not part of this contract.

Service `machinarchy.agent.v1.AgentGateway` (constants in
[`protocol/agentv1/gateway.go`](../protocol/agentv1/gateway.go)). Messages are
the signed envelopes below, carried as opaque bytes with the content subtype
`agentv1` (no protobuf schema), so authenticity never depends on the transport.

| Method | Kind | Carries |
|---|---|---|
| `Register` | unary | signed `register.request`, answered with a signed `register.response` |
| `Renew` | unary | signed `lease.renew.request`, answered with a signed `lease.renew.response` |
| `SendResult` | unary | signed `result`, answered with an empty message; needs a live lease |
| `Secrets` | unary | signed `secrets.request`, answered with a signed `secrets.response`; needs a live lease and the client certificate (see [Secret values](#secret-values)) |
| `Commands` | bidirectional stream | the agent opens it with a signed `lease.renew.request` naming its current lease (sent within the clock skew); the controller then sends one signed `command` at a time and waits for the agent to send the command ID back as an acknowledgement |

Behaviour the agent relies on:

- A command is delivered **at least once, in order, one at a time** per agent.
  A command whose acknowledgement does not arrive (stream lost, agent
  restart) is delivered again on the next stream. Commands queued while the
  agent is offline are delivered when it reconnects.
- A stream is bound to the agent identity proven by its opening message. A
  copied lease ID is useless without the agent key. The controller closes the
  stream when the lease expires or the agent is revoked.
- Failures carry a generic gRPC status and no detail: `Unauthenticated` or
  `PermissionDenied` (not authorised, lease not live), `InvalidArgument`,
  `ResourceExhausted` (rate or stream limits), `Unavailable`.
- One exception to "no detail": when `Renew` is refused because `sent_at` of a
  known, unrevoked agent is outside the clock skew, the controller may add the
  gRPC trailer `machinarchy-server-time` (its time, RFC 3339, UTC) beside the
  same status. The agent puts in its log how far its clock is off. The trailer
  is not signed: it only words that message and changes nothing else. A
  controller that does not send it, and an agent that does not read it, behave
  as before.
- The agent verifies the controller's TLS certificate (see
  [Server certificate](#server-certificate)). There is no option to skip it.
- Over TLS the agent offers a client certificate for its identity key (see
  [Client certificate](#client-certificate)).

## Server certificate

Defined by ADR-135 in the machinarchy repository, on the agent side by
[ADR-0016](architecture/decisions/ADR-0016-join-with-one-paste.md). A
controller can make the certificate of the agent port itself and sign it with
its Ed25519 signing key, which every agent has pinned. No authority and no CA
file are needed for it.

- The agent offers `machinarchy-pinned` beside `h2` in ALPN. It is never chosen
  as the protocol: it tells the server that this agent accepts such a
  certificate. A server that does not know the name ignores it.
- A certificate with the DNS name `machinarchy-agent-gateway` must be signed by
  one of the pinned controller keys and be valid at the agent's time. Its host
  name is not compared. Neither a public authority nor a configured CA file can
  vouch for it, and a failure is final.
- Any other certificate is checked in the usual way, for the server URL's host
  name, against the system roots plus `MACHINARCHY_AGENT_SERVER_CA_FILE`: an
  older controller, or a proxy that ends TLS.

A signature on a certificate cannot be taken for one on a message: a message is
signed over a text that starts `machinarchy-agent/v1`, a certificate over DER.

## Client certificate

Defined by ADR-069 in the machinarchy repository. When the server asks for a
client certificate, the agent presents a self-signed one for its **identity
key** (Ed25519), generated in memory at each start and never written to disk.
There is no CA; the controller compares only the public key with the agent the
signed message names, and ignores names and dates. A server that does not ask
gets none. Message signatures and leases are unchanged, and so is the wire
format. A proxy in front of the gateway must pass TLS through, or the
controller sees no certificate.

## Envelope and signatures

Every message is an `Envelope`:

```json
{"v":1,"kind":"command","body":"<base64 of the exact JSON body>","sig":"<base64 Ed25519 signature>"}
```

The signature covers `"machinarchy-agent/v1" 0x00 kind 0x00 body`. Because the
kind is part of the signed input, a signature for one message type cannot be
replayed as another. Decoding is strict: unknown fields, trailing data and
oversized messages are rejected.

| Message | Signed by | Verified with |
|---|---|---|
| `register.request` | new agent key | the key inside the body (proof of possession), via `OpenRegisterRequest` |
| `register.response`, `lease.renew.response`, `command` | controller key (`Seal`, or `SealWith` for a key in a KMS) | the controller public key(s) pinned in agent config, via `OpenAny`: one key, or two during a rotation |

Signing-key rotation needs no wire change: the envelope carries no key ID,
and an agent pinning two keys accepts a message that either verifies.
`SealWith` takes any Ed25519 `crypto.Signer` and checks the returned signature
before sending, so a faulty KMS cannot emit messages agents reject.
| `lease.renew.request`, `result` | agent key | the key recorded at registration, via `OpenFromAgent` |

`register.response` and `lease.renew.response` no longer have
`nats_user_jwt`. Controllers before 0.6.0 may still send it, and strict decoding
refuses such a response.

## Flows

1. **Enrollment.** On first start the agent generates an Ed25519 key. It sends a
   `RegisterRequest` that carries a one-time enrollment token, its public key,
   its version and its capabilities. Retries reuse the same `request_id`, so the
   controller must treat the request as idempotent. The controller verifies the
   token, records the key and replies
   with `agent_id`, `host_id` and a `Lease`.
2. **Lease.** The agent renews every `heartbeat_interval_ms`. A response with
   `unknown_agent` or `lease_revoked` makes the agent delete its identity,
   replace its key with a new one and stop; it needs a new enrollment token to
   come back. At start, with a token configured, it joins with the new key
   instead of stopping. Unsent results and catalogs of the old identity are
   dropped. While the lease is
   expired, the agent leaves commands unacknowledged and reopens the command
   stream once the lease is renewed.
3. **Commands.** `operation.request`, `operation.cancel` and `result.ack`:
   - Each command has a unique `command_id`, the agent's `agent_id`, and a
     validity window of at most 15 minutes.
   - The controller de-duplicates on `command_id` when queueing.
   - The agent drops replays through a durable ledger and treats `operation_id`
     as the idempotency key.
   - An agent that cannot save a command leaves it unacknowledged. An
     `operation.cancel` still acts then: the operation is stopped or does not
     start, and its result is sent once it can be saved.
4. **Results.** The agent signs and sends with `SendResult`:
   - `accepted` as a best-effort notice;
   - one terminal status: `succeeded`, `failed`, `rejected`, `timed_out`,
     `cancelled` or `unknown`.

   It resends terminal results until it receives a `result.ack` command for
   that `operation_id`. `unknown` means the agent stopped mid-execution. The side
   effect may or may not have happened, so it must never be retried
   automatically.

## Capabilities

| Name | Input | Output | Enabled |
|---|---|---|---|
| `runtime.info` | `{}` | `RuntimeInfo` | always |
| `system.facts` | `{}` | `SystemFacts` | always |
| `system.packages` | `{}` | `SystemPackages` | always, except in containers |
| `service.status` | `ServiceStatusRequest` | `ServiceStatus` | `MACHINARCHY_AGENT_SERVICE_MANAGEMENT_ENABLED` + allowlist |
| `service.control` | `ServiceControlRequest` (`start`, `stop` or `restart`) | `ServiceControlResponse` | additionally `MACHINARCHY_AGENT_SERVICE_CONTROL_ENABLED` |

`SystemFacts` also lists `disks` and `interfaces`, bounded by `MaxFactDisks`,
`MaxFactInterfaces` and `MaxFactAddresses`; trailing entries are dropped to keep
the output within 16 KiB. Both are omitted outside Linux and inside containers.
Disks are local disk-backed filesystems, one per device (no network or FUSE
mounts). Interfaces leave out loopback, container and bridge devices, devices
that are down and have no MAC, and link-local addresses, and need `AF_NETLINK`. Older controllers ignore both
fields, so `ProtocolVersion` is unchanged.

`SystemFacts.custom` holds the operator's static facts from
`/etc/machinarchy/facts.d/*.facts` (see the runbook), bounded by
`MaxCustomFacts`, `MaxCustomFactKey` and `MaxCustomFactValue`.
`custom_truncated` is set when any input was left out. They are the last to be
dropped for the 16 KiB bound. Older controllers ignore both fields.

`SystemPackages` lists installed packages from `dpkg` or `rpm`, sorted, within
`MaxPackages`, `MaxPackagesOutput` and the agent's own output limit
(`MACHINARCHY_AGENT_OPERATION_MAX_OUTPUT_BYTES`, 64 KiB by default); `truncated`
is set when any package was left out. The call fails when neither manager is
available or none lists a package. A controller must check that an agent lists
`system.packages` before asking; older agents do not.

The resident agent offers no command or script execution. `exec.run` exists in
[ephemeral mode](#ephemeral-mode-exec---stdio) only.

## Ephemeral mode (`exec --stdio`)

ADR-0006. The controller starts the executor over its SSH channel, writes one
request to stdin, closes it and reads one reply from stdout. No enrolment,
configuration file, broker or listener is involved. Types and bounds are in
[`protocol/agentv1/exec.go`](../protocol/agentv1/exec.go).

```bash
machinarchy-agent exec --stdio --host-id HOST_ID [--state-root /absolute/dir]
```

`--host-id` is the host the request must be addressed to. `--state-root`
defaults to `~/.local/state/machinarchy`; it must match
`/[A-Za-z0-9._/-]{0,255}` and not contain `..`. The directory must be owned by
the login user; group and other write access is removed, and a sticky (shared)
directory is refused. Executor state is in its `exec/` subdirectory (mode
`0700`); the old runner's `ops/` is never read or changed. Nothing else goes on the
command line. `machinarchy-agent --version` prints the executor version and
`protocol vN`.

**stdin**, at most `MaxCommandMessageBytes` (`SealExec` builds it):

```text
<base64 controller public key>
<signed Envelope of kind "exec.request">
```

A privileged configuration task with secret bindings may have a third line, the
[secret values](#secret-values), of at most `MaxSecretValuesBytes` beyond that
bound (`AppendExecSecrets` adds it, `CutExecSecrets` splits it). Any other
request with such a line is refused as `invalid_request`.

The key comes with the request, so the signature guards against mix-ups and
replay only. The kind differs from `command`, so a signature never crosses
between the resident agent and ephemeral mode.

**Request body** (`ExecRequest`): `protocol_version`, `command_id`, `host_id`,
`operation_id`, `target_id`, `attempt`, `action`, `issued_at`, `expires_at`
(window at most 15 minutes, as for commands) and, by action:

| Action | Fields |
|---|---|
| `launch` | `launch`: `task`, `input`, `timeout_seconds`, `detach`, `max_output_file_bytes`, `retention_days` |
| `status` | `status` (optional): `stdout_from`, `stderr_from` |
| `cancel`, `cleanup` | none |

| Task | Input | Detach |
|---|---|---|
| `exec.run` | `{"argv":[...]}`, 1 to 256 arguments, no NUL | yes |
| `system.facts` | `{}` | no |

| Limit | Bound | Default |
|---|---|---|
| Timeout, attached | 1 – 3600 s | none |
| Timeout, detached | 1 s – 24 h | none |
| Output file cap, detached | 1 MiB – 100 GiB | 100 MiB |
| Retention, detached | 1 – 365 days | 7 days |

Every `command_id` is accepted once, so `status` and `cancel` repeat with a new
one each time. The one exception: a `cancel` is not refused because its ID cannot
be recorded (ledger full or unwritable), and may then be accepted again until it
expires. `operation_id` and `target_id` name a detached run.

**stdout** carries one reply line, `@@machinarchy-exec1 ` followed by the JSON
`ExecReply`, at most `MaxExecReplyBytes` (`ParseExecReply` reads it). Ignore
every other line: shell start-up output and the empty keep-alive lines written
during an attached run. The reply is not signed. No reply means the outcome is
unknown. The exit status is 0 when a reply was written (also a refusal), 2 for
bad arguments (an `invalid_request` refusal is still written) and 1 when no
reply could be written.

A reply has `protocol_version`, `executor_version`, `command_id` (empty when the
request was not verified) and one of:

- `refusal` (`code`, `message`): nothing was started.
- `state` (`launch`, `status`): `running`, `exited`, `lost`, `missing` or
  `unsupported`, with `existing`, `supervisor`, `exit_code`, `timed_out`,
  `cancelled`, `stdout`, `stderr` and `output` (`system.facts`) as they apply.
- `ack`: `sent` or `done` for `cancel`, `done` or `busy` for `cleanup`.

| Refusal code | Meaning |
|---|---|
| `invalid_request` | malformed, oversized, trailing data, wrong kind, unknown field, bad argument or input |
| `unsupported_version` | another protocol version |
| `bad_signature` | not signed by the key sent with it |
| `wrong_target` | addressed to another host |
| `expired` | past `expires_at` |
| `clock_skew` | issued more than 2 minutes in the future; check the host's clock |
| `replayed` | `command_id` already used |
| `unknown_task` | not `exec.run` or `system.facts` |
| `busy` | this target is being launched, or the replay ledger is full (never for `cancel`) |
| `unsupported_platform` | not Linux amd64 or arm64 |
| `unavailable` | the state directory or the supervisor failed |

**Running a program.** argv goes to `execve`; no shell is added, though argv may
name one. An `argv[0]` without `/` is looked up in the absolute directories of
the session's `PATH`, then `/usr/local/sbin`, `/usr/local/bin`, `/usr/sbin`,
`/usr/bin`, `/sbin`, `/bin`; the program gets that `PATH`. It inherits the rest
of the session's environment, starts in the login user's home, reads
`/dev/null`, has umask `077` and its own process group. Not found exits 127 and
not runnable 126, with the reason on stderr; neither is a refusal. A signal
exits 128 plus its number. On timeout or cancel the group gets TERM, and KILL
after 10 s.

**Attached** (`detach` false): one reply when the program ends, with up to
`MaxExecAttachedStreamBytes` per stream (the first 15 KiB in `data`, the end in
`tail`, the gap counted in `dropped`). If the session ends first (HUP, TERM,
INT or stdout closed) the program is stopped as on cancel.

**Detached** (`exec.run` only): the executor starts a supervisor (as root with
a running system manager, `systemd-run`; as another user with lingering and a
reachable user manager, `systemd-run --user`; otherwise `setsid`) and replies
`running`.

- A launch for a target that already exists adopts it (`existing`) and never
  starts the program twice. While another launch is in progress it is `busy`.
- `status` returns up to 32 KiB per stream from the given offsets. The first
  15 KiB are always delivered; past them a reader more than 32 KiB behind
  skips to the end, and `from` says where the data starts.
- `lost` means there is no exit status and no supervisor. The outcome is
  unknown; never rerun it automatically.
- `cancel` answers `sent` when a running program is being stopped, else `done`.
  After `done` for a `lost` target whose supervisor never started, the program
  cannot run any more. When the cancel cannot be marked (a full disk), the
  program is signalled instead; the run may then not be flagged `cancelled`. If
  that is not possible either, `cancel` is refused as `unavailable`.
- `cleanup` removes a finished, lost or missing target; `busy` if running, or
  `lost` with its program still running (`cancel` it first).
- A new launch sweeps finished and lost targets older than their retention,
  except lost ones whose program still runs.
- The output cap is a file size limit (`RLIMIT_FSIZE`), so it applies to every
  file the program writes.

**Versions.** The controller supports executor protocol N and N-1. Decoding is
strict: a new field in a request is refused by an older executor.

## Privileged tasks (root executor service)

ADR-0007. A task is privileged only when its signed request says so:

| Request | Fields |
|---|---|
| `command`, `operation.request` only | `privileged: true` and `host_id` (both or neither) |
| `exec.request` | `privileged: true`; `host_id` as always |

Both fields are omitted when unset, so `ProtocolVersion` stays 1. An older agent
or executor rejects them as unknown fields: it never runs a privileged task
unprivileged. A resident agent that old discards the command without a result,
so check its version first.

The agent, or `exec --stdio`, forwards the signed envelope unchanged (without
the key line) to `/run/machinarchy/executor.sock`. It never runs it itself, and
an unprivileged request never goes there.

| Task | Input | Output | Resident agent | `exec --stdio` |
|---|---|---|---|---|
| `executor.probe` | `{}` | `ExecutorProbe` | yes | yes |
| `executor.upgrade` | `ExecutorUpgradeInput` (`sha256`, `size` up to `MaxExecutorBytes`) | `ExecutorUpgrade` | yes | yes |
| `system.facts` | `{}` | `SystemFacts` | no | yes |
| `exec.run` | `ExecRunInput` | exit status and output, as attached | no | yes |

Only an attached `launch` is accepted: `detach`, `status`, `cancel` and
`cleanup` are refused as `invalid_request`.

**On the socket** (one connection, one request): the envelope as one line of
JSON; for a task with secret bindings, then the line of values when there are
any; for `executor.upgrade`, then exactly `size` bytes, which are the sender's
own executable; then the sender half-closes. The service answers with empty
keep-alive lines and one framed `ExecReply`. Closing the connection stops a
running program. The service checks the caller's group, the signature against
its own trusted keys, the host ID, the validity window, its replay ledger and
its allow list, in that order.

**Results.** Over `exec --stdio` the reply is the service's (its
`executor_version` is the root executor's); no reply means unknown. The resident
agent turns it into a `Result`:

| Outcome | `status` | `code` |
|---|---|---|
| no socket | `rejected` | `privileged_executor_missing` |
| socket closed to the caller, or caller not in `machinarchy-exec` | `rejected` | `privileged_executor_denied` |
| task not in the host's allow list | `rejected` | `task_not_allowed_on_host` |
| another refusal | `rejected` | the refusal code (`bad_signature`, `wrong_target`, `expired`, `replayed`, …) |
| sent, no reply (also on cancel or timeout in the agent) | `unknown` | `privileged_reply_lost` |
| sent, agent shutting down | `unknown` | `agent_shutdown` |
| exit status, output | as for local operations | |
| privileged task the resident agent does not forward | `rejected` | `capability_unavailable` |

The resident agent waits for the reply for the command's (or catalog's) signed
`timeout_ms` plus 15 seconds, then hangs up; its own
`MACHINARCHY_AGENT_OPERATION_TIMEOUT` does not apply to a forwarded task.

The same four codes are `ExecRefusal.Code` values. `executor.probe` and
`executor.upgrade` are not advertised capabilities.

## Configuration documents (`configv1`)

`protocol/configv1` is the `machinarchy.io/config/v1` document and its item
types (controller ADR-076, ADR-077, ADR-079). It is not a wire message and
does not change `ProtocolVersion`. The configuration tasks use it.

```json
{"apiVersion": "machinarchy.io/config/v1",
 "items": [{"id": "motd", "type": "file",
            "spec": {"path": "/etc/motd", "content": "Managed\n", "mode": "0644"}}]}
```

Call `DecodeDocument` on submitted JSON, then `Document.Validate`. Both return
`Errors`: item `id`, JSON pointer and code, at most 50, never a submitted
value. A field name appears in a pointer only if it has the shape of a name.

- **Document:** `apiVersion` and 1 to 100 `items`, each with `id`, `type` and
  `spec`. An `id` is 1 to 63 characters,
  `^[a-z0-9]([a-z0-9_.-]*[a-z0-9])?$`, not a UUID, unique in the document.
- **Refused:** unknown fields (also differing only in case), unknown
  `apiVersion` or `type`, wrong JSON types and `null`, duplicate keys, unpaired
  surrogates, trailing data, text over 256 KiB, nesting over 10.
- **Left to the caller:** YAML, the canonical form and its 48 KiB bound, and
  two items with the same target key.

`file` spec:

| Field | Rule |
|---|---|
| `path` | Required. Absolute, already clean, not `/`, no control characters, at most 4096 bytes. The target key, in namespace `path` |
| `state` | `present` (default) or `absent`. `absent` allows no other field but `path` |
| `content` or `contentFrom` | Exactly one when present. `content`: UTF-8 without NUL, at most 32 KiB |
| `contentFrom.secret` | `id` (lowercase UUID) and `version` (integer from 1, written without a fraction or exponent) |
| `owner`, `group` | A name, `^[a-z_][a-z0-9_-]{0,31}$`; default `root`. No numeric IDs |
| `mode` | A string, `^0[0-7]{3}$`; default `"0644"`, or `"0600"` with `contentFrom`, which also refuses a world-readable mode |

`directory` spec (ADR-0010):

| Field | Rule |
|---|---|
| `path` | As for `file`, and in the same namespace: a `file` and a `directory` item with one path conflict |
| `state` | `present` (default) or `absent`. `absent` allows no other field but `path`, and removes an empty directory only |
| `owner`, `group` | As for `file` |
| `mode` | A string, `^0[0-7]{3}$`; default `"0755"` |

Nothing is recursive and missing parents are never created. A path that is not a
directory fails with `precondition_failed`, as does removing a directory with
content. System directories and directories holding protected paths are refused
with `not_allowed`. Executors without the type answer `unsupported_item`.

`package` spec (ADR-0011):

| Field | Rule |
|---|---|
| `name` | Required. `^[A-Za-z0-9]([A-Za-z0-9+._-]*[A-Za-z0-9+._])?$`, at most 128 bytes. The target key, in namespace `package` |
| `state` | `present` (default) or `absent` |

Only whether the package is installed is managed, never its version: nothing is
upgraded and repository metadata is not refreshed by request. `precondition_failed`
means that no package of exactly this name is available, or that the change would
remove, upgrade or downgrade another package. Removing an essential or protected
package is `not_allowed`. A held package-manager lock is waited for until the
task's deadline. A change that has started is not stopped by a cancellation or
the deadline, so a task can outlast its timeout. Give tasks that install enough
time. Executors without the type answer `unsupported_item`.

`service` spec (ADR-0012):

| Field | Rule |
|---|---|
| `name` | Required. An exact `.service` unit name, at most 255 bytes, not a template. The target key, in namespace `service` |
| `state` | `running` or `stopped` |
| `enabled` | `true` or `false` |

At least one of `state` and `enabled` is required; the other is not managed.
`precondition_failed` means that the unit does not exist, is masked or an alias,
needs a `daemon-reload`, cannot be enabled or disabled, that the change would
stop another active unit, or that systemd reported a failure. Stopping or
disabling SSH, D-Bus, NetworkManager, `systemd-*` or `machinarchy-*` units is
`not_allowed`. A unit that ends right after starting fails verification. A
change that has started is not stopped by a cancellation or the deadline, so a
task can outlast its timeout. Executors without the type answer
`unsupported_item`.

`user` and `group` specs (ADR-0013):

| Field | Types | Rule |
|---|---|---|
| `name` | both | Required, `[a-z_][a-z0-9_-]{0,31}`. The target key, in namespace `user` or `group` |
| `state` | both | `present` (default) or `absent`; `absent` takes `name` only besides it |
| `uid`, `gid` | `user`, `group` | 1 to 2147483647; set only at creation |
| `system` | both | `true` or `false`; used only at creation |
| `group` | `user` | The primary group; without it, creation makes one with the user's name |
| `groups` | `user` | The exact supplementary groups, at most 32; `[]` removes all |
| `home` | `user` | An absolute path, set only at creation; never created or removed |
| `shell` | `user` | An absolute path listed in `/etc/shells`, or `nologin` or `false` |
| `comment` | `user` | At most 256 bytes, no `:` or control characters |

What is left out is not managed. Passwords are never read or set. Only accounts
in `/etc/passwd` and `/etc/group` are managed. `precondition_failed` means that
a named group does not exist, a uid, gid or home differs, the shell is not
listed, the user has running processes, the group still has users, another
account source holds the name, or the account tool refused. `not_allowed` covers
UID 0, `nobody`, `machagent`, members of `machinarchy-exec`, the groups `root`,
`shadow`, `disk`, `machagent` and `machinarchy-exec`, removal of an ID below
1000, and a group the host scope does not grant. Executors without the types
answer `unsupported_item`.

Defaults are applied by the executor and not stored in the document.

`schema/*.json` are JSON Schemas (draft 2020-12) of the same shape. They cannot
express every rule above (duplicates, byte limits, text bounds, integer
spelling), so the Go functions are the authority. `testdata/` holds valid and
invalid documents with their expected errors, for every implementation to run.

## Configuration tasks (`config.observe`, `config.apply`)

Privileged tasks of the root executor service only (ADR-0008), sent as a
privileged `operation.request` or attached `exec.request`. Input is
`configv1.TaskInput`:

```json
{"fingerprintKey": "<32 random bytes, base64>",
 "items": [{"id": "motd", "type": "file", "spec": {}, "fingerprint": "sha256:…"}]}
```

`fingerprint` is required for `config.apply` and refused for `config.observe`.
A badly shaped input refuses the task (`DecodeTaskInput`); an unknown type or
invalid spec fails that item only. Output is `configv1.TaskOutput`: one result
per item, in input order, with the statuses, error classes and bounds of the
controller's item provider contract.

An item may hold `requires`, a list of ids of other items of the same task
(ADR-0014, machinarchy ADR-084): at most 16 entries and 256 for the task, each
naming an item of the task, with no self-reference, duplicate or cycle; else the
task is refused. Items run in a topological order, the earliest in the input
first among those that are ready, so a task without `requires` runs in input
order. In `config.apply`, an item whose required item ended `failed`, `unknown`,
`not_run` or `skipped` is not started: its result has status `skipped`, error
class `dependency_failed` and `blockedBy`, the ids (at most 16) of the direct
dependencies that stopped it. A task that is cancelled or timed out leaves every
unstarted item `not_run`, never `skipped`. `config.observe` never skips. An
executor older than this field refuses an item that holds it as
`unsupported_item`.

A task that ran **succeeds** whatever its items report, also when its timeout
or a stop left items `failed` or `not_run`: the caller reads the items. If the
connection or session ends, the work stops, except a package or service
change already started, and the outcome of the task is
unknown. An agent whose output limit is below the result reports
`output_too_large` even though items may have changed; keep the default
64 KiB.

The root service refuses a task with no scope line for it with
`task_not_allowed_on_host`, and an item outside the scope with `not_allowed`.
A `present` item with `contentFrom` whose value was not delivered or does not
match fails with `secret_unavailable`. The root service runs one `config.apply` at a time; one
that gets no turn within its timeout reports its items `not_run`. The resident
agent rejects a command with `queue_full` when its unfinished privileged
commands would exceed 8 MiB.

## Catalogs and local convergence (ADR-0015)

An agent started with `MACHINARCHY_AGENT_LOCAL_CONVERGENCE_ENABLED=true` keeps
controller-signed catalogs and re-applies them on a schedule.

- **Catalog** (kind `catalog`, body `agentv1.Catalog`): `catalog_id`, `agent_id`,
  `host_id`, `assignment_id`, `revision`, `issued_at`, `expires_at` (at most 24 h
  after `issued_at`), `interval_seconds` (300 to 86400), `timeout_ms` (below the
  interval) and `input`, a `config.apply` task input with a fingerprint key, no per-item
  fingerprints (an item that has one is refused) and no secret bindings. A
  catalog run is not pinned to an observed state (`stale_plan` does not apply):
  the signed catalog is the approval of the desired state. Golden fixture: `protocol/agentv1/testdata/catalog.json`.
- **Commands** `catalog.install` (input: the catalog envelope) and
  `catalog.remove` (input `{"catalog_id": "..."}`), with an `operation_id` as
  any command. Their results use capability `catalog.install` or
  `catalog.remove`. Codes: `local_convergence_disabled`, `catalog_stale` (equal
  or older revision of the assignment is held), `catalog_unusable`,
  `queue_full` (4 catalogs held), `expired_before_execution`, `invalid_input`.
- **Offline and revocation.** Runs need no connection, also after a restart
  (the agent then consumes no command until a renewal succeeds). A renewal
  answered with `unknown_agent` or `lease_revoked` makes the agent forget all
  catalogs; after a new enrollment send them again.
- **Runs** are privileged `config.apply` requests whose envelope is the catalog.
  The root executor service verifies it with the host's trusted keys, refuses it
  after `expires_at`, and records one run per catalog and half-interval slot.
- **Results** of a run the agent started carry `catalog_id` and
  `catalog_revision`, and when relevant `dropped_results` (a gap) and
  `catalog_suspended`. They are republished until acknowledged; deduplicate by
  `operation_id`, which the controller has not issued: acknowledge it with
  `result.ack` all the same.

## Secret values

Machinarchy ADR-079 §3, ADR-0009. A signed task input never holds a value. It
holds one binding per referenced secret version, omitted when there is none:

```json
{"secrets": [{"id": "<secret id>", "version": 3,
              "salt": "<32 random bytes, base64>", "digest": "sha256:<hex of SHA-256(salt || value)>"}]}
```

`configv1.BindSecret` makes a binding. The values travel apart from the task as
one line of JSON (`configv1.EncodeSecretValues`):

```json
{"values": [{"id": "<secret id>", "version": 3, "value": "<base64>"}]}
```

A value is 1 byte to 32 KiB; all values of a task are at most 64 KiB, which
also bounds what one task can reference. The agent, `exec --stdio` and the root
service drop a value that does not match its binding.

- **Over SSH:** the third line of `exec --stdio` input.
- **Resident agent:** when it starts a task with bindings it calls `Secrets`
  with `SecretsRequest`: `protocol_version`, `request_id`, `agent_id`,
  `lease_id`, `command_id`, `sent_at`. `SecretsResponse` repeats
  `request_id`, `agent_id` and `command_id` and carries the line above as
  `secrets`. A failed call is not retried: the items that need a value fail
  with `secret_unavailable`, the others run.
- Values are held in memory only: not in the agent state, the executor ledger,
  results or logs.

An agent or executor older than this rejects `secrets` in a task input as an
unknown field, so send bindings only to one that supports them.

## What the controller must implement

machinarchy implements this in `internal/agentgateway`.
`internal/fakecontroller` is a reference gateway (in-process gRPC) for this
repository's integration tests. A controller must:

- **Keys and tokens:**
  - Hold an Ed25519 signing key, and distribute its public key to agents.
  - Issue single-use, short-lived enrollment tokens and compare them in
    constant time.
- **Agent records:** persist `agent_id`, `host_id`, the public key, the lease
  and the registration `request_id` for idempotent retries.
- **Gateway service:** serve `machinarchy.agent.v1.AgentGateway` over TLS
  with the five methods above, rate-limit unauthenticated calls, bound the
  number of open streams, and cap message sizes.
- **Secrets:** answer only a caller whose client certificate holds the key of
  the signing agent (also when certificates are otherwise `optional`), with a
  live lease, for an unexpired command sent to that agent, and with only the
  versions that command binds. Never store or log a value, and keep it out of
  the command queue and broker.
- **Command queue:** a durable queue per agent with at-least-once delivery in
  order; an agent can never receive another agent's commands.
- **Responders and results:**
  - Answer register and renew requests with signed responses.
  - Verify results with `OpenFromAgent` (the signed agent ID is the identity;
    require a live lease), upsert by `operation_id`, then send `result.ack`.

# ADR-0009: Secret value delivery for configuration tasks

- Status: Proposed 2026-12-08 (controller roadmap 50.2). Implemented as
  described; the owner has not accepted the choices below.
- Date: 2026-12-08

## Context

Machinarchy ADR-079 §3 fixes that tasks hold references only, that values reach
a host over SSH stdin or a request over the agent's client certificate, and that
the signed task binds each value by a random 32-byte salt and
`SHA-256(salt || value)`. It does not fix the wire format. This ADR does, and
replaces ADR-0008 D6.

## Decisions

- **D1. Bindings** are a `secrets` list in `configv1.TaskInput`, one per secret
  version, not per item.
- **D2. Values** are one `SecretValues` line, the same over SSH, in the gateway
  answer and on the executor socket. `agentv1` carries it as opaque bytes so
  that it keeps depending on the standard library only.
- **D3. Gateway method** `Secrets`: the agent names a command, never a
  reference, so the controller decides what the command may read.
- **D4. Bounds:** 32 KiB a value, as inline content; 64 KiB a task.
- **D5. Failure:** no retry and no cache. The task runs and the items without a
  value fail with `secret_unavailable`.
- **D6. Agent state** keeps the command ID and the bindings (salt and digest, no
  value) until the operation is done.

## Not covered

- Results are not searched for values: providers must not echo them. The
  controller masks stored results (machinarchy ADR-079 §4).
- Values are not wiped from memory; the process that holds them for the root
  service ends with the task, the resident agent does not.

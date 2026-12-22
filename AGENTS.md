# Repository instructions

## Project boundary

This repository contains the Machinarchy Agent runtime and the agent wire
contract. It must not own controller persistence, workspace/RBAC policy, host
inventory, enrollment issuance or authoritative leases.

`protocol/agentv1` is the single source of truth for the controller ↔ agent
contract. It must depend only on the Go standard library. Any wire change must:
- update the golden fixtures (`cd protocol && go test ./agentv1 -run Golden -update`; `protocol/` is its own module);
- update `docs/protocol.md`;
- bump `ProtocolVersion` if it is not backward compatible.

## Product scope

The resident agent's only capabilities are `runtime.info`, `system.facts`,
the read-only `system.packages` inventory (ADR-0005), and opt-in
`service.status` / `service.control` for exact local systemd unit allowlists
(start, stop, restart only). Ephemeral mode (`exec --stdio`, ADR-0006) offers
only `exec.run` (argv to `execve`, no shell added) and `system.facts`. The
resident agent must refuse `exec.run`. The **root executor service**
(ADR-0007) offers only `system.facts`, `executor.probe`, `executor.upgrade`,
attached `exec.run` (from ephemeral mode) and `config.observe` / `config.apply`
with the `file`, `directory`, `package`, `service`, `user` and `group` item
types (ADR-0008, ADR-0010, ADR-0011, ADR-0012, ADR-0013; dependencies between items, ADR-0014), each only when in the host's allow list. The resident agent runs none of these as root itself and never forwards
`exec.run`. Shell, script or any other command
execution, package management beyond installing and removing one named package,
file management beyond those two types, service control beyond what ADR-0012
allows, account management beyond what ADR-0013 allows, local scheduled convergence beyond what ADR-0015 allows (opt-in, signed catalogs, no secrets), firewall, network or Kubernetes
features need an explicit product decision recorded as an ADR.

## Package layout

| Package | Responsibility |
|---|---|
| `cmd/machinarchy-agent` | Composition root only |
| `protocol/agentv1` | Wire contract, signing, validation |
| `protocol/configv1` | Configuration document and item types; standard library only |
| `internal/schemacheck` | Tests only: `configv1` JSON Schemas against its fixtures |
| `internal/config` | Environment loading and validation |
| `internal/state` | The one durable state file |
| `internal/app` | gRPC gateway connection, enrollment, lease, command consumer |
| `internal/dispatch` | Execution, recovery, result outbox |
| `internal/capabilities` | Host capabilities |
| `internal/ephemeral` | `exec --stdio`: one signed request, replay ledger, detached runs (ADR-0006) |
| `internal/providers` | Configuration item providers, run by the root executor service only (ADR-0008) |
| `internal/rootexec` | Root executor service: one signed privileged request per connection (ADR-0007) |
| `internal/forward` | Client of the root executor socket |
| `internal/fakecontroller` | Reference controller for integration tests |

Do not create a catch-all package. Keep packages small and avoid dependency
cycles.

## Engineering requirements

- Treat all broker input as untrusted. Verify signatures before acting.
- Every capability must be registered explicitly, validated, bounded and
  cancellable.
- Bound queues, worker counts, message sizes, timeouts and output sizes.
- Never log credentials, tokens, private keys or operation payloads.
- Never replay an operation that may have started; report it as `unknown`.
- Do not add a broker, HTTP server or persistence dependency without an ADR.
- Docker deployment stays non-root and non-privileged: no Docker socket, no
  host PID or network namespaces, no host-root mount. The host D-Bus socket is
  mounted only by the explicit systemd overlay.

## Change log requirement

For every change, update `ChangeLogAI.md` with the date, files changed, reason
and the verification actually performed. Also update `CHANGELOG.md` for
user-visible changes.

## Required checks

```bash
make check
```

This runs fmt-check, tidy-check, vet (host, linux/amd64, linux/arm64),
test-race (including integration tests against the in-process gRPC gateway of
`internal/fakecontroller`), lint, build and deployment-check. Also run `make vuln` before a release.

<!-- machinarchy-ai-workflow:begin -->
## AI workflow
- Roadmap: `.plan/PLAN.md` (local-only: never stage or commit `.plan/`). `/next` executes steps; `/roadmap` creates or refreshes it.
- One logical step per run. Never start future or unplanned work.
- Read narrowly: the step's files, their tests, direct dependencies. Prefer `rg` and line ranges over whole files; no repo-wide scans. Listed paths are a starting scope, not a limit when correctness needs more.
- Never claim a check passed unless it ran and passed. Report checks not run.
- Never trade correctness, security, or required tests for fewer tokens.
- Be terse: no restating the task, no file dumps, no narration.
<!-- machinarchy-ai-workflow:end -->

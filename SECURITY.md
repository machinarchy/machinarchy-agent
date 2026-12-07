# Security Policy

## Supported versions

Security fixes are applied to the latest supported release. Upgrade to the
latest compatible Agent release unless a security advisory states otherwise.

## Reporting a vulnerability

Do not report security vulnerabilities in public issues. Use GitHub's private
vulnerability reporting for this repository, or contact the maintainers
through the private security contact configured in the GitHub repository.

Include the affected version, deployment context, reproduction steps and
potential impact. Do not include real credentials, private keys or customer
payloads.

## Security expectations

- Production connections to the controller require TLS with certificate
  verification; there is no option to skip it.
- Agent credentials and identity state must be readable only by the service
  account (normally mode `0600`; parent state directory `0700`).
- Agent messages are untrusted until protocol, identity, host, lease and
  capability checks succeed.
- The controller remains authoritative for identity and lease validity.
- Capabilities must be explicitly registered and bounded.
- The resident agent does not expose generic remote command or shell-script
  execution. `exec --stdio` runs commands for whoever already has a login on
  the host ([docs/security.md](docs/security.md#ephemeral-mode-exec---stdio)).
- Service management is opt-in, exact-allowlist based and constrained by the
  Agent OS identity and host systemd/Polkit policy.
- Secrets and sensitive operation output must never be written to logs.
- The optional root executor service listens on a local Unix socket for its
  group only and runs only controller-signed tasks the host allows
  ([docs/security.md](docs/security.md#root-executor-service-privileged-tasks)).
- No inbound listener is required by the current architecture.
- The agent holds no broker address or credential. The controller's gateway
  must bind each command stream to the agent identity proven by a signed,
  lease-bound request, so an agent can never read another agent's commands.

## Known limitations

Inbound commands arrive on a gateway stream with explicit acknowledgements,
but delivery remains at-least-once. Registration, lease renewal and result
delivery are unary gateway calls; terminal results are retried from the local
result outbox until the controller sends an acknowledgement after committing
persistence. Local deduplication and controller redelivery do not provide
exactly-once execution. A crash after an external
side effect can result in `unknown`, which must not be automatically retried
without an explicit policy.

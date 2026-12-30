# ADR-0016: Join with one paste, on the agent side

- Status: Accepted 2026-12-30 (owner; builds on Machinarchy ADR-135, accepted
  2026-12-27).
- Date: 2026-12-30
- Amended: 2026-12-30 by Machinarchy ADR-137 (accepted 2026-12-30): the script
  of a server takes the one-time token and the lines as arguments, or asks for
  the token on the terminal. Every account on the host can read an argument
  while the script runs, and it can stay in the `sudo` log and the shell
  history; a token that was not used stays valid until it expires or is revoked.
- Amends: [ADR-0007](ADR-0007-root-executor-service.md) (§5: the installer may
  add lines to the allow list)

## Context

Machinarchy ADR-135 lets a machine join with one paste, without certificate
files and without a second run for the root executor service. It decides the
whole flow and gives the reasons. Two points change what this repository trusts
or does as root. When accepted, nothing was built; the certificate check (§1)
and the installer's lines (§2) are built since 2026-12-30.

## Decision

1. **The agent accepts a certificate that a pinned key has signed** (ADR-135
   §1).
   - It offers `machinarchy-pinned` beside `h2` in ALPN.
   - A certificate with the name `machinarchy-agent-gateway` must be signed by
     one of the pinned controller keys and be valid now. Neither the public
     authorities nor a configured CA file can vouch for it, and a failure is
     final: there is no second check of another kind.
   - Any other certificate is checked as today, for older servers and for a
     proxy that ends the encryption.
   - The client certificate of the agent does not change.
2. **The installer may add lines to the allow list of the root executor
   service** (ADR-135 §5, Machinarchy ADR-133 §4).
   - The lines come on standard input of the run that a person starts as root,
     or as `--allow` arguments of it (amended, below).
     No task, the resident agent or the root service writes the list.
   - Each line is checked with the rules of the protocol module.
   - They go only into the block marked `# machinarchy: begin` and
     `# machinarchy: end`. Lines outside it are never changed or removed.
   - The installer shows the lines at the end.

## Consequences

- No new capability and no wire message. The ALPN name and the certificate name
  are part of the controller ↔ agent contract and go into `docs/protocol.md`.
- A stolen controller signing key is now enough to pose as the server to an
  agent; the key of a TLS certificate is no longer needed as well.
- An agent that does not know a new signing key cannot connect to a server that
  uses its own certificate.
- A paste decides what the root service may do. Whoever runs it is root on the
  machine already, but has to read the lines: a broad write scope is root
  (ADR-0007, `docs/security.md`). The server alone cannot change the list.

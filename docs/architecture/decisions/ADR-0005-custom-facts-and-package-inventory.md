# ADR-0005: Static custom facts and a read-only package inventory

**Status:** Accepted 2026-12-02. The controller side of the decision is
machinarchy ADR-070, which the owner accepted; it defines the bounds.

## Context

The product needs hosts to be selectable by installed packages and by values
the operator defines. `AGENTS.md` requires a recorded decision before any
package or file feature, and ADR-0003 allows only explicit, bounded
capabilities.

## Decision

- `system.facts` also reports custom facts from `/etc/machinarchy/facts.d/*.facts`:
  `key=value` lines read as data, never executed. The directory and files must
  be owned by root and not writable by group or others; links and special
  files are refused. The path is fixed.
- A new capability `system.packages` lists installed packages with
  `/usr/bin/dpkg-query` or `/usr/bin/rpm`, fixed arguments, no shell and no
  input. It is read-only, always registered outside containers.
- Both are bounded, and anything left out is reported (`custom_truncated`,
  `truncated`). An empty package list is an error, not a result.

This is inventory only. Installing, removing or updating packages and writing
files remain out of scope.

## Consequences

- The package list and custom facts are sent to the controller. Custom facts
  must not hold secrets.
- The agent now runs one more fixed binary besides `systemctl`.
- Containers report custom facts only from their own filesystem, and no
  packages.

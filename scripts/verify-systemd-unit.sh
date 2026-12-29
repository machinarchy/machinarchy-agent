#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"

# systemd-analyze accepts a unit that gives the agent up after a few failures,
# so these settings are checked as text, also where there is no systemd.
unit="${repo_root}/deployments/systemd/machinarchy-agent.service"
for setting in StartLimitIntervalSec=0 Restart=on-failure RestartSec=5s \
  RestartSteps=5 RestartMaxDelaySec=60s RestartPreventExitStatus=78; do
  if ! grep -qx -- "${setting}" "${unit}"; then
    echo "machinarchy-agent.service: missing ${setting}" >&2
    exit 1
  fi
done
if ! command -v systemd-analyze >/dev/null 2>&1; then
  echo "systemd-analyze not installed; skipping systemd unit verification."
  exit 0
fi

tmp_root="$(mktemp -d)"
trap 'rm -rf -- "${tmp_root}"' EXIT
mkdir -p \
  "${tmp_root}/usr/local/bin" \
  "${tmp_root}/usr/local/libexec/machinarchy" \
  "${tmp_root}/usr/lib/systemd/system" \
  "${tmp_root}/etc/systemd/system"

# Provide an inert executable and minimal target units so systemd-analyze can
# validate syntax/dependencies without requiring an Agent installation.
printf '#!/bin/sh\nexit 0\n' > "${tmp_root}/usr/local/bin/machinarchy-agent"
chmod 0755 "${tmp_root}/usr/local/bin/machinarchy-agent"
cp "${tmp_root}/usr/local/bin/machinarchy-agent" "${tmp_root}/usr/local/libexec/machinarchy/executor"
for target in sysinit.target network-online.target multi-user.target sockets.target; do
  printf '[Unit]\nDescription=Test %s\n' "${target}" > "${tmp_root}/usr/lib/systemd/system/${target}"
done
cp "${repo_root}/deployments/systemd/machinarchy-agent.service" \
  "${tmp_root}/etc/systemd/system/machinarchy-agent.service"

for unit in machinarchy-executor.socket 'machinarchy-executor@.service'; do
  cp "${repo_root}/deployments/systemd/${unit}" "${tmp_root}/etc/systemd/system/${unit}"
done

systemd-analyze --root="${tmp_root}" verify machinarchy-agent.service
systemd-analyze --root="${tmp_root}" verify machinarchy-executor.socket 'machinarchy-executor@test.service'
echo "systemd unit verification passed."

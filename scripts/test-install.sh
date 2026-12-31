#!/usr/bin/env bash
# Tests for scripts/install.sh with stubbed curl/id/uname/systemctl/gh and fixture
# release archives. Nothing is downloaded and nothing outside a temp dir is touched.
# shellcheck disable=SC2016 # stub scripts are written verbatim; their variables expand when they run
set -euo pipefail

repo_root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf -- "${tmp}"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
expect_fail() { # expect_fail PATTERN CMD...
  local pattern="$1" out; shift
  if out="$("$@" 2>&1)"; then fail "expected failure matching '${pattern}': $*"; fi
  grep -q -- "${pattern}" <<<"${out}" || fail "expected '${pattern}' in: ${out}"
}

# --- function-level tests -------------------------------------------------
# shellcheck source=scripts/install.sh
source "${repo_root}/scripts/install.sh"
set +e

blob() { printf '%s' "$1" | base64 | tr -d '\n'; }
good=$'# note\nMACHINARCHY_AGENT_NAME=web-1\nMACHINARCHY_AGENT_SERVER_URL=https://ctl.example.com:8443\nMACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY=AbC+/=,dEf=\nMACHINARCHY_AGENT_ENROLLMENT_TOKEN=tok_123-abc\n'
printf '%s' "$(blob "${good}")" >"${tmp}/good.blob"

out="$(parse_blob "${tmp}/good.blob")" || fail "valid blob rejected"
grep -q '^MACHINARCHY_AGENT_ENROLLMENT_TOKEN=tok_123-abc$' <<<"${out}" || fail "token missing from parsed blob"
grep -q 'MACHINARCHY_AGENT_NAME' <<<"${out}" && fail "the removed agent name setting must be dropped"
out="$(parse_blob - <"${tmp}/good.blob")" || fail "blob on stdin rejected"

bad_blobs=(
  "unknown key|$(blob $'MACHINARCHY_AGENT_SERVER_URL=https://a.b\nMACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY=k\nMACHINARCHY_AGENT_ENROLLMENT_TOKEN=t\nLD_PRELOAD=/x')|unexpected setting"
  "missing token|$(blob $'MACHINARCHY_AGENT_SERVER_URL=https://a.b\nMACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY=k')|must set"
  "shell metachar|$(blob $'MACHINARCHY_AGENT_SERVER_URL=https://a.b\nMACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY=k\nMACHINARCHY_AGENT_ENROLLMENT_TOKEN=$(id)')|invalid enrolment token"
  "bad url|$(blob $'MACHINARCHY_AGENT_SERVER_URL=file:///etc/passwd\nMACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY=k\nMACHINARCHY_AGENT_ENROLLMENT_TOKEN=t')|invalid server URL"
  "control char|$(blob $'MACHINARCHY_AGENT_SERVER_URL=https://a.b\r\nMACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY=k\nMACHINARCHY_AGENT_ENROLLMENT_TOKEN=t')|control characters"
  "not base64|!!!notbase64!!!|not valid base64"
  "oversized|$(head -c 6000 /dev/zero | tr '\0' 'A')|larger than"
)
for entry in "${bad_blobs[@]}"; do
  IFS='|' read -r label value pattern <<<"${entry}"
  printf '%s' "${value}" >"${tmp}/bad.blob"
  res="$( (parse_blob "${tmp}/bad.blob") 2>&1)" && fail "${label}: accepted"
  grep -q -- "${pattern}" <<<"${res}" || fail "${label}: wrong error: ${res}"
done

# apply_blob keeps operator settings, replaces the seeded ones, hides the token.
cfg="${tmp}/etc"; mkdir -p "${cfg}"
cat >"${cfg}/agent.env" <<'ENV'
MACHINARCHY_LOG_LEVEL=debug
MACHINARCHY_AGENT_SERVER_URL=https://machinarchy.example.internal
# MACHINARCHY_AGENT_SERVER_CA_FILE=/etc/machinarchy-agent/ca.pem
MACHINARCHY_AGENT_OPERATION_WORKERS=8
MACHINARCHY_AGENT_ENROLLMENT_TOKEN=oldtoken
ENV
me="$(id -u):$(id -g)"
settings="$(parse_blob "${tmp}/good.blob")"
apply_blob "${settings}" "${cfg}" "${me}" "${me}" || fail "apply_blob failed"
grep -q '^MACHINARCHY_LOG_LEVEL=debug$' "${cfg}/agent.env" || fail "operator setting lost"
grep -q '^MACHINARCHY_AGENT_OPERATION_WORKERS=8$' "${cfg}/agent.env" || fail "operator setting lost"
grep -q '^# MACHINARCHY_AGENT_SERVER_CA_FILE' "${cfg}/agent.env" || fail "comment lost"
[[ "$(grep -c '^MACHINARCHY_AGENT_SERVER_URL=' "${cfg}/agent.env")" == 1 ]] || fail "server URL duplicated"
grep -q '^MACHINARCHY_AGENT_SERVER_URL=https://ctl.example.com:8443$' "${cfg}/agent.env" || fail "server URL not replaced"
grep -q "^MACHINARCHY_AGENT_ENROLLMENT_TOKEN_FILE=${cfg}/enrollment.token$" "${cfg}/agent.env" || fail "token file not referenced"
grep -q 'oldtoken\|tok_123-abc' "${cfg}/agent.env" && fail "token left in agent.env"
[[ "$(cat "${cfg}/enrollment.token")" == "tok_123-abc" ]] || fail "token file content"
mode="$(stat -c '%a' "${cfg}/enrollment.token" 2>/dev/null || stat -f '%Lp' "${cfg}/enrollment.token")"
[[ "${mode}" == 600 ]] || fail "token file mode ${mode}"
apply_blob "${settings}" "${cfg}" "${me}" "${me}" || fail "second apply failed"
[[ "$(grep -c '^MACHINARCHY_AGENT_SERVER_URL=' "${cfg}/agent.env")" == 1 ]] || fail "apply is not idempotent"
# A join on a host that joined before: the previous identity and settings stay
# until the new join has worked.
join_case() { # join_case ACCEPT(0|1) [KILL] : run join_host with a stubbed service
  local accept="$1" kill="${2:-}"
  rm -rf -- "${tmp}/join"; mkdir -p "${tmp}/join/etc" "${tmp}/join/lib"
  printf 'MACHINARCHY_AGENT_SERVER_URL=https://old.example\n' >"${tmp}/join/etc/agent.env"
  echo '{"identity":{"agent_id":"old"}}' >"${tmp}/join/lib/state.json"
  : >"${tmp}/join/calls"
  (
    systemctl() {
      echo "$*" >>"${tmp}/join/calls"
      case "$1" in
        start)
          if [[ ! -f "${tmp}/join/lib/state.json" ]]; then
            [[ -z "${kill}" ]] || { sh -c 'kill -TERM "$PPID"'; return 0; }
            if ((accept)); then echo '{"identity":{"agent_id":"new"}}'; else echo '{}'; fi >"${tmp}/join/lib/state.json"
          fi ;;
        is-failed) ((!accept)) ;;
        is-active) return "${inactive:-0}" ;;
      esac
    }
    journalctl() { echo "${journal:-}"; }
    sleep() { :; }
    trap on_exit EXIT
    trap 'exit 130' INT TERM HUP
    join_host "${settings}" "${tmp}/join/etc" "${tmp}/join/lib/state.json" "${me}" "${me}"
  ) >"${tmp}/join/out" 2>&1
}
expect_previous() {
  grep -q '"old"' "${tmp}/join/lib/state.json" || fail "$1: previous identity lost"
  grep -q 'old.example' "${tmp}/join/etc/agent.env" || fail "$1: previous settings lost"
  [[ ! -e "${tmp}/join/etc/enrollment.token" ]] || fail "$1: the refused token was left"
  compgen -G "${tmp}/join/*/*.before" >/dev/null && fail "$1: copies left behind"
  [[ "$(tail -n 1 "${tmp}/join/calls")" == "start machinarchy-agent" ]] || fail "$1: the service was not started again"
}
join_case 1 || fail "accepted join failed: $(cat "${tmp}/join/out")"
grep -q '"new"' "${tmp}/join/lib/state.json" || fail "new identity missing"
grep -q 'ctl.example.com' "${tmp}/join/etc/agent.env" || fail "new settings missing"
compgen -G "${tmp}/join/*/*.before" >/dev/null && fail "copies left after a join"
join_case 0 && fail "a refused join reported success"
expect_previous "refused join"
join_case 1 kill && fail "a stopped join reported success"
expect_previous "stopped join"
# A run that was killed outright is repaired by the next one.
join_case 1 || fail "accepted join failed"
mv "${tmp}/join/lib/state.json" "${tmp}/join/lib/state.json.before"
echo '{}' >"${tmp}/join/lib/state.json"
set_aside "${tmp}/join/lib/state.json" "${tmp}/join/etc"
grep -q '"new"' "${tmp}/join/lib/state.json.before" || fail "left-over identity lost"
# The agent's user owns the state folder: a link it puts in the place of the
# state file must not make root move a file into the folder behind the link.
mkdir "${tmp}/join/elsewhere"
rm -f -- "${tmp}/join/lib/state.json"
ln -s "${tmp}/join/elsewhere" "${tmp}/join/lib/state.json"
restore_previous "${tmp}/join/lib/state.json" "${tmp}/join/etc" || fail "a link stopped the repair"
[[ -z "$(ls -A "${tmp}/join/elsewhere")" ]] || fail "a file was moved through a link of the agent's user"
grep -q '"new"' "${tmp}/join/lib/state.json" || fail "identity lost behind a link"

# A first join that fails leaves no token and no service that waits.
fresh_join() {
  rm -rf -- "${tmp}/join"; mkdir -p "${tmp}/join/etc" "${tmp}/join/lib"; : >"${tmp}/join/calls"
  (
    systemctl() {
      echo "$*" >>"${tmp}/join/calls"
      case "$1" in is-active) return 1 ;; is-failed) return 0 ;; esac
    }
    journalctl() { echo '{"level":"ERROR","error":"controller rejected enrollment; check the enrollment token (enrollment_rejected: x)"}'; }
    sleep() { :; }
    trap on_exit EXIT
    join_host "${settings}" "${tmp}/join/etc" "${tmp}/join/lib/state.json" "${me}" "${me}"
  ) >"${tmp}/join/out" 2>&1
}
fresh_join && fail "a refused first join reported success"
grep -q 'used already, or its time is over' "${tmp}/join/out" || fail "reason: $(cat "${tmp}/join/out")"
[[ ! -e "${tmp}/join/etc/enrollment.token" ]] || fail "a token was left after a refused join"
grep -q '^disable ' "${tmp}/join/calls" || fail "the service was left enabled"
grep -q '^start ' <(tail -n 1 "${tmp}/join/calls") && fail "a service without identity was started again"

# Every reason is said in words.
while IFS='|' read -r logged words; do
  out="$( journalctl() { echo "\"error\":\"${logged}\""; }; why_not @0 )"
  grep -q -- "${words}" <<<"${out}" || fail "why_not '${logged}': ${out}"
done <<'REASONS'
transport: authentication handshake failed: this is another server: no pinned key|not the one that made this command
dial tcp 10.0.0.1:9443: connect: connection refused|no answer from the server
context deadline exceeded|no answer from the server
the server's certificate is not valid at this time: check this host's clock|clock is wrong
this host's clock is 5m0s ahead of the controller's|clock is wrong
rpc error: code = PermissionDenied desc = not authorized|check its clock
something new|something new
REASONS

out="$( journalctl() { echo "invalid configuration: enrollment token must be 32-256 characters"; }; why_not @0 )"
grep -q 'token must be 32-256' <<<"${out}" || fail "a configuration error is not told: ${out}"

out="$( journalctl() { echo '"error":"something new","retry_in":"1s"}'; }; why_not @0 )"
[[ "${out}" == "something new" ]] || fail "more than the message: ${out}"

# While it waits it says why, once, without a counter line when there is no
# terminal, and never the token.
rm -rf -- "${tmp}/join"; mkdir -p "${tmp}/join/etc" "${tmp}/join/lib"
(
  systemctl() { case "$1" in is-active|is-failed) return 1 ;; esac; }
  journalctl() { echo '"error":"dial tcp: connect: connection refused","retry_in":"1s"}'; }
  sleep() { :; }
  JOIN_WAIT_SECONDS=12
  trap on_exit EXIT
  join_host "${settings}" "${tmp}/join/etc" "${tmp}/join/lib/state.json" "${me}" "${me}"
) >"${tmp}/join/out" 2>&1 && fail "an unanswered join reported success"
[[ "$(grep -c '^\[WARN\]  not yet: no answer' "${tmp}/join/out")" == 1 ]] || fail "live reason: $(cat "${tmp}/join/out")"
grep -q 'waiting for the server, 10s of 12s' "${tmp}/join/out" || fail "no wait line"
grep -q $'\r' "${tmp}/join/out" && fail "a counter line without a terminal"
grep -q 'tok_123-abc' "${tmp}/join/out" && fail "the token was printed"

# Input: the blob, then the lines.
split_input $'QUJD\r\nREVG=\n\nexecutor.probe\nconfig.apply file /etc/motd\nQUJD'
[[ "${input_blob}" == "QUJDREVG=" ]] || fail "blob part: ${input_blob}"
[[ "${input_lines}" == $'executor.probe\nconfig.apply file /etc/motd\nQUJD\n' ]] || fail "line part: ${input_lines}"
split_input 'config.apply package nginx'
[[ -z "${input_blob}" && -n "${input_lines}" ]] || fail "lines alone"
split_input $'QUJD\n# a note\n\n'
[[ "${input_blob}" == "QUJD" && -z "${input_lines}" ]] || fail "a note alone counts as a line: ${input_lines}"
[[ "$(blob_name "$(blob $'MACHINARCHY_AGENT_NAME=web-1\n')")" == web-1 ]] || fail "name"
[[ -z "$(blob_name "$(blob $'MACHINARCHY_AGENT_NAME=$(id)\n')")" ]] || fail "an odd name was taken"

# The host's ID comes from the state file, and only a plain one.
echo '{"identity":{"agent_id":"a","host_id":"host-9","lease_expires_at":"2030-01-01T00:00:00Z"}}' >"${tmp}/state"
[[ "$(host_id_of "${tmp}/state")" == host-9 ]] || fail "host ID"
echo '{"identity":{"host_id":"../x y"}}' >"${tmp}/state"
host_id_of "${tmp}/state" >/dev/null && fail "an odd host ID was taken"
# A renewal moves the lease; without one the join is not confirmed.
( systemctl() { return 1; }; sleep() { :; }; JOIN_WAIT_SECONDS=2
  confirm_lease "${tmp}/state" old || exit 1
  confirm_lease "${tmp}/state" "$(lease_of "${tmp}/state")" && exit 1
  exit 0 ) || fail "confirm_lease"

# Lines are merged by the binary; a refusal or nothing new changes nothing.
mkdir -p "${tmp}/exec"; printf '# mine\n' >"${tmp}/exec/allow"
printf '#!/usr/bin/env bash\ncat "$2"; while IFS= read -r l; do [[ "$l" != bad ]] || exit 1; [[ -z "$l" ]] || grep -qxF "$l" "$2" || echo "$l"; done\n' >"${tmp}/merge"
chmod +x "${tmp}/merge"
add_lines "${tmp}/merge" "${tmp}/exec" "system.facts" || fail "add_lines"
[[ "$(cat "${tmp}/exec/allow")" == $'# mine\nsystem.facts' ]] || fail "lines not added"
( add_lines "${tmp}/merge" "${tmp}/exec" bad ) >/dev/null 2>&1 && fail "a refused line was accepted"
[[ "$(cat "${tmp}/exec/allow")" == $'# mine\nsystem.facts' ]] || fail "a refusal changed the list"
compgen -G "${tmp}/exec/.new.*" >/dev/null && fail "a temporary list was left"
out="$(show_allowed "${tmp}/exec/allow")"
grep -q '^  system.facts$' <<<"${out}" || fail "list not shown: ${out}"
grep -q 'mine' <<<"${out}" && fail "a comment was shown as allowed"
printf '# nothing\n' >"${tmp}/exec/allow"
grep -q 'its list is empty' <<<"$(show_allowed "${tmp}/exec/allow")" || fail "empty list"

# Missing tools are named at once, with this system's packages.
printf 'ID="amzn"\n' >"${tmp}/os-release"
# shellcheck disable=SC2317,SC2329 # check_tools calls this command
out="$( (command() { [[ "$2" != gzip && "$2" != tar && "$2" != useradd ]]; }; check_tools "${tmp}/os-release") 2>&1)" && fail "missing tools accepted"
grep -q 'tar gzip useradd; first run: dnf install tar gzip shadow-utils' <<<"${out}" || fail "missing tools: ${out}"
set -e

# --- end-to-end with stubs ------------------------------------------------
stubs="${tmp}/stubs"; fixture="${tmp}/release"; mkdir -p "${stubs}" "${fixture}"
version=v9.8.7
for arch in amd64 arm64; do
  pkg="machinarchy-agent_${version}_linux_${arch}"
  mkdir -p "${tmp}/pkg/${pkg}"
  for s in install-systemd uninstall-systemd rollback-systemd; do
    printf '#!/usr/bin/env bash\necho "%s $*" >> "${STUB_LOG}"\n[[ -z "${STUB_FAIL:-}" ]]\n' "${s}" >"${tmp}/pkg/${pkg}/${s}.sh"
    chmod 0755 "${tmp}/pkg/${pkg}/${s}.sh"
  done
  # Stands in for the binary's --merge-allow-list check.
  printf '#!/usr/bin/env bash\n! grep -q exec.run\n' >"${tmp}/pkg/${pkg}/machinarchy-agent"
  chmod 0755 "${tmp}/pkg/${pkg}/machinarchy-agent"
  tar -czf "${fixture}/${pkg}.tar.gz" -C "${tmp}/pkg" "${pkg}"
done
(cd "${fixture}" && sha256sum ./*.tar.gz | sed 's# \./# #' >checksums.txt)

cat >"${stubs}/curl" <<'S'
#!/usr/bin/env bash
out="" url=""
while (($#)); do case "$1" in --output) out="$2"; shift 2 ;; http*) url="$1"; shift ;; *) shift ;; esac; done
echo "curl ${url}" >> "${STUB_LOG}"
[[ "${url}" == https://github.com/machinarchy/machinarchy-agent/releases/download/* ]] || exit 22
cp "${FIXTURE}/$(basename "${url}")" "${out}"
S
printf '#!/bin/sh\n[ "$1" = "-u" ] && echo 0 || /usr/bin/id "$@"\n' >"${stubs}/id"
printf '#!/bin/sh\nif [ "$1" = "-m" ]; then echo "${STUB_ARCH:-x86_64}"; else echo Linux; fi\n' >"${stubs}/uname"
printf '#!/bin/sh\nexit 0\n' >"${stubs}/systemctl"
for s in getent groupadd useradd usermod; do cp "${stubs}/systemctl" "${stubs}/${s}"; done
chmod +x "${stubs}"/*
# The installer sees only the stubs and the tools linked here, so a real gh on
# this machine (CI runners ship one in /usr/bin) is never used.
tools="${tmp}/tools"; mkdir "${tools}"
for t in base64 basename bash cat chmod chown cmp cp cut date grep gzip head mktemp mv rm sed sha256sum tail tar tr wc; do
  ln -s "$(command -v "${t}")" "${tools}/${t}"
done
export STUB_LOG="${tmp}/log" FIXTURE="${fixture}"
run() { PATH="${stubs}:${tools}" bash "${repo_root}/scripts/install.sh" "$@"; }
: >"${STUB_LOG}"

expect_fail "pass --version" run --blob-file "${tmp}/good.blob"
expect_fail "unknown argument" run --version "${version}" --blob "$(cat "${tmp}/good.blob")"
blob $'EVIL=1' >"${tmp}/evil.blob"
expect_fail "unexpected setting" run --version "${version}" --blob-file "${tmp}/evil.blob"
[[ ! -s "${STUB_LOG}" ]] || fail "a bad blob must be refused before any download"

STUB_ARCH=riscv64 expect_fail "unsupported CPU" run --version "${version}" --blob-file "${tmp}/good.blob"
cp -r "${fixture}" "${tmp}/release-bad"
echo tamper >>"${tmp}/release-bad/machinarchy-agent_${version}_linux_amd64.tar.gz"
FIXTURE="${tmp}/release-bad" expect_fail "checksum mismatch" run --version "${version}" --blob-file "${tmp}/good.blob"
grep -q '^install-systemd' "${STUB_LOG}" && fail "installer ran after a failed checksum"

printf '#!/bin/sh\nexit 1\n' >"${stubs}/gh"; chmod +x "${stubs}/gh"
expect_fail "attestation verification failed" run --version "${version}" --blob-file "${tmp}/good.blob"
rm "${stubs}/gh"

: >"${STUB_LOG}"
run --version "${version}" --uninstall --purge --yes >/dev/null || fail "uninstall failed"
grep -q '^uninstall-systemd --purge --yes$' "${STUB_LOG}" || fail "uninstall args not passed"
: >"${STUB_LOG}"
run --version "${version}" --rollback >/dev/null || fail "rollback failed"
grep -q '^rollback-systemd' "${STUB_LOG}" || fail "rollback script not run"
expect_fail "only used when installing" run --version "${version}" --rollback --blob-file "${tmp}/good.blob"

: >"${STUB_LOG}"
run --version "${version}" --rollback --privileged >/dev/null || fail "privileged rollback failed"
grep -q '^rollback-systemd --privileged$' "${STUB_LOG}" || fail "rollback --privileged not passed"
expect_fail "only used with --privileged" run --version "${version}" --host-id host-1
expect_fail "always removes the root executor" run --version "${version}" --uninstall --privileged
# A join installs the agent alone first; install.sh would then write to /etc, so
# the stubbed installer fails to stop it there.
: >"${STUB_LOG}"
STUB_FAIL=1 run --version "${version}" --blob-file "${tmp}/good.blob" --privileged >/dev/null 2>&1 && fail "stub should fail"
grep -q '^install-systemd $' "${STUB_LOG}" || fail "the agent is installed before the root service"
[[ -e "${tmp}/good.blob" ]] || fail "the blob of a failed run was deleted"
: >"${STUB_LOG}"
run --version "${version}" --privileged --host-id host-1 --controller-key KEY= >/dev/null 2>&1 || fail "privileged install failed"
grep -q '^install-systemd --privileged --host-id host-1 --controller-key KEY=$' "${STUB_LOG}" || fail "privileged args not passed"
: >"${STUB_LOG}"
run --version "${version}" >/dev/null 2>&1 || fail "plain install failed"
grep -q '^install-systemd $' "${STUB_LOG}" || fail "a plain install must not ask for the root executor"

# Lines: checked before anything is installed, and only for a host that joined.
: >"${STUB_LOG}"
expect_fail "nothing was installed" run --version "${version}" --blob-stdin <<<"$(cat "${tmp}/good.blob")"$'\n'"exec.run now"
grep -q '^install-systemd' "${STUB_LOG}" && fail "installer ran after a refused line"
expect_fail "has not joined" run --version "${version}" --blob-stdin <<<"system.facts"
expect_fail "no blob on standard input" run --version "${version}" --blob-stdin </dev/null
expect_fail "larger than" run --version "${version}" --blob-stdin <<<"$(head -c 70000 /dev/zero | tr '\0' 'A')"

# A script from a server: it downloads from there, reads standard input without
# a flag, brings the root service along and deletes itself.
for name in SERVER_BASE SERVER_SUMS SERVER_AGENT_URL SERVER_KEYS; do
  [[ "$(grep -o "@${name}@" "${repo_root}/scripts/install.sh" | wc -l)" -eq 1 ]] || fail "@${name}@ must stand once in install.sh"
done
# A server may replace every placeholder it finds, not only the settings.
server() { # server SUMS_FILE : write the filled-in script
  local sums; sums="$(cat "$1")"
  local script; script="$(cat "${repo_root}/scripts/install.sh")"
  script="${script//@SERVER_BASE@/https://ops.example.com}"
  script="${script//@SERVER_SUMS@/"${sums}"}"
  script="${script/'readonly DEFAULT_VERSION="@RELEASE_TAG@"'/"readonly DEFAULT_VERSION=\"${version}\""}"
  script="${script//@SERVER_AGENT_URL@/"${STUB_AGENT_URL-https://ops.example.com:9443}"}"
  script="${script//@SERVER_KEYS@/"${STUB_KEYS-AbC+/=,dEf=}"}"
  script="${script/'readonly DEFAULT_STATE_FILE="/var/lib/machinarchy-agent/state.json"'/"readonly DEFAULT_STATE_FILE=\"${tmp}/joined.json\""}"
  script="${script/'readonly CONFIG_DIR="/etc/machinarchy-agent"'/"readonly CONFIG_DIR=\"${tmp}/no-config\""}"
  printf '%s\n' "${script}" >"${tmp}/agent.sh"
}
echo '{"identity":{"host_id":"host-9"}}' >"${tmp}/joined.json"
cat >"${stubs}/curl" <<'S'
#!/usr/bin/env bash
echo "curl $*" >> "${STUB_LOG}"
out="" url=""
while (($#)); do case "$1" in --output) out="$2"; shift 2 ;; http*) url="$1"; shift ;; *) shift ;; esac; done
[[ "${url}" == https://ops.example.com/install/* ]] || exit 22
cp "${FIXTURE}/$(basename "${url}")" "${out}"
S
served() { PATH="${stubs}:${tools}" bash "${tmp}/agent.sh"; }
server "${fixture}/checksums.txt"
: >"${STUB_LOG}"
served </dev/null >/dev/null 2>&1 || fail "update from a server failed"
grep -q '^install-systemd $' "${STUB_LOG}" || fail "an update without a blob must change nothing else"
grep -q 'github' "${STUB_LOG}" && fail "a script from a server reached for GitHub"
[[ ! -e "${tmp}/agent.sh" ]] || fail "the script was left behind"
server "${fixture}/checksums.txt"
: >"${STUB_LOG}"
STUB_FAIL=1 served <"${tmp}/good.blob" >/dev/null 2>&1 && fail "stub should fail"
grep -q '^install-systemd $' "${STUB_LOG}" || fail "the blob on standard input was not read"
[[ ! -e "${tmp}/agent.sh" ]] || fail "the script was left behind after a failure"
server "${fixture}/checksums.txt"
: >"${STUB_LOG}"
FIXTURE="${tmp}/release-bad" expect_fail "checksum mismatch" served </dev/null
grep -q '^install-systemd' "${STUB_LOG}" && fail "installer ran after a failed checksum from a server"

# Progress is on stderr: what fetch_release prints is the directory alone.
server "${fixture}/checksums.txt"
: >"${STUB_LOG}"
out="$(served </dev/null 2>"${tmp}/progress")" || fail "update from a server failed"
grep -q "^\[INFO\]  \[1/2\] Downloading machinarchy-agent ${version}$" "${tmp}/progress" || fail "step lines: $(cat "${tmp}/progress")"
grep -q '^\[INFO\]  \[2/2\]' "${tmp}/progress" || fail "the last step is missing"
grep -q -- '--progress-bar' "${STUB_LOG}" && fail "a progress bar without a terminal"
[[ "$(wc -l <"${fixture}/checksums.txt")" -ge 2 ]] || fail "the fixture needs two checksum lines"
grep -vE '^\[(INFO|WARN)\]  ' "${tmp}/progress" && fail "a filled-in script printed errors"

# Piped: the script is standard input, and no file called bash is its own.
server "${fixture}/checksums.txt"
mkdir -p "${tmp}/cwd"; : >"${tmp}/cwd/bash"
(cd "${tmp}/cwd" && PATH="${stubs}:${tools}" bash <"${tmp}/agent.sh" >/dev/null 2>&1) || fail "a piped start failed"
[[ -e "${tmp}/cwd/bash" ]] || fail "a piped run deleted the file called bash"
# Cut off anywhere near the end, it runs nothing.
: >"${STUB_LOG}"
size="$(wc -c <"${tmp}/agent.sh")"
for cut in 4 8 20 60 200; do
  (cd "${tmp}/cwd" && head -c "$((size - cut))" "${tmp}/agent.sh" | PATH="${stubs}:${tools}" bash >/dev/null 2>&1) || true # a syntax error is fine
  [[ ! -s "${STUB_LOG}" ]] || fail "a script cut off by ${cut} bytes ran"
done

# A join from start to end, in a copy of the script that writes only below ${tmp}.
# repoint FILE NAME VALUE : set one of its readonly paths.
repoint() {
  local script; script="$(cat "$1")"
  [[ "${script}" == *"readonly $2="* ]] || fail "$1 has no $2"
  # shellcheck disable=SC2001 # a whole line is replaced
  sed "s|^readonly $2=.*|readonly $2=\"$3\"|" <<<"${script}" >"$1"
}
root="${tmp}/root"
cp "${stubs}/curl" "${tmp}/curl.server"
printf '#!/bin/sh\nexit 0\n' >"${stubs}/chown"
# The agent: its first start joins, a restart renews the lease unless STUB_NO_RENEW.
cat >"${stubs}/systemctl" <<'S'
#!/usr/bin/env bash
echo "systemctl $*" >> "${STUB_LOG}"
state="${STUB_STATE}"
identity() { printf '{"identity":{"agent_id":"a","host_id":"host-9","lease_expires_at":"%s"}}\n' "$1" >"${state}"; }
case "$1" in
  start) [[ -f "${state}" ]] || identity 2030-01-01T00:00:00Z ;;
  restart) [[ -n "${STUB_NO_RENEW:-}" ]] || identity 2030-01-02T00:00:00Z ;;
  is-active) [[ "$*" == *machinarchy-executor.socket && -z "${STUB_SOCKET_DOWN:-}" ]] || exit 1 ;;
  is-failed) exit 1 ;;
esac
S
chmod +x "${stubs}/chown" "${stubs}/systemctl"
# The root service's installer restarts the agent and leaves an allow list.
for arch in amd64 arm64; do
  pkg="machinarchy-agent_${version}_linux_${arch}"
  cat >"${tmp}/pkg/${pkg}/install-systemd.sh" <<'S'
#!/usr/bin/env bash
echo "install-systemd $*" >> "${STUB_LOG}"
[[ "${1:-}" != --privileged ]] || { [[ -f "${STUB_ALLOW}" ]] || echo '# list' >"${STUB_ALLOW}"; systemctl restart machinarchy-agent; }
S
  # Stands in for --merge-allow-list: the list with the lines behind it.
  printf '#!/usr/bin/env bash\nif [[ "$2" == /dev/null ]]; then cat >/dev/null; else cat "$2" -; fi\n' >"${tmp}/pkg/${pkg}/machinarchy-agent"
  tar -czf "${fixture}/${pkg}.tar.gz" -C "${tmp}/pkg" "${pkg}"
done
(cd "${fixture}" && sha256sum ./*.tar.gz | sed 's# \./# #' >checksums.txt)
export STUB_STATE="${root}/lib/state.json" STUB_ALLOW="${root}/exec/allow"
whole_join() { # whole_join : one paste on a new host; output in ${tmp}/whole
  rm -rf -- "${root}"; mkdir -p "${root}/etc" "${root}/lib" "${root}/exec"
  server "${fixture}/checksums.txt"
  repoint "${tmp}/agent.sh" CONFIG_DIR "${root}/etc"
  repoint "${tmp}/agent.sh" EXEC_CONFIG_DIR "${root}/exec"
  repoint "${tmp}/agent.sh" EXEC_BIN "${root}/executor"
  repoint "${tmp}/agent.sh" DEFAULT_STATE_FILE "${STUB_STATE}"
  cp "${tmp}/curl.server" "${stubs}/curl"
  : >"${STUB_LOG}"
  JOIN_WAIT_SECONDS=2 served <<<"$(cat "${tmp}/good.blob")"$'\n'"system.facts" >"${tmp}/whole" 2>&1
}
whole_join || fail "a whole join failed: $(cat "${tmp}/whole")"
grep -q '^Joined as web-1\.$' "${tmp}/whole" || fail "not joined: $(cat "${tmp}/whole")"
grep -q '^install-systemd --privileged --host-id host-9 --controller-key AbC+/=,dEf=$' "${STUB_LOG}" ||
  fail "root service arguments: $(grep install-systemd "${STUB_LOG}")"
[[ "$(cat "${STUB_ALLOW}")" == $'# list\nsystem.facts' ]] || fail "lines not added"
grep -q '^  system.facts$' "${tmp}/whole" || fail "the list was not shown"
[[ ! -e "${root}/etc/enrollment.token" ]] || fail "a token was left after a join"
grep -q 'tok_123-abc' "${tmp}/whole" "${STUB_LOG}" && fail "the token was printed or passed on"
STUB_NO_RENEW=1 whole_join && fail "a join without a renewal reported success"
grep -q 'has joined, but the server does not renew its lease' "${tmp}/whole" || fail "no lease reason: $(cat "${tmp}/whole")"
grep -q '^  system.facts$' "${tmp}/whole" || fail "the added lines were not shown after a failed renewal"
[[ ! -e "${root}/etc/enrollment.token" ]] || fail "a token was left after a failed renewal"
# A blob file of the operator's is deleted after the join.
rm -rf -- "${root}"; mkdir -p "${root}/etc" "${root}/lib" "${root}/exec"
cp "${tmp}/good.blob" "${tmp}/operator.blob"
server "${fixture}/checksums.txt"
repoint "${tmp}/agent.sh" CONFIG_DIR "${root}/etc"
repoint "${tmp}/agent.sh" EXEC_CONFIG_DIR "${root}/exec"
repoint "${tmp}/agent.sh" EXEC_BIN "${root}/executor"
repoint "${tmp}/agent.sh" DEFAULT_STATE_FILE "${STUB_STATE}"
PATH="${stubs}:${tools}" bash "${tmp}/agent.sh" --blob-file "${tmp}/operator.blob" >"${tmp}/whole" 2>&1 ||
  fail "a join from a blob file failed: $(cat "${tmp}/whole")"
[[ ! -e "${tmp}/operator.blob" ]] || fail "the blob file was left after a join"

# --- the token as an argument (ADR-137) -----------------------------------
token="mae_$(printf 'A%.0s' {1..43})"
# This merge refuses what the real one refuses in these tests.
for arch in amd64 arm64; do
  pkg="machinarchy-agent_${version}_linux_${arch}"
  printf '%s\n' '#!/usr/bin/env bash' 'new="$(cat)"; [[ "${new}" != *exec.run* ]] || exit 1' \
    'if [[ "$2" == /dev/null ]]; then exit 0; fi; cat "$2"; echo "${new}"' >"${tmp}/pkg/${pkg}/machinarchy-agent"
  tar -czf "${fixture}/${pkg}.tar.gz" -C "${tmp}/pkg" "${pkg}"
done
(cd "${fixture}" && sha256sum ./*.tar.gz | sed 's# \./# #' >checksums.txt)

fresh_host() { rm -rf -- "${root}"; mkdir -p "${root}/etc" "${root}/lib" "${root}/exec"; }
# piped ARGS... : the script of a server through a pipe, as the printed line runs it.
piped() {
  prepared
  PATH="${stubs}:${tools}" JOIN_WAIT_SECONDS=2 bash -s -- "$@" <"${tmp}/agent.sh" >"${tmp}/whole" 2>&1
}
prepared() { # the script of a server, filled in and pointed below ${root}
  server "${fixture}/checksums.txt"
  repoint "${tmp}/agent.sh" CONFIG_DIR "${root}/etc"
  repoint "${tmp}/agent.sh" EXEC_CONFIG_DIR "${root}/exec"
  repoint "${tmp}/agent.sh" EXEC_BIN "${root}/executor"
  repoint "${tmp}/agent.sh" DEFAULT_STATE_FILE "${STUB_STATE}"
  repoint "${tmp}/agent.sh" TTY "${STUB_TTY:-${tmp}/no-tty}"
  : >"${STUB_LOG}"
}
# as_file ARGS... : the same script started from a file, as with an own certificate.
as_file() { prepared; PATH="${stubs}:${tools}" JOIN_WAIT_SECONDS=2 bash "${tmp}/agent.sh" "$@" >"${tmp}/whole" 2>&1; }
said() { grep -q -- "$1" "${tmp}/whole" || fail "expected '$1' in: $(cat "${tmp}/whole")"; }
no_secret() { grep -q -e 'mae_A' -e 'mae_x' "${tmp}/whole" "${STUB_LOG}" && fail "the token was printed or passed on: $1"; return 0; }
untouched() { [[ ! -s "${STUB_LOG}" ]] || fail "$1: something ran: $(cat "${STUB_LOG}")"; no_secret "$1"; }

fresh_host
piped "${token}" || fail "a join with a token failed: $(cat "${tmp}/whole")"
said '^Joined'; no_secret join
grep -q '^MACHINARCHY_AGENT_SERVER_URL=https://ops.example.com:9443$' "${root}/etc/agent.env" || fail "server URL not set"
grep -q '^MACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY=AbC+/=,dEf=$' "${root}/etc/agent.env" || fail "keys not set"
[[ ! -e "${root}/etc/enrollment.token" ]] || fail "a token was left after a join with a token"

# Joined, no token: an update; with --allow only the lines change.
printf 'x\n' >"${root}/executor"
piped || fail "an update failed: $(cat "${tmp}/whole")"
grep -q '^install-systemd $' "${STUB_LOG}" || fail "no update: $(cat "${STUB_LOG}")"
piped --allow 'config.apply file /etc/motd' --allow executor.probe || fail "lines alone failed: $(cat "${tmp}/whole")"
grep -q -e '^install-systemd' -e '^systemctl restart' "${STUB_LOG}" && fail "lines alone changed more than the list"
[[ "$(cat "${STUB_ALLOW}")" == $'# list\nconfig.apply file /etc/motd\nexecutor.probe' ]] || fail "lines: $(cat "${STUB_ALLOW}")"
said '^  executor.probe$'
piped --allow exec.run && fail "a refused line was accepted"
grep -q '^install-systemd' "${STUB_LOG}" && fail "installed after a refused line"

fresh_host
piped "${token}" --allow system.facts || fail "a join with lines failed: $(cat "${tmp}/whole")"
grep -q '^  system.facts$' "${tmp}/whole" || fail "the lines were not added by the join"
fresh_host
piped "${token}" --allow system.facts --allow exec.run && fail "a join with a refused line"
said 'nothing was installed'
grep -q -e '^install-systemd' -e '^systemctl' "${STUB_LOG}" && fail "installed with a refused line"

# Any other argument is refused without printing it.
for bad in "${token}x" "${token%A}" "--token=${token}" "mae_x y"; do
  fresh_host; piped "${bad}" && fail "accepted: ${bad}"; said 'unknown argument'; untouched "bad argument"
done
piped "${token}" "${token}" && fail "two tokens accepted"; untouched "two tokens"
piped --blob-file "${token}" && fail "a token as a blob file"; no_secret "blob file"
piped "${token}" --blob-file "${tmp}/good.blob" && fail "a token and a blob"; said 'not both'; untouched "token and blob"
piped "${token}" --uninstall && fail "a token with --uninstall"; untouched "token and uninstall"
piped --allow && fail "--allow without a line"
for empty in '' '# a note'; do piped --allow "${empty}" && fail "--allow without a task: '${empty}'"; untouched "empty line"; done
piped --allow $'system.facts\nexecutor.probe' && fail "two lines in one --allow"; untouched "two lines"

# The server's values are checked as the blob's are; without them there is no token join.
STUB_AGENT_URL='https://x/$(id)' piped "${token}" && fail "a bad address"; untouched "bad address"
STUB_KEYS=$'AAAA\nMACHINARCHY_AGENT_SERVER_URL=https://evil' piped "${token}" && fail "a bad key"; untouched "bad key"
STUB_AGENT_URL='@SERVER_AGENT_URL@' piped "${token}" && fail "no address"; untouched "no address"
expect_fail "not from a Machinarchy server" run --version "${version}" "${token}"
run --version "${version}" "${token}" 2>&1 | grep -q mae_ && fail "the token was printed by the GitHub script"

# An early end deletes only the script's own folder, not one that root's
# environment names.
fresh_host; mkdir -p "${tmp}/precious"
work="${tmp}/precious" piped "${token}" --blob-file "${tmp}/good.blob" && fail "a token and a blob"
[[ -d "${tmp}/precious" ]] || fail "a folder named by the environment was deleted"

# No token on a new host: asked on the terminal, or an error that says what to run.
fresh_host
piped && fail "a new host without a token and without a terminal"
said 'sudo bash -s -- TOKEN'; untouched "no terminal"
printf '  %s \n' "${token}" >"${tmp}/tty"
STUB_TTY="${tmp}/tty" piped || fail "a typed token failed: $(cat "${tmp}/whole")"
said '^Joined'; no_secret "typed token"
fresh_host
printf '%s\n' "${token}x" >"${tmp}/tty"
STUB_TTY="${tmp}/tty" piped && fail "a bad typed token was accepted"
said 'not a token'; untouched "bad typed token"
STUB_TTY="${tmp}/tty" piped --allow system.facts && fail "lines on a new host skip the question"
said 'not a token'

# The list stays as it is after a refused line, and only a joined host with the
# root service takes the short way.
fresh_host
piped "${token}" || fail "join: $(cat "${tmp}/whole")"
piped --allow system.facts || fail "lines without the root service: $(cat "${tmp}/whole")"
grep -q '^install-systemd --privileged' "${STUB_LOG}" || fail "lines without the root service did not install it"
printf 'x\n' >"${root}/executor"
cp "${STUB_ALLOW}" "${tmp}/list.before"
piped --allow executor.probe --allow exec.run && fail "a refused line was accepted"
cmp -s "${tmp}/list.before" "${STUB_ALLOW}" || fail "a refused line changed the list"
for flag in --start --privileged; do
  piped --allow executor.probe "${flag}" || fail "${flag} with lines: $(cat "${tmp}/whole")"
  grep -q '^install-systemd' "${STUB_LOG}" || fail "${flag} with lines installed nothing"
done
piped --allow executor.probe || fail "lines alone: $(cat "${tmp}/whole")"
grep -q 'socket is not running' "${tmp}/whole" && fail "a warning with a running socket"
STUB_SOCKET_DOWN=1 piped --allow executor.probe || fail "lines with a stopped socket: $(cat "${tmp}/whole")"
said 'socket is not running.*--privileged'

# A new host that is installed without a join is not asked for a token.
fresh_host
piped --start || fail "--start asks for a token: $(cat "${tmp}/whole")"
fresh_host
piped --privileged --host-id h1 --controller-key KEY= || fail "--host-id asks for a token: $(cat "${tmp}/whole")"
grep -q '^install-systemd --privileged --host-id h1 --controller-key KEY=$' "${STUB_LOG}" || fail "not passed on"

# With a token, standard input is not waited for, and what is on it is pointed out.
fresh_host
rm -f -- "${tmp}/open"; mkfifo "${tmp}/open"; exec 9<>"${tmp}/open"
as_file "${token}" <&9 & pid=$!
for ((i = 0; i < 200; i++)); do kill -0 "${pid}" 2>/dev/null || break; sleep 0.1; done
if kill -0 "${pid}" 2>/dev/null; then echo >&9; exec 9>&-; kill "${pid}"; fail "a token and an open pipe: the script waits"; fi
wait "${pid}" || fail "a token and an open pipe: $(cat "${tmp}/whole")"
exec 9>&-
said '^Joined'
grep -q 'standard input' "${tmp}/whole" && fail "a warning for an idle pipe"
fresh_host
as_file "${token}" </dev/null || fail "from a file: $(cat "${tmp}/whole")"
grep -q 'standard input' "${tmp}/whole" && fail "a warning for no input"
fresh_host
as_file "${token}" <<<"system.facts" || fail "from a file with lines: $(cat "${tmp}/whole")"
said 'standard input is not read.*--allow'

# A blob in the place of a path holds the token.
piped --blob-file "$(cat "${tmp}/good.blob")" && fail "a blob as a path"
said 'blob file not found'
grep -q -F "$(head -c 40 "${tmp}/good.blob")" "${tmp}/whole" && fail "a blob was printed"

# No child gets the token, as an argument or from the environment, even when
# root's environment exports the names the script uses.
spy="${tmp}/spy"; mkdir "${spy}"
for f in "${tools}"/* "${stubs}"/*; do
  name="$(basename "${f}")" real="${f}"
  # The system's own tool: a wrapper on this machine's PATH may look the name up
  # again, and would find the spy.
  [[ "${f}" != "${tools}"/* ]] || real="$(PATH=/usr/bin:/bin command -v "${name}")" || real="${f}"
  printf '#!/bin/sh\n{ echo "$0 $*"; /usr/bin/env; } >>"$SPY"\nexec "%s" "$@"\n' "${real}" >"${spy}/${name}"
done
chmod +x "${spy}"/*
export SPY="${tmp}/spy.log"
printf '%s\n' "${token}" >"${tmp}/tty"
for how in argument typed blob; do
  fresh_host; : >"${SPY}"; prepared
  repoint "${tmp}/agent.sh" TTY "${tmp}/tty"
  args=(); input=/dev/null
  [[ "${how}" != argument ]] || args=("${token}")
  [[ "${how}" != blob ]] || input="${tmp}/good.blob"
  PATH="${spy}" JOIN_WAIT_SECONDS=2 token=x typed=x settings=x input=x input_blob=x input_lines=x blob=x raw=x decoded=x value=x line=x out=x ignored=x \
    "$(PATH=/usr/bin:/bin command -v bash)" "${tmp}/agent.sh" ${args[@]+"${args[@]}"} <"${input}" >"${tmp}/whole" 2>&1 ||
    fail "spied ${how}: $(cat "${tmp}/whole")"
  [[ -s "${SPY}" ]] || fail "nothing was spied on"
  grep -q -e 'mae_A' -e 'tok_123-abc' "${SPY}" && fail "a child got the token (${how}): $(grep -m3 -e 'mae_A' -e 'tok_123-abc' "${SPY}")"
done
unset SPY

# install-systemd.sh: installing what is there already keeps the rollback copies.
unit="${tmp}/unit"; mkdir -p "${unit}/stubs"
cp "${repo_root}/scripts/install-systemd.sh" "${unit}/install-systemd.sh"
repoint "${unit}/install-systemd.sh" BIN_DEST "${unit}/bin/agent"
repoint "${unit}/install-systemd.sh" UNIT_DEST "${unit}/system/agent.service"
repoint "${unit}/install-systemd.sh" CONFIG_DIR "${unit}/etc"
repoint "${unit}/install-systemd.sh" STATE_DIR "${unit}/lib"
repoint "${unit}/install-systemd.sh" BACKUP_DIR "${unit}/backup"
repoint "${unit}/install-systemd.sh" EXEC_BIN "${unit}/executor"
# EUID cannot be set, so the copy does not ask for root.
sed 's/"${EUID}" -ne 0/1 -ne 1/' "${unit}/install-systemd.sh" >"${unit}/run.sh"
printf '#!/bin/sh\nexit 0\n' >"${unit}/stubs/systemctl"
printf '#!/bin/sh\nif [ "$1" = passwd ]; then echo "machagent:x:1:1::/x:/bin/false"; else echo "machagent:x:1:"; fi\n' >"${unit}/stubs/getent"
cat >"${unit}/stubs/install" <<'S'
#!/usr/bin/env bash
directory=0
while [[ "$1" == -* ]]; do
  case "$1" in -d) directory=1; shift ;; *) shift 2 ;; esac
done
if ((directory)); then mkdir -p "$@"; else cp "$1" "$2"; chmod +x "$2"; fi
S
chmod +x "${unit}/stubs"/*
for t in dirname install mkdir; do [[ -e "${tools}/${t}" ]] || ln -s "$(command -v "${t}")" "${tools}/${t}"; done
printf 'unit\n' >"${unit}/service"
put() { # put VERSION : install a binary that holds VERSION
  printf '%s\n' "$1" >"${unit}/binary"; chmod +x "${unit}/binary"
  PATH="${unit}/stubs:${stubs}:${tools}" bash "${unit}/run.sh" --binary "${unit}/binary" --service "${unit}/service" \
    >"${unit}/out" 2>&1 || fail "install-systemd: $(cat "${unit}/out")"
}
put one; put two; put two
[[ "$(cat "${unit}/bin/agent")" == two ]] || fail "not installed"
[[ "$(cat "${unit}/backup/machinarchy-agent.previous")" == one ]] || fail "a repeat install lost the rollback copy"

echo "install.sh tests passed."

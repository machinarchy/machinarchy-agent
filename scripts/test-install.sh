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
      esac
    }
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
chmod +x "${stubs}"/*
# The installer sees only the stubs and the tools linked here, so a real gh on
# this machine (CI runners ship one in /usr/bin) is never used.
tools="${tmp}/tools"; mkdir "${tools}"
for t in base64 basename bash cat chmod chown cp grep gzip head mktemp mv rm sed sha256sum tail tar tr wc; do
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
# With a blob the key comes from it. install.sh would then write to /etc, so the
# stubbed installer fails to stop it there.
: >"${STUB_LOG}"
STUB_FAIL=1 run --version "${version}" --blob-file "${tmp}/good.blob" --privileged --host-id host-1 >/dev/null 2>&1 && fail "stub should fail"
grep -q '^install-systemd --privileged --host-id host-1 --controller-key AbC+/=,dEf=$' "${STUB_LOG}" || fail "blob key not passed"
: >"${STUB_LOG}"
run --version "${version}" --privileged --host-id host-1 --controller-key KEY= >/dev/null 2>&1 || fail "privileged install failed"
grep -q '^install-systemd --privileged --host-id host-1 --controller-key KEY=$' "${STUB_LOG}" || fail "privileged args not passed"
: >"${STUB_LOG}"
run --version "${version}" >/dev/null 2>&1 || fail "plain install failed"
grep -q '^install-systemd $' "${STUB_LOG}" || fail "a plain install must not ask for the root executor"

echo "install.sh tests passed."

#!/usr/bin/env bash
# Machinarchy Agent installer. Published as a release asset next to the archives.
#
#   sudo bash install.sh --version vX.Y.Z --blob-file agent.blob [--start]
#   sudo bash install.sh --version vX.Y.Z --blob-file agent.blob --privileged --host-id ID
#   sudo bash install.sh --version vX.Y.Z --uninstall [--purge [--yes]]
#   sudo bash install.sh --version vX.Y.Z --rollback [--privileged]
#
# The install blob (printed by `machinarchy hosts add --agent`) holds a one-time
# token. It is read from a file or standard input, never from the command line.
# The archive is verified against the release checksums before anything runs.
set -euo pipefail

readonly REPO="machinarchy/machinarchy-agent"
readonly DEFAULT_VERSION="@RELEASE_TAG@" # stamped by the release workflow
readonly AGENT_GROUP="machagent"
readonly CONFIG_DIR="/etc/machinarchy-agent"
readonly SERVICE_NAME="machinarchy-agent"
readonly VERSION_PATTERN='^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z][0-9A-Za-z.-]*)?$'
readonly MAX_BLOB_BYTES=4096
readonly DEFAULT_STATE_FILE="/var/lib/machinarchy-agent/state.json"
JOIN_WAIT_SECONDS="${JOIN_WAIT_SECONDS:-60}"

# Set while the previous identity is put aside, for on_exit.
join_state="" join_dir="" join_was_active=0

die() { echo "install.sh: $*" >&2; exit 1; }

usage() {
  cat <<'USAGE'
Usage:
  sudo bash install.sh --version TAG [--blob-file FILE | --blob-stdin] [--start]
                       [--privileged [--host-id ID] [--controller-key KEY[,KEY]]]
  sudo bash install.sh --version TAG --uninstall [--purge [--yes]]
  sudo bash install.sh --version TAG --rollback [--privileged]

--version   Release tag to install (defaults to the tag this script was released with).
--blob-file Read the install blob from FILE. --blob-stdin reads it from standard input.
            The blob is never accepted as an argument.
--start     Enable and start the service after installing.
            A blob on a host that joined before always joins it again, with a
            new key: the service is started and the script waits. When the host
            has not joined, its previous identity and settings are put back.
--privileged
            Also install the root executor service, with an empty allow list.
            The first time it needs --host-id (the host's ID in the controller)
            and the controller key, from the blob or --controller-key.
            With --rollback, restore the previous root executor only.
USAGE
}

# parse_blob BLOB_FILE_OR_- : print validated KEY=VALUE lines. Only the three
# settings a host needs are accepted; anything else is refused. Controllers up to
# v0.2.0 also send MACHINARCHY_AGENT_NAME, which the agent refuses to start with,
# so it is dropped.
parse_blob() {
  local source="$1" raw decoded line key value
  if [[ "${source}" == "-" ]]; then
    raw="$(head -c $((MAX_BLOB_BYTES + 1)))" || true
  else
    [[ -f "${source}" ]] || die "blob file not found: ${source}"
    raw="$(head -c $((MAX_BLOB_BYTES + 1)) -- "${source}")" || true
  fi
  ((${#raw} <= MAX_BLOB_BYTES)) || die "the blob is larger than ${MAX_BLOB_BYTES} bytes"
  raw="$(tr -d '[:space:]' <<<"${raw}")"
  [[ "${raw}" =~ ^[A-Za-z0-9+/]+=*$ ]] || die "the blob is not valid base64"
  decoded="$(base64 -d <<<"${raw}" 2>/dev/null)" || die "the blob is not valid base64"
  # No control characters except newline (command substitution drops NULs, so
  # test the raw bytes too).
  if LC_ALL=C grep -q '[[:cntrl:]]' < <(tr -d '\n' <<<"${decoded}"); then
    die "the blob contains control characters"
  fi

  local seen_url="" seen_key="" seen_token="" out=""
  while IFS= read -r line || [[ -n "${line}" ]]; do
    [[ -z "${line}" || "${line}" == \#* ]] && continue
    [[ "${line}" == *=* ]] || die "the blob has a malformed line"
    key="${line%%=*}"
    value="${line#*=}"
    case "${key}" in
      MACHINARCHY_AGENT_NAME) continue ;;
      MACHINARCHY_AGENT_SERVER_URL)
        [[ "${value}" =~ ^https?://[][A-Za-z0-9.:/_-]+$ ]] || die "invalid server URL in the blob"
        seen_url=1 ;;
      MACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY)
        [[ "${value}" =~ ^[A-Za-z0-9+/=,]+$ ]] || die "invalid controller key in the blob"
        seen_key=1 ;;
      MACHINARCHY_AGENT_ENROLLMENT_TOKEN)
        [[ "${value}" =~ ^[A-Za-z0-9._~+/=-]+$ ]] || die "invalid enrolment token in the blob"
        seen_token=1 ;;
      *) die "the blob sets an unexpected setting: ${key}" ;;
    esac
    out+="${key}=${value}"$'\n'
  done <<<"${decoded}"
  [[ -n "${seen_url}" && -n "${seen_key}" && -n "${seen_token}" ]] || die "the blob must set the server URL, controller key and enrolment token"
  printf '%s' "${out}"
}

# apply_blob SETTINGS CONFIG_DIR OWNER_SPEC : merge validated settings into
# agent.env, keeping every other operator setting, and keep the token in its own
# 0600 file instead of agent.env. OWNER_SPEC is "user:group" for agent.env/dir
# files (root:machagent in production).
apply_blob() {
  local settings="$1" dir="$2" owner="$3" token_owner="$4"
  local env_file="${dir}/agent.env" token_file="${dir}/enrollment.token"
  local token="" tmp_env tmp_token line

  while IFS= read -r line; do
    [[ "${line}" == MACHINARCHY_AGENT_ENROLLMENT_TOKEN=* ]] && token="${line#*=}"
  done <<<"${settings}"
  [[ -n "${token}" ]] || die "no enrolment token to install"

  tmp_token="$(umask 077 && mktemp "${dir}/.enrollment.token.XXXXXX")"
  printf '%s\n' "${token}" >"${tmp_token}"
  chmod 0600 "${tmp_token}"
  chown "${token_owner}" "${tmp_token}"
  mv -f -- "${tmp_token}" "${token_file}"

  tmp_env="$(umask 027 && mktemp "${dir}/.agent.env.XXXXXX")"
  if [[ -f "${env_file}" ]]; then
    grep -v -E '^MACHINARCHY_AGENT_(NAME|SERVER_URL|CONTROLLER_PUBLIC_KEY|CONTROLLER_PUBLIC_KEY_FILE|ENROLLMENT_TOKEN|ENROLLMENT_TOKEN_FILE)=' "${env_file}" >"${tmp_env}" || true
  fi
  {
    echo "# Set by install.sh; the one-time token is in ${token_file}."
    while IFS= read -r line; do
      [[ -n "${line}" && "${line}" != MACHINARCHY_AGENT_ENROLLMENT_TOKEN=* ]] && printf '%s\n' "${line}"
    done <<<"${settings}"
    echo "MACHINARCHY_AGENT_ENROLLMENT_TOKEN_FILE=${token_file}"
  } >>"${tmp_env}"
  chmod 0640 "${tmp_env}"
  chown "${owner}" "${tmp_env}"
  mv -f -- "${tmp_env}" "${env_file}"
}

# joined STATE_FILE : the agent holds an identity of the controller.
joined() { [[ -f "$1" ]] && grep -q '"identity":{' "$1"; }

# set_aside STATE_FILE CONFIG_DIR : a blob always joins with a new key. A host
# that has an identity keeps it, and its settings, as *.before until the new
# join has worked. The state file is moved last: with it in place, the copies
# are complete.
set_aside() {
  local state="$1" dir="$2" name
  # A run that was killed left the previous identity behind.
  joined "${state}" || restore_previous "${state}" "${dir}"
  rm -f -- "${state}.before" "${dir}/agent.env.before" "${dir}/enrollment.token.before"
  if ! joined "${state}"; then
    rm -f -- "${state}"
    return 0
  fi
  for name in agent.env enrollment.token; do
    [[ ! -f "${dir}/${name}" ]] || cp -p -- "${dir}/${name}" "${dir}/${name}.before"
  done
  mv -f -- "${state}" "${state}.before"
}

# restore_previous STATE_FILE CONFIG_DIR : undo set_aside.
restore_previous() {
  local state="$1" dir="$2"
  [[ -f "${state}.before" ]] || return 0
  [[ ! -f "${dir}/agent.env.before" ]] || mv -f -- "${dir}/agent.env.before" "${dir}/agent.env"
  if [[ -f "${dir}/enrollment.token.before" ]]; then
    mv -f -- "${dir}/enrollment.token.before" "${dir}/enrollment.token"
  else
    rm -f -- "${dir}/enrollment.token"
  fi
  mv -f -- "${state}.before" "${state}"
}

# join_host SETTINGS CONFIG_DIR STATE_FILE OWNER TOKEN_OWNER : join with the
# blob's settings and wait for the controller. on_exit puts the previous
# identity back unless this succeeds.
join_host() {
  local settings="$1" dir="$2" state="$3" owner="$4" token_owner="$5" i
  if systemctl is-active --quiet "${SERVICE_NAME}"; then join_was_active=1; fi
  systemctl stop "${SERVICE_NAME}" || die "could not stop ${SERVICE_NAME}"
  join_state="${state}" join_dir="${dir}"
  set_aside "${state}" "${dir}"
  apply_blob "${settings}" "${dir}" "${owner}" "${token_owner}"
  systemctl reset-failed "${SERVICE_NAME}" 2>/dev/null || true
  systemctl start "${SERVICE_NAME}" || die "could not start ${SERVICE_NAME}"
  echo "Waiting until this host has joined ..."
  for ((i = 0; i < JOIN_WAIT_SECONDS; i++)); do
    if joined "${state}" || systemctl is-failed --quiet "${SERVICE_NAME}"; then break; fi
    sleep 1
  done
  joined "${state}" || die "the host has not joined; see: journalctl -u ${SERVICE_NAME}"
  join_state=""
  rm -f -- "${state}.before" "${dir}/agent.env.before" "${dir}/enrollment.token.before"
  echo "Joined."
}

# on_exit : also runs when the script is stopped in the middle of a join.
on_exit() {
  local status=$?
  set +e
  trap '' INT TERM HUP PIPE
  if [[ -n "${join_state}" ]]; then
    local restored=0
    if [[ -f "${join_state}.before" ]] && ! joined "${join_state}"; then
      systemctl stop "${SERVICE_NAME}"
      restore_previous "${join_state}" "${join_dir}" && restored=1
    fi
    # It was stopped for the join, whether or not anything was moved yet.
    if ((join_was_active)); then
      systemctl reset-failed "${SERVICE_NAME}" 2>/dev/null
      systemctl start "${SERVICE_NAME}"
    fi
    ((!restored)) || echo "install.sh: the previous identity and settings are back." >&2
  fi
  [[ -z "${work:-}" ]] || rm -rf -- "${work}"
  exit "${status}"
}

# fetch_release VERSION WORKDIR : download, verify and extract; print the extracted directory.
fetch_release() {
  local version="$1" work="$2" arch asset base listing
  case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) die "unsupported CPU architecture: $(uname -m) (amd64 and arm64 only)" ;;
  esac
  asset="machinarchy-agent_${version}_linux_${arch}.tar.gz"
  base="https://github.com/${REPO}/releases/download/${version}"

  for name in "${asset}" checksums.txt; do
    curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --tlsv1.2 \
      --output "${work}/${name}" "${base}/${name}" || die "could not download ${name} for ${version}"
  done

  listing="$(grep -F -e "  ${asset}" "${work}/checksums.txt" || true)"
  [[ "$(wc -l <<<"${listing}")" -eq 1 && -n "${listing}" ]] || die "checksums.txt has no single entry for ${asset}"
  (cd "${work}" && sha256sum --check --status <<<"${listing}") || die "checksum mismatch for ${asset}; nothing was installed"

  if command -v gh >/dev/null 2>&1; then
    gh attestation verify "${work}/${asset}" --repo "${REPO}" >/dev/null \
      || die "attestation verification failed for ${asset} (remove gh from PATH to skip this optional check)"
    echo "Attestation verified." >&2
  else
    echo "Note: gh is not installed; only the checksum was verified (it detects corruption, not a compromised release)." >&2
  fi

  tar -xzf "${work}/${asset}" -C "${work}"
  [[ -d "${work}/machinarchy-agent_${version}_linux_${arch}" ]] || die "unexpected archive layout"
  printf '%s\n' "${work}/machinarchy-agent_${version}_linux_${arch}"
}

main() {
  local version="${DEFAULT_VERSION}" blob_source="" action=install start=0 purge=0 yes=0 dir
  local privileged=0 host_id="" controller_key=""
  while (($#)); do
    case "$1" in
      --version) [[ $# -ge 2 ]] || die "--version needs a value"; version="$2"; shift 2 ;;
      --blob-file) [[ $# -ge 2 ]] || die "--blob-file needs a path"; blob_source="$2"; shift 2 ;;
      --blob-stdin) blob_source="-"; shift ;;
      --start) start=1; shift ;;
      --uninstall) action=uninstall; shift ;;
      --rollback) action=rollback; shift ;;
      --purge) purge=1; shift ;;
      --yes) yes=1; shift ;;
      --privileged) privileged=1; shift ;;
      --host-id) [[ $# -ge 2 ]] || die "--host-id needs a value"; host_id="$2"; shift 2 ;;
      --controller-key) [[ $# -ge 2 ]] || die "--controller-key needs a value"; controller_key="$2"; shift 2 ;;
      -h|--help) usage; exit 0 ;;
      *) usage >&2; die "unknown argument: $1 (the blob is never passed as an argument)" ;;
    esac
  done

  [[ "$(id -u)" -eq 0 ]] || die "run as root (for example: sudo bash install.sh ...)"
  [[ "$(uname -s)" == "Linux" ]] || die "Linux only"
  [[ "${version}" =~ ${VERSION_PATTERN} ]] || die "pass --version vX.Y.Z (this script has no release tag stamped in)"
  for tool in curl tar sha256sum base64 systemctl; do
    command -v "${tool}" >/dev/null 2>&1 || die "required command not found: ${tool}"
  done
  if [[ "${action}" != install && -n "${blob_source}" ]]; then die "a blob is only used when installing"; fi

  if [[ -n "${host_id}${controller_key}" ]] && { ((!privileged)) || [[ "${action}" != install ]]; }; then
    die "--host-id and --controller-key are only used with --privileged when installing"
  fi
  if ((privileged)) && [[ "${action}" == uninstall ]]; then die "--uninstall always removes the root executor; drop --privileged"; fi

  local settings=""
  if [[ -n "${blob_source}" ]]; then
    settings="$(parse_blob "${blob_source}")" # validate before downloading anything
  fi

  work="$(umask 077 && mktemp -d)"
  trap on_exit EXIT
  trap 'exit 130' INT TERM HUP
  dir="$(fetch_release "${version}" "${work}")"

  case "${action}" in
    uninstall)
      local args=()
      ((purge)) && args+=(--purge)
      ((yes)) && args+=(--yes)
      "${dir}/uninstall-systemd.sh" ${args[@]+"${args[@]}"}
      exit 0 ;;
    rollback)
      local rollback_args=()
      ((privileged)) && rollback_args+=(--privileged)
      "${dir}/rollback-systemd.sh" ${rollback_args[@]+"${rollback_args[@]}"}
      exit 0 ;;
  esac

  local install_args=() line
  if ((privileged)); then
    install_args+=(--privileged)
    [[ -z "${host_id}" ]] || install_args+=(--host-id "${host_id}")
    # The controller's public key, which the root executor trusts.
    if [[ -z "${controller_key}" ]]; then
      while IFS= read -r line; do
        [[ "${line}" == MACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY=* ]] && controller_key="${line#*=}"
      done <<<"${settings}"
    fi
    [[ -z "${controller_key}" ]] || install_args+=(--controller-key "${controller_key}")
  fi
  "${dir}/install-systemd.sh" ${install_args[@]+"${install_args[@]}"}
  local state="" join=0
  if [[ -f "${CONFIG_DIR}/agent.env" ]]; then
    state="$(sed -n 's/^MACHINARCHY_AGENT_STATE_FILE=//p' "${CONFIG_DIR}/agent.env" | tail -n 1)"
  fi
  state="${state:-${DEFAULT_STATE_FILE}}"
  # A host that has run before is joined again now, not at some later start.
  if [[ -n "${settings}" ]] && { ((start)) || [[ -f "${state}" || -f "${state}.before" ]]; }; then
    join=1
  fi
  if ((join)); then
    ((!start)) || systemctl enable "${SERVICE_NAME}"
    join_host "${settings}" "${CONFIG_DIR}" "${state}" "root:${AGENT_GROUP}" "${AGENT_GROUP}:${AGENT_GROUP}"
    echo "Configuration written to ${CONFIG_DIR}/agent.env; one-time token in ${CONFIG_DIR}/enrollment.token."
  elif [[ -n "${settings}" ]]; then
    apply_blob "${settings}" "${CONFIG_DIR}" "root:${AGENT_GROUP}" "${AGENT_GROUP}:${AGENT_GROUP}"
    echo "Configuration written to ${CONFIG_DIR}/agent.env; one-time token in ${CONFIG_DIR}/enrollment.token."
    systemctl is-active --quiet "${SERVICE_NAME}" && systemctl restart "${SERVICE_NAME}"
  elif [[ ! -s "${CONFIG_DIR}/agent.env" ]]; then
    echo "No blob given: edit ${CONFIG_DIR}/agent.env before starting."
  fi
  if ((start && !join)); then
    systemctl enable --now "${SERVICE_NAME}"
    echo "Service started."
  elif ((!start && !join)); then
    echo "Start it with: systemctl enable --now ${SERVICE_NAME}"
  fi
  echo "After the agent registers, delete ${CONFIG_DIR}/enrollment.token."
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  main "$@"
fi

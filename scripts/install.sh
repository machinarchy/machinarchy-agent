#!/usr/bin/env bash
# Machinarchy Agent installer. Published as a release asset next to the archives.
#
#   sudo bash install.sh --version vX.Y.Z --blob-file agent.blob
#   sudo bash install.sh --version vX.Y.Z --blob-file agent.blob --privileged
#   sudo bash install.sh --version vX.Y.Z --uninstall [--purge [--yes]]
#   sudo bash install.sh --version vX.Y.Z --rollback [--privileged]
#
# The install blob (printed by `machinarchy hosts add --agent`) holds a one-time
# token. It is read from a file or standard input, never from the command line.
# The script of a server also takes the token alone, as an argument or typed on
# the terminal (ADR-0016, Machinarchy ADR-137). The archive is verified against
# the release checksums before anything runs.
#
# Two sources, one script. As a release asset it downloads from GitHub. A
# Machinarchy server that hands it out fills in SERVER_BASE and SERVER_SUMS below
# (its own address and the lines of its checksums.txt); then the archive comes
# from that server. It also fills in SERVER_AGENT_URL and SERVER_KEYS (its
# address for agents and its public keys), and one line does everything:
#
#   curl -fsS https://SERVER/install/agent.sh | sudo bash -s -- TOKEN
#
# or, with the blob:
#
#   sudo bash agent.sh <<'END'
#   BLOB
#   lines for the root executor's allow list, if any
#   END
set -euo pipefail

# The names that hold the token or the blob. One that the environment exports
# would pass what the script puts into it on to every program it starts.
set +a
unset -v token typed settings input input_blob input_lines blob raw decoded value line out lines ignored

# Empty when the script comes through a pipe: then $0 is the shell, not a file
# of ours, and standard input is the script itself.
readonly SCRIPT_FILE="${BASH_SOURCE[0]:-}"
readonly REPO="machinarchy/machinarchy-agent"
readonly DEFAULT_VERSION="@RELEASE_TAG@" # stamped by the release workflow
# Filled in by a server that hands out this script; unfilled from GitHub. Each
# placeholder stands only here: a value of several lines would end a comment.
readonly SERVER_BASE="@SERVER_BASE@"
readonly SERVER_SUMS="@SERVER_SUMS@"
readonly SERVER_AGENT_URL="@SERVER_AGENT_URL@"
readonly SERVER_KEYS="@SERVER_KEYS@"
readonly TOKEN_PATTERN='^mae_[A-Za-z0-9_-]{43}$'
readonly TTY="/dev/tty"
readonly AGENT_GROUP="machagent"
readonly CONFIG_DIR="/etc/machinarchy-agent"
readonly SERVICE_NAME="machinarchy-agent"
readonly VERSION_PATTERN='^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z][0-9A-Za-z.-]*)?$'
readonly MAX_BLOB_BYTES=4096
readonly MAX_INPUT_BYTES=65536 # the blob and the lines together
readonly SERVER_URL_PATTERN='^https?://[][A-Za-z0-9.:_-]+(/[A-Za-z0-9._~/-]*)?$'
readonly EXEC_BIN="/usr/local/libexec/machinarchy/executor"
readonly EXEC_CONFIG_DIR="/etc/machinarchy/executor"
readonly DEFAULT_STATE_FILE="/var/lib/machinarchy-agent/state.json"
JOIN_WAIT_SECONDS="${JOIN_WAIT_SECONDS:-60}"

# Set while the previous identity is put aside, for on_exit.
join_state="" join_dir="" join_was_active=0 join_since=""
# The download folder, which on_exit deletes; never one from the environment.
work=""
# A script from a server is deleted after it has installed.
remove_self=""

# Progress goes to stderr: the output of some functions is captured.
step_n=0 step_total=0 wait_open=0
info() { wait_end; echo "[INFO]  $*" >&2; }
warn() { wait_end; echo "[WARN]  $*" >&2; }
step() { step_n=$((step_n + 1)); info "[${step_n}/${step_total}] $*"; }
die() { wait_end; echo "[ERROR] install.sh: $*" >&2; exit 1; }

# wait_tick WHAT SECONDS : one line that counts on a terminal, a line every ten
# seconds otherwise. wait_end closes the counting line.
wait_tick() {
  if [[ -t 2 ]]; then
    printf '\r        waiting for %s, %ds of %ds' "$1" "$2" "${JOIN_WAIT_SECONDS}" >&2
    wait_open=1
  elif (($2 > 0 && $2 % 10 == 0)); then
    echo "        waiting for $1, $2s of ${JOIN_WAIT_SECONDS}s" >&2
  fi
}
wait_end() {
  ((!wait_open)) || printf '\n' >&2
  wait_open=0
}

# show_reason SINCE : say why the wait goes on, each time the reason changes.
last_reason=""
show_reason() {
  local why
  why="$(why_not "$1")"
  [[ "${why}" != "see: journalctl"* && "${why}" != "${last_reason}" ]] || return 0
  last_reason="${why}"
  warn "not yet: ${why}"
}

from_server() { [[ "${SERVER_BASE}" != @*@ ]]; }

usage() {
  cat <<'USAGE'
Usage:
  curl -fsS https://SERVER/install/agent.sh | sudo bash -s -- [TOKEN] [--allow LINE]...
  sudo bash install.sh --version TAG [--blob-file FILE | --blob-stdin] [--start]
                       [--privileged [--host-id ID] [--controller-key KEY[,KEY]]]
  sudo bash install.sh --version TAG --uninstall [--purge [--yes]]
  sudo bash install.sh --version TAG --rollback [--privileged]

--version   Release tag to install (defaults to the tag this script was released with).
--blob-file Read the install blob from FILE. --blob-stdin reads it from standard input.
            The blob is never accepted as an argument. On standard input, lines
            for the root executor's allow list may follow it, or come alone for
            a host that has joined; they imply --privileged. A script handed
            out by a Machinarchy server reads standard input without the flag.
            A blob enables and starts the service, waits until the host has
            joined and then deletes the token and the blob file. It always joins
            with a new key; when that fails, the previous identity and settings
            are put back.
TOKEN       Only in a script handed out by a Machinarchy server, which knows its
            address and keys: join with this one-time token. Without one, a new
            host asks for it on the terminal and a joined host is updated.
--allow     A line for the root executor's allow list; repeat for more. Implies
            --privileged. On a joined host that has the root executor, lines
            without a token change only the list.
--start     Without a blob, enable and start the service after installing.
--privileged
            Also install the root executor service, with an empty allow list.
            The host's ID and the controller key are taken from the join; on a
            host that has not joined, give --host-id and --controller-key.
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
    [[ -f "${source}" ]] ||
      die "blob file not found (the path is not shown: it may be a blob or a token)"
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

# token_settings TOKEN : the settings of a join with the token alone, checked as
# those of a blob are.
token_settings() {
  local value
  for value in "${SERVER_AGENT_URL}" "${SERVER_KEYS}"; do
    [[ "${value}" != @*@ && "${value}" != *$'\n'* ]] || die "this script has no address and key for a token; use a blob"
  done
  printf 'MACHINARCHY_AGENT_%s\n' "SERVER_URL=${SERVER_AGENT_URL}" \
    "CONTROLLER_PUBLIC_KEY=${SERVER_KEYS}" "ENROLLMENT_TOKEN=$1" | base64 | parse_blob -
}

# ask_token : read the token from the terminal without showing it, never from
# standard input, which may be the script itself.
ask_token() {
  local typed=""
  { : <"${TTY}"; } 2>/dev/null ||
    die "this host has not joined and there is no terminal to ask for a token; run: curl ... | sudo bash -s -- TOKEN"
  printf 'Token for this host (not shown): ' >&2
  IFS=$' \t\r' read -r -s typed <"${TTY}" || true
  echo >&2
  [[ "${typed}" =~ ${TOKEN_PATTERN} ]] || die "that is not a token (mae_ and 43 characters)"
  printf '%s' "${typed}"
}

# split_input TEXT : set input_blob to the leading lines that are base64 and
# input_lines to the rest, which starts at the first line with any other
# character (every line of an allow list has a space or a dot).
split_input() {
  local line rest=0
  input_blob="" input_lines=""
  while IFS= read -r line || [[ -n "${line}" ]]; do
    line="${line%$'\r'}"
    if ((!rest)) && [[ "${line}" =~ ^[[:space:]]*[A-Za-z0-9+/=]*[[:space:]]*$ ]]; then
      input_blob+="${line}"
    else
      rest=1
      input_lines+="${line}"$'\n'
    fi
  done <<<"$1"
  input_blob="${input_blob//[[:space:]]/}"
  # Notes and empty lines alone ask for nothing.
  grep -q -v -e '^#' -e '^$' <<<"${input_lines}" || input_lines=""
}

# blob_name BLOB : the host's name, when the blob of a checked input has one. It
# is only shown.
blob_name() {
  local name
  name="$(tr -d '[:space:]' <<<"$1" | base64 -d 2>/dev/null | sed -n 's/^MACHINARCHY_AGENT_NAME=//p' | head -n 1)" || true
  if [[ "${name}" =~ ^[A-Za-z0-9._-]{1,253}$ ]]; then printf '%s' "${name}"; fi
}

# package_of TOOL FAMILY : the package that holds TOOL.
package_of() {
  case "$1" in
    sha256sum|base64) echo coreutils ;;
    cmp) echo diffutils ;;
    getent) if [[ "$2" == debian ]]; then echo libc-bin; else echo glibc; fi ;;
    groupadd|useradd|usermod) if [[ "$2" == debian ]]; then echo passwd; elif [[ "$2" == suse ]]; then echo shadow; else echo shadow-utils; fi ;;
    systemctl) echo systemd ;;
    *) echo "$1" ;;
  esac
}

# check_tools OS_RELEASE : name everything that is missing at once, with the
# command that installs it on this system.
check_tools() {
  local release="$1" tool package family="" install="install" missing=() packages=""
  for tool in curl tar gzip sha256sum base64 cmp grep sed getent groupadd useradd usermod systemctl; do
    command -v "${tool}" >/dev/null 2>&1 || missing+=("${tool}")
  done
  ((${#missing[@]})) || return 0
  if [[ -r "${release}" ]]; then
    family="$(sed -n -e 's/^ID=//p' -e 's/^ID_LIKE=//p' "${release}" | tr '\n"' '  ')"
  fi
  case " ${family} " in
    *" debian "*|*" ubuntu "*) family=debian install="apt-get install" ;;
    *" fedora "*|*" rhel "*|*" amzn "*) family=fedora install="dnf install" ;;
    *suse*) family=suse install="zypper install" ;;
  esac
  for tool in "${missing[@]}"; do
    package="$(package_of "${tool}" "${family}")"
    [[ " ${packages} " == *" ${package} "* ]] || packages="${packages:+${packages} }${package}"
  done
  die "required commands not found: ${missing[*]}; first run: ${install} ${packages}"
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
  # The folder is the agent's: a link there to another folder would make mv put
  # the file into that one.
  rm -f -- "${state}" || return 1
  mv -f -- "${state}.before" "${state}"
}

# why_not SINCE : the reason for a failed join, in words, from the agent's log.
why_not() {
  local why
  why="$(journalctl -u "${SERVICE_NAME}" --no-pager -o cat --since "$1" 2>/dev/null | grep -o -e '"error":.*' -e '^invalid configuration: .*' | tail -n 1)" || true
  # Only the message, not the rest of the log line.
  why="${why#\"error\":\"}"
  why="${why%%\",\"*}"
  why="${why%\"\}}"
  case "${why}" in
    *enrollment_rejected*|*"rejected enrollment"*) echo "the token was used already, or its time is over; make a new command on the server" ;;
    *"this is another server"*) echo "the server at that address is not the one that made this command" ;;
    *clock*) echo "this machine's clock is wrong; set it right (see timedatectl): ${why}" ;;
    *"connection refused"*|*timeout*|*"deadline"*|*"no such host"*|*"no route"*|*unreachable*) echo "no answer from the server; check the address and the firewall (outgoing)" ;;
    *"not authorized"*|*Unauthenticated*|*PermissionDenied*) echo "the server refuses this machine; check its clock (see timedatectl): ${why}" ;;
    "") echo "see: journalctl -u ${SERVICE_NAME}" ;;
    *) echo "${why}" ;;
  esac
}

# lease_of STATE_FILE : when the lease of the identity ends.
lease_of() { grep -o '"lease_expires_at":"[^"]*"' "$1" 2>/dev/null | head -n 1 || true; }

# confirm_lease STATE_FILE BEFORE : registering does not check the clock, a
# renewal does. The restarted agent renews at once.
confirm_lease() {
  local i
  last_reason=""
  for ((i = 0; i < JOIN_WAIT_SECONDS; i++)); do
    if [[ "$(lease_of "$1")" != "$2" ]]; then wait_end; return 0; fi
    if systemctl is-failed --quiet "${SERVICE_NAME}"; then break; fi
    ((i % 3 != 2)) || show_reason "${3:-${join_since}}"
    wait_tick "the server" "${i}"
    sleep 1
  done
  wait_end
  return 1
}

# host_id_of STATE_FILE : the host's ID in the controller. The state file is the
# agent's, so only a plain identifier is taken from it.
host_id_of() {
  local id
  id="$(grep -o '"host_id":"[^"]*"' "$1" 2>/dev/null | head -n 1 | cut -d'"' -f4)" || true
  [[ "${id}" =~ ^[A-Za-z0-9_-]{1,128}$ ]] || return 1
  printf '%s' "${id}"
}

# add_lines BINARY DIR LINES : add the pasted lines to the marked block of the
# allow list; BINARY checks and merges them.
add_lines() {
  local binary="$1" dir="$2" temp
  temp="$(mktemp "${dir}/.new.XXXXXX")"
  if ! "${binary}" --merge-allow-list "${dir}/allow" <<<"$3" >"${temp}"; then
    rm -f -- "${temp}"
    die "the lines were not added to ${dir}/allow"
  fi
  if cmp -s -- "${temp}" "${dir}/allow"; then rm -f -- "${temp}"; return 0; fi
  chown "$(id -u):$(id -g)" "${temp}"
  chmod 0644 "${temp}"
  mv -f -- "${temp}" "${dir}/allow"
}

# show_allowed FILE : everything the list allows, not only what was added now.
show_allowed() {
  local lines
  lines="$(grep -v -E '^[[:space:]]*(#|$)' "$1" 2>/dev/null)" || true
  if [[ -z "${lines}" ]]; then
    echo "The root service is installed; its list is empty, so it may do nothing yet."
  else
    echo "Machinarchy may do this as root on this machine ($1):"
    printf '  %s\n' "${lines//$'\n'/$'\n'  }" | LC_ALL=C tr -d '\000-\010\013-\037\177'
  fi
}

# join_host SETTINGS CONFIG_DIR STATE_FILE OWNER TOKEN_OWNER : join with the
# blob's settings and wait for the controller. Unless this succeeds, on_exit
# puts the previous identity back, or leaves no token behind.
join_host() {
  local settings="$1" dir="$2" state="$3" owner="$4" token_owner="$5" i
  if systemctl is-active --quiet "${SERVICE_NAME}"; then join_was_active=1; fi
  systemctl stop "${SERVICE_NAME}" || die "could not stop ${SERVICE_NAME}"
  join_state="${state}" join_dir="${dir}"
  set_aside "${state}" "${dir}"
  apply_blob "${settings}" "${dir}" "${owner}" "${token_owner}"
  systemctl reset-failed "${SERVICE_NAME}" 2>/dev/null || true
  systemctl start "${SERVICE_NAME}" || die "could not start ${SERVICE_NAME}"
  join_since="@$(date +%s)"
  last_reason=""
  for ((i = 0; i < JOIN_WAIT_SECONDS; i++)); do
    if joined "${state}" || systemctl is-failed --quiet "${SERVICE_NAME}"; then break; fi
    ((i % 3 != 2)) || show_reason "${join_since}"
    wait_tick "the server" "${i}"
    sleep 1
  done
  wait_end
  joined "${state}" || die "the host has not joined: $(why_not "${join_since}")"
  join_state=""
  rm -f -- "${state}.before" "${dir}/agent.env.before" "${dir}/enrollment.token.before"
}

# on_exit : also runs when the script is stopped in the middle of a join.
on_exit() {
  local status=$?
  set +e
  trap '' INT TERM HUP PIPE
  wait_end
  if [[ -n "${join_state}" ]]; then
    local restored=0 fresh=0
    if [[ -f "${join_state}.before" ]] && ! joined "${join_state}"; then
      systemctl stop "${SERVICE_NAME}"
      restore_previous "${join_state}" "${join_dir}" && restored=1
    elif ! joined "${join_state}"; then
      # There is nothing to go back to: no service that waits, and no token.
      fresh=1
      systemctl stop "${SERVICE_NAME}"
      systemctl disable --quiet "${SERVICE_NAME}"
      rm -f -- "${join_dir}/enrollment.token"
    fi
    # It was stopped for the join, whether or not anything was moved yet.
    if ((join_was_active && !fresh)); then
      systemctl reset-failed "${SERVICE_NAME}" 2>/dev/null
      systemctl start "${SERVICE_NAME}"
    fi
    ((!restored)) || warn "install.sh: the previous identity and settings are back."
  fi
  [[ -z "${work:-}" ]] || rm -rf -- "${work}"
  [[ -z "${remove_self}" ]] || rm -f -- "${remove_self}"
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
  if from_server; then
    fetch_server "${asset}" "${work}"
    unpack "${version}" "${work}" "${arch}"
    return
  fi
  base="https://github.com/${REPO}/releases/download/${version}"

  local bar=(--silent --show-error)
  for name in "${asset}" checksums.txt; do
    if [[ "${name}" == "${asset}" && -t 2 ]]; then bar=(--progress-bar); else bar=(--silent --show-error); fi
    curl --fail "${bar[@]}" --location --proto '=https' --proto-redir '=https' --tlsv1.2 \
      --connect-timeout 20 --speed-limit 1 --speed-time 60 \
      --output "${work}/${name}" "${base}/${name}" || die "could not download ${name} for ${version}"
  done

  listing="$(grep -F -e "  ${asset}" "${work}/checksums.txt" || true)"
  [[ "$(wc -l <<<"${listing}")" -eq 1 && -n "${listing}" ]] || die "checksums.txt has no single entry for ${asset}"
  (cd "${work}" && sha256sum --check --status <<<"${listing}") || die "checksum mismatch for ${asset}; nothing was installed"

  if command -v gh >/dev/null 2>&1; then
    gh attestation verify "${work}/${asset}" --repo "${REPO}" >/dev/null \
      || die "attestation verification failed for ${asset} (remove gh from PATH to skip this optional check)"
    info "Attestation verified."
  else
    warn "gh is not installed; only the checksum was verified (it detects corruption, not a compromised release)."
  fi

  unpack "${version}" "${work}" "${arch}"
}

# unpack VERSION WORKDIR ARCH : extract the verified archive; print its directory.
unpack() {
  local dir="$2/machinarchy-agent_$1_linux_$3"
  tar -xzf "${dir}.tar.gz" -C "$2"
  [[ -d "${dir}" ]] || die "unexpected archive layout"
  printf '%s\n' "${dir}"
}

# fetch_server ASSET WORKDIR : download from the server and verify. The checksum
# is in this script, and the script's own is in the command that was pasted, so
# the download needs no trusted certificate. A broken off download goes on.
fetch_server() {
  local asset="$1" work="$2" listing try
  [[ "${SERVER_BASE}" =~ ${SERVER_URL_PATTERN} ]] || die "this script has no valid server address"
  listing="$(grep -F -e "  ${asset}" <<<"${SERVER_SUMS}" || true)"
  [[ "$(wc -l <<<"${listing}")" -eq 1 && -n "${listing}" ]] || die "this server has no ${asset}"
  local bar=(--silent --show-error)
  [[ ! -t 2 ]] || bar=(--progress-bar)
  for try in 1 2 3 4 5; do
    if curl --fail "${bar[@]}" --insecure --proto '=https,http' --connect-timeout 20 \
      --speed-limit 1 --speed-time 60 --continue-at - --output "${work}/${asset}" "${SERVER_BASE%/}/install/${asset}"; then
      break
    fi
    ((try < 5)) || die "could not download ${asset} from ${SERVER_BASE}"
    warn "the download failed (try ${try} of 5); trying again"
    sleep 2
  done
  (cd "${work}" && sha256sum --check --status <<<"${listing}") || die "checksum mismatch for ${asset}; nothing was installed"
}

main() {
  local version="${DEFAULT_VERSION}" blob_source="" action=install start=0 purge=0 yes=0 dir
  local privileged=0 host_id="" controller_key="" token="" allow="" position=0
  while (($#)); do
    position=$((position + 1))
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
      --allow)
        [[ $# -ge 2 ]] || die "--allow needs a line"
        [[ -n "$2" && "$2" != \#* && "$2" != *$'\n'* ]] || die "--allow takes one line of the allow list"
        allow+="$2"$'\n'; shift 2 ;;
      -h|--help) usage; exit 0 ;;
      *)
        # Never printed: it may be a token, or a blob that holds one.
        if [[ -z "${token}" && "$1" =~ ${TOKEN_PATTERN} ]]; then token="$1"; shift
        else usage >&2; die "unknown argument ${position} (not shown: it may be a token; a blob is never passed as an argument)"; fi ;;
    esac
  done

  local input=""
  [[ "$(id -u)" -eq 0 ]] || die "run as root (for example: sudo bash install.sh ...)"
  [[ "$(uname -s)" == "Linux" ]] || die "Linux only"
  [[ "${version}" =~ ${VERSION_PATTERN} ]] || die "pass --version vX.Y.Z (this script has no release tag stamped in)"
  if from_server && [[ "${action}" == install ]]; then
    [[ -z "${SCRIPT_FILE}" || ! -f "$0" ]] || remove_self="$0"
    trap on_exit EXIT
    # With a token there is nothing to read, and an open pipe would never end.
    if [[ -z "${blob_source}${token}" && -n "${SCRIPT_FILE}" && ! -t 0 ]]; then blob_source="-"; fi
    # Only looked at for a second, to say that it counts for nothing. Without
    # SCRIPT_FILE standard input is the script.
    if [[ -n "${token}" && -n "${SCRIPT_FILE}" && ! -t 0 ]]; then
      local ignored=""
      if IFS= read -r -t 1 ignored || [[ -n "${ignored}" ]]; then
        warn "standard input is not read with a token; add lines with --allow"
      fi
    fi
  fi
  check_tools /etc/os-release
  if [[ "${action}" != install && -n "${blob_source}" ]]; then die "a blob is only used when installing"; fi
  if [[ "${action}" != install && -n "${token}${allow}" ]]; then die "a token and --allow are only used when installing"; fi
  if [[ -n "${token}" ]]; then
    from_server || die "this script is not from a Machinarchy server, so it takes no token; use a blob"
    [[ -z "${blob_source}" ]] || die "give a token or a blob, not both"
  fi

  if [[ -n "${host_id}${controller_key}" ]] && { ((!privileged)) || [[ "${action}" != install ]]; }; then
    die "--host-id and --controller-key are only used with --privileged when installing"
  fi
  if ((privileged)) && [[ "${action}" == uninstall ]]; then die "--uninstall always removes the root executor; drop --privileged"; fi

  local settings="" lines="" blob="" name=""
  if [[ "${blob_source}" == "-" ]]; then
    input="$(head -c $((MAX_INPUT_BYTES + 1)))" || true
    ((${#input} <= MAX_INPUT_BYTES)) || die "standard input is larger than ${MAX_INPUT_BYTES} bytes"
    split_input "${input}"
    blob="${input_blob}" lines="${input_lines}"
    if [[ -n "${blob}" ]]; then
      settings="$(parse_blob - <<<"${blob}")" # validate before downloading anything
      name="$(blob_name "${blob}")"
    elif [[ -z "${lines}" ]] && ! from_server; then
      die "no blob on standard input"
    fi
  elif [[ -n "${blob_source}" ]]; then
    settings="$(parse_blob "${blob_source}")"
    name="$(blob_name "$(cat -- "${blob_source}")")"
  elif [[ -n "${token}" ]]; then
    settings="$(token_settings "${token}")"
  fi
  lines+="${allow}"

  local state="" line
  if [[ -f "${CONFIG_DIR}/agent.env" ]]; then
    state="$(sed -n 's/^MACHINARCHY_AGENT_STATE_FILE=//p' "${CONFIG_DIR}/agent.env" | tail -n 1)"
  fi
  state="${state:-${DEFAULT_STATE_FILE}}"
  # Asked before the download, while the person is still there. --start and the
  # root service's host and key say that this install is not a join.
  if from_server && [[ "${action}" == install && -z "${settings}${host_id}${controller_key}" ]] &&
    ((!start)) && ! joined "${state}"; then
    token="$(ask_token)"
    settings="$(token_settings "${token}")"
  fi
  # Lines alone for a host that has the root service leave the rest as it is.
  local lines_only=0
  if [[ "${action}" == install && -n "${lines}" && -z "${settings}${host_id}${controller_key}" ]] &&
    ((!privileged && !start)) && [[ -f "${EXEC_BIN}" && -f "${EXEC_CONFIG_DIR}/allow" ]]; then
    lines_only=1
  fi
  # Lines are for the root service, and a paste from a server brings it along.
  if [[ -n "${lines}" ]] || { from_server && [[ -n "${settings}" ]]; }; then privileged=1; fi

  work="$(umask 077 && mktemp -d)"
  trap on_exit EXIT
  trap 'exit 130' INT TERM HUP
  # Download first; the rest depends on the path taken.
  case "${action}" in
    install)
      if [[ -n "${settings}" ]]; then step_total=5
      elif [[ -n "${lines}" ]] && ((!lines_only)); then step_total=3
      else step_total=2; fi ;;
    *) step_total=2 ;;
  esac
  step "Downloading machinarchy-agent ${version}"
  dir="$(fetch_release "${version}" "${work}")"

  case "${action}" in
    uninstall)
      local args=()
      ((purge)) && args+=(--purge)
      ((yes)) && args+=(--yes)
      step "Removing the agent"
      "${dir}/uninstall-systemd.sh" ${args[@]+"${args[@]}"}
      exit 0 ;;
    rollback)
      local rollback_args=()
      ((privileged)) && rollback_args+=(--privileged)
      step "Restoring the previous release"
      "${dir}/rollback-systemd.sh" ${rollback_args[@]+"${rollback_args[@]}"}
      exit 0 ;;
  esac

  # A bad line is refused before anything is installed.
  if [[ -n "${lines}" ]]; then
    "${dir}/machinarchy-agent" --merge-allow-list /dev/null <<<"${lines}" >/dev/null \
      || die "a line for the root service is refused (or this release cannot add lines); nothing was installed"
  fi

  if [[ -n "${lines}" && -z "${settings}" ]] && ! joined "${state}"; then
    die "this host has not joined; the lines need a blob before them"
  fi
  if ((lines_only)); then
    step "Adding the lines to the allow list"
    add_lines "${dir}/machinarchy-agent" "${EXEC_CONFIG_DIR}" "${lines}"
    show_allowed "${EXEC_CONFIG_DIR}/allow"
    # An install that stopped halfway leaves the list and no socket.
    systemctl is-active --quiet machinarchy-executor.socket ||
      warn "the root service's socket is not running, so it does nothing; to repair it, run again with --privileged"
    return 0
  fi

  if [[ -z "${settings}" ]]; then
    if ((privileged)); then
      # An installed root service keeps its host and keys.
      [[ -n "${host_id}" || -s "${EXEC_CONFIG_DIR}/host-id" ]] || host_id="$(host_id_of "${state}")" || host_id=""
      if [[ -z "${controller_key}" && ! -s "${EXEC_CONFIG_DIR}/trusted-keys" && -f "${CONFIG_DIR}/agent.env" ]]; then
        controller_key="$(sed -n 's/^MACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY=//p' "${CONFIG_DIR}/agent.env" | tail -n 1)"
      fi
    fi
    step "Installing the services"
    install_services "${dir}" "${privileged}" "${host_id}" "${controller_key}"
    [[ -z "${lines}" ]] || step "Adding the lines to the allow list"
    [[ -z "${lines}" ]] || add_lines "${dir}/machinarchy-agent" "${EXEC_CONFIG_DIR}" "${lines}"
    if ((start)); then
      systemctl enable --now "${SERVICE_NAME}"
      echo "Service started."
    elif [[ ! -s "${CONFIG_DIR}/agent.env" ]]; then
      echo "No blob given: edit ${CONFIG_DIR}/agent.env before starting."
    elif ! systemctl is-active --quiet "${SERVICE_NAME}"; then
      echo "Start it with: systemctl enable --now ${SERVICE_NAME}"
    fi
    echo "Machinarchy Agent ${version} is installed."
    ((!privileged)) || show_allowed "${EXEC_CONFIG_DIR}/allow"
    return 0
  fi

  # Join: the agent alone first, because the root service needs the host's ID.
  step "Installing the agent"
  install_services "${dir}" 0 "" "" >/dev/null
  systemctl enable --quiet "${SERVICE_NAME}"
  step "Joining $(sed -n 's/^MACHINARCHY_AGENT_SERVER_URL=//p' <<<"${settings}" | tail -n 1)"
  join_host "${settings}" "${CONFIG_DIR}" "${state}" "root:${AGENT_GROUP}" "${AGENT_GROUP}:${AGENT_GROUP}"
  rm -f -- "${CONFIG_DIR}/enrollment.token"
  # /dev/stdin and the like are no file of the operator's to delete.
  [[ "${blob_source}" == "-" || "${blob_source}" == /dev/* || "${blob_source}" == /proc/* ]] || rm -f -- "${blob_source}"

  local id lease restarted
  restarted="@$(date +%s)"
  id="$(host_id_of "${state}")" || id=""
  lease="$(lease_of "${state}")"
  if ((privileged)); then
    if [[ -z "${controller_key}" ]]; then
      while IFS= read -r line; do
        [[ "${line}" == MACHINARCHY_AGENT_CONTROLLER_PUBLIC_KEY=* ]] && controller_key="${line#*=}"
      done <<<"${settings}"
    fi
    # Restarts the agent, which so gets the root service's group.
    step "Installing the root service"
    install_services "${dir}" 1 "${host_id:-${id}}" "${controller_key}" >/dev/null
    [[ -z "${lines}" ]] || add_lines "${dir}/machinarchy-agent" "${EXEC_CONFIG_DIR}" "${lines}"
  else
    step "Restarting the agent"
    [[ ! -f "${EXEC_BIN}" ]] || warn "the root service still has its old host and keys; run again with --privileged to change them."
    systemctl restart "${SERVICE_NAME}"
  fi
  step "Waiting for the server to renew the lease"
  if ! confirm_lease "${state}" "${lease}" "${restarted}"; then
    ((!privileged)) || show_allowed "${EXEC_CONFIG_DIR}/allow" # the lines are added already
    die "the host has joined, but the server does not renew its lease: $(why_not "${restarted}")"
  fi
  if [[ -n "${name}" ]]; then echo "Joined as ${name}."; else echo "Joined. Host ID ${id}."; fi
  ((!privileged)) || show_allowed "${EXEC_CONFIG_DIR}/allow"
}

# install_services DIR PRIVILEGED HOST_ID CONTROLLER_KEY : run the release's
# own installer.
install_services() {
  local args=()
  if (($2)); then
    args+=(--privileged)
    [[ -z "$3" ]] || args+=(--host-id "$3")
    [[ -z "$4" ]] || args+=(--controller-key "$4")
  fi
  "$1/install-systemd.sh" ${args[@]+"${args[@]}"}
}

# The last statement, so that a script that arrives cut off runs nothing.
if [[ "${BASH_SOURCE[0]:-$0}" == "$0" ]]; then
  main "$@"
fi

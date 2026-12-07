#!/usr/bin/env bash
set -euo pipefail

readonly SERVICE_NAME="machinarchy-agent"
readonly AGENT_USER="machagent"
readonly AGENT_GROUP="machagent"
readonly BIN_DEST="/usr/local/bin/machinarchy-agent"
readonly UNIT_DEST="/etc/systemd/system/machinarchy-agent.service"
readonly CONFIG_DIR="/etc/machinarchy-agent"
readonly STATE_DIR="/var/lib/machinarchy-agent"
readonly BACKUP_DIR="/usr/local/lib/machinarchy-agent"
readonly EXEC_GROUP="machinarchy-exec"
readonly EXEC_DIR="/usr/local/libexec/machinarchy"
readonly EXEC_CONFIG_DIR="/etc/machinarchy/executor"
readonly EXEC_STATE_DIR="/var/lib/machinarchy-executor"
readonly EXEC_SOCKET="machinarchy-executor.socket"
readonly EXEC_SERVICE="machinarchy-executor@.service"

purge=0
yes=0
while (($#)); do
  case "$1" in
    --purge) purge=1; shift ;;
    --yes) yes=1; shift ;;
    -h|--help)
      echo "Usage: sudo ./uninstall-systemd.sh [--purge [--yes]]"
      echo "Default: remove the agent and root executor services and binaries, preserving configuration and state."
      echo "--purge: also permanently remove configuration, credentials and Agent state."
      exit 0
      ;;
    *) echo "Unknown argument: $1" >&2; exit 2 ;;
  esac
done

if [[ "${EUID}" -ne 0 ]]; then
  echo "Run this script as root." >&2
  exit 1
fi
if ((yes && !purge)); then
  echo "--yes is only valid together with --purge." >&2
  exit 2
fi
if ((purge && !yes)); then
  echo "PURGE requested: this permanently deletes ${CONFIG_DIR} and ${STATE_DIR}, including credentials and Agent identity,"
  echo "and the root executor's ${EXEC_CONFIG_DIR} and ${EXEC_STATE_DIR}."
  read -r -p 'Type PURGE to continue: ' confirmation
  [[ "${confirmation}" == "PURGE" ]] || { echo "Uninstall cancelled."; exit 1; }
fi

command -v systemctl >/dev/null 2>&1 || { echo "systemctl is required for native uninstall." >&2; exit 1; }
systemctl show-environment >/dev/null 2>&1 || { echo "The system systemd manager is not available; refusing to remove the service executable." >&2; exit 1; }
if systemctl is-active --quiet "${SERVICE_NAME}"; then
  systemctl stop "${SERVICE_NAME}" || {
    echo "Could not stop ${SERVICE_NAME}; refusing to remove its executable." >&2
    exit 1
  }
fi
if systemctl is-enabled --quiet "${SERVICE_NAME}"; then
  systemctl disable "${SERVICE_NAME}" || {
    echo "Could not disable ${SERVICE_NAME}; refusing to continue uninstall." >&2
    exit 1
  }
fi
# The root executor goes with the agent: nothing privileged is left listening.
if [[ -f "/etc/systemd/system/${EXEC_SOCKET}" ]]; then
  systemctl disable --now "${EXEC_SOCKET}" || {
    echo "Could not stop ${EXEC_SOCKET}; refusing to remove the root executor." >&2
    exit 1
  }
  systemctl stop 'machinarchy-executor@*.service' || {
    echo "Could not stop running root executor tasks; refusing to remove the root executor." >&2
    exit 1
  }
fi
rm -f -- "${UNIT_DEST}" "/etc/systemd/system/${EXEC_SOCKET}" "/etc/systemd/system/${EXEC_SERVICE}"
rm -rf -- "${EXEC_DIR}"
systemctl daemon-reload
systemctl reset-failed "${SERVICE_NAME}" >/dev/null 2>&1 || true
rm -f -- "${BIN_DEST}"
rm -rf -- "${BACKUP_DIR}"

if ((purge)); then
  rm -rf -- "${CONFIG_DIR}" "${STATE_DIR}" "${EXEC_CONFIG_DIR}" "${EXEC_STATE_DIR}"
  rmdir /etc/machinarchy 2>/dev/null || true # kept while it holds facts.d
  if command -v userdel >/dev/null 2>&1 && getent passwd "${AGENT_USER}" >/dev/null; then
    userdel "${AGENT_USER}"
  fi
  if command -v groupdel >/dev/null 2>&1 && getent group "${AGENT_GROUP}" >/dev/null; then
    groupdel "${AGENT_GROUP}" || true
  fi
  if command -v groupdel >/dev/null 2>&1 && getent group "${EXEC_GROUP}" >/dev/null; then
    groupdel "${EXEC_GROUP}" || true
  fi
  echo "Machinarchy Agent removed, including configuration and persistent state."
else
  echo "Machinarchy Agent service and binaries removed."
  echo "Configuration preserved at ${CONFIG_DIR}; state preserved at ${STATE_DIR}."
  echo "The ${AGENT_USER} account and ${AGENT_GROUP} group were preserved."
fi

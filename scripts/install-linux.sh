#!/bin/bash
set -euo pipefail

cd -- "$(dirname -- "$0")/.."
prefix="${PREFIX:-$HOME/.local}"
app="$prefix/bin/shiori-gtk"

mise exec -- make -C linux

# Stop only the installed GUI, not development builds or the core.
pids=$(pgrep -u "$EUID" -x shiori-gtk || [[ $? -eq 1 ]])
while IFS= read -r pid; do
  [[ -n "$pid" ]] || continue
  [[ "$(readlink -f "/proc/$pid/exe" 2>/dev/null || true)" == "$(readlink -f "$app")" ]] || continue
  if ! kill -TERM "$pid" 2>/dev/null && kill -0 "$pid" 2>/dev/null; then
    printf 'Cannot send the termination signal to shiori (PID %s).\n' "$pid" >&2
    exit 1
  fi
  deadline=$((SECONDS + 10))
  while kill -0 "$pid" 2>/dev/null; do
    if (( SECONDS >= deadline )); then
      printf 'Timed out waiting for shiori (PID %s) to exit.\n' "$pid" >&2
      exit 1
    fi
    sleep 0.1
  done
done <<< "$pids"

# Restart the user daemon only when it was running before the upgrade.
daemon_was_active=0
if systemctl --user is-active --quiet shiori-daemon.service; then
  systemctl --user stop shiori-daemon.service
  daemon_was_active=1
fi
restart_daemon() {
  if (( daemon_was_active )); then
    systemctl --user start shiori-daemon.service
  fi
}
trap restart_daemon EXIT
mise exec -- make -C linux install PREFIX="$prefix"
trap - EXIT
restart_daemon
"$app" >/dev/null 2>&1 &

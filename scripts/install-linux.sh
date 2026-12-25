#!/bin/bash
set -euo pipefail

cd -- "$(dirname -- "$0")/.."
prefix="${PREFIX:-$HOME/.local}"
if [[ "$prefix" != /* || -n "${DESTDIR:-}" ]]; then
  printf 'Use an absolute PREFIX and no DESTDIR. For staged installs, use make -C linux install.\n' >&2
  exit 1
fi
app="$prefix/bin/shiori-gtk"

# Let GTK flush drafts and confirm any active runs through its normal close path.
pids=$(pgrep -u "$EUID" -x shiori-gtk || [[ $? -eq 1 ]])
while IFS= read -r pid; do
  if [[ -n "$pid" && "/proc/$pid/exe" -ef "$app" ]]; then
    printf 'Quit Shiori before updating so it can save your drafts.\n' >&2
    exit 1
  fi
done <<< "$pids"

# Match the running executable before install replaces it.
daemon_pid=$(systemctl --user show -p MainPID --value shiori-daemon.service 2>/dev/null || true)
restart=false
if [[ "$daemon_pid" =~ ^[1-9][0-9]*$ && "/proc/$daemon_pid/exe" -ef "$prefix/bin/shiori" ]]; then
  restart=true
fi

mise exec -- make -C linux install PREFIX="$prefix"
if [[ "$restart" == true ]]; then
  systemctl --user try-restart shiori-daemon.service
fi
"$app" >/dev/null 2>&1 &

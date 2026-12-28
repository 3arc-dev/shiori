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
    if ! gdbus call --session --timeout 5 --dest dev._3arc.shiori \
      --object-path /dev/_3arc/shiori --method org.gtk.Actions.Activate \
      quit-for-update "[<$pid>]" '{}' >/dev/null; then
      printf 'Cannot request a safe exit. Quit Shiori manually and retry.\n' >&2
      exit 1
    fi
    deadline=$((SECONDS + 10))
    while [[ "/proc/$pid/exe" -ef "$app" ]]; do
      if (( SECONDS >= deadline )); then
        printf 'Shiori did not exit. Check for prompts or quit the running instance manually, then retry.\n' >&2
        exit 1
      fi
      sleep 0.1
    done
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

#!/bin/bash
set -euo pipefail

cd -- "$(dirname -- "$0")/.."
install_dir=/Applications
app="$install_dir/shiori.app"

if [[ ! -w "$install_dir" ]]; then
  printf 'Cannot write to %s.\n' "$install_dir" >&2
  exit 1
fi

# Find the installed GUI process, excluding the CLI and the bundled Go core.
pids=$(pgrep -u "$EUID" -if '^/Applications/shiori[.]app/Contents/MacOS/shiori( |$)' || [[ $? -eq 1 ]])
while IFS= read -r pid; do
  [[ -n "$pid" ]] || continue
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

mise exec -- ruby macos/build_app.rb

# If the daemon is running, stop it before replacing the app and restart it afterward.
daemon_domain="gui/$(id -u)"
daemon_service="$daemon_domain/com.u1tnk.shiori.daemon"
daemon_was_loaded=0
if launchctl print "$daemon_service" >/dev/null 2>&1; then
  daemon_was_loaded=1
  launchctl bootout "$daemon_service"
fi

# Stage the new copy before replacing the app. Restore the prior copy if the move fails.
stage=$(mktemp -d "$install_dir/.shiori-install.XXXXXX")
cleanup() {
  if [[ -e "$stage/previous.app" && ! -e "$app" ]]; then
    mv -- "$stage/previous.app" "$app" || return
  fi
  rm -rf -- "$stage"
}
trap cleanup EXIT

ditto macos/build/shiori.app "$stage/shiori.app"
if [[ -e "$app" ]]; then
  mv -- "$app" "$stage/previous.app"
fi
mv -- "$stage/shiori.app" "$install_dir/"
if (( daemon_was_loaded == 1 )); then
  "$app/Contents/Resources/bin/shiori" daemon start
fi
open "$app"

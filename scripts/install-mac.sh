#!/bin/bash
set -euo pipefail

cd -- "$(dirname -- "$0")/.."
source scripts/install-common.sh
install_dir=/Applications
app="$install_dir/shiori.app"

if [[ ! -w "$install_dir" ]]; then
  printf 'Cannot write to %s.\n' "$install_dir" >&2
  exit 1
fi

mise exec -- macos/build_app.sh "$@"

# Stage the new copy before stopping the daemon. Restore the prior copy if the move fails.
stage=$(mktemp -d "$install_dir/.shiori-install.XXXXXX")
cleanup() {
  if [[ -e "$stage/previous.app" && ! -e "$app" ]]; then
    mv -- "$stage/previous.app" "$app" || return
  fi
  rm -rf -- "$stage"
}
trap cleanup EXIT

ditto macos/build/shiori.app "$stage/shiori.app"

# Find the installed GUI process, excluding the CLI and the bundled Go core.
# Darwin excludes ancestors by default, including a GUI hosting this installer.
pgrep_flags=-if
if $frontend_only; then
  pgrep_flags=-aif
fi
pids=$(pgrep -u "$EUID" "$pgrep_flags" '^/Applications/shiori[.]app/Contents/MacOS/shiori( |$)' || [[ $? -eq 1 ]])
while IFS= read -r pid; do
  [[ -n "$pid" ]] || continue
  if $frontend_only; then
    check_frontend_update "$pid"
    osascript -l JavaScript -e "ObjC.import('AppKit'); $.NSRunningApplication.runningApplicationWithProcessIdentifier($pid).terminate" >/dev/null
  elif ! kill -TERM "$pid" 2>/dev/null && kill -0 "$pid" 2>/dev/null; then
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

if $frontend_only; then
  # The live daemon can launch helpers from this path at any time.
  swift -e '
    import Darwin
    if renamex_np(CommandLine.arguments[1], CommandLine.arguments[2], UInt32(RENAME_SWAP)) != 0 {
      perror("Cannot exchange Shiori bundles")
      exit(1)
    }
  ' "$stage/shiori.app" "$app"
  open "$app"
  exit 0
fi

# If a daemon is running, stop it before replacing the app and restart it afterward.
# Also remove LaunchAgents from the previous com.u1tnk.shiori* label so an upgrade
# does not leave two daemons.
daemon_domain="gui/$(id -u)"
daemon_label="dev.3arc.shiori.daemon"
daemon_service="$daemon_domain/$daemon_label"
agents_dir="${HOME:-}/Library/LaunchAgents"
daemon_was_loaded=0
bootout_if_loaded() {
  local service="$1"
  if launchctl print "$service" >/dev/null 2>&1; then
    launchctl bootout "$service"
    daemon_was_loaded=1
  fi
}
bootout_if_loaded "$daemon_service"
if [[ -n "${HOME:-}" && -d "$agents_dir" ]]; then
  shopt -s nullglob
  for plist in "$agents_dir"/com.u1tnk.shiori*.plist; do
    label="$(basename -- "$plist" .plist)"
    bootout_if_loaded "$daemon_domain/$label"
    rm -f -- "$plist"
  done
  shopt -u nullglob
fi

if [[ -e "$app" ]]; then
  mv -- "$app" "$stage/previous.app"
fi
mv -- "$stage/shiori.app" "$install_dir/"
if (( daemon_was_loaded == 1 )); then
  core="$app/Contents/Resources/bin/shiori"
  if [[ -e "$agents_dir/${daemon_label}.plist" ]]; then
    "$core" daemon start
  else
    "$core" daemon install --binary "$core"
  fi
fi
open "$app"

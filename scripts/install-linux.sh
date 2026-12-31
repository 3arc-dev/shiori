#!/bin/bash
set -euo pipefail

cd -- "$(dirname -- "$0")/.."
source scripts/install-common.sh
prefix="${PREFIX:-$HOME/.local}"
if [[ "$prefix" != /* || -n "${DESTDIR:-}" ]]; then
  printf 'Use an absolute PREFIX and no DESTDIR. For staged installs, use make -C linux install.\n' >&2
  exit 1
fi
app="$prefix/bin/shiori-gtk"

if $frontend_only && [[ ! -x "$prefix/bin/shiori" ]]; then
  printf 'Install Shiori first before updating only the GUI.\n' >&2
  exit 1
fi

# Older builds only flush drafts on a normal window close. Never send SIGTERM.
close_legacy_window() {
  local pid=$1 address reply windows= original=${HYPRLAND_INSTANCE_SIGNATURE:-}
  if [[ -z $original && -n ${SWAYSOCK:-} ]]; then
    # A stale Sway socket should not prevent Hyprland discovery.
    if command -v swaymsg >/dev/null && swaymsg -q "[pid=$pid title=^Shiori$] kill"; then
      return 0
    fi
  fi

  command -v jq >/dev/null && command -v hyprctl >/dev/null || return 1
  if [[ -n $original ]]; then
    # hyprctl exits 4 when it cannot connect, e.g. after a compositor restart.
    windows=$(hyprctl -j clients 2>/dev/null) || {
      [[ $? == 4 ]] || return 1
      windows=
    }
  fi
  if [[ -z $windows ]]; then
    [[ -n ${XDG_RUNTIME_DIR:-} ]] || return 1
    local dir candidate
    # Keep lookup and dispatch on the same instance without changing the caller.
    local -x HYPRLAND_INSTANCE_SIGNATURE
    for dir in "$XDG_RUNTIME_DIR"/hypr/*; do
      [[ -d $dir && ${dir##*/} != "$original" ]] || continue
      HYPRLAND_INSTANCE_SIGNATURE=${dir##*/}
      candidate=$(hyprctl -j clients 2>/dev/null) || continue
      jq -e --argjson pid "$pid" 'any(.[]; .pid == $pid)' <<<"$candidate" >/dev/null 2>&1 || continue
      windows=$candidate
      break
    done
    [[ -n $windows ]] || return 1
  fi
  address=$(jq -er --argjson pid "$pid" '
    [.[] | select(.pid == $pid and .mapped)] |
    select(length == 1 and .[0].title == "Shiori") | .[0].address' <<<"$windows") || return 1
  [[ $address =~ ^0x[0-9a-fA-F]+$ ]] || return 1
  # Lua-based Hyprland expects a dispatcher expression. Older versions use Hyprlang.
  if reply=$(hyprctl dispatch "hl.dsp.window.close({window='address:$address'})") && [[ $reply == ok ]]; then
    return 0
  fi
  reply=$(hyprctl dispatch closewindow "address:$address") || return 1
  [[ $reply == ok ]]
}

# Let GTK flush drafts and confirm any active runs through its normal close path.
pids=$(pgrep -u "$EUID" -x shiori-gtk || [[ $? -eq 1 ]])
while IFS= read -r pid; do
  if [[ -n "$pid" && "/proc/$pid/exe" -ef "$app" ]]; then
    if $frontend_only; then
      check_frontend_update "$pid"
    fi
    timeout=10
    if ! error=$(LC_ALL=C gdbus call --session --timeout 5 --dest dev._3arc.shiori \
      --object-path /dev/_3arc/shiori --method org.gtk.Actions.Activate \
      quit-for-update "[<$pid>]" '{}' 2>&1); then
      if [[ $error == *"org.freedesktop.DBus.Error.InvalidArgs: Unknown action "*"quit-for-update"* ]]; then
        if ! close_legacy_window "$pid"; then
          printf 'Older Shiori detected. Close its window manually within 60 seconds to continue.\n' >&2
          timeout=60
        fi
      else
        printf '%s\n' "$error" >&2
        printf 'Cannot request a safe exit. Quit Shiori manually and retry.\n' >&2
        exit 1
      fi
    fi
    deadline=$((SECONDS + timeout))
    while [[ "/proc/$pid/exe" -ef "$app" ]]; do
      if (( SECONDS >= deadline )); then
        printf 'Shiori did not exit. Check for prompts or quit the running instance manually, then retry.\n' >&2
        exit 1
      fi
      sleep 0.1
    done
  fi
done <<< "$pids"

if $frontend_only; then
  mise exec -- make -C linux install PREFIX="$prefix" FRONTEND_ONLY=1
else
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
fi
# A login shell (e.g. over SSH) may not inherit the desktop's display.
if [[ -z ${WAYLAND_DISPLAY:-} && -z ${DISPLAY:-} ]]; then
  if command -v busctl >/dev/null && command -v jq >/dev/null; then
    while IFS= read -r entry; do
      case $entry in
        WAYLAND_DISPLAY=?*|DISPLAY=?*|XAUTHORITY=?*) export "$entry" ;;
      esac
    done < <(busctl --user --json=short get-property org.freedesktop.systemd1 \
      /org/freedesktop/systemd1 org.freedesktop.systemd1.Manager Environment 2>/dev/null |
      jq -r '.data[] | select(test("^(WAYLAND_DISPLAY|DISPLAY|XAUTHORITY)="))')
  else
    printf 'No display specified. Looking up the desktop display requires busctl and jq.\n' >&2
  fi
fi

# Detach from the terminal, but wait for this copy of GTK to map its window.
if IFS= read -r -t 10 ready < <(SHIORI_INSTALL_NOTIFY=1 setsid -f "$app" 3>&1 </dev/null >/dev/null 2>&1); then
  [[ $ready == ready ]] && exit 0
elif (( $? > 128 )); then
  printf 'Shiori was installed but GTK did not map a window within 10 seconds. It may still be starting.\n' >&2
  exit 1
fi
printf 'Shiori was installed but failed to open a window. Run %s from your desktop to check startup errors.\n' "$app" >&2
exit 1

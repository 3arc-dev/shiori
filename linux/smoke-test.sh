#!/usr/bin/env bash
# Drive the actual GTK executable on a private display with a fresh D-Bus
# session, a temporary state root and the same fake provider as the CLI tests.
set -euo pipefail

if [[ $# == 1 ]]; then
    temp=$(mktemp -d)
    trap 'rm -rf "$temp"' EXIT
    (cd .. && go test -c -o "$temp/provider" ./cmd/shiori)
    # Disable GLX to avoid an NVIDIA EGL crash when /dev/dri is unavailable.
    env -i HOME="$temp" PATH="$1:/usr/local/bin:/usr/bin:/bin" LANG=C.UTF-8 \
        SHIORI_STATE_DIR="$temp/state" GDK_BACKEND=x11 GSK_RENDERER=cairo GTK_A11Y=none \
        dbus-run-session -- xvfb-run -a -s '-screen 0 1280x900x24 -extension GLX' bash "$0" --isolated "$temp"
    exit
fi
[[ $# == 2 && "$1" == --isolated && "$HOME" == "$2" && -x "$HOME/provider" ]]
installer="$PWD/../scripts/install-linux.sh"
cd "$HOME"
mkdir work
cd work
cat > "$HOME/agent" <<'EOF'
#!/bin/sh
SHIORI_TEST_PROVIDER=1 exec "$HOME/provider" "$@"
EOF
chmod 700 "$HOME/agent"
for kind in CODEX CLAUDE PI AGY GROK QUOTA; do
    export "SHIORI_${kind}_BIN=$HOME/agent"
done
export SHIORI_TEST_TRACE="$HOME/trace"
trap 'if [[ -n "${app:-}" ]]; then kill "$app" 2>/dev/null || :; fi; cat "$HOME/gtk.log" >&2' EXIT

wait_for() {
    for ((i=0; i<80; i++)); do
        if "$@"; then return 0; fi
        sleep .1
    done
    echo "Timed out waiting for $*" >&2
    return 1
}
window_ready() {
    wid=$(xdotool search --onlyvisible --name '^Shiori$') && [[ "$wid" =~ ^[0-9]+$ ]]
}
key() {
    xdotool key --clearmodifiers "$@"
}
has_input() {
    printf 'no selection' | xclip -selection clipboard -i
    key ctrl+a ctrl+c
    [[ "$(timeout 1 xclip -selection clipboard -o 2>/dev/null)" == "$1" ]]
}
check_state() {
    shiori show "$1" --json | python3 -c '
import json, sys
s = json.load(sys.stdin)
draft = (s.get("draft") or {}).get("prompt", "")
sys.exit(not (s["status"] == sys.argv[1] and len(s["turns"]) == int(sys.argv[2]) and draft == sys.argv[3]))
' "$2" "$3" "$4"
}
launch() {
    shiori-gtk "$1" >>"$HOME/gtk.log" 2>&1 &
    app=$!
    wait_for window_ready
    xdotool windowfocus --sync "$wid"
}
quit() {
    key ctrl+q
    timeout 10 tail --pid="$app" -f /dev/null
    wait "$app"
    app=
}

link=$(shiori draft --provider agy --cwd "$PWD" 'first prompt')
id=${link##*/}
launch "$link"
wait_for has_input 'first prompt'
check_state "$id" draft 0 'first prompt'
# Focus moves must not edit the prompt or activate a row while browsing.
key Escape Escape k j Left Left Right j Right h shift+h shift+l g g shift+g slash Escape i
wait_for has_input 'first prompt'
key shift+Tab shift+Tab Tab i
wait_for has_input 'first prompt'
key Escape Escape l slash
xdotool type 'smnNbfuu'
wait_for has_input 'smnNbfuu'
key Escape j k g g shift+g i
wait_for has_input 'first prompt'
key Tab shift+Tab
wait_for has_input 'first prompt'
key Escape i
wait_for has_input 'first prompt'
# Copy the focused row, then cancel an unpinned archive from messages.
key Escape Escape y
copied_ref() {
    [[ "$(timeout 1 xclip -selection clipboard -o 2>/dev/null)" == "#:${id:0:2}" ]]
}
wait_for copied_ref
key Right x
wait_for xdotool search --onlyvisible --name '^Archive session[?]$'
modal=$(xdotool search --onlyvisible --name '^Archive session[?]$')
xdotool windowfocus --sync "$modal"
key Escape
xdotool windowfocus --sync "$wid"
key ctrl+f
xdotool type "$id"
key Return
wait_for has_input 'first prompt'
key Return
wait_for check_state "$id" idle 1 ''
key ctrl+r
xdotool type 'second prompt'
wait_for check_state "$id" idle 1 'second prompt'
key Return
wait_for check_state "$id" idle 2 ''
[[ $(awk '$1=="session/prompt" {n++} END {print n+0}' "$SHIORI_TEST_TRACE") == 2 ]]

# Recalling a prompt must not turn a read into a persisted draft.
key ctrl+r
sleep .3
# A fast double Escape reaches the list even when rewind is available.
key Escape Escape
if xdotool search --onlyvisible --name '^Rewind to a prompt$'; then
    echo "Double Escape opened rewind" >&2
    exit 1
fi
key l shift+r
wait_for xdotool search --onlyvisible --name '^Rewind to a prompt$'
modal=$(xdotool search --onlyvisible --name '^Rewind to a prompt$')
xdotool windowfocus --sync "$modal"
key Escape
xdotool windowfocus --sync "$wid"
key i Up
wait_for has_input 'second prompt'
sleep .6
check_state "$id" idle 2 ''
key End Down
other=$(shiori draft --provider agy --cwd "$PWD" 'other session')
timeout 5 shiori-gtk "shiori://session/${other##*/}"
wait_for window_ready
wait_for has_input 'other session'
# Stop at the build step. Never install or restart a service in the test.
gtk_path=$(command -v shiori-gtk)
export PREFIX="${gtk_path%/bin/shiori-gtk}"
mise() { return 42; }
systemctl() { return 1; }
export -f mise systemctl
check_update() {
    local status=0
    bash "$installer" "${@:2}" || status=$?
    [[ "$status" == "$1" ]]
}
# A standalone core belongs to this GUI. Never ask it to quit for a frontend update.
check_update 2 --unknown
check_update 1 --frontend-only
kill -0 "$app"
# A failed request and an ignored request must both leave the app running.
gdbus() { return 1; }
export -f gdbus
check_update 1
unset -f gdbus
# The wrong PID must not close the app. A modal must survive a real request.
gdbus call --session --timeout 5 --dest dev._3arc.shiori \
    --object-path /dev/_3arc/shiori --method org.gtk.Actions.Activate \
    quit-for-update "[<$$>]" '{}' >/dev/null
key ctrl+shift+r
wait_for xdotool search --onlyvisible --name '^Rename session$'
check_update 1
modal=$(xdotool search --onlyvisible --name '^Rename session$')
xdotool windowfocus --sync "$modal"
key Escape
xdotool windowfocus --sync "$wid"
wait_for has_input 'other session'
xdotool type 'saved on close'
check_update 42
timeout 10 tail --pid="$app" -f /dev/null
wait "$app"
app=
check_state "${other##*/}" draft 0 'saved on close'
# With GTK closed, select the GUI build and leave service management alone.
(
    mise() { [[ "$*" == *" FRONTEND_ONLY=1" ]] && return 42 || return 1; }
    systemctl() { touch "$HOME/systemctl-called"; }
    export -f mise systemctl
    check_update 42 --frontend-only
    [[ ! -e "$HOME/systemctl-called" ]]
)
launch "$other"
wait_for has_input 'saved on close'

# Simulate an older action set and route the compositor close to GTK.
gdbus() {
    echo "GDBus.Error:org.freedesktop.DBus.Error.InvalidArgs: Unknown action 'quit-for-update'" >&2
    return 1
}
swaymsg() {
    [[ $compositor == sway && $# == 2 && $1 == -q && $2 == "[pid=$legacy_pid title=^Shiori$] kill" ]] || return 1
    xdotool key --clearmodifiers ctrl+q
}
# Lua-based Hyprland and older Hyprlang releases use different dispatchers.
hyprctl() {
    [[ $compositor != sway ]] || return 1
    if [[ $compositor == missing* && ( -z ${HYPRLAND_INSTANCE_SIGNATURE:-} || $HYPRLAND_INSTANCE_SIGNATURE == fixture ) ]]; then
        touch "$HOME/unexpected-probe"
        return 1
    fi
    if [[ $compositor == stale || $compositor == missing* ]]; then
        if [[ $1 == dispatch && ( $HYPRLAND_INSTANCE_SIGNATURE != running || -e $HOME/no-dispatch ) ]]; then
            touch "$HOME/unexpected-dispatch"
            return 1
        fi
        case $HYPRLAND_INSTANCE_SIGNATURE in
            fixture|dead)
                echo "Unreachable $HYPRLAND_INSTANCE_SIGNATURE" >&2
                return 4 ;;
            other)
                [[ $# == 2 && $1 == -j && $2 == clients ]] || return 1
                echo '[{"pid":0,"mapped":true,"title":"Shiori","address":"0xdef"}]'
                return ;;
            running) ;;
            *) return 1 ;;
        esac
    fi
    if [[ $# == 2 && $1 == -j && $2 == clients ]]; then
        printf '[{"pid":0,"mapped":true},{"pid":%s,"mapped":false},%s]\n' "$legacy_pid" "$clients"
        return
    fi
    if [[ $compositor == unsafe ]]; then
        touch "$HOME/unexpected-dispatch"
        return 1
    fi
    [[ $compositor != rejected ]] || return 1
    [[ $1 == dispatch ]] || return 1
    if [[ $# == 2 && $2 == "hl.dsp.window.close({window='address:0xabc'})" ]]; then
        if [[ $compositor == hyprlang ]]; then
            touch "$HOME/lua-rejected"
            echo 'Invalid dispatcher'
            return
        fi
    elif [[ $compositor != hyprlang || $# != 3 || $2 != closewindow || $3 != address:0xabc || ! -f $HOME/lua-rejected ]]; then
        return 1
    fi
    xdotool key --clearmodifiers ctrl+q
    echo ok
}
export -f gdbus swaymsg hyprctl
export legacy_pid compositor clients
# Stop at the first manual wait, without sleeping for 60 seconds.
(
    export HYPRLAND_INSTANCE_SIGNATURE=fixture
    sleep() { exit 43; }
    export -f sleep
    legacy_pid="$app"
    window='{"pid":'"$legacy_pid"',"title":"Shiori","mapped":true,"address":"0xabc"}'
    compositor=unsafe
    for clients in "$window,$window" "${window/Shiori/Dialog}" "${window/0xabc/invalid}"; do
        check_update 43
        [[ ! -e "$HOME/unexpected-dispatch" ]]
    done
    compositor=rejected
    clients="$window"
    check_update 43 2>"$HOME/rejected"
    grep -q 'Close its window manually' "$HOME/rejected"
    compositor=stale
    touch "$HOME/no-dispatch"
    unset XDG_RUNTIME_DIR
    check_update 43
    export XDG_RUNTIME_DIR="$HOME/no-match-runtime"
    mkdir -p "$XDG_RUNTIME_DIR/hypr/other"
    check_update 43 2>"$HOME/no-match"
    grep -q 'Close its window manually' "$HOME/no-match"
    mkdir "$XDG_RUNTIME_DIR/hypr/running"
    clients="$window,$window"
    check_update 43
    [[ ! -e "$HOME/unexpected-dispatch" ]]
    rm "$HOME/no-dispatch"
)
for compositor in sway lua hyprlang stale missing missing-sway; do
    legacy_pid="$app"
    clients='{"pid":'"$legacy_pid"',"title":"Shiori","mapped":true,"address":"0xabc"}'
    unset SWAYSOCK HYPRLAND_INSTANCE_SIGNATURE
    case $compositor in
        sway|missing-sway) export SWAYSOCK=fixture ;;
        lua|hyprlang|stale) export HYPRLAND_INSTANCE_SIGNATURE=fixture ;;
    esac
    key ctrl+a
    xdotool type "$compositor draft"
    if [[ $compositor == stale || $compositor == missing* ]]; then
        mkdir -p "$HOME/runtime/hypr"/{dead,other,running}
        XDG_RUNTIME_DIR="$HOME/runtime" check_update 42 2>"$HOME/probes"
        [[ ! -s "$HOME/probes" && ! -e "$HOME/unexpected-dispatch" && ! -e "$HOME/unexpected-probe" ]]
    else
        check_update 42
    fi
    wait "$app"
    app=
    unset SWAYSOCK HYPRLAND_INSTANCE_SIGNATURE
    launch "$other"
    wait_for has_input "$compositor draft"
done
unset -f gdbus swaymsg hyprctl
unset legacy_pid compositor clients

# Exercise GdkPixbuf on a real display. The core only accepts JPEGs up to
# 2048 pixels per side and 160 KiB. Paste an oversized PNG into the draft.
python3 - <<'PY' | xclip -selection clipboard -t image/png -i
import struct, sys, zlib
def chunk(name, data):
    return struct.pack(">I", len(data)) + name + data + struct.pack(">I", zlib.crc32(name + data))
head = struct.pack(">IIBBBBB", 3000, 600, 8, 2, 0, 0, 0)
rows = (b"\0" + b"\x20\x60\xa0" * 3000) * 600
sys.stdout.buffer.write(b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", head) +
                        chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))
PY
key End ctrl+v
image_saved() {
    shiori show "${other##*/}" --json | python3 -c '
import base64, json, sys
files = json.load(sys.stdin)["draft"].get("attachments", [])
if len(files) != 1:
    sys.exit(1)
data = base64.b64decode(files[0]["image"])
sys.exit(not (data.startswith(b"\xff\xd8") and len(data) <= 160 * 1024))
'
}
wait_for image_saved
# Release the temporary X clipboard owner before shutting down the display.
key ctrl+a ctrl+c
quit
check_state "$id" idle 2 ''

# Reopening limits the first read to six turns. Up must fetch the older
# history and keep it a preview, including when we leave for a new draft.
for n in {3..8}; do
    shiori run --session "$id" "prompt $n" >/dev/null
done
launch "$link"
recall_first() {
    # Open search again from search itself so Escape targets the prompt
    # regardless of startup focus. End clears the selection left by has_input.
    key ctrl+f ctrl+f Escape End Up
    has_input 'first prompt'
}
wait_for recall_first
key ctrl+n
type_in_new_session() {
    key ctrl+a
    xdotool type 'new draft'
    has_input 'new draft'
}
wait_for type_in_new_session
# The editor decorates Markdown without changing the source. A single undo
# should remove the generated marker and line break together.
key ctrl+a
xdotool type '9. **check**'
key shift+Return
wait_for has_input $'9. **check**\n10. '
key ctrl+End ctrl+z
wait_for has_input '9. **check**'
key ctrl+End shift+Return shift+Return
xdotool type 'done'
wait_for has_input $'9. **check**\ndone'
# Return commits the input method's character before it can trigger Send.
key ctrl+End ctrl+shift+u 3 0 4 2 Return
wait_for has_input $'9. **check**\ndoneあ'
quit
check_state "$id" idle 8 ''

# Use the built binaries in place. Simulate installing from a login shell.
launch "$link"
mise() { return 0; }
busctl() {
    [[ "$*" == "--user --json=short get-property org.freedesktop.systemd1 /org/freedesktop/systemd1 org.freedesktop.systemd1.Manager Environment" ]] || return 1
    printf '{"type":"as","data":["DISPLAY=%s","XAUTHORITY="]}\n' "$desktop_display"
}
export -f mise busctl
export desktop_display="$DISPLAY"
DISPLAY= check_update 0
wait "$app"
app=
wait_for window_ready
app=$(xdotool getwindowpid "$wid")
[[ /proc/$app/exe -ef "$gtk_path" ]]
# A failed launch must fail the installer even after a successful build.
DISPLAY=invalid check_update 1
if window_ready; then exit 1; fi
app=
desktop_display= DISPLAY= check_update 1
echo 'GTK smoke test passed.'

#!/bin/bash
set -euo pipefail

cd "$(dirname "$0")/../.."
port=14318
if [[ $# == 2 && $1 == --port ]]; then
    port=$2
elif [[ $# != 0 ]]; then
    echo "Usage: $0 [--port PORT]" >&2
    exit 2
fi

tmp=$(mktemp -d)
pid=
stop_server() {
    kill "$pid"
    wait "$pid"
    pid=
}
cleanup() {
    if [[ -n $pid ]]; then
        stop_server || true
    fi
    rm -rf "$tmp"
}
trap cleanup EXIT

go build -o "$tmp/tlsprobe" ./scripts/phase0/tlsprobe
swiftc -swift-version 6 -o "$tmp/client" scripts/phase0/{verify_pin,client/main}.swift
mkfifo "$tmp/startup"
start_server() {
    "$tmp/tlsprobe" --mode "$1" --port "$port" --dir "$tmp/$1" >"$tmp/startup" 2>"$tmp/log" &
    pid=$!
    if ! IFS= read -r info <"$tmp/startup"; then
        cat "$tmp/log" >&2
        exit 1
    fi
}

start_server serve
url=$(plutil -extract url raw - <<<"$info")
pin=$(plutil -extract caSpkiPin raw - <<<"$info")
"$tmp/client" --url "$url/health" --pin "$pin" --expect ok
"$tmp/client" --url "$url/redirect" --pin "$pin" --expect reject-redirect
stop_server

start_server impostor
[[ $(plutil -extract url raw - <<<"$info") == "$url" ]]
"$tmp/client" --url "$url/health" --pin "$pin" --expect reject-tls
stop_server
cat "$tmp/log" >&2
grep -qx 'PHASE0_HITS=0' "$tmp/log"

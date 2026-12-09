#!/bin/bash
set -euo pipefail

cd -- "$(dirname -- "$0")/.."
install_dir=/Applications
app="$install_dir/shiori.app"

if [[ ! -w "$install_dir" ]]; then
  printf '%s に書き込めません。\n' "$install_dir" >&2
  exit 1
fi

# 同名の CLI や同梱の Go コアを除外し、インストール済みの GUI だけを探す。
pids=$(pgrep -u "$EUID" -if '^/Applications/shiori[.]app/Contents/MacOS/shiori( |$)' || [[ $? -eq 1 ]])
while IFS= read -r pid; do
  [[ -n "$pid" ]] || continue
  if ! kill -TERM "$pid" 2>/dev/null && kill -0 "$pid" 2>/dev/null; then
    printf 'shiori (PID %s) に終了シグナルを送れません。\n' "$pid" >&2
    exit 1
  fi
  deadline=$((SECONDS + 10))
  while kill -0 "$pid" 2>/dev/null; do
    if (( SECONDS >= deadline )); then
      printf 'shiori (PID %s) の終了を待機中にタイムアウトしました。\n' "$pid" >&2
      exit 1
    fi
    sleep 0.1
  done
done <<< "$pids"

mise exec -- ruby macos/build_app.rb

# 常駐デーモンが稼働中なら入れ替え前に止め、入れ替え後に再起動してバージョン不整合を防ぐ。
daemon_domain="gui/$(id -u)"
daemon_service="$daemon_domain/com.u1tnk.shiori.daemon"
daemon_was_loaded=0
if launchctl print "$daemon_service" >/dev/null 2>&1; then
  daemon_was_loaded=1
  launchctl bootout "$daemon_service"
fi

# コピーを終えてから入れ替え、移動に失敗した場合は直前のアプリを戻す。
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

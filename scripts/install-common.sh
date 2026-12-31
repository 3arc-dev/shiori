# Shared by the two source installers after changing to the repository root.
frontend_only=false
if (( $# == 1 )) && [[ $1 == --frontend-only ]]; then
  frontend_only=true
elif (( $# )); then
  printf 'Usage: %s [--frontend-only]\n' "$0" >&2
  exit 2
fi

# Both desktop clients launch a private core as a direct child in standalone mode.
check_frontend_update() {
  local pid=$1
  # -a includes ancestors on Darwin and only changes output on Linux.
  if pgrep -a -P "$pid" -f ' _serve-ui( |$)' >/dev/null; then
    printf 'Shiori is running standalone. Finish its runs and quit it before updating the GUI.\n' >&2
    exit 1
  else
    [[ $? == 1 ]] || exit 1
  fi
}

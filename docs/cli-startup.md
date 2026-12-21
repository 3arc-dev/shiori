# Design note: CLI reads through the local daemon

Each new list or show process opens the store and replays history during
maintenance. The daemon already keeps a process-local history cache. Reuse
it when available. A second persistent index would require invalidation
across writers and recovery from stale or corrupt data.

After argument validation and before opening the store, try DialUI at the
selected state root with a bounded request deadline. Use the existing private
same-user socket only. Never start a service. Use threads.list for summaries
and threads.get for one complete session. Keep --project on the local path
if it needs a separate project snapshot. Share CLI filtering and formatting,
including archive visibility, last turn status, tool log suppression and
handoff notices. Preserve the CLI JSON schema. Use the local path for running
sessions if live events would change show output.

Fall back to the original store read on an unavailable or incompatible
daemon, timeout, or failed RPC, before writing any output. Preserve turn-ID
diagnostics. Cancellation and output errors must not cause a second read.
Wait and write commands keep their existing lifecycle. Successful daemon
reads rely on daemon maintenance and do not trigger per-command recovery,
auto-archive or sweep. Time-based cleanup may therefore appear later.

No history, lock, cache format or protocol changes are planned. Test output
parity on fixed state, unavailable daemon and daemon restart. Compare fresh
CLI processes on the same Mac snapshot with a warm daemon. Measure the
standalone path separately. No dependency on PRs #96 through #99.

## Operational limits

The connection and request share a one-second deadline. A slow daemon can
add that wait before local replay. Running sessions remain visible in list.
Orphaned runs may still appear active until recovery runs, and daemon-side
history diagnostics do not appear on CLI stderr. Use matching CLI and daemon
versions because an older server may omit optional fields without an error.

## Mac comparison

The [baseline profile](cli-startup-baseline.md) isolates replay costs.
For the paired comparison, repeat its sampling procedure on a fresh copy
with 28,520 history files (273,597,786 bytes) and 231 visible sessions.
Use the same warm foreground daemon for both builds. Times are medians
in milliseconds over five fresh processes after one warmup.

| Command | be0eb8b | Updated | Updated, daemon stopped |
| --- | ---: | ---: | ---: |
| list | 1934.31 | 343.87 | 1825.04 |
| list --json | 1944.21 | 365.34 | 1845.98 |
| show SMALL --json | 1897.90 | 9.46 | 1817.21 |
| show LARGE --json | 1931.97 | 177.51 | 1792.75 |

All four stdout streams matched byte for byte, including after restarting
and stopping the test daemon. SSH latency and concurrent writes were outside
this comparison.

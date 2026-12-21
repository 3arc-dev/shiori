# CLI startup baseline on macOS, 2026-12-21

At origin/main be0eb8b (Go 1.27.5, darwin/arm64), every measured process
replayed all 28,463 history files (273,304,093 bytes). JSON decoding took
the most time, followed by file reads. Enumeration took about 14 ms.

| Command | Stock median ms (range) | stdout bytes | Enumerate ms | Read ms | UTF-8 ms | Decode ms | Full replay ms |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| list | 1783 (1749–1864) | 32,411 | 14.0 | 611 | 22.2 | 935 | 1741 |
| list --json | 1803 (1789–1870) | 117,756 | 14.1 | 586 | 21.9 | 932 | 1712 |
| show SMALL --json | 1759 (1721–1803) | 3,470 | 13.7 | 572 | 21.6 | 936 | 1711 |
| show LARGE --json | 1751 (1737–1969) | 1,012,600 | 14.1 | 587 | 21.8 | 937 | 1724 |

## Reproduction

1. Export the revision with git archive into a private temporary directory.
   Build with go build -o ../base ./cmd/shiori. Clone history, local/machine.json,
   local/projects.json if present and local/threads with cp -cR into a private
   temporary state root. Reject symlinks. Set SHIORI_STATE_DIR to this copy
   for every command. Omit live runs, config and sockets. Delete the copy
   on exit. The snapshot was non-atomic and excludes live lock contention.
2. Capture list --json in memory. Of 227 rows, 224 were writable with a
   completed last turn and history. Sum history/*/*.json lengths by threadId.
   Sort eligible rows by those sums and use full IDs at zero-based floor(N/10)
   and N-1 (36,419 and 16,863,603 bytes). Keep IDs and payloads private.
3. Run the table in order once to warm caches, then five times serially.
   Time Python subprocess.run with capture_output=True using perf_counter
   through exit and pipe drain. Check success and count bytes after timing.
4. Repeat on the same copy with a separately instrumented build. In
   internal/state/history.go time loadHistory from entry to return. Sum
   root ReadDir and each machine's ReadDir through sequence sorting. Inline
   readJSON in applySeqFile and accumulate time.Since separately around
   readFile, utf8.Valid and decodeJSON with strict=true. Emit only totals
   and record count once per replay. Full replay includes record application
   and instrumentation. Columns are independent medians. Instrumented process
   medians were 1857, 1862, 1807 and 1811 ms in table order.
5. Check daemon use separately on a fresh copy. Bind a same-user Unix
   listener at local/run/ui.sock (directory 0700, socket 0600). Check the
   nonblocking accept queue after each stock command. All four succeeded
   with zero connections. The view path calls open, reconcile and store.Read
   directly (internal/cli/view.go and internal/cli/cli.go). No live daemon
   was contacted or restarted for this check.

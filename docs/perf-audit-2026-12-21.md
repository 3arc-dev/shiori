# Session performance audit, 2026-12-21

All measurements ran locally on an arm64 Mac running macOS 27.2.1. No SSH timing is included. The source baseline is be0eb8b, including #95. Live sessions continued to change during the audit. The synthetic workload fixes the original count at 681 sessions, 463 archived.

## Decisions and controlled comparisons

Ranked by measured impact on the desktop path. Each row compares the same input within one experiment. These independent changes are on separate branches. The savings cannot be added or subtracted from live timings.

| Priority and operation | Before | After | Reduction |
|---|---:|---:|---:|
| 1. List handler, 691 sessions | 373 ms | 238 ms | 36% |
| 2. Detail handler just after a history update | 39.43 ms | 27.63 ms | 30% |
| 2. Detail handler with settled cache | 19.54 ms | 17.60 ms | 10% |
| 3. Route a synthetic 5.84 MB reply | 8.91 ms | 3.75 ms | 58% |
| 3. Route a synthetic 2.37 KB reply | 6.17 µs | 3.04 µs | 51% |

1. Run the Go threads.list handler directly on an isolated copy as described below, with registered projects and no live runs. Discard two warmups and take the median of seven calls. Listing state took about 40 ms and matching projects about 270 ms in profiling. Of 41 Git invocations, 28 targeted directories that no longer existed. Preserve exact registered path matches, then skip Git for missing directories. The serialized response matched byte for byte, including all 463 archived sessions.
2. Run the Go threads.get handler for six recent turns on 681 synthetic sessions with 30,000 history files. Compare three runs per condition. Resolve the reference and fetch details in one store read to avoid repeating cache validation. Allocation per call after an update dropped from 7.79 to 4.19 MB. This measures allocated bytes, not resident memory. Keep pending events for active sessions and leave lock ordering intact.
3. With swiftc -O, route identical synthetic frames by top-level ID, five warmups then 15 timed iterations. Decode only the ID and forward the original bytes. The live expanded reply below has a different JSON structure. No app layout or rendering behavior changed.

The standalone CLI remains expensive. A separate 28,242-file copy spent about 1.2 s decoding JSON and 0.9–1.0 s reading and validating UTF-8 during initial replay. Investigate this separately from resident UI requests. No change to CLI maintenance, history storage, archive visibility or lock policy was made. Measure remaining project lookups and actual overlapping requests before changing polling. The six-turn limit already applies on ordinary large-session selection. A single sidebar grouping took under 1 ms. Rendering, scroll performance, end-to-end clicks, installed after timings and long-lived RSS changes remain unverified.

## macOS session switching · 2026-12-21

Normal selection spent most of its time waiting for a complete reply. Small and large medians were 29.74 and 32.73 ms, then 39.56 and 40.85 ms on repeat. Expanded history changes the cost profile. For the large session, routing the frame and decoding its two envelopes took about 38 ms combined.

### Live local measurements

Each cell gives median [min–max] in milliseconds over nine measured visits per session per run. Size is response JSON bytes excluding the four-byte header. Runs A and C used normal selection. B simulated revisiting an expanded large session. The small control stayed unexpanded.

|Run / returned of finished turns|Bytes|Start to full frame|Route JSON|Header decode|ThreadItem decode|Total|
|---|---:|---:|---:|---:|---:|---:|
|A small 1/1|50,847|29.039 [28.215–54.201]|0.210 [0.197–0.220]|0.059 [0.055–0.067]|0.430 [0.412–0.486]|29.744 [28.933–54.991]|
|A large 6/41|275,859|30.263 [28.674–145.668]|0.611 [0.594–0.703]|0.157 [0.145–0.166]|1.748 [1.665–1.947]|32.732 [31.310–148.320]|
|B small 1/1|50,847|8.644 [8.496–12.938]|0.206 [0.194–0.228]|0.056 [0.054–0.062]|0.425 [0.405–0.441]|9.337 [9.176–13.683]|
|B large 41/41|5,842,016|26.524 [22.478–30.579]|13.073 [12.948–13.393]|2.419 [2.338–2.720]|22.118 [21.734–22.434]|64.631 [59.725–68.019]|
|C small 1/1|50,847|38.803 [34.421–55.241]|0.219 [0.207–0.317]|0.060 [0.060–0.067]|0.465 [0.442–0.708]|39.558 [35.252–56.040]|
|C large 6/41|275,859|37.846 [35.353–67.339]|0.648 [0.621–0.692]|0.157 [0.154–0.222]|1.837 [1.811–2.129]|40.852 [38.016–69.997]|

Start to full frame includes request construction, scheduling, daemon work and socket transfer. Routing includes the actor hop and Foundation JSONSerialization through ID extraction. Total also includes continuation resumption (median 0.020–0.026 ms across rows). Medians are independent. In A, the large session took up to 145.668 ms just to receive the frame. The same-size control varied substantially across runs, so compare within runs and avoid attributing cross-run total differences to history alone. Two examples cannot characterize the whole population.

### Path and scope

Source at origin/main be0eb8b. The running daemon was left in place and its build was not verified.

- macos/Sources/ShioriApp/ContentView.swift:1162 calls selectThread. AppStore.swift:1128–1215 waits for sending and pending saves, guards selection generation, fetches detail, assigns selectedThread and syncs the editor. Lines 222, 1190–1191 and 2991 select six recent turns only above six finished turns while history remains collapsed.
- macos/Sources/ShioriShared/APIClient.swift:263–274,797–815 sends threads.get and validates the envelope before typed decoding. ShioriCore/Shared.swift:5 and SocketTransport.swift:42–81 read a length-prefixed frame and materialize the whole JSON object to route by ID.
- internal/cli/serve.go:609–662 resolves the ID in one read and calls UI.ReadThread (internal/app/ui.go:1096) in another. The handler slices turns after fetching detail. internal/state/store.go:976–996 starts from in-memory history and applies links and short IDs. Both ResolveThreadID and ShortIDs enumerate active IDs including a directory read and sort (internal/state/shortid.go:13–60).
- Timings cover an isolated persistent UI RPC connection through typed detail availability. They exclude draft saves, UI state publication, editor sync, rendering and competing calls on the app’s own connection. No GUI actions, writes to the daemon, restarts or remote access.

To repeat, use an optimized Swift client on a persistent local UI socket. Alternate full IDs after warmup, nine visits each. Request six recent finished turns for the collapsed large session and omit the limit for expanded history. Time from request creation to frame receipt, routing by ID, envelope validation and typed result decoding with a monotonic clock.

## Installed CLI latency and live daemon RSS — macOS, 2026-12-21

Fresh CLI processes took about 1.8–1.95 s at the median. A roughly 40× increase in show output did not produce a measurable slowdown in these five samples. The common history replay path is the first place to profile. These timings do not isolate its CPU share.

| Installed command | Median ms | Min–max ms | Warmup stdout bytes |
|---|---:|---:|---:|
| list | 1824 | 1802–2277 | 31,933 |
| list --json | 1945 | 1853–2149 | 117,181 |
| show SMALL --json | 1943 | 1846–2499 | 2,213 |
| show LARGE --json | 1923 | 1882–2196 | 87,970 |

The measured copy had 28,166 history JSON files totaling 271,830,932 bytes across all sessions. The default list returned 222 sessions, including 215 eligible local, writable sessions with a completed last turn and history. SMALL had 3 records / 34,095 history bytes and returned 1 turn / 9 events. LARGE had 280 records / 3,493,210 history bytes and returned 5 turns / 598 events. History bytes include records omitted from default JSON.

Live LaunchAgent daemon RSS was **656,464 KiB median (641.1 MiB), 656,384–663,616 KiB**. This measures the running service under concurrent use, independently of CLI memory. Resolve the pid field from launchctl print gui/$(id -u)/dev.3arc.shiori.daemon, then sample ps -p "$pid" -o rss= once per second. Discard the first reading and summarize the next five.

### Reproduction and limits

1. Use the installed shiori on PATH, resolving to /Applications/shiori.app/Contents/Resources/bin/shiori. One preliminary live list --json returned 223 rows (166,532 bytes). It was excluded from timing. The local CLI can perform maintenance on open. No daemon control commands were run.
2. Use a private temporary directory under /private/tmp. Clone history, local/machine.json, local/projects.json if present, and local/threads from the local state root with cp -cR, preserving relative paths. Set SHIORI_STATE_DIR to the copy for every invocation. Omit runs, configuration, sockets and other runtime files. Remove the copy on exit. This isolates repeated maintenance and excludes live lock contention and some runtime metadata. The copy is taken while other sessions run and is not atomic.
3. Capture list --json in memory. Sum history/*/*.json file lengths grouped by threadId. Filter as above, sort ascending by history bytes and take zero-based index floor(N/10) and the last entry. Use full IDs internally. Never print payloads or identifiers.
4. Run the four table rows in order once for warmup, then repeat that sequence five times serially. Use Python subprocess.run with capture_output=True, measuring time.perf_counter immediately around each process through exit and pipe draining. Check exit status and count stdout bytes outside the timer. OS caches may stay warm, while each process starts with a fresh Go store. Concurrent workloads can affect the range.

### Source evidence at origin/main be0eb8b

- internal/cli/view.go:82–127 and internal/cli/cli.go:342–376 open the store and reconcile orphans, recovery, auto-archive and sweep in the local command path before reading. The installed build was not independently matched to this revision.
- internal/state/store.go:342–366,527–549 preload an empty process cache before locking and capture a snapshot. internal/state/history.go:131–153,248 traverses machine histories and decodes individual JSON records. Both commands incur this shared work even when selecting one full ID.
- internal/cli/view.go:230–260 and internal/state/store.go:1102–1125 enumerate active IDs and assemble sessions before archive filtering. For show, store.go:976–988 also resolves links and short IDs. view.go:127–138 filters events after loading the session. Smaller output saves encoding and transfer work but leaves the initial replay intact.

## Local daemon startup audit

Shiori be0eb8b, macOS 27.2.1 arm64, Go 1.27.5. Five fresh processes per row after one discarded launch per build and dataset. Figures are medians [min–max]. OS file caches were warm. Other local work was concurrent.

| Sessions / archived | Connect ms | First list ms after connect | Total ms | RSS at reply MiB | Peak RSS MiB |
|---|---:|---:|---:|---:|---:|
| 0 / 0 | 9.01 [8.76–9.70] | 0.25 [0.25–0.26] | 9.28 [9.01–9.95] | 20.05 [19.86–20.27] | 20.11 [19.94–20.34] |
| 218 / 0 | 29.17 [26.81–30.05] | 6.47 [5.50–9.32] | 35.64 [32.30–39.37] | 23.64 [23.38–23.69] | 23.69 [23.42–23.73] |
| 681 / 463 | 75.19 [70.75–79.96] | 18.29 [17.06–19.29] | 94.48 [89.04–97.03] | 27.89 [27.47–28.19] | 27.94 [27.52–28.23] |

The unmodified build runs directly as a foreground daemon. The monotonic timer starts before process creation and ends on receipt of the complete framed v1 threads.list response over local/run/ui.sock. Connect retries sleep 1 ms. Client JSON decoding, launchd scheduling and GUI rendering are outside the measurement. Each reply is checked for total count, archive count and one finished turn per session. Darwin proc_pidinfo(PROC_PIDTASKINFO) samples resident bytes immediately after receipt. wait4 reports the lifetime maximum through SIGTERM shutdown. Medians are computed independently.

### Attribution

A separate Go build overlay times consecutive sections of commandLine.reconcile (internal/cli/cli.go) before ListenUI (internal/cli/serve.go). Five samples per row, in ms.

| Sessions | ReapOrphans through entry into Update callback | Recover | AutoArchive | Sweep |
|---|---:|---:|---:|---:|
| 0 | 0.14 [0.14–0.15] | 0.01 [0.01–0.01] | 0.00 [0.00–0.01] | 0.00 [0.00–0.00] |
| 218 | 10.31 [10.21–10.73] | 0.05 [0.04–0.05] | 5.17 [5.01–5.19] | 4.88 [4.80–4.99] |
| 681 | 44.37 [38.70–49.36] | 0.06 [0.05–0.07] | 14.75 [14.50–18.08] | 14.30 [13.84–14.73] |

At 681 sessions, transaction setup and the two list passes dominate reconciliation. The instrumented total was 103.54 [94.40–110.51] ms. Its timings should not be subtracted from the independent baseline.

The first interval includes the first transaction's history replay, snapshot and lock checks (internal/state/store.go, transaction and preloadCache). It does not isolate replay alone. No orphan children or unfinished runs were seeded. AutoArchive and Sweep each call tx.List(nil) before filtering. List visits IDs and loads local state via get. The UI then calls List again to build summaries including archived sessions. The 218-session control holds the unarchived count constant. Adding archived sessions also adds history and metadata, so this comparison cannot isolate the archive flag itself.

To reproduce startup, give each foreground daemon a temporary home and isolated SHIORI_STATE_DIR. Disable providers and use the state APIs to save drafts, start and complete one synthetic run each and archive the requested subset. The two populated datasets contained 436 and 1,825 history files respectively, without tool output, attachments or registered projects. Terminate only the test process after verifying counts.

## macOS session list refresh audit

Source snapshot be0eb8b, 2026-12-21. A warm full list took **375 ms median** on the live local socket. Almost all elapsed time preceded the response header. Repeated refreshes can be expensive even when the sidebar is unchanged. An ordinary selection does not explicitly fetch the list. This audit excludes detail loading and does not attribute a switch stall to the list.

### Warm observations

Two discarded warmups followed by nine sequential requests on one connection, 200 ms sleep after each iteration. All returned 688 summaries, 500,130–501,475 JSON bytes (median 501,474), plus four framing bytes. One grouping produced 12 groups. Wall times in ms, independently summarized.

| Stage | Min | Median | Max |
|---|---:|---:|---:|
| Write through complete length header | 349.585 | 374.428 | 519.970 |
| Read remaining body | 0.402 | 0.452 | 0.701 |
| Full socket round trip | 350.079 | 374.851 | 520.671 |
| JSONSerialization for routing ID | 1.933 | 1.976 | 2.127 |
| JSONDecoder response envelope | 0.725 | 0.809 | 0.866 |
| JSONDecoder result with [ThreadItem] | 4.141 | 4.755 | 6.004 |
| One groupedThreads evaluation | 0.648 | 0.727 | 1.077 |
| Write through typed result | 357.899 | 382.064 | 528.783 |

The header interval includes scheduling, contention, handler work and response encoding. The server encodes before writing (internal/socketapi/protocol.go:105–115). This is neither isolated CPU time nor time blocked on the main actor. The installed daemon revision was not verified against the checkout. Concurrent activity was uncontrolled.

### Triggers and display work

- macos/Sources/ShioriApp/AppStore.swift:747–768 reuses the initial snapshot and starts **both** loops. Lines 45–47 and 2963–2973 sleep 2 s with any active writable session, otherwise 5 s, then await refresh. At 382 ms per completed fetch alone that implies roughly 25 or 11 polls/minute in isolation. The selected detail timer at 2999 is separate.
- Lines 2941–2962 await ui.waitChanges starting at generation zero, then refresh after every successful reply. A stale generation can return immediately. internal/state/store.go:325–340 and internal/cli/serve.go:142–221 connect successful store updates to a global generation, throttled to roughly one bump per second under continuous writes. Multiple events can collapse into one. An independent local observer saw **two replies in 10 s** after initial synchronization (+7.921 and +8.923 s). This samples notifications, not GUI request counts.
- AppStore.swift:822–839 allows one refresh in flight and retains a single pending rerun. Overlap can still cause back-to-back full reads. Explicit actions also refresh, e.g. fork and create before selection (1327, 1433), send cleanup (2117). Selection at 1133 can flush a pending draft (1982), indirectly notifying listeners. No unconditional list RPC there.
- SocketTransport.swift:77 and ShioriShared/APIClient.swift:797–816 parse the frame three times on transport/client actors. AppStore.swift:839–915 scans draft metadata, assigns threads even without an explicit equality guard, synchronizes permission and completion state and can request selected detail on changes. ContentView.swift:386–397 evaluates groupedThreads on non-nil selection, separately from sidebar rendering at 606 and visible-row computation at 723. AppStore.swift:605–679 filters, builds families, matches projects and sorts pins. The benchmark measures one such computation with empty search and pins, excluding SwiftUI invalidation, layout, rendering, actor hops and store side effects. Actual redraw count was not measured.

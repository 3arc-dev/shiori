# macOS sidebar expansion investigation, 2026-12-23

No five-at-a-time expansion was reproduced. For a stable project outside search,
the button count is the number of active root families minus the compact preview
size. Exactly five hidden families gives one expansion by five roots. A second
press on the same control collapses the list. No pagination change is indicated.

## Read-only observations

A non-atomic snapshot on a Mac had 179 active sessions, comprising 62 roots
and 117 descendants. Three roots had a subsession parent outside the active set.
There were no active forks. Counts below group roots by raw working directory.
The app can regroup roots by registered project and normalized path.

- Two directories had five roots each, no pins and no children. Each could
  hide at most three roots behind the button.
- The largest had 32 roots, three pinned, and 101 descendants. Pins plus the
  two newest unpinned roots give a **minimum** preview of five. A separate
  estimate using history finish counts and saved GUI read counts flagged 27
  unpinned families with unread activity. If those counts match the live app,
  at most two roots would be hidden there. The live selection, approvals and
  in-memory read positions were unavailable.
- Two families had exactly five descendants each. Expanding either parent
  can add five rows independently of the project button.

One running app was detected. Accessibility access was unavailable, so no
live clicks or screen counts were obtained and no UI state was changed.
Only anonymous aggregates were retained.

## Code and verification

In ShioriShared, sidebarPreviewFamilies also includes families containing a
selection, unread session or pending approval. ContentView uses toggleFullList
for both keyboard and mouse. Search shows all matches. Parent disclosure is
separate. The archive is a separate list.

No local auto-archive override was present. In internal/state/store.go,
AutoArchive protects the newest five eligible sessions per working directory
and any updated within 24 hours. Pinned, running, read-only, already archived
and queued sessions are skipped. This counts individual sessions before UI
grouping and does not limit a click.

The following command passed 25 tests, including the 12-root regression
that reveals all ten remaining roots and preserves expansion across project
collapse and reopen.

```sh
swift test --disable-sandbox --package-path macos --filter 'SubagentTests|testSidebar|testAutoArchive'
```

To distinguish a rendering issue from grouping, record only the same project's
button count, root count and descendant count before and after one press with
search off and a stable list. Scroll to the end and check for Show Fewer.
If more than five roots were hidden and only five appear, compare the rendered
root count with the full family count before changing the expansion logic.

## Follow-up with real session metadata

A second snapshot from the installed CLI returned 151 active items with 57
roots. A temporary Swift harness ran the production family grouping, preview,
toggle and row selection functions on the Mac. It used session IDs, parent
links, status, raw working-directory groups and the saved pins. The harness
used a minimal model adapter, no search, no selection, no child ordering
override and an empty unread set. These inputs isolate expansion from live
attention state. They do not reproduce a rendered window.

| Compact roots | After one toggle | After closing and reopening the group |
| ---: | ---: | ---: |
| 5 | 27 | 27 |
| 2 | 5 | 5 |
| 2 | 5 | 5 |

One toggle exposed all 22 hidden roots in the largest group. A five-row
preview and a five-row increment are distinct observations.

To repeat this check, read `shiori list --limit 1000 --json` without an
archive filter. In CLI output order, build families across the entire list
before grouping by the root's raw cwd. Pass saved pins to the preview
function without reordering the input. The two recent unpinned roots therefore
follow CLI order. Unlike AppStore, this check neither normalizes project paths
nor moves pins to the top. It also omits registration-based grouping, so
worktrees that AppStore combines under one registered project can appear
in separate groups here. The table includes every group with more than four
roots. The other groups account for 20 roots. Start expanded, call
`rows(for:families:preview:isSearching:)`, call `toggleFullList` once, then
toggle the group twice, reading rows after expansion and reopening. Assert
that both counts equal the full family count. The two snapshots were taken
at different times with different collection methods. The count difference
was not traced to individual sessions and cannot be attributed to archiving.

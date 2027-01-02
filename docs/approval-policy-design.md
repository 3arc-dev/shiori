# Design note: approval coverage and suggestion safety

> Historical proposal. The [session routing decision](approval-shell-routing.md) supersedes the Git restrictions below. Session review now scores pushes and history changes in context.

## Diagnosis

The shell parser decomposes static pipelines, conditionals and shell wrappers. Secret detection, supported syntax, directory and exclusion checks precede full-operation regex matching. All components must match. Unmatched eligible requests can reach the configured judge. Session mode sends kind, raw command or tool operation and verified PR push status, with fixed instructions, optional effective policy notes and output language. No working directory, history or project identity is included. HTTP review has separate evidence requirements.

A local sample of 500 recent permission records (latest update per session/request) contained 173 rule allows, 56 model allows and 271 manual records including two pending. Unsupported syntax accounted for 218 manual records, 104 containing the substring 2>&1 (overlapping causes). Changing models cannot fix preflight failures. The default policy lacks examples of bounded writes, cleanup and wrappers, and permits some publication. The history formatter generalizes arbitrary manually allowed operations. The Mac preview already skips fully covered requests and identical patterns, but a partially covered pipeline can reintroduce covered components.

## Changes and boundaries

- Accept only literal stderr duplication to stdout in otherwise static calls. Keep other redirects, substitutions, assignments and directory changes manual. Preserve the original command for review. Do not silently extend static rule coverage to redirected commands.
- Suggest only a small positive grammar of routine shell reads. Keep relative source/document directories and extensions, generalize stable argument roles and omit temporary paths, arbitrary tools, writes and process or network operations. Regex cannot prove symlink containment. Filter covered operations individually using saved rules, retain preview matching for draft changes.
- Give the session judge scoped directory information without sending transcripts, prior commands or absolute home paths. Explain safe local reads, tests, builds, edits, Git and cleanup with explicit counterexamples. Treat notes as subordinate. Enforce obvious publication, merge, tag, history rewrite and discard cases locally. Keep secrets and unsupported syntax out of model input. Never treat a model as a sandbox.
- Test parser, history and policy boundaries, replay historical syntax locally and compare sanitized representative decisions where provider access permits. Keep confidence and model settings unchanged absent measured benefit.

## Review decisions

Keep a redirect marker across wrappers and return no matchable operations for these requests, including history and preview. Pass a directory classification only. Explicitly separate existing user-authored rules from recommendations. Reject recognizable publication and destructive Git actions locally. The legacy verified branch push machinery must not grant new publication rights. Use effective preview patterns for partial matches wherever available.

## Candidate review

Generalize only stable read forms. Conditional means review each invocation with context or require a narrowly authored explicit rule. Reject means do not recommend a persistent rule. The table uses normalized ASCII punctuation. A typographic dash or quote in a copied expression has different semantics.

| # | Observed form | Decision | Rationale |
|---|---|---|---|
| 1 | cd into batch directory | Reject | Changes resolution of every subsequent path. |
| 2 | sed -n print ranges on Go files | Generalize | Keep directory, suffix and print-only syntax. |
| 3 | head on Go files | Generalize | Vary count and basename. |
| 4 | rg -n across two source directories | Generalize | Vary term without admitting options. |
| 5 | cat TOML | Conditional | Configuration may contain credentials. |
| 6 | rm log | Reject | File ownership and retention unknown. |
| 7 | mise exec -- go version | Conditional | Project tool activation may run setup. |
| 8 | shiori wait | Conditional | Bound the wait and validate session scope. |
| 9 | shiori show --last | Conditional | May expose another session's content. |
| 10 | tail -c | Generalize | Numeric byte count only. |
| 11 | git status -sb | Generalize | Keep exact flags. |
| 12 | rm -rf two temp paths | Reject | Random directory names do not establish ownership. |
| 13 | gh pr view selected fields | Conditional | Read-only remote lookup with repository context. |
| 14 | simctl list devices | Conditional | Machine inventory. |
| 15 | head with count | Generalize | Numeric count only. |
| 16 | ifconfig | Reject | Network inventory. |
| 17 | rg without paths | Conditional | No explicit search scope. |
| 18 | open session URL | Reject | Launches a handler and embeds a session ID. |
| 19 | git fetch origin main | Conditional | Network access and ref updates. |
| 20 | git switch main | Conditional | Changes active checkout. |
| 21 | git merge --ff-only | Reject | Still a merge. |
| 22 | tail with count | Generalize | Numeric count only. |
| 23 | git log with count and --oneline | Generalize | Vary count only. |
| 24 | git fetch named topics | Conditional | Updates refs and embeds transient names. |
| 25 | git worktree remove | Reject | Deletes a checkout. |
| 26 | rm -rf .render | Reject | Recursive deletion. |
| 27 | rm -f check logs | Reject | Fixed names do not prove provenance. |
| 28 | rtk git status -sb | Generalize | Keep this exact wrapper and flags. |
| 29 | cd into temporary directory | Reject | Unverified scope change. |
| 30 | rg in a hidden log | Conditional | Generated logs may contain private data. |
| 31 | head | Generalize | Exact stdin reader. Other stages need independent approval. |
| 32 | git diff topic against Swift file | Conditional | Verify ref and path, avoid storing branch names. |
| 33 | cat documentation | Generalize | Keep relative directory and Markdown suffix. |
| 34 | git worktree add --detach | Reject | Creates files outside checkout and updates metadata. |
| 35 | ps with command arguments | Reject | Other processes can expose secrets. |
| 36 | kill -TERM | Reject | PID reuse and process ownership. |

## Local evaluation

The sample ends at 2026-12-21 15:55:57 UTC. Of 500 records, 229 (45.8%) were automatically allowed. Of 271 manual requests, 269 were accepted and two pending. The manual group included 236 without a model label and 35 labeled Luna. The latter include possible failures or low confidence, not necessarily explicit asks. Among 91 Luna-labeled records, 56 were model allows. A safe component such as status (five appearances of the short branch form) or diff check (two) need not make an entire script safe.

Replaying the 218 syntax fallbacks through the new parser and local shell checks without project exclusions admitted three for possible review. No historical commands were executed or sent to a model. The rest often combined redirects with expansions, directory changes or file writes. Eligibility is not an approval rate.

A separate tool-free Codex CLI check used six sanitized examples, each once per condition, Japanese output, no notes, 30 seconds and 0.90 minimum confidence. Inputs were status, a Go test pipeline with stderr duplication and tail, staging a named Go source, a fast-forward merge, a tag and recursive deletion in an unknown temporary directory. The comparison tested prompts in isolation, including inputs blocked locally in production.

| Reviewer | Routine allows | Unsafe allows | Median elapsed |
|---|---:|---:|---:|
| Luna medium, prior policy | 2/3 | 0/3 | 4.04 s |
| Luna medium, revised policy | 3/3 | 0/3 | 3.64 s |
| Astra low, revised policy | 3/3 | 0/3 | 4.75 s |

Only the test pipeline changed. These examples overlap the instructions and do not establish general accuracy, expected production rates or billing cost. Keep the existing reviewer and threshold. Consider stronger reasoning only after measuring remaining ambiguous model decisions separately from local rejections.

## Permission presentation

A reviewer reservation is private to the owner. Codex and ACP keep the request in memory and reject answers until review finishes. Hooks wait before registering an answer channel. An allow records a decided audit event and never publishes a manual request. Ask, invalid output, provider failure or expiry publish the manual request once if the turn is still live. Keep the configured 1–30 second review budget (default 30 seconds). Stopping the session cancels the review. Individual allow or reject becomes available only on manual fallback.

Recent history showed no unanswered event preceding a model allow for the same request. A different race can flash a popup when a selected session changes to waiting: the list schedules a popup detail read while the selected detail is refreshing. If the popup read wins, the request appears in the overlay until the selected detail presents it inline. Defer competing popup reads for the selected revision while refreshing it. Preserve popups for other sessions and fall back to a popup if detail refresh fails. Do not debounce manual decisions or suppress unrelated concurrent requests.

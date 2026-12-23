# Session review for routine shell output

The [session routing decision](approval-shell-routing.md) supersedes the limits below on log writes, directory changes and dynamic shell syntax.

## Evidence and scope

Literal stderr merging already works on main, including both
`go test ./... 2>&1 | tail -50` and `swift build 2>&1 | tail -30`.
Keep those as end-to-end regression cases. In a local sample of 1,871
permission records (latest event per session/request), 634 reported the
syntax fallback. Overlapping text matches included 220 redirects followed by
a semicolon and tail, 175 cd commands, 37 redirects to /dev/null and only
three literal stderr merges piped to tail. Text matches do not measure
eligibility or approvals. No recorded command was executed or sent for review.

## Decision

Extend the existing shell AST walk for session review only. Accept a single
literal output discard (`>/dev/null`, `1>/dev/null`, `2>/dev/null`, with optional
horizontal space after >), or stdout discard followed by literal `2>&1`.
Require exact descriptors, operators, order and unquoted destination. Also
support the Bash/zsh combined output pipe `|&` between static calls, visiting
both sides. Preserve the original command, including wrappers, for the model.
Do not rewrite text or evaluate any expansion. Mark the entire request as
ineligible for static matching, suggestions and reusable audit commands,
including when nested. Keep existing secret scanning, exclusions, sensitive
argument checks, command restrictions, project checks, consent and final
revalidation. Preview and live checks must agree. No HTTP guard changes.

Keep arbitrary log writes (including /tmp/*.log followed by tail) manual.
A fixed name can overwrite an existing file or follow a symlink. Inspection
before model review cannot bind the file opened later by the provider.
Status capture and replay also require assignment and expansion semantics.
Keep cd manual even with && because CDPATH, symlinks and changed project
scope invalidate checks based on the original cwd. Existing static lists,
head, tail and filters continue through normal checks. Prefer direct pipelines
when log retention and producer exit status are unnecessary.

## Verification

Test the two baseline commands and newly supported output syntax through
session review with an isolated reviewer. Check raw input, static rule and
history isolation, both sides of pipelines, exclusions and secret handling.
Reject near misses including descriptor changes, append, dynamic paths,
background jobs, extra redirects, nested execution and unsafe later commands.
Run the Go suite and exercise the approval path locally with disposable state.

## Design review decisions

- Generalize the existing stderr marker to one session-only flag across
  candidates, command normalization, audit and history. Test all four paths.
- For new discards require a simple call with trailing redirects. Check AST
  operator, descriptor, destination and bounded source spelling. Only spaces
  and tabs may separate the redirects. Preserve existing standalone `2>&1`.
- Limit `|&` to two plain simple calls without direct redirects. The pair may
  appear inside an otherwise supported list or literal shell wrapper.
  Verify with zsh. Eligibility does not imply portability to older shells.
- Reject stdout discard on a command feeding a pipe. With MULTIOS, zsh can
  send output to both destinations. Stderr discard before a pipe is eligible.
- Keep discards on the outside of a shell wrapper manual and retain their
  full spelling for display. Continue scanning the inner script for secrets.

## Local results

A later replay used one set of 642 syntax fallbacks for both revisions. It
passed local session checks for 4 requests on the base revision and 15 with
this change. All 11 additional requests used /dev/null. The replay omitted
project exclusions, did not invoke a reviewer and did not execute commands.
It measures eligibility only.

On macOS, the built CLI with disposable state, a synthetic ACP provider and
a local reviewer fixture forwarded the two baseline commands, a stderr
discard before a pipe, stdout discard with stderr merging, and a combined
output pipe. A temporary log write followed by tail, a directory change and
a Git push piped through tail stayed pending without contacting the reviewer.
The same held for stdout discard before a pipe and an outer wrapper discard.
The latter retained its redirect step in the permission event.

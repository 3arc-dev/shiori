# Artifact review with another model

Proposal for macOS. A user can ask a second model to check a draft, code snippet,
or patch in a completed assistant reply before deciding what to change.

## Request a review

1. In a local top-level session, select text in one completed assistant reply
   and choose **Review with another model**. With no selection, use the whole
   reply. Capture the text once. File paths and URLs remain literal text.
   Exclude attachments, tool logs, and other turns. Reject empty input and
   prompts over the [subsession limit](subsession-design.md) of 128 KiB
   including instructions. Suggest a smaller selection instead of truncating.
2. Use the session model picker with enabled, eligible providers. Require an
   explicit model different from the one recorded for the source turn, even
   if the session settings have since changed. Allow another model from the
   same provider. Compare model IDs, exclude automatic defaults, and disable
   review if the source model is unknown or no alternative qualifies.
   Different IDs cannot guarantee different underlying weights.
3. Show the destination provider, endpoint, model, and full outgoing prompt.
   Warn that the text may contain secrets, leaves the machine, and will also
   appear in normal [session history](privacy.md). Require **Send for review**
   for each request, including same-provider reviews. Cancel sends nothing
   and creates no child. Recheck eligibility and destination at launch.
   Any change to the prompt or destination requires a fresh preview and consent.
   Never substitute a fallback model.

## Run one review turn

Use the existing [subsession worker and links](subsession-implementation-review.md).
The Mac sends a user request tied to the saved source turn and a new request ID.
Validate the source locally and reuse reservation, duplicate detection, the
four-child limit, stop, and recovery. A completed turn has no live MCP caller.
Keep the running-parent check on agent requests intact. Do not wake the parent
model to launch a review.

Start a fresh, tool-free session. Override inherited permissions and omit project
context, additional directories, workspace instructions, and Shiori MCP.
Ordinary read-only mode can still read history. Only offer adapters that can
enforce these restrictions and prevent workspace access. Fail closed if the
adapter cannot do so. Treat the artifact as untrusted data in the prompt.
Ask for findings ordered by severity, each with a quote, impact, and suggested
fix, or an explicit statement that no issues were found. Ask the reviewer to
identify anything it could not verify from the excerpt.

## Read the result

Show reviewer, status, and **Open** beside the source reply using the child
link. Keep the full answer in the child. Suppress automatic delivery to the
parent send queue for review children, including after recovery. The user
chooses whether to copy feedback. Never apply edits or treat findings as
approval to run commands.

Show launch rejection or provider failure with its reason. A wait timeout
leaves the review running. **Stop** targets only the matching child run.
Mark stopped, permission-blocked, or empty responses as incomplete. Preserve
partial text for inspection. On a lost launch response, resolve the same
request ID before offering a retry. A deliberate retry starts a new request
with fresh consent.

## Acceptance tests

Use fake providers and an isolated state directory.

- Compare captured input with the preview for a selection and a whole reply.
  Check multibyte text at and above the byte limit. Cancel and invalid input
  must produce no reservation or provider call.
- Change the parent model after the reply. Verify source-model exclusion,
  same-provider alternatives, unavailable models, and endpoint changes before send.
- Use an artifact that requests a file read, shell command, and history lookup.
  Verify no tools or project context reach the reviewer even under a permissive
  parent. Reject an adapter that cannot isolate the review.
- Replay a request after losing the launch response and verify one child.
  Check capacity rejection, timeout, stop, provider error, empty output, and
  explicit retry. After restart, open the correct result from the source turn
  and verify the parent queue is unchanged. Ordinary children still deliver results.

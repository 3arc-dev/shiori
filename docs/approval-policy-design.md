# Design note: approval coverage and suggestion safety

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

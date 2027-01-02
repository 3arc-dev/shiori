# Routing shell requests to session review

This decision supersedes the syntax restrictions in [P1](approval-shell-p1.md).
A session reviewer can allow an operation once. It receives the complete
untrusted command, including wrappers, without executing it or expanding
variables. A mistaken allow can lift sandbox restrictions. The reviewer must
consider the whole command, including output destinations and changes of
directory, and ask when effects or scope are unclear.

## Current gates and intended routing

- Keep request identity, unique allow-once choice, settings, consent, project
  and worktree checks, exclusions, secret masking, sensitive data checks,
  timeout, response validation and final revalidation. Leave HTTP and tool
  review unchanged.
- The static parser currently rejects dynamic words, assignments, control
  flow, comments, most redirects, and complex pipelines. Keep static rule
  matching, suggestions and reusable audit entries at least as restrictive.
  This includes previously blocked literal commands such as cd even under a
  catch-all rule. Keep the original command visible to the reviewer.
- For session review, accept log capture followed by tail, status variables,
  cd and execution, pipes, lists, substitutions and other parsed shell
  constructs. Keep malformed, empty, oversized, invalidly encoded and
  excessively nested requests manual. Never forward a truncated request.
- Replace blanket command-family decisions for directory changes, nested
  execution, wrappers, ambiguous flags and ordinary file operations with
  model assessment. Keep clear privilege changes, external transfer (including
  curl/wget and git send-email), publishing or merging PRs with gh,
  recursive or visibly out-of-scope deletion and other explicit destructive
  operations manual. Preserve local protection for sensitive paths.
- Route Git pushes and history changes to session review, never to static
  approval. Assess scope, destination and recoverability using the
  [session policy](configuration.md#model-assisted-approval-settings).
  Keep recursive git rm and unverified worktree removal manual.
- Inspect every command position in the AST, including later branches,
  substitutions and literal shell scripts. Check known command names even
  when arguments are dynamic. Inspect decoded literals for secrets, sensitive
  data and exclusions, including assignments and redirect targets. Never
  interpret an ordinary quoted operand as a command. Bound nested parsing.
  Unknown runtime values, aliases, symlinks, script contents and effective
  directories cannot be inferred reliably. Leave their effects to the model.
- Use the same routing for preview and live approval. Audit a model-only
  command without converting it into reusable operations.

## Verification

Test both routing directions, masking, exclusions, static isolation, preview
and live raw delivery. Exercise the built CLI on macOS with disposable state,
a synthetic provider and a recording reviewer. Compare the same local syntax
fallback records before and after without executing or transmitting history.
Count eligibility separately from model decisions.

## Design review decisions

Preserve the old static boundary independently of the new session result.
Require it at operation generation, including exact rules, history,
normalization and audit. Test a broad rule against cd. Traverse nested AST
nodes and literal shell bodies (including combined flags and positional
arguments) with bounded input and recursion. Collect literal fragments even
in dynamic words. Cover quote splitting, heredocs, exclusions and sensitive
destinations. Decode escape quoting safely or keep it manual. Include direct
privilege wrappers, Git global options before destructive subcommands,
explicit uploads and recursive deletion flags in tests. Avoid blanket bans
on developer tools merely capable of network access. This is a local check
for visible effects, not a shell interpreter or a sandbox.

## Local replay

A local replay used 642 historical requests that had fallen back on shell
syntax. The same input was checked on both revisions with no project
exclusions or model calls. The session checks passed 15 requests on P1 and
537 after this change. The other 105 stopped on Git operations (52),
worktree changes (9), GitHub operations (13), recursive deletion (17),
out-of-scope deletion (4) or shell input checks (10). These are first-stop
counts. The replay measures local eligibility only.

In a separate macOS check, a real session reviewer allowed a synthetic
`cd src && go test ./...` request and asked before overwriting `build.log`
in `go test ./... >build.log 2>&1; tail build.log`. Neither command was
executed. Model decisions can vary.

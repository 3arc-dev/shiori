# Pull request workflow

- Work on a topic branch. Never push directly to `main`.
- Run the relevant checks in [CONTRIBUTING.md](CONTRIBUTING.md), then commit and push the topic branch.
- Open a draft pull request against `main` without waiting for a separate request. If the branch already has a pull request, update it instead.
- Write the title and description in English. Explain what changed, why, and how you verified it.
- Share the pull request URL and verification results. Merge only when explicitly asked.

# Shell commands

- Keep the default working directory and prefer running commands directly as shown in [CONTRIBUTING.md](CONTRIBUTING.md), including `mise exec --`, `--package-path macos`, and `-C linux`.
- Only change directories when necessary. If supported, prefer the tool's `workdir` over `cd`. Directory changes and extra arguments may require manual approval.
- To shorten output, use the tool's display limit if available. Never add unrecognized arguments. Preserve failure diagnostics and the original exit status.
- Only when necessary, save `$?`, pipe through `tail`, or write logs to `/tmp`. Keep logs private and exclude secrets.
- Run independent commands in separate tool calls.

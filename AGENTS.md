# Pull request workflow

- Work on a topic branch. Never push directly to `main`.
- Run the relevant checks in [CONTRIBUTING.md](CONTRIBUTING.md), then commit and push the topic branch.
- Open a draft pull request against `main` without waiting for a separate request. If the branch already has a pull request, update it instead.
- Write the title and description in English. Explain what changed, why, and how you verified it.
- Share the pull request URL and verification results. Merge only when explicitly asked.

# Feature parity

- If a feature ships on macOS or Linux first, bring it to the other platform in a follow-up change where possible.
- Support every macOS or Linux feature that users can control from an iPhone in the iPhone app.
- Make all basic functionality available through the CLI.

# Shell commands

- Keep the default working directory and prefer running commands directly as shown in [CONTRIBUTING.md](CONTRIBUTING.md), including `mise exec --`, `--package-path macos`, and `-C linux`.
- Only change directories when necessary. If supported, prefer the tool's `workdir` over `cd`. Directory changes and extra arguments may require manual approval.
- To shorten output, use the tool's display limit if available. Never add unrecognized arguments. Preserve failure diagnostics and the original exit status.
- Avoid piping into `tail` because it can mask failures. If needed, run `tail` separately after the original command finishes and you check its exit status. Save `$?` only when necessary.
- Write logs to `/tmp` only when necessary. Use `mktemp` to create a private file, exclude secrets, prompts, and project paths, and delete the file after use.
- Run independent commands in separate tool calls.

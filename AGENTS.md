# Pull request workflow

- Work on a topic branch. Never push directly to `main`.
- Run the relevant checks in [CONTRIBUTING.md](CONTRIBUTING.md), then commit and push the topic branch.
- Open a draft pull request against `main` without waiting for a separate request. If the branch already has a pull request, update it instead.
- Write the title and description in English. Explain what changed, why, and how you verified it.
- Share the pull request URL and verification results. Merge only when explicitly asked.

# Shell commands

- Run tests and builds directly when possible. Use the tool's output limit to shorten output. Write logs to `/tmp`, save `$?`, or pipe through `2>&1 | tail` only when needed.
- Prefer the tool's `workdir` option over `cd`. Run independent commands in separate tool calls.

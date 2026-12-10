# Desktop App Benchmarks

When reviewing Shiori's design, compare the same workflows in the macOS apps for T3 Code, Orca, Claude, and ChatGPT. Focus on how much effort it takes to review a conversation, add instructions, notice a pending approval, and return to work.

## Apps and Official Sources

| Product | Areas to compare | Guides and availability | Release notes | Implementation and known issues |
| --- | --- | --- | --- | --- |
| T3 Code | Desktop threads and composer | [Official guide](https://t3.codes/docs), [Threads](https://t3.codes/docs/thread-sidebar), [Composer and context](https://t3.codes/docs/composer) | [GitHub Releases](https://github.com/pingdotgg/t3code/releases) | [Source code](https://github.com/pingdotgg/t3code), [Issues](https://github.com/pingdotgg/t3code/issues) |
| Orca (orca.dev) | Desktop chat UI and sessions. Record terminal workflows separately. | [Official guide](https://orca.dev/docs), [Chat UI](https://orca.dev/docs/agents/native-chat), [Session restoration](https://orca.dev/docs/model/session-restore) | [GitHub Releases](https://github.com/stablyai/orca/releases) | [Source code](https://github.com/stablyai/orca), [Issues](https://github.com/stablyai/orca/issues) |
| Claude | Use **Code** in Claude Desktop for development tasks. Consult **Chat / Cowork** for conversation and artifact workflows. | [Claude Code on desktop](https://code.claude.com/docs/en/desktop), [Cowork help](https://support.claude.com/en/articles/13345190-get-started-with-claude-cowork) | [Claude Changelog (Desktop)](https://claude.com/changelog?surface=desktop) | Check desktop-specific behavior in the official guide and the app. |
| ChatGPT | Use **Codex** in ChatGPT Desktop for development tasks. Consult **Chat / Work** for conversation and artifact workflows. | [Desktop app](https://learn.chatgpt.com/docs/app), [Chat, Work, and Codex](https://learn.chatgpt.com/docs/use-chatgpt), [Codex environments](https://learn.chatgpt.com/docs/environments/modes) | [ChatGPT & Codex Changelog](https://learn.chatgpt.com/docs/changelog) | Check desktop-specific behavior in the official guide and the app. |

## Research Workflow

1. Use **official guides and help** to find the relevant screen, default workflow, and availability. Record plans, administrator settings, feature experiments, and other conditions that affect the comparison.
2. Use **release notes** to check when a feature appeared or changed, which versions include it, and how it was rolled out. Use announcements and official demos to find the feature name and where to open it.
3. Reproduce the same starting state and actions in the **macOS app**. Start with defaults and record any settings you change. Use the same small test repository for development workflows and record any provider or model differences. Note the order of clicks and keystrokes, what changes on screen, and the resulting state.
4. Consult **public source, tests, issues, and pull requests** when you need to understand behavior or known limitations. Pin source references to a tag or commit for the release you tested. Check reproduction conditions in issues and verify that pull requests were merged and included in the release. Use CLI and API documentation as evidence for their respective layers.

If official documentation and observed behavior differ, record both and check the version, mode, and settings. Mark each finding as reproduced in the app, confirmed in official documentation, unverified, or out of scope. If you could not find a feature in the app, record the conditions you tried and where you looked.

## Workflows to Compare

Choose the rows relevant to the proposed change and run the same workflows in Shiori.

| Area | Actions and observations |
| --- | --- |
| Find and return to a session | Create two threads, switch to one, then return via search or a shortcut. Count the actions required and check whether the scroll position and draft are restored. |
| Add instructions during a run | Enter a short follow-up during a run. Check whether it takes effect immediately, queues for the next turn, or remains in the composer after stopping. |
| Progress and approvals | Find where running, pending approval, completed, and error states appear. Check how to return to the pending approval from another thread and what happens when you deny it. |
| Read responses and artifacts | Open a response with a code block, a file reference, and a diff. Navigate to the relevant line and check whether your reading position is preserved when you return to the conversation. |
| Parallel work and handoff | Switch between two independent tasks. Check working directory and permission boundaries, which instructions carry over when delegating or resuming, and where the results appear. |

## Recording Findings

Record the following for each product and mode in the relevant design document or issue. Review Shiori's design for the workflow first. [Keyboard navigation](keyboard-navigation-design.md) · [Message visibility](message-visibility-design.md) · [File preview](file-preview-design.md) · [Subsessions](subsession-design.md)

```markdown
- Workflow under review and the problem in Shiori
- Product, mode, date, app version, OS, and relevant settings, plan, and runtime environment
- Starting state and reproduction steps
- Observed behavior, available next actions, resulting state, and verification status
- Evidence from official documentation and, where relevant, releases, source, or screenshots
- Behavior to adopt in Shiori and acceptance criteria for verifying it
```

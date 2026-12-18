# Thread references in conversations

**Decision pending with the project lead.** This note compares display and copy formats. It does not change any links, stored IDs, CLI arguments, or message text.

## Where the ambiguity occurs

In “Follow up on #123 in #456”, either number could refer to a GitHub issue or a Shiori thread. Even a unique match in Shiori does not establish what the author intended. A badge or color helps inside the app but disappears when someone copies the sentence into plain text.

[PR #28](https://github.com/3arc-dev/shiori/pull/28) added links in prompts and replies on Mac and iPhone. The shared [MessageThreadLinks formatter](../macos/Sources/ShioriShared/MarkdownFormatting.swift) recognizes standalone references such as `#7b` and `#123`. It requires an exact, case-insensitive match to one current display ID. A matching number can therefore open a thread even when the author meant a GitHub issue.

## Options

Each example refers to GitHub issue 123 and a Shiori thread with the same digits.

| Format | Example in plain text | Benefit | Cost |
| --- | --- | --- | --- |
| Short prefix | Fix #123 in `t:123` | Compact and easy to type on a keyboard. | The meaning of “t” needs explanation. A matcher must distinguish ordinary labels and URL text. |
| Explicit prefix | Fix #123 in `thread:123` | Clear when copied into an issue or terminal. | Takes more room in narrow lists and more typing on a phone. |
| App prefix | Fix #123 in `shiori:123` | Identifies the app outside a Shiori conversation. | Looks like a URI scheme and could compete with automatic link detection. |
| Numeric exception | Fix #123 in `t:123`, then see `#7b` | Preserves existing mixed letter and digit references. | Users must remember two rules. The spelling can change when a display ID grows. |

A single format for all IDs makes copy and paste predictable. The numeric exception minimizes changes to familiar links. Compare both a numeric ID and a mixed ID in the sidebar, the composer and a pasted GitHub comment before choosing.

## Compatibility decision for PR #28

The lead also needs to choose how to interpret old messages. This choice is independent of the new spelling.

- Keep all legacy links. Existing numeric references still work, but ordinary issue mentions can still open Shiori threads.
- Keep only legacy references containing letters. Bare `#123` stays plain text in Shiori, including in old messages that originally referred to a thread. Existing explicit Markdown links keep their destinations.

A parser cannot recover the author's intent from the digits alone. Neither option requires rewriting history. If the lead selects a new spelling, review both the prefix checks and the matcher in the shared formatter. Keep the full-ID link destination and the existing thread selection flow.

## Checks after a decision

- Copy a displayed reference into a prompt and a reply on both platforms. Confirm that the same thread opens and that a neighboring GitHub issue reference follows the chosen legacy policy.
- Check unknown and ambiguous IDs, case variants, longer prefixes, punctuation and adjacent Japanese text.
- Leave code spans, fenced blocks, Markdown headings, existing links and URL fragments untouched. Preserve the literal text of prompts.

# Artifact review with another model

On macOS, choose **Review** beside **Copy Response** on a completed turn.
Review uses the entire copied response, including assistant text across steering
segments. It excludes steering prompts, attachments, tool events and other turns.
Paths and URLs stay literal. The instructions and response together must fit
128 KiB in UTF-8. Nothing is truncated.

Choose an explicit OpenAI model and confirm that it differs from the model
that wrote the reply. A turn has no saved model ID and current session settings
can change. Shiori relies on your confirmation and cannot detect aliases.
Check the full prompt and destination for secrets before **Send for review**.
Enter an OpenAI API key for this request. API billing and provider retention
policies apply. Cancel before sending to keep the reply on this Mac.

## Isolation and lifecycle

Use a single ephemeral HTTPS request to https://api.openai.com/v1/chat/completions
with one user message, storage disabled and no tools. Reject redirects. As with
the HTTP approval judge, send only explicit fields and fail on invalid output.
A CLI could change the endpoint through local configuration.

Ordinary subsessions require a running parent, inherit workspace permissions,
directories and MCP, can include conversation history and queue results back
to the parent even during recovery. Bypass that path entirely. No subprocess,
reservation, session link, recovery record or parent notification is needed.
Leave delegation checks unchanged.

Display the result as selectable plain text in the sheet. Closing discards it.
Never apply findings automatically. Report incomplete, empty and failed replies
without displaying partial output or provider error bodies. A timeout does not
guarantee the provider stopped. Retry only with fresh consent.

## Verification

Use synthetic events and a fake transport to compare the preview and outbound
message byte for byte, including hostile tool instructions. Check the endpoint,
authorization and exact body fields, the multibyte limit and incomplete output.

## Completed response before and after adding Review

These synthetic renderings use the same fictional response and static SwiftUI
labels adapted from the app’s response actions. The layout on `main` has two
actions. This change adds **Review** to the left of **Fork from here**.

| Before (main) | After |
| --- | --- |
| ![Response with Fork from here and Copy Response](artifact-review/response-before.png) | ![Same response with Review added](artifact-review/response-after.png) |

## Japanese UI before and after localization

These images show the SwiftUI views rendered in isolation with NSHostingView
and a synthetic response. The UI language was set to Japanese in both versions.
The outgoing prompt stays in English. No API key was entered or request sent.

| View | Before | After |
| --- | --- | --- |
| Review button | ![Review in English](artifact-review/button-before.png) | ![Review in Japanese](artifact-review/button-after.png) |
| Review sheet | ![English review form](artifact-review/sheet-before.png) | ![Japanese review form](artifact-review/sheet-after.png) |

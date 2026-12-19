# Per-turn email notifications

**Proposal only.** A caller that can read email but cannot receive HTTP callbacks should be able to follow one CLI turn without sending its results to the project's usual webhook. The caller chooses the recipient each time. Shiori sends a message when approval is needed and another when the turn ends.

## CLI contract

```sh
shiori run --background --notify-mail reviewer@example.org "Review the patch"
shiori run --session SESSION_ID --notify --notify-mail reviewer@example.org "Check the tests"
```

| Flags on `run` | Webhook | Email |
| --- | --- | --- |
| None | Off | Off |
| `--notify` | Configured destination | Off |
| `--notify-webhook URL` with or without `--notify` | Specified URL once per event, subject to retries | Off |
| `--notify-mail ADDRESS` | Off | ADDRESS |
| Either webhook form plus `--notify-mail ADDRESS` | Same as above | ADDRESS |

Keep webhook precedence (override, repository key, legacy working directory, global URL). There is no default or project email recipient. Neither a subsequent turn in the same session nor a subsession inherits the address. Keep `--on-done`, JSON output and background acknowledgement unchanged. No new UI, draft, daemon command or inbound email handling.

Accept one bare ASCII mailbox per turn. Reject missing, empty or repeated values, lists, display names, comments, whitespace and control characters before changing the draft or launching a worker. Use Go's `net/mail` parser with a bare-address equality check. Apply the same address restrictions to the configured sender. Report invalid CLI input without echoing it. Bad transport configuration is a delivery failure.

Anyone allowed to invoke this CLI with the sender's privileges can choose an external mailbox. Use this feature only with trusted callers and recipients. The address can be visible in shell history and process listings. Mail servers and inboxes may retain or forward sensitive replies and approval details. TLS protects submission to the relay and provides no end-to-end confidentiality.

## Transport and credentials

| Option | Fit for unattended delivery |
| --- | --- |
| **Authenticated SMTP over implicit TLS** | Recommended. A single Go implementation works on macOS and Linux with a compatible submission account, without a GUI or a vendor SDK. |
| Mail.app automation | Depends on a configured Mac user session, account selection and automation permissions. Linux workers cannot use it. |
| Provider HTTPS API | Works headlessly and may offer delivery tracking. Requires a provider-specific request format, token and error handling. Revisit if the available account requires OAuth or prohibits SMTP passwords. |

Proposed addition to `local/config.json` on the sending machine.

```json
{
  "mail": {
    "host": "smtp.example.org",
    "port": 465,
    "from": "shiori@example.org",
    "username": "shiori@example.org",
    "keychainService": "shiori-smtp"
  }
}
```

Require host, from and username. Default the port to 465 and the service to `shiori-smtp`. Use the same sender for the envelope and From header. Use [implicit TLS](https://www.rfc-editor.org/rfc/rfc8314.html#section-3.3) even on a custom port. Verify the certificate against the configured host before [SMTP AUTH PLAIN](https://pkg.go.dev/net/smtp#PlainAuth). Use a TLS connection with `smtp.NewClient`. Never downgrade to plaintext or send unauthenticated. No STARTTLS-only or OAuth-only servers in the first version.

Resolve a dedicated app password at send time from `SHIORI_SMTP_PASSWORD`, then from macOS Keychain or Linux Secret Service. Reuse the [webhook lookup](../internal/webhook/webhook.go) and its two-second timeout, passing an explicit service so the webhook default cannot be selected implicitly. Never reuse the webhook token. Keep the password out of JSON, arguments, job data, service definitions and logs. Strip both notification secrets from provider and hook environments and auxiliary commands such as the Tailscale check.

The foreground CLI executes the turn itself. For `-b` it starts [a detached worker](../internal/cli/worker.go) with its inherited environment and passes the job over a pipe. Neither path needs the daemon to relay mail. A [launchd or systemd user service](configuration.md#daemon-environment) has a separate environment. Prefer a pre-provisioned keychain item accessible without interaction by the sending user. Linux needs `secret-tool`, a reachable session bus and an unlocked keyring. For headless operation without a keyring, inject the password into the actual sending process through a secret manager. A shell export cannot configure an already running service.

## Message contract

Use one UTF-8 plain-text MIME body with standard transfer encoding and CRLF line endings. Build the subject from fixed status values and the session ID only. A waiting message could look like this.

```text
Subject: [Shiori] waiting_permission | session s123

Session s123 / turn t456
Approval requested: Run tests
Request r789
Command: go test ./...
Options:
  Allow once (allow_once) — a1
  Deny (reject_once) — d1

--- Shiori JSON ---
{"sessionId":"s123","turnId":"t456","status":"waiting_permission","sessionStatus":"waiting_permission","permission":{"requestId":"r789","title":"Run tests","command":"go test ./...","options":[{"optionId":"a1","name":"Allow once","kind":"allow_once"},{"optionId":"d1","name":"Deny","kind":"reject_once"}]}}
```

After MIME decoding, parse the last nonempty line as one compact JSON object following the final marker. This lets a mailbox consumer avoid parsing prose, even if a reply contains the marker. Render both sections from the same selected fields. Treat message content as untrusted data. Recheck pending state in Shiori before answering through the existing CLI. Messages can arrive out of order.

- Always include `sessionId`, `turnId`, `status` and `sessionStatus`.
- For `waiting_permission`, include only the saved approval card's request ID, title, optional command and option IDs, names and kinds. Omit completion fields. For a masked event include `permission.masked: true`, omit the command and expose only denial options. Never reconstruct hidden input. The [CLI guide](cli.md) describes a masked flag, but the current [webhook Permission type](../internal/webhook/webhook.go) does not serialize it. Carry the saved flag into the mail projection explicitly. Preserve the existing webhook wire format.
- For terminal statuses (`completed`, `error`, `stopped` and `needs_permission`), show the result, exit code, finish time, reply preview and PR links. Include `exitCode`, `finishedAt` and the webhook's optional `finalText`, `truncated`, `prUrls`, `errorKind`, `error` and `errorResetAt` in JSON. Extract distinct GitHub PR links before clipping the reply at 4,096 UTF-8 bytes. Mark truncation in the readable text too. A terminal `needs_permission` has no live request to answer.
- Omit host, cwd, project, provider and model from mail. Never include raw events, credentials or notification destinations in the body. The selected free-text fields can still contain sensitive content.

## Integration and failure handling

1. Extend [run parsing](../internal/cli/cli.go) and `workerJob` with the address. Build the same opt-in in both paths before `app.StartCLI`. Today an empty [turn record](../internal/state/webhook_notification.go) means configured webhook. Extend it with optional `mailTo` and `mailOnly` fields. Set `mailOnly` only for standalone mail. Existing records keep their meaning. Keep the file under `local/webhook-turns/<turnId>.json` until completion consumes it. Do not sync it or add the address to session history. Older senders ignore `mailOnly` and could send to the default webhook, so finish active mail turns before downgrading.
2. In [notifySavedPermissions](../internal/app/permission_webhook.go), retain the stop guard and claim once per turn and request under the state lock. Reuse the live check, subsession exclusion and recorded request IDs. Skip resolved and automatically approved requests. In [Complete](../internal/app/complete.go), consume the record once for both channels. A separate claim or take per channel would suppress the second delivery.
3. Extract the event builder from `webhook.notifyRepo` ahead of endpoint and secret lookup. Share reply extraction, error resolution and the approval card projection. Keep HTTP routing and authentication separate from SMTP configuration and rendering. Build once, then dispatch only selected channels outside the lock, concurrently when both are enabled. Give each its own timeout and error handling. Propagate waiting cancellation to SMTP by closing the connection on cancellation. A submitted message cannot be recalled.
4. Preserve HTTP's one waiting attempt and up to two completion attempts (two seconds per HTTP request). For mail, allow five seconds total per event including lookup, connection, TLS and SMTP I/O. Apply a connection deadline through the final server reply. Attempt waiting mail once. Retry completion once within that budget only for a transient connection failure or explicit SMTP 4xx before DATA. Never retry authentication or certificate errors, permanent rejections or ambiguous delivery after DATA. A successful final DATA response means relay acceptance, with no guarantee of inbox delivery.
5. Waiting delivery stays asynchronous and silent on failure as today. For completion, wait for bounded delivery before running the hook and exiting. Use the existing warning callback with a fixed category such as `mail: authentication failed`. Never print raw SMTP replies, addresses or message bodies. Detached stderr may be unavailable. Add no persistent log or retry queue. Delivery failure cannot change turn state, exit code or JSON, skip the hook or suppress the other channel. A crash after claim or consumption can lose a notification.

## Verification before shipping

- Extend [CLI opt-in tests](../cmd/shiori/webhook_optin_test.go) with the flag matrix, invalid input, foreground and background runs, and a second turn without flags. Configure a real test webhook receiver and assert zero requests for mail alone.
- Extend [state tests](../internal/state/webhook_notification_test.go) and app tests for legacy records, concurrent duplicate events, already answered requests, auto-approval, stop before dispatch, subsessions and one completion per channel after multiple approvals.
- Decode generated MIME and parse the JSON footer for masked and ordinary approvals, all terminal states, multiline Unicode replies, embedded markers, PRs beyond the cutoff and omitted sensitive fields. Keep existing webhook payload tests passing.
- Use a local fake TLS SMTP relay and stub secret lookup. Check sender and recipient, credential precedence and isolation, missing secrets, certificate mismatch, auth failure, transient rejection, disconnect after DATA, deadline and cancellation. Force each channel to fail independently and verify the other channel, hook and run result.
- Run `mise exec -- go test ./...`. With synthetic content and an approved test mailbox, verify waiting and completion from a detached worker with no interactive shell credentials. Check noninteractive credential access in the actual service context if it launches the CLI. Update CLI, configuration and privacy guides when implemented.

## Deployment questions

Confirm the sending account, authorized From address and relay support for implicit TLS and app-password authentication. Verify that the target host can retrieve that credential unattended and that the mailbox consumer sees the decoded JSON footer. No real recipient or credential belongs in this repository.

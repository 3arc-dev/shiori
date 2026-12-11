# Legacy TypeScript specification

This document describes the older Node.js browser app in `src/` and `bin/`. It is not how the current Mac app or Go CLI behaves. `shiori serve` in the Go binary is a read-only Unix socket and rejects the HTTP flags below. The [documentation index](docs/README.md) covers the native Mac app and current Go CLI.

## Runtime and storage

The legacy app uses TypeScript and Node.js 26. `npm start` starts the loopback server. `bin/shiori` is the package's CLI entry point. `npm test` runs the contract and integration tests with fake providers.

The server binds to `127.0.0.1` and uses port 4317 by default. Specify `SHIORI_PORT` or pass `serve --port PORT` to override it. `--port 0` chooses a free port. `server.json` stores the PID, port, and startup time. The server removes its own record on shutdown.

The state directory comes from `SHIORI_STATE_DIR` or `${XDG_STATE_HOME:-~/.local/state}/shiori`. Each thread is stored in `threads/<id>.json`. Writes use a temporary file and atomic rename. Exclusive lock files serialize mutations. Send rechecks the state under the lock before recording the owner PID and the turn. Active runs reject duplicate sends and edits. On recovery, orphaned runs are stopped and unresolved approvals are canceled.

## HTTP sessions and request validation

The server accepts the loopback address and configured port as its HTTP Host. It generates a random 32-byte launch secret. A standalone start prints a one-time launch URL. With `serve --launch-secret-stdin`, the caller passes the secret on the first line of stdin. The secret stays out of process arguments, environment variables, and state files.

`GET /launch?s=SECRET` checks the secret using a constant-time comparison. A successful request consumes it, returns a session cookie with `HttpOnly`, `SameSite=Strict`, and `Path=/`, and redirects to the app. Protected pages and API routes require the cookie.

Mutations also require the server's per-process CSRF token in `X-Shiori-Token` and a matching `Origin` or `Referer`. The server delivers the CSRF token in authenticated HTML. Missing or mismatched tokens and origins are rejected. SSE connections use the same session check and release their update and keep-alive timers when either end closes.

| Route | Purpose |
| --- | --- |
| `GET /`, `GET /app.js` | Browser UI and its script. |
| `GET /api/threads`, `GET /api/threads/:id` | Thread list and detail. |
| `GET /api/threads/:id/events` | Stream thread events over SSE. |
| `POST /api/drafts`, `PUT /api/threads/:id/draft` | Create and edit drafts. |
| `POST /api/threads/:id/send`, `POST /api/threads/:id/stop` | Start or stop a turn. |
| `POST /api/threads/:id/permission` | Respond to an ACP permission request. |
| `DELETE /api/threads/:id` | Delete an inactive thread. |

## Threads, drafts, and turns

A thread stores its ID, title, provider, optional model, cwd, creation and update times, status, provider session ID, and turns. Its pending draft contains the prompt and provider settings. Sending creates a turn with the prompt, timestamp, status, and ordered events. The first prompt supplies a title. The provider and cwd are fixed for a thread after its first execution.

Events are normalized for display. Text events carry assistant output. Tool events include name, input, output, and status. Permission events include a request ID, title, choices, and decision. The browser can also render status, error, and raw event records. ACP updates may extend an existing tool call.

`shiori draft` stores a draft and prints its browser URL. Read the prompt from stdin by passing `-` or omitting the prompt argument. `--thread ID` appends a draft to an existing thread.

## Provider adapters

Adapters construct provider arguments and translate process output into normalized events. The child process uses the thread's working directory. Model and session IDs are validated at every input boundary. Values beginning with `-` are rejected as model or session IDs. Pi session IDs are UUIDs. A prompt passed as an argument follows `--`.

- **Codex** uses the CLI's JSON output. The adapter records the session ID and uses it to resume subsequent turns.
- **Pi** uses `pi --mode json -p` with a new or existing `--session-id`. JSONL output maps assistant deltas to text and tool events to tool records.
- **Antigravity** starts its CLI in ACP mode and communicates over newline-delimited JSON-RPC on stdin and stdout. The browser's send action starts or resumes the session. An Antigravity `run` from the legacy CLI saves a draft for the browser to send.

The ACP client initializes with only the capabilities it implements, creates or loads the session, and sends `session/prompt`. Notifications supply incremental messages, tool calls, and session events. An unanswered permission request sets the thread to `waiting_permission` until the UI returns a choice. The server checks the request ID and option ID. Stopping cancels pending requests and sends `session/cancel`. Unsupported ACP requests return a method-not-found error.

The server keeps a limited number of ACP processes and reaps idle ones. On a later turn with no process, it tries `session/load`. A missing session or unsupported load can result in a new session. Other transport failures surface as errors.

## Browser behavior and tests

The sidebar groups threads by project and displays their status. The conversation shows previous turns and collapsible tool details. The editor saves a draft before send and displays streaming updates while a turn runs. Permission choices appear next to the affected conversation.

Contract tests use temporary state roots, fake provider executables, and a fake ACP server. They cover draft creation without starting an agent, permission handling, duplicate-send rejection, loopback binding, launch and CSRF checks, state recovery, and translation of JSONL events.

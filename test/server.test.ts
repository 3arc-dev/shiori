import assert from "node:assert/strict";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { request as httpRequest } from "node:http";
import { connect } from "node:net";
import path from "node:path";
import test from "node:test";
import { ThreadStore } from "../src/state.ts";
import { RunnerManager } from "../src/runtime.ts";
import { startServer } from "../src/server.ts";
import type { Thread } from "../src/types.ts";
import {
  createMarkerBinary,
  exists,
  runCli,
  sessionFetch,
  startCliServer,
  temporaryDirectory,
  testServer,
  waitFor,
  writeExecutable,
} from "./helpers.ts";

async function fakeJsonProvider(
  directory: string,
  provider: "codex" | "pi",
): Promise<{ bin: string; marker: string; args: string }> {
  const bin = path.join(directory, `fake-${provider}`);
  const marker = path.join(directory, `${provider}-started`);
  const args = path.join(directory, `${provider}-args`);
  const output =
    provider === "codex"
      ? `echo '{"type":"turn.started"}'
echo '{"type":"thread.started","thread_id":"fake-codex-session"}'
echo '{"type":"item.started","item":{"id":"tool-1","type":"command_execution","command":"echo ok","status":"in_progress"}}'
echo '{"type":"item.completed","item":{"id":"tool-1","type":"command_execution","command":"echo ok","aggregated_output":"ok","exit_code":0,"status":"completed"}}'
echo '{"type":"item.completed","item":{"id":"msg-1","type":"agent_message","text":"Codex response"}}'
echo '{"type":"turn.completed","usage":{"input_tokens":1}}'`
      : `echo '{"type":"session"}'
echo '{"type":"agent_start"}'
echo '{"type":"turn_start"}'
echo '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"pi "}}'
echo '{"type":"message_update","assistantMessageEvent":{"type":"toolcall_start","contentIndex":0,"id":"call-1","toolName":"bash"}}'
echo '{"type":"message_update","assistantMessageEvent":{"type":"toolcall_end","contentIndex":0,"toolCall":{"type":"toolCall","id":"call-1","name":"bash","arguments":{"command":"echo ok"}}}}'
echo '{"type":"message_end","message":{"role":"toolResult","content":[{"type":"text","text":"ok"}]}}'
echo '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Response"}}'
echo '{"type":"turn_end"}'
echo '{"type":"agent_end","messages":[]}'`;
  await writeExecutable(
    bin,
    `#!/bin/sh
: > "$SHIORI_TEST_MARKER"
printf '%s\\n' "$@" > "$SHIORI_TEST_ARGS"
cat >/dev/null
${output}
`,
  );
  return { bin, marker, args };
}

function mutationHeaders(token: string, origin?: string): Record<string, string> {
  const headers: Record<string, string> = { "X-Shiori-Token": token };
  if (origin !== undefined) headers.Origin = origin;
  return headers;
}

test("The send API requires both Origin and a CSRF token", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const fake = await fakeJsonProvider(directory, "codex");
  const server = await testServer(t, {
    stateDir,
    env: {
      SHIORI_CODEX_BIN: fake.bin,
      SHIORI_TEST_MARKER: fake.marker,
      SHIORI_TEST_ARGS: fake.args,
    },
  });
  const draft = await store.createDraft({ provider: "codex", prompt: "API send test", cwd: directory });
  const endpoint = `${server.url}/api/threads/${draft.id}/send`;

  const page = await sessionFetch(server, "/");
  assert.equal(page.status, 200);
  const html = await page.text();
  const token = html.match(/<meta name="shiori-token" content="([a-f0-9]{64})">/)?.[1];
  assert.ok(token);
  assert.equal(server.token, token);
  assert.match(page.headers.get("content-security-policy") ?? "", /frame-ancestors 'none'/);
  assert.match(page.headers.get("content-security-policy") ?? "", /script-src 'self'/);
  assert.doesNotMatch(page.headers.get("content-security-policy") ?? "", /script-src 'unsafe-inline'/);
  const appScript = await sessionFetch(server, "/app.js");
  assert.equal(appScript.status, 200);
  assert.ok(!(await appScript.text()).includes(token));
  assert.doesNotMatch(html, /https?:\/\//);
  const listResponse = await sessionFetch(server, "/api/threads");
  assert.equal(listResponse.status, 200);
  assert.ok(!(await listResponse.text()).includes(token));

  const denied: { headers: Record<string, string>; expected: number }[] = [
    { headers: { Origin: server.url }, expected: 403 },
    { headers: mutationHeaders("0".repeat(64), server.url), expected: 403 },
    { headers: mutationHeaders(token, "http://evil.example"), expected: 403 },
    { headers: mutationHeaders(token), expected: 403 },
  ];
  for (const { headers, expected } of denied) {
    const response = await sessionFetch(server, endpoint, { method: "POST", headers });
    assert.equal(response.status, expected);
  }
  assert.equal(await exists(fake.marker), false);
  assert.equal((await store.get(draft.id))?.status, "draft");

  const accepted = await sessionFetch(server, endpoint, {
    method: "POST",
    headers: mutationHeaders(token, server.url),
  });
  assert.equal(accepted.status, 200);
  await waitFor(() => exists(fake.marker));
  await waitFor(async () => (await store.get(draft.id))?.status === "idle");
  const finished = (await store.get(draft.id)) as Thread;
  assert.equal(finished.providerSessionId, "fake-codex-session");
  assert.equal(finished.draft, null);
  assert.equal(finished.turns[0].status, "completed");
  assert.ok(!finished.turns[0].events.some((event) => event.type === "raw"));
  assert.ok(finished.turns[0].events.some((event) => event.type === "text" && event.text === "Codex response"));
  const tool = finished.turns[0].events.find((event) => event.type === "tool");
  assert.equal(tool?.type, "tool");
  if (tool?.type === "tool") {
    assert.equal(tool.output, "ok");
    assert.equal(tool.status, "completed");
  }
});

test("Validate the model in the API, CLI, and saved JSON", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const server = await testServer(t, { stateDir });
  const html = await (await sessionFetch(server, "/")).text();
  const token = html.match(/<meta name="shiori-token" content="([a-f0-9]{64})">/)?.[1];
  assert.ok(token);
  const response = await sessionFetch(server, "/api/drafts", {
    method: "POST",
    headers: { "Content-Type": "application/json", Origin: server.url, "X-Shiori-Token": token },
    body: JSON.stringify({ provider: "pi", model: "--resume", prompt: "Invalid model name" }),
  });
  assert.equal(response.status, 400);

  const cli = await runCli(["draft", "--provider", "pi", "--model", "--resume", "hello"], {
    env: { SHIORI_STATE_DIR: stateDir },
  });
  assert.notEqual(cli.code, 0);
  assert.match(cli.stderr, /Missing value|Invalid model/);

  const store = new ThreadStore(stateDir);
  const valid = await store.createDraft({ provider: "codex", prompt: "valid" });
  const file = path.join(store.threadsDir, `${valid.id}.json`);
  const saved = JSON.parse(await readFile(file, "utf8"));
  saved.model = "--resume";
  await writeFile(file, JSON.stringify(saved));
  assert.equal(await store.get(valid.id), undefined);
  assert.deepEqual(await store.list(), []);
});

test("A failed asynchronous write marks the thread as errored and keeps the server running", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const fake = await fakeJsonProvider(directory, "codex");
  const originalUpdate = store.update.bind(store);
  let updates = 0;
  store.update = async (id, change) => {
    updates += 1;
    if (updates === 2) throw new Error("Temporary disk failure");
    return originalUpdate(id, change);
  };
  const errors: unknown[][] = [];
  const originalError = console.error;
  console.error = (...args: unknown[]) => { errors.push(args); };
  t.after(() => { console.error = originalError; });
  const previousBin = process.env.SHIORI_CODEX_BIN;
  process.env.SHIORI_CODEX_BIN = fake.bin;
  t.after(() => {
    if (previousBin === undefined) delete process.env.SHIORI_CODEX_BIN;
    else process.env.SHIORI_CODEX_BIN = previousBin;
  });
  const manager = new RunnerManager(store);
  t.after(() => manager.close());
  const draft = await store.createDraft({ provider: "codex", prompt: "Write failure", cwd: directory });
  await manager.send(draft.id);
  await waitFor(async () => (await store.get(draft.id))?.status === "error");
  const failed = (await store.get(draft.id)) as Thread;
  assert.equal(failed.turns[0].status, "error");
  assert.ok(failed.turns[0].events.some(
    (event) => event.type === "error" && event.message.includes("Temporary disk failure"),
  ));
  assert.ok(
    errors.some((args) => String(args[0]).includes("Could not save")),
    JSON.stringify(errors),
  );
});

test("The launch secret is single-use and the UI and API require the session cookie", async (t) => {
  const directory = await temporaryDirectory(t);
  const secret = "a".repeat(64);
  const server = await startServer({
    port: 0,
    stateDir: path.join(directory, "state"),
    launchSecret: secret,
  });
  t.after(() => server.close());
  const port = Number(new URL(server.url).port);

  const deniedPage = await fetch(server.url);
  assert.equal(deniedPage.status, 403);
  assert.ok(!(await deniedPage.text()).includes(secret));
  assert.equal((await fetch(`${server.url}/api/threads`)).status, 401);
  assert.equal((await fetch(`${server.url}/launch?s=wrong`)).status, 403);

  const launch = await fetch(server.launchUrl, { redirect: "manual" });
  assert.equal(launch.status, 303);
  assert.equal(launch.headers.get("location"), "/");
  const setCookie = launch.headers.get("set-cookie");
  assert.ok(setCookie);
  assert.match(setCookie, new RegExp(`^shiori_${port}=[a-f0-9]{64}; HttpOnly; SameSite=Strict; Path=/$`));
  const cookie = setCookie.split(";", 1)[0];
  assert.equal((await fetch(server.launchUrl, { redirect: "manual" })).status, 403);

  const page = await fetch(server.url, { headers: { Cookie: cookie } });
  assert.equal(page.status, 200);
  const html = await page.text();
  assert.ok(!html.includes(secret));
  assert.equal((await fetch(`${server.url}/api/threads`, { headers: { Cookie: cookie } })).status, 200);
  assert.equal((await fetch(`${server.url}/api/threads`, { headers: { Cookie: "shiori_" + port + "=forged" } })).status, 401);
});

test("launch-secret-stdin keeps the secret out of output and exits when stdin closes", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const secret = "b".repeat(64);
  const { child, url, cookie, lines } = await startCliServer(t, {
    stateDir,
    launchSecret: secret,
    args: ["--exit-on-stdin-close"],
  });
  assert.equal(lines.length, 1);
  assert.match(url, /^shiori: http:\/\/127\.0\.0\.1:\d+\/$/);
  assert.ok(!lines.join("\n").includes(secret));
  const serverUrl = url.slice("shiori: ".length);
  assert.equal((await fetch(serverUrl, { headers: { Cookie: cookie } })).status, 200);
  child.stdin.end();
  await waitFor(() => child.exitCode !== null || child.signalCode !== null);
  assert.equal(child.exitCode, 0);
  assert.equal(await exists(path.join(stateDir, "server.json")), false);
});

test("serve --port 0 prints a URL with a random port and removes server.json when stdin closes", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const { child, url, cookie, openUrl, lines } = await startCliServer(t, { stateDir, args: ["--exit-on-stdin-close"] });
  assert.match(url, /^shiori: http:\/\/127\.0\.0\.1:\d+\/$/);
  assert.match(lines[1], /^open: http:\/\/127\.0\.0\.1:\d+\/launch\?s=[a-f0-9]{64}$/);
  assert.equal(openUrl, lines[1].slice("open: ".length));
  const serverUrl = url.slice("shiori: ".length);
  const port = Number(new URL(serverUrl).port);
  assert.ok(port > 0);
  assert.equal((await fetch(serverUrl)).status, 403);
  assert.equal((await fetch(serverUrl, { headers: { Cookie: cookie } })).status, 200);

  const serverFile = path.join(stateDir, "server.json");
  const info = JSON.parse(await readFile(serverFile, "utf8"));
  assert.deepEqual(Object.keys(info).sort(), ["pid", "port", "startedAt"]);
  assert.equal(info.pid, child.pid);
  assert.equal(info.port, port);
  assert.equal(typeof info.startedAt, "string");

  child.stdin.end();
  await waitFor(() => child.exitCode !== null || child.signalCode !== null);
  assert.equal(child.exitCode, 0);
  assert.equal(await exists(serverFile), false);
});

test("The server binds only to 127.0.0.1", async (t) => {
  const directory = await temporaryDirectory(t);
  const server = await testServer(t, { stateDir: path.join(directory, "state") });
  const address = server.server.address();
  assert.ok(address && typeof address !== "string");
  assert.equal(address.address, "127.0.0.1");
  assert.equal(address.family, "IPv4");
  assert.equal(address.port, Number(new URL(server.url).port));
});

test("Every GET requires an allowed Host header", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const draft = await store.createDraft({ provider: "pi", prompt: "Host validation" });
  const server = await testServer(t, { stateDir });
  const port = Number(new URL(server.url).port);
  const paths = ["/", "/api/threads", `/api/threads/${draft.id}`, `/api/threads/${draft.id}/events`];
  const getStatus = (requestPath: string, host: string): Promise<number> =>
    new Promise((resolve, reject) => {
      const request = httpRequest(
        { hostname: "127.0.0.1", port, path: requestPath, method: "GET", headers: { Host: host, Cookie: server.cookie } },
        (response) => {
          response.resume();
          response.on("end", () => resolve(response.statusCode ?? 0));
        },
      );
      request.on("error", reject);
      request.end();
    });

  for (const host of ["evil.example", `127.0.0.1:${port + 1}`, `localhost:${port}`, `LOCALHOST:${port}`]) {
    for (const requestPath of paths) {
      const status = await getStatus(requestPath, host);
      assert.equal(status, 403, `${host} ${requestPath}`);
    }
  }
  assert.equal(await getStatus("/", `127.0.0.1:${port}`), 200);

  const statusWithoutHost = await new Promise<number>((resolve, reject) => {
    const socket = connect(port, "127.0.0.1");
    let data = "";
    socket.setEncoding("utf8");
    socket.on("connect", () => socket.write("GET / HTTP/1.1\r\nConnection: close\r\n\r\n"));
    socket.on("data", (chunk: string) => {
      data += chunk;
      const match = data.match(/^HTTP\/1\.1 (\d+)/);
      if (match) {
        resolve(Number(match[1]));
        socket.destroy();
      }
    });
    socket.on("error", reject);
    socket.on("close", () => {
      const match = data.match(/^HTTP\/1\.1 (\d+)/);
      if (match) resolve(Number(match[1]));
    });
  });
  assert.equal(statusWithoutHost, 403);
});

test("Invalid percent encoding returns 400", async (t) => {
  const directory = await temporaryDirectory(t);
  const server = await testServer(t, { stateDir: path.join(directory, "state") });
  const response = await sessionFetch(server, "/api/threads/%E0%A4%A");
  assert.equal(response.status, 400);
});

test("The running server picks up drafts created by the CLI", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const server = await testServer(t, { stateDir });
  const result = await runCli(["draft", "--provider", "agy", "CLI draft"], {
    env: { SHIORI_STATE_DIR: stateDir, SHIORI_PORT: new URL(server.url).port },
  });
  assert.equal(result.code, 0, result.stderr);
  const response = await sessionFetch(server, "/api/threads");
  const threads = (await response.json()) as Thread[];
  assert.equal(threads.length, 1);
  assert.equal(threads[0].draft?.prompt, "CLI draft");
  assert.equal(threads[0].provider, "agy");
});

test("Every state-changing API requires CSRF and Origin", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const server = await testServer(t, { stateDir });
  const token = (await (await sessionFetch(server, "/")).text()).match(
    /<meta name="shiori-token" content="([a-f0-9]{64})">/,
  )?.[1];
  assert.ok(token);
  const draft = await store.createDraft({ provider: "pi", prompt: "Edit test" });
  const requests = [
    { path: "/api/drafts", method: "POST", body: "{}" },
    { path: `/api/threads/${draft.id}/draft`, method: "PUT", body: "{}" },
    { path: `/api/threads/${draft.id}/stop`, method: "POST" },
    { path: `/api/threads/${draft.id}/permission`, method: "POST", body: "{}" },
    { path: `/api/threads/${draft.id}`, method: "DELETE" },
  ];
  for (const request of requests) {
    const response = await sessionFetch(server, request.path, {
      method: request.method,
      headers: { "Content-Type": "application/json", Origin: server.url },
      body: request.body,
    });
    assert.equal(response.status, 403, `${request.method} ${request.path}`);
    const port = new URL(server.url).port;
    for (const source of [
      "http://evil.example",
      "custom://localhost",
      "http://other.localhost",
      `http://localhost:${port}`,
      undefined,
    ]) {
      const headers: Record<string, string> = {
        "Content-Type": "application/json",
        "X-Shiori-Token": token,
      };
      if (source) headers.Origin = source;
      const rejected = await sessionFetch(server, request.path, {
        method: request.method,
        headers,
        body: request.body,
      });
      assert.equal(rejected.status, 403, `${request.method} ${request.path} origin=${source}`);
    }
  }
  assert.ok(await store.get(draft.id));
});

test("Accept a valid Referer and save Pi output", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const fake = await fakeJsonProvider(directory, "pi");
  const server = await testServer(t, {
    stateDir,
    env: {
      SHIORI_PI_BIN: fake.bin,
      SHIORI_TEST_MARKER: fake.marker,
      SHIORI_TEST_ARGS: fake.args,
    },
  });
  const page = await sessionFetch(server, "/");
  const token = (await page.text()).match(/<meta name="shiori-token" content="([a-f0-9]{64})">/)?.[1];
  assert.ok(token);
  const draft = await store.createDraft({ provider: "pi", prompt: "Pi prompt", cwd: directory });
  const response = await sessionFetch(server, `/api/threads/${draft.id}/send`, {
    method: "POST",
    headers: { "X-Shiori-Token": token, Referer: `${server.url}/#/thread/${draft.id}` },
  });
  assert.equal(response.status, 200);
  await waitFor(async () => (await store.get(draft.id))?.status === "idle");
  const finished = (await store.get(draft.id)) as Thread;
  assert.match(finished.providerSessionId ?? "", /^[a-f0-9-]{36}$/);
  assert.ok(!finished.turns[0].events.some((event) => event.type === "raw"));
  assert.equal(
    finished.turns[0].events
      .filter((event) => event.type === "text")
      .map((event) => (event.type === "text" ? event.text : ""))
      .join(""),
    "pi Response",
  );
  const args = await readFile(fake.args, "utf8");
  assert.match(args, /--mode\njson\n-p/);
  assert.ok(args.includes("Pi prompt"));
});

test("Draft creation, updates, and SSE work", async (t) => {
  const directory = await temporaryDirectory(t);
  const server = await testServer(t, { stateDir: path.join(directory, "state") });
  const page = await sessionFetch(server, "/");
  const token = (await page.text()).match(/<meta name="shiori-token" content="([a-f0-9]{64})">/)?.[1];
  assert.ok(token);
  const headers = { ...mutationHeaders(token, server.url), "Content-Type": "application/json" };
  const createdResponse = await sessionFetch(server, "/api/drafts", {
    method: "POST",
    headers,
    body: JSON.stringify({ provider: "codex", model: null, cwd: directory, prompt: "" }),
  });
  assert.equal(createdResponse.status, 201);
  const created = (await createdResponse.json()) as Thread;
  const editedResponse = await sessionFetch(server, `/api/threads/${created.id}/draft`, {
    method: "PUT",
    headers,
    body: JSON.stringify({
      cwd: directory,
      draft: { provider: "pi", model: "model-x", prompt: "After edit" },
    }),
  });
  assert.equal(editedResponse.status, 200);
  const edited = (await editedResponse.json()) as Thread;
  assert.equal(edited.provider, "pi");
  assert.equal(edited.title, "After edit");

  const stream = await sessionFetch(server, `/api/threads/${created.id}/events`);
  assert.equal(stream.status, 200);
  assert.match(stream.headers.get("content-type") ?? "", /text\/event-stream/);
  const reader = stream.body?.getReader();
  assert.ok(reader);
  const first = await reader.read();
  assert.match(new TextDecoder().decode(first.value), /"id":"/);
  await reader.cancel();
});

test("Invalid draft edits return 400 and follow-ups preserve the title", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const server = await testServer(t, { stateDir });
  const page = await sessionFetch(server, "/");
  const token = (await page.text()).match(/<meta name="shiori-token" content="([a-f0-9]{64})">/)?.[1];
  assert.ok(token);
  const headers = { ...mutationHeaders(token, server.url), "Content-Type": "application/json" };
  const draft = await store.createDraft({ provider: "pi", prompt: "First prompt", cwd: directory });
  const endpoint = `${server.url}/api/threads/${draft.id}/draft`;

  const missingWrapper = await sessionFetch(server, endpoint, {
    method: "PUT",
    headers,
    body: JSON.stringify({ prompt: "Without wrapper", provider: "pi" }),
  });
  assert.equal(missingWrapper.status, 400);

  await store.update(draft.id, (thread) => {
    thread.status = "idle";
    thread.draft = null;
    thread.turns.push({
      id: "turn-1",
      prompt: "First prompt",
      sentAt: new Date().toISOString(),
      events: [],
      status: "completed",
    });
  });

  const wrongProvider = await sessionFetch(server, endpoint, {
    method: "PUT",
    headers,
    body: JSON.stringify({ draft: { prompt: "Follow-up", provider: "codex", model: null } }),
  });
  assert.equal(wrongProvider.status, 400);

  const wrongCwd = await sessionFetch(server, endpoint, {
    method: "PUT",
    headers,
    body: JSON.stringify({
      cwd: path.join(directory, "another"),
      draft: { prompt: "Follow-up", provider: "pi", model: null },
    }),
  });
  assert.equal(wrongCwd.status, 400);

  const followUp = await sessionFetch(server, endpoint, {
    method: "PUT",
    headers,
    body: JSON.stringify({ draft: { prompt: "Follow-up prompt", provider: "pi", model: null } }),
  });
  assert.equal(followUp.status, 200);
  const updated = (await followUp.json()) as Thread;
  assert.equal(updated.title, "First prompt");
  assert.equal(updated.draft?.prompt, "Follow-up prompt");
});

test("Server restart marks orphaned running threads as stopped", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const draft = await store.createDraft({ provider: "codex", prompt: "Interrupted run" });
  await store.update(draft.id, (thread) => {
    thread.status = "running";
    thread.turns.push({
      id: "turn-1",
      prompt: "Interrupted run",
      sentAt: new Date().toISOString(),
      events: [],
      status: "running",
    });
  });
  const server = await testServer(t, { stateDir });
  const response = await sessionFetch(server, `/api/threads/${draft.id}`);
  const recovered = (await response.json()) as Thread;
  assert.equal(recovered.status, "stopped");
  assert.equal(recovered.turns[0].status, "stopped");
});

test("Server restart stops threads waiting for permission and records the reason", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const draft = await store.createDraft({ provider: "agy", prompt: "Restart while awaiting permission" });
  await store.update(draft.id, (thread) => {
    thread.status = "waiting_permission";
    thread.turns.push({
      id: "turn-1",
      prompt: "Restart while awaiting permission",
      sentAt: new Date().toISOString(),
      status: "running",
      events: [{
        type: "permission",
        requestId: "permission-1",
        title: "Confirm",
        options: [{ optionId: "allow", name: "Allow" }],
      }],
    });
  });
  await testServer(t, { stateDir });
  const recovered = await store.get(draft.id);
  assert.equal(recovered?.status, "stopped");
  assert.equal(recovered?.turns[0].status, "stopped");
  const permission = recovered?.turns[0].events.find((event) => event.type === "permission");
  assert.equal(permission?.type, "permission");
  if (permission?.type === "permission") assert.equal(permission.decision, "cancelled");
  assert.ok(recovered?.turns[0].events.some(
    (event) => event.type === "raw" && event.line.includes("the runner exited"),
  ));
});

test("Server shutdown keeps server.json belonging to another process", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const other = { pid: process.pid + 1, port: 45678, startedAt: new Date().toISOString() };
  await store.publishServer(other);
  await store.clearServer(process.pid);
  assert.deepEqual(JSON.parse(await readFile(path.join(stateDir, "server.json"), "utf8")), other);
});

test("Running threads cannot be deleted", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const slow = path.join(directory, "slow-provider");
  await writeExecutable(slow, "#!/bin/sh\ncat >/dev/null\nsleep 30\n");
  const server = await testServer(t, { stateDir, env: { SHIORI_CODEX_BIN: slow } });
  const page = await sessionFetch(server, "/");
  const token = (await page.text()).match(/<meta name="shiori-token" content="([a-f0-9]{64})">/)?.[1];
  assert.ok(token);
  const draft = await store.createDraft({ provider: "codex", prompt: "Long-running task", cwd: directory });
  const headers = mutationHeaders(token, server.url);
  assert.equal(
    (await sessionFetch(server, `/api/threads/${draft.id}/send`, { method: "POST", headers })).status,
    200,
  );
  const deleted = await sessionFetch(server, `/api/threads/${draft.id}`, { method: "DELETE", headers });
  assert.equal(deleted.status, 409);
  assert.equal((await sessionFetch(server, `/api/threads/${draft.id}/stop`, { method: "POST", headers })).status, 200);
  await waitFor(async () => (await store.get(draft.id))?.status === "stopped");
});

test("Concurrent sends return 409 and launch the provider once", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const slow = path.join(directory, "slow-provider");
  const marker = path.join(directory, "started");
  await writeExecutable(slow, `#!/bin/sh\n: > "$SHIORI_TEST_MARKER"\ncat >/dev/null\nsleep 30\n`);
  const server = await testServer(t, {
    stateDir,
    env: { SHIORI_CODEX_BIN: slow, SHIORI_TEST_MARKER: marker },
  });
  const token = (await (await sessionFetch(server, "/")).text()).match(
    /<meta name="shiori-token" content="([a-f0-9]{64})">/,
  )?.[1];
  assert.ok(token);
  const draft = await store.createDraft({ provider: "codex", prompt: "Duplicate send", cwd: directory });
  const headers = mutationHeaders(token, server.url);
  const responses = await Promise.all([
    sessionFetch(server, `/api/threads/${draft.id}/send`, { method: "POST", headers }),
    sessionFetch(server, `/api/threads/${draft.id}/send`, { method: "POST", headers }),
  ]);
  assert.deepEqual(responses.map((response) => response.status).sort(), [200, 409]);
  await waitFor(() => exists(marker));
  await sessionFetch(server, `/api/threads/${draft.id}/stop`, { method: "POST", headers });
});

test("Save unexpected provider exits as thread errors", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const failing = path.join(directory, "failing-provider");
  await writeExecutable(failing, "#!/bin/sh\ncat >/dev/null\necho 'provider failed' >&2\nexit 7\n");
  const server = await testServer(t, { stateDir, env: { SHIORI_CODEX_BIN: failing } });
  const token = (await (await sessionFetch(server, "/")).text()).match(
    /<meta name="shiori-token" content="([a-f0-9]{64})">/,
  )?.[1];
  assert.ok(token);
  const draft = await store.createDraft({ provider: "codex", prompt: "Unexpected exit", cwd: directory });
  await sessionFetch(server, `/api/threads/${draft.id}/send`, {
    method: "POST",
    headers: mutationHeaders(token, server.url),
  });
  await waitFor(async () => (await store.get(draft.id))?.status === "error");
  const failed = (await store.get(draft.id)) as Thread;
  assert.equal(failed.turns[0].status, "error");
  assert.ok(failed.turns[0].events.some(
    (event) => event.type === "error" && event.message.includes("provider failed"),
  ));
});

test("SSE keepalive stops when the connection or server closes", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const draft = await store.createDraft({ provider: "pi", prompt: "SSE" });
  const server = await testServer(t, { stateDir });
  const originalSetInterval = globalThis.setInterval;
  const originalClearInterval = globalThis.clearInterval;
  const keepAlives = new Set<NodeJS.Timeout>();
  const cleared = new Set<NodeJS.Timeout>();
  globalThis.setInterval = ((...args: Parameters<typeof setInterval>) => {
    const timer = originalSetInterval(...args);
    if (args[1] === 15_000) keepAlives.add(timer);
    return timer;
  }) as typeof setInterval;
  globalThis.clearInterval = ((timer: NodeJS.Timeout) => {
    if (keepAlives.has(timer)) cleared.add(timer);
    originalClearInterval(timer);
  }) as typeof clearInterval;
  t.after(() => {
    globalThis.setInterval = originalSetInterval;
    globalThis.clearInterval = originalClearInterval;
  });

  const first = await sessionFetch(server, `/api/threads/${draft.id}/events`);
  const firstReader = first.body!.getReader();
  await firstReader.read();
  assert.equal(keepAlives.size, 1);
  await firstReader.cancel();
  await waitFor(() => cleared.size === 1);

  const second = await sessionFetch(server, `/api/threads/${draft.id}/events`);
  const secondReader = second.body!.getReader();
  await secondReader.read();
  assert.equal(keepAlives.size, 2);
  await server.close();
  assert.equal(cleared.size, 2);
  await secondReader.cancel();
});

test("Concurrent sends from different stores create one turn and launch one provider", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const marker = path.join(directory, "started");
  const bin = path.join(directory, "fake-codex");
  await writeExecutable(bin, `#!/bin/sh\nprintf 'started\\n' >> "${marker}"\ncat >/dev/null\n`);
  const previousBin = process.env.SHIORI_CODEX_BIN;
  process.env.SHIORI_CODEX_BIN = bin;
  t.after(() => {
    if (previousBin === undefined) delete process.env.SHIORI_CODEX_BIN;
    else process.env.SHIORI_CODEX_BIN = previousBin;
  });

  const stores = [new ThreadStore(stateDir), new ThreadStore(stateDir)];
  const draft = await stores[0].createDraft({ provider: "codex", prompt: "Conflict", cwd: directory });
  const ready = Promise.withResolvers<void>();
  let claims = 0;
  for (const store of stores) {
    const update = store.update.bind(store);
    store.update = async (id, change) => {
      if (claims < 2) {
        if (++claims === 2) ready.resolve();
        await ready.promise;
      }
      return update(id, change);
    };
  }
  const runners = stores.map((store) => new RunnerManager(store));
  t.after(() => Promise.all(runners.map((runner) => runner.close())));
  const results = await Promise.allSettled([
    runners[0].send(draft.id, draft.updatedAt),
    runners[1].send(draft.id),
  ]);
  assert.equal(results.filter((result) => result.status === "fulfilled").length, 1);
  assert.ok(results.some((result) => result.status === "rejected" && result.reason.status === 409));
  await Promise.all(runners.map((runner) => runner.wait(draft.id)));
  const completed = await stores[0].get(draft.id);
  assert.equal(completed?.turns.length, 1);
  assert.equal(completed?.turns[0].status, "completed");
  assert.equal(await readFile(marker, "utf8"), "started\n");
});

test("Concurrent DELETE and send cannot restore a deleted thread", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const slow = path.join(directory, "slow-provider");
  await writeExecutable(slow, "#!/bin/sh\ncat >/dev/null\nsleep 30\n");
  const server = await testServer(t, { stateDir, env: { SHIORI_CODEX_BIN: slow } });
  const token = (await (await sessionFetch(server, "/")).text()).match(
    /<meta name="shiori-token" content="([a-f0-9]{64})">/,
  )?.[1];
  assert.ok(token);
  const draft = await store.createDraft({ provider: "codex", prompt: "Concurrent deletion", cwd: directory });
  const headers = mutationHeaders(token, server.url);
  const [sent, deleted] = await Promise.all([
    sessionFetch(server, `/api/threads/${draft.id}/send`, { method: "POST", headers }),
    sessionFetch(server, `/api/threads/${draft.id}`, { method: "DELETE", headers }),
  ]);
  assert.ok(
    (sent.status === 200 && deleted.status === 409) ||
      (sent.status === 404 && deleted.status === 204),
    `send=${sent.status} delete=${deleted.status}`,
  );
  await new Promise((resolve) => setTimeout(resolve, 100));
  const remaining = await store.get(draft.id);
  if (remaining) {
    assert.equal(remaining.status, "running");
    await sessionFetch(server, `/api/threads/${draft.id}/stop`, { method: "POST", headers });
  } else {
    assert.equal(await store.get(draft.id), undefined);
  }
});

test("The draft API saves blank prompts and rejects sending them", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const marker = path.join(directory, "started");
  const fake = await createMarkerBinary(directory, "fake", marker);
  const server = await testServer(t, {
    stateDir,
    env: { SHIORI_CODEX_BIN: fake, SHIORI_TEST_MARKER: marker },
  });
  const store = new ThreadStore(stateDir);
  const draft = await store.createDraft({ provider: "codex", prompt: "" });
  const page = await sessionFetch(server, "/");
  const token = (await page.text()).match(/<meta name="shiori-token" content="([a-f0-9]{64})">/)?.[1];
  assert.ok(token);
  const response = await sessionFetch(server, `/api/threads/${draft.id}/send`, {
    method: "POST",
    headers: mutationHeaders(token, server.url),
  });
  assert.equal(response.status, 400);
  assert.equal(await exists(marker), false);
});

test("Only the authenticated UI can change permission mode", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const server = await testServer(t, { stateDir });
  const page = await sessionFetch(server, "/");
  const token = (await page.text()).match(/<meta name="shiori-token" content="([a-f0-9]{64})">/)?.[1];
  assert.ok(token);
  const headers = mutationHeaders(token, server.url);

  const rejectedCreate = await sessionFetch(server, "/api/drafts", {
    method: "POST",
    headers,
    body: JSON.stringify({ provider: "agy", prompt: "test", permissionMode: "allow_all" }),
  });
  assert.equal(rejectedCreate.status, 400);

  const cliRejected = await runCli(
    ["draft", "--provider", "agy", "--permission-mode", "allow_all", "test"],
    { env: { SHIORI_STATE_DIR: stateDir } },
  );
  assert.notEqual(cliRejected.code, 0);

  const created = (await (
    await sessionFetch(server, "/api/drafts", {
      method: "POST",
      headers,
      body: JSON.stringify({ provider: "agy", prompt: "test" }),
    })
  ).json()) as Thread;
  assert.equal(created.permissionMode, "read_only");

  const rejectedDraftPut = await sessionFetch(server, `/api/threads/${created.id}/draft`, {
    method: "PUT",
    headers,
    body: JSON.stringify({
      draft: { prompt: "updated", provider: "agy", model: null },
      permissionMode: "allow_all",
    }),
  });
  assert.equal(rejectedDraftPut.status, 400);

  const unauthenticated = await fetch(`${server.url}/api/threads/${created.id}/permission-mode`, {
    method: "PUT",
    headers,
    body: JSON.stringify({ permissionMode: "allow_all" }),
  });
  assert.equal(unauthenticated.status, 401);

  const noCsrf = await sessionFetch(server, `/api/threads/${created.id}/permission-mode`, {
    method: "PUT",
    headers: { "Content-Type": "application/json", Origin: server.url },
    body: JSON.stringify({ permissionMode: "allow_all" }),
  });
  assert.equal(noCsrf.status, 403);

  const invalidMode = await sessionFetch(server, `/api/threads/${created.id}/permission-mode`, {
    method: "PUT",
    headers,
    body: JSON.stringify({ permissionMode: "invalid" }),
  });
  assert.equal(invalidMode.status, 400);

  const updated = await sessionFetch(server, `/api/threads/${created.id}/permission-mode`, {
    method: "PUT",
    headers,
    body: JSON.stringify({ permissionMode: "ask" }),
  });
  assert.equal(updated.status, 200);
  assert.equal(((await updated.json()) as Thread).permissionMode, "ask");
});

test("Trim cwd and reject sends from missing working directories with 400", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const server = await testServer(t, { stateDir });
  const page = await sessionFetch(server, "/");
  const token = (await page.text()).match(/<meta name="shiori-token" content="([a-f0-9]{64})">/)?.[1];
  assert.ok(token);
  const headers = mutationHeaders(token, server.url);

  const created = (await (
    await sessionFetch(server, "/api/drafts", {
      method: "POST",
      headers,
      body: JSON.stringify({ provider: "agy", prompt: "cwd test", cwd: directory }),
    })
  ).json()) as Thread;

  const trimmed = await sessionFetch(server, `/api/threads/${created.id}/draft`, {
    method: "PUT",
    headers,
    body: JSON.stringify({
      cwd: `  ${directory}  `,
      draft: { prompt: "cwd test", provider: "agy", model: null },
    }),
  });
  assert.equal(trimmed.status, 200);
  assert.equal(((await trimmed.json()) as Thread).cwd, directory);

  const missingDir = path.join(directory, "missing-dir");
  await sessionFetch(server, `/api/threads/${created.id}/draft`, {
    method: "PUT",
    headers,
    body: JSON.stringify({
      cwd: missingDir,
      draft: { prompt: "cwd test", provider: "agy", model: null },
    }),
  });
  const sendMissing = await sessionFetch(server, `/api/threads/${created.id}/send`, {
    method: "POST",
    headers,
  });
  assert.equal(sendMissing.status, 400);
  const body = (await sendMissing.json()) as { error: string };
  assert.match(body.error, /Working directory does not exist/);
});

test("Project, quota, and model APIs work and require CSRF for mutations", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const fakeQuota = path.join(directory, "fake-quota");
  await writeExecutable(
    fakeQuota,
    '#!/bin/sh\nprintf \'[{"tool":"codex","window":"5h","remaining":82.5,"reset":"2026-11-25T15:00:00+09:00","note":"live","time_left":60.0}]\\n\'\n',
  );
  const fakeAgy = path.join(directory, "fake-agy-models");
  await writeExecutable(
    fakeAgy,
    '#!/bin/sh\nprintf "gemini-4-neon-medium\\tGemini 4 Neon (Medium)\\n"\n',
  );
  const fakePi = path.join(directory, "fake-pi-models");
  await writeExecutable(
    fakePi,
    '#!/bin/sh\nprintf "provider model\\nopenai-codex gpt-6.1-sol\\nopencode-go glm-5.3\\n"\n',
  );
  const server = await testServer(t, {
    stateDir,
    env: {
      SHIORI_QUOTA_BIN: fakeQuota,
      SHIORI_AGY_BIN: fakeAgy,
      SHIORI_PI_BIN: fakePi,
    },
  });
  const page = await sessionFetch(server, "/");
  const token = (await page.text()).match(/<meta name="shiori-token" content="([a-f0-9]{64})">/)?.[1];
  assert.ok(token);
  const headers = mutationHeaders(token, server.url);

  const quotaRes = await sessionFetch(server, "/api/quota");
  assert.equal(quotaRes.status, 200);
  const quotaBody = (await quotaRes.json()) as { rows: { tool: string; remaining: number }[] };
  assert.equal(quotaBody.rows[0].tool, "codex");
  assert.equal(quotaBody.rows[0].remaining, 82.5);

  const modelsRes = await sessionFetch(server, "/api/models");
  assert.equal(modelsRes.status, 200);
  const modelsBody = (await modelsRes.json()) as {
    codex: { id: string }[];
    pi: { id: string }[];
    agy: { id: string }[];
  };
  assert.equal(modelsBody.agy[0].id, "gemini-4-neon-medium");
  assert.equal(modelsBody.codex[0].id, "gpt-6.1-sol");
  assert.equal(modelsBody.pi.length, 2);

  await writeExecutable(fakePi, "#!/bin/sh\nexit 1\n");
  const refreshedModels = await sessionFetch(server, "/api/models?refresh=1");
  assert.equal(refreshedModels.status, 200);
  assert.deepEqual((await refreshedModels.json()).codex, []);

  const noCsrf = await sessionFetch(server, "/api/projects", {
    method: "POST",
    headers: { "Content-Type": "application/json", Origin: server.url },
    body: JSON.stringify({ cwd: directory }),
  });
  assert.equal(noCsrf.status, 403);

  const createdRes = await sessionFetch(server, "/api/projects", {
    method: "POST",
    headers,
    body: JSON.stringify({
      cwd: directory,
      name: "Test project",
      defaultProvider: "codex",
      defaultModel: "gpt-6.1-sol",
      defaultEffort: "high",
      defaultFast: true,
      defaultPermissionMode: "ask",
    }),
  });
  assert.equal(createdRes.status, 201);
  const project = (await createdRes.json()) as {
    id: string;
    name: string;
    cwd: string;
    defaultProvider: string;
  };
  assert.equal(project.name, "Test project");
  assert.equal(project.cwd, directory);
  assert.equal(project.defaultProvider, "codex");

  const updatedProjectRes = await sessionFetch(server, `/api/projects/${project.id}`, {
    method: "PUT",
    headers,
    body: JSON.stringify({ name: "Updated project", defaultEffort: "medium" }),
  });
  assert.equal(updatedProjectRes.status, 200);
  assert.equal(((await updatedProjectRes.json()) as { name: string }).name, "Updated project");

  const draftFromProjectRes = await sessionFetch(server, "/api/drafts", {
    method: "POST",
    headers,
    body: JSON.stringify({ provider: "agy", projectId: project.id, prompt: "Project defaults test" }),
  });
  assert.equal(draftFromProjectRes.status, 201);
  const draftFromProject = (await draftFromProjectRes.json()) as Thread;
  assert.equal(draftFromProject.provider, "codex");
  assert.equal(draftFromProject.model, "gpt-6.1-sol");
  assert.equal(draftFromProject.effort, "medium");
  assert.equal(draftFromProject.fast, true);
  assert.equal(draftFromProject.permissionMode, "ask");

  const listProjects = (await (await sessionFetch(server, "/api/projects")).json()) as { id: string }[];
  assert.equal(listProjects.length, 1);

  const deleted = await sessionFetch(server, `/api/projects/${project.id}`, {
    method: "DELETE",
    headers,
  });
  assert.equal(deleted.status, 204);
  assert.deepEqual(await (await sessionFetch(server, "/api/projects")).json(), []);
});

test("Threads can be archived and restored, reject sends while archived, and expire automatically", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const server = await testServer(t, { stateDir });
  const page = await sessionFetch(server, "/");
  const token = (await page.text()).match(/<meta name="shiori-token" content="([a-f0-9]{64})">/)?.[1];
  assert.ok(token);
  const headers = mutationHeaders(token, server.url);

  const created = (await (
    await sessionFetch(server, "/api/drafts", {
      method: "POST",
      headers,
      body: JSON.stringify({ provider: "agy", cwd: directory, prompt: "Archive me" }),
    })
  ).json()) as Thread;

  // Archive
  const archivedRes = await sessionFetch(server, `/api/threads/${created.id}/archive`, {
    method: "POST",
    headers,
  });
  assert.equal(archivedRes.status, 200);
  const archived = (await archivedRes.json()) as Thread;
  assert.equal(typeof archived.archivedAt, "string");

  // Archived threads are readable and reject sends with 409.
  const getArchived = await sessionFetch(server, `/api/threads/${created.id}`);
  assert.equal(getArchived.status, 200);
  const sendArchived = await sessionFetch(server, `/api/threads/${created.id}/send`, {
    method: "POST",
    headers,
  });
  assert.equal(sendArchived.status, 409);

  // Restore
  const restoredRes = await sessionFetch(server, `/api/threads/${created.id}/unarchive`, {
    method: "POST",
    headers,
  });
  assert.equal(restoredRes.status, 200);
  assert.equal(((await restoredRes.json()) as Thread).archivedAt, null);

  // Only the 31-day-old archive expires. The one-day-old archive remains.
  const store = new ThreadStore(stateDir);
  const recent = await store.createDraft({ provider: "agy", cwd: directory, prompt: "New archive" });
  const now = Date.now();
  await store.update(created.id, (item) => {
    item.archivedAt = new Date(now - 31 * 86_400_000).toISOString();
  });
  await store.update(recent.id, (item) => {
    item.archivedAt = new Date(now - 1 * 86_400_000).toISOString();
  });
  const purged = await store.purgeExpiredArchives(now, 30);
  assert.deepEqual(purged, [created.id]);
  assert.equal(await store.get(created.id), undefined);
  assert.ok(await store.get(recent.id));
});

test("Project additionalDirs are validated, deduplicated, and copied to drafts", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const mainDir = path.join(directory, "main");
  const extraA = path.join(directory, "extra-a");
  const extraB = path.join(directory, "extra-b");
  await mkdir(mainDir);
  await mkdir(extraA);
  await mkdir(extraB);

  const server = await testServer(t, { stateDir });
  const token = (await (await sessionFetch(server, "/")).text()).match(
    /<meta name="shiori-token" content="([a-f0-9]{64})">/,
  )?.[1];
  assert.ok(token);
  const headers = mutationHeaders(token, server.url);

  // A missing additional directory returns 400.
  const invalidRes = await sessionFetch(server, "/api/projects", {
    method: "POST",
    headers,
    body: JSON.stringify({
      cwd: mainDir,
      additionalDirs: [path.join(directory, "does-not-exist")],
    }),
  });
  assert.equal(invalidRes.status, 400);

  // The main directory and duplicate paths are excluded.
  const createdRes = await sessionFetch(server, "/api/projects", {
    method: "POST",
    headers,
    body: JSON.stringify({
      cwd: mainDir,
      additionalDirs: [mainDir, extraA, extraA, extraB],
      defaultProvider: "codex",
    }),
  });
  assert.equal(createdRes.status, 201);
  const project = (await createdRes.json()) as { id: string; additionalDirs?: string[] };
  assert.deepEqual(project.additionalDirs, [extraA, extraB]);

  // A new draft inherits additionalDirs from its project.
  const draftRes = await sessionFetch(server, "/api/drafts", {
    method: "POST",
    headers,
    body: JSON.stringify({ provider: "agy", projectId: project.id, prompt: "Multiple directories" }),
  });
  assert.equal(draftRes.status, 201);
  const draft = (await draftRes.json()) as Thread;
  assert.deepEqual(draft.additionalDirs, [extraA, extraB]);

  // An update can clear the additional directories.
  const clearedRes = await sessionFetch(server, `/api/projects/${project.id}`, {
    method: "PUT",
    headers,
    body: JSON.stringify({ additionalDirs: [] }),
  });
  assert.equal(clearedRes.status, 200);
  const cleared = (await clearedRes.json()) as { additionalDirs?: string[] };
  assert.deepEqual(cleared.additionalDirs ?? [], []);
});

test("CLI projects, draft --project, and show preserve the default permission mode", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const mainDir = path.join(directory, "repo-main");
  const extraDir = path.join(directory, "repo-extra");
  await mkdir(mainDir);
  await mkdir(extraDir);

  const store = new ThreadStore(stateDir);
  await store.init();
  const project = await store.addProject({
    name: "my-proj",
    cwd: mainDir,
    additionalDirs: [extraDir],
    defaultProvider: "codex",
    defaultModel: "gpt-6.1-sol",
    defaultEffort: "high",
    defaultFast: true,
    defaultPermissionMode: "allow_all",
  });

  // List projects as TSV and JSON.
  const listRes = await runCli(["projects"], { env: { SHIORI_STATE_DIR: stateDir } });
  assert.equal(listRes.code, 0, listRes.stderr);
  assert.match(listRes.stdout, new RegExp(`${project.id}\\tmy-proj\\t`));
  assert.match(listRes.stdout, new RegExp(extraDir.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));

  const jsonRes = await runCli(["projects", "--json"], { env: { SHIORI_STATE_DIR: stateDir } });
  assert.equal(jsonRes.code, 0, jsonRes.stderr);
  const parsedProjects = JSON.parse(jsonRes.stdout) as { id: string; name: string }[];
  assert.equal(parsedProjects.length, 1);
  assert.equal(parsedProjects[0].id, project.id);

  // draft --project applies project settings and keeps permissionMode at read_only.
  const draftRes = await runCli(["draft", "--project", "my-proj", "GrokBot instruction"], {
    env: { SHIORI_STATE_DIR: stateDir },
  });
  assert.equal(draftRes.code, 0, draftRes.stderr);
  const idMatch = draftRes.stdout.trim().match(/\/#\/thread\/([a-zA-Z0-9_-]+)$/);
  assert.ok(idMatch, draftRes.stdout);
  const threadId = idMatch[1];

  const created = await store.get(threadId);
  assert.ok(created);
  assert.equal(created.provider, "codex");
  assert.equal(created.model, "gpt-6.1-sol");
  assert.equal(created.effort, "high");
  assert.equal(created.fast, true);
  assert.equal(created.cwd, mainDir);
  assert.deepEqual(created.additionalDirs, [extraDir]);
  assert.equal(created.permissionMode, "read_only");
  assert.equal(created.draft?.prompt, "GrokBot instruction");

  // show returns the draft prompt when there are no turns.
  const showDraftRes = await runCli(["show", threadId], { env: { SHIORI_STATE_DIR: stateDir } });
  assert.equal(showDraftRes.code, 0, showDraftRes.stderr);
  assert.equal(showDraftRes.stdout.trim(), "GrokBot instruction");

  // Add completed turns and check default, --all, and --json output from show.
  await store.update(threadId, (item) => {
    item.turns.push(
      {
        id: "turn-1",
        prompt: "First question",
        sentAt: "2026-11-26T00:00:00.000Z",
        status: "completed",
        events: [{ type: "text", text: "First answer" }],
      },
      {
        id: "turn-2",
        prompt: "Second question",
        sentAt: "2026-11-26T00:01:00.000Z",
        status: "completed",
        events: [
          { type: "text", text: "Final" },
          { type: "text", text: " answer." },
        ],
      },
    );
    item.status = "idle";
  });

  const showLast = await runCli(["show", threadId], { env: { SHIORI_STATE_DIR: stateDir } });
  assert.equal(showLast.code, 0, showLast.stderr);
  assert.equal(showLast.stdout.trim(), "Final answer.");

  const showAll = await runCli(["show", threadId, "--all"], { env: { SHIORI_STATE_DIR: stateDir } });
  assert.equal(showAll.code, 0, showAll.stderr);
  assert.match(showAll.stdout, /First answer/);
  assert.match(showAll.stdout, /Final answer./);

  const showJson = await runCli(["show", threadId, "--json"], { env: { SHIORI_STATE_DIR: stateDir } });
  assert.equal(showJson.code, 0, showJson.stderr);
  assert.equal((JSON.parse(showJson.stdout) as Thread).turns.length, 2);
});

test("Quota builds the Go helper separately and removes it after execution", async (t) => {
  const directory = await temporaryDirectory(t);
  const marker = path.join(directory, "output");
  await writeExecutable(path.join(directory, "go"), `#!/bin/sh
[ "$1" = build ] && [ "$2" = -o ] && [ "$4" = ./cmd/ai-quota ] || exit 1
printf %s "$3" > "$BUILD_MARKER"
cat > "$3" <<'SCRIPT'
#!/bin/sh
[ "$1" = --json ] && echo '[]'
SCRIPT
chmod +x "$3"
`);
  const server = await testServer(t, {
    stateDir: path.join(directory, "state"),
    env: { SHIORI_QUOTA_BIN: undefined, PATH: `${directory}:${process.env.PATH}`, BUILD_MARKER: marker },
  });
  const response = await sessionFetch(server, "/api/quota");
  assert.equal(response.status, 200);
  assert.equal(await exists(await readFile(marker, "utf8")), false);
});

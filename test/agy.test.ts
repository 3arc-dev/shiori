import assert from "node:assert/strict";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import test from "node:test";
import { ThreadStore } from "../src/state.ts";
import { RunnerManager } from "../src/runtime.ts";
import type { PermissionEvent, Thread } from "../src/types.ts";
import { createFakeAgy, processAlive, sessionFetch, temporaryDirectory, testServer, waitFor, writeExecutable } from "./helpers.ts";

async function tokenFor(server: Awaited<ReturnType<typeof testServer>>): Promise<string> {
  const html = await (await sessionFetch(server, "/")).text();
  const token = html.match(/<meta name="shiori-token" content="([a-f0-9]{64})">/)?.[1];
  assert.ok(token);
  return token;
}

function setTestEnv(t: Parameters<typeof temporaryDirectory>[0], values: Record<string, string>): void {
  const previous = new Map<string, string | undefined>();
  for (const [key, value] of Object.entries(values)) {
    previous.set(key, process.env[key]);
    process.env[key] = value;
  }
  t.after(() => {
    for (const [key, value] of previous) {
      if (value === undefined) delete process.env[key];
      else process.env[key] = value;
    }
  });
}

async function traceLines(file: string): Promise<Record<string, unknown>[]> {
  try {
    const text = await readFile(file, "utf8");
    return text.trim().split("\n").filter(Boolean).map((line) => JSON.parse(line));
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === "ENOENT") return [];
    throw error;
  }
}

test("Permission requests from the fake ACP server wait for an answer", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const fake = await createFakeAgy(t, directory);
  const server = await testServer(t, {
    stateDir,
    env: { SHIORI_AGY_BIN: fake.bin, SHIORI_TEST_TRACE: fake.trace },
  });
  const token = await tokenFor(server);
  const headers = {
    "X-Shiori-Token": token,
    Origin: server.url,
    "Content-Type": "application/json",
  };
  const draft = await store.createDraft({
    provider: "agy",
    model: "model-x",
    cwd: directory,
    prompt: "ACP test",
  });
  assert.equal(
    (await sessionFetch(server, `/api/threads/${draft.id}/send`, { method: "POST", headers })).status,
    200,
  );
  await waitFor(async () => (await store.get(draft.id))?.status === "waiting_permission");
  const waiting = (await store.get(draft.id)) as Thread;
  const permission = waiting.turns[0].events.find(
    (event): event is PermissionEvent => event.type === "permission",
  );
  assert.ok(permission);
  assert.equal(permission.requestId, "permission-1");
  assert.equal(permission.decision, undefined);
  assert.deepEqual(permission.options.map((option) => option.optionId), ["allow", "reject"]);
  assert.equal(
    waiting.turns[0].events
      .filter((event) => event.type === "text")
      .map((event) => (event.type === "text" ? event.text : ""))
      .join(""),
    "ACP Response",
  );
  const tool = waiting.turns[0].events.find((event) => event.type === "tool");
  assert.equal(tool?.type, "tool");
  if (tool?.type === "tool") assert.equal(tool.output, "ok");

  for (const body of [
    { outcome: { outcome: "selected", optionId: "allow" } },
    { requestId: "other", outcome: { outcome: "selected", optionId: "allow" } },
    { requestId: "permission-1", outcome: { outcome: "selected", optionId: "unknown" } },
  ]) {
    const rejected = await sessionFetch(server, `/api/threads/${draft.id}/permission`, {
      method: "POST",
      headers,
      body: JSON.stringify(body),
    });
    assert.equal(rejected.status, 400);
  }
  assert.ok(!(await traceLines(fake.trace)).some((line) => line.id === 77));

  const before = await traceLines(fake.trace);
  assert.deepEqual(
    before.filter((line) => typeof line.method === "string").map((line) => line.method),
    ["initialize", "session/new", "session/set_model", "session/prompt"],
  );
  assert.ok(!before.some((line) => line.id === 77));
  const unsupported = before.find((line) => line.id === 9001 && line.error);
  assert.equal((unsupported?.error as Record<string, unknown>).code, -32601);

  const response = await sessionFetch(server, `/api/threads/${draft.id}/permission`, {
    method: "POST",
    headers,
    body: JSON.stringify({ requestId: "permission-1", outcome: { outcome: "selected", optionId: "allow" } }),
  });
  assert.equal(response.status, 200);
  await waitFor(async () => (await store.get(draft.id))?.status === "idle");
  const finished = (await store.get(draft.id)) as Thread;
  assert.equal(finished.providerSessionId, "fake-agy-session");
  const answered = finished.turns[0].events.find(
    (event): event is PermissionEvent => event.type === "permission",
  );
  assert.equal(answered?.decision, "allow");
  const after = await traceLines(fake.trace);
  const answer = after.find((line) => line.id === 77);
  assert.deepEqual(answer?.result, { outcome: { outcome: "selected", optionId: "allow" } });
});

test("Answer each pending permission request by its own requestId", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const fake = await createFakeAgy(t, directory, { permissionCount: 2 });
  const server = await testServer(t, {
    stateDir,
    env: { SHIORI_AGY_BIN: fake.bin, SHIORI_TEST_TRACE: fake.trace },
  });
  const token = await tokenFor(server);
  const headers = { "X-Shiori-Token": token, Origin: server.url, "Content-Type": "application/json" };
  const draft = await store.createDraft({ provider: "agy", cwd: directory, prompt: "Multiple permission requests" });
  await sessionFetch(server, `/api/threads/${draft.id}/send`, { method: "POST", headers });
  await waitFor(async () =>
    (await store.get(draft.id))?.turns[0].events.filter((event) => event.type === "permission").length === 2,
  );

  for (const [requestId, optionId, rpcId] of [
    ["permission-2", "reject", 78],
    ["permission-1", "allow", 77],
  ] as const) {
    const response = await sessionFetch(server, `/api/threads/${draft.id}/permission`, {
      method: "POST",
      headers,
      body: JSON.stringify({ requestId, outcome: { outcome: "selected", optionId } }),
    });
    assert.equal(response.status, 200);
    const answer = (await traceLines(fake.trace)).find((line) => line.id === rpcId);
    assert.deepEqual(answer?.result, { outcome: { outcome: "selected", optionId } });
  }
  await waitFor(async () => (await store.get(draft.id))?.status === "idle");
  const permissions = (await store.get(draft.id))?.turns[0].events.filter(
    (event): event is PermissionEvent => event.type === "permission",
  );
  assert.deepEqual(permissions?.map((event) => [event.requestId, event.decision]), [
    ["permission-1", "allow"],
    ["permission-2", "reject"],
  ]);
});

test("agy follow-ups reuse the ACP process and session", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const fake = await createFakeAgy(t, directory);
  const server = await testServer(t, {
    stateDir,
    env: { SHIORI_AGY_BIN: fake.bin, SHIORI_TEST_TRACE: fake.trace },
  });
  const token = await tokenFor(server);
  const headers = { "X-Shiori-Token": token, Origin: server.url, "Content-Type": "application/json" };
  let thread = await store.createDraft({ provider: "agy", cwd: directory, prompt: "First" });
  for (const prompt of ["First", "Second"]) {
    if (prompt === "Second") {
      thread = await store.createDraft({
        provider: "agy",
        cwd: directory,
        prompt,
        threadId: thread.id,
      });
    }
    assert.equal(
      (await sessionFetch(server, `/api/threads/${thread.id}/send`, { method: "POST", headers })).status,
      200,
    );
    await waitFor(async () => (await store.get(thread.id))?.status === "waiting_permission");
    assert.equal(
      (
        await sessionFetch(server, `/api/threads/${thread.id}/permission`, {
          method: "POST",
          headers,
          body: JSON.stringify({ requestId: "permission-1", outcome: { outcome: "selected", optionId: "allow" } }),
        })
      ).status,
      200,
    );
    await waitFor(async () => (await store.get(thread.id))?.status === "idle");
  }
  const lines = await traceLines(fake.trace);
  assert.equal(lines.filter((line) => line.method === "initialize").length, 1);
  assert.equal(lines.filter((line) => line.method === "session/new").length, 1);
  assert.equal(lines.filter((line) => line.method === "session/prompt").length, 2);
  const prompts = lines.filter((line) => line.method === "session/prompt");
  assert.equal(
    (prompts[1].params as Record<string, unknown>).sessionId,
    "fake-agy-session",
  );
});

test("agy process count is limited and idle processes are removed", async (t) => {
  const directory = await temporaryDirectory(t);
  const fake = await createFakeAgy(t, directory, { permissionCount: 1 });
  setTestEnv(t, { SHIORI_AGY_BIN: fake.bin, SHIORI_TEST_TRACE: fake.trace });
  const store = new ThreadStore(path.join(directory, "state"));
  await store.init();
  const manager = new RunnerManager(store, { maxAgyRunners: 1, agyIdleMs: 60_000, sweepIntervalMs: 10 });
  t.after(() => manager.close());
  const first = await store.createDraft({ provider: "agy", cwd: directory, prompt: "1" });
  await manager.send(first.id);
  await waitFor(async () => (await store.get(first.id))?.status === "waiting_permission");
  const second = await store.createDraft({ provider: "agy", cwd: directory, prompt: "2" });
  await assert.rejects(manager.send(second.id), { status: 429 });
  await manager.answerPermission(first.id, "permission-1", "allow");
  await waitFor(async () => (await store.get(first.id))?.status === "idle");
  await manager.close();

  const idleManager = new RunnerManager(store, { maxAgyRunners: 1, agyIdleMs: 20, sweepIntervalMs: 10 });
  t.after(() => idleManager.close());
  const third = await store.createDraft({ provider: "agy", cwd: directory, prompt: "3" });
  await idleManager.send(third.id);
  await waitFor(async () => (await store.get(third.id))?.status === "waiting_permission");
  await idleManager.answerPermission(third.id, "permission-1", "allow");
  await waitFor(async () => (await store.get(third.id))?.status === "idle");
  await new Promise((resolve) => setTimeout(resolve, 50));
  const fourth = await store.createDraft({ provider: "agy", cwd: directory, prompt: "4" });
  await idleManager.send(fourth.id);
  await waitFor(async () => (await store.get(fourth.id))?.status === "waiting_permission");
  await idleManager.answerPermission(fourth.id, "permission-1", "allow");
  await waitFor(async () => (await store.get(fourth.id))?.status === "idle");
  assert.equal((await traceLines(fake.trace)).filter((line) => line.method === "initialize").length, 3);
});

test("agy keeps non-JSON output and stderr in error details", async (t) => {
  const directory = await temporaryDirectory(t);
  const fake = path.join(directory, "fake-agy-stderr");
  await writeExecutable(
    fake,
    `#!/usr/bin/env node
const readline=require("node:readline");
process.stderr.write("agy stderr detail\\n");
process.stdout.write("not-json\\n");
readline.createInterface({input:process.stdin}).on("line",(line)=>{
  const message=JSON.parse(line);
  if(message.method==="initialize")process.exit(2);
});
`,
  );
  setTestEnv(t, { SHIORI_AGY_BIN: fake });
  const store = new ThreadStore(path.join(directory, "state"));
  await store.init();
  const manager = new RunnerManager(store);
  t.after(() => manager.close());
  const draft = await store.createDraft({ provider: "agy", cwd: directory, prompt: "stderr" });
  await manager.send(draft.id);
  await waitFor(async () => (await store.get(draft.id))?.status === "error");
  const failed = (await store.get(draft.id)) as Thread;
  assert.ok(failed.turns[0].events.some((event) => event.type === "raw" && event.line === "not-json"));
  assert.ok(failed.turns[0].events.some(
    (event) => event.type === "error" && event.message.includes("agy stderr detail"),
  ));
});

test("A failed send cleans up the agy process", async (t) => {
  const directory = await temporaryDirectory(t);
  const fake = path.join(directory, "fake-agy-send-failure");
  const pidFile = path.join(directory, "agy.pid");
  await writeExecutable(
    fake,
    `#!/usr/bin/env node
const fs=require("node:fs");
fs.writeFileSync(process.env.SHIORI_TEST_PID_FILE,String(process.pid));
require("node:fs").closeSync(0);
setTimeout(()=>process.stdout.write(JSON.stringify({jsonrpc:"2.0",id:1,result:{}})+"\\n"),20);
setInterval(()=>{},1000);
`,
  );
  setTestEnv(t, { SHIORI_AGY_BIN: fake, SHIORI_TEST_PID_FILE: pidFile });
  const store = new ThreadStore(path.join(directory, "state"));
  await store.init();
  const manager = new RunnerManager(store);
  t.after(() => manager.close());
  const draft = await store.createDraft({ provider: "agy", cwd: directory, prompt: "send failure" });
  await manager.send(draft.id);
  await waitFor(async () => (await store.get(draft.id))?.status === "error");
  await waitFor(async () => !processAlive(Number(await readFile(pidFile, "utf8"))));
});

test("Save the new session ID returned by session/load", async (t) => {
  const directory = await temporaryDirectory(t);
  const fake = await createFakeAgy(t, directory, { permissionCount: 0, loadSessionId: "loaded-session" });
  setTestEnv(t, { SHIORI_AGY_BIN: fake.bin, SHIORI_TEST_TRACE: fake.trace });
  const store = new ThreadStore(path.join(directory, "state"));
  await store.init();
  const manager = new RunnerManager(store);
  t.after(() => manager.close());
  const draft = await store.createDraft({ provider: "agy", cwd: directory, prompt: "load" });
  await store.update(draft.id, (thread) => { thread.providerSessionId = "old-session"; });
  await manager.send(draft.id);
  await waitFor(async () => (await store.get(draft.id))?.status === "idle");
  assert.equal((await store.get(draft.id))?.providerSessionId, "loaded-session");
  const methods = (await traceLines(fake.trace)).map((line) => line.method);
  assert.ok(methods.includes("session/load"));
  assert.ok(!methods.includes("session/new"));
});

test("A transport error from agy session/load does not start a new session", async (t) => {
  const directory = await temporaryDirectory(t);
  const fake = await createFakeAgy(t, directory, {
    permissionCount: 0,
    loadErrorCode: -32000,
    loadErrorMessage: "transport unavailable",
  });
  setTestEnv(t, { SHIORI_AGY_BIN: fake.bin, SHIORI_TEST_TRACE: fake.trace });
  const store = new ThreadStore(path.join(directory, "state"));
  await store.init();
  const manager = new RunnerManager(store);
  t.after(() => manager.close());
  const draft = await store.createDraft({ provider: "agy", cwd: directory, prompt: "load error" });
  await store.update(draft.id, (thread) => { thread.providerSessionId = "old-session"; });
  await manager.send(draft.id);
  await waitFor(async () => (await store.get(draft.id))?.status === "error");
  const thread = await store.get(draft.id);
  assert.equal(thread?.status, "error");
  const errorEvent = thread?.turns[0]?.events.find((event) => event.type === "error");
  assert.match(errorEvent?.message ?? "", /transport unavailable/);
  const methods = (await traceLines(fake.trace)).map((line) => line.method);
  assert.ok(methods.includes("session/load"));
  assert.ok(!methods.includes("session/new"));
});

test("Stopping agy cancels pending permissions and sends session/cancel", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const fake = await createFakeAgy(t, directory);
  const server = await testServer(t, {
    stateDir,
    env: { SHIORI_AGY_BIN: fake.bin, SHIORI_TEST_TRACE: fake.trace },
  });
  const token = await tokenFor(server);
  const headers = { "X-Shiori-Token": token, Origin: server.url };
  const draft = await store.createDraft({ provider: "agy", cwd: directory, prompt: "Stop test" });
  await sessionFetch(server, `/api/threads/${draft.id}/send`, { method: "POST", headers });
  await waitFor(async () => (await store.get(draft.id))?.status === "waiting_permission");
  assert.equal(
    (await sessionFetch(server, `/api/threads/${draft.id}/stop`, { method: "POST", headers })).status,
    200,
  );
  await waitFor(async () => (await traceLines(fake.trace)).some((line) => line.method === "session/cancel"));
  const lines = await traceLines(fake.trace);
  const answer = lines.find((line) => line.id === 77);
  assert.deepEqual(answer?.result, { outcome: { outcome: "cancelled" } });
  const stopped = (await store.get(draft.id)) as Thread;
  assert.equal(stopped.status, "stopped");
  assert.equal(
    stopped.turns[0].events.filter((event) => event.type === "status" && event.status === "stopped").length,
    1,
  );
  const permission = stopped.turns[0].events.find(
    (event): event is PermissionEvent => event.type === "permission",
  );
  assert.equal(permission?.decision, "cancelled");
});

test("Read-only mode logs automatic approval for reads and asks about writes", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const cwd = path.join(directory, "work");
  const extra = path.join(directory, "extra");
  await Promise.all([mkdir(cwd), mkdir(extra)]);
  const included = path.join(extra, "included.txt");
  const outside = path.join(directory, "fake-secret.txt");
  await Promise.all([writeFile(included, "test"), writeFile(outside, "fake")]);
  const titles = ["Additional directory", "Run command", "Read outside the workspace", "Working directory outside the workspace", "ls"];
  const fake = await createFakeAgy(t, directory, {
    permissionTitles: titles,
    permissionInputs: [
      { CommandLine: `cat "${included}"`, Cwd: cwd },
      { CommandLine: "env bash -c 'echo test'", Cwd: cwd },
      { CommandLine: `cat "${outside}"`, Cwd: cwd },
      { CommandLine: "ls", Cwd: directory },
      null, // A display title alone does not qualify for auto-approval.
    ],
  });
  const server = await testServer(t, {
    stateDir,
    env: { SHIORI_AGY_BIN: fake.bin, SHIORI_TEST_TRACE: fake.trace },
  });
  const token = await tokenFor(server);
  const headers = { "X-Shiori-Token": token, Origin: server.url, "Content-Type": "application/json" };
  const draft = await store.createDraft({ provider: "agy", cwd, additionalDirs: [extra], prompt: "Reads and writes" });
  assert.equal(draft.permissionMode, "read_only");
  assert.equal(
    (await sessionFetch(server, `/api/threads/${draft.id}/send`, { method: "POST", headers })).status,
    200,
  );
  await waitFor(async () =>
    (await store.get(draft.id))?.turns[0].events.filter((event) => event.type === "permission").length === titles.length,
  );
  const waiting = (await store.get(draft.id)) as Thread;
  assert.equal(waiting.status, "waiting_permission");
  const permissions = waiting.turns[0].events.filter(
    (event): event is PermissionEvent => event.type === "permission",
  );
  assert.equal(permissions[0].decision, "allow");
  assert.equal(permissions[0].autoApprovedReason, "read_only");
  assert.deepEqual((await traceLines(fake.trace)).filter((line) => line.result).map((line) => line.id), [77]);
  for (const permission of permissions.slice(1)) {
    assert.equal(permission.decision, undefined);
    assert.equal(permission.autoApproved, undefined);
    const response = await sessionFetch(server, `/api/threads/${draft.id}/permission`, {
      method: "POST",
      headers,
      body: JSON.stringify({ requestId: permission.requestId, outcome: { outcome: "selected", optionId: "reject" } }),
    });
    assert.equal(response.status, 200);
  }
  await waitFor(async () => (await store.get(draft.id))?.status === "idle");
});

test("Ask mode requires approval for reads and allow_all uses skip-permissions flags", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const fake = await createFakeAgy(t, directory, { permissionTitles: ["ls"] });
  const server = await testServer(t, {
    stateDir,
    env: { SHIORI_AGY_BIN: fake.bin, SHIORI_TEST_TRACE: fake.trace },
  });
  const token = await tokenFor(server);
  const headers = { "X-Shiori-Token": token, Origin: server.url, "Content-Type": "application/json" };
  const draft = await store.createDraft({ provider: "agy", cwd: directory, prompt: "Ask every time" });
  const setAsk = await sessionFetch(server, `/api/threads/${draft.id}/permission-mode`, {
    method: "PUT",
    headers,
    body: JSON.stringify({ permissionMode: "ask" }),
  });
  assert.equal(setAsk.status, 200);
  assert.equal(
    (await sessionFetch(server, `/api/threads/${draft.id}/send`, { method: "POST", headers })).status,
    200,
  );
  await waitFor(async () => (await store.get(draft.id))?.status === "waiting_permission");
  const argsAsk = JSON.parse(await readFile(fake.argv, "utf8")) as string[];
  assert.deepEqual(argsAsk, ["acp", "--disable-telemetry"]);
  assert.equal(
    (
      await sessionFetch(server, `/api/threads/${draft.id}/permission`, {
        method: "POST",
        headers,
        body: JSON.stringify({ requestId: "permission-1", outcome: { outcome: "selected", optionId: "allow" } }),
      })
    ).status,
    200,
  );
  await waitFor(async () => (await store.get(draft.id))?.status === "idle");

  // Sending again in allow_all mode restarts agy with --sandbox --dangerously-skip-permissions
  const setAll = await sessionFetch(server, `/api/threads/${draft.id}/permission-mode`, {
    method: "PUT",
    headers,
    body: JSON.stringify({ permissionMode: "allow_all" }),
  });
  assert.equal(setAll.status, 200);
  await store.createDraft({ provider: "agy", cwd: directory, prompt: "Allow all", threadId: draft.id });
  assert.equal(
    (await sessionFetch(server, `/api/threads/${draft.id}/send`, { method: "POST", headers })).status,
    200,
  );
  await waitFor(async () => (await store.get(draft.id))?.status === "waiting_permission");
  const argsAll = JSON.parse(await readFile(fake.argv, "utf8")) as string[];
  assert.deepEqual(argsAll, ["acp", "--disable-telemetry", "--sandbox", "--dangerously-skip-permissions"]);
  await sessionFetch(server, `/api/threads/${draft.id}/stop`, { method: "POST", headers });
  await waitFor(async () => (await store.get(draft.id))?.status === "stopped");
});

test("agy saves thoughts, usage, session info, and available commands", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const fake = await createFakeAgy(t, directory, {
    permissionCount: 0,
    extraUpdates: [
      { sessionUpdate: "available_commands_update", availableCommands: [{ name: "plan", description: "Plan" }] },
      { sessionUpdate: "session_info_update", title: "Generated ACP title" },
      { sessionUpdate: "usage_update", used: 100, size: 1000 },
      { sessionUpdate: "agent_thought_chunk", content: { type: "text", text: "First thought." } },
      { sessionUpdate: "agent_thought_chunk", content: { type: "text", text: "Second thought." } },
      { sessionUpdate: "usage_update", used: 420, size: 1000 },
      { sessionUpdate: "unknown_event_kind", detail: "x" },
    ],
  });
  setTestEnv(t, { SHIORI_AGY_BIN: fake.bin, SHIORI_TEST_TRACE: fake.trace });
  const manager = new RunnerManager(store);
  t.after(() => manager.close());

  // 1) session_info_update gives an untitled thread a title
  const untitled = await store.createDraft({ provider: "agy", cwd: directory, prompt: "Prompt" });
  await store.update(untitled.id, (item) => {
    item.title = "Untitled draft";
  });
  await manager.send(untitled.id);
  await waitFor(async () => (await store.get(untitled.id))?.status === "idle");
  const finishedUntitled = (await store.get(untitled.id)) as Thread;
  assert.equal(finishedUntitled.title, "Generated ACP title");
  assert.deepEqual(finishedUntitled.availableCommands, [{ name: "plan", description: "Plan" }]);
  const events = finishedUntitled.turns[0].events;
  const thoughts = events.filter((event) => event.type === "thought");
  assert.deepEqual(thoughts, [{ type: "thought", text: "First thought.Second thought." }]);
  const usages = events.filter((event) => event.type === "usage");
  assert.deepEqual(usages, [{ type: "usage", used: 420, size: 1000 }]);
  const raws = events.filter((event) => event.type === "raw");
  assert.ok(!raws.some((event) => event.type === "raw" && event.line.includes("available_commands_update")));
  assert.ok(!raws.some((event) => event.type === "raw" && event.line.includes("session_info_update")));
  assert.ok(raws.some((event) => event.type === "raw" && event.line.includes("unknown_event_kind")));

  // 2) session_info_update preserves an existing title
  const titled = await store.createDraft({ provider: "agy", cwd: directory, prompt: "Existing title" });
  await manager.send(titled.id);
  await waitFor(async () => (await store.get(titled.id))?.status === "idle");
  assert.equal((await store.get(titled.id))?.title, "Existing title");
});

test("A saved allowlist does not approve reads outside the workspace", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const outside = path.join(directory, "fake-secret.txt");
  await writeFile(outside, "fake");
  const command = `cat "${outside}"`;
  await writeFile(path.join(stateDir, "allowed-commands.json"), JSON.stringify({ commands: [command] }));
  const fake = await createFakeAgy(t, directory, { permissionTitles: [command] });
  const server = await testServer(t, {
    stateDir,
    env: { SHIORI_AGY_BIN: fake.bin, SHIORI_TEST_TRACE: fake.trace },
  });
  const token = await tokenFor(server);
  const headers = { "X-Shiori-Token": token, Origin: server.url };
  const cwd = path.join(directory, "work");
  await mkdir(cwd);
  const draft = await store.createDraft({ provider: "agy", cwd, prompt: "Outside the workspace" });
  assert.equal((await sessionFetch(server, `/api/threads/${draft.id}/send`, { method: "POST", headers })).status, 200);
  await waitFor(async () => (await store.get(draft.id))?.status === "waiting_permission");
  assert.ok(!(await traceLines(fake.trace)).some((line) => line.id === 77));
  const response = await sessionFetch(server, `/api/threads/${draft.id}/permission`, {
    method: "POST",
    headers,
    body: JSON.stringify({ requestId: "permission-1", outcome: { outcome: "selected", optionId: "reject" } }),
  });
  assert.equal(response.status, 200);
  await waitFor(async () => (await store.get(draft.id))?.status === "idle");
});

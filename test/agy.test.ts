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

test("偽 ACP サーバとの権限リクエストは人間の回答まで待つ", async (t) => {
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
    prompt: "ACP テスト",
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
    "ACP 応答",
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

test("複数の権限リクエストは requestId ごとに取り違えず回答する", async (t) => {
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
  const draft = await store.createDraft({ provider: "agy", cwd: directory, prompt: "複数権限" });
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

test("agy の後続入力は同じ ACP プロセスとセッションを使う", async (t) => {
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
  let thread = await store.createDraft({ provider: "agy", cwd: directory, prompt: "1つ目" });
  for (const prompt of ["1つ目", "2つ目"]) {
    if (prompt === "2つ目") {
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

test("常駐 agy プロセスは上限を超えずアイドル時間で回収する", async (t) => {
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

test("agy の非 JSON 行と stderr をエラー情報として保持する", async (t) => {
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

test("agy への send 失敗時はプロセスを回収する", async (t) => {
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

test("session/load が返した新しいセッション ID を保存する", async (t) => {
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

test("agy session/load の transport エラーは新規セッションへフォールバックしない", async (t) => {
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

test("agy の停止は権限を cancelled で返し session/cancel を送る", async (t) => {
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
  const draft = await store.createDraft({ provider: "agy", cwd: directory, prompt: "停止テスト" });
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

test("read_only モードは読み取りコマンドを自動許可してログに残し書き込みは確認待ちにする", async (t) => {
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
  const titles = ["追加ディレクトリ", "コマンド起動", "範囲外の読み取り", "範囲外の作業ディレクトリ", "ls"];
  const fake = await createFakeAgy(t, directory, {
    permissionTitles: titles,
    permissionInputs: [
      { CommandLine: `cat "${included}"`, Cwd: cwd },
      { CommandLine: "env bash -c 'echo test'", Cwd: cwd },
      { CommandLine: `cat "${outside}"`, Cwd: cwd },
      { CommandLine: "ls", Cwd: directory },
      null, // 表示用のタイトルしかない場合は自動許可しない。
    ],
  });
  const server = await testServer(t, {
    stateDir,
    env: { SHIORI_AGY_BIN: fake.bin, SHIORI_TEST_TRACE: fake.trace },
  });
  const token = await tokenFor(server);
  const headers = { "X-Shiori-Token": token, Origin: server.url, "Content-Type": "application/json" };
  const draft = await store.createDraft({ provider: "agy", cwd, additionalDirs: [extra], prompt: "読み取りと書き込み" });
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

test("ask モードは読み取りコマンドも人間確認待ちにし allow_all モードはスキップ引数で起動する", async (t) => {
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
  const draft = await store.createDraft({ provider: "agy", cwd: directory, prompt: "毎回確認" });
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

  // allow_all に切り替えて再送信すると、常駐 agy を作り直して --sandbox --dangerously-skip-permissions を渡す
  const setAll = await sessionFetch(server, `/api/threads/${draft.id}/permission-mode`, {
    method: "PUT",
    headers,
    body: JSON.stringify({ permissionMode: "allow_all" }),
  });
  assert.equal(setAll.status, 200);
  await store.createDraft({ provider: "agy", cwd: directory, prompt: "すべて許可", threadId: draft.id });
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

test("agy の thought・usage・session_info・available_commands を整理して保存する", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const fake = await createFakeAgy(t, directory, {
    permissionCount: 0,
    extraUpdates: [
      { sessionUpdate: "available_commands_update", availableCommands: [{ name: "plan", description: "計画" }] },
      { sessionUpdate: "session_info_update", title: "ACP 自動タイトル" },
      { sessionUpdate: "usage_update", used: 100, size: 1000 },
      { sessionUpdate: "agent_thought_chunk", content: { type: "text", text: "考え1。" } },
      { sessionUpdate: "agent_thought_chunk", content: { type: "text", text: "考え2。" } },
      { sessionUpdate: "usage_update", used: 420, size: 1000 },
      { sessionUpdate: "unknown_event_kind", detail: "x" },
    ],
  });
  setTestEnv(t, { SHIORI_AGY_BIN: fake.bin, SHIORI_TEST_TRACE: fake.trace });
  const manager = new RunnerManager(store);
  t.after(() => manager.close());

  // 1) 無題のスレッドは session_info_update で題が付く
  const untitled = await store.createDraft({ provider: "agy", cwd: directory, prompt: "プロンプト" });
  await store.update(untitled.id, (item) => {
    item.title = "無題の下書き";
  });
  await manager.send(untitled.id);
  await waitFor(async () => (await store.get(untitled.id))?.status === "idle");
  const finishedUntitled = (await store.get(untitled.id)) as Thread;
  assert.equal(finishedUntitled.title, "ACP 自動タイトル");
  assert.deepEqual(finishedUntitled.availableCommands, [{ name: "plan", description: "計画" }]);
  const events = finishedUntitled.turns[0].events;
  const thoughts = events.filter((event) => event.type === "thought");
  assert.deepEqual(thoughts, [{ type: "thought", text: "考え1。考え2。" }]);
  const usages = events.filter((event) => event.type === "usage");
  assert.deepEqual(usages, [{ type: "usage", used: 420, size: 1000 }]);
  const raws = events.filter((event) => event.type === "raw");
  assert.ok(!raws.some((event) => event.type === "raw" && event.line.includes("available_commands_update")));
  assert.ok(!raws.some((event) => event.type === "raw" && event.line.includes("session_info_update")));
  assert.ok(raws.some((event) => event.type === "raw" && event.line.includes("unknown_event_kind")));

  // 2) すでに題があるスレッドは session_info_update で上書きしない
  const titled = await store.createDraft({ provider: "agy", cwd: directory, prompt: "既存の題" });
  await manager.send(titled.id);
  await waitFor(async () => (await store.get(titled.id))?.status === "idle");
  assert.equal((await store.get(titled.id))?.title, "既存の題");
});

test("保存済みの常に許可リストは範囲外の読み取りを許可しない", async (t) => {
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
  const draft = await store.createDraft({ provider: "agy", cwd, prompt: "範囲外" });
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

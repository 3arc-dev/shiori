import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { readFile } from "node:fs/promises";
import path from "node:path";
import test from "node:test";
import { cliPath, createMarkerBinary, exists, temporaryDirectory, writeExecutable } from "./helpers.ts";

// SHIORI_CONTRACT_CLI に実行ファイルを指定すると同じ契約を別実装に適用できる。
function invoke(args: string[], env: NodeJS.ProcessEnv, input?: string) {
  const target = process.env.SHIORI_CONTRACT_CLI;
  return new Promise<{ code: number | null; stdout: string; stderr: string }>((resolve, reject) => {
    const child = spawn(target ?? process.execPath, target ? args : [cliPath, ...args], {
      env, stdio: ["pipe", "pipe", "pipe"],
    });
    let stdout = "";
    let stderr = "";
    child.stdout.setEncoding("utf8").on("data", (data: string) => { stdout += data; });
    child.stderr.setEncoding("utf8").on("data", (data: string) => { stderr += data; });
    child.on("error", reject);
    child.on("close", (code) => resolve({ code, stdout, stderr }));
    child.stdin.end(input);
  });
}

async function fixture(t: import("node:test").TestContext) {
  const dir = await temporaryDirectory(t);
  const marker = path.join(dir, "started");
  const fake = await createMarkerBinary(dir, "provider", marker);
  const env = Object.fromEntries(Object.entries(process.env).filter(([key]) => !key.startsWith("SHIORI_")));
  Object.assign(env, {
    HOME: dir, XDG_STATE_HOME: path.join(dir, "xdg"), SHIORI_STATE_DIR: path.join(dir, "state"),
    SHIORI_DISABLED_PROVIDERS: "",
    SHIORI_CODEX_BIN: fake, SHIORI_PI_BIN: fake, SHIORI_AGY_BIN: fake, SHIORI_QUOTA_BIN: fake,
    SHIORI_TEST_MARKER: marker, SHIORI_TEST_ARGS: path.join(dir, "args"), SHIORI_PORT: "4317",
  });
  return { dir, marker, env };
}

test("契約: stdin の下書き作成・変更と一覧・詳細", async (t) => {
  const { dir, marker, env } = await fixture(t);
  const empty = await invoke(["list", "--json"], env);
  assert.equal(empty.code, 0, empty.stderr);
  assert.deepEqual(JSON.parse(empty.stdout), []);
  const draft = await invoke(["draft", "--provider", "pi", "--cwd", dir, "-"], env, "最初の入力\n");
  assert.equal(draft.code, 0, draft.stderr);
  const id = draft.stdout.trim().split("/").at(-1);
  assert.match(id ?? "", /^[a-zA-Z0-9_-]+$/);
  const list = await invoke(["list", "--json"], env);
  assert.equal(list.code, 0, list.stderr);
  const items = JSON.parse(list.stdout);
  assert.equal(items.length, 1);
  assert.equal(items[0].id, id);
  assert.equal(items[0].status, "draft");
  assert.equal(items[0].provider, "pi");
  assert.equal(items[0].lastTurnStatus, null);
  assert.equal(items[0].project, null);
  const next = await invoke(["draft", "--provider", "pi", "--thread", id!, "後続入力"], env);
  assert.equal(next.code, 0, next.stderr);
  const show = await invoke(["show", id!, "--json"], env);
  assert.equal(show.code, 0, show.stderr);
  const thread = JSON.parse(show.stdout);
  assert.equal(thread.id, id);
  assert.equal(thread.draft.prompt, "後続入力");
  assert.deepEqual(thread.turns, []);
  assert.equal(await exists(marker), false);
});

test("契約: 不正な操作を拒否し agy run は下書きだけを作る", async (t) => {
  const { dir, marker, env } = await fixture(t);
  const unknown = await invoke(["unknown"], env);
  assert.notEqual(unknown.code, 0);
  assert.equal(unknown.stdout, "");
  assert.match(unknown.stderr, /不明なサブコマンド/);
  const invalid = await invoke(["draft", "--provider", "pi", "--send", "hello"], env);
  assert.notEqual(invalid.code, 0);
  const run = await invoke(["run", "--provider", "agy", "--cwd", dir, "実行しない"], env);
  assert.equal(run.code, 0, run.stderr);
  assert.match(run.stderr, /下書きとして保存/);
  const list = await invoke(["list", "--json"], env);
  assert.equal(list.code, 0, list.stderr);
  const items = JSON.parse(list.stdout);
  assert.equal(items.length, 1);
  assert.equal(items[0].provider, "agy");
  assert.equal(items[0].status, "draft");
  assert.equal(await exists(marker), false);
});

test("契約: プロジェクトの追加・更新・削除", async (t) => {
  const { dir, marker, env } = await fixture(t);
  const added = await invoke(["projects", "add", "--name", "demo", "--cwd", dir, "--provider", "pi", "--json"], env);
  assert.equal(added.code, 0, added.stderr);
  const project = JSON.parse(added.stdout);
  assert.equal(project.name, "demo");
  assert.equal(project.cwd, dir);
  assert.equal(project.defaultProvider, "pi");
  assert.equal(project.defaultPermissionMode, "read_only");
  const updated = await invoke(["projects", "update", "demo", "--name", "renamed", "--provider", "codex", "--json"], env);
  assert.equal(updated.code, 0, updated.stderr);
  const modified = JSON.parse(updated.stdout);
  assert.equal(modified.id, project.id);
  assert.equal(modified.name, "renamed");
  assert.equal(modified.defaultProvider, "codex");
  const removed = await invoke(["projects", "remove", "renamed", "--json"], env);
  assert.equal(removed.code, 0, removed.stderr);
  assert.deepEqual(JSON.parse(removed.stdout), { removed: true, id: project.id, name: "renamed" });
  const listed = await invoke(["projects", "--json"], env);
  assert.equal(listed.code, 0, listed.stderr);
  assert.deepEqual(JSON.parse(listed.stdout), []);
  assert.equal(await exists(marker), false);
});

test("契約: 偽 codex の初回と継続の入出力と状態", async (t) => {
  const { dir, env } = await fixture(t);
  const fake = path.join(dir, "codex");
  const log = path.join(dir, "codex-args");
  await writeExecutable(fake, `#!/bin/sh
prompt=$(cat)
printf '%s\\n' "$*" >> "$SHIORI_TEST_CODEX_LOG"
printf '{"type":"thread.started","thread_id":"session-1"}\\n'
printf '{"type":"item.completed","item":{"id":"m1","type":"agent_message","text":"応答: %s"}}\\n' "$prompt"
printf '{"type":"turn.completed"}\\n'
`);
  env.SHIORI_CODEX_BIN = fake;
  env.SHIORI_TEST_CODEX_LOG = log;
  const first = await invoke(["run", "--provider", "codex", "--cwd", dir, "一回目"], env);
  assert.equal(first.code, 0, first.stderr);
  assert.equal(first.stdout.trim(), "応答: 一回目");
  const id = first.stderr.match(/^thread: ([a-zA-Z0-9_-]+)$/m)?.[1];
  assert.ok(id, first.stderr);
  const second = await invoke(["run", "--thread", id, "二回目"], env);
  assert.equal(second.code, 0, second.stderr);
  assert.equal(second.stdout.trim(), "応答: 二回目");
  const show = await invoke(["show", id, "--json"], env);
  assert.equal(show.code, 0, show.stderr);
  const thread = JSON.parse(show.stdout);
  assert.equal(thread.status, "idle");
  assert.deepEqual(thread.turns.map((turn: { prompt: string }) => turn.prompt), ["一回目", "二回目"]);
  const calls = (await readFile(log, "utf8")).trim().split("\n");
  assert.equal(calls.length, 2);
  assert.doesNotMatch(calls[0], /resume/);
  assert.match(calls[1], /resume.*session-1/);
  assert.ok(calls.every((call) => !call.includes("--dangerously-bypass-approvals-and-sandbox")));
});

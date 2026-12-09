import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdir, readFile, readdir, realpath, writeFile } from "node:fs/promises";
import path from "node:path";
import test from "node:test";
import { processStartTime, ThreadStore } from "../src/state.ts";
import {
  cliPath,
  createMarkerBinary,
  createProcessTreeProvider,
  exists,
  processAlive,
  runCli,
  sessionFetch,
  startCliServer,
  temporaryDirectory,
  waitFor,
  writeExecutable,
} from "./helpers.ts";

test("draft CLI はどのプロバイダーも起動せず下書きを保存する", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const marker = path.join(directory, "started");
  const argsFile = path.join(directory, "args");
  const fake = await createMarkerBinary(directory, "fake-provider", marker);
  const env = {
    SHIORI_STATE_DIR: stateDir,
    SHIORI_PORT: "4317",
    SHIORI_TEST_MARKER: marker,
    SHIORI_TEST_ARGS: argsFile,
    SHIORI_CODEX_BIN: fake,
    SHIORI_PI_BIN: fake,
    SHIORI_AGY_BIN: fake,
  };

  for (const provider of ["codex", "pi", "agy"]) {
    const result = await runCli(["draft", "--provider", provider, `${provider} の下書き`], { env });
    assert.equal(result.code, 0, result.stderr);
    assert.match(result.stdout, /^http:\/\/127\.0\.0\.1:4317\/#\/thread\/[^/]+\n$/);
  }

  assert.equal(await exists(marker), false);
  assert.equal(await exists(argsFile), false);
  const files = await readdir(path.join(stateDir, "threads"));
  assert.equal(files.length, 3);
  for (const file of files) {
    const thread = JSON.parse(await readFile(path.join(stateDir, "threads", file), "utf8"));
    assert.equal(thread.status, "draft");
    assert.equal(thread.turns.length, 0);
    assert.ok(thread.draft.prompt);
  }
});

test("draft CLI は stdin と既存スレッドへの後続下書きを扱う", async (t) => {
  const directory = await temporaryDirectory(t);
  const env = { SHIORI_STATE_DIR: path.join(directory, "state") };
  const first = await runCli(["draft", "--provider", "pi", "--cwd", directory, "-"], {
    env,
    input: "stdin のプロンプト\n",
  });
  assert.equal(first.code, 0, first.stderr);
  const id = first.stdout.trim().split("/").at(-1);
  assert.ok(id);
  const second = await runCli(
    ["draft", "--provider", "pi", "--thread", id, "後続の下書き"],
    { env },
  );
  assert.equal(second.code, 0, second.stderr);
  const thread = JSON.parse(
    await readFile(path.join(env.SHIORI_STATE_DIR, "threads", `${id}.json`), "utf8"),
  );
  assert.equal(thread.draft.prompt, "後続の下書き");
  assert.equal(thread.cwd, directory);
  assert.equal(thread.turns.length, 0);

  const listed = await runCli(["list"], { env });
  assert.equal(listed.code, 0, listed.stderr);
  assert.match(listed.stdout, /pi\t後続の下書き/);
});

test("CLI の後続下書きは最初のプロンプトをタイトルに保つ", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  const draft = await store.createDraft({ provider: "pi", prompt: "最初のプロンプト", cwd: directory });
  await store.update(draft.id, (thread) => {
    thread.status = "idle";
    thread.draft = null;
    thread.turns.push({
      id: "turn-1",
      prompt: "最初のプロンプト",
      sentAt: new Date().toISOString(),
      events: [],
      status: "completed",
    });
  });
  const result = await runCli(
    ["draft", "--provider", "pi", "--thread", draft.id, "後続のプロンプト"],
    { env: { SHIORI_STATE_DIR: stateDir } },
  );
  assert.equal(result.code, 0, result.stderr);
  const updated = await store.get(draft.id);
  assert.equal(updated?.title, "最初のプロンプト");
  assert.equal(updated?.draft?.prompt, "後続のプロンプト");
});

test("実行中と許可待ちのスレッドへの CLI 後続下書きは失敗する", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  for (const status of ["running", "waiting_permission"] as const) {
    const draft = await store.createDraft({ provider: "pi", prompt: "実行中", cwd: directory });
    await store.update(draft.id, (thread) => {
      thread.status = status;
      thread.runnerPid = process.pid;
      thread.runnerStartedAt = processStartTime(process.pid);
    });
    const result = await runCli(
      ["draft", "--provider", "pi", "--thread", draft.id, "後続"],
      { env: { SHIORI_STATE_DIR: stateDir } },
    );
    assert.notEqual(result.code, 0);
    assert.match(result.stderr, /実行中のスレッドには後続下書きを作成できません/);
    const unchanged = await store.get(draft.id);
    assert.equal(unchanged?.status, status);
    assert.equal(unchanged?.draft?.prompt, "実行中");
  }
});

test("draft CLI は稼働中 server.json のポートを使い、死んだ pid は無視する", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  await mkdir(stateDir, { recursive: true });
  const serverFile = path.join(stateDir, "server.json");
  const env = { SHIORI_STATE_DIR: stateDir, SHIORI_PORT: "4317" };

  await writeFile(
    serverFile,
    JSON.stringify({ pid: process.pid, port: 43210, startedAt: new Date().toISOString() }),
  );
  const running = await runCli(["draft", "--provider", "codex", "起動中サーバーへ"], { env });
  assert.equal(running.code, 0, running.stderr);
  assert.match(running.stdout, /^http:\/\/127\.0\.0\.1:43210\/#\/thread\/[^/]+\n$/);

  await writeFile(
    serverFile,
    JSON.stringify({ pid: 2_147_483_647, port: 43211, startedAt: new Date().toISOString() }),
  );
  const stopped = await runCli(["draft", "--provider", "pi", "停止済みサーバー"], { env });
  assert.equal(stopped.code, 0, stopped.stderr);
  assert.match(stopped.stdout, /^http:\/\/127\.0\.0\.1:4317\/#\/thread\/[^/]+\n$/);
});

test("未知のコマンドと draft --send は失敗し、run --provider agy は起動せず下書き保存のみ行う", async (t) => {
  const directory = await temporaryDirectory(t);
  const marker = path.join(directory, "started");
  const fake = await createMarkerBinary(directory, "fake-provider", marker);
  const stateDir = path.join(directory, "state");
  const env = {
    SHIORI_STATE_DIR: stateDir,
    SHIORI_TEST_MARKER: marker,
    SHIORI_TEST_ARGS: path.join(directory, "args"),
    SHIORI_CODEX_BIN: fake,
    SHIORI_PI_BIN: fake,
    SHIORI_AGY_BIN: fake,
  };
  for (const command of ["send", "start", "unknown"]) {
    const result = await runCli([command], { env });
    assert.notEqual(result.code, 0);
    assert.match(result.stderr, /不明なサブコマンド/);
  }
  const forbiddenFlag = await runCli(["draft", "--provider", "pi", "--send", "hello"], { env });
  assert.notEqual(forbiddenFlag.code, 0);
  assert.equal(await exists(marker), false);

  // agy は run でもパススルーせず下書き保存のみ
  const agyRun = await runCli(["run", "--provider", "agy", "--cwd", directory, "agy は下書きだけ"], { env });
  assert.equal(agyRun.code, 0, agyRun.stderr);
  assert.match(agyRun.stderr, /下書きとして保存/);
  assert.match(agyRun.stdout, /^http:\/\/127\.0\.0\.1:4317\/#\/thread\/[^/]+\n$/);
  assert.equal(await exists(marker), false);

  const threads = await new ThreadStore(stateDir).list();
  assert.equal(threads.length, 1);
  assert.equal(threads[0].provider, "agy");
  assert.equal(threads[0].status, "draft");
  assert.equal(threads[0].turns.length, 0);
  assert.equal(threads[0].draft?.prompt, "agy は下書きだけ");
});

test("run CLI は codex をパススルー実行してセッションログを保存し --thread で継続できる", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const argsLog = path.join(directory, "codex-args.log");
  const cwdLog = path.join(directory, "codex-cwd.log");
  const fakeCodex = path.join(directory, "fake-codex");
  await writeExecutable(
    fakeCodex,
    `#!/bin/sh
prompt=$(cat)
printf '%s\\n' "$*" >> ${JSON.stringify(argsLog)}
pwd -P >> ${JSON.stringify(cwdLog)}
printf '{"type":"thread.started","thread_id":"codex-sess-1"}\\n'
printf '{"type":"item.completed","item":{"id":"m1","type":"agent_message","text":"応答: %s"}}\\n' "$prompt"
printf '{"type":"turn.completed"}\\n'
`,
  );

  const env = {
    SHIORI_STATE_DIR: stateDir,
    SHIORI_CODEX_BIN: fakeCodex,
  };

  await new ThreadStore(stateDir).addProject({ name: "no-model", cwd: directory, defaultProvider: "codex" });
  // 既定モデルなしのプロジェクトでは Codex 側の設定を使う。
  const first = await runCli(["run", "--project", "no-model", "最初の質問"], { env });
  assert.equal(first.code, 0, first.stderr);
  assert.equal(first.stdout.trim(), "応答: 最初の質問");
  const threadMatch = first.stderr.match(/^thread: ([a-zA-Z0-9_-]+)$/m);
  assert.ok(threadMatch, first.stderr);
  const threadId = threadMatch[1];

  // 2回目: --thread だけで --provider 省略しても継続できる
  const second = await runCli(["run", "--thread", threadId, "2回目の質問"], { env });
  assert.equal(second.code, 0, second.stderr);
  assert.equal(second.stdout.trim(), "応答: 2回目の質問");

  // セッションログが保存されていること
  const saved = await new ThreadStore(stateDir).get(threadId);
  assert.ok(saved);
  assert.equal(saved.status, "idle");
  assert.equal(saved.providerSessionId, "codex-sess-1");
  assert.equal(saved.turns.length, 2);
  assert.equal(saved.turns[0].prompt, "最初の質問");
  assert.equal(saved.turns[1].prompt, "2回目の質問");

  // 2回目は resume で呼ばれていること
  const recordedCalls = (await readFile(argsLog, "utf8")).trim().split("\n");
  assert.equal(recordedCalls.length, 2);
  assert.ok(recordedCalls.every((call) => !/(?:^|\s)(?:-m|--model)(?:\s|=)/.test(call)));
  assert.ok(!recordedCalls[0].includes("resume"));
  assert.ok(recordedCalls[1].includes("resume"));
  assert.ok(recordedCalls[1].includes("codex-sess-1"));
  const expectedCwd = await realpath(directory);
  assert.deepEqual((await readFile(cwdLog, "utf8")).trim().split("\n"), [expectedCwd, expectedCwd]);
});

test("SIGTERM でサーバーとプロバイダーのプロセスグループを回収する", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const fake = await createProcessTreeProvider(directory);
  const { child, url, cookie } = await startCliServer(t, {
    stateDir,
    env: {
      SHIORI_CODEX_BIN: fake.bin,
      SHIORI_TEST_PID_FILE: fake.pidFile,
      SHIORI_TEST_CHILD_PID_FILE: fake.childPidFile,
    },
  });
  const serverUrl = url.slice("shiori: ".length);
  const session = { url: serverUrl, cookie };
  const html = await (await sessionFetch(session, "/")).text();
  const token = html.match(/<meta name="shiori-token" content="([a-f0-9]{64})">/)?.[1];
  assert.ok(token);
  const store = new ThreadStore(stateDir);
  const draft = await store.createDraft({ provider: "codex", prompt: "プロセスツリー", cwd: directory });
  assert.equal(
    (await sessionFetch(session, `/api/threads/${draft.id}/send`, {
      method: "POST",
      headers: { "X-Shiori-Token": token, Origin: serverUrl },
    })).status,
    200,
  );
  await waitFor(async () => (await exists(fake.pidFile)) && (await exists(fake.childPidFile)));
  const pids = [
    Number(await readFile(fake.pidFile, "utf8")),
    Number(await readFile(fake.childPidFile, "utf8")),
  ];
  t.after(() => {
    for (const pid of pids) {
      if (processAlive(pid)) process.kill(pid, "SIGKILL");
    }
  });

  child.kill("SIGTERM");
  await waitFor(() => child.exitCode !== null || child.signalCode !== null);
  await waitFor(() => pids.every((pid) => !processAlive(pid)));
});

test("stdin 終了でプロバイダーも回収し子プロセス情報を消す", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const fake = await createProcessTreeProvider(directory);
  const { child, url, cookie } = await startCliServer(t, {
    stateDir,
    args: ["--exit-on-stdin-close"],
    env: {
      SHIORI_CODEX_BIN: fake.bin,
      SHIORI_TEST_PID_FILE: fake.pidFile,
      SHIORI_TEST_CHILD_PID_FILE: fake.childPidFile,
    },
  });
  const serverUrl = url.slice("shiori: ".length);
  const session = { url: serverUrl, cookie };
  const token = (await (await sessionFetch(session, "/")).text()).match(
    /<meta name="shiori-token" content="([a-f0-9]{64})">/,
  )?.[1];
  assert.ok(token);
  const store = new ThreadStore(stateDir);
  const draft = await store.createDraft({ provider: "codex", prompt: "stdin 終了", cwd: directory });
  await sessionFetch(session, `/api/threads/${draft.id}/send`, {
    method: "POST",
    headers: { "X-Shiori-Token": token, Origin: serverUrl },
  });
  await waitFor(async () => (await exists(fake.pidFile)) && (await exists(fake.childPidFile)));
  const childrenFile = path.join(stateDir, `children-${child.pid}.json`);
  await waitFor(() => exists(childrenFile));
  const recorded = JSON.parse(await readFile(childrenFile, "utf8"));
  assert.equal(recorded.pid, child.pid);
  assert.equal(recorded.children[0].pid, Number(await readFile(fake.pidFile, "utf8")));
  assert.ok(recorded.children[0].startedAt);
  const pids = [
    Number(await readFile(fake.pidFile, "utf8")),
    Number(await readFile(fake.childPidFile, "utf8")),
  ];
  t.after(() => {
    for (const pid of pids) if (processAlive(pid)) process.kill(pid, "SIGKILL");
  });
  child.stdin.end();
  await waitFor(() => child.exitCode !== null || child.signalCode !== null);
  await waitFor(() => pids.every((pid) => !processAlive(pid)));
  assert.equal(await exists(childrenFile), false);
});

test("CLI の連続した Ctrl-C で子プロセスグループを回収して中断を保存する", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const fake = await createProcessTreeProvider(directory);
  const sigintFile = path.join(directory, "sigint");
  const child = spawn(process.execPath, [cliPath, "run", "--provider", "codex", "--cwd", directory, "停止"], {
    env: {
      ...process.env,
      SHIORI_STATE_DIR: stateDir,
      SHIORI_CODEX_BIN: fake.bin,
      SHIORI_TEST_PID_FILE: fake.pidFile,
      SHIORI_TEST_CHILD_PID_FILE: fake.childPidFile,
      SHIORI_TEST_SIGINT_FILE: sigintFile,
    },
    stdio: "ignore",
  });
  t.after(() => { if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL"); });
  await waitFor(() => exists(fake.childPidFile));
  const pids = await Promise.all([fake.pidFile, fake.childPidFile].map(async (file) => Number(await readFile(file, "utf8"))));
  t.after(() => { for (const pid of pids) if (processAlive(pid)) process.kill(pid, "SIGKILL"); });
  assert.equal(child.kill("SIGINT"), true);
  await waitFor(() => exists(sigintFile));
  assert.equal(child.kill("SIGINT"), true);
  await waitFor(() => child.exitCode !== null || child.signalCode !== null);
  await waitFor(() => pids.every((pid) => !processAlive(pid)));
  assert.equal(child.signalCode, null);
  assert.equal(child.exitCode, 1);
  const [thread] = await new ThreadStore(stateDir).list();
  assert.equal(thread.status, "stopped");
  assert.equal(thread.turns[0].status, "stopped");
  assert.equal(thread.runnerPid, undefined);
});

test("クラッシュ後はサーバーなしで CLI が中断を復旧して孤児を回収する", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const fake = await createProcessTreeProvider(directory);
  const { child, url, cookie } = await startCliServer(t, {
    stateDir,
    env: {
      SHIORI_CODEX_BIN: fake.bin,
      SHIORI_TEST_PID_FILE: fake.pidFile,
      SHIORI_TEST_CHILD_PID_FILE: fake.childPidFile,
    },
  });
  const session = { url: url.slice("shiori: ".length), cookie };
  const token = (await (await sessionFetch(session, "/")).text()).match(
    /<meta name="shiori-token" content="([a-f0-9]{64})">/,
  )?.[1];
  assert.ok(token);
  const store = new ThreadStore(stateDir);
  const draft = await store.createDraft({ provider: "codex", prompt: "クラッシュ", cwd: directory });
  const response = await sessionFetch(session, `/api/threads/${draft.id}/send`, {
    method: "POST",
    headers: { "X-Shiori-Token": token, Origin: session.url },
  });
  assert.equal(response.status, 200);
  const childrenFile = path.join(stateDir, `children-${child.pid}.json`);
  await waitFor(async () => await exists(fake.childPidFile) && await exists(childrenFile));
  const pids = await Promise.all([fake.pidFile, fake.childPidFile].map(async (file) => Number(await readFile(file, "utf8"))));
  t.after(() => { for (const pid of pids) if (processAlive(pid)) process.kill(pid, "SIGKILL"); });
  assert.equal((await store.get(draft.id))?.runnerPid, child.pid);
  child.kill("SIGKILL");
  await waitFor(() => child.signalCode === "SIGKILL");

  const result = await runCli(["draft", "--thread", draft.id, "復旧後の入力"], {
    env: { SHIORI_STATE_DIR: stateDir },
  });
  assert.equal(result.code, 0, result.stderr);
  const recovered = await store.get(draft.id);
  assert.equal(recovered?.status, "draft");
  assert.equal(recovered?.turns[0].status, "stopped");
  assert.equal(recovered?.runnerPid, undefined);
  assert.equal(await exists(childrenFile), false);
  await waitFor(() => pids.every((pid) => !processAlive(pid)));
});

test("CLI エントリが実行可能で npm start と同じ serve を提供する", async () => {
  const packageJson = JSON.parse(await readFile(path.resolve("package.json"), "utf8"));
  assert.equal(packageJson.bin["shiori"], "bin/shiori");
  assert.equal(packageJson.scripts.start, "node bin/shiori serve");
  assert.equal(cliPath, path.resolve("bin/shiori"));
});

test("projects add / update / remove はプロバイダーを起動せず設定を管理できる", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const dirA = path.join(directory, "app-a");
  const dirB = path.join(directory, "app-b");
  const extra1 = path.join(directory, "extra-1");
  const extra2 = path.join(directory, "extra-2");
  await Promise.all([
    mkdir(dirA, { recursive: true }),
    mkdir(dirB, { recursive: true }),
    mkdir(extra1, { recursive: true }),
    mkdir(extra2, { recursive: true }),
  ]);
  const marker = path.join(directory, "started");
  const fake = await createMarkerBinary(directory, "fake-provider", marker);
  const env = {
    SHIORI_STATE_DIR: stateDir,
    SHIORI_TEST_MARKER: marker,
    SHIORI_TEST_ARGS: path.join(directory, "args"),
    SHIORI_CODEX_BIN: fake,
    SHIORI_PI_BIN: fake,
    SHIORI_AGY_BIN: fake,
  };

  const added = await runCli(
    [
      "projects",
      "add",
      "--name",
      "demo",
      "--cwd",
      dirA,
      "--add-dir",
      extra1,
      "--add-dir",
      extra2,
      "--provider",
      "pi",
      "--model",
      "opencode-go/glm-5.3",
      "--effort",
      "xhigh",
      "--fast",
      "--json",
    ],
    { env },
  );
  assert.equal(added.code, 0, added.stderr);
  const created = JSON.parse(added.stdout);
  assert.equal(created.name, "demo");
  assert.equal(created.cwd, dirA);
  assert.deepEqual(created.additionalDirs, [extra1, extra2]);
  assert.equal(created.defaultProvider, "pi");
  assert.equal(created.defaultModel, "opencode-go/glm-5.3");
  assert.equal(created.defaultEffort, "xhigh");
  assert.equal(created.defaultFast, true);
  assert.equal(created.defaultPermissionMode, "read_only");
  assert.equal(await exists(marker), false);

  const updated = await runCli(
    [
      "projects",
      "update",
      "demo",
      "--name",
      "demo-v2",
      "--cwd",
      dirB,
      "--clear-add-dirs",
      "--provider",
      "codex",
      "--clear-model",
      "--clear-effort",
      "--no-fast",
      "--json",
    ],
    { env },
  );
  assert.equal(updated.code, 0, updated.stderr);
  const modified = JSON.parse(updated.stdout);
  assert.equal(modified.id, created.id);
  assert.equal(modified.name, "demo-v2");
  assert.equal(modified.cwd, dirB);
  assert.deepEqual(modified.additionalDirs, []);
  assert.equal(modified.defaultProvider, "codex");
  assert.equal(modified.defaultModel, null);
  assert.equal(modified.defaultEffort, null);
  assert.equal(modified.defaultFast, false);

  const removed = await runCli(["projects", "remove", "demo-v2", "--json"], { env });
  assert.equal(removed.code, 0, removed.stderr);
  assert.deepEqual(JSON.parse(removed.stdout), { removed: true, id: created.id, name: "demo-v2" });
  const listed = await runCli(["projects", "--json"], { env });
  assert.deepEqual(JSON.parse(listed.stdout), []);
  assert.equal(await exists(marker), false);
});

test("サーバー稼働中でも並列の projects add で projects.json が壊れない", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const { url, cookie } = await startCliServer(t, { stateDir });
  const serverUrl = url.slice("shiori: ".length);
  const session = { url: serverUrl, cookie };
  const token = (await (await sessionFetch(session, "/")).text()).match(
    /<meta name="shiori-token" content="([a-f0-9]{64})">/,
  )?.[1];
  assert.ok(token);

  const dirs = await Promise.all(
    Array.from({ length: 6 }, async (_, i) => {
      const dir = path.join(directory, `proj-${i}`);
      await mkdir(dir, { recursive: true });
      return dir;
    }),
  );

  const env = { SHIORI_STATE_DIR: stateDir };
  const results = await Promise.all([
    ...dirs.slice(0, 4).map((dir, i) =>
      runCli(["projects", "add", "--name", `cli-${i}`, "--cwd", dir, "--provider", "codex"], { env }),
    ),
    ...dirs.slice(4).map((dir, i) =>
      sessionFetch(session, "/api/projects", {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-Shiori-Token": token, Origin: serverUrl },
        body: JSON.stringify({ name: `api-${i}`, cwd: dir, defaultProvider: "pi" }),
      }),
    ),
  ]);
  for (const res of results.slice(0, 4) as { code: number; stderr: string }[]) {
    assert.equal(res.code, 0, res.stderr);
  }
  for (const res of results.slice(4) as Response[]) {
    assert.equal(res.status, 201);
  }

  const projects = await new ThreadStore(stateDir).listProjects();
  assert.equal(projects.length, 6);
  const names = projects.map((p) => p.name).sort();
  assert.deepEqual(names, ["api-0", "api-1", "cli-0", "cli-1", "cli-2", "cli-3"]);
});

test("run が失敗したときは stdout に部分テキストを出さず stderr にエラーを出し完了イベントを残す", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const fakeCodex = path.join(directory, "fake-codex-fail");
  await writeExecutable(
    fakeCodex,
    `#!/bin/sh
cat >/dev/null
printf '{"type":"thread.started","thread_id":"codex-fail-1"}\\n'
printf '{"type":"item.completed","item":{"id":"m1","type":"agent_message","text":"途中の部分出力"}}\\n'
printf 'boom detail\\n' >&2
exit 2
`,
  );

  const env = { SHIORI_STATE_DIR: stateDir, SHIORI_CODEX_BIN: fakeCodex };
  const result = await runCli(["run", "--provider", "codex", "--cwd", directory, "失敗テスト"], { env });
  assert.equal(result.code, 1);
  assert.equal(result.stdout, "");
  assert.match(result.stderr, /^thread: [a-zA-Z0-9_-]+/m);
  assert.match(result.stderr, /boom detail/);

  const eventsFile = path.join(stateDir, "events", "completions.jsonl");
  const lines = (await readFile(eventsFile, "utf8")).trim().split("\n");
  assert.equal(lines.length, 1);
  const ev = JSON.parse(lines[0]);
  assert.equal(ev.event, "turn.finished");
  assert.equal(ev.status, "error");
  assert.equal(ev.threadStatus, "error");
  assert.equal(ev.exitCode, 1);
  assert.match(ev.error, /boom detail/);
});

test("run 実行中は stderr に進捗 heartbeat を出力する", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const fakeCodex = path.join(directory, "fake-codex-slow");
  await writeExecutable(
    fakeCodex,
    `#!/bin/sh
cat >/dev/null
sleep 0.2
printf '{"type":"item.completed","item":{"id":"m1","type":"agent_message","text":"完了"}}\\n'
`,
  );

  const env = {
    SHIORI_STATE_DIR: stateDir,
    SHIORI_CODEX_BIN: fakeCodex,
    SHIORI_HEARTBEAT_MS: "50",
  };
  const result = await runCli(["run", "--provider", "codex", "--cwd", directory, "遅い処理"], { env });
  assert.equal(result.code, 0, result.stderr);
  assert.equal(result.stdout.trim(), "完了");
  assert.match(result.stderr, /\[shiori\] running thread=[a-zA-Z0-9_-]+ elapsed=\d+s/);
});

test("run --background で切り離し起動し wait・完了イベント・--on-done が動作する", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const gate = path.join(directory, "complete");
  const hookOut = path.join(directory, "on-done.txt");
  const fakeCodex = path.join(directory, "fake-codex-bg");
  await writeExecutable(
    fakeCodex,
    `#!/bin/sh
prompt=$(cat)
for i in $(seq 1 200); do
  if [ -f "${gate}" ]; then break; fi
  sleep 0.05
done
printf '{"type":"thread.started","thread_id":"codex-bg-1"}\\n'
printf '{"type":"item.completed","item":{"id":"m1","type":"agent_message","text":"BG応答: %s"}}\\n' "$prompt"
`,
  );

  const env = {
    SHIORI_STATE_DIR: stateDir,
    SHIORI_CODEX_BIN: fakeCodex,
    SHIORI_HEARTBEAT_MS: "50",
  };

  const startedAt = Date.now();
  const bg = await runCli(
    [
      "run",
      "--background",
      "--provider",
      "codex",
      "--cwd",
      directory,
      "--on-done",
      `printf '%s:%s:%s\\n' "$SHIORI_THREAD_ID" "$SHIORI_STATUS" "$SHIORI_EXIT_CODE" > ${JSON.stringify(hookOut)}`,
      "裏で実行",
    ],
    { env },
  );
  assert.equal(bg.code, 0, bg.stderr);
  const match = bg.stdout.trim().match(/^thread: ([a-zA-Z0-9_-]+)$/);
  assert.ok(match, bg.stdout);
  const threadId = match[1];
  // プロバイダーが終了できない間に親が返る。
  assert.ok(Date.now() - startedAt < 2_000);

  const restarted = await startCliServer(t, { stateDir });
  const session = { url: restarted.url.slice("shiori: ".length), cookie: restarted.cookie };
  const token = (await (await sessionFetch(session, "/")).text()).match(
    /<meta name="shiori-token" content="([a-f0-9]{64})">/,
  )?.[1];
  assert.ok(token);
  const response = await sessionFetch(session, `/api/threads/${threadId}/send`, {
    method: "POST",
    headers: { "X-Shiori-Token": token, Origin: session.url },
  });
  assert.equal(response.status, 409);
  assert.equal((await new ThreadStore(stateDir).get(threadId))?.status, "running");

  // 短いタイムアウトでは失敗し stdout には何も出さない
  const timedOut = await runCli(["wait", threadId, "--timeout", "0.05"], { env });
  assert.equal(timedOut.code, 1);
  assert.equal(timedOut.stdout, "");
  assert.match(timedOut.stderr, /タイムアウト/);

  // 完了まで待つと run と同じ約束で結果を返す
  await writeFile(gate, "complete");
  const waited = await runCli(["wait", threadId, "--timeout", "5"], { env });
  assert.equal(waited.code, 0, waited.stderr);
  assert.equal(waited.stdout.trim(), "BG応答: 裏で実行");
  assert.match(waited.stderr, new RegExp(`^thread: ${threadId}$`, "m"));

  // 完了イベントと --on-done が残っていること
  const eventsFile = path.join(stateDir, "events", "completions.jsonl");
  await waitFor(() => exists(hookOut));
  const hookContent = (await readFile(hookOut, "utf8")).trim();
  assert.equal(hookContent, `${threadId}:completed:0`);
  const ev = JSON.parse((await readFile(eventsFile, "utf8")).trim().split("\n").at(-1)!);
  assert.equal(ev.threadId, threadId);
  assert.equal(ev.status, "completed");
  assert.equal(ev.exitCode, 0);
});

test("run --background でも agy は起動せず下書きのみ保存し _run-worker も agy を拒否する", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const marker = path.join(directory, "started");
  const fake = await createMarkerBinary(directory, "fake-agy", marker);
  const env = {
    SHIORI_STATE_DIR: stateDir,
    SHIORI_TEST_MARKER: marker,
    SHIORI_TEST_ARGS: path.join(directory, "args"),
    SHIORI_AGY_BIN: fake,
  };

  const res = await runCli(["run", "--background", "--provider", "agy", "--cwd", directory, "agy BG 禁止"], { env });
  assert.equal(res.code, 0, res.stderr);
  assert.match(res.stderr, /下書きとして保存/);
  assert.match(res.stdout, /^http:\/\/127\.0\.0\.1:4317\/#\/thread\/[^/]+\n$/);
  const threadId = res.stdout.trim().split("/").at(-1)!;
  assert.equal(await exists(marker), false);

  const workerAttempt = await runCli(["_run-worker", threadId], { env });
  assert.notEqual(workerAttempt.code, 0);
  assert.match(workerAttempt.stderr, /agy は CLI から起動できません/);
  assert.equal(await exists(marker), false);
});

test("list --json は updatedAt・lastTurnStatus・project を含めて返す", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const projDir = path.join(directory, "my-proj");
  const otherDir = path.join(directory, "other-dir");
  await Promise.all([mkdir(projDir, { recursive: true }), mkdir(otherDir, { recursive: true })]);
  const env = { SHIORI_STATE_DIR: stateDir };

  // 空のときは []
  const empty = await runCli(["list", "--json"], { env });
  assert.equal(empty.code, 0, empty.stderr);
  assert.deepEqual(JSON.parse(empty.stdout), []);

  const store = new ThreadStore(stateDir);
  const project = await store.addProject({ name: "my-proj", cwd: projDir, defaultProvider: "codex" });
  const t1 = await store.createDraft({ provider: "codex", cwd: projDir, prompt: "プロジェクトあり" });
  await store.update(t1.id, (thread) => {
    thread.status = "idle";
    thread.draft = null;
    thread.turns.push({
      id: "turn-1",
      prompt: "プロジェクトあり",
      sentAt: new Date().toISOString(),
      events: [{ type: "text", text: "ok" }],
      status: "completed",
    });
  });
  const t2 = await store.createDraft({ provider: "pi", cwd: otherDir, prompt: "プロジェクトなし" });

  const listed = await runCli(["list", "--json"], { env });
  assert.equal(listed.code, 0, listed.stderr);
  const items = JSON.parse(listed.stdout) as Array<{
    id: string;
    status: string;
    provider: string;
    title: string;
    cwd: string;
    updatedAt: string;
    lastTurnStatus: string | null;
    project: { id: string; name: string } | null;
  }>;
  assert.equal(items.length, 2);

  const item1 = items.find((item) => item.id === t1.id);
  assert.ok(item1);
  assert.equal(item1.status, "idle");
  assert.equal(item1.provider, "codex");
  assert.equal(item1.title, "プロジェクトあり");
  assert.equal(item1.cwd, projDir);
  assert.ok(item1.updatedAt);
  assert.equal(item1.lastTurnStatus, "completed");
  assert.deepEqual(item1.project, { id: project.id, name: "my-proj" });

  const item2 = items.find((item) => item.id === t2.id);
  assert.ok(item2);
  assert.equal(item2.status, "draft");
  assert.equal(item2.provider, "pi");
  assert.equal(item2.lastTurnStatus, null);
  assert.equal(item2.project, null);
});

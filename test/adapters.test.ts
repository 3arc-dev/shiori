import assert from "node:assert/strict";
import { mkdir, readFile, readdir, symlink, utimes, writeFile } from "node:fs/promises";
import path from "node:path";
import test from "node:test";
import {
  buildAgyCommand,
  buildCodexCommand,
  buildPiCommand,
  createParseContext,
  isReadOnlyCommand,
  parseAgyModelsOutput,
  parseCodexLine,
  parsePiLine,
  parsePiModelsOutput,
} from "../src/adapters.ts";
import type { Thread } from "../src/types.ts";
import { temporaryDirectory } from "./helpers.ts";

const thread: Thread = {
  id: "thread-1",
  title: "Test",
  provider: "codex",
  model: "model-x",
  cwd: "/tmp/work",
  createdAt: "2026-01-01T00:00:00.000Z",
  updatedAt: "2026-01-01T00:00:00.000Z",
  status: "draft",
  permissionMode: "read_only",
  providerSessionId: null,
  turns: [],
  draft: { prompt: "hello", provider: "codex", model: "model-x" },
};

test("Codex's first command specifies stdin and the working directory", () => {
  assert.deepEqual(buildCodexCommand(thread, "hello", {}), {
    bin: "codex",
    args: ["exec", "--json", "-m", "model-x", "--skip-git-repo-check", "-C", "/tmp/work", "-"],
    stdin: "hello",
  });
  const withEffortFast = buildCodexCommand(
    { ...thread, effort: "max", fast: true },
    "hello",
    {},
  );
  assert.deepEqual(withEffortFast.args, [
    "exec",
    "--json",
    "-m",
    "model-x",
    "-c",
    'model_reasoning_effort="xhigh"',
    "-c",
    'service_tier="fast"',
    "--skip-git-repo-check",
    "-C",
    "/tmp/work",
    "-",
  ]);
  const withAdditionalDirs = buildCodexCommand(
    { ...thread, additionalDirs: ["/tmp/extra-a", "/tmp/extra-b"] },
    "hello",
    {},
  );
  assert.deepEqual(withAdditionalDirs.args, [
    "exec",
    "--json",
    "-m",
    "model-x",
    "--skip-git-repo-check",
    "-C",
    "/tmp/work",
    "--add-dir",
    "/tmp/extra-a",
    "--add-dir",
    "/tmp/extra-b",
    "-",
  ]);
});

test("Codex follow-ups resume the session", () => {
  const command = buildCodexCommand(
    { ...thread, providerSessionId: "session-1", additionalDirs: ["/tmp/extra-a"] },
    "again",
    {},
  );
  assert.deepEqual(command.args, [
    "exec",
    "resume",
    "--json",
    "-m",
    "model-x",
    "--skip-git-repo-check",
    "session-1",
    "-",
  ]);
  assert.ok(!command.args.includes("-C"));
  assert.ok(!command.args.includes("--add-dir"));
});

test("Initial and follow-up Pi commands use JSON mode and the session ID", () => {
  const sessionId = "123e4567-e89b-42d3-a456-426614174000";
  const initial = buildPiCommand(thread, "--looks-like-flag", sessionId, {});
  assert.deepEqual(initial, {
    bin: "pi",
    args: ["--mode", "json", "-p", "--model", "model-x", "--session-id", sessionId, "--", "--looks-like-flag"],
  });
  const followUp = buildPiCommand({ ...thread, providerSessionId: sessionId, effort: "high" }, "again", sessionId, {
    SHIORI_PI_BIN: "/fake/pi",
  });
  assert.equal(followUp.bin, "/fake/pi");
  assert.ok(followUp.args.includes("--thinking"));
  assert.equal(followUp.args[followUp.args.indexOf("--thinking") + 1], "high");
  assert.deepEqual(followUp.args.slice(-2), ["--", "again"]);

  const withDirs = buildPiCommand(
    { ...thread, additionalDirs: ["/tmp/extra-a", "/tmp/extra-b"] },
    "hi",
    sessionId,
    {},
  );
  const sysIdx = withDirs.args.indexOf("--append-system-prompt");
  assert.ok(sysIdx >= 0);
  assert.match(withDirs.args[sysIdx + 1], /\/tmp\/extra-a/);
  assert.match(withDirs.args[sysIdx + 1], /\/tmp\/extra-b/);
});

test("agy and Pi model lists are parsed", () => {
  const agy = parseAgyModelsOutput(
    "Fetching available models...\ngemini-4-neon-medium\tGemini 4 Neon (Medium)\nclaude-opus-5-5-high\tClaude Opus 5.5 (High)\n",
  );
  assert.deepEqual(agy, [
    { id: "gemini-4-neon-medium", label: "Gemini 4 Neon (Medium)" },
    { id: "claude-opus-5-5-high", label: "Claude Opus 5.5 (High)" },
  ]);

  const parsedPi = parsePiModelsOutput(
    "provider        model          context  max-out  thinking  images\nopenai-codex    gpt-6.1-sol    500K     128K     yes       yes\nopencode-go     glm-5.3        1M       131K     yes       no\n",
  );
  assert.deepEqual(parsedPi.codex, [{ id: "gpt-6.1-sol", label: "gpt-6.1-sol" }]);
  assert.deepEqual(parsedPi.pi, [
    { id: "openai-codex/gpt-6.1-sol", label: "openai-codex/gpt-6.1-sol" },
    { id: "opencode-go/glm-5.3", label: "opencode-go/glm-5.3" },
  ]);
});

test("Model and session ID reject option injection", () => {
  for (const model of ["--resume", "-m", "two words", "\u65e5\u672c\u8a9e", ""]) {
    assert.throws(() => buildCodexCommand({ ...thread, model }, "hello", {}), /Invalid model/);
    assert.throws(() => buildPiCommand({ ...thread, model }, "hello", "123e4567-e89b-42d3-a456-426614174000", {}), /Invalid model/);
  }
  assert.throws(
    () => buildCodexCommand({ ...thread, providerSessionId: "--dangerous" }, "hello", {}),
    /Invalid providerSessionId/,
  );
  assert.throws(
    () => buildPiCommand(thread, "hello", "not-a-uuid", {}),
    /Invalid providerSessionId/,
  );
  assert.doesNotThrow(() =>
    buildCodexCommand({ ...thread, model: "org/model:v1+fast" }, "hello", {}),
  );
});

test("agy only receives arguments for the requested permission mode", () => {
  const command = buildAgyCommand({ SHIORI_AGY_BIN: "/fake/agy" });
  assert.equal(command.bin, "/fake/agy");
  assert.deepEqual(command.args, ["acp", "--disable-telemetry"]);
  assert.ok(!command.args.includes("--dangerously-skip-permissions"));

  assert.equal(buildAgyCommand({}, () => true).bin, "/opt/homebrew/bin/agy");
  assert.equal(buildAgyCommand({}, () => false).bin, "agy");

  assert.deepEqual(
    buildAgyCommand({ SHIORI_AGY_BIN: "/fake/agy" }, () => false, "ask").args,
    ["acp", "--disable-telemetry"],
  );
  assert.deepEqual(
    buildAgyCommand({ SHIORI_AGY_BIN: "/fake/agy" }, () => false, "allow_all").args,
    ["acp", "--disable-telemetry", "--sandbox", "--dangerously-skip-permissions"],
  );
  assert.deepEqual(
    buildAgyCommand(
      { SHIORI_AGY_BIN: "/fake/agy" },
      () => false,
      "read_only",
      ["/tmp/extra-a", "/tmp/extra-b"],
    ).args,
    ["acp", "--disable-telemetry", "--add-dir", "/tmp/extra-a", "--add-dir", "/tmp/extra-b"],
  );
});

test("Read-only auto-approval allows known commands and arguments within the workspace", async (t) => {
  const directory = await temporaryDirectory(t);
  const cwd = path.join(directory, "work");
  const extra = path.join(directory, "extra");
  const outside = path.join(directory, "work-outside");
  await Promise.all([mkdir(cwd), mkdir(extra), mkdir(outside)]);
  await Promise.all([
    writeFile(path.join(cwd, "README.md"), "test"),
    writeFile(path.join(extra, "notes.txt"), "test"),
    writeFile(path.join(outside, "dummy-key"), "fake"),
    symlink(path.join(outside, "dummy-key"), path.join(cwd, "linked")),
  ]);
  for (const allowed of [
    "ls -la",
    "grep -n test README.md | head -n 20",
    'cat -- "README.md" && pwd',
    `cat "${extra}/notes.txt"`,
  ]) {
    assert.equal(isReadOnlyCommand(allowed, cwd, [extra]), true, allowed);
  }
  assert.equal(isReadOnlyCommand("cat notes.txt", cwd, [extra], extra), true);
  assert.equal(isReadOnlyCommand("pwd", cwd, [extra], outside), false);

  for (const denied of [
    "",
    "cat README.md > copy",
    'echo "$(pwd)"',
    "echo `pwd`",
    "env",
    "printenv",
    "env bash -c 'echo test'",
    "xargs echo",
    "find . -exec echo test {} +",
    "nice echo test",
    "timeout 1 echo test",
    "time pwd",
    "command pwd",
    "nohup echo test",
    "git status",
    "git config --get user.name",
    "gh pr view 123",
    "grep -r test .",
    "cat -- README.md && env",
    "cat linked",
    "cat ../work-outside/dummy-key",
    `cat "${outside}/dummy-key"`,
    'cat "$HOME/dummy-key"',
    "cat ~/dummy-key",
    "ls *.md",
    "ls &",
    "ls\nprintenv",
    "FOO=1 ls",
    "/bin/ls",
  ]) {
    assert.equal(isReadOnlyCommand(denied, cwd, [extra]), false, denied);
  }
});

test("Codex JSONL becomes text, tool, and raw events", () => {
  const context = createParseContext();
  const started = parseCodexLine('{"type":"thread.started","thread_id":"codex-session"}', context);
  assert.equal(started.sessionId, "codex-session");
  assert.deepEqual(parseCodexLine('{"type":"turn.started"}', context).events, []);
  assert.deepEqual(parseCodexLine('{"type":"turn.completed","usage":{"input_tokens":1}}', context).events, []);

  const message = parseCodexLine(
    '{"type":"item.completed","item":{"id":"m1","type":"agent_message","text":"Answer"}}',
    context,
  );
  assert.deepEqual(message.events, [{ event: { type: "text", text: "Answer" } }]);

  const tool = parseCodexLine(
    '{"type":"item.completed","item":{"id":"t1","type":"command_execution","command":"echo 2","aggregated_output":"2","exit_code":0,"status":"completed"}}',
    context,
  );
  assert.equal(tool.events[0].key, "codex:t1");
  assert.deepEqual(tool.events[0].event, {
    type: "tool",
    name: "command_execution",
    input: "echo 2",
    output: "2",
    status: "completed",
  });

  const raw = parseCodexLine("not-json", context);
  assert.deepEqual(raw.events, [{ event: { type: "raw", line: "not-json" } }]);
});

test("Pi JSON output becomes text deltas and tool results", () => {
  const context = createParseContext();
  const lines = [
    '{"type":"session","sessionId":"pi-session"}',
    '{"type":"agent_start"}',
    '{"type":"turn_start"}',
    '{"type":"message_start","message":{"role":"user"}}',
    '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"2"}}',
    '{"type":"message_update","assistantMessageEvent":{"type":"toolcall_start","contentIndex":0,"id":"call_1","toolName":"bash"}}',
    '{"type":"message_update","assistantMessageEvent":{"type":"toolcall_delta","contentIndex":0,"delta":"{\\"command\\":\\"echo 2\\"}"}}',
    '{"type":"message_update","assistantMessageEvent":{"type":"toolcall_end","contentIndex":0,"toolCall":{"type":"toolCall","id":"call_1","name":"bash","arguments":{"command":"echo 2"}}}}',
    '{"type":"message_end","message":{"role":"toolResult","content":[{"type":"text","text":"2\\n"}]}}',
    '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"2"}],"stopReason":"stop"}}',
    '{"type":"turn_end"}',
    '{"type":"agent_end","messages":[]}',
    '{"type":"agent_settled","aborted":false}',
  ];
  const session = parsePiLine(lines[0], context);
  assert.equal(session.sessionId, "pi-session");
  assert.deepEqual(session.events, []);
  const events = lines.flatMap((line) => parsePiLine(line, context).events);
  assert.deepEqual(events[0], { event: { type: "text", text: "2" } });
  assert.equal(events[1].key, "pi:call_1");
  assert.equal(events[1].event.type, "tool");
  assert.equal(events[2].key, "pi:call_1");
  assert.deepEqual(events[2].event, {
    type: "tool",
    name: "bash",
    input: { command: "echo 2" },
    output: null,
    status: "running",
  });
  assert.equal(events[3].event.type, "tool");
  if (events[3].event.type === "tool") {
    assert.equal(events[3].event.output, "2\n");
    assert.equal(events[3].event.status, "completed");
  }
  assert.equal(events.length, 4);
  assert.ok(!events.some((item) => item.event.type === "raw"));
});

test("Only unknown lifecycle lines become raw events", () => {
  const codex = parseCodexLine('{"type":"future_event"}', createParseContext());
  assert.deepEqual(codex.events, [{ event: { type: "raw", line: '{"type":"future_event"}' } }]);
  const pi = parsePiLine('{"type":"future_event"}', createParseContext());
  assert.deepEqual(pi.events, [{ event: { type: "raw", line: '{"type":"future_event"}' } }]);
});

test("Thread updates are serialized and stale locks are removed", async (t) => {
  const { ThreadStore } = await import("../src/state.ts");
  const { temporaryDirectory } = await import("./helpers.ts");
  const directory = await temporaryDirectory(t);
  const first = new ThreadStore(path.join(directory, "state"));
  const second = new ThreadStore(path.join(directory, "state"));
  await first.init();
  const draft = await first.createDraft({ provider: "pi", prompt: "Initial" });
  await Promise.all([
    first.update(draft.id, (thread) => { thread.title = "Updated title"; }),
    second.update(draft.id, (thread) => { thread.draft!.prompt = "Other process update"; }),
  ]);
  const merged = await second.get(draft.id);
  assert.equal(merged?.title, "Updated title");
  assert.equal(merged?.draft?.prompt, "Other process update");

  const lock = path.join(first.threadsDir, `${draft.id}.json.lock`);
  await writeFile(lock, JSON.stringify({ pid: 2_147_483_647, createdAt: "2020-01-01T00:00:00.000Z", token: "stale" }));
  const old = new Date(Date.now() - 60_000);
  await utimes(lock, old, old);
  await first.update(draft.id, (thread) => { thread.model = "recovered"; });
  assert.equal((await first.get(draft.id))?.model, "recovered");
  await writeFile(lock, "");
  await utimes(lock, old, old);
  await first.update(draft.id, (thread) => { thread.model = "recovered-again"; });
  assert.equal((await first.get(draft.id))?.model, "recovered-again");
  assert.deepEqual(await readdir(first.threadsDir), [`${draft.id}.json`]);
});

test("Concurrent stale lock cleanup keeps the new owner", async (t) => {
  const { ThreadStore } = await import("../src/state.ts");
  const directory = await temporaryDirectory(t);
  const stores = Array.from({ length: 16 }, () => new ThreadStore(path.join(directory, "state")));
  await stores[0].init();
  const draft = await stores[0].createDraft({ provider: "pi", prompt: "Initial" });
  const lock = path.join(stores[0].threadsDir, `${draft.id}.json.lock`);
  await writeFile(lock, "");
  const old = new Date(Date.now() - 60_000);
  await utimes(lock, old, old);
  await Promise.all(stores.map((store, i) => store.update(draft.id, (thread) => {
    thread.title += `:${i}`;
  })));
  const title = (await stores[0].get(draft.id))!.title;
  for (let i = 0; i < stores.length; i++) assert.ok(title.split(":").includes(String(i)));
  assert.deepEqual(await readdir(stores[0].threadsDir), [`${draft.id}.json`]);
});

test("A reused PID with a different start time marks the run interrupted", async (t) => {
  const { ThreadStore, processStartTime } = await import("../src/state.ts");
  const directory = await temporaryDirectory(t);
  const store = new ThreadStore(path.join(directory, "state"));
  await store.init();
  const draft = await store.createDraft({ provider: "pi", prompt: "Initial" });
  await store.update(draft.id, (thread) => {
    thread.status = "running";
    thread.runnerPid = process.pid;
    thread.runnerStartedAt = processStartTime(process.pid);
  });
  assert.equal((await store.recoverInterruptedRun(draft.id))?.status, "running");
  await store.update(draft.id, (thread) => { thread.runnerStartedAt = "Other process start time"; });
  const recovered = await store.recoverInterruptedRun(draft.id);
  assert.equal(recovered?.status, "stopped");
  assert.equal(recovered?.runnerStartedAt, undefined);
  await store.update(draft.id, (thread) => {
    thread.status = "running";
    thread.runnerPid = process.pid;
  });
  await assert.rejects(store.recoverInterruptedRun(draft.id), /its start time was not recorded/);
  assert.equal((await store.get(draft.id))?.status, "running");
});

test("Thread listing skips malformed JSON and invalid status with warnings", async (t) => {
  const { ThreadStore } = await import("../src/state.ts");
  const { temporaryDirectory } = await import("./helpers.ts");
  const directory = await temporaryDirectory(t);
  const store = new ThreadStore(path.join(directory, "state"));
  await store.init();
  const draft = await store.createDraft({ provider: "pi", prompt: "Malformed JSON" });
  const file = path.join(store.threadsDir, `${draft.id}.json`);
  const warnings: string[] = [];
  const originalWarn = console.warn;
  console.warn = (...args: unknown[]) => { warnings.push(args.join(" ")); };
  t.after(() => { console.warn = originalWarn; });

  await writeFile(file, "{broken");
  assert.equal(await store.get(draft.id), undefined);
  assert.deepEqual(await store.list(), []);

  const saved = { ...draft, status: "unknown" };
  await writeFile(file, JSON.stringify(saved));
  assert.equal(await store.get(draft.id), undefined);
  assert.deepEqual(await store.list(), []);
  assert.equal(warnings.length, 4);
});

test("The UI JavaScript has valid syntax", async () => {
  const { renderAppScript, renderUi } = await import("../src/ui.ts");
  const token = "a".repeat(64);
  const html = renderUi(token, 12);
  const scripts = [...html.matchAll(/<script([^>]*)>([\s\S]*?)<\/script>/g)];
  assert.equal(scripts.length, 1);
  assert.equal(scripts[0][1], ' src="/app.js"');
  assert.equal(scripts[0][2], "");
  const script = renderAppScript();
  assert.doesNotThrow(() => new Function(script));
  assert.ok(html.includes(`content="${token}"`));
  assert.ok(!script.includes(token));
  assert.match(html, /Archived threads are deleted after 12 days/);
  assert.doesNotMatch(html, /https?:\/\//);
});

test("SSE redraws do not disable Send when editor values are unchanged", async () => {
  const { editorDirty } = await import("../src/ui.ts");
  const snapshot = { prompt: "hello", provider: "codex", model: "model-x", cwd: thread.cwd };
  assert.equal(editorDirty(snapshot, thread), false);
  assert.equal(editorDirty({ ...snapshot, prompt: "Editing" }, thread), true);
  assert.equal(editorDirty(null, thread), false);
});

test("Turn formatting groups thoughts, usage, and unknown raw lines in current and legacy formats", async () => {
  const { organizeTurnEvents } = await import("../src/ui.ts");
  const organized = organizeTurnEvents([
    { type: "status", status: "running" },
    { type: "raw", line: "Initialized agy ACP" },
    { type: "raw", line: JSON.stringify({ sessionUpdate: "available_commands_update", availableCommands: [{ name: "plan" }] }) },
    { type: "raw", line: JSON.stringify({ sessionUpdate: "session_info_update", title: "Generated title" }) },
    { type: "raw", line: JSON.stringify({ sessionUpdate: "usage_update", used: 100, size: 1000 }) },
    { type: "raw", line: JSON.stringify({ sessionUpdate: "agent_thought_chunk", content: { type: "text", text: "First thought." } }) },
    { type: "thought", text: "Next thought." },
    { type: "text", text: "Response body" },
    { type: "usage", used: 250, size: 1000 },
    { type: "raw", line: JSON.stringify({ sessionUpdate: "future_unknown_update", foo: 1 }) },
    { type: "status", status: "idle" },
  ]);
  assert.equal(organized.thought, "First thought.Next thought.");
  assert.deepEqual(organized.usage, { used: 250, size: 1000 });
  assert.deepEqual(organized.otherRaw, [
    "Initialized agy ACP",
    JSON.stringify({ sessionUpdate: "future_unknown_update", foo: 1 }),
  ]);
  assert.deepEqual(
    organized.visible.map((event) => event.type),
    ["status", "text", "status"],
  );
});

test("Draft JSON is stored atomically in the state directory", async (t) => {
  const { ThreadStore } = await import("../src/state.ts");
  const { temporaryDirectory } = await import("./helpers.ts");
  const directory = await temporaryDirectory(t);
  const store = new ThreadStore(path.join(directory, "state"));
  await store.init();
  const saved = await store.createDraft({ provider: "pi", prompt: "Save test" });
  const files = await readdir(path.join(store.stateDir, "threads"));
  assert.deepEqual(files, [`${saved.id}.json`]);
  const disk = JSON.parse(await readFile(path.join(store.threadsDir, `${saved.id}.json`), "utf8"));
  assert.equal(disk.draft.prompt, "Save test");
});

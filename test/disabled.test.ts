import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import path from "node:path";
import test from "node:test";
import { RunError, RunnerManager } from "../src/runtime.ts";
import { startServer } from "../src/server.ts";
import { ThreadStore } from "../src/state.ts";
import { setDisabledProvidersForTest } from "../src/types.ts";
import { cliPath, exists, openSession, sessionFetch, temporaryDirectory, writeExecutable } from "./helpers.ts";

const disabledMessage = "agy \u306f\u73fe\u5728\u7121\u52b9\u5316\u3055\u308c\u3066\u3044\u307e\u3059";

// \u65e2\u5b9a\u306f\u7121\u52b9\u5316\u306a\u3057\u306a\u306e\u3067\u3001\u7121\u52b9\u5316\u672c\u756a\u306e\u6319\u52d5\u306f\u74b0\u5883\u5909\u6570\u3067\u660e\u793a\u7684\u306b\u7121\u52b9\u5316\u3057\u3066 spawn \u3057\u3066\u691c\u8a3c\u3059\u308b\u3002
function invokeRaw(args: string[], env: NodeJS.ProcessEnv, input?: string) {
  return new Promise<{ code: number | null; stdout: string; stderr: string }>((resolve, reject) => {
    const child = spawn(process.execPath, [cliPath, ...args], { env, stdio: ["pipe", "pipe", "pipe"] });
    let stdout = "";
    let stderr = "";
    child.stdout.setEncoding("utf8").on("data", (chunk: string) => (stdout += chunk));
    child.stderr.setEncoding("utf8").on("data", (chunk: string) => (stderr += chunk));
    child.on("error", reject);
    child.on("close", (code) => resolve({ code, stdout, stderr }));
    child.stdin.end(input);
  });
}

test("\u7121\u52b9\u5316\u3055\u308c\u305f agy \u306e CLI \u7d4c\u8def\u306f\u3059\u3079\u3066\u62d2\u5426\u3055\u308c\u308b", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const marker = path.join(directory, "agy-ran");
  const fake = path.join(directory, "fake-agy");
  await writeExecutable(fake, `#!/bin/sh\n: > "${marker}"\nexit 0\n`);
  const env = {
    HOME: directory,
    PATH: process.env.PATH ?? "/usr/bin:/bin",
    SHIORI_STATE_DIR: stateDir,
    SHIORI_AGY_BIN: fake,
    SHIORI_PI_BIN: fake,
    SHIORI_DISABLED_PROVIDERS: "agy",
  };
  for (const args of [
    ["draft", "--provider", "agy", "draft"],
    ["run", "--provider", "agy", "run"],
    ["run", "-b", "--json", "--provider", "agy", "worker"],
    ["projects", "add", "--cwd", directory, "--provider", "agy"],
  ]) {
    const result = await invokeRaw(args, env);
    assert.notEqual(result.code, 0, args.join(" "));
    assert.ok(result.stderr.includes(disabledMessage), `${args.join(" ")}: ${result.stderr}`);
  }
  assert.equal(await exists(marker), false, "agy \u30d0\u30a4\u30ca\u30ea\u304c\u5b9f\u884c\u3055\u308c\u305f");
});

test("\u7121\u52b9\u5316\u3055\u308c\u305f agy \u30b9\u30ec\u30c3\u30c9\u306f\u9001\u4fe1\u3067\u304d\u306a\u3044", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const marker = path.join(directory, "agy-ran");
  const fake = path.join(directory, "fake-agy");
  await writeExecutable(fake, `#!/bin/sh\n: > "${marker}"\nexit 0\n`);
  process.env.SHIORI_AGY_BIN = fake;
  t.after(() => delete process.env.SHIORI_AGY_BIN);
  const store = new ThreadStore(stateDir);
  await store.init();
  // \u7121\u52b9\u5316\u306a\u3057\u3067\u65e2\u5b58\u306e agy \u30b9\u30ec\u30c3\u30c9\u3092\u4f5c\u3063\u3066\u304b\u3089\u3001\u65e2\u5b9a\u306e\u7121\u52b9\u5316\u306b\u623b\u3059\u3002
  setDisabledProvidersForTest([]);
  const draft = await store.createDraft({ provider: "agy", prompt: "hello", cwd: directory });
  setDisabledProvidersForTest(["agy"]);
  const runners = new RunnerManager(store);
  await assert.rejects(
    runners.send(draft.id),
    (error: unknown) => error instanceof RunError && error.message.includes(disabledMessage),
  );
  assert.equal(await exists(marker), false, "agy \u30d7\u30ed\u30bb\u30b9\u304c\u8d77\u52d5\u3057\u305f");
});

test("\u30e2\u30c7\u30eb\u4e00\u89a7\u306f\u7121\u52b9\u5316\u3055\u308c\u305f\u30d7\u30ed\u30d0\u30a4\u30c0\u306e\u30d0\u30a4\u30ca\u30ea\u3092\u5b9f\u884c\u3057\u306a\u3044", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const marker = path.join(directory, "agy-ran");
  const fakeAgy = path.join(directory, "fake-agy");
  await writeExecutable(fakeAgy, `#!/bin/sh\n: > "${marker}"\nexit 0\n`);
  const fakePi = path.join(directory, "fake-pi");
  await writeExecutable(fakePi, '#!/bin/sh\nprintf "provider model\\nother pi-ok\\n"\n');
  process.env.SHIORI_AGY_BIN = fakeAgy;
  process.env.SHIORI_PI_BIN = fakePi;
  t.after(() => {
    delete process.env.SHIORI_AGY_BIN;
    delete process.env.SHIORI_PI_BIN;
  });
  setDisabledProvidersForTest(["agy"]);
  const running = await startServer({ port: 0, stateDir });
  t.after(() => running.close());
  const cookie = await openSession(running);
  const response = await sessionFetch({ url: running.url, cookie }, "/api/models?refresh=1");
  assert.equal(response.status, 200);
  const body = (await response.json()) as { pi: { id: string }[]; agy: { id: string }[] };
  assert.deepEqual(body.agy, []);
  assert.equal(body.pi.length, 1);
  assert.equal(await exists(marker), false, "agy \u30e2\u30c7\u30eb\u53d6\u5f97\u304c\u5b9f\u884c\u3055\u308c\u305f");
});

test("\u65e2\u5b58\u306e agy \u30b9\u30ec\u30c3\u30c9\u306e\u4e0b\u66f8\u304d\u66f4\u65b0\u3082\u62d2\u5426\u3055\u308c\u308b", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const store = new ThreadStore(stateDir);
  await store.init();
  setDisabledProvidersForTest([]);
  const draft = await store.createDraft({ provider: "agy", prompt: "hello", cwd: directory });
  setDisabledProvidersForTest(["agy"]);
  await assert.rejects(
    store.createDraft({ provider: "agy", prompt: "next", threadId: draft.id }),
    (error: unknown) => error instanceof Error && error.message.includes(disabledMessage),
  );
});

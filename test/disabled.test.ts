import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import path from "node:path";
import test from "node:test";
import { RunError, RunnerManager } from "../src/runtime.ts";
import { startServer } from "../src/server.ts";
import { ThreadStore } from "../src/state.ts";
import { setDisabledProvidersForTest } from "../src/types.ts";
import { cliPath, exists, openSession, sessionFetch, temporaryDirectory, writeExecutable } from "./helpers.ts";

const disabledMessage = "agy is currently disabled";

// The default enables all providers. To test disabling one, spawn with an explicit environment setting.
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

test("Every CLI entry point rejects disabled agy", async (t) => {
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
  assert.equal(await exists(marker), false, "The agy binary ran");
});

test("Cannot send a prompt for an agy thread while agy is disabled", async (t) => {
  const directory = await temporaryDirectory(t);
  const stateDir = path.join(directory, "state");
  const marker = path.join(directory, "agy-ran");
  const fake = path.join(directory, "fake-agy");
  await writeExecutable(fake, `#!/bin/sh\n: > "${marker}"\nexit 0\n`);
  process.env.SHIORI_AGY_BIN = fake;
  t.after(() => delete process.env.SHIORI_AGY_BIN);
  const store = new ThreadStore(stateDir);
  await store.init();
  // Create an agy thread before disabling the provider.
  setDisabledProvidersForTest([]);
  const draft = await store.createDraft({ provider: "agy", prompt: "hello", cwd: directory });
  setDisabledProvidersForTest(["agy"]);
  const runners = new RunnerManager(store);
  await assert.rejects(
    runners.send(draft.id),
    (error: unknown) => error instanceof RunError && error.message.includes(disabledMessage),
  );
  assert.equal(await exists(marker), false, "The agy process started");
});

test("Model listing skips binaries for disabled providers", async (t) => {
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
  assert.equal(await exists(marker), false, "agy ran to fetch models");
});

test("Disabling agy also rejects editing drafts in existing agy threads", async (t) => {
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

import { spawn } from "node:child_process";
import { setTimeout as sleep } from "node:timers/promises";
import { RunnerManager } from "./runtime.ts";
import { defaultPort, startServer } from "./server.ts";
import { ThreadStore } from "./state.ts";
import { environmentWithoutWebhookSecret, warnMissingWebhook } from "./webhook.ts";
import {
  EFFORT_LEVELS,
  isEffortLevel,
  isProvider,
  isProviderDisabled,
  isSafeId,
  type EffortLevel,
  type Project,
  type Thread,
} from "./types.ts";

const EFFORT_LIST = EFFORT_LEVELS.join("|");

const HELP = `shiori — Local drafts and run management for coding agents

Usage:
  shiori serve [--port 4317] [--exit-on-stdin-close] [--launch-secret-stdin]
                                  Start the server
  shiori draft [--project NAME|ID] [--provider codex|pi|agy] [--model M]
                   [--effort ${EFFORT_LIST}] [--fast] [--cwd DIR] [--thread ID] "prompt"
                                  Save a draft without starting a provider
  shiori run   [--project NAME|ID] [--provider codex|pi|agy] [--model M]
                   [--effort ${EFFORT_LIST}] [--fast] [--cwd DIR] [--thread ID]
                   [--background] [--on-done CMD] [--notify-webhook URL] [--json] "prompt"
                                  Run Codex or Pi and save the logs. With agy, save a draft.
  shiori wait <ID> [--timeout SECONDS] [--json]
                                  Wait for a thread to finish and print the result
  shiori list [--json]        List threads
  shiori projects [--json]    List registered projects
  shiori projects add|update|remove ...
                                  Add, update, or remove a project without starting a provider
  shiori show <ID> [--last|--all|--json]
                                  Show the thread's response text

Omit the prompt or use "-" to read from stdin.
To start agy, choose Send in the UI.
`;

async function readStdin(): Promise<string> {
  const chunks: Buffer[] = [];
  for await (const chunk of process.stdin) {
    chunks.push(Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk));
  }
  return Buffer.concat(chunks).toString("utf8");
}

async function readLaunchSecret(): Promise<string> {
  return new Promise((resolve, reject) => {
    let buffered = "";
    const cleanup = () => {
      process.stdin.off("data", onData);
      process.stdin.off("end", onEnd);
      process.stdin.off("error", onError);
    };
    const onData = (chunk: Buffer) => {
      buffered += chunk.toString("utf8");
      const newline = buffered.indexOf("\n");
      if (newline < 0) return;
      cleanup();
      process.stdin.pause();
      resolve(buffered.slice(0, newline).replace(/\r$/, ""));
    };
    const onEnd = () => {
      cleanup();
      reject(new Error("Could not read the launch secret from stdin"));
    };
    const onError = (error: Error) => {
      cleanup();
      reject(error);
    };
    process.stdin.on("data", onData);
    process.stdin.once("end", onEnd);
    process.stdin.once("error", onError);
    process.stdin.resume();
    if (process.stdin.readableEnded) onEnd();
  });
}

function fail(message: string): never {
  throw new Error(message);
}

function optionValue(args: string[], index: number): string {
  const value = args[index + 1];
  if (value === undefined || value.startsWith("--")) fail(`Missing value: ${args[index]}`);
  return value;
}

function parsePort(value: string): number {
  const port = Number(value);
  if (!Number.isInteger(port) || port < 0 || port > 65_535) fail("The port must be an integer from 0 to 65535");
  return port;
}

async function resolveProject(store: ThreadStore, query: string): Promise<Project> {
  const projects = await store.listProjects();
  const byId = projects.find((item) => item.id === query);
  if (byId) return byId;
  const byName = projects.filter((item) => item.name === query);
  if (byName.length === 1) return byName[0];
  if (byName.length > 1) fail(`Multiple projects have that name. Use a project ID: ${query}`);
  fail(`Project not found: ${query}`);
}

function formatProjectTsv(item: Project): string {
  const extra = item.additionalDirs?.length ? item.additionalDirs.join(",") : "";
  return `${item.id}\t${item.name}\t${item.cwd}\t${item.defaultProvider ?? ""}\t${item.defaultModel ?? ""}\t${extra}`;
}

function heartbeatIntervalMs(): number {
  const raw = process.env.SHIORI_HEARTBEAT_MS;
  if (raw === undefined || raw === "") return 15_000;
  const parsed = Number(raw);
  if (!Number.isFinite(parsed) || parsed <= 0) return 0;
  return parsed;
}

function startHeartbeat(threadId: string): () => void {
  const intervalMs = heartbeatIntervalMs();
  if (intervalMs <= 0) return () => {};
  const startedAt = Date.now();
  const timer = setInterval(() => {
    const elapsed = Math.floor((Date.now() - startedAt) / 1000);
    process.stderr.write(`[shiori] running thread=${threadId} elapsed=${elapsed}s\n`);
  }, intervalMs);
  timer.unref();
  return () => clearInterval(timer);
}

function outputRunResult(thread: Thread, options: { asJson: boolean }): void {
  const lastTurn = thread.turns.at(-1);
  const succeeded = lastTurn?.status === "completed";
  if (!succeeded) {
    process.stderr.write(`thread: ${thread.id}\n`);
    const errEvents = (lastTurn?.events ?? [])
      .filter((event): event is Extract<typeof event, { type: "error" }> => event.type === "error")
      .map((event) => event.message);
    if (errEvents.length > 0) {
      process.stderr.write(`${errEvents.join("\n")}\n`);
    } else {
      process.stderr.write(`Thread ended with status ${lastTurn?.status ?? thread.status}\n`);
    }
    process.exitCode = 1;
    return;
  }
  if (options.asJson) {
    console.log(JSON.stringify(thread, null, 2));
    return;
  }
  process.stderr.write(`thread: ${thread.id}\n`);
  const body = lastTurn.events
    .filter((event): event is Extract<typeof event, { type: "text" }> => event.type === "text")
    .map((event) => event.text)
    .join("");
  if (body) {
    process.stdout.write(body.endsWith("\n") ? body : `${body}\n`);
  }
}

async function runOnDoneHook(command: string, thread: Thread, store: ThreadStore): Promise<void> {
  const lastTurn = thread.turns.at(-1);
  const status = lastTurn?.status ?? thread.status;
  const exitCode = lastTurn?.status === "completed" ? "0" : "1";
  const env: NodeJS.ProcessEnv = {
    ...environmentWithoutWebhookSecret(),
    SHIORI_THREAD_ID: thread.id,
    SHIORI_TURN_ID: lastTurn?.id ?? "",
    SHIORI_STATUS: status,
    SHIORI_THREAD_STATUS: thread.status,
    SHIORI_EXIT_CODE: exitCode,
    SHIORI_PROVIDER: thread.provider,
    SHIORI_EVENT_FILE: store.completionEventsFile(),
  };
  const shell = process.platform === "win32" ? "cmd" : "sh";
  const shellArgs = process.platform === "win32" ? ["/c", command] : ["-c", command];
  await new Promise<void>((resolve) => {
    const child = spawn(shell, shellArgs, {
      cwd: thread.cwd,
      env,
      stdio: "ignore",
    });
    const timer = setTimeout(() => {
      try {
        child.kill("SIGKILL");
      } catch {
        // Ignore errors if the process has already exited
      }
      resolve();
    }, 30_000);
    timer.unref();
    child.once("error", (error) => {
      clearTimeout(timer);
      process.stderr.write(`[shiori] Could not run --on-done: ${error.message}\n`);
      resolve();
    });
    child.once("close", (code) => {
      clearTimeout(timer);
      if (code && code !== 0) {
        process.stderr.write(`[shiori] --on-done exited with status ${code}\n`);
      }
      resolve();
    });
  });
}

async function spawnBackgroundWorker(thread: Thread, onDone?: string, notifyWebhook?: string): Promise<void> {
  const entry = process.argv[1];
  if (!entry) fail("Could not find the CLI entry point");
  const workerArgs = [entry, "_run-worker", thread.id, "--draft-updated-at", thread.updatedAt];
  if (onDone !== undefined) workerArgs.push("--on-done", onDone);
  if (notifyWebhook !== undefined) workerArgs.push("--notify-webhook", notifyWebhook);
  await new Promise<void>((resolve, reject) => {
    const child = spawn(process.execPath, workerArgs, {
      env: process.env,
      detached: true,
      stdio: ["ignore", "ignore", "ignore", "ipc"],
    });
    let settled = false;
    const finish = (error?: Error) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      if (error) reject(error);
      else resolve();
    };
    const timer = setTimeout(() => {
      try {
        child.kill("SIGTERM");
      } catch {
        // Ignore cleanup errors
      }
      finish(new Error("Timed out starting the background run"));
    }, 10_000);
    child.once("message", (msg: unknown) => {
      const payload = msg && typeof msg === "object" ? (msg as { ok?: unknown; error?: unknown }) : undefined;
      if (payload?.ok === true) {
        if (child.connected) child.disconnect();
        child.unref();
        finish();
      } else {
        finish(new Error(typeof payload?.error === "string" ? payload.error : "Could not start the background run"));
      }
    });
    child.once("error", (error) => finish(error));
    child.once("exit", (code) => {
      finish(new Error(`Background worker exited with status ${code ?? "unknown"}`));
    });
  });
}

function parseTimeoutSeconds(value: string): number {
  const seconds = Number(value);
  if (!Number.isFinite(seconds) || seconds <= 0) {
    fail("--timeout must be a positive number of seconds");
  }
  return seconds;
}

const PROJECTS_HELP = `Usage:
  shiori projects [--json]
  shiori projects add [--name NAME] [--cwd DIR] [--add-dir DIR]...
                          [--provider codex|pi|agy] [--model M]
                          [--effort ${EFFORT_LIST}] [--fast|--no-fast] [--json]
  shiori projects update <NAME|ID> [--name NAME] [--cwd DIR]
                             [--add-dir DIR]... [--clear-add-dirs]
                             [--provider codex|pi|agy] [--model M|--clear-model]
                             [--effort ${EFFORT_LIST}|--clear-effort]
                             [--fast|--no-fast] [--json]
  shiori projects remove <NAME|ID> [--json]
`;

export async function main(args: string[]): Promise<void> {
  const command = args[0];
  if (!command || command === "--help" || command === "-h" || command === "help") {
    process.stdout.write(HELP);
    return;
  }
  if (command === "serve") {
    let port = defaultPort();
    let exitOnStdinClose = false;
    let launchSecretStdin = false;
    for (let index = 1; index < args.length; index++) {
      const arg = args[index];
      if (arg === "--help" || arg === "-h") {
        process.stdout.write(
          "Usage: shiori serve [--port 4317] [--exit-on-stdin-close] [--launch-secret-stdin]\n",
        );
        return;
      }
      if (arg === "--port") port = parsePort(optionValue(args, index++));
      else if (arg.startsWith("--port=")) port = parsePort(arg.slice("--port=".length));
      else if (arg === "--exit-on-stdin-close") exitOnStdinClose = true;
      else if (arg === "--launch-secret-stdin") launchSecretStdin = true;
      else fail(`Unknown option: ${arg}`);
    }
    const launchSecret = launchSecretStdin ? await readLaunchSecret() : undefined;
    const running = await startServer({ port, launchSecret });
    console.log(`shiori: ${running.url}/`);
    if (!launchSecretStdin) console.log(`open: ${running.launchUrl}`);
    let stopping = false;
    const stop = () => {
      if (stopping) return;
      stopping = true;
      void running.close().then(
        () => process.exit(0),
        (error: unknown) => {
          console.error(error instanceof Error ? error.message : String(error));
          process.exit(1);
        },
      );
    };
    process.on("SIGINT", stop);
    process.on("SIGTERM", stop);
    if (exitOnStdinClose) {
      process.stdin.on("end", stop);
      process.stdin.on("close", stop);
      process.stdin.resume();
      if (process.stdin.readableEnded) stop();
    }
    return;
  }
  if (command === "draft" || command === "run") {
    const isRun = command === "run";
    let projectQuery: string | undefined;
    let provider: string | undefined;
    let model: string | undefined;
    let effort: string | undefined;
    let fast: boolean | undefined;
    let cwd: string | undefined;
    let threadId: string | undefined;
    let asJson = false;
    let background = false;
    let onDone: string | undefined;
    let notifyWebhook: string | undefined;
    const prompts: string[] = [];
    for (let index = 1; index < args.length; index++) {
      const arg = args[index];
      if (arg === "--help" || arg === "-h") {
        process.stdout.write(
          isRun
            ? `Usage: shiori run [--project NAME|ID] [--provider codex|pi|agy] [--model M] [--effort ${EFFORT_LIST}] [--fast] [--cwd DIR] [--thread ID] [--background] [--on-done CMD] [--notify-webhook URL] [--json] "prompt"\n`
            : `Usage: shiori draft [--project NAME|ID] [--provider codex|pi|agy] [--model M] [--effort ${EFFORT_LIST}] [--fast] [--cwd DIR] [--thread ID] "prompt"\n`,
        );
        return;
      }
      if (arg === "--project") projectQuery = optionValue(args, index++);
      else if (arg.startsWith("--project=")) projectQuery = arg.slice("--project=".length);
      else if (arg === "--provider") provider = optionValue(args, index++);
      else if (arg.startsWith("--provider=")) provider = arg.slice("--provider=".length);
      else if (arg === "--model") model = optionValue(args, index++);
      else if (arg.startsWith("--model=")) model = arg.slice("--model=".length);
      else if (arg === "--effort") effort = optionValue(args, index++);
      else if (arg.startsWith("--effort=")) effort = arg.slice("--effort=".length);
      else if (arg === "--fast") fast = true;
      else if (arg === "--no-fast") fast = false;
      else if (arg === "--cwd") cwd = optionValue(args, index++);
      else if (arg.startsWith("--cwd=")) cwd = arg.slice("--cwd=".length);
      else if (arg === "--thread") threadId = optionValue(args, index++);
      else if (arg.startsWith("--thread=")) threadId = arg.slice("--thread=".length);
      else if (isRun && arg === "--json") asJson = true;
      else if (isRun && (arg === "--background" || arg === "-b")) background = true;
      else if (isRun && arg === "--on-done") onDone = optionValue(args, index++);
      else if (isRun && arg.startsWith("--on-done=")) onDone = arg.slice("--on-done=".length);
      else if (isRun && arg === "--notify-webhook") notifyWebhook = optionValue(args, index++);
      else if (isRun && arg.startsWith("--notify-webhook=")) notifyWebhook = arg.slice("--notify-webhook=".length);
      else if (arg === "--") prompts.push(...args.slice(index + 1));
      else if (arg.startsWith("-") && arg !== "-") fail(`Unknown option: ${arg}`);
      else prompts.push(arg);
      if (arg === "--") break;
    }
    const store = new ThreadStore();
    if (threadId && !isSafeId(threadId)) fail("Invalid --thread ID");
    await store.cleanupOrphanedChildren();
    const existingThread = threadId ? await store.recoverInterruptedRun(threadId) : undefined;
    let project: Project | undefined;
    if (projectQuery !== undefined) {
      project = await resolveProject(store, projectQuery);
    }
    const effectiveProvider = provider ?? existingThread?.provider ?? project?.defaultProvider;
    if (!effectiveProvider || !isProvider(effectiveProvider)) {
      fail("Specify --provider codex|pi|agy, --project, or --thread");
    }
    if (isProviderDisabled(effectiveProvider)) {
      fail(`${effectiveProvider} is currently disabled`);
    }
    let effectiveEffort: EffortLevel | null | undefined;
    if (effort !== undefined) {
      if (!isEffortLevel(effort)) fail(`--effort must be one of ${EFFORT_LIST}`);
      effectiveEffort = effort;
    } else if (project?.defaultEffort !== undefined) {
      effectiveEffort = project.defaultEffort;
    }
    const effectiveModel = model ?? project?.defaultModel ?? undefined;
    const effectiveFast = fast ?? project?.defaultFast;
    const effectiveCwd = cwd ?? project?.cwd;
    const additionalDirs = project?.additionalDirs;
    if (prompts.length > 1) fail("Specify only one prompt");
    const prompt =
      prompts.length === 0 || prompts[0] === "-" ? await readStdin() : prompts[0];
    const thread = await store.createDraft({
      provider: effectiveProvider,
      model: effectiveModel,
      effort: effectiveEffort,
      fast: effectiveFast,
      cwd: effectiveCwd,
      additionalDirs,
      prompt,
      threadId,
    });

    if (!isRun || thread.provider === "agy") {
      if (isRun && thread.provider === "agy") {
        process.stderr.write(
          "Saved an agy draft. Choose Send in the UI to run it.\n",
        );
      }
      const port = (await store.runningServer())?.port ?? defaultPort();
      console.log(`http://127.0.0.1:${port}/#/thread/${thread.id}`);
      return;
    }

    if (background) {
      await warnMissingWebhook(store, thread.cwd, notifyWebhook);
      await spawnBackgroundWorker(thread, onDone, notifyWebhook);
      if (asJson) {
        console.log(JSON.stringify({ threadId: thread.id, status: "running", provider: thread.provider }, null, 2));
      } else {
        console.log(`thread: ${thread.id}`);
      }
      return;
    }

    const runner = new RunnerManager(store, { notifyWebhook });
    let stopRequested = false;
    const onSignal = () => {
      stopRequested = true;
      void runner.stop(thread.id).catch(() => undefined);
    };
    process.on("SIGINT", onSignal);
    process.on("SIGTERM", onSignal);
    const stopHeartbeat = startHeartbeat(thread.id);
    try {
      await runner.send(thread.id, thread.updatedAt);
      if (stopRequested && runner.isRunning(thread.id)) await runner.stop(thread.id);
      const completed = await runner.wait(thread.id);
      stopHeartbeat();
      if (onDone) {
        await runOnDoneHook(onDone, completed, store);
      }
      outputRunResult(completed, { asJson });
    } finally {
      stopHeartbeat();
      await runner.close();
      process.off("SIGINT", onSignal);
      process.off("SIGTERM", onSignal);
    }
    return;
  }
  if (command === "_run-worker") {
    const threadId = args[1];
    let draftUpdatedAt: string | undefined;
    let onDone: string | undefined;
    let notifyWebhook: string | undefined;
    for (let index = 2; index < args.length; index++) {
      const arg = args[index];
      if (arg === "--draft-updated-at") draftUpdatedAt = optionValue(args, index++);
      else if (arg === "--on-done") onDone = optionValue(args, index++);
      else if (arg.startsWith("--on-done=")) onDone = arg.slice("--on-done=".length);
      else if (arg === "--notify-webhook") notifyWebhook = optionValue(args, index++);
      else if (arg.startsWith("--notify-webhook=")) notifyWebhook = arg.slice("--notify-webhook=".length);
      else fail(`Unknown option: ${arg}`);
    }
    if (!threadId || !isSafeId(threadId)) fail("Specify a valid thread ID");
    const store = new ThreadStore();
    const existing = await store.get(threadId);
    if (!existing) fail(`Thread not found: ${threadId}`);
    if (existing.provider === "agy") {
      const message = isProviderDisabled("agy") ? `agy is currently disabled` : "Launch agy from the UI";
      process.send?.({ ok: false, error: message });
      if (typeof process.disconnect === "function") process.disconnect();
      fail(message);
    }
    const runner = new RunnerManager(store, { notifyWebhook });
    let stopRequested = false;
    const onSignal = () => {
      stopRequested = true;
      void runner.stop(threadId).catch(() => undefined);
    };
    process.on("SIGINT", onSignal);
    process.on("SIGTERM", onSignal);
    try {
      try {
        await runner.send(threadId, draftUpdatedAt ?? existing.updatedAt);
        if (stopRequested && runner.isRunning(threadId)) void runner.stop(threadId).catch(() => undefined);
      } catch (error) {
        const message = error instanceof Error ? error.message : String(error);
        process.send?.({ ok: false, error: message });
        if (typeof process.disconnect === "function") process.disconnect();
        throw error;
      }
      process.send?.({ ok: true });
      if (typeof process.disconnect === "function") process.disconnect();
      const completed = await runner.wait(threadId);
      if (onDone) {
        await runOnDoneHook(onDone, completed, store);
      }
    } finally {
      await runner.close();
      process.off("SIGINT", onSignal);
      process.off("SIGTERM", onSignal);
    }
    return;
  }
  if (command === "wait") {
    let threadId: string | undefined;
    let timeoutSeconds: number | undefined;
    let asJson = false;
    for (let index = 1; index < args.length; index++) {
      const arg = args[index];
      if (arg === "--help" || arg === "-h") {
        process.stdout.write("Usage: shiori wait <ID> [--timeout SECONDS] [--json]\n");
        return;
      }
      if (arg === "--timeout") timeoutSeconds = parseTimeoutSeconds(optionValue(args, index++));
      else if (arg.startsWith("--timeout=")) timeoutSeconds = parseTimeoutSeconds(arg.slice("--timeout=".length));
      else if (arg === "--json") asJson = true;
      else if (arg.startsWith("-")) fail(`Unknown option: ${arg}`);
      else if (!threadId) threadId = arg;
      else fail(`Unexpected argument: ${arg}`);
    }
    if (!threadId || !isSafeId(threadId)) fail("Specify a valid thread ID");
    const store = new ThreadStore();
    await store.cleanupOrphanedChildren();
    const deadline = timeoutSeconds !== undefined ? Date.now() + timeoutSeconds * 1000 : undefined;
    const stopHeartbeat = startHeartbeat(threadId);
    try {
      while (true) {
        const thread = await store.recoverInterruptedRun(threadId);
        if (!thread) fail(`Thread not found: ${threadId}`);
        if (thread.status === "draft" && thread.turns.length === 0) {
          fail(`The thread has not run yet: ${threadId}`);
        }
        if (thread.status !== "running" && thread.status !== "waiting_permission") {
          stopHeartbeat();
          outputRunResult(thread, { asJson });
          return;
        }
        if (deadline !== undefined && Date.now() >= deadline) {
          fail(`Timed out after ${timeoutSeconds}s: ${threadId}`);
        }
        const remaining = deadline !== undefined ? Math.min(100, Math.max(1, deadline - Date.now())) : 100;
        await sleep(remaining);
      }
    } finally {
      stopHeartbeat();
    }
  }
  if (command === "projects") {
    const subcommand = args[1];
    if (subcommand === "add" || subcommand === "update") {
      const isUpdate = subcommand === "update";
      let targetQuery: string | undefined;
      let name: string | undefined;
      let cwd: string | undefined;
      let additionalDirs: string[] | undefined;
      let clearAdditionalDirs = false;
      let provider: string | undefined;
      let model: string | null | undefined;
      let effort: string | null | undefined;
      let fast: boolean | undefined;
      let asJson = false;
      for (let index = 2; index < args.length; index++) {
        const arg = args[index];
        if (arg === "--help" || arg === "-h") {
          process.stdout.write(PROJECTS_HELP);
          return;
        }
        if (arg === "--name") name = optionValue(args, index++);
        else if (arg.startsWith("--name=")) name = arg.slice("--name=".length);
        else if (arg === "--cwd") cwd = optionValue(args, index++);
        else if (arg.startsWith("--cwd=")) cwd = arg.slice("--cwd=".length);
        else if (arg === "--add-dir" || arg === "--additional-dir") {
          additionalDirs = [...(additionalDirs ?? []), optionValue(args, index++)];
        } else if (arg.startsWith("--add-dir=")) {
          additionalDirs = [...(additionalDirs ?? []), arg.slice("--add-dir=".length)];
        } else if (arg.startsWith("--additional-dir=")) {
          additionalDirs = [...(additionalDirs ?? []), arg.slice("--additional-dir=".length)];
        } else if (isUpdate && arg === "--clear-add-dirs") {
          clearAdditionalDirs = true;
        } else if (arg === "--provider") provider = optionValue(args, index++);
        else if (arg.startsWith("--provider=")) provider = arg.slice("--provider=".length);
        else if (arg === "--model") model = optionValue(args, index++) || null;
        else if (arg.startsWith("--model=")) model = arg.slice("--model=".length) || null;
        else if (isUpdate && arg === "--clear-model") model = null;
        else if (arg === "--effort") effort = optionValue(args, index++) || null;
        else if (arg.startsWith("--effort=")) effort = arg.slice("--effort=".length) || null;
        else if (isUpdate && arg === "--clear-effort") effort = null;
        else if (arg === "--fast") fast = true;
        else if (arg === "--no-fast") fast = false;
        else if (arg === "--json") asJson = true;
        else if (arg.startsWith("-")) fail(`Unknown option: ${arg}`);
        else if (isUpdate && !targetQuery) targetQuery = arg;
        else fail(`Unexpected argument: ${arg}`);
      }
      if (provider !== undefined && !isProvider(provider)) {
        fail("--provider must be codex, pi, or agy");
      }
      if (provider !== undefined && isProviderDisabled(provider)) {
        fail(`${provider} is currently disabled`);
      }
      if (effort !== undefined && effort !== null && !isEffortLevel(effort)) {
        fail(`--effort must be one of ${EFFORT_LIST}`);
      }
      const store = new ThreadStore();
      const project = isUpdate
        ? await (async () => {
            if (!targetQuery) fail("Specify the name or ID of the project to update");
            const existing = await resolveProject(store, targetQuery);
            return store.updateProject(existing.id, {
              name,
              cwd,
              additionalDirs: clearAdditionalDirs ? [] : additionalDirs,
              defaultProvider: provider as Thread["provider"] | undefined,
              defaultModel: model,
              defaultEffort: effort as EffortLevel | null | undefined,
              defaultFast: fast,
            });
          })()
        : await store.addProject({
            name,
            cwd: cwd ?? process.cwd(),
            additionalDirs,
            defaultProvider: provider as Thread["provider"] | undefined,
            defaultModel: model,
            defaultEffort: effort as EffortLevel | null | undefined,
            defaultFast: fast,
          });
      if (asJson) {
        console.log(JSON.stringify(project, null, 2));
      } else {
        console.log(formatProjectTsv(project));
      }
      return;
    }
    if (subcommand === "remove") {
      let targetQuery: string | undefined;
      let asJson = false;
      for (let index = 2; index < args.length; index++) {
        const arg = args[index];
        if (arg === "--help" || arg === "-h") {
          process.stdout.write(PROJECTS_HELP);
          return;
        }
        if (arg === "--json") asJson = true;
        else if (arg.startsWith("-")) fail(`Unknown option: ${arg}`);
        else if (!targetQuery) targetQuery = arg;
        else fail(`Unexpected argument: ${arg}`);
      }
      if (!targetQuery) fail("Specify the name or ID of the project to remove");
      const store = new ThreadStore();
      const existing = await resolveProject(store, targetQuery);
      await store.deleteProject(existing.id);
      if (asJson) {
        console.log(JSON.stringify({ removed: true, id: existing.id, name: existing.name }, null, 2));
      } else {
        console.log(`removed: ${existing.id}\t${existing.name}`);
      }
      return;
    }
    let asJson = false;
    for (let index = 1; index < args.length; index++) {
      const arg = args[index];
      if (arg === "--help" || arg === "-h") {
        process.stdout.write(PROJECTS_HELP);
        return;
      }
      if (arg === "--json") asJson = true;
      else fail(`Unknown option: ${arg}`);
    }
    const projects = await new ThreadStore().listProjects();
    if (asJson) {
      console.log(JSON.stringify(projects, null, 2));
      return;
    }
    if (projects.length === 0) {
      console.log("No projects");
      return;
    }
    for (const item of projects) {
      console.log(formatProjectTsv(item));
    }
    return;
  }
  if (command === "show") {
    let threadId: string | undefined;
    let mode: "last" | "all" | "json" = "last";
    for (let index = 1; index < args.length; index++) {
      const arg = args[index];
      if (arg === "--help" || arg === "-h") {
        process.stdout.write("Usage: shiori show <ID> [--last|--all|--json]\n");
        return;
      }
      if (arg === "--last") mode = "last";
      else if (arg === "--all") mode = "all";
      else if (arg === "--json") mode = "json";
      else if (arg.startsWith("-")) fail(`Unknown option: ${arg}`);
      else if (!threadId) threadId = arg;
      else fail(`Unexpected argument: ${arg}`);
    }
    if (!threadId || !isSafeId(threadId)) fail("Specify a valid thread ID");
    const thread = await new ThreadStore().get(threadId);
    if (!thread) fail(`Thread not found: ${threadId}`);
    if (mode === "json") {
      console.log(JSON.stringify(thread, null, 2));
      return;
    }
    const turnText = (turn: Thread["turns"][number]) =>
      turn.events
        .filter((event): event is Extract<typeof event, { type: "text" }> => event.type === "text")
        .map((event) => event.text)
        .join("");
    if (thread.turns.length === 0) {
      if (thread.draft?.prompt) {
        process.stdout.write(`${thread.draft.prompt}\n`);
      }
      return;
    }
    if (mode === "all") {
      for (let i = 0; i < thread.turns.length; i++) {
        const turn = thread.turns[i];
        const body = turnText(turn);
        process.stdout.write(`--- Turn ${i + 1} (${turn.status}) ---\n`);
        process.stdout.write(`> ${turn.prompt}\n\n`);
        if (body) process.stdout.write(`${body.endsWith("\n") ? body : `${body}\n`}`);
      }
      return;
    }
    const last = thread.turns[thread.turns.length - 1];
    const body = turnText(last);
    if (body) process.stdout.write(body.endsWith("\n") ? body : `${body}\n`);
    return;
  }
  if (command === "list") {
    let asJson = false;
    for (let index = 1; index < args.length; index++) {
      const arg = args[index];
      if (arg === "--help" || arg === "-h") {
        process.stdout.write("Usage: shiori list [--json]\n");
        return;
      }
      if (arg === "--json") asJson = true;
      else fail(`Unknown option: ${arg}`);
    }
    const store = new ThreadStore();
    const threads = await store.list();
    if (asJson) {
      const projects = await store.listProjects();
      const projectByCwd = new Map(projects.map((project) => [project.cwd, { id: project.id, name: project.name }]));
      const items = threads.map((thread) => ({
        id: thread.id,
        status: thread.status,
        provider: thread.provider,
        title: thread.title,
        cwd: thread.cwd,
        updatedAt: thread.updatedAt,
        lastTurnStatus: thread.turns.at(-1)?.status ?? null,
        project: projectByCwd.get(thread.cwd) ?? null,
      }));
      console.log(JSON.stringify(items, null, 2));
      return;
    }
    if (threads.length === 0) {
      console.log("No threads");
      return;
    }
    for (const thread of threads) {
      console.log(`${thread.status}\t${thread.provider}\t${thread.title}\t${thread.cwd}\t${thread.id}`);
    }
    return;
  }
  fail(`Unknown subcommand: ${command}`);
}

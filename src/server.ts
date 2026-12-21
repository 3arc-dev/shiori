import { execFile } from "node:child_process";
import { randomBytes, timingSafeEqual } from "node:crypto";
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import type { Socket } from "node:net";
import { mkdtempDisposable } from "node:fs/promises";
import { homedir, tmpdir } from "node:os";
import path from "node:path";
import { promisify } from "node:util";
import { fileURLToPath } from "node:url";
import { defaultAgyBin, parseAgyModelsOutput, parsePiModelsOutput } from "./adapters.ts";
import { RunnerManager, RunError } from "./runtime.ts";
import { HttpError } from "./errors.ts";
import { archiveRetentionDays, defaultStateDir, normalizeDraft, ThreadStore } from "./state.ts";
import { renderAppScript, renderUi } from "./ui.ts";
import { isEffortLevel, isPermissionMode, isProvider, isProviderDisabled, type ModelOption, type Thread } from "./types.ts";
import { environmentWithoutWebhookSecret } from "./webhook.ts";

const execFileAsync = promisify(execFile);

export interface ServerOptions {
  port?: number;
  stateDir?: string;
  launchSecret?: string;
}

export interface RunningServer {
  server: ReturnType<typeof createServer>;
  token: string;
  url: string;
  launchSecret: string;
  launchUrl: string;
  close(): Promise<void>;
}

export function defaultPort(): number {
  const raw = process.env.SHIORI_PORT || "4317";
  const port = Number(raw);
  if (!Number.isInteger(port) || port < 0 || port > 65_535) {
    throw new Error("SHIORI_PORT must be an integer from 0 to 65535");
  }
  return port;
}

export async function startServer(options: ServerOptions = {}): Promise<RunningServer> {
  const store = new ThreadStore(options.stateDir || defaultStateDir());
  await store.init();
  const runners = new RunnerManager(store);
  const token = randomBytes(32).toString("hex");
  const launchSecret = options.launchSecret ?? randomBytes(32).toString("hex");
  if (!/^[a-f0-9]{64}$/i.test(launchSecret)) {
    throw new Error("The launch secret must be 64 hexadecimal digits");
  }
  const sessions = new Set<string>();
  let launchUsed = false;
  let cookieName = "";
  const sockets = new Set<Socket>();
  const streams = new Set<{ response: ServerResponse; timer: NodeJS.Timeout; keepAlive: NodeJS.Timeout }>();
  let origin = "";
  let allowedHosts = new Set<string>();
  let cachedModels: { codex: ModelOption[]; pi: ModelOption[]; agy: ModelOption[] } | null = null;

  const server = createServer({ requireHostHeader: false }, (request, response) => {
    void handleRequest(request, response).catch((error: unknown) => {
      if (!response.headersSent) {
        json(response, error instanceof HttpError ? error.status : error instanceof RunError ? error.status : 500, {
          error: error instanceof Error ? error.message : "Server error",
        });
      } else {
        response.end();
      }
    });
  });
  server.on("connection", (socket) => {
    sockets.add(socket);
    socket.on("close", () => sockets.delete(socket));
  });

  function equalSecret(actual: string, expected: string): boolean {
    const left = Buffer.from(actual);
    const right = Buffer.from(expected);
    return left.length === right.length && timingSafeEqual(left, right);
  }

  function sessionFromCookie(request: IncomingMessage): string | undefined {
    const header = request.headers.cookie;
    if (typeof header !== "string") return undefined;
    for (const part of header.split(";")) {
      const [name, ...value] = part.trim().split("=");
      if (name === cookieName) return value.join("=");
    }
    return undefined;
  }

  function requireMutation(request: IncomingMessage): void {
    const header = request.headers["x-shiori-token"];
    const supplied = Array.isArray(header) ? "" : header || "";
    const expected = Buffer.from(token);
    const actual = Buffer.from(supplied);
    if (actual.length !== expected.length || !timingSafeEqual(actual, expected)) {
      throw new HttpError(403, "CSRF token mismatch");
    }
    const originHeader = request.headers.origin;
    const refererHeader = request.headers.referer;
    const source = Array.isArray(originHeader)
      ? undefined
      : originHeader !== undefined
        ? originHeader
        : Array.isArray(refererHeader)
          ? undefined
          : refererHeader;
    if (!source) throw new HttpError(403, "Origin is required");
    try {
      if (new URL(source).origin !== origin) throw new Error("origin mismatch");
    } catch {
      throw new HttpError(403, "Origin mismatch");
    }
  }

  async function handleRequest(request: IncomingMessage, response: ServerResponse): Promise<void> {
    const host = request.headers.host;
    if (typeof host !== "string" || !allowedHosts.has(host.toLowerCase())) {
      throw new HttpError(403, "Invalid Host header");
    }
    let url: URL;
    try {
      url = new URL(request.url || "/", origin || "http://127.0.0.1");
    } catch {
      throw new HttpError(400, "Invalid request URL");
    }
    if (request.method === "GET" && url.pathname === "/launch") {
      const supplied = url.searchParams.getAll("s");
      if (launchUsed || supplied.length !== 1 || !equalSecret(supplied[0], launchSecret)) {
        throw new HttpError(403, "Invalid launch secret");
      }
      launchUsed = true;
      const sessionId = randomBytes(32).toString("hex");
      sessions.add(sessionId);
      response.writeHead(303, {
        "Set-Cookie": `${cookieName}=${sessionId}; HttpOnly; SameSite=Strict; Path=/`,
        Location: "/",
        "Cache-Control": "no-store",
        "Referrer-Policy": "no-referrer",
      });
      response.end();
      return;
    }

    const sessionId = sessionFromCookie(request);
    if (!sessionId || !sessions.has(sessionId)) {
      if (url.pathname === "/") {
        response.writeHead(403, {
          "Content-Type": "text/html; charset=utf-8",
          "Cache-Control": "no-store",
          "Content-Security-Policy": "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'",
        });
        response.end(
          "<!doctype html><meta charset=\"utf-8\"><title>shiori</title><p>Open the URL printed by shiori after open:.</p>",
        );
      } else {
        throw new HttpError(401, "A valid session is required");
      }
      return;
    }

    if (request.method === "GET" && url.pathname === "/") {
      response.writeHead(200, {
        "Content-Type": "text/html; charset=utf-8",
        "Cache-Control": "no-store",
        "Content-Security-Policy":
          "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; frame-ancestors 'none'; form-action 'none'",
        "Referrer-Policy": "no-referrer",
        "X-Content-Type-Options": "nosniff",
      });
      response.end(renderUi(token, archiveRetentionDays()));
      return;
    }
    if (request.method === "GET" && url.pathname === "/app.js") {
      response.writeHead(200, {
        "Content-Type": "application/javascript; charset=utf-8",
        "Cache-Control": "no-store",
        "X-Content-Type-Options": "nosniff",
        "Referrer-Policy": "no-referrer",
      });
      response.end(renderAppScript());
      return;
    }

    const threadMatch = url.pathname.match(
      /^\/api\/threads\/([^/]+)(?:\/(events|draft|send|stop|permission|permission-mode|archive|unarchive))?$/,
    );
    let threadId: string | undefined;
    if (threadMatch) {
      try {
        threadId = decodeURIComponent(threadMatch[1]);
      } catch {
        throw new HttpError(400, "Invalid thread ID encoding");
      }
    }
    const action = threadMatch?.[2];

    if (request.method === "GET" && url.pathname === "/api/quota") {
      const rows = await fetchAiQuota();
      json(response, 200, { rows });
      return;
    }
    if (request.method === "GET" && url.pathname === "/api/models") {
      if (!cachedModels || url.searchParams.get("refresh") === "1") {
        cachedModels = await fetchAvailableModels();
      }
      json(response, 200, cachedModels);
      return;
    }
    if (request.method === "GET" && url.pathname === "/api/projects") {
      json(response, 200, await store.listProjects());
      return;
    }
    if (request.method === "POST" && url.pathname === "/api/projects") {
      requireMutation(request);
      const body = await readJson(request);
      if (typeof body.cwd !== "string" || !body.cwd.trim()) {
        throw new HttpError(400, "cwd is required");
      }
      if (body.name !== undefined && typeof body.name !== "string") {
        throw new HttpError(400, "Invalid name");
      }
      if (body.additionalDirs !== undefined && !Array.isArray(body.additionalDirs)) {
        throw new HttpError(400, "Invalid additionalDirs");
      }
      const project = await store.addProject({
        name: body.name,
        cwd: resolveCwd(body.cwd),
        additionalDirs: Array.isArray(body.additionalDirs)
          ? body.additionalDirs.map((item) => (typeof item === "string" ? resolveCwd(item) : (item as string)))
          : undefined,
        defaultProvider: body.defaultProvider as Thread["provider"] | undefined,
        defaultModel: body.defaultModel as string | null | undefined,
        defaultEffort: body.defaultEffort as Thread["effort"] | undefined,
        defaultFast: typeof body.defaultFast === "boolean" ? body.defaultFast : undefined,
        defaultPermissionMode: body.defaultPermissionMode as Thread["permissionMode"] | undefined,
      });
      json(response, 201, project);
      return;
    }
    const projectMatch = url.pathname.match(/^\/api\/projects\/([^/]+)$/);
    if (request.method === "PUT" && projectMatch) {
      requireMutation(request);
      let projectId: string;
      try {
        projectId = decodeURIComponent(projectMatch[1]);
      } catch {
        throw new HttpError(400, "Invalid project ID encoding");
      }
      const body = await readJson(request);
      if (body.additionalDirs !== undefined && !Array.isArray(body.additionalDirs)) {
        throw new HttpError(400, "Invalid additionalDirs");
      }
      const updated = await store.updateProject(projectId, {
        name: typeof body.name === "string" ? body.name : undefined,
        cwd: typeof body.cwd === "string" ? resolveCwd(body.cwd) : undefined,
        additionalDirs: Array.isArray(body.additionalDirs)
          ? body.additionalDirs.map((item) => (typeof item === "string" ? resolveCwd(item) : (item as string)))
          : undefined,
        defaultProvider: body.defaultProvider as Thread["provider"] | undefined,
        defaultModel: body.defaultModel as string | null | undefined,
        defaultEffort: body.defaultEffort as Thread["effort"] | undefined,
        defaultFast: typeof body.defaultFast === "boolean" ? body.defaultFast : undefined,
        defaultPermissionMode: body.defaultPermissionMode as Thread["permissionMode"] | undefined,
      });
      json(response, 200, updated);
      return;
    }
    if (request.method === "DELETE" && projectMatch) {
      requireMutation(request);
      let projectId: string;
      try {
        projectId = decodeURIComponent(projectMatch[1]);
      } catch {
        throw new HttpError(400, "Invalid project ID encoding");
      }
      await store.deleteProject(projectId);
      response.writeHead(204, { "Cache-Control": "no-store" });
      response.end();
      return;
    }
    if (request.method === "GET" && url.pathname === "/api/threads") {
      json(response, 200, await store.list());
      return;
    }
    if (request.method === "GET" && threadId && !action) {
      const thread = await store.get(threadId);
      if (!thread) throw new HttpError(404, "Thread not found");
      json(response, 200, thread);
      return;
    }
    if (request.method === "GET" && threadId && action === "events") {
      await streamEvents(threadId, response);
      return;
    }
    if (request.method === "POST" && url.pathname === "/api/drafts") {
      requireMutation(request);
      const body = await readJson(request);
      if (!isProvider(body.provider)) throw new HttpError(400, "Invalid provider");
      if (body.prompt !== undefined && typeof body.prompt !== "string") {
        throw new HttpError(400, "Invalid prompt");
      }
      if (body.model !== undefined && body.model !== null && typeof body.model !== "string") {
        throw new HttpError(400, "Invalid model");
      }
      if (body.cwd !== undefined && typeof body.cwd !== "string") {
        throw new HttpError(400, "Invalid cwd");
      }
      if (body.permissionMode !== undefined) {
        throw new HttpError(400, "Change permissionMode in the UI");
      }
      if (body.effort !== undefined && body.effort !== null && !isEffortLevel(body.effort)) {
        throw new HttpError(400, "Invalid effort");
      }
      if (body.fast !== undefined && typeof body.fast !== "boolean") {
        throw new HttpError(400, "Invalid fast");
      }
      const projects = await store.listProjects();
      const targetProject =
        typeof body.projectId === "string"
          ? projects.find((item) => item.id === body.projectId)
          : undefined;
      const effectiveCwd = targetProject?.cwd ?? (body.cwd ? resolveCwd(body.cwd) : process.cwd());
      const effectiveProvider = targetProject?.defaultProvider ?? body.provider;
      const effectiveModel =
        body.model !== undefined ? body.model : (targetProject?.defaultModel ?? null);
      const effectiveEffort =
        body.effort !== undefined ? body.effort : (targetProject?.defaultEffort ?? null);
      const effectiveFast =
        body.fast !== undefined ? body.fast : Boolean(targetProject?.defaultFast);
      let thread = await store.createDraft({
        provider: effectiveProvider,
        model: effectiveModel,
        cwd: effectiveCwd,
        prompt: body.prompt ?? "",
      });
      const effectiveAdditionalDirs = targetProject?.additionalDirs ?? [];
      if (effectiveEffort || effectiveFast || targetProject?.defaultPermissionMode || effectiveAdditionalDirs.length > 0) {
        thread = await store.update(thread.id, (latest) => {
          latest.effort = effectiveEffort;
          latest.fast = effectiveFast;
          if (effectiveAdditionalDirs.length > 0) {
            latest.additionalDirs = effectiveAdditionalDirs;
          }
          if (latest.draft) {
            latest.draft.effort = effectiveEffort;
            latest.draft.fast = effectiveFast;
          }
          if (targetProject?.defaultPermissionMode) {
            latest.permissionMode = targetProject.defaultPermissionMode;
          }
        });
      }
      json(response, 201, thread);
      return;
    }
    if (request.method === "PUT" && threadId && action === "draft") {
      requireMutation(request);
      const body = await readJson(request);
      const draft = normalizeDraft(body.draft);
      if (body.cwd !== undefined && typeof body.cwd !== "string") {
        throw new HttpError(400, "Invalid cwd");
      }
      if (body.permissionMode !== undefined) {
        throw new HttpError(400, "Change permissionMode in the UI");
      }
      if (runners.isRunning(threadId)) throw new HttpError(409, "Cannot edit a running thread");
      const requestedCwd = body.cwd;
      const thread = await store.update(threadId, (latest) => {
        if (!draft) throw new HttpError(400, "Invalid draft");
        if (latest.turns.length > 0 && draft.provider !== latest.provider) {
          throw new HttpError(400, "Cannot change the provider after a thread has run");
        }
        if (latest.turns.length === 0) {
          latest.provider = draft.provider;
          if (requestedCwd !== undefined) {
            latest.cwd = requestedCwd ? resolveCwd(requestedCwd) : latest.cwd;
          }
        } else if (requestedCwd !== undefined && requestedCwd && resolveCwd(requestedCwd) !== latest.cwd) {
          throw new HttpError(400, "Cannot change the cwd of an existing thread");
        }
        latest.model = draft.model;
        latest.effort = draft.effort ?? null;
        latest.fast = Boolean(draft.fast);
        latest.draft = draft;
        latest.status = "draft";
        if (latest.turns.length === 0) latest.title = titleFor(draft.prompt);
      });
      json(response, 200, thread);
      return;
    }
    if (request.method === "PUT" && threadId && action === "permission-mode") {
      requireMutation(request);
      const body = await readJson(request);
      if (!isPermissionMode(body.permissionMode)) {
        throw new HttpError(400, "Invalid permissionMode");
      }
      if (runners.isRunning(threadId)) throw new HttpError(409, "Cannot change the permission mode while the thread is running");
      const mode = body.permissionMode;
      const thread = await store.update(threadId, (latest) => {
        if (latest.status === "running" || latest.status === "waiting_permission") {
          throw new HttpError(409, "Cannot change the permission mode while the thread is running");
        }
        latest.permissionMode = mode;
      });
      json(response, 200, thread);
      return;
    }
    if (request.method === "POST" && threadId && action === "archive") {
      requireMutation(request);
      if (runners.isRunning(threadId)) throw new HttpError(409, "Cannot archive a running thread");
      const archived = await store.archive(threadId);
      await runners.forget(threadId);
      json(response, 200, archived);
      return;
    }
    if (request.method === "POST" && threadId && action === "unarchive") {
      requireMutation(request);
      const restored = await store.unarchive(threadId);
      json(response, 200, restored);
      return;
    }
    if (request.method === "POST" && threadId && action === "send") {
      requireMutation(request);
      await store.recoverInterruptedRun(threadId);
      const thread = await runners.send(threadId);
      json(response, 200, thread);
      return;
    }
    if (request.method === "POST" && threadId && action === "stop") {
      requireMutation(request);
      await runners.stop(threadId);
      json(response, 200, await store.get(threadId));
      return;
    }
    if (request.method === "POST" && threadId && action === "permission") {
      requireMutation(request);
      const body = await readJson(request);
      const rawOutcome = body.outcome;
      const outcome = asRecord(rawOutcome);
      if (typeof body.requestId !== "string" || !body.requestId || body.requestId.length > 256) {
        throw new HttpError(400, "requestId is required");
      }
      if (!outcome || outcome.outcome !== "selected" || typeof outcome.optionId !== "string") {
        throw new HttpError(400, "Invalid permission option");
      }
      await runners.answerPermission(threadId, body.requestId, outcome.optionId);
      json(response, 200, await store.get(threadId));
      return;
    }
    if (request.method === "DELETE" && threadId && !action) {
      requireMutation(request);
      if (runners.isRunning(threadId)) throw new HttpError(409, "Cannot delete a running thread");
      const thread = await store.get(threadId);
      if (!thread) throw new HttpError(404, "Thread not found");
      await store.delete(threadId);
      await runners.forget(threadId);
      response.writeHead(204, { "Cache-Control": "no-store" });
      response.end();
      return;
    }
    throw new HttpError(404, "Endpoint not found");
  }

  async function streamEvents(id: string, response: ServerResponse): Promise<void> {
    const thread = await store.get(id);
    if (!thread) throw new HttpError(404, "Thread not found");
    response.writeHead(200, {
      "Content-Type": "text/event-stream; charset=utf-8",
      "Cache-Control": "no-store",
      Connection: "keep-alive",
      "X-Accel-Buffering": "no",
      "X-Content-Type-Options": "nosniff",
    });
    response.write(`data: ${JSON.stringify(thread)}\n\n`);
    let previous = JSON.stringify(thread);
    const timer = setInterval(() => {
      void store
        .get(id)
        .then((latest) => {
          if (!latest) return;
          const serialized = JSON.stringify(latest);
          if (serialized !== previous) {
            previous = serialized;
            response.write(`data: ${serialized}\n\n`);
          }
        })
        .catch(() => response.end());
    }, 500);
    const keepAlive = setInterval(() => response.write(": keep-alive\n\n"), 15_000);
    const stream = { response, timer, keepAlive };
    streams.add(stream);
    response.on("close", () => {
      clearInterval(timer);
      clearInterval(keepAlive);
      streams.delete(stream);
    });
  }

  await new Promise<void>((resolve, reject) => {
    server.once("error", reject);
    server.listen(options.port ?? defaultPort(), "127.0.0.1", () => {
      server.off("error", reject);
      resolve();
    });
  });
  const address = server.address();
  if (!address || typeof address === "string") throw new Error("Could not get the server address");
  origin = `http://127.0.0.1:${address.port}`;
  cookieName = `shiori_${address.port}`;
  allowedHosts = new Set([`127.0.0.1:${address.port}`]);

  const archiveSweepTimer = setInterval(() => {
    void store.purgeExpiredArchives().catch(() => undefined);
  }, 60 * 60_000);
  archiveSweepTimer.unref();

  let closing: Promise<void> | undefined;
  const close = (): Promise<void> => {
    closing ??= (async () => {
      clearInterval(archiveSweepTimer);
      for (const stream of streams) {
        clearInterval(stream.timer);
        clearInterval(stream.keepAlive);
        stream.response.end();
      }
      streams.clear();
      sessions.clear();
      await runners.close();
      await store.clearChildren();
      await new Promise<void>((resolve) => {
        server.close(() => resolve());
        for (const socket of sockets) socket.destroy();
      });
      await store.clearServer(process.pid);
    })();
    return closing;
  };

  try {
    await store.publishServer({
      pid: process.pid,
      port: address.port,
      startedAt: new Date().toISOString(),
    });
  } catch (error) {
    await close();
    throw error;
  }

  return {
    server,
    token,
    url: origin,
    launchSecret,
    launchUrl: `${origin}/launch?s=${launchSecret}`,
    close,
  };
}

async function readJson(request: IncomingMessage): Promise<Record<string, unknown>> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of request) {
    const buffer = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
    size += buffer.length;
    if (size > 1_048_576) throw new HttpError(413, "Request is too large");
    chunks.push(buffer);
  }
  if (chunks.length === 0) return {};
  try {
    const value: unknown = JSON.parse(Buffer.concat(chunks).toString("utf8"));
    if (!value || typeof value !== "object" || Array.isArray(value)) {
      throw new Error("not an object");
    }
    return value as Record<string, unknown>;
  } catch {
    throw new HttpError(400, "Invalid JSON");
  }
}

function json(response: ServerResponse, status: number, value: unknown): void {
  response.writeHead(status, {
    "Content-Type": "application/json; charset=utf-8",
    "Cache-Control": "no-store",
    "X-Content-Type-Options": "nosniff",
    "Referrer-Policy": "no-referrer",
  });
  response.end(JSON.stringify(value));
}

function resolveCwd(cwd: string): string {
  const trimmed = cwd.trim();
  if (!trimmed) return process.cwd();
  if (trimmed === "~") return homedir();
  if (trimmed.startsWith("~/")) return path.resolve(homedir(), trimmed.slice(2));
  return path.resolve(trimmed);
}

function asRecord(value: unknown): Record<string, unknown> | undefined {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : undefined;
}

function titleFor(prompt: string): string {
  return prompt.trim().split(/\r?\n/, 1)[0]?.slice(0, 80) || "Untitled draft";
}

async function fetchAiQuota(): Promise<unknown[]> {
  const override = process.env.SHIORI_QUOTA_BIN;
  const env = environmentWithoutWebhookSecret();
  const cwd = override ? undefined : fileURLToPath(new URL("../", import.meta.url));
  try {
    await using build = override ? undefined : await mkdtempDisposable(path.join(tmpdir(), "shiori-quota-"));
    const bin = override || path.join(build!.path, "ai-quota");
    if (build) {
      await execFileAsync("go", ["build", "-o", bin, "./cmd/ai-quota"], {
        cwd,
        timeout: 60_000,
        env,
      });
    }
    const { stdout } = await execFileAsync(bin, ["--json"], {
      cwd,
      timeout: 20_000,
      maxBuffer: 1_048_576,
      env,
    });
    const parsed: unknown = JSON.parse(stdout);
    if (!Array.isArray(parsed)) throw new Error("Expected an array from ai-quota");
    return parsed;
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    throw new HttpError(503, `Could not get quota from ai-quota: ${message}`);
  }
}

async function fetchAvailableModels(): Promise<{
  codex: ModelOption[];
  pi: ModelOption[];
  agy: ModelOption[];
}> {
  const agyBin = process.env.SHIORI_AGY_BIN || defaultAgyBin();
  const piBin = process.env.SHIORI_PI_BIN || "pi";

  const [agyOut, piOut] = await Promise.all([
    // Skip disabled provider binaries to avoid making network requests.
    isProviderDisabled("agy")
      ? Promise.resolve("")
      : execFileAsync(agyBin, ["models"], { timeout: 15_000, maxBuffer: 1_048_576, env: environmentWithoutWebhookSecret() })
        .then((res) => res.stdout)
        .catch(() => ""),
    execFileAsync(piBin, ["--list-models"], { timeout: 15_000, maxBuffer: 1_048_576, env: environmentWithoutWebhookSecret() })
      .then((res) => res.stdout)
      .catch(() => ""),
  ]);

  const agy = parseAgyModelsOutput(agyOut);
  const parsedPi = parsePiModelsOutput(piOut);
  return { codex: parsedPi.codex, pi: parsedPi.pi, agy };
}

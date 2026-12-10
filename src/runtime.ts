import { randomUUID } from "node:crypto";
import { stat } from "node:fs/promises";
import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { createInterface } from "node:readline";
import {
  buildAgyCommand,
  buildCodexCommand,
  buildPiCommand,
  createParseContext,
  isReadOnlyCommand,
  parseCodexLine,
  parsePiLine,
} from "./adapters.ts";
import { processStartTime, type ThreadStore } from "./state.ts";
import type {
  AgentEvent,
  AvailableCommand,
  PermissionEvent,
  PermissionMode,
  PermissionOption,
  Thread,
  TurnStatus,
} from "./types.ts";
import { DEFAULT_PERMISSION_MODE, isProviderDisabled, isProviderSessionId } from "./types.ts";
import { environmentWithoutWebhookSecret, notifyWebhook } from "./webhook.ts";

export class RunError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

export interface RunHooks {
  event(event: AgentEvent, key?: string): void;
  sessionId(id: string): void;
  sessionTitle?(title: string): void;
  availableCommands?(commands: AvailableCommand[]): void;
  permission(event: PermissionEvent): void;
  complete(status: TurnStatus, message?: string): void;
}

export interface Runner {
  run(thread: Thread, prompt: string, hooks: RunHooks): Promise<TurnStatus>;
  stop(): void;
  dispose(): Promise<void>;
  alive(): boolean;
  answerPermission(requestId: string, optionId: string): boolean;
}

function record(value: unknown): Record<string, unknown> | undefined {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : undefined;
}

function registerChild(store: ThreadStore, child: ChildProcessWithoutNullStreams): void {
  if (!child.pid) return;
  const pid = child.pid;
  void store.registerChild({ pid, pgid: pid, startedAt: processStartTime(pid) }).catch((error: unknown) => {
    console.error("[shiori] Could not save child process information", error);
  });
}

function unregisterChild(store: ThreadStore, pid: number | undefined): void {
  if (!pid) return;
  void store.unregisterChild(pid).catch((error: unknown) => {
    console.error("[shiori] Could not remove child process information", error);
  });
}

function agyProcessError(context: string, stderr: string): string {
  const detail = stderr.trim().slice(-2_000);
  return detail ? `${context}: ${detail}` : context;
}

function delay(milliseconds: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, milliseconds));
}

function signalProcessGroup(child: ChildProcessWithoutNullStreams, signal: NodeJS.Signals): void {
  if (!child.pid) return;
  try {
    if (process.platform === "win32") child.kill(signal);
    else process.kill(-child.pid, signal);
  } catch {
    // The process may have already exited.
  }
}

async function waitForExit(child: ChildProcessWithoutNullStreams, timeout: number): Promise<boolean> {
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    if (child.exitCode !== null || child.signalCode !== null) return true;
    await delay(25);
  }
  return child.exitCode !== null || child.signalCode !== null;
}

async function terminateProcess(child: ChildProcessWithoutNullStreams): Promise<void> {
  signalProcessGroup(child, "SIGTERM");
  await waitForExit(child, 500);
  signalProcessGroup(child, "SIGKILL");
  await waitForExit(child, 1_000);
}

class JsonlRunner implements Runner {
  private child?: ChildProcessWithoutNullStreams;
  private stopping = false;
  private terminateTimer?: NodeJS.Timeout;
  private killTimer?: NodeJS.Timeout;
  private readonly command: { bin: string; args: string[]; stdin?: string };
  private readonly cwd: string;
  private readonly parse: (line: string) => {
    events: { event: AgentEvent; key?: string }[];
    sessionId?: string;
  };
  private readonly store: ThreadStore;

  constructor(
    command: { bin: string; args: string[]; stdin?: string },
    cwd: string,
    parse: (line: string) => { events: { event: AgentEvent; key?: string }[]; sessionId?: string },
    store: ThreadStore,
  ) {
    this.command = command;
    this.cwd = cwd;
    this.parse = parse;
    this.store = store;
  }

  alive(): boolean {
    return !!this.child && this.child.exitCode === null && this.child.signalCode === null;
  }

  run(_thread: Thread, _prompt: string, hooks: RunHooks): Promise<TurnStatus> {
    return new Promise((resolve) => {
      let settled = false;
      let stderr = "";
      const finish = (status: TurnStatus, message?: string) => {
        if (settled) return;
        settled = true;
        if (this.terminateTimer) clearTimeout(this.terminateTimer);
        if (this.killTimer) clearTimeout(this.killTimer);
        hooks.complete(status, message);
        resolve(status);
      };
      try {
        const child = spawn(this.command.bin, this.command.args, {
          cwd: this.cwd,
          env: environmentWithoutWebhookSecret(),
          stdio: ["pipe", "pipe", "pipe"],
          detached: process.platform !== "win32",
        });
        this.child = child;
        registerChild(this.store, child);
        if (this.command.stdin !== undefined) {
          child.stdin.end(this.command.stdin);
        } else {
          child.stdin.end();
        }
        const lines = createInterface({ input: child.stdout });
        lines.on("line", (line) => {
          const parsed = this.parse(line);
          if (parsed.sessionId) hooks.sessionId(parsed.sessionId);
          for (const item of parsed.events) hooks.event(item.event, item.key);
        });
        child.stderr.setEncoding("utf8");
        child.stderr.on("data", (chunk: string) => {
          stderr = (stderr + chunk).slice(-16_384);
        });
        child.on("error", (error) => finish("error", `Could not launch the provider: ${error.message}`));
        child.on("close", (code, signal) => {
          unregisterChild(this.store, child.pid);
          signalProcessGroup(child, "SIGKILL");
          if (this.stopping || signal === "SIGINT" || signal === "SIGTERM") {
            finish("stopped");
          } else if (code === 0) {
            finish("completed");
          } else {
            const detail = stderr.trim().slice(-2_000);
            finish(
              "error",
              `Provider exited with status ${code ?? "unknown"}${detail ? `: ${detail}` : ""}`,
            );
          }
        });
      } catch (error) {
        finish("error", error instanceof Error ? error.message : String(error));
      }
    });
  }

  answerPermission(_requestId: string, _optionId: string): boolean {
    return false;
  }

  stop(): void {
    this.stopping = true;
    const child = this.child;
    if (!child) return;
    signalProcessGroup(child, "SIGINT");
    this.terminateTimer = setTimeout(() => signalProcessGroup(child, "SIGTERM"), 2_000);
    this.killTimer = setTimeout(() => signalProcessGroup(child, "SIGKILL"), 3_000);
  }

  async dispose(): Promise<void> {
    if (this.terminateTimer) clearTimeout(this.terminateTimer);
    if (this.killTimer) clearTimeout(this.killTimer);
    if (this.child) await terminateProcess(this.child);
  }
}

export function createJsonlRunner(
  provider: "codex" | "pi",
  thread: Thread,
  prompt: string,
  store: ThreadStore,
  sessionId?: string,
): Runner {
  if (provider === "codex") {
    const command = buildCodexCommand(thread, prompt);
    const context = createParseContext();
    return new JsonlRunner(command, thread.cwd, (line) => parseCodexLine(line, context), store);
  }
  const id = sessionId || thread.providerSessionId || randomUUID();
  const command = buildPiCommand(thread, prompt, id);
  const context = createParseContext();
  return new JsonlRunner(command, thread.cwd, (line) => parsePiLine(line, context), store);
}

interface PendingRequest {
  resolve(value: unknown): void;
  reject(error: Error): void;
  timer?: NodeJS.Timeout;
}

interface PendingPermission {
  options: PermissionOption[];
  rpcId: number | string;
}

export class AgyRunner implements Runner {
  private child?: ChildProcessWithoutNullStreams;
  private nextId = 1;
  private initialized = false;
  private sessionId: string | null = null;
  private promptPending = false;
  private stopping = false;
  private closed = false;
  private sendFailure?: Error;
  private stderr = "";
  private readonly requests = new Map<number, PendingRequest>();
  private readonly permissions = new Map<string, PendingPermission>();
  private terminateTimer?: NodeJS.Timeout;
  private killTimer?: NodeJS.Timeout;
  private readonly cwd: string;
  private readonly store: ThreadStore;
  readonly permissionMode: PermissionMode;
  readonly additionalDirsKey: string;
  private readonly additionalDirs: readonly string[];

  constructor(
    cwd: string,
    store: ThreadStore,
    permissionMode: PermissionMode = DEFAULT_PERMISSION_MODE,
    additionalDirs: string[] = [],
  ) {
    this.cwd = cwd;
    this.store = store;
    this.permissionMode = permissionMode;
    this.additionalDirs = additionalDirs;
    this.additionalDirsKey = additionalDirs.join("\0");
    const command = buildAgyCommand(process.env, undefined, permissionMode, additionalDirs);
    const child = spawn(command.bin, command.args, {
      cwd,
      env: environmentWithoutWebhookSecret(),
      stdio: ["pipe", "pipe", "pipe"],
      detached: process.platform !== "win32",
    });
    this.child = child;
    registerChild(this.store, child);
    child.stdin.on("error", (error: Error) => this.failTransport(error));
    const lines = createInterface({ input: child.stdout });
    lines.on("line", (line) => this.handleLine(line));
    child.stderr.setEncoding("utf8");
    child.stderr.on("data", (chunk: string) => {
      this.stderr = (this.stderr + chunk).slice(-16_384);
    });
    child.on("error", (error: Error) => {
      this.rejectAll(new Error(agyProcessError(`Could not launch agy (${error.message})`, this.stderr)));
    });
    child.on("close", (_code, _signal) => {
      unregisterChild(this.store, child.pid);
      signalProcessGroup(child, "SIGKILL");
      this.closed = true;
      this.rejectAll(new Error(agyProcessError("The agy process exited", this.stderr)));
    });
  }

  alive(): boolean {
    return !!this.child && !this.closed && this.child.exitCode === null && this.child.signalCode === null;
  }

  private send(value: unknown): void {
    if (!this.alive()) throw new Error("The agy process is not running");
    const payload = `${JSON.stringify(value)}\n`;
    try {
      this.child!.stdin.write(payload, (error?: Error | null) => {
        if (error) this.failTransport(error);
      });
    } catch (error) {
      this.failTransport(error instanceof Error ? error : new Error(String(error)));
      throw error;
    }
  }

  private failTransport(error: Error): void {
    if (this.sendFailure) return;
    this.sendFailure = error;
    const message = agyProcessError("Could not send a request to agy", this.stderr);
    if (this.child) signalProcessGroup(this.child, "SIGKILL");
    this.closed = true;
    this.rejectAll(new Error(message));
  }

  private notify(method: string, params: unknown): void {
    this.send({ jsonrpc: "2.0", method, params });
  }

  private request(method: string, params: unknown, timeout = 15_000): Promise<Record<string, unknown>> {
    const id = this.nextId++;
    return new Promise((resolve, reject) => {
      let timer: NodeJS.Timeout | undefined;
      if (timeout > 0) {
        timer = setTimeout(() => {
          this.requests.delete(id);
          reject(new Error(`agy method ${method} timed out`));
        }, timeout);
      }
      this.requests.set(id, { resolve: (value) => resolve(record(value) ?? {}), reject, timer });
      try {
        this.send({ jsonrpc: "2.0", id, method, params });
      } catch (error) {
        if (timer) clearTimeout(timer);
        this.requests.delete(id);
        const failure = error instanceof Error ? error : new Error(String(error));
        this.failTransport(failure);
        reject(failure);
      }
    });
  }

  private respond(id: number | string, result: unknown): void {
    this.send({ jsonrpc: "2.0", id, result });
  }

  private respondError(id: number | string, code: number, message: string): void {
    this.send({ jsonrpc: "2.0", id, error: { code, message } });
  }

  private rejectAll(error: Error): void {
    for (const pending of this.requests.values()) {
      if (pending.timer) clearTimeout(pending.timer);
      pending.reject(error);
    }
    this.requests.clear();
    if (this.alive()) {
      for (const pending of this.permissions.values()) {
        this.respondError(pending.rpcId, -32000, "The agy process exited");
      }
    }
    this.permissions.clear();
  }

  private handleLine(line: string): void {
    let value: Record<string, unknown>;
    try {
      const parsed: unknown = JSON.parse(line);
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return;
      value = parsed as Record<string, unknown>;
    } catch {
      this.updateHook?.event({ type: "raw", line: line.slice(0, 20_000) });
      return;
    }
    const hasMethod = typeof value.method === "string";
    const hasId = typeof value.id === "number" || typeof value.id === "string";
    if (hasMethod && hasId) {
      void this.handleRequest(value.method as string, value.id as number | string, value.params);
      return;
    }
    if (hasId && !hasMethod) {
      const id = Number(value.id);
      const pending = this.requests.get(id);
      if (!pending) return;
      this.requests.delete(id);
      if (pending.timer) clearTimeout(pending.timer);
      if (value.error) {
        const error = record(value.error);
        const failure = new Error(String(error?.message ?? "agy RPC error")) as Error & { code?: number };
        if (typeof error?.code === "number") failure.code = error.code;
        pending.reject(failure);
      } else {
        pending.resolve(value.result);
      }
      return;
    }
    if (hasMethod && !hasId) {
      if (value.method === "session/update") {
        this.handleSessionUpdate(record(value.params) ?? {}, this.updateHook);
      }
    }
  }

  private async handleRequest(method: string, id: number | string, rawParams: unknown): Promise<void> {
    const params = record(rawParams) ?? {};
    if (method === "session/request_permission") {
      const requestId = String(params.requestId ?? id);
      const toolCall = record(params.toolCall);
      const options = Array.isArray(params.options)
        ? params.options
            .map((option) => record(option))
            .filter((option): option is Record<string, unknown> => !!option && typeof option.optionId === "string")
            .map((option) => ({
              optionId: String(option.optionId),
              name: String(option.name ?? option.optionId),
              kind: typeof option.kind === "string" ? option.kind : undefined,
            }))
        : [];
      const title = String(toolCall?.title ?? params.title ?? "Permission Request");
      const rawInput = record(toolCall?.rawInput);
      const command = rawInput?.CommandLine ?? rawInput?.command;
      const commandCwd = rawInput?.Cwd === undefined ? rawInput?.cwd : rawInput.Cwd;
      if (
        this.permissionMode === "read_only" &&
        toolCall?.kind === "execute" &&
        rawInput &&
        typeof command === "string" &&
        typeof commandCwd === "string" &&
        Object.keys(rawInput).every((key) =>
          ["CommandLine", "command", "Cwd", "cwd", "SafeToAutoRun", "WaitMsBeforeAsync"].includes(key),
        ) &&
        (rawInput.CommandLine === undefined || rawInput.command === undefined || rawInput.CommandLine === rawInput.command) &&
        (rawInput.Cwd === undefined || rawInput.cwd === undefined || rawInput.Cwd === rawInput.cwd) &&
        isReadOnlyCommand(command, this.cwd, this.additionalDirs, commandCwd)
      ) {
        const allowOption = options.find((option) => option.kind === "allow_once");
        if (allowOption) {
          this.respond(id, { outcome: { outcome: "selected", optionId: allowOption.optionId } });
          this.updateHook?.event({
            type: "permission",
            requestId,
            title,
            options,
            decision: allowOption.optionId,
            autoApproved: true,
            autoApprovedReason: "read_only",
          });
          return;
        }
      }
      this.permissions.set(requestId, { options, rpcId: id });
      this.lastPermission = {
        type: "permission",
        requestId,
        title,
        options,
      };
      this.permissionHook?.(this.lastPermission);
      return;
    }
    // Leave fs/*, terminal/*, and other unsupported methods unhandled.
    this.respondError(id, -32601, `Unsupported method: ${method}`);
  }

  private lastPermission?: PermissionEvent;
  private permissionHook?: (event: PermissionEvent) => void;

  private async ensureInitialized(hooks: RunHooks): Promise<void> {
    if (this.initialized) return;
    await this.request("initialize", {
      protocolVersion: 1,
      clientCapabilities: {
        fs: { readTextFile: false, writeTextFile: false },
        terminal: false,
      },
      clientInfo: { name: "shiori", version: "0.1.0" },
    });
    this.initialized = true;
    hooks.event({
      type: "raw",
      line: "Initialized agy ACP",
    });
  }

  async run(thread: Thread, prompt: string, hooks: RunHooks): Promise<TurnStatus> {
    this.updateHook = hooks;
    this.permissionHook = hooks.permission;
    this.stopping = false;
    if (this.terminateTimer) clearTimeout(this.terminateTimer);
    if (this.killTimer) clearTimeout(this.killTimer);
    await this.ensureInitialized(hooks);
    if (!this.sessionId) {
      if (thread.providerSessionId) {
        try {
          const loaded = await this.request("session/load", {
            sessionId: thread.providerSessionId,
            cwd: thread.cwd,
            mcpServers: [],
          });
          const loadedId =
            typeof loaded.sessionId === "string" ? loaded.sessionId : thread.providerSessionId;
          if (!isProviderSessionId("agy", loadedId)) {
            throw new Error("agy returned an invalid session ID");
          }
          this.sessionId = loadedId;
          if (loadedId !== thread.providerSessionId) hooks.sessionId(loadedId);
        } catch (error) {
          const code = error && typeof error === "object" && "code" in error ? (error as { code?: unknown }).code : undefined;
          const message = error instanceof Error ? error.message : String(error);
          const missingSession = code === -32602 && /^(?:not found|unknown session\b|session.*\bnot found\b)/i.test(message);
          if (code !== -32601 && !missingSession) throw error;
          hooks.event({
            type: "raw",
            line: "Created a new agy session because the previous session could not be restored",
          });
        }
      }
      if (!this.sessionId) {
        const created = await this.request("session/new", { cwd: thread.cwd, mcpServers: [] });
        this.sessionId = String(created.sessionId ?? "");
        if (!this.sessionId) throw new Error("agy did not return sessionId");
        hooks.sessionId(this.sessionId);
      }
    }
    if (thread.model) {
      try {
        await this.request("session/set_model", {
          sessionId: this.sessionId,
          modelId: thread.model,
        });
      } catch (error) {
        hooks.event({
          type: "raw",
          line: `Could not set the requested agy model: ${error instanceof Error ? error.message : String(error)}`,
        });
      }
    }
    this.promptPending = true;
    try {
      const result = await this.request(
        "session/prompt",
        { sessionId: this.sessionId, prompt: [{ type: "text", text: prompt }] },
        0,
      );
      if (this.terminateTimer) clearTimeout(this.terminateTimer);
      if (this.killTimer) clearTimeout(this.killTimer);
      return result.stopReason === "cancelled" || this.stopping ? "stopped" : "completed";
    } finally {
      this.promptPending = false;
    }
  }

  setUpdateHooks(hooks: RunHooks): void {
    this.updateHook = hooks;
  }

  private handleSessionUpdate(
    params: Record<string, unknown>,
    hooks: RunHooks | undefined,
  ): void {
    if (!hooks) return;
    const update = record(params.update);
    if (!update) return;
    const kind = update.sessionUpdate;
    if (kind === "agent_message_chunk") {
      const content = record(update.content);
      if (content?.type === "text" && typeof content.text === "string") {
        hooks.event({ type: "text", text: content.text });
      }
      return;
    }
    if (kind === "agent_thought_chunk") {
      const content = record(update.content);
      if (content?.type === "text" && typeof content.text === "string") {
        hooks.event({ type: "thought", text: content.text });
      }
      return;
    }
    if (kind === "usage_update") {
      if (typeof update.used === "number") {
        hooks.event({
          type: "usage",
          used: update.used,
          size: typeof update.size === "number" ? update.size : undefined,
        });
      }
      return;
    }
    if (kind === "session_info_update") {
      if (typeof update.title === "string" && update.title.trim()) {
        hooks.sessionTitle?.(update.title.trim());
      }
      return;
    }
    if (kind === "available_commands_update") {
      if (Array.isArray(update.availableCommands)) {
        const commands: AvailableCommand[] = update.availableCommands
          .map((item) => record(item))
          .filter((item): item is Record<string, unknown> => !!item && typeof item.name === "string")
          .map((item) => ({
            name: String(item.name),
            description: typeof item.description === "string" ? item.description : undefined,
          }));
        hooks.availableCommands?.(commands);
      }
      return;
    }
    if (kind === "tool_call" || kind === "tool_call_update") {
      const id = String(update.toolCallId ?? "");
      if (!id) return;
      const key = `agy:${id}`;
      const content = Array.isArray(update.content)
        ? update.content.map((part) => record(part)?.text ?? record(part)?.content).filter(Boolean)
        : undefined;
      hooks.event(
        {
          type: "tool",
          name: String(update.title ?? "tool"),
          input: update.rawInput ?? null,
          output: update.rawOutput ?? (content?.length ? content.join("\n") : null),
          status: String(update.status ?? (kind === "tool_call" ? "pending" : "running")),
        },
        key,
      );
      return;
    }
    hooks.event({ type: "raw", line: JSON.stringify(update) });
  }

  // Keep the notification hook so session/update reaches the current run.
  private updateHook?: RunHooks;

  answerPermission(requestId: string, optionId: string): boolean {
    const pending = this.permissions.get(requestId);
    if (!pending || !pending.options.some((option) => option.optionId === optionId)) return false;
    this.permissions.delete(requestId);
    if (this.lastPermission?.requestId === requestId) {
      this.lastPermission.decision = optionId;
    }
    try {
      this.respond(pending.rpcId, { outcome: { outcome: "selected", optionId } });
      return true;
    } catch {
      return false;
    }
  }

  stop(): void {
    this.stopping = true;
    for (const pending of this.permissions.values()) {
      this.respond(pending.rpcId, { outcome: { outcome: "cancelled" } });
    }
    this.permissions.clear();
    if (this.lastPermission && !this.lastPermission.decision) this.lastPermission.decision = "cancelled";
    if (this.alive() && this.initialized && this.sessionId && this.promptPending) {
      this.notify("session/cancel", { sessionId: this.sessionId });
    }
    if (!this.alive()) return;
    this.terminateTimer = setTimeout(() => signalProcessGroup(this.child!, "SIGTERM"), 3_000);
    this.killTimer = setTimeout(() => signalProcessGroup(this.child!, "SIGKILL"), 5_000);
  }

  async dispose(): Promise<void> {
    if (this.terminateTimer) clearTimeout(this.terminateTimer);
    if (this.killTimer) clearTimeout(this.killTimer);
    if (this.child) await terminateProcess(this.child);
  }
}

export interface RunnerManagerOptions {
  maxAgyRunners?: number;
  agyIdleMs?: number;
  sweepIntervalMs?: number;
  notifyWebhook?: string;
}

interface ActiveRun {
  runner: Runner | null;
  running: boolean;
  stopping: boolean;
  turnId: string;
  toolIndexes: Map<string, number>;
  lastUsedAt: number;
  pendingWrites: Promise<void>;
  completing?: Promise<void>;
  done?: Promise<void>;
}

export class RunnerManager {
  private readonly active = new Map<string, ActiveRun>();
  private readonly sending = new Set<string>();
  private readonly store: ThreadStore;
  private readonly maxAgyRunners: number;
  private readonly agyIdleMs: number;
  private readonly sweepTimer: NodeJS.Timeout;
  private readonly webhookOverride?: string;

  constructor(store: ThreadStore, options: RunnerManagerOptions = {}) {
    this.store = store;
    this.webhookOverride = options.notifyWebhook;
    this.maxAgyRunners = options.maxAgyRunners ?? 4;
    this.agyIdleMs = options.agyIdleMs ?? 5 * 60_000;
    const sweepIntervalMs = options.sweepIntervalMs ?? 30_000;
    this.sweepTimer = setInterval(() => this.sweepIdleAgyRunners(), sweepIntervalMs);
    this.sweepTimer.unref();
  }

  isRunning(id: string): boolean {
    return this.active.get(id)?.running === true;
  }

  async send(id: string, cliDraftUpdatedAt?: string): Promise<Thread> {
    if (this.isRunning(id) || this.sending.has(id)) {
      throw new RunError(409, "The thread is already running");
    }
    this.sending.add(id);
    try {
      const current = await this.store.get(id);
      if (!current) throw new RunError(404, "Thread not found");
      if (isProviderDisabled(current.provider)) throw new RunError(400, current.provider + " is currently disabled");
      if (current.status === "running" || current.status === "waiting_permission") {
        throw new RunError(409, "Cannot send a prompt while the thread is running");
      }
      if (current.archivedAt) {
        throw new RunError(409, "Restore the archived thread before sending a prompt");
      }
      if (!current.draft?.prompt.trim()) throw new RunError(400, "No draft");
      const cwdStat = await stat(current.cwd).catch(() => undefined);
      if (!cwdStat?.isDirectory()) {
        throw new RunError(400, `Working directory does not exist: ${current.cwd}`);
      }
      for (const extraDir of current.additionalDirs ?? []) {
        const extraStat = await stat(extraDir).catch(() => undefined);
        if (!extraStat?.isDirectory()) {
          throw new RunError(400, `Additional directory does not exist: ${extraDir}`);
        }
      }
      const turnId = randomUUID();
      const runnerStartedAt = processStartTime(process.pid);
      if (!runnerStartedAt) throw new RunError(500, "Could not get the runner start time");
      const previous = this.active.get(id);
      const desiredDirsKey = (current.additionalDirs ?? []).join("\0");
      if (
        previous?.runner instanceof AgyRunner &&
        (previous.runner.permissionMode !== (current.permissionMode ?? DEFAULT_PERMISSION_MODE) ||
          previous.runner.additionalDirsKey !== desiredDirsKey)
      ) {
        this.active.delete(id);
        await previous.runner.dispose();
      }
      const reusable = this.active.get(id);
      this.sweepIdleAgyRunners();
      if (current.provider === "agy" && !reusable?.runner?.alive()) {
        while (this.residentAgyRunners().length >= this.maxAgyRunners) {
          if (!this.evictOldestIdleAgyRunner()) {
            throw new RunError(429, "The agy process limit has been reached");
          }
        }
      }
      const active: ActiveRun = {
        runner: reusable?.runner ?? null,
        running: true,
        stopping: false,
        turnId,
        toolIndexes: new Map(),
        lastUsedAt: Date.now(),
        pendingWrites: Promise.resolve(),
      };
      const thread = await this.store.update(id, (draftThread) => {
        if (draftThread.status === "running" || draftThread.status === "waiting_permission") {
          throw new RunError(409, "Cannot send a prompt while the thread is running");
        }
        if (draftThread.archivedAt) {
          throw new RunError(409, "Restore the archived thread before sending a prompt");
        }
        if (cliDraftUpdatedAt !== undefined && draftThread.draft?.provider === "agy") {
          throw new RunError(409, "Launch agy from the UI");
        }
        if (
          draftThread.updatedAt !== (cliDraftUpdatedAt ?? current.updatedAt) ||
          draftThread.cwd !== current.cwd ||
          draftThread.permissionMode !== current.permissionMode ||
          (draftThread.additionalDirs ?? []).join("\0") !== desiredDirsKey ||
          draftThread.draft?.provider !== current.draft?.provider ||
          draftThread.draft?.prompt !== current.draft?.prompt
        ) {
          throw new RunError(409, "The draft changed");
        }
        const draft = draftThread.draft;
        if (!draft?.prompt.trim()) throw new RunError(400, "No draft");
        draftThread.provider = draft.provider;
        draftThread.model = draft.model;
        draftThread.effort = draft.effort ?? null;
        draftThread.fast = Boolean(draft.fast);
        if (draftThread.provider === "pi" && !draftThread.providerSessionId) {
          draftThread.providerSessionId = randomUUID();
        }
        draftThread.turns.push({
          id: turnId,
          prompt: draft.prompt,
          sentAt: new Date().toISOString(),
          events: [{ type: "status", status: "running" }],
          status: "running",
        });
        draftThread.draft = null;
        draftThread.status = "running";
        draftThread.runnerPid = process.pid;
        draftThread.runnerStartedAt = runnerStartedAt;
      });
      this.active.set(id, active);
      active.done = this.launch(id, thread, thread.turns.at(-1)!.prompt, active);
      void active.done;
      return thread;
    } finally {
      this.sending.delete(id);
    }
  }

  async wait(id: string): Promise<Thread> {
    const active = this.active.get(id);
    if (active?.done) {
      await active.done;
    }
    const completed = await this.store.get(id);
    if (!completed) throw new RunError(404, "Thread not found");
    return completed;
  }

  private enqueueWrite(
    id: string,
    active: ActiveRun,
    context: string,
    mutate: (latest: Thread) => void,
  ): void {
    active.pendingWrites = active.pendingWrites.then(async () => {
      if (this.active.get(id) !== active) return;
      try {
        await this.store.update(id, mutate);
      } catch (error: unknown) {
        this.handleWriteFailure(id, active, error, context);
      }
    });
  }

  private async launch(id: string, thread: Thread, prompt: string, active: ActiveRun): Promise<void> {
    const hooks: RunHooks = {
      event: (event, key) => {
        if (this.active.get(id) !== active) return;
        this.enqueueWrite(id, active, "save the event", (latest) => this.appendEvent(latest, active, event, key));
      },
      sessionId: (sessionId) => {
        if (this.active.get(id) !== active) return;
        if (!isProviderSessionId(thread.provider, sessionId)) {
          hooks.event({ type: "error", message: "The provider returned an invalid session ID" });
          return;
        }
        this.enqueueWrite(id, active, "save the session ID", (latest) => {
          if (latest.turns.some((turn) => turn.id === active.turnId)) {
            latest.providerSessionId = sessionId;
          }
        });
      },
      sessionTitle: (title) => {
        if (this.active.get(id) !== active) return;
        const normalized = title.trim().slice(0, 80);
        if (!normalized) return;
        this.enqueueWrite(id, active, "save the title", (latest) => {
          if (!latest.title || latest.title === "Untitled draft" || latest.title === "\u7121\u984c\u306e\u4e0b\u66f8\u304d") {
            latest.title = normalized;
          }
        });
      },
      availableCommands: (commands) => {
        if (this.active.get(id) !== active) return;
        this.enqueueWrite(id, active, "save the command list", (latest) => {
          latest.availableCommands = commands;
        });
      },
      permission: (event) => {
        if (this.active.get(id) !== active) return;
        this.enqueueWrite(id, active, "save the permission request", (latest) => {
          const turn = latest.turns.find((item) => item.id === active.turnId);
          if (!turn) return;
          turn.events.push(event);
          latest.status = "waiting_permission";
        });
      },
      complete: (status, message) => this.complete(id, active, status, message),
    };
    try {
      let runner = active.runner;
      if (!runner || !runner.alive()) {
        runner =
          thread.provider === "agy"
            ? new AgyRunner(
                thread.cwd,
                this.store,
                thread.permissionMode ?? DEFAULT_PERMISSION_MODE,
                thread.additionalDirs ?? [],
              )
            : createJsonlRunner(thread.provider, thread, prompt, this.store, thread.providerSessionId ?? undefined);
        active.runner = runner;
        if (thread.provider === "agy") {
          (runner as AgyRunner).setUpdateHooks(hooks);
        }
      }
      const status = await runner.run(thread, prompt, hooks);
      await this.complete(id, active, status);
    } catch (error) {
      if (active.runner instanceof AgyRunner) await active.runner.dispose();
      await this.complete(id, active, "error", error instanceof Error ? error.message : String(error));
    }
  }

  private handleWriteFailure(
    id: string,
    active: ActiveRun,
    error: unknown,
    context: string,
  ): void {
    const message = error instanceof Error ? error.message : String(error);
    console.error(`[shiori] Could not ${context}: ${message}`);
    if (this.active.get(id) === active) {
      active.running = false;
      this.active.delete(id);
      active.runner?.stop();
      void active.runner?.dispose().catch((disposeError: unknown) => {
        console.error("[shiori] Could not clean up the provider process", disposeError);
      });
    }
    void this.store
      .update(id, (thread) => {
        const turn = thread.turns.find((item) => item.id === active.turnId);
        if (!turn || thread.turns.at(-1) !== turn || thread.runnerPid !== process.pid) return;
        turn.status = "error";
        thread.status = "error";
        delete thread.runnerPid;
        delete thread.runnerStartedAt;
        turn.events.push({ type: "error", message: `Could not ${context}: ${message}` });
        turn.events.push({ type: "status", status: "error" });
      })
      .then((updated) => this.recordCompletionEvent(updated, active.turnId, "error", `Could not ${context}: ${message}`))
      .catch((retryError: unknown) => {
        console.error("[shiori] Could not save the error state", retryError);
      });
  }

  private async recordCompletionEvent(
    thread: Thread,
    turnId: string,
    status: TurnStatus,
    message?: string,
  ): Promise<void> {
    const turn = thread.turns.find((item) => item.id === turnId);
    const lastError =
      message ??
      turn?.events.findLast((event): event is Extract<typeof event, { type: "error" }> => event.type === "error")
        ?.message ??
      null;
    try {
      await this.store.appendCompletionEvent({
        event: "turn.finished",
        timestamp: new Date().toISOString(),
        threadId: thread.id,
        turnId,
        provider: thread.provider,
        status,
        threadStatus: thread.status,
        cwd: thread.cwd,
        exitCode: status === "completed" ? 0 : 1,
        error: lastError,
      });
    } catch (error: unknown) {
      console.error("[shiori] Could not record the completion event", error);
    }
    await notifyWebhook(this.store, thread, turnId, status, this.webhookOverride);
  }

  private appendEvent(thread: Thread, active: ActiveRun, event: AgentEvent, key?: string): void {
    const turn = thread.turns.find((item) => item.id === active.turnId);
    if (!turn) return;
    if (event.type === "text") {
      const previous = turn.events.at(-1);
      if (previous?.type === "text") previous.text += event.text;
      else turn.events.push(event);
      return;
    }
    if (event.type === "thought") {
      const existing = turn.events.find((item) => item.type === "thought");
      if (existing?.type === "thought") existing.text += event.text;
      else turn.events.push(event);
      return;
    }
    if (event.type === "usage") {
      const existing = turn.events.find((item) => item.type === "usage");
      if (existing?.type === "usage") {
        existing.used = event.used;
        existing.size = event.size;
      } else {
        turn.events.push(event);
      }
      return;
    }
    if (event.type === "tool" && key) {
      const existing = active.toolIndexes.get(key);
      const previous = existing === undefined ? undefined : turn.events[existing];
      if (previous?.type === "tool") {
        previous.name = event.name && event.name !== "tool" ? event.name : previous.name;
        previous.input = event.input ?? previous.input;
        previous.output = event.output ?? previous.output;
        previous.status = event.status || previous.status;
        return;
      }
      active.toolIndexes.set(key, turn.events.length);
    }
    turn.events.push(event);
  }

  private complete(id: string, active: ActiveRun, status: TurnStatus, message?: string): Promise<void> {
    if (active.completing) return active.completing;
    if (this.active.get(id) !== active || !active.running) return Promise.resolve();
    active.completing = (async () => {
      await active.pendingWrites;
      if (this.active.get(id) !== active || !active.running) return;
      active.running = false;
      const finalStatus = active.stopping ? "stopped" : status;
      try {
        const updated = await this.store.update(id, (thread) => {
          const turn = thread.turns.find((item) => item.id === active.turnId);
          if (!turn) return;
          turn.status = finalStatus;
          if (message) turn.events.push({ type: "error", message });
          turn.events.push({
            type: "status",
            status: finalStatus === "completed" ? "idle" : finalStatus,
          });
          thread.status = finalStatus === "completed" ? "idle" : finalStatus;
          delete thread.runnerPid;
          delete thread.runnerStartedAt;
          if (finalStatus === "stopped") {
            for (const event of turn.events) {
              if (event.type === "permission" && !event.decision) event.decision = "cancelled";
            }
          }
        });
        await this.recordCompletionEvent(updated, active.turnId, finalStatus, message);
      } catch (error) {
        this.handleWriteFailure(id, active, error, "save the run result");
        return;
      }
      if (!(active.runner instanceof AgyRunner) || !active.runner.alive()) {
        this.active.delete(id);
      } else {
        active.lastUsedAt = Date.now();
      }
    })();
    return active.completing;
  }

  private residentAgyRunners(): ActiveRun[] {
    return [...this.active.values()].filter(
      (active) => active.runner instanceof AgyRunner && active.runner.alive(),
    );
  }

  private evictOldestIdleAgyRunner(): boolean {
    const oldest = this.residentAgyRunners()
      .filter((active) => !active.running)
      .sort((a, b) => a.lastUsedAt - b.lastUsedAt)[0];
    if (!oldest) return false;
    const id = [...this.active].find(([, active]) => active === oldest)?.[0];
    if (id === undefined) return false;
    this.active.delete(id);
    void oldest.runner?.dispose().catch((error: unknown) => {
      console.error("[shiori] Could not clean up the idle agy process", error);
    });
    return true;
  }

  private sweepIdleAgyRunners(): void {
    for (const active of this.residentAgyRunners()) {
      if (active.running || Date.now() - active.lastUsedAt < this.agyIdleMs) continue;
      this.evictOldestIdleAgyRunner();
    }
  }

  async answerPermission(
    id: string,
    requestId: string,
    optionId: string,
  ): Promise<void> {
    const active = this.active.get(id);
    if (!requestId || !active?.runner?.answerPermission(requestId, optionId)) {
      throw new RunError(400, "Permission request not found");
    }
    try {
      await this.store.update(id, (thread) => {
        const turn = thread.turns.find((item) => item.id === active.turnId);
        const permission = turn?.events.findLast(
          (event): event is PermissionEvent => event.type === "permission" && event.requestId === requestId,
        );
        if (permission) permission.decision = optionId;
        if (thread.status === "waiting_permission") thread.status = "running";
      });
    } catch (error) {
      this.handleWriteFailure(id, active, error, "save the permission response");
      throw error;
    }
  }

  async stop(id: string): Promise<void> {
    const active = this.active.get(id);
    if (!active?.running) throw new RunError(409, "The thread is not running");
    if (!active.stopping) {
      active.stopping = true;
      active.runner?.stop();
    }
    await active.done;
  }

  async forget(id: string): Promise<void> {
    const active = this.active.get(id);
    this.active.delete(id);
    await active?.runner?.dispose();
  }

  async close(): Promise<void> {
    clearInterval(this.sweepTimer);
    const runs = [...this.active.values()];
    await Promise.allSettled(runs.map(async (active) => {
      if (active.running) active.stopping = true;
      await active.runner?.dispose();
      await active.done;
    }));
    this.active.clear();
  }
}

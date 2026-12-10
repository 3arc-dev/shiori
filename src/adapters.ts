import { randomUUID } from "node:crypto";
import { accessSync, constants as fsConstants, realpathSync, statSync } from "node:fs";
import path from "node:path";
import type { AgentEvent, ModelOption, PermissionMode, Thread } from "./types.ts";
import { isEffortLevel, isProviderSessionId, isSafeModel } from "./types.ts";

export interface CommandSpec {
  bin: string;
  args: string[];
  stdin?: string;
}

export type ProviderEnv = Record<string, string | undefined>;

export function buildCodexCommand(
  thread: Pick<Thread, "providerSessionId" | "model" | "effort" | "fast" | "cwd" | "additionalDirs">,
  prompt: string,
  env: ProviderEnv = process.env,
): CommandSpec {
  const bin = env.SHIORI_CODEX_BIN || "codex";
  if (thread.model !== null && thread.model !== undefined && !isSafeModel(thread.model)) {
    throw new Error("Invalid model");
  }
  if (thread.effort !== null && thread.effort !== undefined && !isEffortLevel(thread.effort)) {
    throw new Error("Invalid effort");
  }
  if (
    thread.providerSessionId !== null &&
    thread.providerSessionId !== undefined &&
    !isProviderSessionId("codex", thread.providerSessionId)
  ) {
    throw new Error("Invalid providerSessionId");
  }
  const args = thread.providerSessionId
    ? ["exec", "resume", "--json"]
    : ["exec", "--json"];
  if (thread.model) args.push("-m", thread.model);
  if (thread.effort) {
    const codexEffort = thread.effort === "max" ? "xhigh" : thread.effort;
    args.push("-c", `model_reasoning_effort="${codexEffort}"`);
  }
  if (thread.fast) {
    args.push("-c", 'service_tier="fast"');
  }
  args.push("--skip-git-repo-check");
  if (!thread.providerSessionId) {
    args.push("-C", thread.cwd);
    for (const dir of thread.additionalDirs ?? []) {
      if (dir && dir !== thread.cwd) args.push("--add-dir", dir);
    }
  }
  args.push(thread.providerSessionId ?? "-");
  if (thread.providerSessionId) args.push("-");
  return { bin, args, stdin: prompt };
}

export function buildPiCommand(
  thread: Pick<Thread, "providerSessionId" | "model" | "effort" | "additionalDirs">,
  prompt: string,
  sessionId: string,
  env: ProviderEnv = process.env,
): CommandSpec {
  if (thread.model !== null && thread.model !== undefined && !isSafeModel(thread.model)) {
    throw new Error("Invalid model");
  }
  if (thread.effort !== null && thread.effort !== undefined && !isEffortLevel(thread.effort)) {
    throw new Error("Invalid effort");
  }
  if (!isProviderSessionId("pi", sessionId)) {
    throw new Error("Invalid providerSessionId");
  }
  const args = ["--mode", "json", "-p"];
  if (thread.model) args.push("--model", thread.model);
  if (thread.effort) args.push("--thinking", thread.effort);
  if (thread.additionalDirs && thread.additionalDirs.length > 0) {
    args.push("--append-system-prompt", `Additional workspace directories: ${thread.additionalDirs.join(", ")}`);
  }
  args.push("--session-id", sessionId, "--", prompt);
  return { bin: env.SHIORI_PI_BIN || "pi", args };
}

export function parseAgyModelsOutput(stdout: string): ModelOption[] {
  const options: ModelOption[] = [];
  const seen = new Set<string>();
  for (const rawLine of stdout.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || !line.includes("\t")) continue;
    const [idPart, labelPart] = line.split("\t", 2);
    const id = idPart.trim();
    const label = (labelPart ?? id).trim();
    if (!id || !isSafeModel(id) || seen.has(id)) continue;
    seen.add(id);
    options.push({ id, label: label || id });
  }
  return options;
}

export function parsePiModelsOutput(stdout: string): { pi: ModelOption[]; codex: ModelOption[] } {
  const pi: ModelOption[] = [];
  const codex: ModelOption[] = [];
  const seenPi = new Set<string>();
  const seenCodex = new Set<string>();
  for (const rawLine of stdout.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith("provider ")) continue;
    const cols = line.split(/\s+/);
    if (cols.length < 2) continue;
    const [provider, model] = cols;
    const fullId = `${provider}/${model}`;
    if (isSafeModel(fullId) && !seenPi.has(fullId)) {
      seenPi.add(fullId);
      pi.push({ id: fullId, label: fullId });
    }
    if (provider === "openai-codex" && isSafeModel(model) && !seenCodex.has(model)) {
      seenCodex.add(model);
      codex.push({ id: model, label: model });
    }
  }
  return { pi, codex };
}

function isExecutable(filePath: string): boolean {
  try {
    accessSync(filePath, fsConstants.X_OK);
    return true;
  } catch {
    return false;
  }
}

export function defaultAgyBin(existsExecutable: (filePath: string) => boolean = isExecutable): string {
  return existsExecutable("/opt/homebrew/bin/agy") ? "/opt/homebrew/bin/agy" : "agy";
}

export function buildAgyCommand(
  env: ProviderEnv = process.env,
  existsExecutable: (filePath: string) => boolean = isExecutable,
  permissionMode: PermissionMode = "read_only",
  additionalDirs: string[] = [],
): CommandSpec {
  const args = ["acp", "--disable-telemetry"];
  if (permissionMode === "allow_all") {
    args.push("--sandbox", "--dangerously-skip-permissions");
  }
  for (const dir of additionalDirs) {
    if (dir) args.push("--add-dir", dir);
  }
  return {
    bin: env.SHIORI_AGY_BIN || defaultAgyBin(existsExecutable),
    args,
  };
}

// Restrict options so arguments that accept paths are unambiguous.
const FILE_READ_FLAGS = new Map([
  ["ls", /^-[1AaCcdFfghiklmnopqrsStux]+$/],
  ["cat", /^-[bEnnstuv]+$/],
  ["head", /^-\d+$/],
  ["tail", /^-\d+$/],
  ["wc", /^-[clmw]+$/],
  ["grep", /^-[EFHhinlvwx]+$/],
]);

function splitShellSegments(command: string): string[][] | null {
  if (!command.trim() || /[\x00-\x08\x0a-\x1f\x7f]/.test(command)) return null;
  const segments: string[][] = [];
  let currentSegment: string[] = [];
  let currentToken = "";
  let inToken = false;
  let quote: "'" | '"' | null = null;

  const pushToken = () => {
    if (inToken) {
      currentSegment.push(currentToken);
      currentToken = "";
      inToken = false;
    }
  };
  const pushSegment = (): boolean => {
    pushToken();
    if (currentSegment.length === 0) return false;
    segments.push(currentSegment);
    currentSegment = [];
    return true;
  };

  for (let i = 0; i < command.length; i++) {
    const ch = command[i];
    const next = command[i + 1];
    if (quote === "'") {
      if (ch === "'") quote = null;
      else currentToken += ch;
      continue;
    }
    if (quote === '"') {
      if (ch === '"') {
        quote = null;
      } else if ("`$\\!".includes(ch)) {
        return null;
      } else {
        currentToken += ch;
      }
      continue;
    }
    if (ch === "'" || ch === '"') {
      quote = ch;
      inToken = true;
      continue;
    }
    if ("\\`$><(){}~*?[]#!".includes(ch)) return null;
    if (ch === "&") {
      if (next === "&") {
        if (!pushSegment()) return null;
        i++;
        continue;
      }
      return null;
    }
    if (ch === "|") {
      if (!pushSegment()) return null;
      if (next === "|") i++;
      continue;
    }
    if (ch === ";") {
      if (!pushSegment()) return null;
      continue;
    }
    if (ch === " " || ch === "\t") {
      pushToken();
      continue;
    }
    currentToken += ch;
    inToken = true;
  }
  if (quote !== null) return null;
  if (!pushSegment()) return null;
  return segments;
}

function isWithin(root: string, candidate: string): boolean {
  const relative = path.relative(root, candidate);
  return relative !== ".." && !relative.startsWith(`..${path.sep}`) && !path.isAbsolute(relative);
}

export function isReadOnlyCommand(
  command: string,
  threadCwd: string,
  additionalDirs: readonly string[] = [],
  commandCwd = threadCwd,
): boolean {
  const segments = splitShellSegments(command);
  if (!segments || !path.isAbsolute(commandCwd)) return false;
  try {
    const roots = [threadCwd, ...additionalDirs].map((dir) => realpathSync(dir));
    const cwd = realpathSync(commandCwd);
    if (!roots.some((root) => isWithin(root, cwd))) return false;

    return segments.every(([cmd, ...args]) => {
      if (cmd === "pwd") return args.length === 0;
      if (cmd === "echo") return true;
      if (cmd === "printf") return !args[0]?.startsWith("-");
      const allowedFlags = FILE_READ_FLAGS.get(cmd);
      if (!allowedFlags) return false;

      const operands: string[] = [];
      let parseFlags = true;
      for (let i = 0; i < args.length; i++) {
        const arg = args[i];
        if (parseFlags && arg === "--" && operands.length === 0) {
          parseFlags = false;
        } else if (parseFlags && arg.startsWith("-") && arg !== "-") {
          if (operands.length > 0) return false;
          if ((cmd === "head" || cmd === "tail") && (arg === "-n" || arg === "-c")) {
            if (!/^\d+$/.test(args[++i] ?? "")) return false;
          } else if (!allowedFlags.test(arg)) {
            return false;
          }
        } else {
          operands.push(arg);
        }
      }
      if (cmd === "grep" && operands.shift() === undefined) return false;
      if (cmd === "ls" && operands.length === 0) operands.push(".");
      return operands.every((operand) => {
        if (cmd !== "ls" && operand === "-") return true; // stdin
        if (!operand || operand.split(path.sep).includes("..")) return false;
        const absolute = path.resolve(cwd, operand);
        if (![...roots, threadCwd, ...additionalDirs].some((root) => isWithin(root, absolute))) return false;
        const target = realpathSync(absolute);
        if (!roots.some((root) => isWithin(root, target))) return false;
        const info = statSync(target);
        return info.isFile() || (cmd === "ls" && info.isDirectory());
      });
    });
  } catch {
    return false;
  }
}

export interface ParsedProviderEvent {
  event: AgentEvent;
  key?: string;
}

export interface ParseResult {
  events: ParsedProviderEvent[];
  sessionId?: string;
}

export interface ParseContext {
  tools: Map<string, number>;
  lastToolIndex?: number;
  partialToolArguments: Map<string, string>;
}

export function createParseContext(): ParseContext {
  return { tools: new Map(), partialToolArguments: new Map() };
}

function text(value: unknown): ParsedProviderEvent {
  return { event: { type: "text", text: typeof value === "string" ? value : String(value ?? "") } };
}

function raw(line: string): ParsedProviderEvent {
  return { event: { type: "raw", line: line.slice(0, 20_000) } };
}

function parseJson(line: string): Record<string, unknown> | undefined {
  try {
    const value: unknown = JSON.parse(line);
    return value && typeof value === "object" && !Array.isArray(value)
      ? (value as Record<string, unknown>)
      : undefined;
  } catch {
    return undefined;
  }
}

function record(value: unknown): Record<string, unknown> | undefined {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : undefined;
}

export function parseCodexLine(line: string, context: ParseContext): ParseResult {
  const value = parseJson(line);
  if (!value) return { events: [raw(line)] };
  const result: ParseResult = { events: [] };
  const type = value.type;
  if (type === "thread.started") {
    const id = value.thread_id ?? record(value.thread)?.id;
    if (typeof id === "string") result.sessionId = id;
    return result;
  }
  if (type === "error" || type === "turn.failed") {
    const error = record(value.error);
    result.events.push({
      event: {
        type: "error",
        message:
          typeof value.message === "string"
            ? value.message
            : typeof error?.message === "string"
              ? error.message
              : "Codex reported an error",
      },
    });
    return result;
  }
  if (type === "item.started" || type === "item.updated" || type === "item.completed") {
    const item = record(value.item);
    if (!item) return { events: [raw(line)] };
    const itemType = String(item.type ?? "");
    if (itemType === "agent_message") {
      if (type === "item.completed" && typeof item.text === "string") {
        result.events.push(text(item.text));
      }
      return result;
    }
    if (itemType === "reasoning") return result;
    const id = typeof item.id === "string" ? item.id : `${itemType}-${context.tools.size}`;
    const key = `codex:${id}`;
    const status =
      typeof item.status === "string"
        ? item.status
        : typeof item.exit_code === "number"
          ? item.exit_code === 0
            ? "completed"
            : "failed"
          : type === "item.completed"
            ? "completed"
            : "running";
    const index = context.tools.get(key);
    result.events.push({
      key,
      event: {
        type: "tool",
        name: itemType || "tool",
        input: item.command ?? item.arguments ?? item.input ?? null,
        output: item.aggregated_output ?? item.output ?? item.text ?? null,
        status,
      },
    });
    if (index === undefined) context.tools.set(key, result.events.length - 1);
    return result;
  }
  if (type === "turn.started" || type === "turn.completed") return result;
  result.events.push(raw(line));
  return result;
}

export function parsePiLine(line: string, context: ParseContext): ParseResult {
  const value = parseJson(line);
  if (!value) return { events: [raw(line)] };
  const result: ParseResult = { events: [] };
  if (typeof value.sessionId === "string") result.sessionId = value.sessionId;
  else if (typeof value.session_id === "string") result.sessionId = value.session_id;

  if (value.type === "message_update") {
    const update = record(value.assistantMessageEvent);
    if (!update) return result;
    const eventType = update.type;
    if (eventType === "text_delta" && typeof update.delta === "string") {
      if (update.delta) result.events.push(text(update.delta));
      return result;
    }
    if (eventType === "toolcall_start") {
      const id = String(update.id ?? randomUUID());
      const key = `pi:${id}`;
      context.partialToolArguments.set(id, "");
      const index = result.events.length;
      context.tools.set(key, index);
      context.lastToolIndex = index;
      result.events.push({
        key,
        event: {
          type: "tool",
          name: String(update.toolName ?? "tool"),
          input: null,
          output: null,
          status: "running",
        },
      });
      return result;
    }
    if (eventType === "toolcall_delta") {
      const id = String(update.id ?? "");
      if (typeof update.delta === "string" && id) {
        context.partialToolArguments.set(
          id,
          (context.partialToolArguments.get(id) ?? "") + update.delta,
        );
      }
      return result;
    }
    if (eventType === "toolcall_end") {
      const toolCall = record(update.toolCall);
      const id = String(toolCall?.id ?? update.id ?? "");
      const key = `pi:${id}`;
      const index = context.tools.get(key) ?? result.events.length;
      result.events.push({
        key,
        event: {
          type: "tool",
          name: String(toolCall?.name ?? "tool"),
          input: toolCall?.arguments ?? null,
          output: null,
          status: "running",
        },
      });
      context.lastToolIndex = index;
      return result;
    }
    return result;
  }

  if (value.type === "message_end") {
    const message = record(value.message);
    if (message?.role === "toolResult") {
      const content = Array.isArray(message.content) ? message.content : [];
      const output = content
        .map((part) => (typeof part === "string" ? part : record(part)?.text))
        .filter((part): part is string => typeof part === "string")
        .join("\n");
      const key = [...context.tools.keys()].at(-1);
      if (key) {
        result.events.push({
          key,
          event: {
            type: "tool",
            name: "tool",
            input: null,
            output,
            status: message.isError === true ? "failed" : "completed",
          },
        });
      } else {
        result.events.push({ event: { type: "raw", line } });
      }
      return result;
    }
    if (
      message?.role === "assistant" &&
      message.stopReason === "error" &&
      typeof message.errorMessage === "string"
    ) {
      result.events.push({ event: { type: "error", message: message.errorMessage } });
    }
    return result;
  }

  if (
    [
      "session",
      "agent_start",
      "turn_start",
      "message_start",
      "turn_end",
      "agent_end",
      "agent_settled",
    ].includes(String(value.type))
  ) {
    return result;
  }
  result.events.push(raw(line));
  return result;
}

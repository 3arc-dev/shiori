import { spawnSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { appendFile, constants, link, mkdir, open, readdir, readFile, rename, stat, unlink, writeFile } from "node:fs/promises";
import { homedir } from "node:os";
import path from "node:path";
import { HttpError } from "./errors.ts";
import {
  DEFAULT_PERMISSION_MODE,
  isEffortLevel,
  isPermissionMode,
  isProvider,
  isProviderDisabled,
  isProviderSessionId,
  isSafeId,
  isSafeModel,
  THREAD_STATUSES,
  TURN_STATUSES,
  titleFromPrompt,
  type CreateDraftInput,
  type Draft,
  type Project,
  type Thread,
  type TurnStatus,
} from "./types.ts";

export function defaultStateDir(): string {
  const xdg = process.env.XDG_STATE_HOME;
  return process.env.SHIORI_STATE_DIR || path.join(xdg && path.isAbsolute(xdg) ? xdg : path.join(homedir(), ".local", "state"), "shiori");
}

export const DEFAULT_ARCHIVE_RETENTION_DAYS = 30;

export function archiveRetentionDays(): number {
  const raw = process.env.SHIORI_ARCHIVE_RETENTION_DAYS;
  if (!raw) return DEFAULT_ARCHIVE_RETENTION_DAYS;
  const parsed = Number(raw);
  if (!Number.isFinite(parsed) || parsed <= 0) return DEFAULT_ARCHIVE_RETENTION_DAYS;
  return parsed;
}

export interface ServerInfo {
  pid: number;
  port: number;
  startedAt: string;
}

export interface ChildProcessInfo {
  pid: number;
  pgid: number;
  startedAt: string;
}

export interface CompletionEvent {
  event: "turn.finished";
  timestamp: string;
  threadId: string;
  turnId: string;
  provider: Thread["provider"];
  status: TurnStatus;
  threadStatus: Thread["status"];
  cwd: string;
  exitCode: number;
  error: string | null;
}

export class ThreadStore {
  readonly stateDir: string;
  readonly threadsDir: string;
  readonly eventsDir: string;
  private readonly writes = new Map<string, Promise<unknown>>();
  private childWrites: Promise<void> = Promise.resolve();
  private projectWrites: Promise<unknown> = Promise.resolve();
  private static readonly LOCK_TIMEOUT_MS = 5_000;
  private static readonly STALE_LOCK_MS = 30_000;

  constructor(stateDir = defaultStateDir()) {
    this.stateDir = path.resolve(stateDir);
    this.threadsDir = path.join(this.stateDir, "threads");
    this.eventsDir = path.join(this.stateDir, "events");
  }

  completionEventsFile(): string {
    return path.join(this.eventsDir, "completions.jsonl");
  }

  async appendCompletionEvent(event: CompletionEvent): Promise<void> {
    await mkdir(this.eventsDir, { recursive: true, mode: 0o700 });
    await appendFile(this.completionEventsFile(), `${JSON.stringify(event)}\n`, {
      encoding: "utf8",
      mode: 0o600,
    });
  }

  async init(): Promise<void> {
    await mkdir(this.threadsDir, { recursive: true, mode: 0o700 });
    await this.cleanupOrphanedChildren();
    for (const thread of await this.list()) {
      if (thread.status === "running" || thread.status === "waiting_permission") {
        await this.recoverInterruptedRun(thread.id);
      }
    }
    await this.purgeExpiredArchives();
  }

  async recoverInterruptedRun(id: string): Promise<Thread | undefined> {
    const interrupted = async (thread: Thread) => {
      if (thread.status !== "running" && thread.status !== "waiting_permission") return false;
      const pid = thread.runnerPid ?? (await this.runningServer())?.pid ?? 0;
      if (!processAlive(pid)) return true;
      if (!thread.runnerStartedAt) throw new Error("Cannot check whether the runner is active because its start time was not recorded");
      const startedAt = processStartTime(pid);
      if (!startedAt) throw new Error("Could not get the runner start time");
      return startedAt !== thread.runnerStartedAt;
    };
    const snapshot = await this.get(id);
    if (!snapshot || !(await interrupted(snapshot))) return snapshot;
    return this.withThreadLock(id, async () => {
      const thread = await this.get(id);
      if (!thread || !(await interrupted(thread))) return thread;
      thread.status = "stopped";
      delete thread.runnerPid;
      delete thread.runnerStartedAt;
      thread.updatedAt = new Date().toISOString();
      const turn = thread.turns.at(-1);
      if (turn?.status === "running") {
        turn.status = "stopped";
        turn.events.push({ type: "status", status: "stopped" });
        for (const event of turn.events) {
          if (event.type === "permission" && !event.decision) event.decision = "cancelled";
        }
        turn.events.push({ type: "raw", line: "Run interrupted because the runner exited" });
      }
      await this.writeThread(thread);
      return thread;
    });
  }

  async purgeExpiredArchives(
    nowMs = Date.now(),
    retentionDays = archiveRetentionDays(),
  ): Promise<string[]> {
    const retentionMs = retentionDays * 86_400_000;
    const removed: string[] = [];
    for (const thread of await this.list()) {
      if (!thread.archivedAt) continue;
      if (thread.status === "running" || thread.status === "waiting_permission") continue;
      const archivedMs = Date.parse(thread.archivedAt);
      if (!Number.isFinite(archivedMs)) continue;
      if (nowMs - archivedMs >= retentionMs) {
        try {
          await this.delete(thread.id);
          removed.push(thread.id);
        } catch {
          // Ignore conflicts with deletion or execution
        }
      }
    }
    return removed;
  }

  async archive(id: string): Promise<Thread> {
    return this.update(id, (thread) => {
      if (thread.status === "running" || thread.status === "waiting_permission") {
        throw new HttpError(409, "Cannot archive a running thread");
      }
      thread.archivedAt = thread.archivedAt ?? new Date().toISOString();
    });
  }

  async unarchive(id: string): Promise<Thread> {
    return this.update(id, (thread) => {
      thread.archivedAt = null;
    });
  }

  async registerChild(child: ChildProcessInfo): Promise<void> {
    this.childWrites = this.childWrites.catch(() => undefined).then(async () => {
      const file = this.childrenFile();
      let children: ChildProcessInfo[] = [];
      try {
        const value: unknown = JSON.parse(await readFile(file, "utf8"));
        if (value && typeof value === "object" && Array.isArray((value as { children?: unknown }).children)) {
          children = (value as { children: ChildProcessInfo[] }).children;
        }
      } catch {
        // Recreate a corrupt runtime file.
      }
      children = children.filter((entry) => entry.pid !== child.pid);
      children.push(child);
      await this.writeJson(file, { pid: process.pid, children });
    });
    return this.childWrites;
  }

  async unregisterChild(pid: number): Promise<void> {
    this.childWrites = this.childWrites.catch(() => undefined).then(async () => {
      const file = this.childrenFile();
      try {
        const value = JSON.parse(await readFile(file, "utf8")) as { pid?: number; children?: ChildProcessInfo[] };
        if (value.pid !== process.pid || !Array.isArray(value.children)) return;
        const children = value.children.filter((child) => child.pid !== pid);
        if (children.length === 0) await unlink(file).catch(() => undefined);
        else await this.writeJson(file, { pid: process.pid, children });
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code !== "ENOENT") throw error;
      }
    });
    return this.childWrites;
  }

  async clearChildren(): Promise<void> {
    this.childWrites = this.childWrites.catch(() => undefined).then(() =>
      unlink(this.childrenFile()).catch((error: NodeJS.ErrnoException) => {
        if (error.code !== "ENOENT") throw error;
      }),
    );
    return this.childWrites;
  }

  async cleanupOrphanedChildren(): Promise<void> {
    const names = await readdir(this.stateDir).catch((error: NodeJS.ErrnoException) => {
      if (error.code === "ENOENT") return [];
      throw error;
    });
    for (const name of names) {
      const match = /^children-([1-9]\d*)\.json$/.exec(name);
      if (!match) continue;
      const owner = Number(match[1]);
      if (!isPid(owner) || processAlive(owner)) continue;
      const file = path.join(this.stateDir, name);
      try {
        const flags = constants.O_RDONLY | constants.O_NOFOLLOW;
        const data = await readFile(file, { encoding: "utf8", flag: flags });
        const value: { pid?: number; children?: ChildProcessInfo[] } = JSON.parse(data);
        if (value?.pid === owner && Array.isArray(value.children) && process.platform !== "win32") {
          for (const child of value.children) {
            if (!child || !isPid(child.pid) || child.pid !== child.pgid || !child.startedAt) continue;
            if (processStartTime(child.pid) !== child.startedAt) continue;
            try {
              process.kill(-child.pgid, "SIGKILL");
            } catch (error) {
              if ((error as NodeJS.ErrnoException).code !== "ESRCH") throw error;
            }
          }
        }
      } catch (error) {
        const code = (error as NodeJS.ErrnoException).code;
        if (!(error instanceof SyntaxError) && code !== "ENOENT" && code !== "ELOOP") throw error;
      }
      await unlink(file).catch((error: NodeJS.ErrnoException) => {
        if (error.code !== "ENOENT") throw error;
      });
    }
  }

  private childrenFile(): string {
    return path.join(this.stateDir, `children-${process.pid}.json`);
  }

  private projectsFile(): string {
    return path.join(this.stateDir, "projects.json");
  }

  async listProjects(): Promise<Project[]> {
    try {
      const value: unknown = JSON.parse(await readFile(this.projectsFile(), "utf8"));
      if (!value || typeof value !== "object" || !Array.isArray((value as { projects?: unknown }).projects)) {
        return [];
      }
      return (value as { projects: unknown[] }).projects.filter((item): item is Project => {
        if (!item || typeof item !== "object") return false;
        const p = item as Partial<Project>;
        return (
          isSafeId(p.id) &&
          typeof p.name === "string" &&
          p.name.trim().length > 0 &&
          typeof p.cwd === "string" &&
          p.cwd.trim().length > 0 &&
          typeof p.createdAt === "string"
        );
      });
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === "ENOENT") return [];
      return [];
    }
  }

  async addProject(input: {
    name?: string;
    cwd: string;
    additionalDirs?: string[];
    defaultProvider?: Thread["provider"];
    defaultModel?: string | null;
    defaultEffort?: Thread["effort"];
    defaultFast?: boolean;
    defaultPermissionMode?: Thread["permissionMode"];
  }): Promise<Project> {
    const resolvedCwd = path.resolve(input.cwd.trim());
    const info = await stat(resolvedCwd).catch(() => undefined);
    if (!info?.isDirectory()) {
      throw new HttpError(400, `Project directory does not exist: ${resolvedCwd}`);
    }
    const resolvedAdditionalDirs = await this.normalizeAdditionalDirs(input.additionalDirs, resolvedCwd);
    if (input.defaultProvider !== undefined && !isProvider(input.defaultProvider)) {
      throw new HttpError(400, "Invalid defaultProvider");
    }
    if (input.defaultModel !== undefined && input.defaultModel !== null && !isSafeModel(input.defaultModel)) {
      throw new HttpError(400, "Invalid defaultModel");
    }
    if (input.defaultEffort !== undefined && input.defaultEffort !== null && !isEffortLevel(input.defaultEffort)) {
      throw new HttpError(400, "Invalid defaultEffort");
    }
    if (input.defaultPermissionMode !== undefined && !isPermissionMode(input.defaultPermissionMode)) {
      throw new HttpError(400, "Invalid defaultPermissionMode");
    }
    const desiredName = (input.name?.trim() || path.basename(resolvedCwd) || resolvedCwd).slice(0, 80);
    const next = this.projectWrites.catch(() => undefined).then(() =>
      this.withProjectsLock(async () => {
        const current = await this.listProjects();
        const existing = current.find((item) => item.cwd === resolvedCwd);
        if (existing) {
          if (input.name?.trim()) existing.name = desiredName;
          if (input.additionalDirs !== undefined) existing.additionalDirs = resolvedAdditionalDirs;
          if (input.defaultProvider !== undefined) existing.defaultProvider = input.defaultProvider;
          if (input.defaultModel !== undefined) existing.defaultModel = input.defaultModel;
          if (input.defaultEffort !== undefined) existing.defaultEffort = input.defaultEffort;
          if (input.defaultFast !== undefined) existing.defaultFast = Boolean(input.defaultFast);
          if (input.defaultPermissionMode !== undefined) existing.defaultPermissionMode = input.defaultPermissionMode;
          await this.writeJson(this.projectsFile(), { projects: current });
          return existing;
        }
        const created: Project = {
          id: randomUUID(),
          name: desiredName,
          cwd: resolvedCwd,
          additionalDirs: resolvedAdditionalDirs,
          defaultProvider: input.defaultProvider ?? "agy",
          defaultModel: input.defaultModel ?? null,
          defaultEffort: input.defaultEffort ?? null,
          defaultFast: Boolean(input.defaultFast),
          defaultPermissionMode: input.defaultPermissionMode ?? DEFAULT_PERMISSION_MODE,
          createdAt: new Date().toISOString(),
        };
        current.push(created);
        await this.writeJson(this.projectsFile(), { projects: current });
        return created;
      }),
    );
    this.projectWrites = next;
    return next;
  }

  async updateProject(
    id: string,
    input: {
      name?: string;
      cwd?: string;
      additionalDirs?: string[];
      defaultProvider?: Thread["provider"];
      defaultModel?: string | null;
      defaultEffort?: Thread["effort"];
      defaultFast?: boolean;
      defaultPermissionMode?: Thread["permissionMode"];
    },
  ): Promise<Project> {
    if (!isSafeId(id)) throw new HttpError(400, "Invalid project ID");
    let resolvedCwd: string | undefined;
    if (input.cwd !== undefined) {
      resolvedCwd = path.resolve(input.cwd.trim());
      const info = await stat(resolvedCwd).catch(() => undefined);
      if (!info?.isDirectory()) {
        throw new HttpError(400, `Project directory does not exist: ${resolvedCwd}`);
      }
    }
    if (input.defaultProvider !== undefined && !isProvider(input.defaultProvider)) {
      throw new HttpError(400, "Invalid defaultProvider");
    }
    if (input.defaultModel !== undefined && input.defaultModel !== null && !isSafeModel(input.defaultModel)) {
      throw new HttpError(400, "Invalid defaultModel");
    }
    if (input.defaultEffort !== undefined && input.defaultEffort !== null && !isEffortLevel(input.defaultEffort)) {
      throw new HttpError(400, "Invalid defaultEffort");
    }
    if (input.defaultPermissionMode !== undefined && !isPermissionMode(input.defaultPermissionMode)) {
      throw new HttpError(400, "Invalid defaultPermissionMode");
    }
    const next = this.projectWrites.catch(() => undefined).then(() =>
      this.withProjectsLock(async () => {
        const current = await this.listProjects();
        const target = current.find((item) => item.id === id);
        if (!target) throw new HttpError(404, "Project not found");
        const effectiveCwd = resolvedCwd ?? target.cwd;
        if (input.additionalDirs !== undefined) {
          target.additionalDirs = await this.normalizeAdditionalDirs(input.additionalDirs, effectiveCwd);
        }
        if (input.name !== undefined && input.name.trim()) target.name = input.name.trim().slice(0, 80);
        if (resolvedCwd !== undefined) target.cwd = resolvedCwd;
        if (input.defaultProvider !== undefined) target.defaultProvider = input.defaultProvider;
        if (input.defaultModel !== undefined) target.defaultModel = input.defaultModel;
        if (input.defaultEffort !== undefined) target.defaultEffort = input.defaultEffort;
        if (input.defaultFast !== undefined) target.defaultFast = Boolean(input.defaultFast);
        if (input.defaultPermissionMode !== undefined) target.defaultPermissionMode = input.defaultPermissionMode;
        await this.writeJson(this.projectsFile(), { projects: current });
        return target;
      }),
    );
    this.projectWrites = next;
    return next;
  }

  private async normalizeAdditionalDirs(dirs: string[] | undefined, primaryCwd: string): Promise<string[]> {
    if (!dirs || dirs.length === 0) return [];
    const result: string[] = [];
    const seen = new Set<string>([primaryCwd]);
    for (const raw of dirs) {
      if (typeof raw !== "string") throw new HttpError(400, "Invalid additionalDirs");
      const trimmed = raw.trim();
      if (!trimmed) continue;
      const resolved = path.resolve(trimmed);
      if (seen.has(resolved)) continue;
      const info = await stat(resolved).catch(() => undefined);
      if (!info?.isDirectory()) {
        throw new HttpError(400, `Additional directory does not exist: ${resolved}`);
      }
      seen.add(resolved);
      result.push(resolved);
    }
    return result;
  }

  async deleteProject(id: string): Promise<void> {
    if (!isSafeId(id)) throw new HttpError(400, "Invalid project ID");
    const next = this.projectWrites.catch(() => undefined).then(() =>
      this.withProjectsLock(async () => {
        const current = await this.listProjects();
        const filtered = current.filter((item) => item.id !== id);
        if (filtered.length === current.length) throw new HttpError(404, "Project not found");
        await this.writeJson(this.projectsFile(), { projects: filtered });
      }),
    );
    this.projectWrites = next;
    return next;
  }

  async publishServer(server: ServerInfo): Promise<void> {
    await this.writeJson(path.join(this.stateDir, "server.json"), server);
  }

  async runningServer(): Promise<ServerInfo | undefined> {
    const server = await this.readServer();
    return server && processAlive(server.pid) ? server : undefined;
  }

  async clearServer(pid: number): Promise<void> {
    const server = await this.readServer();
    if (server?.pid !== pid) return;
    await unlink(path.join(this.stateDir, "server.json")).catch((error: NodeJS.ErrnoException) => {
      if (error.code !== "ENOENT") throw error;
    });
  }

  private async readServer(): Promise<ServerInfo | undefined> {
    try {
      const value: unknown = JSON.parse(
        await readFile(path.join(this.stateDir, "server.json"), "utf8"),
      );
      if (!value || typeof value !== "object" || Array.isArray(value)) return undefined;
      const server = value as Partial<ServerInfo>;
      if (
        !Number.isInteger(server.pid) ||
        (server.pid ?? 0) <= 0 ||
        !Number.isInteger(server.port) ||
        (server.port ?? 0) <= 0 ||
        (server.port ?? 0) > 65_535 ||
        typeof server.startedAt !== "string"
      ) {
        return undefined;
      }
      return server as ServerInfo;
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === "ENOENT") return undefined;
      return undefined;
    }
  }

  private async writeJson(file: string, value: unknown): Promise<void> {
    await mkdir(path.dirname(file), { recursive: true, mode: 0o700 });
    const temporary = `${file}.${randomUUID()}.tmp`;
    try {
      await writeFile(temporary, `${JSON.stringify(value, null, 2)}\n`, {
        encoding: "utf8",
        mode: 0o600,
      });
      await rename(temporary, file);
    } finally {
      await unlink(temporary).catch(() => undefined);
    }
  }

  private fileFor(id: string): string {
    if (!isSafeId(id)) throw new HttpError(400, "Invalid thread ID");
    return path.join(this.threadsDir, `${id}.json`);
  }

  async get(id: string): Promise<Thread | undefined> {
    let value: unknown;
    try {
      value = JSON.parse(await readFile(this.fileFor(id), "utf8"));
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === "ENOENT") return undefined;
      if (error instanceof SyntaxError) {
        console.warn(`[shiori] Skipped malformed thread JSON: ${id}`);
        return undefined;
      }
      throw error;
    }
    if (!isThread(value)) {
      console.warn(`[shiori] Skipped invalid thread data: ${id}`);
      return undefined;
    }
    if (!value.permissionMode) {
      value.permissionMode = DEFAULT_PERMISSION_MODE;
    }
    return value;
  }

  async list(): Promise<Thread[]> {
    let names: string[];
    try {
      names = await readdir(this.threadsDir);
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === "ENOENT") return [];
      throw error;
    }
    const threads: Thread[] = [];
    for (const name of names) {
      if (!name.endsWith(".json")) continue;
      const id = name.slice(0, -5);
      if (!isSafeId(id)) continue;
      try {
        const thread = await this.get(id);
        if (thread) threads.push(thread);
      } catch {
        // Skip corrupt drafts so other threads remain accessible.
      }
    }
    return threads.sort((a, b) => b.updatedAt.localeCompare(a.updatedAt));
  }

  async save(thread: Thread): Promise<void> {
    await this.withThreadLock(thread.id, () => this.writeThread(thread));
  }

  private enqueueWrite<T>(id: string, write: () => Promise<T>): Promise<T> {
    const previous = this.writes.get(id) ?? Promise.resolve();
    const current = previous.catch(() => undefined).then(write);
    this.writes.set(id, current);
    return current.finally(() => {
      if (this.writes.get(id) === current) this.writes.delete(id);
    });
  }

  private async writeThread(thread: Thread): Promise<void> {
    await this.writeJson(this.fileFor(thread.id), thread);
  }

  async update(id: string, change: (thread: Thread) => void): Promise<Thread> {
    return this.enqueueWrite(id, () =>
      this.withThreadLock(id, async () => {
        const thread = await this.get(id);
        if (!thread) throw new HttpError(404, "Thread not found");
        change(thread);
        thread.updatedAt = new Date().toISOString();
        await this.writeThread(thread);
        return thread;
      }),
    );
  }

  private async withThreadLock<T>(id: string, operation: () => Promise<T>): Promise<T> {
    return this.withFileLock(this.fileFor(id), operation);
  }

  private async withProjectsLock<T>(operation: () => Promise<T>): Promise<T> {
    return this.withFileLock(this.projectsFile(), operation);
  }

  private async withFileLock<T>(filePath: string, operation: () => Promise<T>): Promise<T> {
    await mkdir(path.dirname(filePath), { recursive: true, mode: 0o700 });
    const lock = `${filePath}.lock`;
    const token = randomUUID();
    const candidate = `${lock}.${token}`;
    const deadline = Date.now() + ThreadStore.LOCK_TIMEOUT_MS;
    await writeFile(candidate, `${JSON.stringify({ pid: process.pid, createdAt: new Date().toISOString(), token })}\n`, { flag: "wx", mode: 0o600 });
    try {
    while (Date.now() < deadline) {
      try {
        await link(candidate, lock);
        break;
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code !== "EEXIST") throw error;
        await this.recoverStaleLock(lock);
        await new Promise((resolve) => setTimeout(resolve, 25));
      }
    }
    } finally {
      await unlink(candidate);
    }
    try {
      const existing = await readFile(lock, "utf8").catch(() => "");
      if (!existing.includes(`"token":"${token}"`)) {
        throw new HttpError(503, "Timed out acquiring the state file lock");
      }
      return await operation();
    } finally {
      try {
        const value: unknown = JSON.parse(await readFile(lock, "utf8"));
        if (value && typeof value === "object" && (value as { token?: unknown }).token === token) {
          await unlink(lock).catch((error: NodeJS.ErrnoException) => {
            if (error.code !== "ENOENT") throw error;
          });
        }
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code !== "ENOENT") throw error;
      }
    }
  }

  private async recoverStaleLock(lock: string): Promise<void> {
    const recovery = `${lock}.recovery`;
    let guard;
    try {
      guard = await open(recovery, "wx", 0o600);
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === "EEXIST") return;
      throw error;
    }
    try {
      const info = await stat(lock);
      if (Date.now() - info.mtimeMs < ThreadStore.STALE_LOCK_MS) return;
      const contents = await readFile(lock, "utf8");
      let value: unknown;
      try {
        value = JSON.parse(contents);
      } catch (error) {
        if (!(error instanceof SyntaxError)) throw error;
      }
      const pid = value && typeof value === "object" ? (value as { pid?: unknown }).pid : undefined;
      if (typeof pid === "number" && processAlive(pid)) return;
      await unlink(lock).catch((error: NodeJS.ErrnoException) => {
        if (error.code !== "ENOENT") throw error;
      });
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "ENOENT") throw error;
    } finally {
      await guard.close();
      await unlink(recovery);
    }
  }

  async createDraft(input: CreateDraftInput): Promise<Thread> {
    if (!isProvider(input.provider)) throw new HttpError(400, "Invalid provider");
    if (isProviderDisabled(input.provider)) throw new HttpError(400, input.provider + " is currently disabled");
    if (typeof input.prompt !== "string") {
      throw new HttpError(400, "Invalid prompt");
    }
    if (input.model !== undefined && input.model !== null && !isSafeModel(input.model)) {
      throw new HttpError(400, "Invalid model");
    }
    if (input.effort !== undefined && input.effort !== null && !isEffortLevel(input.effort)) {
      throw new HttpError(400, "Invalid effort");
    }
    if (input.threadId) {
      return this.update(input.threadId, (thread) => {
        if (thread.status === "running" || thread.status === "waiting_permission") {
          throw new HttpError(409, "Cannot add a follow-up draft while the thread is running");
        }
        if (thread.turns.length > 0 && input.provider !== thread.provider) {
          throw new HttpError(400, "Cannot change the provider after a thread has run");
        }
        if (input.cwd && path.resolve(input.cwd) !== thread.cwd) {
          throw new HttpError(400, "Cannot change the cwd of an existing thread");
        }
        if (thread.turns.length === 0) {
          thread.provider = input.provider;
          thread.cwd = path.resolve(input.cwd || thread.cwd);
          thread.title = titleFromPrompt(input.prompt);
        }
        if (input.model !== undefined) thread.model = input.model || null;
        if (input.effort !== undefined) thread.effort = input.effort;
        if (input.fast !== undefined) thread.fast = Boolean(input.fast);
        thread.draft = {
          prompt: input.prompt,
          provider: thread.provider,
          model: thread.model,
          ...(thread.effort !== undefined ? { effort: thread.effort } : {}),
          ...(thread.fast ? { fast: true } : {}),
        };
        thread.status = "draft";
      });
    }
    const resolvedCwd = path.resolve(input.cwd || process.cwd());
    const additionalDirs = input.additionalDirs?.length
      ? await this.normalizeAdditionalDirs(input.additionalDirs, resolvedCwd)
      : undefined;
    const now = new Date().toISOString();
    const thread: Thread = {
      id: randomUUID(),
      title: titleFromPrompt(input.prompt),
      provider: input.provider,
      model: input.model || null,
      ...(input.effort !== undefined ? { effort: input.effort } : {}),
      ...(input.fast ? { fast: true } : {}),
      cwd: resolvedCwd,
      ...(additionalDirs && additionalDirs.length > 0 ? { additionalDirs } : {}),
      createdAt: now,
      updatedAt: now,
      status: "draft",
      permissionMode: DEFAULT_PERMISSION_MODE,
      providerSessionId: null,
      turns: [],
      draft: {
        prompt: input.prompt,
        provider: input.provider,
        model: input.model || null,
        ...(input.effort !== undefined ? { effort: input.effort } : {}),
        ...(input.fast ? { fast: true } : {}),
      },
    };
    await this.save(thread);
    return thread;
  }

  async delete(id: string): Promise<void> {
    await this.withThreadLock(id, async () => {
      const thread = await this.get(id);
      if (!thread) throw new HttpError(404, "Thread not found");
      if (thread.status === "running" || thread.status === "waiting_permission") {
        throw new HttpError(409, "Cannot delete a running thread");
      }
      await unlink(this.fileFor(id));
    });
  }
}

function isPid(pid: unknown): pid is number {
  return typeof pid === "number" && Number.isInteger(pid) && pid > 0 && pid <= 2_147_483_647;
}

export function processStartTime(pid: number): string {
  if (!isPid(pid) || process.platform === "win32") return "";
  const output = spawnSync("/bin/ps", ["-p", String(pid), "-o", "lstart="], { encoding: "utf8" });
  return output.status === 0 ? output.stdout.trim() : "";
}

function processAlive(pid: number): boolean {
  if (!isPid(pid)) return false;
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    return (error as NodeJS.ErrnoException).code === "EPERM";
  }
}

function isThread(value: unknown): value is Thread {
  if (!value || typeof value !== "object") return false;
  const thread = value as Partial<Thread>;
  return (
    isSafeId(thread.id) &&
    typeof thread.title === "string" &&
    isProvider(thread.provider) &&
    (thread.model === null || isSafeModel(thread.model)) &&
    (thread.providerSessionId === null ||
      isProviderSessionId(thread.provider, thread.providerSessionId)) &&
    typeof thread.cwd === "string" &&
    typeof thread.createdAt === "string" &&
    typeof thread.updatedAt === "string" &&
    typeof thread.status === "string" &&
    (THREAD_STATUSES as readonly string[]).includes(thread.status) &&
    (thread.permissionMode === undefined || isPermissionMode(thread.permissionMode)) &&
    (thread.runnerPid === undefined || isPid(thread.runnerPid)) &&
    (thread.runnerStartedAt === undefined || typeof thread.runnerStartedAt === "string") &&
    (thread.archivedAt === undefined || thread.archivedAt === null || typeof thread.archivedAt === "string") &&
    Array.isArray(thread.turns) &&
    thread.turns.every((turn) => {
      if (!turn || typeof turn !== "object") return false;
      const value = turn as Partial<Thread["turns"][number]>;
      return (
        isSafeId(value.id) &&
        typeof value.prompt === "string" &&
        typeof value.sentAt === "string" &&
        (TURN_STATUSES as readonly string[]).includes(value.status ?? "") &&
        Array.isArray(value.events)
      );
    }) &&
    (thread.draft === null ||
      (!!thread.draft &&
        typeof thread.draft.prompt === "string" &&
        isProvider(thread.draft.provider) &&
        (thread.draft.model === null || isSafeModel(thread.draft.model))))
  );
}

export function normalizeDraft(value: unknown): Draft | null {
  if (value === null) return null;
  if (!value || typeof value !== "object") throw new HttpError(400, "Invalid draft");
  const draft = value as Partial<Draft>;
  if (typeof draft.prompt !== "string") throw new HttpError(400, "Invalid prompt");
  if (!isProvider(draft.provider)) throw new HttpError(400, "Invalid provider");
  if (isProviderDisabled(draft.provider)) throw new HttpError(400, draft.provider + " is currently disabled");
  if (draft.model !== undefined && draft.model !== null && !isSafeModel(draft.model)) {
    throw new HttpError(400, "Invalid model");
  }
  if (draft.effort !== undefined && draft.effort !== null && !isEffortLevel(draft.effort)) {
    throw new HttpError(400, "Invalid effort");
  }
  if (draft.fast !== undefined && typeof draft.fast !== "boolean") {
    throw new HttpError(400, "Invalid fast");
  }
  return {
    prompt: draft.prompt,
    provider: draft.provider,
    model: typeof draft.model === "string" && draft.model ? draft.model : null,
    effort: draft.effort ?? null,
    fast: Boolean(draft.fast),
  };
}

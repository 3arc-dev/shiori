export const PROVIDERS = ["codex", "pi", "agy"] as const;
export type Provider = (typeof PROVIDERS)[number];

// Temporarily disabled providers. The SHIORI_DISABLED_PROVIDERS environment variable
// overrides the list. Separate names with commas or set an empty value to enable every provider.
const defaultDisabledProviders: Provider[] = [];
function loadDisabledProviders(): Provider[] {
  const raw = process.env.SHIORI_DISABLED_PROVIDERS;
  if (raw === undefined) return defaultDisabledProviders;
  return raw.split(",").map((item) => item.trim()).filter((item): item is Provider =>
    item !== "" && (PROVIDERS as readonly string[]).includes(item));
}
export let DISABLED_PROVIDERS: Provider[] = loadDisabledProviders();
export function setDisabledProvidersForTest(providers: Provider[]): void {
  DISABLED_PROVIDERS = providers;
}
export function isProviderDisabled(provider: Provider | string): boolean {
  return DISABLED_PROVIDERS.includes(provider as Provider);
}

export const THREAD_STATUSES = [
  "draft",
  "running",
  "idle",
  "error",
  "stopped",
  "waiting_permission",
] as const;
export type ThreadStatus = (typeof THREAD_STATUSES)[number];

export const TURN_STATUSES = ["running", "completed", "error", "stopped"] as const;
export type TurnStatus = (typeof TURN_STATUSES)[number];

export const PERMISSION_MODES = ["ask", "read_only", "allow_all"] as const;
export type PermissionMode = (typeof PERMISSION_MODES)[number];
export const DEFAULT_PERMISSION_MODE: PermissionMode = "read_only";

export const EFFORT_LEVELS = ["low", "medium", "high", "xhigh", "max"] as const;
export type EffortLevel = (typeof EFFORT_LEVELS)[number];

export interface ModelOption {
  id: string;
  label: string;
}

export interface Project {
  id: string;
  name: string;
  cwd: string;
  additionalDirs?: string[];
  defaultProvider?: Provider;
  defaultModel?: string | null;
  defaultEffort?: EffortLevel | null;
  defaultFast?: boolean;
  defaultPermissionMode?: PermissionMode;
  createdAt: string;
}

export interface Draft {
  prompt: string;
  provider: Provider;
  model: string | null;
  effort?: EffortLevel | null;
  fast?: boolean;
}

export interface TextEvent {
  type: "text";
  text: string;
}

export interface ToolEvent {
  type: "tool";
  name: string;
  input: unknown;
  output: unknown;
  status: string;
}

export interface PermissionEvent {
  type: "permission";
  requestId: string;
  title: string;
  options: PermissionOption[];
  decision?: string;
  autoApproved?: boolean;
  autoApprovedReason?: "read_only" | "allowed_list";
}

export interface PermissionOption {
  optionId: string;
  name: string;
  kind?: string;
}

export interface StatusEvent {
  type: "status";
  status: ThreadStatus;
}

export interface ErrorEvent {
  type: "error";
  message: string;
}

export interface RawEvent {
  type: "raw";
  line: string;
}

export interface ThoughtEvent {
  type: "thought";
  text: string;
}

export interface UsageEvent {
  type: "usage";
  used: number;
  size?: number;
}

export interface AvailableCommand {
  name: string;
  description?: string;
}

export type AgentEvent =
  | TextEvent
  | ToolEvent
  | PermissionEvent
  | StatusEvent
  | ErrorEvent
  | RawEvent
  | ThoughtEvent
  | UsageEvent;

export interface Turn {
  id: string;
  prompt: string;
  sentAt: string;
  events: AgentEvent[];
  status: TurnStatus;
}

export interface Thread {
  id: string;
  title: string;
  provider: Provider;
  model: string | null;
  effort?: EffortLevel | null;
  fast?: boolean;
  cwd: string;
  additionalDirs?: string[];
  createdAt: string;
  updatedAt: string;
  status: ThreadStatus;
  permissionMode: PermissionMode;
  archivedAt?: string | null;
  runnerPid?: number;
  runnerStartedAt?: string;
  providerSessionId: string | null;
  availableCommands?: AvailableCommand[];
  turns: Turn[];
  draft: Draft | null;
}

export interface CreateDraftInput {
  provider: Provider;
  model?: string | null;
  effort?: EffortLevel | null;
  fast?: boolean;
  cwd?: string;
  additionalDirs?: string[];
  prompt: string;
  threadId?: string;
}

export function isProvider(value: unknown): value is Provider {
  return typeof value === "string" && (PROVIDERS as readonly string[]).includes(value);
}

export function isPermissionMode(value: unknown): value is PermissionMode {
  return typeof value === "string" && (PERMISSION_MODES as readonly string[]).includes(value);
}

export function isEffortLevel(value: unknown): value is EffortLevel {
  return typeof value === "string" && (EFFORT_LEVELS as readonly string[]).includes(value);
}

export function isSafeId(value: unknown): value is string {
  return (
    typeof value === "string" &&
    /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$/.test(value) &&
    value !== "." &&
    value !== ".."
  );
}

const OPTION_VALUE = /^[A-Za-z0-9][A-Za-z0-9._:\/@+-]{0,255}$/;
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;

export function isSafeModel(value: unknown): value is string {
  return typeof value === "string" && OPTION_VALUE.test(value);
}

export function isProviderSessionId(provider: Provider, value: unknown): value is string {
  if (typeof value !== "string" || !OPTION_VALUE.test(value)) return false;
  return provider !== "pi" || UUID.test(value);
}

export function titleFromPrompt(prompt: string): string {
  const firstLine = prompt.trim().split(/\r?\n/, 1)[0] ?? "";
  return firstLine.slice(0, 80) || "Untitled draft";
}

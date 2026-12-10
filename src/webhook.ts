import { execFile } from "node:child_process";
import { readFile } from "node:fs/promises";
import { hostname } from "node:os";
import path from "node:path";
import type { ThreadStore } from "./state.ts";
import type { Thread, TurnStatus } from "./types.ts";

interface WebhookConfig {
  url?: string;
  keychainService?: string;
  projects?: Record<string, string>;
}

export function environmentWithoutWebhookSecret(): NodeJS.ProcessEnv {
  const env = { ...process.env };
  delete env.SHIORI_WEBHOOK_SECRET;
  return env;
}

function keychainSecret(service: string): Promise<string | undefined> {
  if (process.platform !== "darwin") return Promise.resolve(undefined);
  return new Promise((resolve) => {
    execFile("/usr/bin/security", ["find-generic-password", "-s", service, "-w"],
      { timeout: 2000, maxBuffer: 8192 }, (error, stdout) => resolve(error ? undefined : stdout.trim() || undefined));
  });
}

async function webhookSettings(store: ThreadStore, cwd: string, override?: string): Promise<{ url?: string; secret?: string }> {
  let config: WebhookConfig = {};
  try {
    const value = JSON.parse(await readFile(path.join(store.stateDir, "config.json"), "utf8"));
    if (value?.webhook && typeof value.webhook === "object") config = value.webhook;
  } catch { /* Skip notifications when there is no configuration */ }
  const url = override ?? config.projects?.[cwd] ?? config.url;
  if (typeof url !== "string" || !url) return {};
  const target = new URL(url);
  if (target.protocol !== "https:" || target.username || target.password || target.hash) {
    throw new Error("Invalid HTTPS webhook URL");
  }
  const secret = process.env.SHIORI_WEBHOOK_SECRET ||
    await keychainSecret(typeof config.keychainService === "string" ? config.keychainService : "shiori-webhook");
  return { url, secret };
}

function warnMissing(settings: { url?: string; secret?: string }): boolean {
  if (!settings.url) {
    console.error("[shiori] Skipped notification because the webhook URL is missing");
    return true;
  }
  if (!settings.secret) {
    console.error("[shiori] Skipped notification because the webhook key is missing");
    return true;
  }
  return false;
}

export async function warnMissingWebhook(store: ThreadStore, cwd: string, override?: string): Promise<void> {
  try { warnMissing(await webhookSettings(store, cwd, override)); }
  catch { console.error("[shiori] Could not verify the webhook configuration"); }
}

export async function notifyWebhook(
  store: ThreadStore, thread: Thread, turnId: string, status: TurnStatus, override?: string,
): Promise<void> {
  try {
    const settings = await webhookSettings(store, thread.cwd, override);
    if (warnMissing(settings)) return;
    const projects = await store.listProjects();
    const project = projects.find((entry) => entry.cwd === thread.cwd);
    const { url, secret } = settings;
    const body = JSON.stringify({
      threadId: thread.id, turnId, status, threadStatus: thread.status,
      exitCode: status === "completed" ? 0 : 1, provider: thread.provider,
      model: thread.model ?? null, project: project ? { id: project.id, name: project.name } : null,
      cwd: thread.cwd, host: hostname(), finishedAt: new Date().toISOString(),
    });
    for (let attempt = 0; attempt < 2; attempt++) {
      try {
        const response = await fetch(url!, {
          method: "POST", headers: { "content-type": "application/json", authorization: `Bearer ${secret}` },
          body, signal: AbortSignal.timeout(2000), redirect: "error",
        });
        if (response.ok) return;
      } catch { /* Keep the URL and key out of error messages */ }
    }
    console.error("[shiori] Webhook delivery failed");
  } catch {
    console.error("[shiori] Webhook delivery failed");
  }
}

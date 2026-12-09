import { lstat, rename } from "node:fs/promises";
import { homedir } from "node:os";
import path from "node:path";

export async function migrateStateDir(base: string): Promise<void> {
  const oldDir = path.join(base, "agent-desk");
  const newDir = path.join(base, "shiori");
  const exists = async (dir: string) => {
    try { await lstat(dir); return true; }
    catch (error) {
      if ((error as NodeJS.ErrnoException).code === "ENOENT") return false;
      throw error;
    }
  };
  try {
    if (await exists(newDir) || !(await exists(oldDir))) return;
    try { await rename(oldDir, newDir); }
    catch (error) {
      // 別プロセスが先に移行した場合は、その結果を使う。
      if ((error as NodeJS.ErrnoException).code === "ENOENT" && await exists(newDir)) return;
      throw error;
    }
  } catch (error) {
    throw new Error(`状態ディレクトリを移行できません: ${error instanceof Error ? error.message : String(error)}`);
  }
}

export async function migrateDefaultStateDir(): Promise<void> {
  if (process.env.SHIORI_STATE_DIR) return;
  const xdg = process.env.XDG_STATE_HOME;
  await migrateStateDir(xdg && path.isAbsolute(xdg) ? xdg : path.join(homedir(), ".local", "state"));
}

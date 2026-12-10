import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { migrateStateDir } from "../src/migration.ts";

test("Legacy state migrates once without overwriting migrated data", async () => {
  const base = await mkdtemp(path.join(tmpdir(), "shiori-migration-"));
  try {
    await mkdir(path.join(base, "agent-desk"));
    await writeFile(path.join(base, "agent-desk", "data"), "old");
    await migrateStateDir(base);
    assert.equal(await readFile(path.join(base, "shiori", "data"), "utf8"), "old");
    await mkdir(path.join(base, "agent-desk"));
    await writeFile(path.join(base, "agent-desk", "data"), "new old");
    await migrateStateDir(base);
    assert.equal(await readFile(path.join(base, "shiori", "data"), "utf8"), "old");
    assert.equal(await readFile(path.join(base, "agent-desk", "data"), "utf8"), "new old");
  } finally { await rm(base, { recursive: true, force: true }); }
});

test("The CLI migrates legacy XDG state and the old command emits a deprecation warning", async () => {
  const { spawnSync } = await import("node:child_process");
  const base = await mkdtemp(path.join(tmpdir(), "shiori-cli-migration-"));
  try {
    await mkdir(path.join(base, "agent-desk"));
    await writeFile(path.join(base, "agent-desk", "data"), "old");
    const env: NodeJS.ProcessEnv = { ...process.env, XDG_STATE_HOME: base };
    delete env.SHIORI_STATE_DIR;
    const result = spawnSync(process.execPath, [path.resolve("bin/agent-desk"), "--help"], { env, encoding: "utf8" });
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stdout, /shiori/);
    assert.equal(result.stderr.trim().split("\n").length, 1);
    assert.match(result.stderr, /deprecated/);
    assert.equal(await readFile(path.join(base, "shiori", "data"), "utf8"), "old");
  } finally { await rm(base, { recursive: true, force: true }); }
});

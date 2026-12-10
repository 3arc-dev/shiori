import assert from "node:assert/strict";
import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { chmod, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import type { TestContext } from "node:test";
import { startServer, type RunningServer } from "../src/server.ts";
import { setDisabledProvidersForTest } from "../src/types.ts";

export const cliPath = path.resolve("bin/shiori");

export async function temporaryDirectory(t: TestContext): Promise<string> {
  const directory = await mkdtemp(path.join(tmpdir(), "shiori-test-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  return directory;
}

export async function writeExecutable(file: string, content: string): Promise<void> {
  await writeFile(file, content, { mode: 0o700 });
  await chmod(file, 0o700);
}

export function runCli(
  args: string[],
  options: { env?: NodeJS.ProcessEnv; input?: string; cwd?: string } = {},
): Promise<{ code: number; stdout: string; stderr: string }> {
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [cliPath, ...args], {
      cwd: options.cwd,
      // Enable agy for these tests. Separate tests cover disabling it with the production environment.
      env: { SHIORI_DISABLED_PROVIDERS: "", ...process.env, ...options.env },
      stdio: ["pipe", "pipe", "pipe"],
    });
    let stdout = "";
    let stderr = "";
    child.stdout.setEncoding("utf8").on("data", (chunk: string) => (stdout += chunk));
    child.stderr.setEncoding("utf8").on("data", (chunk: string) => (stderr += chunk));
    child.on("error", reject);
    child.on("close", (code) => resolve({ code: code ?? 1, stdout, stderr }));
    child.stdin.end(options.input);
  });
}

export type TestServer = RunningServer & { cookie: string };

export async function openSession(server: RunningServer): Promise<string> {
  const response = await fetch(server.launchUrl, { redirect: "manual" });
  assert.equal(response.status, 303);
  const cookie = response.headers.get("set-cookie")?.split(";", 1)[0];
  assert.ok(cookie);
  return cookie;
}

export function sessionFetch(
  server: { url: string; cookie: string },
  input: string,
  init: RequestInit = {},
): Promise<Response> {
  const headers = new Headers(init.headers);
  if (!headers.has("Cookie")) headers.set("Cookie", server.cookie);
  return fetch(input.startsWith("http") ? input : new URL(input, server.url), { ...init, headers });
}

export async function startCliServer(
  t: TestContext,
  options: { stateDir: string; args?: string[]; env?: NodeJS.ProcessEnv; launchSecret?: string },
): Promise<{ child: ChildProcessWithoutNullStreams; url: string; openUrl: string; cookie: string; lines: string[] }> {
  const args = ["serve", "--port", "0", ...(options.args ?? [])];
  if (options.launchSecret) args.push("--launch-secret-stdin");
  const child = spawn(process.execPath, [cliPath, ...args], {
    env: { ...process.env, SHIORI_STATE_DIR: options.stateDir, ...options.env },
    stdio: ["pipe", "pipe", "pipe"],
  });
  if (options.launchSecret) child.stdin.write(`${options.launchSecret}\n`);
  t.after(async () => {
    if (child.exitCode !== null || child.signalCode !== null) return;
    child.stdin.destroy();
    child.kill("SIGTERM");
    await waitFor(() => child.exitCode !== null || child.signalCode !== null);
  });
  const lines = await new Promise<string[]>((resolve, reject) => {
    let stdout = "";
    let stderr = "";
    const requiredLines = options.launchSecret ? 1 : 2;
    const timer = setTimeout(() => reject(new Error(`Timed out starting the server: ${stderr}`)), 5_000);
    const finish = (error?: Error) => {
      clearTimeout(timer);
      child.stdout.off("data", onData);
      child.off("error", onError);
      child.off("exit", onExit);
      if (error) reject(error);
      else resolve(stdout.trimEnd().split("\n"));
    };
    const onData = (chunk: Buffer) => {
      stdout += chunk.toString("utf8");
      if (stdout.trimEnd().split("\n").length >= requiredLines) finish();
    };
    const onError = (error: Error) => finish(error);
    const onExit = (code: number | null) => finish(new Error(`Server exited with status ${code}: ${stderr}`));
    child.stdout.on("data", onData);
    child.stderr.setEncoding("utf8").on("data", (chunk: string) => (stderr += chunk));
    child.on("error", onError);
    child.on("exit", onExit);
  });
  const url = lines[0];
  const serverUrl = url.slice("shiori: ".length);
  const openUrl = lines[1]?.slice("open: ".length) ??
    `${serverUrl}launch?s=${options.launchSecret}`;
  const launch = await fetch(openUrl, { redirect: "manual" });
  assert.equal(launch.status, 303);
  const cookie = launch.headers.get("set-cookie")?.split(";", 1)[0];
  assert.ok(cookie);
  return { child, url, openUrl, cookie, lines };
}

export async function waitFor(
  predicate: () => boolean | Promise<boolean>,
  timeout = 5_000,
): Promise<void> {
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    if (await predicate()) return;
    await new Promise((resolve) => setTimeout(resolve, 25));
  }
  throw new Error("Timed out waiting for condition");
}

export async function exists(file: string): Promise<boolean> {
  try {
    await readFile(file);
    return true;
  } catch {
    return false;
  }
}

export async function testServer(
  t: TestContext,
  options: { stateDir: string; env?: NodeJS.ProcessEnv },
): Promise<TestServer> {
  const previous = new Map<string, string | undefined>();
  for (const [key, value] of Object.entries(options.env ?? {})) {
    previous.set(key, process.env[key]);
    if (value === undefined) delete process.env[key];
    else process.env[key] = value;
  }
  t.after(() => {
    for (const [key, value] of previous) {
      if (value === undefined) delete process.env[key];
      else process.env[key] = value;
    }
  });
  // Enable the provider for tests that use the fake ACP binary.
  setDisabledProvidersForTest([]);
  const running = await startServer({ port: 0, stateDir: options.stateDir });
  const cookie = await openSession(running);
  t.after(() => running.close());
  return Object.assign(running, { cookie });
}

export async function createMarkerBinary(
  directory: string,
  name: string,
  marker: string,
): Promise<string> {
  const file = path.join(directory, name);
  await writeExecutable(
    file,
    `#!/bin/sh\n: > "$SHIORI_TEST_MARKER"\nprintf '%s\\n' "$@" > "$SHIORI_TEST_ARGS"\ncat >/dev/null\nexit 0\n`,
  );
  return file;
}

export async function createProcessTreeProvider(directory: string): Promise<{
  bin: string;
  pidFile: string;
  childPidFile: string;
}> {
  const bin = path.join(directory, "process-tree-provider");
  const pidFile = path.join(directory, "provider.pid");
  const childPidFile = path.join(directory, "provider-child.pid");
  await writeExecutable(
    bin,
    `#!/usr/bin/env node
const fs = require("node:fs");
const { spawn } = require("node:child_process");
fs.writeFileSync(process.env.SHIORI_TEST_PID_FILE, String(process.pid));
const child = spawn(process.execPath, ["-e", "process.on('SIGTERM', () => {}); setInterval(() => {}, 1000)"], { stdio: "ignore" });
fs.writeFileSync(process.env.SHIORI_TEST_CHILD_PID_FILE, String(child.pid));
if (process.env.SHIORI_TEST_SIGINT_FILE) {
  process.on("SIGINT", () => fs.writeFileSync(process.env.SHIORI_TEST_SIGINT_FILE, "received"));
}
process.on("SIGTERM", () => {});
setInterval(() => {}, 1000);
`,
  );
  return { bin, pidFile, childPidFile };
}

export function processAlive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    return (error as NodeJS.ErrnoException).code === "EPERM";
  }
}

export async function createFakeAgy(
  t: TestContext,
  directory: string,
  options: {
    permissionCount?: number;
    loadSessionId?: string;
    loadErrorCode?: number;
    loadErrorMessage?: string;
    permissionTitles?: string[];
    permissionInputs?: (Record<string, unknown> | null)[];
    extraUpdates?: Record<string, unknown>[];
  } = {},
): Promise<{
  bin: string;
  trace: string;
  argv: string;
}> {
  const bin = path.join(directory, "fake-agy");
  const trace = path.join(directory, "agy-trace.jsonl");
  const argv = path.join(directory, "agy-argv.json");
  await writeExecutable(
    bin,
    `#!/usr/bin/env node
const fs=require("node:fs");
const readline=require("node:readline");
const trace=process.env.SHIORI_TEST_TRACE;
const argvFile=${JSON.stringify(argv)};
fs.writeFileSync(argvFile,JSON.stringify(process.argv.slice(2)));
const log=(value)=>fs.appendFileSync(trace,JSON.stringify(value)+"\\n");
const send=(value)=>process.stdout.write(JSON.stringify(value)+"\\n");
const permissionTitles=${JSON.stringify(options.permissionTitles ?? null)};
const permissionInputs=${JSON.stringify(options.permissionInputs ?? null)};
const permissionCount=permissionTitles?permissionTitles.length:${options.permissionCount ?? 1};
let promptRequestId;
const pendingPermissions=new Set();
const rl=readline.createInterface({input:process.stdin});
rl.on("line",(line)=>{
  const message=JSON.parse(line);
  log(message);
  if(message.method==="initialize"){
    send({jsonrpc:"2.0",id:9001,method:"fs/readTextFile",params:{path:"/tmp/not-allowed"}});
    send({jsonrpc:"2.0",id:message.id,result:{protocolVersion:1,agentCapabilities:{},agentInfo:{name:"fake",version:"1"}}});
  }else if(message.method==="session/new"){
    send({jsonrpc:"2.0",id:message.id,result:{sessionId:"fake-agy-session"}});
  }else if(message.method==="session/load"){
    if(${options.loadSessionId ? JSON.stringify(options.loadSessionId) : "null"})send({jsonrpc:"2.0",id:message.id,result:{sessionId:${options.loadSessionId ? JSON.stringify(options.loadSessionId) : "null"}}});
    else send({jsonrpc:"2.0",id:message.id,error:{code:${options.loadErrorCode ?? -32602},message:${JSON.stringify(options.loadErrorMessage ?? "not found")}}});
  }else if(message.method==="session/set_model"){
    send({jsonrpc:"2.0",id:message.id,result:{}});
  }else if(message.method==="session/prompt"){
    promptRequestId=message.id;
    const update=(value)=>send({jsonrpc:"2.0",method:"session/update",params:{sessionId:message.params.sessionId,update:value}});
    for(const extra of ${JSON.stringify(options.extraUpdates ?? [])})update(extra);
    update({sessionUpdate:"agent_message_chunk",content:{type:"text",text:"ACP "}});
    update({sessionUpdate:"tool_call",toolCallId:"tool-1",title:"echo",kind:"execute",status:"pending",rawInput:{command:"echo ok"}});
    update({sessionUpdate:"tool_call_update",toolCallId:"tool-1",status:"completed",rawOutput:"ok"});
    update({sessionUpdate:"agent_message_chunk",content:{type:"text",text:"Response"}});
    for(let i=0;i<permissionCount;i++){
      const rpcId=77+i;
      pendingPermissions.add(rpcId);
      const title=permissionTitles?permissionTitles[i]:("Run command "+(i+1));
      send({jsonrpc:"2.0",id:rpcId,method:"session/request_permission",params:{requestId:"permission-"+(i+1),toolCall:{title,kind:"execute",rawInput:permissionInputs?.[i]??(permissionInputs?undefined:{CommandLine:title,Cwd:process.cwd()})},options:[{optionId:"allow",name:"Allow",kind:"allow_once"},{optionId:"reject",name:"Deny",kind:"reject_once"}]}});
    }
    if(permissionCount===0)send({jsonrpc:"2.0",id:promptRequestId,result:{stopReason:"end_turn"}});
  }else if(message.id>=77&&message.id<77+permissionCount){
    pendingPermissions.delete(message.id);
    if(pendingPermissions.size===0)send({jsonrpc:"2.0",id:promptRequestId,result:{stopReason:message.result.outcome.outcome==="selected"?"end_turn":"cancelled"}});
  }
});
rl.on("close",()=>process.exit(0));
`,
  );
  return { bin, trace, argv };
}

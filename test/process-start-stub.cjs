// テストプロセスとその子で同じ識別子を使い、サンドボックス内の /bin/ps に依存しない。
const childProcess = require("node:child_process");
const { syncBuiltinESMExports } = require("node:module");
const spawnSync = childProcess.spawnSync;
childProcess.spawnSync = function (command, args, options) {
  if (command === "/bin/ps" && args?.[0] === "-p" && args?.[2] === "-o" && args?.[3] === "lstart=") {
    return { status: 0, stdout: `test-process-${args[1]}\n`, stderr: "" };
  }
  return spawnSync.apply(this, arguments);
};
syncBuiltinESMExports();

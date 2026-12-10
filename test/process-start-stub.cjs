// Use the same identifier in the test process and its children to avoid depending on /bin/ps in the sandbox.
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

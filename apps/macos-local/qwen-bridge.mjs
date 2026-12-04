import { spawn } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import path from "node:path";
import { qwenAgentPolicy } from "./qwen-isolation.mjs";

// Translate the daemon's Qwen protocol, not arbitrary executable arguments.
function invocation(args, qwen) {
  if (!Array.isArray(args)) return null;
  if (args.length === 1 && ["--version", "-V", "--help", "--list-models"].includes(args[0])) return args;
  const flags = new Map();
  for (let index = 0; index < args.length; index++) {
    const flag = args[index];
    if (flags.has(flag)) return null;
    if (flag === "--yolo") flags.set(flag, true);
    else if (["--model", "--output-format"].includes(flag) && typeof args[index + 1] === "string") {
      flags.set(flag, args[++index]);
    } else return null;
  }
  if (flags.get("--output-format") !== "stream-json" || !flags.get("--yolo")) return null;
  if (flags.has("--model") && flags.get("--model") !== qwen.selection) return null;
  return ["--output-format", "stream-json", "--model", qwen.selection, "--yolo"];
}

export async function startQwenBridge({ qwen, socket, agentHome }) {
  const settings = fs.readFileSync(path.join(qwen.configDir, "settings.json"));
  const processes = new Set();
  const server = http.createServer((req, res) => {
    const close = (status, text) => res.writeHead(status, { Connection: "close" }).end(text);
    if (req.method !== "POST" || req.url !== "/qwen") return close(404, "Unsupported Qwen bridge route");
    if (processes.size >= 4) return close(429, "Too many Qwen invocations");
    let args;
    try { args = invocation(JSON.parse(req.headers["x-qwen-arguments"]), qwen); } catch {}
    if (!args) return close(400, "Qwen invocation does not match the pinned model or supported options");

    let runHome;
    const clean = () => {
      if (!runHome) return;
      try { fs.rmSync(runHome, { recursive: true, force: true }); }
      catch { console.error("Could not clean up isolated Qwen run"); }
    };
    let child;
    try {
      runHome = fs.mkdtempSync(path.join(agentHome, "run-"));
      const configDir = path.join(runHome, ".qwen");
      const tmp = path.join(runHome, "tmp");
      const work = path.join(runHome, "work");
      for (const dir of [configDir, tmp, work]) fs.mkdirSync(dir, { mode: 0o700 });
      fs.writeFileSync(path.join(configDir, "settings.json"), settings, { mode: 0o600 });
      const sandbox = qwenAgentPolicy({ source: qwen.source, agentHome: runHome,
        executable: qwen.executable, ports: [qwen.port], privateRun: true });
      child = spawn("/usr/bin/sandbox-exec", ["-p", sandbox, qwen.executable,
        "--config-dir", configDir, "--setting-sources", "user", ...args], {
        cwd: work, detached: true,
        env: { HOME: runHome, TMPDIR: tmp, PATH: "/usr/bin:/bin", SHELL: "/bin/sh", LANG: "en_US.UTF-8", DO_NOT_TRACK: "1" },
      });
    } catch {
      clean();
      return close(500, "Could not prepare isolated Qwen run");
    }
    processes.add(child);
    function stop() {
      if (!child.pid) return;
      try { process.kill(-child.pid, "SIGKILL"); } catch (err) { if (err.code !== "ESRCH") throw err; }
    }
    res.once("close", stop);
    res.writeHead(200, { Trailer: "X-Qwen-Exit" });
    req.pipe(child.stdin);
    child.stdin.on("error", () => {});
    child.stdout.pipe(res, { end: false });
    child.stderr.resume();
    child.once("error", () => {});
    child.once("close", code => {
      processes.delete(child);
      res.removeListener("close", stop);
      stop();
      clean();
      res.addTrailers({ "X-Qwen-Exit": String(code ?? 1) });
      res.end();
    });
  });
  await new Promise((resolve, reject) => server.once("error", reject).listen(socket, resolve));
  return onClose => {
    server.close(onClose);
    server.closeAllConnections();
  };
}

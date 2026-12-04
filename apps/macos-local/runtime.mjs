import { spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import fs from "node:fs";
import net from "node:net";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath, pathToFileURL } from "node:url";
import { prepareQwen, qwenAgentPolicy } from "./qwen-isolation.mjs";
import { startQwenBridge } from "./qwen-bridge.mjs";

const resources = path.dirname(fileURLToPath(import.meta.url));
const [data, base, db] = process.argv.slice(2);
const webPort = Number(base), apiPort = webPort + 1;
const origin = `http://127.0.0.1:${webPort}`, api = `http://127.0.0.1:${apiPort}`;
const cluster = path.join(data, "database"), sqlite = path.join(data, "workspace.sqlite");
const children = new Set();
let closing = false;
let qwen;
let closeQwenBridge;
process.umask(0o077);
fs.mkdirSync(data, { recursive: true, mode: 0o700 });
const log = fs.openSync(path.join(data, "service.log"), "a", 0o600);
const keyFile = path.join(data, "instance.json");
if (fs.existsSync(cluster) && (!fs.statSync(sqlite, {throwIfNoEntry:false})?.size || !fs.existsSync(path.join(data, "legacy-manifest.sha256")))) {
  const error = "Legacy database found. Complete the verified SQLite import before opening this workspace.";
  fs.writeSync(log, error + "\n");
  throw Error(error);
}
if (!fs.existsSync(keyFile)) {
  if (fs.existsSync(sqlite)) throw Error("Database exists but instance.json is missing");
  fs.writeFileSync(keyFile, JSON.stringify(Array.from({ length: 3 }, () => randomBytes(32).toString("hex"))), { flag: "wx" });
}
const [, jwt, key] = JSON.parse(fs.readFileSync(keyFile));
const env = {
  PATH: "/usr/bin:/bin", HOME: data, TMPDIR: process.env.TMPDIR, LANG: "C", LC_ALL: "C",
  PORT: String(apiPort), HOSTNAME: "127.0.0.1", NODE_ENV: "production", APP_ENV: "production",
  MULTICA_PERSONAL: "1", MULTICA_NATIVE_LOCAL: "1", MULTICA_PERSONAL_KEY: key, JWT_SECRET: jwt,
  DATABASE_URL: pathToFileURL(sqlite).href.replace(/^file:/, "sqlite:"),
  MULTICA_APP_URL: origin, FRONTEND_ORIGIN: origin, REMOTE_API_URL: api,
  ALLOW_SIGNUP: "false", ALLOWED_EMAILS: "owner@personal.invalid", ACCESS_ALLOWED_EMAILS: "owner@personal.invalid",
  ANALYTICS_DISABLED: "true", DO_NOT_TRACK: "1", NEXT_TELEMETRY_DISABLED: "1",
  LOCAL_UPLOAD_DIR: path.join(data, "uploads"),
};
const policy = `(version 1)(allow default)(deny network-outbound)(allow network-outbound (remote unix-socket) ${[webPort, apiPort].map(p => `(remote ip "localhost:${p}")`).join(" ")})`;
function agentPolicy(agentEnv) {
  // Permit network inheritance only for the installed agent executables,
  // never for git, a shell, Node itself or the daemon.
  const paths = new Set();
  for (const name of ["codex", "devin", "agy", "claude", "cursor-agent", "zcode"]) {
    for (const dir of agentEnv.PATH.split(":")) {
      const candidate = path.join(dir, name);
      if (!fs.existsSync(candidate)) continue;
      const real = fs.realpathSync(candidate);
      if (!fs.statSync(real).isFile() || path.basename(real) !== name) continue;
      paths.add(real);
      break;
    }
  }
  if (agentEnv.MULTICA_ZCODE_PATH === path.join(resources, "zcode-local")) paths.add(agentEnv.MULTICA_ZCODE_PATH);
  return policy + [...paths].map(p => `(allow process-exec (with no-sandbox) (literal ${JSON.stringify(p)}))`).join("");
}
function start(bin, args, extra = {}, cwd = resources, agentEnv = null, sandbox) {
  if (closing) throw Error("Cancelled");
  const p = spawn("/usr/bin/sandbox-exec", ["-p", sandbox ?? (agentEnv ? agentPolicy(agentEnv) : policy), bin, ...args], {
    cwd, env: agentEnv ?? { ...env, ...extra }, stdio: ["pipe", log, log],
  });
  children.add(p);
  p.finished = new Promise((resolve, reject) => {
    p.once("error", reject);
    p.once("exit", (code, signal) => {
      children.delete(p);
      code === 0 ? resolve() : reject(Error(`${path.basename(bin)} stopped (${code ?? signal})`));
    });
  });
  p.finished.catch(() => {});
  return p;
}
async function shutdown(error) {
  if (closing) return;
  closing = true;
  closeQwenBridge?.();
  qwen?.close();
  if (error) console.error(error.message);
  for (const p of [...children].reverse()) {
    p.kill("SIGTERM");
    await Promise.race([p.finished.catch(() => {}), sleep(5000)]);
    if (children.has(p)) p.kill("SIGINT");
  }
  process.exit(error ? 1 : 0);
}
process.stdin.resume();
process.stdin.once("end", () => shutdown());
process.on("SIGTERM", () => shutdown());
process.on("SIGINT", () => shutdown());
async function until(proc, test) {
  for (let i = 0; i < 180; i++) {
    if (!children.has(proc)) throw Error("Service stopped during startup");
    try { if (await test()) return; } catch {}
    await sleep(250);
  }
  throw Error("Service startup timed out");
}
async function json(url, data, headers = {}) {
  const r = await fetch(url, { method: data === undefined ? "GET" : "POST", headers: { "Content-Type": "application/json", ...headers }, body: JSON.stringify(data), redirect: "error", signal: AbortSignal.timeout(5000) });
  if (!r.ok) throw Error(`${new URL(url).pathname}: HTTP ${r.status}`);
  return r.json();
}
async function run() {
  for (const port of [apiPort, webPort]) {
    await new Promise((ok, fail) => {
      const probe = net.createServer();
      probe.once("error", fail).listen(port, "127.0.0.1", () => probe.close(ok));
    });
  }
  const backend = start(path.join(resources, "api"), []);
  await until(backend, async () => (await json(api + "/health")).pid === backend.pid);
  // Next writes its route cache beside the standalone server. Never let it
  // mutate sealed resources in the installed application.
  const build = fs.readFileSync(path.join(resources, "web/apps/web/.next/BUILD_ID"), "utf8").trim();
  const runtime = path.join(data, "web-" + build);
  if (!fs.existsSync(runtime)) {
    const stage = fs.mkdtempSync(path.join(data, ".web-"));
    fs.cpSync(path.join(resources, "web"), stage, { recursive: true, verbatimSymlinks: true, mode: fs.constants.COPYFILE_FICLONE });
    fs.renameSync(stage, runtime);
  }
  const web = start(process.execPath, [path.join(runtime, "apps/web/server.js")], { PORT: String(webPort) });
  await until(web, async () => (await fetch(origin + "/login", { signal: AbortSignal.timeout(1500) })).ok);
  const session = await json(api + "/auth/personal/session", {}, { "X-Personal-Key": key });
  const auth = { Authorization: "Bearer " + session.token };
  const spaces = await json(api + "/api/workspaces", undefined, auth);
  const space = spaces[0] ?? await json(api + "/api/workspaces", { name: "Personal", slug: "personal-board" }, { ...auth, "X-Personal-Key": key });
  await json(api + "/api/me/onboarding/complete", { completion_path: "skip_existing", workspace_id: space.id }, auth);
  const verify = db === "feat_multica_native_verify";
  const qwenMode = db === "multica_local_qwen";
  const qwenUpgrade = db === "multica_local_qwen_upgrade";
  const realHome = fs.realpathSync(process.env.HOME);
  const home = qwenMode ? fs.mkdtempSync(path.join(fs.realpathSync(data), "qwen-task-home-")) : verify ? data : process.env.HOME;
  let qwenBridgeSocket;
  if (qwenUpgrade) {
    try {
      const agentHome = fs.mkdtempSync(path.join(fs.realpathSync(data), "qwen-task-home-"));
      qwen = await prepareQwen({ pinFile: path.join(resources, "qwen-relay-pin.json"), home: realHome, agentHome });
      const bridgeDir = fs.mkdtempSync("/private/tmp/multica-qwen-");
      const socket = path.join(bridgeDir, "qwen.sock");
      const close = await startQwenBridge({ qwen, socket, agentHome });
      qwenBridgeSocket = socket;
      closeQwenBridge = () => close(() => fs.rmdirSync(bridgeDir));
    } catch {
      qwen?.close();
      qwen = undefined;
      fs.writeSync(log, "Qwen bridge unavailable; existing workspace and other runtimes remain enabled.\n");
    }
  }
  if (qwenMode) {
    qwen = await prepareQwen({ pinFile: path.join(resources, "qwen-relay-pin.json"), home: realHome, agentHome: home });
    fs.mkdirSync(path.join(home, "tmp"));
  }
  const localBin = path.join(home, ".local/bin");
  if (verify) {
    fs.mkdirSync(localBin, { recursive: true });
    fs.writeFileSync(path.join(localBin, "codex"), "#!/bin/sh\n[ \"$1\" = --version ] && echo 'codex-cli 0.120.0'\n", { mode: 0o700 });
  }
  const profile = "mac-native-local";
  const dir = path.join(home, ".multica/profiles", profile);
  fs.mkdirSync(dir, { recursive: true });
  const config = path.join(dir, "config.json");
  const current = fs.existsSync(config) ? JSON.parse(fs.readFileSync(config)) : {};
  if (!current.server_url || current.server_url === api) {
    const credential = await json(`${api}/api/workspaces/${space.id}/native-daemon`, {}, { ...auth, "X-Personal-Key": key });
    const tmp = path.join(dir, "config-" + randomBytes(8).toString("hex"));
    fs.writeFileSync(tmp, JSON.stringify({ ...current, token: credential.token, server_url: api, app_url: origin, workspace_id: space.id }), { flag: "wx" });
    fs.renameSync(tmp, config);
    const agentEnv = {
      HOME: home, SHELL: verify ? "/usr/bin/false" : qwenMode ? "/bin/sh" : process.env.SHELL,
      TMPDIR: qwenMode ? path.join(home, "tmp") : process.env.TMPDIR,
      PATH: [localBin, ...(qwenMode ? [] : [resources]), ...(verify || qwenMode ? [] : ["/opt/homebrew/bin", "/usr/local/bin"]), "/usr/bin", "/bin", "/usr/sbin"].join(":"),
      LANG: "en_US.UTF-8", MULTICA_DAEMON_ID: profile, MULTICA_LAUNCHED_BY: "desktop",
      DO_NOT_TRACK: "1", MULTICA_SERVER_URL: api, MULTICA_APP_URL: origin,
      ...(verify ? { MULTICA_CODEX_PATH: path.join(localBin, "codex"), MULTICA_ZCODE_PATH: "/nonexistent/zcode", MULTICA_DSH_PATH: "/nonexistent/dsh" } : {}),
      ...(qwenMode ? {
        MULTICA_QWEN_PATH: qwen.executable,
        MULTICA_QWEN_MODEL: qwen.selection,
        MULTICA_QWEN_ARGS: `--config-dir '${qwen.configDir.replaceAll("'", "'\\''")}' --setting-sources user`,
        MULTICA_AGENT_TEMP_BASE: path.join(home, "tmp"),
      } : {}),
      ...(qwenUpgrade ? { MULTICA_QWEN_PATH: qwenBridgeSocket ? path.join(resources, "qwen-local") : "/nonexistent/qwen",
        ...(qwenBridgeSocket ? { MULTICA_QWEN_BRIDGE: qwenBridgeSocket, MULTICA_QWEN_MODEL: qwen.selection } : {}),
      } : {}),
    };
    if (!verify && !qwenMode && fs.existsSync("/Applications/ZCode.app/Contents/Resources/glm/zcode.cjs")) {
      agentEnv.MULTICA_ZCODE_PATH = path.join(resources, "zcode-local");
    }
    const sandbox = qwenMode ? qwenAgentPolicy({
      home: realHome, source: qwen.source, agentHome: home, resources: fs.realpathSync(resources),
      executable: qwen.executable, ports: [webPort, apiPort, qwen.port],
    }) : undefined;
    const daemon = start(path.join(resources, "multica"), ["--profile", profile, "daemon", "start", "--foreground", "--no-auto-update", "--no-auto-reload"], {}, home, agentEnv, sandbox);
    if (qwenMode) daemon.finished.then(() => shutdown(Error("Qwen daemon stopped")), shutdown);
  }
  process.stdout.write(`${origin}/login#${session.ticket}\n`);
  await Promise.race([web.finished, backend.finished]);
  if (!closing) throw Error("Local service exited");
}
run().catch(shutdown);

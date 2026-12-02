import { spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import fs from "node:fs";
import net from "node:net";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath } from "node:url";

const resources = path.dirname(fileURLToPath(import.meta.url));
const [data, base, db] = process.argv.slice(2);
const webPort = Number(base), apiPort = webPort + 1, pgPort = webPort + 2;
const origin = `http://127.0.0.1:${webPort}`, api = `http://127.0.0.1:${apiPort}`;
const pg = path.join(resources, "pg/bin"), cluster = path.join(data, "database");
const children = new Set();
let closing = false;
process.umask(0o077);
fs.mkdirSync(data, { recursive: true, mode: 0o700 });
const log = fs.openSync(path.join(data, "service.log"), "a", 0o600);
const keyFile = path.join(data, "instance.json");
if (!fs.existsSync(keyFile)) {
  if (fs.existsSync(cluster)) throw Error("Database exists but instance.json is missing");
  fs.writeFileSync(keyFile, JSON.stringify(Array.from({ length: 3 }, () => randomBytes(32).toString("hex"))), { flag: "wx" });
}
const [password, jwt, key] = JSON.parse(fs.readFileSync(keyFile));
const env = {
  PATH: "/usr/bin:/bin", HOME: data, TMPDIR: process.env.TMPDIR, LANG: "C", LC_ALL: "C",
  PORT: String(apiPort), HOSTNAME: "127.0.0.1", NODE_ENV: "production", APP_ENV: "production",
  MULTICA_PERSONAL: "1", MULTICA_NATIVE_LOCAL: "1", MULTICA_PERSONAL_KEY: key, JWT_SECRET: jwt,
  DATABASE_URL: `postgres://multica:${password}@127.0.0.1:${pgPort}/${db}?sslmode=disable`,
  MULTICA_APP_URL: origin, FRONTEND_ORIGIN: origin, REMOTE_API_URL: api,
  ALLOW_SIGNUP: "false", ALLOWED_EMAILS: "owner@personal.invalid", ACCESS_ALLOWED_EMAILS: "owner@personal.invalid",
  ANALYTICS_DISABLED: "true", DO_NOT_TRACK: "1", NEXT_TELEMETRY_DISABLED: "1",
  LOCAL_UPLOAD_DIR: path.join(data, "uploads"),
};
const policy = `(version 1)(allow default)(deny network-outbound)(allow network-outbound (remote unix-socket) ${[webPort, apiPort, pgPort].map(p => `(remote ip "localhost:${p}")`).join(" ")})`;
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
function start(bin, args, extra = {}, cwd = resources, agentEnv = null) {
  if (closing) throw Error("Cancelled");
  const p = spawn("/usr/bin/sandbox-exec", ["-p", agentEnv ? agentPolicy(agentEnv) : policy, bin, ...args], {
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
  for (const port of [pgPort, apiPort, webPort]) {
    await new Promise((ok, fail) => {
      const probe = net.createServer();
      probe.once("error", fail).listen(port, "127.0.0.1", () => probe.close(ok));
    });
  }
  if (!fs.existsSync(cluster)) {
    const stage = fs.mkdtempSync(path.join(data, ".init-"));
    const init = start(path.join(pg, "initdb"), ["-D", stage, "-U", "multica", "-A", "scram-sha-256", "--pwfile=/dev/stdin", "--no-locale", "-E", "UTF8"]);
    init.stdin.end(password + "\n");
    await init.finished;
    const create = start(path.join(pg, "postgres"), ["--single", "-D", stage, "postgres"]);
    create.stdin.end(`CREATE DATABASE "${db}";\n`);
    await create.finished;
    fs.renameSync(stage, cluster);
  }
  const postgres = start(path.join(pg, "postgres"), ["-D", cluster, "-h", "127.0.0.1", "-p", String(pgPort), "-k", ""]);
  await until(postgres, () => fs.readFileSync(path.join(cluster, "postmaster.pid"), "utf8").includes("ready"));
  await start(path.join(resources, "migrate"), ["up"]).finished;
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
  const home = verify ? data : process.env.HOME;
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
      HOME: home, SHELL: verify ? "/usr/bin/false" : process.env.SHELL, TMPDIR: process.env.TMPDIR,
      PATH: [localBin, resources, ...(verify ? [] : ["/opt/homebrew/bin", "/usr/local/bin"]), "/usr/bin", "/bin", "/usr/sbin"].join(":"),
      LANG: "en_US.UTF-8", MULTICA_DAEMON_ID: profile, MULTICA_LAUNCHED_BY: "desktop",
      DO_NOT_TRACK: "1", MULTICA_SERVER_URL: api, MULTICA_APP_URL: origin,
      ...(verify ? { MULTICA_ZCODE_PATH: "/nonexistent/zcode", MULTICA_DSH_PATH: "/nonexistent/dsh" } : {}),
    };
    if (!verify && fs.existsSync("/Applications/ZCode.app/Contents/Resources/glm/zcode.cjs")) {
      agentEnv.MULTICA_ZCODE_PATH = path.join(resources, "zcode-local");
    }
    start(path.join(resources, "multica"), ["--profile", profile, "daemon", "start", "--foreground", "--no-auto-update", "--no-auto-reload"], {}, home, agentEnv);
  }
  process.stdout.write(`${origin}/login#${session.ticket}\n`);
  await Promise.race([web.finished, postgres.finished, backend.finished]);
  if (!closing) throw Error("Local service exited");
}
run().catch(shutdown);

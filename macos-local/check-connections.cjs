// Run with Playwright available to Node. No production profile or provider is used.
const assert = require("node:assert/strict");
const { execFile, execFileSync, spawn } = require("node:child_process");
const { once } = require("node:events");
const fs = require("node:fs");
const net = require("node:net");
const os = require("node:os");
const path = require("node:path");
const readline = require("node:readline");
const { setTimeout: sleep } = require("node:timers/promises");
const { promisify } = require("node:util");
const { chromium } = require("playwright");

const app = process.argv[2] || "/Applications/Multica Local.app";
const featuresOnly = process.argv.slice(3).includes("--removed-features");
const res = path.join(app, "Contents/Resources");
const base = 39263;
const web = `http://127.0.0.1:${base}`;
const api = `http://127.0.0.1:${base + 1}`;
const local = url => url.origin === web || url.origin === web.replace("http:", "ws:");

async function audit() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "multica-connections-"));
  let runtime, stopped, browser, timer;
  let controlRequests = 0;
  const versionProbes = [];
  const canary = net.createServer(socket => {
    socket.on("error", () => {});
    socket.once("data", data => {
      if (data.toString().startsWith("version-probe\n")) versionProbes.push("devin --version");
      else controlRequests++;
      socket.end("HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n");
    });
  });
  try {
    canary.listen(0, "127.0.0.1");
    await once(canary, "listening");
    const control = `http://127.0.0.1:${canary.address().port}`;
    assert.equal((await fetch(control)).status, 204, "unrestricted control must succeed");
    // The fixture runtime installs a fake Codex. Add a fake Devin to test
    // whether discovery inherits the task CLI exception before any task runs.
    const bin = path.join(dir, ".local/bin");
    fs.mkdirSync(bin, { recursive: true });
    const source = path.join(dir, "probe.c");
    fs.writeFileSync(source, `#include <arpa/inet.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>
int main(int argc, char **argv) {
  if (argc != 2 || strcmp(argv[1], "--version")) return 1;
  int fd = socket(AF_INET, SOCK_STREAM, 0);
  struct sockaddr_in addr = {.sin_len=sizeof(addr), .sin_family=AF_INET, .sin_port=htons(${canary.address().port})};
  inet_pton(AF_INET, "127.0.0.1", &addr.sin_addr);
  if (fd >= 0 && !connect(fd, (struct sockaddr *)&addr, sizeof(addr)))
    write(fd, "version-probe\\n", 14);
  if (fd >= 0) close(fd);
  puts("devin 3000.3.22");
  return 0;
}
`);
    execFileSync("/usr/bin/cc", [source, "-o", path.join(bin, "devin")]);
    const preload = path.join(dir, "observe-policy.cjs");
    // Capture only the profile passed by the packaged launcher, never its
    // child environment or credentials. Forward all calls unmodified.
    fs.writeFileSync(preload, `
      const cp = require('node:child_process'), fs = require('node:fs'), path = require('node:path');
      const spawn = cp.spawn;
      cp.spawn = function(file, args, ...rest) {
        if (file === '/usr/bin/sandbox-exec' && args[0] === '-p' && ['api','multica'].includes(path.basename(args[2])))
          fs.writeFileSync(path.join(__dirname, path.basename(args[2]) + '.sb'), args[1], {mode:0o600});
        return spawn.call(this, file, args, ...rest);
      };
      require('node:module').syncBuiltinESMExports();
    `);
    runtime = spawn(path.join(res, "node"), [
      "--require", preload, path.join(res, "runtime.mjs"), dir, String(base), "feat_multica_native_verify",
    ], {
      env: { HOME: dir, PATH: "/usr/bin:/bin", SHELL: "/usr/bin/false", TMPDIR: os.tmpdir() },
      stdio: ["pipe", "pipe", "inherit"],
    });
    stopped = once(runtime, "exit");
    const lines = readline.createInterface({ input: runtime.stdout });
    const [login] = await Promise.race([
      once(lines, "line"),
      stopped.then(() => { throw Error("isolated services failed to start"); }),
      new Promise((_, reject) => { timer = setTimeout(() => reject(Error("startup timeout")), 90000); }),
    ]);
    clearTimeout(timer);
    assert(login.startsWith(web + "/login#"), "expected a local one-time ticket");
    const key = JSON.parse(fs.readFileSync(path.join(dir, "instance.json")))[2];
    const headers = { "Content-Type": "application/json" };
    const session = await fetch(api + "/auth/personal/session", { method: "POST", headers: { ...headers, "X-Personal-Key": key } });
    assert.equal(session.status, 200);
    const { ticket, token } = await session.json();
    headers.Authorization = `Bearer ${token}`;
    const get = async route => {
      const response = await fetch(api + route, { headers });
      assert(response.ok, `${route}: ${response.status}`);
      return response.json();
    };
    const workspace = (await get("/api/workspaces"))[0];
    headers["X-Workspace-ID"] = workspace.id;
    let fixture, devin;
    for (let i = 0; i < 60 && (!fixture || !devin); i++) {
      const registered = (await get("/api/runtimes")).filter(r => r.status === "online");
      fixture = registered.find(r => r.provider === "codex");
      devin = registered.find(r => r.provider === "devin");
      if (!fixture || !devin) await sleep(250);
    }
    assert(fixture && devin, "both local fake CLIs must register");
    const skillDir = path.join(dir, ".codex/skills/local-fixture");
    fs.mkdirSync(skillDir, { recursive: true });
    fs.writeFileSync(path.join(skillDir, "SKILL.md"), "---\nname: local-fixture\ndescription: Offline fixture\n---\nOnly on this Mac.\n");
    const localSkillRequest = async (suffix, body) => {
      const route = `/api/runtimes/${fixture.id}/local-skills${suffix}`;
      const response = await fetch(api + route, { method: "POST", headers, body: JSON.stringify(body) });
      assert.equal(response.status, 200, route);
      let job = await response.json();
      for (let i = 0; ["pending", "running"].includes(job.status) && i < 100; i++) {
        await sleep(200);
        job = await get(`${route}/${job.id}`);
      }
      assert.equal(job.status, "completed", route);
      return job;
    };
    const found = (await localSkillRequest("", {})).skills.find(entry => entry.name === "local-fixture");
    assert(found, "missing skill from the fake CLI home");
    const imported = (await localSkillRequest("/import", { skill_key: found.key })).skill;
    assert.equal(imported.config.origin.type, "runtime_local");
    assert((await get(`/api/skills/${imported.id}`)).content.includes("Only on this Mac."));
    const profiles = {};
    for (const name of ["api", "multica"]) {
      const { stdout } = await promisify(execFile)("/usr/bin/sandbox-exec", [
        "-f", path.join(dir, `${name}.sb`), path.join(res, "node"), "-e", `
          const net = require('node:net');
          const test = port => new Promise(resolve => {
            const s = net.connect(port, '127.0.0.1');
            s.setTimeout(2000, () => { s.destroy(); resolve('timeout'); });
            s.on('connect', () => { s.end(); resolve('connected'); });
            s.on('error', err => resolve(err.code));
          });
          Promise.all([${base + 1}, ${canary.address().port}].map(test)).then(r => console.log(JSON.stringify(r)));
        `,
      ]);
      profiles[name] = JSON.parse(stdout);
      assert.equal(profiles[name][0], "connected", `${name} local API control`);
      assert(["EPERM", "EACCES"].includes(profiles[name][1]), `${name} must get an OS-level denial`);
    }
    const skillResponse = await fetch(api + "/api/skills", {
      method: "POST", headers, body: JSON.stringify({ name: "local-audit", content: "fixture" }),
    });
    assert(skillResponse.ok, "could not create a local-only test skill");
    const skill = await skillResponse.json();
    const upstream = "https://github.com/offline-fixture/local-skill";
    const archived = await fetch(api + "/api/skills", {
      method: "POST", headers, body: JSON.stringify({
        name: "historical-source-fixture", content: "local copy",
        config: { origin: { type: "github", source_url: upstream } },
      }),
    });
    assert(archived.ok);
    const saved = await archived.json();
    const savedPath = `/api/skills/${saved.id}`;
    assert.equal((await get(savedPath)).config.origin.source_url, upstream);
    const edit = await fetch(api + savedPath, {
      method: "PUT", headers, body: JSON.stringify({ content: "locally edited", base_revision: saved.revision }),
    });
    assert(edit.ok && (await get(savedPath)).content === "locally edited");
    assert((await get(savedPath + "/versions")).length >= 1, "local skill version history unavailable");
    const updatePath = `/api/runtimes/${fixture.id}/update`;
    const id = "00000000-0000-4000-8000-000000000001";
    const probes = [
      ["GET", "/api/tokens"], ["GET", `/api/workspaces/${workspace.id}/qoder`],
      ["GET", "/api/theme-store/themes"], ["GET", `/api/workspaces/${workspace.id}/github/installations`],
      ["GET", "/api/integrations/composio/connections"], ["POST", "/api/feedback"],
      ["GET", updatePath], ["POST", updatePath], ["GET", `${updatePath}/${id}`], ["POST", `${updatePath}/${id}/cancel`],
      ["POST", "/api/me/star-prompt/claim"], ["POST", "/api/me/star-prompt/starred"],
      ["GET", "/api/skills/search"], ["POST", `/api/skills/${skill.id}/refresh`],
    ];
    const routes = [];
    for (const [method, route] of probes) {
      // The refresh probe has no upstream, search has no query and no update version is supplied.
      const r = await fetch(api + route, { method, headers, redirect: "error" });
      routes.push([method, route.replace(/[\da-f-]{36}/g, "{id}"), r.status]);
    }
    const daemon = JSON.parse(fs.readFileSync(path.join(dir, ".multica/profiles/mac-native-local/config.json")));
    const resultRoute = `/api/daemon/runtimes/${fixture.id}/update/${id}/result`;
    const report = await fetch(api + resultRoute, { method: "POST", headers: { ...headers, Authorization: `Bearer ${daemon.token}` } });
    routes.push(["POST", resultRoute.replace(/[\da-f-]{36}/g, "{id}"), report.status]);
    const cliHelp = section => execFileSync(path.join(res, "multica"), [section, "--help"], {
      env: { HOME: dir, PATH: "/usr/bin:/bin" }, encoding: "utf8",
    });
    const featureFindings = [];
    for (const [group, absent, present] of [["skill", "refresh", "update"], ["runtime", "update", "list"]]) {
      const help = cliHelp(group);
      const commands = [...help.matchAll(/^  ([\w-]+):/gm)].map(match => match[1]);
      assert(commands.includes(present), `${group}: missing local command`);
      if (commands.includes(absent)) featureFindings.push(`${group}: removed command listed`);
    }
    browser = await chromium.launch({
      executablePath: process.env.CHROME_PATH || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
      args: ["--disable-background-networking", "--no-proxy-server", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1, EXCLUDE localhost"],
    });
    const ctx = await browser.newContext({ serviceWorkers: "block", locale: "en-US", viewport: { width: 1440, height: 960 } });
    const page = await ctx.newPage();
    const attempts = [], violations = [], intercepted = [], websockets = [];
    let localRequests = 0, phase = "startup";
    await ctx.exposeBinding("recordAuditURL", (_, kind, value) => {
      let url;
      try { url = new URL(value); } catch { return; }
      if (local(url) || !["http:", "https:", "ws:", "wss:"].includes(url.protocol)) return;
      (kind === "CSP" ? violations : attempts).push([phase, kind, url.origin]);
    });
    await ctx.addInitScript(() => {
      const original = window.fetch;
      window.fetch = function (value, ...args) {
        const url = new URL(value instanceof Request ? value.url : value, location.href);
        void window.recordAuditURL("fetch", url.href);
        return original.call(this, value, ...args);
      };
      addEventListener("securitypolicyviolation", e => void window.recordAuditURL("CSP", e.blockedURI));
    });
    await ctx.route("**/*", r => {
      const url = new URL(r.request().url());
      if (!local(url)) { intercepted.push([phase, url.origin]); return r.abort(); }
      localRequests++;
      return r.continue();
    });
    page.on("websocket", ws => websockets.push(new URL(ws.url()).origin));
    await page.goto(`${web}/login#${ticket}`);
    await page.waitForURL("**/issues");
    phase = "control";
    const refused = await page.evaluate(async dest => {
      try { await fetch(dest); return false; } catch { return true; }
    }, control);
    assert(refused);
    await page.waitForTimeout(100);
    assert(attempts.some(([p,,u]) => p === "control" && u === control), "pre-policy instrumentation failed");
    assert(violations.some(([p,,u]) => p === "control" && u === control), "cross-origin control was not refused by CSP");
    for (const route of ["issues", "settings", "runtimes", "agents/new", "skills", `skills/${saved.id}`, "autopilots", "projects", `runtimes/${fixture.id}`]) {
      phase = route.includes(fixture.id) ? "machine detail" : route;
      await page.goto(`${web}/${workspace.slug}/${route}`);
      await page.waitForFunction(() => document.body.innerText.trim().length > 95);
      if (phase === "machine detail") await page.getByText(/codex/i).first().waitFor();
      if (route === "skills") {
        const row = page.getByRole("row").filter({ hasText: saved.name });
        await row.waitFor();
        if (await row.locator(`a[href="${upstream}"]`).count()) featureFindings.push("hosted skill source row link");
        await row.hover();
        await row.getByRole("button", { name: /^actions$/i }).click();
        await page.getByRole("menuitem", { name: /^add to agent$/i }).waitFor();
        if (await page.getByRole("menuitem", { name: /update from source/i }).count()) featureFindings.push("row refresh");
        await page.keyboard.press("Escape");
        await row.getByRole("checkbox").click();
        const toolbar = page.getByRole("toolbar").filter({ has: page.getByRole("button", { name: /^add to agent$/i }) });
        await toolbar.waitFor();
        if (await toolbar.getByRole("button", { name: /^update$/i }).count()) featureFindings.push("bulk refresh");
      }
      if (route === `skills/${saved.id}`) {
        const menu = page.getByRole("button", { name: /^more actions$/i });
        await menu.click();
        await page.getByRole("menuitem", { name: /version history/i }).waitFor();
        if (await page.getByRole("menuitem", { name: /update from source/i }).count()) featureFindings.push("detail refresh");
        if (await page.locator(`a[href="${upstream}"]`).count()) featureFindings.push("hosted skill source detail link");
      }
    }
    await sleep(700);
    assert(websockets.every(origin => local(new URL(origin))));
    assert.equal(controlRequests, 1, "the browser control must never reach the listener");
    console.log(JSON.stringify({
      routes, localRequests, attempts, violations, intercepted, websockets: [...new Set(websockets)],
      profiles, featureFindings, localSkillDiscoveryAndImport: "passed", versionProbeReachedUnlistedPort: versionProbes.length !== 0,
      scope: featuresOnly ? "removed features (CLI exception reported separately)" : "strict isolation including discovery",
    }, null, 2));
    if (attempts.some(([p]) => p !== "control") || violations.some(([p]) => p !== "control") ||
        intercepted.length || featureFindings.length || (!featuresOnly && versionProbes.length) || routes.some(([, , status]) => status !== 404)) process.exitCode = 1;
  } finally {
    clearTimeout(timer);
    if (browser) await browser.close();
    if (runtime) { runtime.stdin.end(); await stopped; }
    canary.close();
    if (!fs.existsSync(path.join(dir, "database/postmaster.pid"))) fs.rmSync(dir, { recursive: true });
  }
}

audit().catch(error => {
  console.error(String(error.message).replace(/\/login#[^\s]+/g, "/login#[redacted]"));
  process.exitCode = 2;
});

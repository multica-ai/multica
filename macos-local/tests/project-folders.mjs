import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import readline from "node:readline";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath } from "node:url";

const tests = path.dirname(fileURLToPath(import.meta.url));
const res = path.resolve(process.argv[2], "Contents/Resources");
const dir = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), "multica-folder-test-")));
const origin = "http://127.0.0.1:39266", api = "http://127.0.0.1:39267";
// An optional existing checkout is attached but never used to run a task.
const existingRepo = process.argv[3] && fs.realpathSync(process.argv[3]);
const plain = path.join(dir, `普通 folder 'A'`), repo = existingRepo || path.join(dir, "Git 项目");
const bin = path.join(dir, ".local/bin"), driver = path.join(dir, "folder-ui");
const env = { HOME: dir, PATH: "/usr/bin:/bin", TMPDIR: dir, SHELL: "/usr/bin/false" };
const git = (at, ...args) => execFileSync("/usr/bin/git", ["-C", at, ...args], { env, encoding: "utf8" }).trim();
console.log("Isolated test directory:", dir);
for (const folder of [plain, bin]) fs.mkdirSync(folder, { recursive: true });
fs.writeFileSync(path.join(plain, "folder-proof.txt"), "direct\n");
if (existingRepo) {
  assert.equal(git(repo, "rev-parse", "--is-inside-work-tree"), "true");
} else {
  fs.mkdirSync(repo);
  fs.writeFileSync(path.join(repo, "folder-proof.txt"), "parallel\n");
  git(repo, "init", "-qb", "main");
  git(repo, "add", "folder-proof.txt");
  git(repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@localhost", "commit", "-qm", "folder fixture");
  fs.writeFileSync(path.join(repo, "uncommitted.txt"), "working copy only\n");
}
fs.symlinkSync(path.join(res, "node"), path.join(bin, "fixture-node"));
fs.copyFileSync(path.join(tests, "folder-cli.mjs"), path.join(bin, "folder-cli.mjs"));
fs.writeFileSync(path.join(bin, "claude"), `#!/bin/sh
exec "$HOME/.local/bin/fixture-node" "$HOME/.local/bin/folder-cli.mjs" "$@"
`, { mode: 0o700 });
execFileSync("swiftc", [path.join(tests, "../ProjectFolder.swift"), path.join(tests, "FolderUI.swift"), "-o", driver]);
async function withRuntime(check) {
  const runtime = spawn(path.join(res, "node"), [path.join(res, "runtime.mjs"), dir, "39266", "feat_multica_native_verify"],
    { env, stdio: ["pipe", "pipe", "inherit"] });
  const stopped = once(runtime, "exit");
  const headers = { "Content-Type": "application/json" };
  async function request(route, body, extra) {
    const response = await fetch(api + route, { method: body ? "POST" : "GET", headers: { ...headers, ...extra },
      body: JSON.stringify(body), redirect: "error", signal: AbortSignal.timeout(5000) });
    assert(response.ok, `${route}: ${response.status} ${response.ok ? "" : await response.text()}`);
    return response.json();
  }
  try {
    const lines = readline.createInterface({ input: runtime.stdout });
    const [login] = await Promise.race([once(lines, "line"), stopped.then(() => { throw Error("Supervisor exited early"); })]);
    assert(login.startsWith(origin + "/login#"));
    const [, , key] = JSON.parse(fs.readFileSync(path.join(dir, "instance.json")));
    const { ticket, token } = await request("/auth/personal/session", {}, { "X-Personal-Key": key });
    headers.Authorization = `Bearer ${token}`;
    const [space] = await request("/api/workspaces");
    headers["X-Workspace-ID"] = space.id;
    const fixture = await until("fixture CLI offline", async () => (await request("/api/runtimes"))
      .find(r => r.daemon_id === "mac-native-local" && r.provider === "claude" && r.status === "online"));
    const checkUI = (existing, phase) => execFileSync(driver, [], {
      input: JSON.stringify({ login: origin + "/login#" + ticket, slug: space.slug,
        existing: existing.id, plain, repo, phase, uiScript: path.join(tests, "folder-ui.js") }),
      stdio: ["pipe", "inherit", "inherit"], timeout: 150000,
    });
    return await check(request, checkUI, fixture);
  } finally {
    runtime.stdin.end();
    await stopped;
  }
}
async function until(description, fn) {
  for (let i = 0; i < 180; i++) {
    const result = await fn();
    if (result) return result;
    await sleep(250);
  }
  throw Error(description);
}
async function verifyBinding(request, project, folder, mode, fixture) {
  const { resources } = await request(`/api/projects/${project.id}/resources`);
  assert.equal(resources.length, 1);
  const [resource] = resources;
  assert.equal(resource.resource_type, "local_directory");
  assert.equal(fs.realpathSync(resource.resource_ref.local_path), folder);
  assert.equal(resource.resource_ref.daemon_id, fixture.daemon_id);
  assert.equal(resource.resource_ref.execution_mode, mode);
  return resource.id;
}

const { existing, binding } = await withRuntime(async (request, checkUI, fixture) => {
  const existing = await request("/api/projects", { title: "Existing Git fixture" });
  checkUI(existing, "initial");
  return { existing, binding: await verifyBinding(request, existing, repo, "worktree", fixture) };
});

await withRuntime(async (request, checkUI, fixture) => {
  checkUI(existing, "restart");
  assert.equal(await verifyBinding(request, existing, repo, "worktree", fixture), binding);
  console.log("Restart: verified the same Git binding and mode in the project UI and API");
  const { projects } = await request("/api/projects");
  const direct = projects.find(p => p.title === "Native direct fixture");
  assert(direct, "new project not persisted");
  await verifyBinding(request, direct, plain, "in_place", fixture);
  const agent = await request("/api/agents", { name: "Folder verification", runtime_id: fixture.id });
  const cases = [[direct, "in_place", "direct"]];
  if (!existingRepo) cases.push([existing, "worktree", "parallel"]);
  for (const [project, mode, proof] of cases) {
    const issue = await request("/api/issues", { title: "Read folder proof " + mode, status: "todo", project_id: project.id,
      assignee_type: "agent", assignee_id: agent.id });
    await until(`${mode} task did not complete`, async () => {
      const [task] = await request(`/api/issues/${issue.id}/task-runs`);
      if (task?.status === "failed") throw Error(`${mode}: ${task.error}`);
      return task?.status === "completed";
    });
    const observed = path.join(dir, "observed-" + proof);
    await until(`test CLI did not read ${proof} in the task directory`, () => fs.existsSync(observed));
    const cwd = fs.readFileSync(observed, "utf8").trim();
    if (mode === "in_place") assert.equal(cwd, plain);
    else {
      assert.notEqual(cwd, repo);
      // The daemon may have removed the temporary worktree by the time the task finishes.
      assert.equal(fs.realpathSync(fs.readFileSync(path.join(dir, "observed-common-dir"), "utf8").trim()), path.join(repo, ".git"));
      assert.equal(fs.readFileSync(path.join(repo, "uncommitted.txt"), "utf8"), "working copy only\n");
      assert.equal(git(repo, "branch", "--show-current"), "main");
    }
    console.log(`${mode}: verified stored binding and fixture CLI working directory`);
  }
});

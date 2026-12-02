import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

// Only touches the dedicated --verify-local database and upload directory.
const dir = path.join(os.tmpdir(), "feat_multica_native_verification");
const api = "http://127.0.0.1:39264";
const [, , key] = JSON.parse(fs.readFileSync(path.join(dir, "instance.json")));
const headers = { "Content-Type": "application/json", "X-Personal-Key": key };
async function request(route, body) {
  const r = await fetch(api + route, { method: body ? "POST" : "GET", headers, body: JSON.stringify(body) });
  if (!r.ok) throw Error(`${route} ${r.status}`);
  return r.json();
}
headers.Authorization = "Bearer " + (await request("/auth/personal/session", {})).token;
delete headers["X-Personal-Key"];
headers["X-Workspace-ID"] = (await request("/api/workspaces"))[0].id;
const workspacePath = `/api/workspaces/${headers["X-Workspace-ID"]}`;
assert.equal((await fetch(api + workspacePath + "/qoder", { headers })).status, 404);
for (const [method, route] of [
  ["GET", "/api/tokens"], ["GET", "/api/apps/catalog"],
  ["GET", "/api/integrations/composio/connections"], ["GET", workspacePath + "/plugins"],
  ["POST", "/api/feedback"],
]) {
  assert.equal((await fetch(api + route, { method, headers })).status, 404, route);
}
// /skills/{id} still matches the path, but has no external-import POST.
assert.equal((await fetch(api + "/api/skills/import", { method: "POST", headers })).status, 405);
assert.equal((await fetch(api + workspacePath + "/native-daemon", { method: "POST", headers })).status, 403);
let online = false;
for (let i = 0; i < 40 && !online; i++) {
  const runtimes = await request("/api/runtimes");
  online = runtimes.some(rt => rt.daemon_id === "mac-native-local" && rt.runtime_mode === "local" && rt.provider === "codex" && rt.status === "online");
  if (!online) await new Promise(resolve => setTimeout(resolve, 500));
}
assert(online, "local fixture CLI must register online");
const fixture = path.join(dir, "check.json");
if (process.argv[2] === "write") {
  const issue = await request("/api/issues", { title: "Native persistence check", status: "todo", allow_duplicate: true });
  await request(`/api/issues/${issue.id}/comments`, { content: "Native comment" });
  const form = new FormData();
  form.set("file", new Blob(["Native attachment verification"]), "native.txt");
  form.set("issue_id", issue.id);
  const upload = await fetch(api + "/api/upload-file", { method: "POST", body: form, headers: { Authorization: headers.Authorization, "X-Workspace-ID": headers["X-Workspace-ID"] } });
  assert(upload.ok, String(upload.status));
  const a = await upload.json();
  assert(a.id);
  fs.writeFileSync(fixture, JSON.stringify({ issue: issue.id, attachment: a.id }));
}
const { issue, attachment } = JSON.parse(fs.readFileSync(fixture));
assert.equal((await request(`/api/issues/${issue}`)).title, "Native persistence check");
assert(JSON.stringify(await request(`/api/issues/${issue}/comments`)).includes("Native comment"));
const download = await fetch(`${api}/api/attachments/${attachment}/download`, { headers });
assert(download.ok);
assert.equal(await download.text(), "Native attachment verification");
console.log("Verified issue, comment and downloaded attachment bytes");

// GENERATED FILE — do not edit. Source: ui/src/page.js (+ shared ui/src/bridge.js).
// Rebuild with `node build/bundle.mjs`. A surface entry must be one classic
// script, so the bridge client is concatenated in front of the surface code.

// Demo Showcase — shared surface client.
//
// Every Multica surface runs as ONE classic script inside a sandboxed iframe
// with an opaque origin: no cookies, no localStorage, no direct network calls.
// The only capability the frame has is the private MessagePort the host hands
// it before this script runs; everything else — reading the issue, writing
// storage, invoking a hook — is a request over that port, which the host
// performs on the signed-in user's own session. The surface holds no credential
// and can never do more than the person looking at it.
//
// In a real plugin you would `import { multica } from "@multica/plugin-sdk"`.
// Like the other examples, this file inlines the SDK's shapes (context, issue +
// comments, storage.user, storage.workspace, data, hooks.invoke, ui.resize) so
// a surface needs nothing beyond `node build/bundle.mjs` concatenating this
// file with ui/src/panel.js or ui/src/page.js. The theme tokens the host pushes
// are applied to :root as CSS custom properties, which is what every rule below
// styles against.

const bridgePending = new Map();
const bridgePort = globalThis.__multicaPluginBridgePortV2;
let bridgeSequence = 0;

if (!(bridgePort instanceof MessagePort)) throw new Error("Multica surface bridge is unavailable");
delete globalThis.__multicaPluginBridgePortV2;
bridgePort.onmessage = (message) => {
  const payload = message.data;
  if (payload?.kind === "theme") return applyThemeTokens(payload.theme);
  const entry = bridgePending.get(payload?.id);
  if (!entry) return;
  bridgePending.delete(payload.id);
  clearTimeout(entry.timer);
  if (payload.ok) entry.resolve(payload.data);
  else entry.reject(Object.assign(new Error(payload.error), { status: payload.status }));
};
bridgePort.start();

function applyThemeTokens(theme) {
  for (const [name, value] of Object.entries(theme ?? {})) {
    document.documentElement.style.setProperty(name, value);
  }
}

// Same call shape and timeout as @multica/plugin-sdk's bridge.request.
function bridgeCall(method, path, body) {
  const id = `r${++bridgeSequence}`;
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      bridgePending.delete(id);
      reject(Object.assign(new Error(`Multica did not answer ${method} ${path} in time`), { status: 408 }));
    }, 15000);
    bridgePending.set(id, { resolve, reject, timer });
    bridgePort.postMessage({ id, kind: "action", method, path, body });
  });
}

function resizeToContent() {
  // The host clamps this; asking for the content height is the normal case.
  bridgePort.postMessage({ id: `resize${Date.now()}`, kind: "ui.resize", height: document.body.scrollHeight + 16 });
}

function statusOf(error) {
  return error?.status ? `${error.message} (HTTP ${error.status})` : error?.message ?? String(error);
}

// Same call shapes as @multica/plugin-sdk + its extensions, inlined here.
function storageApi(scope) {
  return {
    list: async () => (await bridgeCall("GET", `/storage/${scope}`))?.keys ?? [],
    get: async (key) => {
      try {
        return (await bridgeCall("GET", `/storage/${scope}/${encodeURIComponent(key)}`))?.value ?? null;
      } catch (error) {
        if (error.status === 404) return null; // A missing key is an ordinary outcome.
        throw error;
      }
    },
    set: (key, value) => bridgeCall("PUT", `/storage/${scope}/${encodeURIComponent(key)}`, { value }),
    delete: (key) => bridgeCall("DELETE", `/storage/${scope}/${encodeURIComponent(key)}`),
  };
}

const multica = {
  context: { get: () => bridgeCall("GET", "/context") },
  issue: {
    get: (issueId) => bridgeCall("GET", `/issues/${encodeURIComponent(issueId)}`),
    comments: async (issueId) =>
      (await bridgeCall("GET", `/issues/${encodeURIComponent(issueId)}/comments`))?.comments ?? [],
    comment: (issueId, content) =>
      bridgeCall("POST", `/issues/${encodeURIComponent(issueId)}/comments`, { content }),
  },
  storage: { user: storageApi("user"), workspace: storageApi("workspace") },
  data: {
    list: async (entity) => (await bridgeCall("GET", `/data/${encodeURIComponent(entity)}`))?.items ?? [],
    get: (entity, id) => bridgeCall("GET", `/data/${encodeURIComponent(entity)}/${encodeURIComponent(id)}`),
    create: (entity, fields) => bridgeCall("POST", `/data/${encodeURIComponent(entity)}`, fields),
    // PATCH, not PUT: the host applies only the fields present, and host-owned
    // columns (id, created_at) stay untouched.
    update: (entity, id, patch) =>
      bridgeCall("PATCH", `/data/${encodeURIComponent(entity)}/${encodeURIComponent(id)}`, patch),
    delete: (entity, id) => bridgeCall("DELETE", `/data/${encodeURIComponent(entity)}/${encodeURIComponent(id)}`),
  },
  hooks: {
    // The `ui` trigger: the surface asks the HOST to call the plugin's own
    // server, so the call is signed, rate limited, bounded to the granted
    // `net:` domains, and issued a short-lived callback token. A surface
    // fetching its own backend directly would have none of that.
    invoke: async (hookKey, input) => {
      const issue = (await multica.context.get()).issue;
      return bridgeCall("POST", `/hooks/${encodeURIComponent(hookKey)}`, {
        trigger: "ui",
        issue_id: issue?.id,
        input,
      });
    },
  },
  ui: { resize: resizeToContent },
};

// Demo Showcase — the workspace page surface: the acceptance console.
//
// A page is the extension point for workspace-level views: no issue in
// context, so the interesting demos here are the host-managed ENTITY table —
// the team's acceptance checklist, with FULL create/read/update/delete through
// the Action API's /data/{entity} routes — and storage:workspace, where the
// comment.created event hook keeps one discussion counter per issue. Same
// bridge, same theme tokens, same styling vocabulary as the panel — one
// plugin, one surface contract.

document.head.insertAdjacentHTML("beforeend", `<style>
.wrap { padding: 16px 18px; display: grid; gap: 14px; max-width: 720px; margin: 0 auto; }
.head { display: flex; flex-wrap: wrap; align-items: baseline; gap: 10px; }
h1 { font-size: 1.25rem; margin: 0; }
.card { border: 1px solid var(--border); border-radius: var(--radius-card, 8px);
        background: var(--surface, var(--background)); padding: 14px; display: grid; gap: 10px; }
.card-title { font-weight: 600; }
.muted { color: var(--muted-foreground); font-size: var(--text-caption, 12px); }
.row { display: flex; gap: 8px; align-items: center; }
.field { display: grid; gap: 4px; }
.field label { color: var(--muted-foreground); font-size: var(--text-caption, 12px); }
input { padding: 6px 8px; border: 1px solid var(--border); border-radius: var(--radius, 6px);
        background: var(--background); color: var(--foreground); font: inherit; box-sizing: border-box; }
button { padding: 6px 10px; border: 1px solid var(--border); border-radius: var(--radius, 6px);
         background: var(--background); color: var(--foreground); font: inherit; cursor: pointer; }
button:hover { background: var(--surface-hover, var(--background)); }
button:disabled { opacity: .5; cursor: not-allowed; }
table { border-collapse: collapse; width: 100%; }
th, td { text-align: left; padding: 6px 8px; border-bottom: 1px solid var(--border);
         font-size: var(--text-caption, 12px); vertical-align: top; }
th { color: var(--muted-foreground); font-weight: 500; }
.chip { justify-self: start; padding: 2px 8px; border: 1px solid var(--border);
        border-radius: var(--radius, 6px); font-size: var(--text-caption, 12px);
        color: var(--muted-foreground); }
</style>`);

const ENTITY = "checklist_item";

async function startPage() {
  const root = document.getElementById("root");
  root.innerHTML = `
    <div class="wrap">
      <div class="head">
        <h1>Acceptance Console</h1>
        <span id="who" class="muted">Loading…</span>
        <span id="config" class="chip" hidden></span>
      </div>

      <div class="card">
        <div class="card-title">Acceptance checklist (entity table, full CRUD)</div>
        <div class="row">
          <div class="field" style="flex:2">
            <label for="name">Check name (required, indexed)</label>
            <input id="name" placeholder="e.g. Regression pass on the reported flow">
          </div>
          <div class="field" style="flex:1">
            <label for="ref-kind">Applies to</label>
            <input id="ref-kind" placeholder="issue / pr / release">
          </div>
        </div>
        <div class="row">
          <label><input type="checkbox" id="required"> Required before acceptance</label>
        </div>
        <div class="row">
          <button id="submit">Add check</button>
          <button id="cancel-edit" hidden>Cancel edit</button>
          <button id="refresh" type="button">Refresh</button>
        </div>
        <table id="checks">
          <thead><tr><th>Check</th><th>Required</th><th>Applies to</th><th>Created</th><th></th></tr></thead>
          <tbody></tbody>
        </table>
        <div class="muted">Host-managed table created at install from contributes.entities. Add goes through POST, edits through PATCH (only the fields you change travel), removes through DELETE — all on /data/checklist_item. Uninstall drops the table.</div>
      </div>

      <div class="card">
        <div class="card-title">Discussion counters (storage:workspace)</div>
        <table id="counters">
          <thead><tr><th>Issue</th><th>Discussions counted</th></tr></thead>
          <tbody></tbody>
        </table>
        <div class="row">
          <button id="counters-refresh" type="button">Refresh</button>
        </div>
        <div class="muted">One key per issue, written by the comment.created event hook (discussion-{issue_id}); everyone in the workspace sees the same values. Quotas: 1000 keys / 100KB per key / 5MB per installation.</div>
      </div>

      <div id="status" class="muted" role="status"></div>
    </div>`;

  const status = (text) => { root.querySelector("#status").textContent = text; resizeToContent(); };
  const fields = () => ({
    name: root.querySelector("#name").value.trim(),
    required_check: root.querySelector("#required").checked,
    ref_kind: root.querySelector("#ref-kind").value.trim(),
  });

  // Editing reuses the create form: same fields, the submit button flips to
  // PATCH, and cancel restores create mode. One form, no dual state machine.
  let editingId = null;
  const setEditing = (record) => {
    editingId = record?.id ?? null;
    root.querySelector("#name").value = record?.name ?? "";
    root.querySelector("#required").checked = record?.required_check === true;
    root.querySelector("#ref-kind").value = record?.ref_kind ?? "";
    root.querySelector("#submit").textContent = record ? "Save changes" : "Add check";
    root.querySelector("#cancel-edit").hidden = !record;
    root.querySelector("#name").focus();
  };

  root.querySelector("#cancel-edit").onclick = () => setEditing(null);

  root.querySelector("#submit").onclick = async () => {
    try {
      const data = fields();
      if (!data.name) return status("Check name is required (the entity declares it required=true).");
      if (editingId) {
        await multica.data.update(ENTITY, editingId, data);
        status("Check updated via PATCH — unchanged host columns were not rewritten.");
      } else {
        await multica.data.create(ENTITY, data);
        status("Check added.");
      }
      setEditing(null);
      await loadChecks();
    } catch (error) { status(statusOf(error)); }
  };

  root.querySelector("#refresh").onclick = () => loadChecks().then(() => status("Refreshed."), (error) => status(statusOf(error)));
  root.querySelector("#counters-refresh").onclick = () =>
    loadCounters().then(() => status("Counters refreshed."), (error) => status(statusOf(error)));

  async function loadChecks() {
    const items = await multica.data.list(ENTITY);
    const body = root.querySelector("#checks tbody");
    body.innerHTML = "";
    for (const item of items) {
      const row = document.createElement("tr");
      const edit = document.createElement("button");
      edit.textContent = "Edit";
      edit.onclick = () => setEditing(item);
      const remove = document.createElement("button");
      remove.textContent = "Delete";
      remove.onclick = async () => {
        try {
          await multica.data.delete(ENTITY, item.id);
          if (editingId === item.id) setEditing(null);
          await loadChecks();
          status("Check deleted.");
        } catch (error) { status(statusOf(error)); }
      };
      row.insertCell().textContent = item.name ?? "";
      row.insertCell().textContent = item.required_check === true ? "yes" : "no";
      row.insertCell().textContent = item.ref_kind ?? "";
      row.insertCell().textContent = (item.created_at ?? "").slice(0, 19).replace("T", " ");
      const actions = row.insertCell();
      actions.style.whiteSpace = "nowrap";
      actions.append(edit, " ", remove);
      body.appendChild(row);
    }
    if (items.length === 0) {
      const row = document.createElement("tr");
      row.insertCell().textContent = "No checks yet — add the first one above.";
      row.insertCell(); row.insertCell(); row.insertCell(); row.insertCell();
      body.appendChild(row);
    }
    resizeToContent();
  }

  async function loadCounters() {
    // storage list returns every key this installation holds in the scope;
    // the counter keys are the ones the event hook wrote.
    const keys = (await multica.storage.workspace.list()).filter((entry) => entry.key.startsWith("discussion-"));
    const body = root.querySelector("#counters tbody");
    body.innerHTML = "";
    for (const entry of keys) {
      const row = document.createElement("tr");
      const value = await multica.storage.workspace.get(entry.key);
      const issueId = entry.key.slice("discussion-".length);
      row.insertCell().textContent = issueId.length === 36 ? `…${issueId.slice(-8)}` : issueId;
      row.insertCell().textContent = value ?? "(gone)";
      body.appendChild(row);
    }
    if (keys.length === 0) {
      const row = document.createElement("tr");
      row.insertCell().textContent = "No counters yet — post a comment on any issue with the panel installed.";
      row.insertCell();
      body.appendChild(row);
    }
    resizeToContent();
  }

  let context;
  try {
    context = await multica.context.get();
    root.querySelector("#who").textContent = `${context.user.name} · ${context.workspace.name}`;
    const template = String(context.config.summary_template ?? "").split("\n")[0];
    const chip = root.querySelector("#config");
    chip.textContent = `config.summary_template = ${template ? `${template.slice(0, 60)}${template.length > 60 ? "…" : ""}` : "(unset)"}`;
    chip.hidden = false;
  } catch (error) {
    status(statusOf(error));
    return;
  }

  try {
    await Promise.all([loadChecks(), loadCounters()]);
    status("Ready.");
  } catch (error) {
    status(statusOf(error));
  }
  resizeToContent();
}

startPage();

// GENERATED FILE — do not edit. Source: ui/src/panel.js (+ shared ui/src/bridge.js).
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

// Demo Showcase — the issue_panel surface: the acceptance card.
//
// Every issue gets one card that reads its acceptance state: the issue itself,
// how much discussion it has, the viewer's private note, and a button that
// asks the plugin's own server (through the host, signed, callback-tokened)
// to post a summary comment from the configured template. Posting a comment
// here is also the feed for the comment.created event hook, so the discussion
// counter on the console page moves as you talk.

document.head.insertAdjacentHTML("beforeend", `<style>
.panel { padding: 12px 14px; display: grid; gap: 10px; }
.card { border: 1px solid var(--border); border-radius: var(--radius-card, 8px);
        background: var(--surface, var(--background)); padding: 12px; display: grid; gap: 8px; }
.card-title { font-weight: 600; }
.muted { color: var(--muted-foreground); font-size: var(--text-caption, 12px); }
.chip { justify-self: start; padding: 2px 8px; border: 1px solid var(--border);
        border-radius: var(--radius, 6px); font-size: var(--text-caption, 12px);
        color: var(--muted-foreground); }
.row { display: flex; gap: 8px; align-items: center; }
textarea, input { flex: 1; padding: 6px 8px; border: 1px solid var(--border);
                  border-radius: var(--radius, 6px); background: var(--background);
                  color: var(--foreground); font: inherit; box-sizing: border-box; }
textarea { min-height: 48px; resize: vertical; }
button { padding: 6px 10px; border: 1px solid var(--border); border-radius: var(--radius, 6px);
         background: var(--background); color: var(--foreground); font: inherit; cursor: pointer; }
button:hover { background: var(--surface-hover, var(--background)); }
.comments { margin: 0; padding-left: 18px; display: grid; gap: 4px; font-size: var(--text-caption, 12px); }
.result { margin: 0; padding: 8px; border: 1px solid var(--border); border-radius: var(--radius, 6px);
          background: var(--background); font-size: var(--text-caption, 12px);
          overflow: auto; max-height: 160px; white-space: pre-wrap; }
</style>`);

// The note key is per issue: one acceptance note per member per issue.
const noteKey = (issueId) => `note-${issueId}`;

async function startPanel() {
  const root = document.getElementById("root");
  root.innerHTML = `
    <div class="panel">
      <div id="who" class="muted">Loading…</div>
      <div id="config" class="chip" hidden></div>
      <div class="card">
        <div id="issue-title" class="card-title"></div>
        <div id="issue-meta" class="muted"></div>
        <div id="discussion" class="muted"></div>
      </div>
      <div class="card">
        <div class="card-title">Acceptance note (storage:user)</div>
        <textarea id="note" placeholder="Your private acceptance note for this issue"></textarea>
        <div class="row">
          <button id="save">Save</button>
          <button id="clear">Delete</button>
          <label><input type="checkbox" id="compact" style="flex:0"> Compact</label>
        </div>
        <div class="muted">Per member, per issue: another member (or you on another issue) sees their own note. The Compact preference is stored the same way.</div>
      </div>
      <div class="card">
        <div class="card-title">Acceptance summary (manual/ui hook)</div>
        <button id="summarize">Generate the acceptance summary</button>
        <pre id="summary" class="result" hidden></pre>
        <div class="muted">The host signs the call and hands the plugin's server a short-lived callback token, which posts the template-filled summary comment before the hook answers.</div>
      </div>
      <div class="card">
        <div class="card-title">Discussion (comments:write → comment.created)</div>
        <ul id="comments" class="comments"></ul>
        <div class="row">
          <input id="comment" placeholder="Posted as you, marked via_plugin_id">
          <button id="post">Post</button>
        </div>
        <div class="muted">Every comment fires the plugin's comment.created hook, which keeps the per-issue discussion counter the console page shows.</div>
      </div>
      <div id="status" class="muted" role="status"></div>
    </div>`;

  const status = (text) => { root.querySelector("#status").textContent = text; resizeToContent(); };
  const summaryBox = root.querySelector("#summary");

  root.querySelector("#save").onclick = async () => {
    try {
      await multica.storage.user.set(noteKey(context.issue.id), root.querySelector("#note").value);
      status("Saved to storage:user.");
    } catch (error) { status(statusOf(error)); }
  };
  root.querySelector("#clear").onclick = async () => {
    try {
      await multica.storage.user.delete(noteKey(context.issue.id));
      root.querySelector("#note").value = "";
      status("Deleted from storage:user.");
    } catch (error) { status(statusOf(error)); }
  };

  // A preference is just another storage:user key — same scope, same rules.
  const prefs = root.querySelector("#compact");
  prefs.onchange = async () => {
    try {
      await multica.storage.user.set("prefs", JSON.stringify({ compact: prefs.checked }));
      root.querySelector(".panel").style.fontSize = prefs.checked ? "0.92em" : "";
    } catch (error) { status(statusOf(error)); }
  };

  root.querySelector("#summarize").onclick = async () => {
    status("Calling generate_summary through the host…");
    summaryBox.hidden = true;
    try {
      const result = await multica.hooks.invoke("generate_summary", { note: root.querySelector("#note").value });
      summaryBox.textContent = `${result.summary}\n\n— callback: ${result.callback} (attempt ${result.attempts}, ${result.latency_ms}ms)`;
      summaryBox.hidden = false;
      status("Summary posted as a comment. Check the discussion below.");
      await refreshDiscussion();
    } catch (error) { status(statusOf(error)); }
  };

  root.querySelector("#post").onclick = async () => {
    try {
      await multica.issue.comment(context.issue.id, root.querySelector("#comment").value);
      root.querySelector("#comment").value = "";
      await refreshDiscussion();
      status("Comment posted.");
    } catch (error) { status(statusOf(error)); }
  };

  async function refreshDiscussion() {
    const comments = await multica.issue.comments(context.issue.id);
    const list = root.querySelector("#comments");
    list.innerHTML = "";
    for (const comment of comments.slice(-5)) {
      const item = document.createElement("li");
      item.textContent = comment.content;
      list.appendChild(item);
    }
    // Two views of the same discussion: the host's comment list, and the
    // plugin's own counter, kept in storage:workspace by the event hook.
    const counted = await multica.storage.workspace.get(`discussion-${context.issue.id}`);
    root.querySelector("#discussion").textContent =
      `${comments.length} comment${comments.length === 1 ? "" : "s"}` +
      (counted === null ? "" : ` · counted by this plugin: ${counted}`);
    resizeToContent();
  }

  let context;
  try {
    context = await multica.context.get();
    if (!context.issue) throw new Error("This panel is not mounted on an issue.");
    root.querySelector("#who").textContent =
      `${context.user.name} · ${context.workspace.name} · ${context.issue.identifier}`;
    const template = String(context.config.summary_template ?? "").split("\n")[0];
    const chip = root.querySelector("#config");
    chip.textContent = `config.summary_template = ${template ? `${template.slice(0, 60)}${template.length > 60 ? "…" : ""}` : "(unset)"}`;
    chip.hidden = false;
  } catch (error) {
    status(statusOf(error));
    return;
  }

  try {
    const issue = await multica.issue.get(context.issue.id);
    root.querySelector("#issue-title").textContent = issue.title;
    root.querySelector("#issue-meta").textContent = `${issue.status} · ${issue.priority}`;

    root.querySelector("#note").value = (await multica.storage.user.get(noteKey(context.issue.id))) ?? "";
    const prefs = root.querySelector("#compact");
    try {
      const stored = JSON.parse((await multica.storage.user.get("prefs")) ?? "{}");
      prefs.checked = stored.compact === true;
      if (prefs.checked) root.querySelector(".panel").style.fontSize = "0.92em";
    } catch { /* a malformed preference is a preference, not an error */ }
    await refreshDiscussion();
    status("Ready.");
  } catch (error) {
    status(statusOf(error));
  }
  resizeToContent();
}

startPanel();

// QA Suite — a workspace page surface for test cases and bugs.
//
// One classic script with no module graph: the host inlines it into a generated
// document inside a sandboxed iframe with an opaque origin. There are no
// cookies, no localStorage, and no network calls here — every read and write
// travels over the private MessagePort bridge to the host, which performs it on
// the signed-in user's own session.
//
// The `multica` object below mirrors the shape of @multica/plugin-sdk
// (context.get, data.list/get/create/update/delete, tasks.list/create,
// agents.list, members.list) and calls the plugin Action API paths relative to
// /api/plugin-bridge/v1. It is inlined so this package needs no build step.

const pending = new Map();
const port = globalThis.__multicaPluginBridgePortV2;
let sequence = 0;

if (!(port instanceof MessagePort)) throw new Error("Multica surface bridge is unavailable");
delete globalThis.__multicaPluginBridgePortV2;
port.onmessage = (message) => {
  const payload = message.data;
  if (payload?.kind === "theme") return applyTheme(payload.theme);
  const entry = pending.get(payload?.id);
  if (!entry) return;
  pending.delete(payload.id);
  if (payload.ok) entry.resolve(payload.data);
  else entry.reject(Object.assign(new Error(payload.error), { status: payload.status }));
};
port.start();
boot();

function applyTheme(theme) {
  for (const [name, value] of Object.entries(theme ?? {})) {
    document.documentElement.style.setProperty(name, value);
  }
}

function call(method, path, body) {
  const id = `r${++sequence}`;
  return new Promise((resolve, reject) => {
    pending.set(id, { resolve, reject });
    port.postMessage({ id, kind: "action", method, path, body });
  });
}

function resize() {
  // The host clamps this; asking for the content height is the normal case.
  port.postMessage({ id: `z${Date.now()}`, kind: "ui.resize", height: document.body.scrollHeight + 16 });
}

const entityPath = (entity) => `/data/${encodeURIComponent(entity)}`;
const recordPath = (entity, id) => `/data/${encodeURIComponent(entity)}/${encodeURIComponent(id)}`;
const withQuery = (path, params) => {
  const query = new URLSearchParams();
  for (const [key, value] of Object.entries(params ?? {})) {
    if (value !== undefined && value !== null && value !== "") query.set(key, String(value));
  }
  const qs = query.toString();
  return qs ? `${path}?${qs}` : path;
};

// Same call shapes as @multica/plugin-sdk + its extensions, inlined here.
const multica = {
  context: { get: () => call("GET", "/context") },
  data: {
    list: (entity, options) => {
      const query = { ...(options?.filters ?? {}) };
      if (options?.limit !== undefined) query.limit = options.limit;
      if (options?.cursor) query.cursor = options.cursor;
      return call("GET", withQuery(entityPath(entity), query));
    },
    get: (entity, id) => call("GET", recordPath(entity, id)),
    create: (entity, data) => call("POST", entityPath(entity), data),
    update: (entity, id, patch) => call("PATCH", recordPath(entity, id), patch),
    delete: (entity, id) => call("DELETE", recordPath(entity, id)),
  },
  tasks: {
    list: async (issueId) => (await call("GET", withQuery("/tasks", { issue_id: issueId })))?.tasks ?? [],
    create: (input) => call("POST", "/tasks", { issue_id: input.issueId, agent_id: input.agentId }),
  },
  agents: { list: async () => (await call("GET", "/agents"))?.agents ?? [] },
  members: { list: async () => (await call("GET", "/members"))?.members ?? [] },
};

const TEST_STATUSES = ["draft", "ready", "in_progress", "passed", "failed", "blocked"];
const BUG_SEVERITIES = ["critical", "high", "medium", "low"];
const BUG_STATUSES = ["open", "triaged", "in_progress", "fixed", "closed"];

let context = null;
let agents = [];
let members = [];
let tasks = [];
let activeTab = "test_case";
let filters = { test_case_status: "", bug_severity: "", bug_status: "" };

const STYLES = `
.wrap { padding: 16px 18px; display: grid; gap: 14px; max-width: 960px; margin: 0 auto; }
.head { display: flex; flex-wrap: wrap; align-items: baseline; gap: 10px; }
h1 { font-size: 1.25rem; margin: 0; }
.muted { color: var(--muted-foreground); font-size: var(--text-caption, 12px); }
.tabs { display: flex; gap: 4px; border-bottom: 1px solid var(--border); }
.tab { padding: 8px 14px; border: 0; border-bottom: 2px solid transparent; background: transparent;
       color: var(--muted-foreground); font: inherit; cursor: pointer; }
.tab[aria-selected="true"] { color: var(--foreground); border-bottom-color: var(--foreground); font-weight: 600; }
.card { border: 1px solid var(--border); border-radius: var(--radius-card, 8px);
        background: var(--surface, var(--background)); padding: 14px; display: grid; gap: 12px; }
.card-title { font-weight: 600; }
.row { display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 10px; align-items: end; }
.field { display: grid; gap: 4px; }
.field label, .filters label { color: var(--muted-foreground); font-size: var(--text-caption, 12px); }
input, select, textarea { width: 100%; padding: 6px 8px; border: 1px solid var(--border);
                          border-radius: var(--radius, 6px); background: var(--background);
                          color: var(--foreground); font: inherit; }
textarea { min-height: 52px; resize: vertical; }
button { padding: 6px 10px; border: 1px solid var(--border); border-radius: var(--radius, 6px);
         background: var(--background); color: var(--foreground); font: inherit; cursor: pointer; }
button:hover { background: var(--surface-hover, var(--background)); }
button:disabled { opacity: .5; cursor: not-allowed; }
button.strong { font-weight: 600; }
.filters { display: flex; flex-wrap: wrap; gap: 10px; align-items: center; }
.filters select { width: auto; min-width: 130px; }
.list { display: grid; gap: 8px; }
.item { border: 1px solid var(--border); border-radius: var(--radius, 6px); padding: 10px 12px; display: grid; gap: 6px; }
.item-head { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; justify-content: space-between; }
.item-title { font-weight: 600; }
.badge { font-size: var(--text-caption, 12px); padding: 1px 7px; border-radius: 999px;
         border: 1px solid var(--border); color: var(--muted-foreground); }
.meta { font-size: var(--text-caption, 12px); color: var(--muted-foreground); display: flex; flex-wrap: wrap; gap: 10px; }
.body-text { white-space: pre-wrap; }
.actions { display: flex; flex-wrap: wrap; gap: 6px; align-items: center; }
.actions select { width: auto; padding: 4px 6px; font-size: var(--text-caption, 12px); }
.status { color: var(--muted-foreground); font-size: var(--text-caption, 12px); min-height: 1.2em; }
.status.error { color: var(--status-failed, #c93936); }
.directory { display: flex; flex-wrap: wrap; gap: 6px 10px; align-items: center; }
[hidden] { display: none !important; }
`;

const el = (id) => document.getElementById(id);
const escapeHtml = (value) => String(value ?? "").replace(/[&<>"]/g, (c) =>
  ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]);
const shortId = (value) => value ? String(value).slice(0, 8) : "—";
const options = (values, selected) => values.map((value) =>
  `<option value="${escapeHtml(value)}"${value === selected ? " selected" : ""}>${escapeHtml(value)}</option>`).join("");
const memberOptions = (selected) =>
  `<option value="">Unassigned</option>` + members.map((member) =>
    `<option value="${escapeHtml(member.id)}"${member.id === selected ? " selected" : ""}>${escapeHtml(member.name)}</option>`).join("");
const memberName = (id) => (id ? (members.find((member) => member.id === id)?.name ?? shortId(id)) : "Unassigned");
const agentName = (id) => (id ? (agents.find((agent) => agent.id === id)?.name ?? shortId(id)) : "Default");

function setStatus(message, isError) {
  const node = el("status");
  node.textContent = message;
  node.className = isError ? "status error" : "status";
  resize();
}

function renderShell() {
  const root = el("root");
  root.innerHTML = `<style>${STYLES}</style>
    <div class="wrap">
      <div class="head">
        <h1>QA Suite</h1>
        <span id="who" class="muted">Loading…</span>
      </div>

      <div class="tabs" role="tablist">
        <button type="button" class="tab" data-tab="test_case" aria-selected="true">Test Cases</button>
        <button type="button" class="tab" data-tab="bug" aria-selected="false">Bugs</button>
      </div>

      <section id="panel-test_case" class="card">
        <div class="card-title">New test case</div>
        <form id="form-test_case">
          <div class="row">
            <div class="field"><label for="tc-title">Title</label>
              <input id="tc-title" required placeholder="Login redirects after timeout"></div>
            <div class="field"><label for="tc-status">Status</label>
              <select id="tc-status" required>${options(TEST_STATUSES, "draft")}</select></div>
            <div class="field"><label for="tc-owner">Owner</label>
              <select id="tc-owner">${memberOptions("")}</select></div>
            <div class="field"><label for="tc-issue">Issue ID</label>
              <input id="tc-issue" placeholder="Existing issue UUID (optional)"></div>
          </div>
          <div class="field" style="margin-top:10px"><label for="tc-steps">Steps</label>
            <textarea id="tc-steps" placeholder="1. Sign out&#10;2. Wait 15 minutes&#10;3. Sign in"></textarea></div>
          <div style="margin-top:10px"><button type="submit" class="strong">Add test case</button></div>
        </form>
        <div class="filters">
          <label for="filter-test_case-status">Status</label>
          <select id="filter-test_case-status"><option value="">All statuses</option>${options(TEST_STATUSES)}</select>
        </div>
        <div id="list-test_case" class="list"></div>
      </section>

      <section id="panel-bug" class="card" hidden>
        <div class="card-title">New bug</div>
        <form id="form-bug">
          <div class="row">
            <div class="field"><label for="bug-title">Title</label>
              <input id="bug-title" required placeholder="Session lost on refresh"></div>
            <div class="field"><label for="bug-severity">Severity</label>
              <select id="bug-severity" required>${options(BUG_SEVERITIES, "medium")}</select></div>
            <div class="field"><label for="bug-status">Status</label>
              <select id="bug-status" required>${options(BUG_STATUSES, "open")}</select></div>
            <div class="field"><label for="bug-assignee">Assignee</label>
              <select id="bug-assignee">${memberOptions("")}</select></div>
            <div class="field"><label for="bug-issue">Issue ID</label>
              <input id="bug-issue" placeholder="Existing issue UUID (optional)"></div>
          </div>
          <div class="field" style="margin-top:10px"><label for="bug-description">Description</label>
            <textarea id="bug-description" placeholder="What happened and how to reproduce it"></textarea></div>
          <div style="margin-top:10px"><button type="submit" class="strong">Add bug</button></div>
        </form>
        <div class="filters">
          <label for="filter-bug-severity">Severity</label>
          <select id="filter-bug-severity"><option value="">All severities</option>${options(BUG_SEVERITIES)}</select>
          <label for="filter-bug-status">Status</label>
          <select id="filter-bug-status"><option value="">All statuses</option>${options(BUG_STATUSES)}</select>
        </div>
        <div id="list-bug" class="list"></div>
      </section>

      <section class="card">
        <div class="card-title">Workspace directory</div>
        <div class="row">
          <div class="field"><label for="agent-select">Agent for new bug tasks</label>
            <select id="agent-select"></select></div>
        </div>
        <div class="meta">Agents</div>
        <div id="agents-view" class="directory"></div>
        <div class="meta">Members</div>
        <div id="members-view" class="directory"></div>
        <div class="meta">Recent tasks</div>
        <div id="tasks-view" class="list"></div>
      </section>

      <div id="status" class="status"></div>
    </div>`;
}

function fillMemberSelects() {
  el("tc-owner").innerHTML = memberOptions("");
  el("bug-assignee").innerHTML = memberOptions("");
}

function renderDirectory() {
  el("agent-select").innerHTML = agents.length
    ? agents.map((agent) => `<option value="${escapeHtml(agent.id)}">${escapeHtml(agent.name)}</option>`).join("")
    : `<option value="">No agents available</option>`;
  el("agents-view").innerHTML = agents.length
    ? agents.map((agent) => `<span class="badge">${escapeHtml(agent.name)}</span>`).join("")
    : `<span class="muted">None</span>`;
  el("members-view").innerHTML = members.length
    ? members.map((member) => `<span class="badge">${escapeHtml(member.name)}</span>`).join("")
    : `<span class="muted">None</span>`;
  el("tasks-view").innerHTML = tasks.length
    ? tasks.slice(0, 5).map((task) => `<div class="meta">
        <span>${escapeHtml(task.status)}</span>
        <span>issue ${escapeHtml(shortId(task.issue_id))}</span>
        <span>agent ${escapeHtml(agentName(task.agent_id))}</span>
      </div>`).join("")
    : `<span class="muted">No tasks yet.</span>`;
}

function renderList(items) {
  const container = el(`list-${activeTab}`);
  const label = activeTab === "test_case" ? "test cases" : "bugs";
  if (items.length === 0) {
    container.innerHTML = `<div class="muted">No ${label} yet.</div>`;
    resize();
    return;
  }

  container.innerHTML = items.map((item) => activeTab === "test_case" ? `
    <div class="item">
      <div class="item-head">
        <span class="item-title">${escapeHtml(item.title)}</span>
        <span class="badge">${escapeHtml(item.status)}</span>
      </div>
      <div class="meta">
        <span>Owner: ${escapeHtml(memberName(item.owner))}</span>
        <span>Issue: ${escapeHtml(shortId(item.issue_id))}</span>
        <span>Updated: ${escapeHtml(String(item.updated_at ?? "").slice(0, 10))}</span>
      </div>
      ${item.steps ? `<div class="body-text">${escapeHtml(item.steps)}</div>` : ""}
      <div class="actions">
        <select data-set-status="${escapeHtml(item.id)}" aria-label="Status for ${escapeHtml(item.title)}">
          ${options(TEST_STATUSES, item.status)}
        </select>
        <button type="button" data-delete="${escapeHtml(item.id)}">Delete</button>
      </div>
    </div>` : `
    <div class="item">
      <div class="item-head">
        <span class="item-title">${escapeHtml(item.title)}</span>
        <span>
          <span class="badge">${escapeHtml(item.severity)}</span>
          <span class="badge">${escapeHtml(item.status)}</span>
        </span>
      </div>
      <div class="meta">
        <span>Assignee: ${escapeHtml(memberName(item.assignee))}</span>
        <span>Issue: ${escapeHtml(shortId(item.issue_id))}</span>
        <span>Task: ${escapeHtml(shortId(item.task_id))}</span>
      </div>
      ${item.description ? `<div class="body-text">${escapeHtml(item.description)}</div>` : ""}
      <div class="actions">
        <button type="button" class="strong" data-create-task="${escapeHtml(item.id)}">Create task</button>
        <select data-set-status="${escapeHtml(item.id)}" aria-label="Status for ${escapeHtml(item.title)}">
          ${options(BUG_STATUSES, item.status)}
        </select>
        <button type="button" data-delete="${escapeHtml(item.id)}">Delete</button>
      </div>
    </div>`).join("");

  const byId = (id) => items.find((item) => item.id === id);
  for (const button of container.querySelectorAll("[data-delete]")) {
    button.addEventListener("click", () => run(async () => {
      await multica.data.delete(activeTab, button.dataset.delete);
      await loadList();
      setStatus("Record deleted.");
    }));
  }
  for (const select of container.querySelectorAll("[data-set-status]")) {
    select.addEventListener("change", () => run(async () => {
      await multica.data.update(activeTab, select.dataset.setStatus, { status: select.value });
      await loadList();
      setStatus("Status updated.");
    }));
  }
  for (const button of container.querySelectorAll("[data-create-task]")) {
    button.addEventListener("click", () => run(async () => {
      const bug = byId(button.dataset.createTask);
      // Create a task through the ordinary enqueue path using the bug's issue,
      // falling back to the issue this surface was mounted on if any.
      const issueId = bug?.issue_id || (context?.issue ? context.issue.id : "");
      const agentId = el("agent-select").value || (agents[0] ? agents[0].id : "");
      if (!issueId) throw new Error("Link this bug to an issue_id before creating a task.");
      if (!agentId) throw new Error("No agent is available in this workspace.");
      await multica.tasks.create({ issueId, agentId });
      tasks = await multica.tasks.list();
      renderDirectory();
      setStatus(`Task created on issue ${shortId(issueId)}.`);
    }));
  }
  resize();
}

async function run(action) {
  try {
    await action();
  } catch (error) {
    setStatus(error.message, true);
  }
}

async function loadList() {
  setStatus(`Loading ${activeTab === "test_case" ? "test cases" : "bugs"}…`);
  try {
    // Filters are exact matches on the declared indexed fields.
    const activeFilters = activeTab === "test_case"
      ? { status: filters.test_case_status }
      : { severity: filters.bug_severity, status: filters.bug_status };
    const result = await multica.data.list(activeTab, { filters: activeFilters });
    renderList(result?.items ?? []);
    setStatus("");
  } catch (error) {
    renderList([]);
    setStatus(error.message, true);
  }
}

function switchTab(tab) {
  activeTab = tab;
  for (const button of document.querySelectorAll(".tab")) {
    button.setAttribute("aria-selected", button.dataset.tab === tab ? "true" : "false");
  }
  el("panel-test_case").hidden = tab !== "test_case";
  el("panel-bug").hidden = tab !== "bug";
  void loadList();
}

function setupEvents() {
  for (const button of document.querySelectorAll(".tab")) {
    button.addEventListener("click", () => switchTab(button.dataset.tab));
  }
  el("filter-test_case-status").addEventListener("change", (event) => {
    filters.test_case_status = event.target.value;
    void loadList();
  });
  el("filter-bug-severity").addEventListener("change", (event) => {
    filters.bug_severity = event.target.value;
    void loadList();
  });
  el("filter-bug-status").addEventListener("change", (event) => {
    filters.bug_status = event.target.value;
    void loadList();
  });

  el("form-test_case").addEventListener("submit", (event) => {
    event.preventDefault();
    run(async () => {
      const payload = {
        title: el("tc-title").value.trim(),
        status: el("tc-status").value,
      };
      if (el("tc-owner").value) payload.owner = el("tc-owner").value;
      if (el("tc-issue").value.trim()) payload.issue_id = el("tc-issue").value.trim();
      if (el("tc-steps").value.trim()) payload.steps = el("tc-steps").value.trim();
      await multica.data.create("test_case", payload);
      el("form-test_case").reset();
      await loadList();
      setStatus("Test case created.");
    });
  });

  el("form-bug").addEventListener("submit", (event) => {
    event.preventDefault();
    run(async () => {
      const payload = {
        title: el("bug-title").value.trim(),
        severity: el("bug-severity").value,
        status: el("bug-status").value,
      };
      if (el("bug-assignee").value) payload.assignee = el("bug-assignee").value;
      if (el("bug-issue").value.trim()) payload.issue_id = el("bug-issue").value.trim();
      if (el("bug-description").value.trim()) payload.description = el("bug-description").value.trim();
      await multica.data.create("bug", payload);
      el("form-bug").reset();
      await loadList();
      setStatus("Bug created.");
    });
  });
}

async function boot() {
  renderShell();
  setStatus("Loading workspace data…");
  try {
    const [ctx, agentList, memberList, taskList] = await Promise.all([
      multica.context.get(),
      multica.agents.list(),
      multica.members.list(),
      multica.tasks.list(),
    ]);
    context = ctx;
    agents = agentList;
    members = memberList;
    tasks = taskList;
    el("who").textContent = `${context.user.name} · ${context.workspace.name}` +
      (context.issue ? ` · ${context.issue.identifier}` : "");
    renderDirectory();
    fillMemberSelects();
    setupEvents();
    setStatus("");
    switchTab("test_case");
  } catch (error) {
    setStatus(`Could not load QA Suite: ${error.message}`, true);
  }
}

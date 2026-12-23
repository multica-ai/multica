import { writeFileSync } from "node:fs";
import { expect, test, type BrowserContext, type Page, type WebSocketRoute } from "@playwright/test";

// What one chat turn asks of `GET /api/chat/sessions/{id}/messages/page` in an
// open conversation (MUL-11985), on the production UI with synthetic
// HTTP/WebSocket boundaries: no backend, account or agent involved.
// CHAT_TURN_BASELINE=1 measures an older build without the assertions.
const baseline = process.env.CHAT_TURN_BASELINE === "1";
const TURNS = 60;
const TAIL_ROWS = 10;
const wsId = "11111111-1111-4111-8111-111111111111";
const userId = "22222222-2222-4222-8222-222222222222";
const agentId = "33333333-3333-4333-8333-333333333333";
const sessionId = "aaaa0000-4444-4444-8444-444444444444";
const liveTask = "bbbb0000-5555-4555-8555-000000000900";
const start = Date.parse("2026-01-05T12:00:00Z");
const at = new Date(start).toISOString();
const taskIdFor = (turn: number) => `bbbb0000-5555-4555-8555-${String(turn).padStart(12, "0")}`;

const agent = {
  id: agentId, workspace_id: wsId, runtime_id: "55555555-5555-4555-8555-555555555555",
  name: "Fixture Agent", description: "", instructions: "", avatar_url: null,
  runtime_mode: "local", runtime_config: {}, custom_args: [], visibility: "workspace",
  permission_mode: "public_to", invocation_targets: [{ target_type: "workspace", target_id: null }],
  status: "idle", max_concurrent_tasks: 1, model: "", owner_id: userId, skills: [],
  runtime_availability: "online", created_at: at, updated_at: at, archived_at: null, archived_by: null,
};

const PARAGRAPH =
  "The importer reads each row once, checks it against the **schema**, and writes the ones that pass. " +
  "Rows that fail go to `rejected.csv` with a reason, so a second run only has to look at those. ";

interface Message {
  id: string; chat_session_id: string; role: string; content: string; task_id: string | null;
  created_at: string; elapsed_ms?: number; quick_actions?: { label: string; prompt: string }[];
}

function buildMessages(): Message[] {
  return Array.from({ length: TURNS }, (_, turn) => {
    const time = new Date(start - (TURNS - turn) * 60_000).toISOString();
    const task = taskIdFor(turn);
    return [
      { id: `u-${turn}`, chat_session_id: sessionId, role: "user", content: `Question ${turn}`, task_id: task, created_at: time },
      { id: `a-${turn}`, chat_session_id: sessionId, role: "assistant",
        content: `Answer ${turn}. ${PARAGRAPH.repeat(4 + (turn % 5))}`, task_id: task, created_at: time, elapsed_ms: 42_000 },
    ];
  }).flat();
}

interface PageRead { limit: number; older: boolean; rows: number; bytes: number }

class Backend {
  messages = buildMessages();
  pending: unknown = {};
  /** Every read of the conversation's message pages, in order. */
  pageReads: PageRead[] = [];
  requests: string[] = [];
  unexpected: string[] = [];
  inFlight = 0;
  sockets: WebSocketRoute[] = [];

  send(type: string, payload: unknown) {
    for (const socket of this.sockets) {
      socket.send(JSON.stringify({ type, payload, actor_type: "system", actor_id: "" }));
    }
  }

  /** The newest `limit` rows, or the `limit` rows before the cursor, oldest first. */
  page(url: URL) {
    const limit = Number(url.searchParams.get("limit") ?? 50);
    const before = url.searchParams.get("before_id");
    const end = before ? this.messages.findIndex((m) => m.id === before) : this.messages.length;
    const from = Math.max(0, end - limit);
    const messages = this.messages.slice(from, end);
    const body = {
      messages, limit, has_more: from > 0,
      next_cursor: from > 0 ? { created_at: messages[0]!.created_at, id: messages[0]!.id } : null,
    };
    this.pageReads.push({
      limit, older: before !== null, rows: messages.length, bytes: Buffer.byteLength(JSON.stringify(body)),
    });
    return body;
  }

  respond(url: URL): unknown {
    const path = url.pathname;
    if (/^\/api\/tasks\/[^/]+\/messages$/.test(path)) return [];
    const chat = /^\/api\/chat\/sessions\/([^/]+)(.*)$/.exec(path);
    if (chat) {
      switch (chat[2]) {
        case "/messages/page": return this.page(url);
        case "/pending-task": return this.pending;
        case "/wakeups": return [];
        case "/draft-restores": return { restores: [] };
        case "/read": return {};
        case "": return this.sessions()[0];
        default: return undefined;
      }
    }
    switch (path) {
      case "/api/config": return { feature_flags: {}, allow_signup: true };
      case "/api/me": return {
        id: userId, name: "Fixture User", email: "fixture@example.test", avatar_url: null, language: "en",
        onboarded_at: at, onboarding_questionnaire: { source: "other" }, created_at: at, updated_at: at,
      };
      case "/api/workspaces": return [{
        id: wsId, name: "Perf", slug: "perf", description: null, context: null, settings: { github_enabled: false },
        repos: [], issue_prefix: "PERF", avatar_url: null, created_at: at, updated_at: at,
      }];
      case `/api/workspaces/${wsId}/members`: return [{
        id: "member-1", user_id: userId, workspace_id: wsId, role: "owner",
        name: "Fixture User", email: "fixture@example.test", avatar_url: null,
      }];
      case "/api/agents": return [agent];
      case "/api/chat/sessions": return this.sessions();
      case "/api/chat/pending-tasks": return { tasks: [] };
      case "/api/chat/pending-tasks/has-any": return { has_pending: false };
      case "/api/chat/my-wakeups": return [];
      case "/api/projects": return { projects: [], total: 0 };
      case "/api/issues": return { issues: [], total: 0 };
      case "/api/issue-statuses": return { statuses: [] };
      case "/api/issue-workflows": return { workflows: [] };
      case "/api/issue-view-preferences": return {
        scope_type: "workspace", scope_id: null, ordered_view_ids: [], hidden_view_ids: [], default_view_id: null,
      };
      case "/api/properties": return { properties: [], total: 0 };
      case "/api/quick-actions": return { quick_actions: [] };
      case "/api/client-usage": return {};
      case "/api/search-index/manifest": return { cursor: "0", issue_count: 0, comment_count: 0, project_count: 0, text_bytes: 0 };
      case "/api/search-index/snapshot": return { issues: [], comments: [], projects: [], next_after_number: 0, done: true };
      case "/api/search-index/changes": return {
        issues: [], comments: [], projects: [], deleted: { issues: [], comments: [], projects: [] }, cursor: "0", has_more: false,
      };
      case "/api/runtimes": case "/api/squads": case "/api/agent-task-snapshot": case "/api/invitations":
      case "/api/inbox": case "/api/inbox/unread-summary": case "/api/pins": case "/api/assignee-frequency":
      case "/api/skills": case "/api/autopilots": case "/api/issue-views": case "/api/issue-wakeup-summaries":
      case "/api/agent-run-counts": case "/api/agent-activity-30d": case "/api/chat/pinned-agents":
      case "/api/inbox/snoozed": case "/api/runtimes/rate-limits":
        return [];
      default: return undefined;
    }
  }

  sessions() {
    return [{
      id: sessionId, workspace_id: wsId, agent_id: agentId, creator_id: userId, title: "Importer",
      status: "active", pinned: false, has_unread: false, unread_count: 0,
      last_message: null, created_at: at, updated_at: at,
    }];
  }

  async install(context: BrowserContext, origin: string) {
    await context.addCookies([
      { name: "multica_logged_in", value: "1", url: origin },
      { name: "last_workspace_slug", value: "perf", url: origin },
    ]);
    await context.routeWebSocket((url) => url.pathname === "/ws", (socket) => {
      this.sockets.push(socket);
      socket.onMessage(() => {});
    });
    await context.route("**/*", async (route) => {
      const url = new URL(route.request().url());
      if (url.origin !== origin) return route.abort();
      if (!url.pathname.startsWith("/api/")) return route.continue();
      const method = route.request().method();
      this.requests.push(`${method} ${url.pathname}`);
      this.inFlight++;
      await new Promise((done) => setTimeout(done, 60));
      this.inFlight--;
      const body = this.respond(url);
      if (body === undefined) this.unexpected.push(`${method} ${url.pathname}`);
      await route.fulfill({
        status: body === undefined ? 404 : 200, contentType: "application/json", body: JSON.stringify(body ?? {}),
      }).catch(() => {});
    });
  }

  /**
   * One turn as the server reports it to a client that did not send it: the
   * prompt, the task being queued, claimed and started, the reply, the task
   * ending, then the reply's quick actions.
   */
  async playTurn(reply: string, action: string) {
    const task = { task_id: liveTask, agent_id: agentId, issue_id: "", chat_session_id: sessionId };
    const prompt: Message = {
      id: "u-live", chat_session_id: sessionId, role: "user", content: "One more thing",
      task_id: liveTask, created_at: new Date(start + 1000).toISOString(),
    };
    const answer: Message = {
      id: "a-live", chat_session_id: sessionId, role: "assistant", content: `${reply} ${PARAGRAPH.repeat(4)}`,
      task_id: liveTask, created_at: new Date(start + 9000).toISOString(), elapsed_ms: 8000,
    };
    const pause = (ms: number) => new Promise((done) => setTimeout(done, ms));

    this.messages.push(prompt);
    this.pending = { task_id: liveTask, status: "queued", created_at: prompt.created_at, supports_queue: true };
    this.send("chat:message", {
      chat_session_id: sessionId, message_id: prompt.id, role: "user", content: prompt.content,
      task_id: liveTask, created_at: prompt.created_at,
    });
    this.send("task:queued", { ...task, status: "queued" });
    await pause(150);
    this.pending = { task_id: liveTask, status: "running", created_at: prompt.created_at, supports_queue: true };
    this.send("task:dispatch", { ...task, runtime_id: agent.runtime_id });
    await pause(150);
    this.send("task:running", { ...task, status: "running" });
    await pause(1500);

    this.messages.push(answer);
    this.pending = {};
    this.send("chat:done", {
      chat_session_id: sessionId, task_id: liveTask, message_id: answer.id, content: answer.content,
      elapsed_ms: answer.elapsed_ms, created_at: answer.created_at, message_kind: "message", quick_actions_pending: true,
    });
    this.send("task:completed", { ...task, status: "completed" });
    await pause(1000);

    answer.quick_actions = [{ label: action, prompt: action }];
    this.send("chat:quick_actions", {
      chat_session_id: sessionId, task_id: liveTask, message_id: answer.id, quick_actions: answer.quick_actions,
    });
  }
}

const reports: unknown[] = [];
function report(entry: Record<string, unknown>) {
  reports.push({ baseline, ...entry });
  console.log(JSON.stringify(entry));
  if (process.env.PERF_REPORT_PATH) writeFileSync(process.env.PERF_REPORT_PATH, JSON.stringify(reports, null, 2));
}

test.use({ viewport: { width: 1280, height: 800 }, locale: "en-US", serviceWorkers: "block" });

async function open(context: BrowserContext, page: Page, baseURL: string | undefined) {
  const origin = new URL(baseURL ?? "http://localhost:3000").origin;
  const backend = new Backend();
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await backend.install(context, origin);
  await page.goto(`${origin}/perf/chat?session=${sessionId}`, { waitUntil: "domcontentloaded" });
  await expect(page.getByText(`Answer ${TURNS - 1}.`)).toBeVisible();
  await settle(backend);
  return { backend, errors };
}

/** Waits until no request has started for `quietMs`. */
async function settle(backend: Backend, quietMs = 1200) {
  let seen = -1;
  while (seen !== backend.requests.length || backend.inFlight > 0) {
    seen = backend.requests.length;
    await new Promise((done) => setTimeout(done, quietMs));
  }
}

async function measureTurn(page: Page, backend: Backend, surface: string, pagesLoaded: number) {
  const before = backend.pageReads.length;
  await backend.playTurn("Reply to the live turn.", "Run the importer again");
  // A reader who scrolled back is not following the live end: go there.
  await page.locator("[data-tab-scroll-root]").filter({ hasText: "Answer" }).hover();
  await expect.poll(async () => {
    await page.mouse.wheel(0, 20_000);
    return page.getByRole("button", { name: "Run the importer again" }).isVisible();
  }, { timeout: 30_000 }).toBe(true);
  await expect(page.getByText("One more thing")).toBeVisible();
  await expect(page.getByText("Reply to the live turn.")).toBeVisible();
  await settle(backend);
  const reads = backend.pageReads.slice(before);
  const sum = (pick: (read: PageRead) => number) => reads.reduce((total, read) => total + pick(read), 0);
  report({
    surface,
    pages_loaded: pagesLoaded,
    page_requests_for_the_turn: reads.length,
    rows: sum((r) => r.rows),
    bytes: sum((r) => r.bytes),
    reads,
  });
  return reads;
}

test("a turn in an open conversation reads only its newest rows", async ({ context, page, baseURL }) => {
  const { backend, errors } = await open(context, page, baseURL);
  const reads = await measureTurn(page, backend, "newest page", 1);

  expect(errors).toEqual([]);
  expect(backend.unexpected).toEqual([]);
  if (baseline) return;
  expect(reads.filter((r) => r.older || r.limit !== TAIL_ROWS)).toEqual([]);
});

test("a turn does not reread the older pages a reader scrolled back to", async ({ context, page, baseURL }) => {
  const { backend, errors } = await open(context, page, baseURL);
  const list = page.locator("[data-tab-scroll-root]").filter({ hasText: `Answer ${TURNS - 1}.` });
  // Scroll back, as a reader would, until the page before the newest one is loaded.
  await list.hover();
  await expect.poll(async () => {
    await page.mouse.wheel(0, -4000);
    return backend.pageReads.filter((r) => r.older).length;
  }, { timeout: 30_000 }).toBeGreaterThan(0);
  await settle(backend);
  const pagesLoaded = 1 + backend.pageReads.filter((r) => r.older).length;

  const reads = await measureTurn(page, backend, "after scrolling back", pagesLoaded);

  // Scrolling back still reaches the start of the conversation.
  await list.hover();
  await expect.poll(async () => {
    await page.mouse.wheel(0, -4000);
    return page.getByText("Question 0", { exact: true }).isVisible();
  }, { timeout: 30_000 }).toBe(true);
  expect(errors).toEqual([]);
  expect(backend.unexpected).toEqual([]);
  if (baseline) return;
  expect(reads.filter((r) => r.older || r.limit !== TAIL_ROWS)).toEqual([]);
});

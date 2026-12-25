import { writeFileSync } from "node:fs";
import { expect, test, type BrowserContext, type Page, type WebSocketRoute } from "@playwright/test";

// Switching between the chats at the top of the list, on the production UI with
// synthetic HTTP/WebSocket boundaries: no backend, account or agent involved.
// CHAT_SWITCH_BASELINE=1 measures an older build without the assertions.
const baseline = process.env.CHAT_SWITCH_BASELINE === "1";
const latencyMs = Number(process.env.PERF_API_LATENCY_MS ?? 80);
const CHATS = 14;
const LONG_CHAT = 3;
const wsId = "11111111-1111-4111-8111-111111111111";
const userId = "22222222-2222-4222-8222-222222222222";
const agentId = "33333333-3333-4333-8333-333333333333";
const start = Date.parse("2026-01-05T12:00:00Z");
const at = new Date(start).toISOString();

const pad = (n: number) => String(n).padStart(4, "0");
const chatId = (n: number) => `aaaa${pad(n)}-4444-4444-8444-444444444444`;
const taskIdFor = (chat: number, turn: number) => `bbbb${pad(chat)}-5555-4555-8555-${String(turn).padStart(12, "0")}`;
const endMarker = (chat: number) => `End of chat ${pad(chat)}`;
const title = (chat: number) => `Conversation ${pad(chat)}`;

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

/** A reply with the shapes that cost something to mount: headings, lists, code, a table. */
function longReply(turn: number): string {
  return [
    `## Step ${turn}`,
    PARAGRAPH.repeat(3),
    "- keep the batch size at 500\n- retry a failed batch once\n- log the row number, not the row",
    "```ts\n" +
      Array.from({ length: 24 }, (_, i) => `export function step${i}(rows: Row[]): Row[] { return rows.filter((r) => r.id > ${i}); }`).join("\n") +
      "\n```",
    "| Batch | Rows | Rejected |\n| --- | --- | --- |\n" +
      Array.from({ length: 8 }, (_, i) => `| ${i + 1} | 500 | ${i % 3} |`).join("\n"),
    PARAGRAPH.repeat(2),
  ].join("\n\n");
}

interface Message {
  id: string; chat_session_id: string; role: string; content: string;
  task_id: string | null; created_at: string; elapsed_ms?: number;
}

function buildMessages(chat: number): Message[] {
  const turns = 25;
  return Array.from({ length: turns }, (_, turn) => {
    const time = new Date(start - (turns - turn) * 60_000 - chat * 3_600_000).toISOString();
    const last = turn === turns - 1;
    const body = chat === LONG_CHAT ? longReply(turn) : PARAGRAPH.repeat(1 + (turn % 3));
    const task = taskIdFor(chat, turn);
    return [
      { id: `u-${chat}-${turn}`, chat_session_id: chatId(chat), role: "user",
        content: `Question ${turn} in ${title(chat)}`, task_id: task, created_at: time },
      { id: `a-${chat}-${turn}`, chat_session_id: chatId(chat), role: "assistant",
        content: last ? `${body}\n\n${endMarker(chat)}` : body, task_id: task, created_at: time, elapsed_ms: 42_000 },
    ];
  }).flat();
}

function buildTimeline(chat: number, turn: number, content: string) {
  const task_id = taskIdFor(chat, turn);
  const steps = Array.from({ length: 10 }, (_, i) => [
    { task_id, issue_id: "", seq: i * 2, type: "tool_use", tool: "Read", input: { file_path: `src/import/step-${i}.ts` } },
    { task_id, issue_id: "", seq: i * 2 + 1, type: "tool_result", tool: "Read", output: PARAGRAPH.repeat(2) },
  ]).flat();
  return [...steps, { task_id, issue_id: "", seq: 20, type: "text", content }];
}

class Backend {
  messages = new Map(Array.from({ length: CHATS }, (_, i) => [chatId(i), buildMessages(i)]));
  pending = new Map<string, unknown>();
  timelines = new Map<string, unknown[]>();
  requests: string[] = [];
  writes: string[] = [];
  unexpected: string[] = [];
  inFlight = 0;
  peakInFlight = 0;
  sockets: WebSocketRoute[] = [];
  /** A chat whose latest activity moved it to the top of the list. */
  newest: number | null = null;

  sessions() {
    return Array.from({ length: CHATS }, (_, i) => {
      const id = chatId(i);
      return {
        id, workspace_id: wsId, agent_id: agentId, creator_id: userId, title: title(i),
        status: "active", pinned: false, has_unread: i === 6, unread_count: i === 6 ? 1 : 0,
        last_message: null, created_at: at, updated_at: new Date(start - (i === this.newest ? -1 : i) * 3_600_000).toISOString(),
      };
    });
  }

  /** Drops the page's socket and waits until it is connected again. */
  async reconnect() {
    const before = this.sockets.length;
    await this.sockets.at(-1)!.close({ code: 1012 });
    await expect.poll(() => this.sockets.length, { timeout: 15_000 }).toBeGreaterThan(before);
  }

  send(type: string, payload: unknown) {
    for (const socket of this.sockets) {
      socket.send(JSON.stringify({ type, payload, actor_type: "system", actor_id: "" }));
    }
  }

  /** The chat requests among everything the page asked for. */
  chatRequests() {
    return this.requests.filter((r) => /\/api\/(chat\/sessions\/|tasks\/)/.test(r));
  }

  respond(url: URL): unknown {
    const path = url.pathname;
    const task = /^\/api\/tasks\/([^/]+)\/messages$/.exec(path);
    if (task) {
      const id = task[1]!;
      const known = this.timelines.get(id);
      if (known) return known;
      const chat = Number(id.slice(4, 8));
      const turn = Number(id.slice(-12));
      const reply = this.messages.get(chatId(chat))?.find((m) => m.role === "assistant" && m.task_id === id);
      return buildTimeline(chat, turn, reply?.content ?? "");
    }
    const chat = /^\/api\/chat\/sessions\/([^/]+)(.*)$/.exec(path);
    if (chat) {
      const id = chat[1]!;
      switch (chat[2]) {
        case "/messages/page": return { messages: this.messages.get(id) ?? [], limit: 50, has_more: false, next_cursor: null };
        case "/pending-task": return this.pending.get(id) ?? {};
        case "/wakeups": return [];
        case "/draft-restores": return { restores: [] };
        case "/read": return {};
        case "": return this.sessions().find((s) => s.id === id);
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
      if (method !== "GET") this.writes.push(`${method} ${url.pathname}`);
      const isChat = /\/api\/(chat\/sessions\/|tasks\/)/.test(url.pathname);
      if (isChat) this.peakInFlight = Math.max(this.peakInFlight, ++this.inFlight);
      await new Promise((done) => setTimeout(done, latencyMs));
      if (isChat) this.inFlight--;
      const body = this.respond(url);
      if (body === undefined) this.unexpected.push(`${method} ${url.pathname}`);
      await route.fulfill({
        status: body === undefined ? 404 : 200, contentType: "application/json", body: JSON.stringify(body ?? {}),
      }).catch(() => {});
    });
  }
}

interface SwitchSample {
  chat: number;
  painted_ms: number;
  skeleton_frames: number;
  /** How far the newest message moved on screen after it was first painted. */
  shift_px: number;
  /** Distance from the bottom once everything settled. */
  end_offset_px: number;
  longest_task_ms: number;
}

/** Activates `chat`'s row and watches every frame until the conversation holds still. */
async function switchTo(page: Page, chat: number, marker: string, how: "click" | "keyboard", rowScope: string): Promise<SwitchSample> {
  const sample = await page.evaluate(
    ({ rowTitle, marker, how, rowScope }) =>
      new Promise<Omit<SwitchSample, "chat">>((resolve, reject) => {
        const label = [...document.querySelectorAll<HTMLElement>(`${rowScope} *`)]
          .filter((el) => el.childElementCount === 0 && el.textContent?.trim() === rowTitle)
          .at(-1);
        const row = label?.closest<HTMLElement>("[tabindex='0'], button, a, [role='button'], [role='link']");
        if (!row) return reject(new Error(`no row for ${rowTitle}`));
        let longest = 0;
        const tasks = new PerformanceObserver((list) => {
          for (const entry of list.getEntries()) longest = Math.max(longest, entry.duration);
        });
        tasks.observe({ entryTypes: ["longtask"] });
        const started = performance.now();
        let painted: number | null = null;
        let skeletons = 0;
        let firstBottom = 0;
        let shift = 0;
        const find = () => {
          for (const list of document.querySelectorAll<HTMLElement>("[data-tab-scroll-root]")) {
            if (getComputedStyle(list).visibility !== "visible") continue;
            const walker = document.createTreeWalker(list, NodeFilter.SHOW_TEXT);
            for (let node = walker.nextNode(); node; node = walker.nextNode()) {
              if (!node.textContent?.includes(marker)) continue;
              const range = document.createRange();
              range.selectNodeContents(node);
              const rect = range.getBoundingClientRect();
              const view = list.getBoundingClientRect();
              if (rect.height > 0 && rect.bottom <= view.bottom + 1 && rect.top >= view.top) return { list, bottom: rect.bottom };
            }
          }
          return null;
        };
        const hasSkeleton = () =>
          document.querySelector("[data-mc='chat-window'] [data-slot='skeleton'], main [data-slot='skeleton']") !== null;
        // Read what this frame paints. A new resize observer reports in the frame
        // it starts observing, after layout and after the list's own observers have
        // re-pinned it. Later is too late: the next commit may already be in the DOM.
        let seen: { hit: ReturnType<typeof find>; skeleton: boolean } = { hit: null, skeleton: false };
        const painter = new MessageChannel();
        painter.port1.onmessage = () => sample();
        const frame = () => {
          const probe = new ResizeObserver(() => {
            probe.disconnect();
            seen = { hit: find(), skeleton: hasSkeleton() };
            painter.port2.postMessage(null);
          });
          probe.observe(document.body);
        };
        const sample = () => {
          const now = performance.now();
          const { hit, skeleton } = seen;
          if (painted === null) {
            if (skeleton) skeletons++;
            if (hit) {
              painted = now - started;
              firstBottom = hit.bottom;
            }
          } else if (hit) {
            shift = Math.max(shift, Math.abs(hit.bottom - firstBottom));
          }
          if (painted !== null && now - started > painted + 700) {
            tasks.disconnect();
            const list = hit?.list;
            return resolve({
              painted_ms: Math.round(painted * 10) / 10,
              skeleton_frames: skeletons,
              shift_px: Math.round(shift * 10) / 10,
              end_offset_px: list ? Math.round(list.scrollHeight - list.scrollTop - list.clientHeight) : -1,
              longest_task_ms: Math.round(longest),
            });
          }
          if (now - started > 8000) return reject(new Error(`${rowTitle} never painted`));
          requestAnimationFrame(frame);
        };
        if (how === "keyboard") {
          row.focus();
          row.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
        } else {
          row.click();
        }
        requestAnimationFrame(frame);
      }),
    { rowTitle: title(chat), marker, how, rowScope },
  );
  return { chat, ...sample };
}

async function heapMb(page: Page): Promise<number> {
  const cdp = await page.context().newCDPSession(page);
  await cdp.send("HeapProfiler.collectGarbage");
  await cdp.send("HeapProfiler.collectGarbage");
  const { metrics } = await cdp.send("Performance.enable").then(() => cdp.send("Performance.getMetrics"));
  await cdp.detach();
  return Math.round((metrics.find((m) => m.name === "JSHeapUsedSize")!.value / 1048576) * 10) / 10;
}

const median = (values: number[]) => [...values].sort((a, b) => a - b)[Math.floor(values.length / 2)]!;

const reports: unknown[] = [];
function report(entry: Record<string, unknown>) {
  reports.push({ baseline, latency_ms: latencyMs, ...entry });
  console.log(JSON.stringify(entry));
  if (process.env.PERF_REPORT_PATH) writeFileSync(process.env.PERF_REPORT_PATH, JSON.stringify(reports, null, 2));
}

function summarize(surface: string, samples: SwitchSample[], extra: Record<string, unknown> = {}) {
  report({
    surface,
    painted_median_ms: median(samples.map((s) => s.painted_ms)),
    painted_max_ms: Math.max(...samples.map((s) => s.painted_ms)),
    long_chat_ms: samples.find((s) => s.chat === LONG_CHAT)?.painted_ms ?? null,
    with_skeleton: samples.filter((s) => s.skeleton_frames > 0).length,
    max_shift_px: Math.max(...samples.map((s) => s.shift_px)),
    switches: samples.length,
    ...extra,
    samples,
  });
}

// Every one of the top ten once, never the row next to the one that is open:
// neighbors were already warm before.
const ROUTE = [4, 8, 2, 6, 1, 9, 5, LONG_CHAT, 7, 0];

test.use({ viewport: { width: 1280, height: 800 }, locale: "en-US", serviceWorkers: "block" });

async function open(context: BrowserContext, page: Page, baseURL: string | undefined, path: string) {
  const origin = new URL(baseURL ?? "http://localhost:3000").origin;
  const backend = new Backend();
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await backend.install(context, origin);
  await page.goto(`${origin}${path}`, { waitUntil: "domcontentloaded" });
  return { backend, errors };
}

/** Waits until no chat request has started for `quietMs`. */
async function settle(backend: Backend, quietMs = 1200) {
  let seen = -1;
  while (seen !== backend.requests.length || backend.inFlight > 0) {
    seen = backend.requests.length;
    await new Promise((done) => setTimeout(done, quietMs));
  }
}

test("Chat page: the top ten chats open without a skeleton or a shift", async ({ context, page, baseURL }) => {
  const { backend, errors } = await open(context, page, baseURL, `/perf/chat?session=${chatId(0)}`);
  await expect(page.getByText(endMarker(0))).toBeVisible();
  await settle(backend);
  const loaded = backend.chatRequests().length;
  const heap = await heapMb(page);
  const samples: SwitchSample[] = [];
  for (const [i, chat] of ROUTE.entries()) {
    samples.push(await switchTo(page, chat, endMarker(chat), i % 2 ? "keyboard" : "click", "main"));
  }
  summarize("page", samples, {
    chat_requests_after_load: loaded,
    peak_in_flight: backend.peakInFlight,
    heap_mb_after_load: heap,
    heap_mb_after_switches: await heapMb(page),
  });
  expect(errors).toEqual([]);
  expect(backend.unexpected).toEqual([]);
  if (baseline) return;
  expect(samples.filter((s) => s.skeleton_frames > 0)).toEqual([]);
  expect(samples.filter((s) => s.shift_px > 1)).toEqual([]);
  expect(samples.filter((s) => s.end_offset_px > 2)).toEqual([]);
});

test("phone: chats open from the list without a skeleton", async ({ context, page, baseURL }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { backend, errors } = await open(context, page, baseURL, "/perf/chat");
  await expect(page.getByText(title(0), { exact: true })).toBeVisible();
  await settle(backend);
  const samples: SwitchSample[] = [];
  for (const chat of ROUTE) {
    samples.push(await switchTo(page, chat, endMarker(chat), "click", "main"));
    await page.getByRole("button", { name: "Chat", exact: true }).first().click();
    await expect(page.getByText(title(0), { exact: true })).toBeVisible();
    // Let the list's own navigation finish, as a person's next tap would.
    await page.waitForTimeout(400);
  }
  summarize("phone", samples);
  expect(errors).toEqual([]);
  if (baseline) return;
  expect(samples.filter((s) => s.skeleton_frames > 0)).toEqual([]);
  expect(samples.filter((s) => s.shift_px > 1)).toEqual([]);
});

test("floating window: chats open from its history without a skeleton", async ({ context, page, baseURL }) => {
  await context.addInitScript(({ id, agentId }) => {
    localStorage.setItem("multica:chat:floatingChatEnabled", "true");
    localStorage.setItem("multica:chat:isOpen", "true");
    localStorage.setItem("multica:chat:activeSessionId:perf", id);
    localStorage.setItem("multica:chat:selectedAgentId:perf", agentId);
  }, { id: chatId(0), agentId });
  const { backend, errors } = await open(context, page, baseURL, "/perf/agents");
  await expect(page.getByText(endMarker(0))).toBeVisible();
  await settle(backend);
  const samples: SwitchSample[] = [];
  const history = page.getByRole("group", { name: "Chat history" });
  let current = 0;
  for (const chat of ROUTE) {
    await page.locator("[data-mc='chat-window']").getByRole("button", { name: title(current) }).first().click();
    await expect(history.getByText(title(chat), { exact: true })).toBeVisible();
    samples.push(await switchTo(page, chat, endMarker(chat), "click", "[role='group'][aria-label='Chat history']"));
    await expect(history).toHaveCount(0);
    current = chat;
  }
  summarize("floating", samples);
  expect(errors).toEqual([]);
  if (baseline) return;
  expect(samples.filter((s) => s.skeleton_frames > 0)).toEqual([]);
  expect(samples.filter((s) => s.shift_px > 1)).toEqual([]);
});

test("unopened chats are not refetched until they are opened", async ({ context, page, baseURL }) => {
  const { backend, errors } = await open(context, page, baseURL, `/perf/chat?session=${chatId(0)}`);
  await expect(page.getByText(endMarker(0))).toBeVisible();
  await settle(backend);
  const messageReads = (chat: number) =>
    backend.requests.filter((r) => r.endsWith(`/${chatId(chat)}/messages/page`)).length;

  // A reconnect refreshes the open chat and nothing else.
  let before = backend.chatRequests().length;
  await backend.reconnect();
  await expect.poll(() => messageReads(0)).toBe(2);
  await settle(backend);
  const afterReconnect = backend.chatRequests().slice(before);
  expect(afterReconnect.filter((r) => r.includes("/chat/sessions/") && !r.includes(chatId(0)))).toEqual([]);

  // Chat 5 went stale: it opens on what it had, then reads once.
  const reads = messageReads(5);
  const stale = await switchTo(page, 5, endMarker(5), "click", "main");
  expect(messageReads(5)).toBe(reads + 1);
  await switchTo(page, 0, endMarker(0), "click", "main");
  await settle(backend);

  // A whole turn runs in chat 7 while chat 0 is open, moves it up the list, and
  // one of its frames arrives late.
  const chat = 7;
  const id = chatId(chat);
  const task = taskIdFor(chat, 900);
  const marker = "Reply that arrived while another chat was open";
  const user = { id: "u-live", chat_session_id: id, role: "user", content: "One more thing", task_id: task, created_at: new Date(start + 1000).toISOString() };
  const reply = { id: "a-live", chat_session_id: id, role: "assistant", content: marker, task_id: task, created_at: new Date(start + 9000).toISOString(), elapsed_ms: 8000 };
  backend.messages.get(id)!.push(user, reply);
  backend.timelines.set(task, [{ task_id: task, issue_id: "", seq: 0, type: "text", content: marker }]);
  backend.newest = chat;
  before = backend.chatRequests().length;
  backend.send("chat:message", { chat_session_id: id, message_id: user.id, role: "user", content: user.content, task_id: task, created_at: user.created_at });
  backend.send("chat:done", { ...reply, message_id: reply.id });
  backend.send("task:completed", { task_id: task, chat_session_id: id });
  await settle(backend);
  backend.send("task:message", { task_id: task, issue_id: "", chat_session_id: id, seq: 0, type: "text", content: marker });
  await settle(backend, 400);
  const forTheTurn = backend.chatRequests().length - before;
  const done = await switchTo(page, chat, marker, "click", "main");

  report({ surface: "live", chat_requests_after_reconnect: afterReconnect.length, chat_requests_for_the_turn: forTheTurn, stale, done });
  expect(backend.writes.filter((w) => w.includes(chatId(6)))).toEqual([]);
  expect(errors).toEqual([]);
  if (baseline) return;
  expect(forTheTurn).toBe(0);
  // The late frame did not pass for the whole transcript.
  expect(backend.requests.filter((r) => r.endsWith(`/tasks/${task}/messages`))).toHaveLength(1);
  for (const sample of [stale, done]) expect(sample.skeleton_frames).toBe(0);
});

test("reading history stays under the wheel while a reply grows, including after a switch", async ({ context, page, baseURL }) => {
  const id = chatId(0);
  const task = taskIdFor(0, 93);
  const backend = new Backend();
  backend.messages.set(id, buildMessages(0).map((message) => ({ ...message, task_id: null })));
  backend.pending.set(id, { task_id: task, status: "running", created_at: at, queued_tasks: [] });
  const timeline: unknown[] = [{ task_id: task, seq: 0, type: "text", content: "Live report." }];
  backend.timelines.set(task, timeline);
  const origin = new URL(baseURL!).origin;
  await backend.install(context, origin);
  await page.goto(`${origin}/perf/chat?session=${id}`, { waitUntil: "domcontentloaded" });
  await expect(page.getByText("Live report.")).toBeVisible();
  await settle(backend, 300);

  const marker = page.locator('[data-turn-anchor="u-0-24"]');
  const position = () => marker.evaluate((el) => el.getBoundingClientRect().top);
  const list = page.locator("[data-tab-scroll-root]").filter({ has: marker });
  const box = (await list.boundingBox())!;
  await page.mouse.move(box.x + 32, box.y + box.height / 2);
  let expected = await position();
  for (const [i, delta] of [-48, -48, -48, -48, 48, 48].entries()) {
    await page.mouse.wheel(0, delta);
    const chunk = {
      task_id: task, chat_session_id: id, issue_id: "", type: "text", seq: i + 1,
      content: ` Batch ${i}. ${PARAGRAPH.repeat(2)}`,
    };
    timeline.push(chunk);
    backend.send("task:message", chunk);
    await expect(list).toContainText(`Batch ${i}.`);
    // Let the live row's resize and any resulting scroll correction commit.
    await page.evaluate(() => new Promise<void>((resolve) =>
      requestAnimationFrame(() => requestAnimationFrame(() => resolve()))));
    expected -= delta;
    expect(Math.abs(await position() - expected)).toBeLessThanOrEqual(1);
  }

  await switchTo(page, 1, endMarker(1), "click", "main");
  await page.getByText(title(0), { exact: true }).last().click();
  await expect(marker).toBeVisible();
  await settle(backend, 300);
  expect(Math.abs(await position() - expected)).toBeLessThanOrEqual(1);
  await page.getByRole("button", { name: /new reply|replying|jump to latest/i }).last().click();
  await expect.poll(() => list.evaluate((el) => el.scrollHeight - el.clientHeight - el.scrollTop))
    .toBeLessThanOrEqual(1);
});

for (const distance of [144, 395, 900, 1240]) {
  test(`switching back to a long chat preserves the reading line ${distance}px from the end`, async ({ context, page, baseURL }) => {
    const { backend } = await open(context, page, baseURL, `/perf/chat?session=${chatId(LONG_CHAT)}`);
    const marker = page.getByText(endMarker(LONG_CHAT));
    await expect(marker).toBeVisible();
    await settle(backend, 500);

    const list = page.locator("[data-tab-scroll-root]").filter({ has: marker });
    // The scroll height includes estimates outside the rendered window. Check
    // the actual reply under the reader and the position within that reply.
    const read = () => list.evaluate((el) => {
      const view = el.getBoundingClientRect();
      const center = document.elementFromPoint(view.x + view.width / 2, view.y + view.height / 2);
      const row = center?.closest("[data-index]");
      if (!row || !el.contains(row)) throw new Error("No message at the reading line");
      return {
        index: row.getAttribute("data-index"),
        y: row.getBoundingClientRect().top - view.top,
        fromEnd: el.scrollHeight - el.scrollTop - el.clientHeight,
      };
    });

    const box = (await list.boundingBox())!;
    await page.mouse.move(box.x + 12, box.y + 100);
    await page.mouse.wheel(0, -distance);
    await settle(backend, 400);
    const before = await read();
    expect(Math.abs(before.fromEnd - distance)).toBeLessThanOrEqual(1);

    await switchTo(page, 1, endMarker(1), "click", "main");
    await page.getByText(title(LONG_CHAT), { exact: true }).last().click();
    await expect(marker).toBeVisible();
    await settle(backend, 850);
    const after = await read();
    expect(after.index).toBe(before.index);
    expect(Math.abs(after.y - before.y)).toBeLessThanOrEqual(1);
    expect(Math.abs(after.fromEnd - before.fromEnd)).toBeLessThanOrEqual(1);
  });
}

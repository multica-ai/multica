import { expect, test, type BrowserContext, type Page } from "@playwright/test";

// Opening a chat at its first unread reply, and stepping up through agent
// messages in Chat and issue comments. Real app and layout; the HTTP and
// WebSocket boundaries are synthetic, so no backend or agent is involved.
const wsId = "11111111-1111-4111-8111-111111111111";
const userId = "22222222-2222-4222-8222-222222222222";
const agentId = "33333333-3333-4333-8333-333333333333";
const issueId = "66666666-6666-4666-8666-666666666666";
const start = Date.parse("2026-01-05T12:00:00Z");
const at = new Date(start).toISOString();
const TURNS = 20;
const READ = 0;
const UNREAD = 1;
const PAGED = 2;
const SHORT = 3;

const uuid = (prefix: string, n: number) => `${prefix}-4444-4444-8444-${String(n).padStart(12, "0")}`;
const chatId = (n: number) => uuid("aaaaaaaa", n);
const chatTitle = (n: number) => `Conversation ${n}`;

const PARAGRAPH = "The importer reads each row once, checks it against the **schema**, and writes the ones that pass. ";
/** Varied heights, all far from the list's estimate, with late-measuring blocks. */
function body(turn: number) {
  return [
    `Reply ${turn} starts here.`,
    PARAGRAPH.repeat(2 + (turn % 4) * 5),
    "```ts\n" + Array.from({ length: 6 + (turn % 3) * 14 }, (_, i) => `export const step${i} = ${i};`).join("\n") + "\n```",
    PARAGRAPH.repeat(3),
  ].join("\n\n");
}

function chatMessages(chat: number) {
  const turns = chat === SHORT ? 1 : TURNS;
  return Array.from({ length: turns }, (_, turn) => {
    const created_at = new Date(start - (turns - turn) * 60_000).toISOString();
    const base = { chat_session_id: chatId(chat), task_id: uuid(`bbbbbbb${chat}`, turn), created_at };
    return [
      { ...base, id: `u-${chat}-${turn}`, role: "user", content: `Question ${turn}` },
      { ...base, id: `a-${chat}-${turn}`, role: "assistant", content: chat === SHORT ? "Short reply." : body(turn), elapsed_ms: 4000 },
    ];
  }).flat();
}

const commentId = (n: number) => uuid("cccccccc", n);
/** Roots alternate member / agent; root 5 has a member reply, then an agent reply. */
const timeline = [
  ...Array.from({ length: 24 }, (_, i) => ({ n: i, parent: null as number | null, agent: i % 2 === 1 })),
  { n: 50, parent: 5, agent: false },
  { n: 51, parent: 5, agent: true },
].map(({ n, parent, agent }) => ({
  type: "comment", id: commentId(n), comment_type: "comment",
  actor_type: agent ? "agent" : "member", actor_id: agent ? agentId : userId,
  parent_id: parent === null ? null : commentId(parent), content: body(n % 20),
  reactions: [], attachments: [],
  created_at: new Date(start + n * 60_000).toISOString(), updated_at: new Date(start + n * 60_000).toISOString(),
}));

const issue = {
  id: issueId, workspace_id: wsId, number: 1, identifier: "NAV-1", title: "Message navigation",
  description: "Fixture.", status: "todo", status_category: "todo", status_name: "Todo", priority: "none",
  assignee_type: null, assignee_id: null, creator_type: "member", creator_id: userId, parent_issue_id: null,
  project_id: null, position: 0, start_date: null, due_date: null, stage: null, metadata: {}, properties: {},
  labels: [], reactions: [], created_at: at, updated_at: at,
};

function respond(url: URL, unread: Map<number, number>): unknown {
  const path = url.pathname;
  const session = /^\/api\/chat\/sessions\/[^/]*?(\d+)(\/.*)?$/.exec(path);
  if (session) {
    const chat = Number(session[1]!.slice(-3));
    switch (session[2]) {
      case "/messages/page": {
        const all = chatMessages(chat);
        if (chat !== PAGED) return { messages: all, limit: 50, has_more: false, next_cursor: null };
        const before = url.searchParams.get("before_id");
        const end = before ? all.findIndex((m) => m.id === before) : all.length;
        const from = Math.max(0, end - 6);
        return {
          messages: all.slice(from, end), limit: 6, has_more: from > 0,
          next_cursor: from > 0 ? { created_at: all[from]!.created_at, id: all[from]!.id } : null,
        };
      }
      case "/pending-task": return {};
      case "/wakeups": return [];
      case "/draft-restores": return { restores: [] };
      case "/read": unread.set(chat, 0); return {};
      default: return undefined;
    }
  }
  if (path.startsWith("/api/tasks/")) return [];
  switch (path) {
    case "/api/config": return { feature_flags: {}, allow_signup: true };
    case "/api/me": return {
      id: userId, name: "Fixture User", email: "fixture@example.test", avatar_url: null, language: "en",
      onboarded_at: at, onboarding_questionnaire: { source: "other" }, created_at: at, updated_at: at,
    };
    case "/api/workspaces": return [{
      id: wsId, name: "Nav", slug: "nav", description: null, context: null, settings: { github_enabled: false },
      repos: [], issue_prefix: "NAV", avatar_url: null, created_at: at, updated_at: at,
    }];
    case `/api/workspaces/${wsId}/members`: return [{
      id: "member-1", user_id: userId, workspace_id: wsId, role: "owner",
      name: "Fixture User", email: "fixture@example.test", avatar_url: null,
    }];
    case "/api/agents": return [{
      id: agentId, workspace_id: wsId, runtime_id: "55555555-5555-4555-8555-555555555555",
      name: "Fixture Agent", description: "", instructions: "", avatar_url: null, runtime_mode: "local",
      runtime_config: {}, custom_args: [], visibility: "workspace", permission_mode: "public_to",
      invocation_targets: [{ target_type: "workspace", target_id: null }], status: "idle",
      max_concurrent_tasks: 1, model: "", owner_id: userId, skills: [], runtime_availability: "online",
      created_at: at, updated_at: at, archived_at: null, archived_by: null,
    }];
    case "/api/chat/sessions": return [READ, UNREAD, PAGED, SHORT].map((i) => ({
      id: chatId(i), workspace_id: wsId, agent_id: agentId, creator_id: userId, title: chatTitle(i),
      status: "active", pinned: false, has_unread: (unread.get(i) ?? 0) > 0, unread_count: unread.get(i) ?? 0,
      last_message: null, created_at: at, updated_at: new Date(start - i * 3_600_000).toISOString(),
    }));
    case "/api/issues/NAV-1": case `/api/issues/${issueId}`: return issue;
    case `/api/issues/${issueId}/timeline`: return timeline;
    case `/api/issues/${issueId}/labels`: return { labels: [] };
    case `/api/issues/${issueId}/children`: return { issues: [] };
    case `/api/issues/${issueId}/pull-requests`: return { pull_requests: [] };
    case `/api/issues/${issueId}/duplicates`: return { duplicate_of: null, duplicates: [] };
    case `/api/issues/${issueId}/collab-ticket`: return { enabled: false };
    case `/api/issues/${issueId}/environments`:
      return { environments: [], configs: [], pending_starts: [], failed_starts: [] };
    case "/api/chat/pending-tasks": return { tasks: [] };
    case "/api/chat/pending-tasks/has-any": return { has_pending: false };
    case "/api/projects": return { projects: [], total: 0 };
    case "/api/issues": return { issues: [], total: 0 };
    case "/api/issue-statuses": return { statuses: [] };
    case "/api/issue-workflows": return { workflows: [] };
    case "/api/properties": return { properties: [], total: 0 };
    case "/api/labels": return { labels: [], total: 0 };
    case "/api/quick-actions": return { quick_actions: [] };
    case "/api/issues/child-progress": return { progress: [] };
    case "/api/client-usage": return {};
    case "/api/search-index/manifest": return undefined;
    default: return path.startsWith("/api/issues/") || !path.includes("preferences") ? [] : undefined;
  }
}

test.use({ viewport: { width: 1280, height: 800 }, locale: "en-US", serviceWorkers: "block" });

async function open(context: BrowserContext, page: Page, baseURL: string | undefined, path: string) {
  const origin = new URL(baseURL ?? "http://localhost:3000").origin;
  const unread = new Map([[UNREAD, 3], [PAGED, 8], [SHORT, 1]]);
  await context.addCookies([
    { name: "multica_logged_in", value: "1", url: origin },
    { name: "last_workspace_slug", value: "nav", url: origin },
  ]);
  await context.routeWebSocket((url) => url.pathname === "/ws", (socket) => { socket.onMessage(() => {}); });
  await context.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== origin) return route.abort();
    if (!url.pathname.startsWith("/api/")) return route.continue();
    const response = respond(url, unread);
    await route.fulfill({
      status: response === undefined ? 404 : 200, contentType: "application/json", body: JSON.stringify(response ?? {}),
    }).catch(() => {});
  });
  await page.goto(`${origin}${path}`, { waitUntil: "domcontentloaded" });
}

const chatList = (page: Page) => page.locator("[data-tab-scroll-root]").filter({ has: page.locator("[data-chat-row]") });

/** Where an element's top sits below its scroller's top, once the scroller holds still. */
async function restingTop(page: Page, selector: string) {
  let last = Number.NaN;
  await expect.poll(async () => {
    const top = await page.evaluate((query) => {
      const el = document.querySelector(query);
      const scroller = el?.closest("[data-tab-scroll-root]");
      return el && scroller ? el.getBoundingClientRect().top - scroller.getBoundingClientRect().top : null;
    }, selector);
    const still = top !== null && Math.abs(top - last) < 0.5;
    last = top ?? Number.NaN;
    return still;
  }, { intervals: [300], timeout: 15_000 }).toBe(true);
  return last;
}

const distanceFromEnd = (page: Page) => chatList(page).evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight);
const chatRow = (chat: number, turn: number) => `[data-chat-row="task:${uuid(`bbbbbbb${chat}`, turn)}"]`;

for (const how of ["load", "switch"] as const) {
  test(`chat opens at the first unread reply on ${how}`, async ({ context, page, baseURL }) => {
    await open(context, page, baseURL, `/nav/chat?session=${chatId(how === "load" ? UNREAD : READ)}`);
    if (how === "switch") {
      await expect(chatList(page)).toBeVisible();
      await expect.poll(() => distanceFromEnd(page)).toBeLessThan(3);
      await page.getByText(chatTitle(UNREAD), { exact: true }).first().click();
    }
    await expect(page.locator(chatRow(UNREAD, TURNS - 3))).toBeVisible();
    expect(Math.abs(await restingTop(page, chatRow(UNREAD, TURNS - 3)))).toBeLessThan(2);
    // Outlast the hold: nothing may pull the reader to the end afterwards.
    await page.waitForTimeout(2500);
    expect(Math.abs(await restingTop(page, chatRow(UNREAD, TURNS - 3)))).toBeLessThan(2);
  });
}

test("chat loads older pages to reach the first unread reply", async ({ context, page, baseURL }) => {
  await open(context, page, baseURL, `/nav/chat?session=${chatId(PAGED)}`);
  await expect(page.locator(chatRow(PAGED, TURNS - 8))).toBeVisible();
  expect(Math.abs(await restingTop(page, chatRow(PAGED, TURNS - 8)))).toBeLessThan(2);
});

test("a chat without unread replies, or one that fits, rests at the end", async ({ context, page, baseURL }) => {
  await open(context, page, baseURL, `/nav/chat?session=${chatId(READ)}`);
  await expect(chatList(page)).toBeVisible();
  await expect.poll(() => distanceFromEnd(page)).toBeLessThan(3);
  await page.getByText(chatTitle(SHORT), { exact: true }).first().click();
  await expect(page.getByText("Short reply.")).toBeVisible();
  expect(await distanceFromEnd(page)).toBeLessThan(3);
  await expect(page.getByRole("button", { name: "Previous agent message" })).toHaveCount(0);
});

test("chat steps up through agent messages", async ({ context, page, baseURL }) => {
  await open(context, page, baseURL, `/nav/chat?session=${chatId(READ)}`);
  const button = page.getByRole("button", { name: "Previous agent message" });
  await expect(button).toBeVisible();
  // The last reply is taller than the screen, so the first step is its own top.
  for (let turn = TURNS - 1; turn >= TURNS - 4; turn--) {
    await button.click();
    await expect(page.locator(chatRow(READ, turn))).toBeVisible();
    expect(Math.abs(await restingTop(page, chatRow(READ, turn)))).toBeLessThan(2);
  }
  // Quick presses each count, even while the list is still moving.
  for (let i = 0; i < 3; i++) await button.click({ delay: 0 });
  await expect(page.locator(chatRow(READ, TURNS - 7))).toBeVisible();
  expect(Math.abs(await restingTop(page, chatRow(READ, TURNS - 7)))).toBeLessThan(2);
  for (let i = 0; i < TURNS && (await button.count()) > 0; i++) {
    await button.click({ timeout: 2000 }).catch(() => {});
    await page.waitForTimeout(700);
  }
  await expect(button).toHaveCount(0);
  expect(Math.abs(await restingTop(page, chatRow(READ, 0)))).toBeLessThan(2);
});

test("the floating chat opens at the first unread reply", async ({ context, page, baseURL }) => {
  await context.addInitScript((id) => {
    window.localStorage.setItem("multica:chat:isOpen", "true");
    window.localStorage.setItem("multica:chat:floatingChatEnabled", "true");
    window.localStorage.setItem("multica:chat:activeSessionId:nav", id);
  }, chatId(UNREAD));
  await open(context, page, baseURL, "/nav/agents");
  await expect(page.locator(chatRow(UNREAD, TURNS - 3))).toBeVisible();
  expect(Math.abs(await restingTop(page, chatRow(UNREAD, TURNS - 3)))).toBeLessThan(2);
  await expect(page.getByRole("button", { name: "Previous agent message" })).toBeVisible();
});

for (const width of [1280, 390]) {
  test(`issue comments step up through agent comments at ${width}px`, async ({ context, page, baseURL }) => {
    await page.setViewportSize({ width, height: 800 });
    await open(context, page, baseURL, "/nav/issues/NAV-1");
    await expect(page.locator(`[id="comment-${commentId(0)}"]`)).toBeVisible();
    const button = page.getByRole("button", { name: "Previous agent comment" });
    await expect(button).toHaveCount(0);
    const scroller = page.locator("[data-tab-scroll-root]").filter({ has: page.locator("[data-item-index]") });
    await expect.poll(() => scroller.evaluate((el) => {
      el.scrollTop = el.scrollHeight;
      return el.querySelector('[id$="000000000023"]') !== null;
    })).toBe(true);
    // Newest first; the agent reply inside thread 5 comes before its root.
    const order = [23, 21, 19, 17, 15, 13, 11, 9, 7, 51, 5, 3, 1];
    for (const n of order) {
      await button.click();
      const top = await restingTop(page, `[id="comment-${commentId(n)}"]`);
      expect(top, `comment ${n}`).toBeGreaterThan(0);
      expect(top, `comment ${n}`).toBeLessThan(n === 51 ? 90 : 20);
    }
    await expect(button).toHaveCount(0);
  });
}

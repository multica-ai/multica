import { expect, test, type Page } from "@playwright/test";

// Where the cursor lands after each way of switching to a chat. Real
// production UI, synthetic API/WS only, like chat-session-lists.spec.ts.
// Never send these fixtures to a real backend.
const wsId = "11111111-1111-4111-8111-111111111111";
const userId = "22222222-2222-4222-8222-222222222222";
const agentId = "33333333-3333-4333-8333-333333333333";
const runtimeId = "44444444-4444-4444-8444-444444444444";
const at = "2026-01-01T00:00:00Z";
const workspace = {
  id: wsId, name: "Focus", slug: "focus", description: null, context: null,
  settings: { github_enabled: false }, repos: [], issue_prefix: "FOC",
  avatar_url: null, created_at: at, updated_at: at,
};
const agent = {
  id: agentId, workspace_id: wsId, runtime_id: runtimeId, runtime_bound: true,
  name: "Helper", description: "", instructions: "", avatar_url: null,
  runtime_mode: "local", runtime_config: {}, custom_args: [], visibility: "workspace",
  permission_mode: "public_to", invocation_targets: [{ target_type: "workspace", target_id: null }],
  status: "idle", max_concurrent_tasks: 1, model: "", owner_id: userId, skills: [],
  created_at: at, updated_at: at, archived_at: null, archived_by: null,
};
const titles = ["Release plan", "Billing export", "Weekly report", "Onboarding notes"];
const sessions = titles.map((title, i) => ({
  id: `aaaa000${i}-4444-4444-8444-444444444444`,
  workspace_id: wsId, agent_id: agentId, creator_id: userId, title,
  status: "active", pinned: false, has_unread: i === 1, unread_count: i === 1 ? 1 : 0,
  last_message: null, created_at: at,
  updated_at: new Date(Date.parse(at) - i * 60_000).toISOString(),
}));
const idOf = (title: string) => sessions[titles.indexOf(title)]!.id;
// Topics of "Release plan". Pricing has a message; Launch checklist is empty,
// so picking it swaps the transcript for the topic's empty state.
const topics = ["Pricing", "Launch checklist"].map((title, i) => ({
  id: `cccc000${i}-5555-4555-8555-555555555555`,
  chat_session_id: idOf("Release plan"), number: i + 1, ref: `T${i + 1}`, title, status: "open",
  merged_into_id: null, open_question_count: 0, status_line: "",
  last_activity_at: at, created_at: at, updated_at: at,
  created_by_type: "member", created_by_id: userId, restarted_at: null,
}));
const topicIdOf = (title: string) => topics.find((topic) => topic.title === title)!.id;
const pricingMessage = {
  id: "dddd0000-6666-4666-8666-666666666666", chat_session_id: idOf("Release plan"),
  role: "user", content: "What do we charge?", task_id: null, topic_id: topicIdOf("Pricing"),
  created_at: at,
};

test.use({ viewport: { width: 1280, height: 800 }, locale: "en-US", serviceWorkers: "block" });

function responseFor(url: URL, method: string, withTopics: boolean): unknown {
  const path = url.pathname;
  switch (path) {
    case "/api/config": return { feature_flags: withTopics ? { chat_topics: true } : {}, allow_signup: true };
    case "/api/me": return {
      id: userId, name: "Focus User", email: "focus@example.test", avatar_url: null,
      language: "en", onboarded_at: at, onboarding_questionnaire: { source: "other" },
      created_at: at, updated_at: at,
    };
    case "/api/workspaces": return [workspace];
    case "/api/client-usage": return {};
    case "/api/chat/sessions": return method === "GET" ? sessions : undefined;
    case "/api/chat/pending-tasks": return { tasks: [] };
    case "/api/chat/pending-tasks/has-any": return { has_pending: false };
    case "/api/projects": return { projects: [], total: 0 };
    case "/api/issues": return { issues: [], total: 0 };
    case "/api/issue-statuses": return { statuses: [] };
    case "/api/properties": return { properties: [], total: 0 };
    case "/api/quick-actions": return { quick_actions: [] };
    case "/api/search-index/manifest": return {
      cursor: "0", issue_count: 0, comment_count: 0, project_count: 0, text_bytes: 0,
    };
    case "/api/search-index/snapshot": return {
      issues: [], comments: [], projects: [], next_after_number: 0, done: true,
    };
    case "/api/search-index/changes": return {
      issues: [], comments: [], projects: [], deleted: { issues: [], comments: [], projects: [] },
      cursor: "0", has_more: false,
    };
    case "/api/agents": return [agent];
    case "/api/inbox/snoozed": case "/api/chat/my-wakeups":
    case `/api/workspaces/${wsId}/members`:
    case "/api/runtimes": case "/api/squads":
    case "/api/agent-task-snapshot": case "/api/invitations": case "/api/inbox":
    case "/api/inbox/unread-summary": case "/api/pins": case "/api/assignee-frequency":
    case "/api/skills": case "/api/autopilots":
    case "/api/agent-run-counts": case "/api/agent-activity-30d":
      return [];
  }
  const match = /^\/api\/chat\/sessions\/([^/]+)(.*)$/.exec(path);
  if (!match) return undefined;
  const session = sessions.find((row) => row.id === match[1]);
  if (!session) return undefined;
  switch (match[2]) {
    case "/messages/page": {
      const topic = url.searchParams.get("topic_id");
      const shown = withTopics && session.id === pricingMessage.chat_session_id
        && (!topic || topic === pricingMessage.topic_id);
      return { messages: shown ? [pricingMessage] : [], limit: 50, has_more: false, next_cursor: null };
    }
    case "/messages": return [];
    case "/pending-task": case "/read": return {};
    case "/draft-restores": return { restores: [] };
    case "/wakeups": return [];
    case "": return session;
    case "/topics": return withTopics
      ? { topics: session.id === idOf("Release plan") ? topics : [] }
      : undefined;
    default: {
      const note = /^\/topics\/([^/]+)\/note$/.exec(match[2]!);
      if (!withTopics || !note) return undefined;
      return {
        topic_id: note[1], revision: 0, summary: "", status: "", decisions: [], open_questions: [],
        links: [], updated_at: null, updated_by_type: null, updated_by_id: null,
      };
    }
  }
}

async function setup(page: Page, baseURL: string, { windowOpen = false, withTopics = false } = {}) {
  const origin = new URL(baseURL).origin;
  const errors: string[] = [];
  const unexpected: string[] = [];
  let sessionLists = 0;
  sessionListAnswered.set(page, () => sessionLists);
  page.on("pageerror", (error) => errors.push(error.message));
  await page.context().addCookies([
    { name: "multica_logged_in", value: "1", url: origin },
    { name: "last_workspace_slug", value: "focus", url: origin },
  ]);
  await page.addInitScript((open) => {
    localStorage.setItem("multica:chat:floatingChatEnabled", "true");
    if (open) localStorage.setItem("multica:chat:isOpen", "true");
  }, windowOpen);
  await page.routeWebSocket(() => true, (ws) => { ws.onMessage(() => {}); });
  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== origin) {
      unexpected.push(url.origin + url.pathname);
      return route.abort();
    }
    if (!url.pathname.startsWith("/api/")) return route.continue();
    const body = responseFor(url, route.request().method(), withTopics);
    if (url.pathname === "/api/chat/sessions" && body !== undefined) sessionLists += 1;
    if (body === undefined) {
      // Other pages' data (the Inbox and sidebar sections these flows start
      // from) is not what this spec checks; only unanswered chat calls fail it.
      if (url.pathname.startsWith("/api/chat")) {
        unexpected.push(`${route.request().method()} ${url.pathname}${url.search}`);
      }
      return route.fulfill({ status: 404, contentType: "application/json", body: "{}" });
    }
    return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(body) });
  });
  return { errors, unexpected };
}

/** Where focus is: "composer" when it is in a chat compose box's editor. */
function focusTarget(page: Page) {
  return page.evaluate(() => {
    const el = document.activeElement;
    if (el instanceof HTMLElement && el.isContentEditable && el.closest('[data-mc="chat-input"]')) {
      return "composer";
    }
    return el ? `${el.tagName.toLowerCase()}${el.getAttribute("role") ? `[${el.getAttribute("role")}]` : ""}` : "none";
  });
}

async function settle(page: Page) {
  await page.evaluate(() => new Promise<void>((done) => requestAnimationFrame(() => requestAnimationFrame(() => done()))));
}

/** Focus lands one effect pass after the switch; give it a moment, then read it. */
async function expectComposerFocused(page: Page) {
  await expect.poll(() => focusTarget(page), { timeout: 3000 }).toBe("composer");
}

async function expectComposerNotFocused(page: Page) {
  await settle(page);
  await page.waitForTimeout(400);
  expect(await focusTarget(page)).not.toBe("composer");
}

async function typeAndRead(page: Page, text: string) {
  await page.keyboard.type(text);
  return page.evaluate(() => (document.activeElement as HTMLElement | null)?.innerText ?? "");
}

const sessionListAnswered = new WeakMap<Page, () => number>();

/** The shell is up and the chat list has been answered. */
async function ready(page: Page) {
  await expect(page.getByRole("link", { name: /^Chat\b/ }).first()).toBeVisible();
  await expect.poll(() => sessionListAnswered.get(page)?.() ?? 0).toBeGreaterThan(0);
  await settle(page);
}

async function openPalette(page: Page) {
  await page.locator("body").click({ position: { x: 640, y: 10 } });
  await page.keyboard.press("ControlOrMeta+k");
  await expect(page.getByRole("dialog")).toBeVisible();
}

const listRow = (page: Page, title: string) =>
  page.getByText(title, { exact: true }).first();
/** The row's own focusable element (the title is a span inside it). */
const rowButton = (page: Page, title: string) =>
  listRow(page, title).locator("xpath=ancestor::*[@tabindex='0'][1]");

test("Chat page: a click or Enter on a list row puts the cursor in the compose box", async ({ page, baseURL }) => {
  const state = await setup(page, baseURL!);
  await page.goto("/focus/chat");
  await ready(page);
  await listRow(page, "Release plan").click();
  await expect(page).toHaveURL(new RegExp(`session=${idOf("Release plan")}`));
  await expectComposerFocused(page);
  expect(await typeAndRead(page, "Next step?")).toContain("Next step?");

  await rowButton(page, "Billing export").press("Enter");
  await expect(page).toHaveURL(new RegExp(`session=${idOf("Billing export")}`));
  await expectComposerFocused(page);
  expect(state.errors).toEqual([]);
  expect(state.unexpected).toEqual([]);
});

test("Chat page: a page load, a reload and Back/Forward leave focus alone", async ({ page, baseURL }) => {
  const state = await setup(page, baseURL!);
  await page.goto(`/focus/chat?session=${idOf("Weekly report")}`);
  await ready(page);
  await expectComposerNotFocused(page);
  await page.reload();
  await ready(page);
  await expectComposerNotFocused(page);

  // An in-app pick that pushes a history entry (the palette), then traverse.
  await openPalette(page);
  await page.keyboard.type("release");
  await page.getByRole("group", { name: "Chats" }).getByRole("option").first().click();
  await expect(page).toHaveURL(new RegExp(`session=${idOf("Release plan")}`));
  await expectComposerFocused(page);
  await page.locator("body").click({ position: { x: 640, y: 10 } });
  await page.goBack();
  await expect(page).toHaveURL(new RegExp(`session=${idOf("Weekly report")}`));
  await expectComposerNotFocused(page);
  await page.goForward();
  await expect(page).toHaveURL(new RegExp(`session=${idOf("Release plan")}`));
  await expectComposerNotFocused(page);
  expect(state.errors).toEqual([]);
  expect(state.unexpected).toEqual([]);
});

test("Chat page: starting a new chat puts the cursor in the compose box", async ({ page, baseURL }) => {
  const state = await setup(page, baseURL!);
  await page.goto(`/focus/chat?session=${idOf("Weekly report")}`);
  await ready(page);
  await page.getByRole("button", { name: /new chat/i }).first().click();
  const pick = page.getByRole("menuitem", { name: /Helper/ });
  if (await pick.count()) await pick.first().click();
  await expectComposerFocused(page);
  expect(state.errors).toEqual([]);
  expect(state.unexpected).toEqual([]);
});

test("Command palette: a chat from search or from Recent puts the cursor in its compose box", async ({ page, baseURL }) => {
  const state = await setup(page, baseURL!);
  await page.goto("/focus/inbox");
  await ready(page);
  await openPalette(page);
  await page.keyboard.type("billing");
  await page.getByRole("group", { name: "Chats" }).getByRole("option").first().click();
  await expect(page).toHaveURL(new RegExp(`/focus/chat\\?session=${idOf("Billing export")}`));
  await expectComposerFocused(page);

  // Already on Chat: pick another one from Recent.
  await listRow(page, "Onboarding notes").click();
  await expectComposerFocused(page);
  await openPalette(page);
  await page.getByRole("dialog").getByRole("option", { name: /Billing export/ }).first().click();
  await expect(page).toHaveURL(new RegExp(`session=${idOf("Billing export")}`));
  await expectComposerFocused(page);
  expect(state.errors).toEqual([]);
  expect(state.unexpected).toEqual([]);
});

test("Sidebar Chat peek: a picked chat opens in Chat with the cursor in its compose box", async ({ page, baseURL }) => {
  const state = await setup(page, baseURL!);
  await page.goto("/focus/inbox");
  await ready(page);
  await page.locator("body").click({ position: { x: 640, y: 10 } });
  await page.keyboard.press("ControlOrMeta+b");
  const railChat = page.getByRole("link", { name: /^Chat\b/ }).first();
  await page.mouse.move(640, 400);
  await railChat.hover();
  const peek = page.locator('[data-slot="space-panel-peek"]');
  await expect(peek).toBeVisible();
  await peek.getByText("Weekly report", { exact: true }).click();
  await expect(page).toHaveURL(new RegExp(`/focus/chat\\?session=${idOf("Weekly report")}`));
  await expectComposerFocused(page);
  expect(state.errors).toEqual([]);
  expect(state.unexpected).toEqual([]);
});

test("Floating window: history, bottom-bar chips and new chat put the cursor in the compose box", async ({ page, baseURL }) => {
  const state = await setup(page, baseURL!, { windowOpen: true });
  await page.goto("/focus/inbox");
  await ready(page);
  // The window's own history dropdown.
  // The session picker in the window header (labelled by the open chat, or
  // "New chat" when none is open) opens the history dropdown.
  await page.locator('[data-slot="popover-trigger"]').filter({ hasText: /New chat/ }).first().click();
  const history = page.getByRole("group", { name: "Chat history" });
  await history.getByText("Release plan", { exact: true }).click();
  await expectComposerFocused(page);

  // A bottom-bar chip switching the open window to another chat.
  await page.locator("body").click({ position: { x: 5, y: 400 } });
  await page.getByRole("button", { name: /^Billing export, Unread/ }).click();
  await expectComposerFocused(page);
  expect(await typeAndRead(page, "On it")).toContain("On it");

  // The bottom bar's history.
  await page.locator("body").click({ position: { x: 5, y: 400 } });
  await page.getByRole("button", { name: "Chat history", exact: true }).click();
  await page.getByRole("button", { name: /Onboarding notes/ }).last().click();
  await expectComposerFocused(page);

  // Ask Multica: a new chat.
  await page.locator("body").click({ position: { x: 5, y: 400 } });
  await page.keyboard.press("ControlOrMeta+Shift+j");
  await expectComposerFocused(page);
  expect(state.errors).toEqual([]);
  expect(state.unexpected).toEqual([]);
});

test("Chat page: picking a topic in the rail puts the cursor in the compose box, a topic link doesn't", async ({ page, baseURL }) => {
  const state = await setup(page, baseURL!, { withTopics: true });
  // A link to a topic opens the rail on it and leaves focus alone.
  await page.goto(`/focus/chat?session=${idOf("Release plan")}&topic=${topicIdOf("Pricing")}`);
  await ready(page);
  const rail = page.getByRole("listbox", { name: "Topics in this chat" });
  await expect(rail.getByRole("option", { name: /Pricing/ })).toHaveAttribute("aria-selected", "true");
  await expectComposerNotFocused(page);

  // A click, onto a topic with no messages yet.
  await rail.getByRole("option", { name: /Launch checklist/ }).click();
  await expect(page).toHaveURL(new RegExp(`topic=${topicIdOf("Launch checklist")}`));
  await expectComposerFocused(page);
  expect(await typeAndRead(page, "Next step?")).toContain("Next step?");

  // The keyboard: arrows move through the list and stay in it, Enter picks.
  await rail.focus();
  await page.keyboard.press("Home");
  await expectComposerNotFocused(page);
  await page.keyboard.press("Enter");
  await expect(page).not.toHaveURL(/topic=/);
  await expect(page.getByText("What do we charge?")).toBeVisible();
  await expectComposerFocused(page);

  // A right click opens the topic's actions; focus belongs to the menu.
  await rail.getByRole("option", { name: /Pricing/ }).click({ button: "right" });
  await expect(page.getByRole("menuitem", { name: "Rename topic" })).toBeVisible();
  await expectComposerNotFocused(page);
  await expect(page.getByRole("menuitem", { name: "Rename topic" })).toBeVisible();
  expect(state.errors).toEqual([]);
  expect(state.unexpected).toEqual([]);
});

test.describe("touch screen", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

  test("a switch to a chat leaves focus alone, so no keyboard covers it", async ({ page, baseURL }) => {
    const state = await setup(page, baseURL!);
    await page.goto("/focus/chat");
    expect(await page.evaluate(() => matchMedia("(pointer: coarse)").matches)).toBe(true);
    await page.getByText("Release plan", { exact: true }).first().tap();
    await expect(page).toHaveURL(new RegExp(`session=${idOf("Release plan")}`));
    await expectComposerNotFocused(page);
    // Tapping the compose box is what brings the keyboard up.
    await page.locator('[data-mc="chat-input"] [contenteditable="true"]').tap();
    await expectComposerFocused(page);
    expect(state.errors).toEqual([]);
    expect(state.unexpected).toEqual([]);
  });
});

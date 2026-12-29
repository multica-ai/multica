import { expect, test, type Page } from "@playwright/test";

// Previous / Next chat (⌘[ / ⌘] on macOS, Ctrl+[ / Ctrl+] on Windows and
// Linux) on the Chat page, in the floating window and in the sidebar's Chat
// list. Real production UI, synthetic API/WS only, like
// chat-compose-focus.spec.ts. Never send these fixtures to a real backend.
const wsId = "11111111-1111-4111-8111-111111111111";
const userId = "22222222-2222-4222-8222-222222222222";
const agentId = "33333333-3333-4333-8333-333333333333";
const runtimeId = "44444444-4444-4444-8444-444444444444";
const at = "2026-01-01T00:00:00Z";
const workspace = {
  id: wsId, name: "Keys", slug: "keys", description: null, context: null,
  settings: { github_enabled: false }, repos: [], issue_prefix: "KEY",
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
// [title, pinned, archived, unread]. The list shows pinned first, then the
// most recent; the archived chat is the most recent but never listed. The
// unread chats have chips in the bottom bar, newest created first.
const rows: [string, boolean, boolean, boolean][] = [
  ["Pinned brief", true, false, false],
  ["Old archive", false, true, false],
  ["Release plan", false, false, true],
  ["Billing export", false, false, true],
  ["Weekly report", false, false, true],
  ["Onboarding notes", false, false, false],
];
const sessions = rows.map(([title, pinned, archived, unread], i) => ({
  id: `bbbb000${i}-4444-4444-8444-444444444444`,
  workspace_id: wsId, agent_id: agentId, creator_id: userId, title,
  status: archived ? "archived" : "active", pinned, has_unread: unread, unread_count: unread ? 1 : 0,
  last_message: null,
  created_at: new Date(Date.parse(at) - i * 3_600_000).toISOString(),
  updated_at: new Date(Date.parse(at) - i * 60_000).toISOString(),
}));
const idOf = (title: string) => sessions.find((s) => s.title === title)!.id;
// Topics of "Release plan", in the order the server lists them: the rail
// shows All messages, General, then the open ones; the closed one is apart.
const topics = [
  ["Pricing", "open"],
  ["Old idea", "closed"],
  ["Launch checklist", "open"],
].map(([title, status], i) => ({
  id: `cccc000${i}-5555-4555-8555-555555555555`,
  chat_session_id: idOf("Release plan"), number: i + 1, ref: `T${i + 1}`, title, status,
  merged_into_id: null, open_question_count: 0, status_line: "",
  last_activity_at: at, created_at: at, updated_at: at,
  created_by_type: "member", created_by_id: userId, restarted_at: null,
}));
const topicId = (title: string) => topics.find((t) => t.title === title)!.id;
const listOrder = ["Pinned brief", "Release plan", "Billing export", "Weekly report", "Onboarding notes"];

test.use({ viewport: { width: 1280, height: 800 }, locale: "en-US", serviceWorkers: "block" });

function responseFor(path: string, method: string, withTopics = false): unknown {
  switch (path) {
    case "/api/config": return { feature_flags: withTopics ? { chat_topics: true } : {}, allow_signup: true };
    case "/api/me": return {
      id: userId, name: "Keys User", email: "keys@example.test", avatar_url: null,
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
    case "/messages/page": return { messages: [], limit: 50, has_more: false, next_cursor: null };
    case "/messages": return [];
    case "/pending-task": case "/read": return {};
    case "/draft-restores": return { restores: [] };
    case "/wakeups": return [];
    case "": return session;
    case "/topics": return { topics: withTopics && session.title === "Release plan" ? topics : [] };
    default: {
      const note = /^\/topics\/([^/]+)\/note$/.exec(match[2]);
      if (withTopics && note) {
        return {
          topic_id: note[1], revision: 0, summary: "", status: "", decisions: [], open_questions: [],
          links: [], updated_at: null, updated_by_type: null, updated_by_id: null,
        };
      }
      return undefined;
    }
  }
}

const MAC_UA =
  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36";
const WINDOWS_UA =
  "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36";

type Platform = "macos" | "windows" | "linux";

async function setup(
  page: Page,
  baseURL: string,
  platform: Platform,
  { windowOpen = false, withTopics = false } = {},
) {
  const origin = new URL(baseURL).origin;
  const errors: string[] = [];
  const unexpected: string[] = [];
  let sessionLists = 0;
  sessionListAnswered.set(page, () => sessionLists);
  page.on("pageerror", (error) => errors.push(error.message));
  await page.context().addCookies([
    { name: "multica_logged_in", value: "1", url: origin },
    { name: "last_workspace_slug", value: "keys", url: origin },
  ]);
  // The app reads the OS from navigator to pick Command or Control.
  await page.addInitScript(({ open, nav }) => {
    localStorage.setItem("multica:chat:floatingChatEnabled", "true");
    if (open) localStorage.setItem("multica:chat:isOpen", "true");
    if (nav) {
      Object.defineProperty(Navigator.prototype, "platform", { get: () => nav });
      Object.defineProperty(Navigator.prototype, "userAgentData", { get: () => undefined });
    }
  }, { open: windowOpen, nav: platform === "macos" ? "MacIntel" : platform === "windows" ? "Win32" : null });
  await page.routeWebSocket(() => true, (ws) => { ws.onMessage(() => {}); });
  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== origin) {
      unexpected.push(url.origin + url.pathname);
      return route.abort();
    }
    if (!url.pathname.startsWith("/api/")) return route.continue();
    const body = responseFor(url.pathname, route.request().method(), withTopics);
    if (url.pathname === "/api/chat/sessions" && body !== undefined) sessionLists += 1;
    if (body === undefined) {
      if (url.pathname.startsWith("/api/chat")) {
        unexpected.push(`${route.request().method()} ${url.pathname}${url.search}`);
      }
      return route.fulfill({ status: 404, contentType: "application/json", body: "{}" });
    }
    return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(body) });
  });
  return { errors, unexpected };
}

const sessionListAnswered = new WeakMap<Page, () => number>();

async function ready(page: Page) {
  await expect(page.getByRole("link", { name: /^Chat\b/ }).first()).toBeVisible();
  await expect.poll(() => sessionListAnswered.get(page)?.() ?? 0).toBeGreaterThan(0);
  await page.evaluate(() => new Promise<void>((done) => requestAnimationFrame(() => requestAnimationFrame(() => done()))));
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

async function expectComposerFocused(page: Page) {
  await expect.poll(() => focusTarget(page), { timeout: 3000 }).toBe("composer");
}

const composerText = (page: Page) =>
  page.evaluate(() => (document.activeElement as HTMLElement | null)?.innerText ?? "");

const listRow = (page: Page, title: string) => page.getByText(title, { exact: true }).first();
const rowButton = (page: Page, title: string) =>
  listRow(page, title).locator("xpath=ancestor::*[@tabindex='0'][1]");

const sessionInUrl = (page: Page, title: string) => expect(page).toHaveURL(new RegExp(`session=${idOf(title)}`));

for (const platform of ["macos", "windows", "linux"] as const) {
  const mod = platform === "macos" ? "Meta" : "Control";
  const label = platform === "macos" ? "⌘" : "Ctrl+";

  test.describe(`${platform}: ${label}[ and ${label}]`, () => {
    if (platform === "macos") test.use({ userAgent: MAC_UA });
    if (platform === "windows") test.use({ userAgent: WINDOWS_UA });

    test("Chat page: steps through the list from the compose box, skips archived chats and stops at the ends", async ({ page, baseURL }) => {
      const state = await setup(page, baseURL!, platform);
      await page.goto("/keys/chat");
      await ready(page);
      await listRow(page, "Release plan").click();
      await sessionInUrl(page, "Release plan");
      await expectComposerFocused(page);

      await page.keyboard.press(`${mod}+BracketRight`);
      await sessionInUrl(page, "Billing export");
      await expectComposerFocused(page);
      await page.keyboard.type("Status?");
      expect(await composerText(page)).toContain("Status?");

      // Down to the bottom; the archived chat is never a stop.
      for (const title of listOrder.slice(3)) {
        await page.keyboard.press(`${mod}+BracketRight`);
        await sessionInUrl(page, title);
        await expectComposerFocused(page);
      }
      await page.keyboard.press(`${mod}+BracketRight`);
      await page.waitForTimeout(300);
      await sessionInUrl(page, "Onboarding notes");

      // Up to the top, past the chat with a draft, and no further.
      for (const title of [...listOrder].reverse().slice(1)) {
        await page.keyboard.press(`${mod}+BracketLeft`);
        await sessionInUrl(page, title);
        await expectComposerFocused(page);
      }
      await page.keyboard.press(`${mod}+BracketLeft`);
      await page.waitForTimeout(300);
      await sessionInUrl(page, "Pinned brief");
      await expect(page).toHaveURL(/\/keys\/chat\?/);
      expect(state.errors).toEqual([]);
      expect(state.unexpected).toEqual([]);
    });

    test("Chat page: caret and selection keys in the compose box still edit the text", async ({ page, baseURL }) => {
      const state = await setup(page, baseURL!, platform);
      await page.goto(`/keys/chat?session=${idOf("Billing export")}`);
      await ready(page);
      await listRow(page, "Billing export").click();
      await expectComposerFocused(page);
      await page.keyboard.type("one two three");
      // Line start, word moves and selections still edit. (The browser here
      // runs on Linux, so its own editing keys move the caret.)
      await page.keyboard.press("Home");
      await page.keyboard.type(">");
      await page.keyboard.press("End");
      await page.keyboard.press("Shift+Control+ArrowLeft");
      await page.keyboard.type("3");
      // The platform's caret and selection chords are not chat keys either.
      for (const chord of [
        `${mod}+ArrowLeft`, `${mod}+ArrowRight`, `${mod}+ArrowUp`, `${mod}+ArrowDown`,
        `${mod}+Shift+ArrowLeft`, `${mod}+Shift+ArrowRight`, "Alt+ArrowLeft", "Alt+ArrowRight",
        `${mod}+Shift+BracketLeft`, `${mod}+Shift+BracketRight`,
      ]) {
        await page.keyboard.press(chord);
      }
      await sessionInUrl(page, "Billing export");
      await expectComposerFocused(page);
      expect((await composerText(page)).trim()).toBe(">one two 3");
      expect(state.errors).toEqual([]);
      expect(state.unexpected).toEqual([]);
    });

    test("Floating window: steps through the bottom bar's chats and keeps the cursor in the compose box", async ({ page, baseURL }) => {
      const state = await setup(page, baseURL!, platform);
      await page.goto("/keys/inbox");
      await ready(page);
      const chip = (title: string) => page.getByRole("button", { name: new RegExp(`^${title}, Unread`) });
      await chip("Release plan").click();
      await expectComposerFocused(page);
      await expect(chip("Release plan")).toHaveAttribute("aria-pressed", "true");

      await page.keyboard.press(`${mod}+BracketRight`);
      await expect(chip("Billing export")).toHaveAttribute("aria-pressed", "true");
      await expectComposerFocused(page);
      await page.keyboard.press(`${mod}+BracketRight`);
      await expect(chip("Weekly report")).toHaveAttribute("aria-pressed", "true");
      await expectComposerFocused(page);
      // The last chip: no further, and the page stays where it is.
      await page.keyboard.press(`${mod}+BracketRight`);
      await page.waitForTimeout(300);
      await expect(chip("Weekly report")).toHaveAttribute("aria-pressed", "true");
      await page.keyboard.press(`${mod}+BracketLeft`);
      await page.keyboard.press(`${mod}+BracketLeft`);
      await expect(chip("Release plan")).toHaveAttribute("aria-pressed", "true");
      await expectComposerFocused(page);
      await expect(page).toHaveURL(/\/keys\/inbox$/);
      expect(state.errors).toEqual([]);
      expect(state.unexpected).toEqual([]);
    });

    test("Sidebar Chat list: a key pressed in the peek opens the next chat in Chat", async ({ page, baseURL }) => {
      const state = await setup(page, baseURL!, platform);
      await page.goto("/keys/inbox");
      await ready(page);
      await page.locator("body").click({ position: { x: 640, y: 10 } });
      await page.keyboard.press(`${mod}+b`);
      await page.mouse.move(640, 400);
      await page.getByRole("link", { name: /^Chat\b/ }).first().hover();
      const peek = page.locator('[data-slot="space-panel-peek"]');
      await expect(peek).toBeVisible();
      await rowButton(page, "Billing export").focus();
      // No chat is open yet, so Next starts at the top of the list.
      await page.keyboard.press(`${mod}+BracketRight`);
      await expect(page).toHaveURL(new RegExp(`/keys/chat\\?session=${idOf("Pinned brief")}`));
      await expectComposerFocused(page);
      // On the Chat page now, the page takes the next press.
      await page.keyboard.press(`${mod}+BracketRight`);
      await sessionInUrl(page, "Release plan");
      await expectComposerFocused(page);
      expect(state.errors).toEqual([]);
      expect(state.unexpected).toEqual([]);
    });

    // ⌥⌘[ / ⌥⌘] in a browser on macOS, which keeps ⇧⌘[ / ⇧⌘] for its tabs;
    // Ctrl+Shift+[ / Ctrl+Shift+] on Windows and Linux.
    const topicKey = (bracket: "BracketLeft" | "BracketRight") =>
      platform === "macos" ? `Meta+Alt+${bracket}` : `Control+Shift+${bracket}`;

    test("Chat page: steps through the open chat's topics, keeps the cursor in the compose box and stops at the ends", async ({ page, baseURL }) => {
      const state = await setup(page, baseURL!, platform, { withTopics: true });
      await page.goto(`/keys/chat?session=${idOf("Release plan")}`);
      await ready(page);
      await page.locator('[data-mc="chat-input"] [contenteditable="true"]').first().click();
      await expectComposerFocused(page);
      const topicInUrl = (title: string) => expect(page).toHaveURL(new RegExp(`topic=${title === "General" ? "general" : topicId(title)}`));

      // All messages has nothing above it.
      await page.keyboard.press(topicKey("BracketLeft"));
      await page.waitForTimeout(300);
      await expect(page).not.toHaveURL(/topic=/);

      await page.keyboard.press(topicKey("BracketRight"));
      await topicInUrl("General");
      await expectComposerFocused(page);
      await page.keyboard.type("For general");
      expect(await composerText(page)).toContain("For general");

      // The open topics in the server's order; the closed one is never a stop.
      for (const title of ["Pricing", "Launch checklist"]) {
        await page.keyboard.press(topicKey("BracketRight"));
        await topicInUrl(title);
        await expectComposerFocused(page);
      }
      await page.keyboard.press(topicKey("BracketRight"));
      await page.waitForTimeout(300);
      await topicInUrl("Launch checklist");

      for (const title of ["Pricing", "General"]) {
        await page.keyboard.press(topicKey("BracketLeft"));
        await topicInUrl(title);
        await expectComposerFocused(page);
      }
      await page.keyboard.press(topicKey("BracketLeft"));
      await expect(page).not.toHaveURL(/topic=/);
      await sessionInUrl(page, "Release plan");
      await expectComposerFocused(page);

      // Quick presses each count: three from All messages reach the last topic.
      for (let i = 0; i < 3; i++) await page.keyboard.press(topicKey("BracketRight"));
      await topicInUrl("Launch checklist");
      await expectComposerFocused(page);
      expect(state.errors).toEqual([]);
      expect(state.unexpected).toEqual([]);
    });

    test("Elsewhere the keys stay Go back and Go forward", async ({ page, baseURL }) => {
      const state = await setup(page, baseURL!, platform);
      await page.goto("/keys/inbox");
      await ready(page);
      await page.getByRole("link", { name: /^Chat\b/ }).first().click();
      await expect(page).toHaveURL(/\/keys\/chat$/);
      await page.goto("/keys/inbox");
      await ready(page);
      await page.locator("body").click({ position: { x: 640, y: 10 } });
      await page.keyboard.press(`${mod}+BracketLeft`);
      await expect(page).toHaveURL(/\/keys\/chat$/);
      expect(state.errors).toEqual([]);
      expect(state.unexpected).toEqual([]);
    });
  });
}

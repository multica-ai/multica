// Scenario for scripts/motion/capture.mjs: a chat opens without moving while
// issue titles and steps load, and the reply above moves once, in one
// direction, when a message is sent and when the answer replaces the live
// steps. jsdom has no layout, so unit tests can only check row identity.
//
//   make up C=api,web ARGS="--ephemeral"
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/chat-send.mjs --out ../motion/chat-send"
//
// Registers a stand-in runtime and plays the daemon over the API. No agent runs.

const PARAGRAPH = "The queue drained at a steady rate during the test window and no worker restarted. Latency stayed inside the target for every pool.";
const LONG_REPLY = Array.from({ length: 24 }, () => PARAGRAPH).join("\n\n");
const COMPOSER = '[data-mc="chat-input"] [contenteditable=true]';
const SEND = '[data-mc="chat-input"] [data-slot="chat-send-button"] button';
// The realtime event reaches the page before a slow send response does.
const RESPONSE_DELAY_MS = 80;
const LOAD_DELAY_MS = 80;

const PASSES = [
  { name: "motion", options: {} },
  { name: "system reduced motion", options: { reducedMotion: true } },
];

export default async function chatSend({ open, sample, record, check, checks, api, slug, log }) {
  const { workspace_id: workspaceId } = await api("GET", "/api/issues?limit=1").then((res) => (res.issues ?? res)[0]);
  const run = Date.now();
  const { runtimes: [runtime] } = await api("POST", "/api/daemon/register", {
    workspace_id: workspaceId,
    daemon_id: `motion-chat-send-${run}`,
    device_name: "Motion",
    cli_version: "dev",
    runtimes: [{ name: `Motion ${run}`, type: "claude", version: "1.0.0", status: "online" }],
  });
  const agent = await api("POST", "/api/agents", {
    name: `Motion chat ${run}`,
    runtime_id: runtime.id,
    visibility: "workspace",
    max_concurrent_tasks: 5,
  });

  async function startTask(sessionId) {
    const deadline = Date.now() + 15000;
    while (Date.now() < deadline) {
      const { task } = await api("POST", `/api/daemon/runtimes/${runtime.id}/tasks/claim`, {});
      if (task) {
        await api("POST", `/api/daemon/tasks/${task.id}/start`);
        return task.id;
      }
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
    throw new Error(`no task was offered for chat ${sessionId}`);
  }
  const post = (taskId, message) => api("POST", `/api/daemon/tasks/${taskId}/messages`, { messages: [message] });

  async function openChat(options) {
    const session = await api("POST", "/api/chat/sessions", { agent_id: agent.id, title: "Queue check" });
    await api("POST", `/api/chat/sessions/${session.id}/messages`, { content: "How did the last run go?" });
    await api("POST", `/api/daemon/tasks/${await startTask(session.id)}/complete`, { output: LONG_REPLY });
    const page = await open(`/chat?session=${session.id}`, options);
    const reply = page.locator('[data-chat-message][data-role="assistant"]').last();
    await reply.waitFor({ timeout: 60000 });
    const target = `[data-chat-message="${await reply.getAttribute("data-chat-message")}"]`;
    await page.route("**/api/chat/sessions/*/messages", async (route) => {
      if (route.request().method() !== "POST") return route.continue();
      const response = await route.fetch();
      await new Promise((resolve) => setTimeout(resolve, RESPONSE_DELAY_MS));
      return route.fulfill({ response });
    });
    await page.locator(COMPOSER).first().click();
    await page.keyboard.insertText("Please check it again");
    await page.waitForTimeout(1000);
    return { page, session, target };
  }
  const send = (page) => page.locator(SEND).first().click();
  async function showSteps(page, session) {
    const taskId = await startTask(session.id);
    for (const [i, command] of ["ls logs", "cat run.log", "grep retry run.log", "wc -l run.log"].entries()) {
      await post(taskId, { seq: i + 1, type: "tool_use", tool: "Bash", input: { command } });
    }
    await page.locator('[data-slot="thinking-steps"]').waitFor();
    await page.waitForTimeout(800);
    return taskId;
  }
  const answer = (taskId) => post(taskId, { seq: 5, type: "text", content: "No retries were needed." });

  // The page must be scrolled to the bottom and overflow, or nothing would move.
  const movesOneWay = (frames) => {
    const y = checks.track(frames, "reply", "y");
    const moved = y.length > 0 && Math.abs(y.at(-1) - y[0]) > 1;
    return moved ? checks.monotonic(y) : { ok: false, detail: `did not move (${checks.describe(y)})` };
  };

  // Issues no page has loaded yet: their tags start as a number and grow.
  async function opensStill(name, options) {
    const issues = await Promise.all([1, 2, 3, 4].map((n) =>
      api("POST", "/api/issues", { title: `Motion ${Date.now()}-${n}: review the latency numbers of every pool` })));
    const tags = issues.map((issue) => `[${issue.identifier}](mention://issue/${issue.id})`).join(", ");
    const session = await api("POST", "/api/chat/sessions", { agent_id: agent.id, title: "Tags check" });
    // Keep the list overflowing, but the final question on screen. Inserting
    // the work log can lift the question while the heading stays put.
    await api("POST", `/api/chat/sessions/${session.id}/messages`, { content: "Show the results." });
    await api("POST", `/api/daemon/tasks/${await startTask(session.id)}/complete`, { output: LONG_REPLY });
    const question = await api("POST", `/api/chat/sessions/${session.id}/messages`, { content: "What is still open?" });
    const taskId = await startTask(session.id);
    await post(taskId, { seq: 1, type: "tool_use", tool: "Bash", input: { command: "ls logs" } });
    await api("POST", `/api/daemon/tasks/${taskId}/complete`, {
      output: `### Open work\n\nStill open: ${tags}.\n\n${PARAGRAPH}`,
    });
    // Recent active chats prefetch their logs before we can delay them.
    await api("PATCH", `/api/chat/sessions/${session.id}/archive`, { archived: true });
    const { page } = await openChat(options);
    let delayedLog = false;
    for (const url of ["**/api/issues/*", `**/api/tasks/${taskId}/messages`]) {
      await page.route(url, async (route) => {
        if (route.request().url().includes(taskId)) delayedLog = true;
        await new Promise((resolve) => setTimeout(resolve, LOAD_DELAY_MS));
        await route.continue();
      });
    }
    const targets = {
      question: `[data-chat-message="${question.message_id}"]`,
      heading: '[data-chat-message][data-role="assistant"] h3',
    };
    const frames = await sample(page, `${name}: open`, targets, async () => {
      await page.evaluate((path) => history.pushState(null, "", path), `/${slug}/chat?session=${session.id}`);
      await page.locator("a.issue-mention", { hasText: "Motion" }).nth(3).waitFor();
      await page.locator('[data-slot="chat-thinking-stream"]').first().waitFor();
    }, { quietMs: 700 });
    if (!delayedLog) throw new Error("Expected a cold work log request");
    const tracks = Object.keys(targets).map((key) => ({ key, y: checks.track(frames, key, "y") }));
    return {
      ok: tracks.every(({ y }) => y.length > 1 && Math.min(...y) >= 0 && Math.max(...y) < page.viewportSize().height &&
        Math.max(...y) - Math.min(...y) <= 0.5),
      detail: tracks.map(({ key, y }) => `${key}: ${checks.describe(y)}`).join(", "),
    };
  }

  for (const { name, options } of PASSES) {
    check(`${name}: opening a chat keeps the text above its issue tags still`, await opensStill(name, options));

    const { page, session, target } = await openChat(options);
    const sent = await sample(page, `${name}: send`, { reply: target }, () => send(page), { quietMs: 700 });
    check(`${name}: the reply above moves one way when a message is sent`, movesOneWay(sent));

    const taskId = await showSteps(page, session);
    const answered = await sample(page, `${name}: answer`, { reply: target }, () => answer(taskId), { quietMs: 700 });
    check(`${name}: the reply above moves one way when the answer starts`, movesOneWay(answered));
  }

  const { page, session } = await openChat({});
  await record(page, "chat-send", { x: 560, y: 380, width: 880, height: 520 }, async () => {
    await send(page);
    await page.waitForTimeout(700);
    const taskId = await showSteps(page, session);
    await answer(taskId);
  }, { tailMs: 1200 });
  log("done");
}

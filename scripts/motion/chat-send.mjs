// Scenario for scripts/motion/capture.mjs: the reply above moves once, in one
// direction, when a chat message is sent and when the answer replaces the live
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

const PASSES = [
  { name: "motion", options: {} },
  { name: "system reduced motion", options: { reducedMotion: true } },
];

export default async function chatSend({ open, sample, record, check, checks, api, log }) {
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

  for (const { name, options } of PASSES) {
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

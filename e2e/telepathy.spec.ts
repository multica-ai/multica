import "./env";

import { expect, test, type Page } from "@playwright/test";
import pg from "pg";
import { createTestApi } from "./helpers";
import type { TestApiClient } from "./fixtures";

// Telepathy end to end against a real server: a running agent's message
// (sent the way the daemon sends it, for its MCP tool and for a marker line
// read from the run's output) shows as a card where the run lives, the
// person answers on it, and the reply goes into that same run. The Go tests
// cover the routing matrix, the daemon's tool and marker reader, and the CLI.

const API_BASE = process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`;
const DESKTOP = { width: 1440, height: 1000 };
const PHONE = { width: 390, height: 844 };

type Fixture = {
  api: TestApiClient;
  db: pg.Client;
  workspace: { id: string; slug: string };
  userId: string;
  runtimeId: string;
  agentId: string;
};

async function setUp(name: string): Promise<Fixture> {
  const api = await createTestApi();
  const db = new pg.Client(process.env.DATABASE_URL);
  await db.connect();
  const workspace = (await api.getWorkspaces())[0]!;
  const user = await db.query<{ id: string }>(`SELECT id FROM "user" WHERE email = $1`, [api.getEmail()]);
  const userId = user.rows[0]!.id;
  const runtime = await db.query<{ id: string }>(
    `INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, device_info, metadata, owner_id, last_seen_at)
     VALUES ($1, $2, 'cloud', 'claude', 'online', 'E2E fixture', '{}'::jsonb, $3, now()) RETURNING id`,
    [workspace.id, `Telepathy ${name} ${Date.now()}`, userId],
  );
  const runtimeId = runtime.rows[0]!.id;
  const agent = await db.query<{ id: string }>(
    `INSERT INTO agent (workspace_id, name, description, instructions, runtime_mode, runtime_config, runtime_id, visibility, permission_mode, max_concurrent_tasks, owner_id)
     VALUES ($1, 'Lambda', '', '', 'cloud', '{}'::jsonb, $2, 'private', 'private', 2, $3) RETURNING id`,
    [workspace.id, runtimeId, userId],
  );
  return { api, db, workspace, userId, runtimeId, agentId: agent.rows[0]!.id };
}

async function tearDown(f: Fixture | undefined) {
  if (!f) return;
  await f.api.cleanup();
  await f.db.query(`DELETE FROM telepathy_message WHERE agent_id = $1`, [f.agentId]);
  await f.db.query(`DELETE FROM chat_session WHERE agent_id = $1`, [f.agentId]);
  await f.db.query(`DELETE FROM agent_task_queue WHERE agent_id = $1`, [f.agentId]);
  await f.db.query(`DELETE FROM agent WHERE id = $1`, [f.agentId]);
  await f.db.query(`DELETE FROM agent_runtime WHERE id = $1`, [f.runtimeId]);
  await f.db.end();
}

/** A running issue turn that takes mid-run input, like a live daemon run. */
async function runningIssueTurn(f: Fixture, title: string) {
  const issue = await f.api.createIssue(title);
  const root = await f.db.query<{ id: string }>(
    `INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content)
     VALUES ($1, $2, 'member', $3, $4) RETURNING id`,
    [f.workspace.id, issue.id, f.userId, `[@Lambda](mention://agent/${f.agentId}) Export last month's orders.`],
  );
  const turn = await f.db.query<{ id: string }>(
    `INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, trigger_comment_id, delivered_comment_ids, status, dispatched_at, started_at)
     VALUES ($1, $2, $3, $4, ARRAY[$4]::uuid[], 'running', now() - interval '1 minute', now() - interval '1 minute') RETURNING id`,
    [f.agentId, f.runtimeId, issue.id, root.rows[0]!.id],
  );
  const turnId = turn.rows[0]!.id;
  await f.db.query(
    `INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability) VALUES ($1, $2, $3, 'task-supplement-v1')`,
    [turnId, f.workspace.id, issue.id],
  );
  return { issue, turnId };
}

/** The daemon's own request: its MCP tool ("tool") or a marker line it read ("marker"). */
async function daemonSend(
  f: Fixture,
  taskId: string,
  content: string,
  source: "tool" | "marker",
  sensitiveReply = false,
  kind: "ask" | "share" = "ask",
) {
  const res = await fetch(`${API_BASE}/api/daemon/tasks/${taskId}/telepathy`, {
    method: "POST",
    headers: { Authorization: `Bearer ${f.api.getToken()}`, "Content-Type": "application/json" },
    body: JSON.stringify({ content, source, kind, sensitive_reply: sensitiveReply }),
  });
  expect(res.status).toBe(201);
  return (await res.json()) as { id: string; source: string; kind: string; comment_id?: string; chat_message_id?: string };
}

/** The daemon claims the run's added input at its next step, as the agent would read it. */
async function daemonClaimIssueInput(f: Fixture, taskId: string) {
  const res = await fetch(`${API_BASE}/api/daemon/tasks/${taskId}/supplements/claim`, {
    method: "POST",
    headers: { Authorization: `Bearer ${f.api.getToken()}`, "Content-Type": "application/json" },
  });
  expect(res.status).toBe(200);
  return (await res.json()) as { comment_id?: string; content?: string };
}

async function daemonWait(f: Fixture, taskId: string, id: string, seconds: number) {
  const res = await fetch(`${API_BASE}/api/daemon/tasks/${taskId}/telepathy/${id}/reply?wait=${seconds}`, {
    headers: { Authorization: `Bearer ${f.api.getToken()}` },
  });
  expect(res.status).toBe(200);
  return (await res.json()) as { status: string; run_live: boolean; reply?: { content: string; delivery: string; sensitive: boolean } };
}

async function signIn(page: Page, f: Fixture, viewport = DESKTOP) {
  await page.addInitScript((token) => {
    localStorage.setItem("multica_token", token!);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, f.api.getToken());
  await page.setViewportSize(viewport);
  await page.addStyleTag({ content: "nextjs-portal { display: none !important; }" }).catch(() => {});
}

function card(page: Page, id: string) {
  return page.locator(`[data-testid="telepathy-card"][data-telepathy-id="${id}"]`);
}

async function replyOnCard(page: Page, id: string, text: string, expectPath: RegExp) {
  const c = card(page, id);
  await c.getByTestId("telepathy-reply-input").fill(text);
  const posted = page.waitForResponse((r) => r.request().method() === "POST" && expectPath.test(r.url()));
  await c.getByTestId("telepathy-send").click();
  const response = await posted;
  expect(response.status()).toBeLessThan(300);
  return response.json();
}

for (const source of ["tool", "marker"] as const) {
  test(`issue: a ${source} message mid-run is answered on the card and lands in the same run`, async ({ page }, testInfo) => {
    test.setTimeout(120_000);
    let f: Fixture | undefined;
    try {
      f = await setUp(`issue-${source}`);
      const { issue, turnId } = await runningIssueTurn(f, `Export orders (${source})`);
      const sent = await daemonSend(f, turnId, "Which region should the export use, eu-west or us-east?", source);
      expect(sent.source).toBe(source);

      await signIn(page, f);
      await page.goto(`/${f.workspace.slug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
      const c = card(page, sent.id);
      await expect(c).toBeVisible({ timeout: 45_000 });
      await expect(c).toHaveAttribute("data-telepathy-live", "true");
      await expect(c.getByTestId("telepathy-state")).toContainText("Goes into the live run");
      await page.screenshot({ path: testInfo.outputPath(`issue-${source}-card.png`) });

      const reply = await replyOnCard(page, sent.id, "eu-west", new RegExp(`/api/issues/${issue.id}/comments$`));
      expect(reply.telepathy_reply).toEqual(expect.objectContaining({ telepathy_id: sent.id, delivery: "run" }));
      expect(reply.parent_id).toBe(sent.comment_id);
      await expect(c).toHaveAttribute("data-telepathy-status", "answered");
      await expect(c.getByTestId("telepathy-state")).toContainText("Delivered to the live run");
      await page.screenshot({ path: testInfo.outputPath(`issue-${source}-answered.png`) });

      // The reply waits for the same run as added input; no new run.
      const pending = await f.db.query(`SELECT task_id FROM task_supplement WHERE comment_id = $1`, [reply.id]);
      expect(pending.rows).toEqual([{ task_id: turnId }]);
      const runs = await f.db.query(`SELECT id FROM agent_task_queue WHERE issue_id = $1`, [issue.id]);
      expect(runs.rows).toHaveLength(1);
      // At its next step the same run reads the answer, naming the message it answers.
      const claimed = await daemonClaimIssueInput(f, turnId);
      expect(claimed.comment_id).toBe(reply.id);
      expect(claimed.content).toBe(`Telepathy reply to your message ${sent.id}:\n\neu-west`);
    } finally {
      await tearDown(f);
    }
  });
}

test("issue on a phone: a short reply is one tap away", async ({ page }, testInfo) => {
  test.setTimeout(120_000);
  let f: Fixture | undefined;
  try {
    f = await setUp("phone");
    const { issue, turnId } = await runningIssueTurn(f, "Deploy the hotfix (phone)");
    const sent = await daemonSend(f, turnId, "Deploy to production now?", "marker");
    await signIn(page, f, PHONE);
    await page.goto(`/${f.workspace.slug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
    const c = card(page, sent.id);
    await expect(c).toBeVisible({ timeout: 45_000 });
    await c.scrollIntoViewIfNeeded();
    // The send button is a comfortable touch target on a phone.
    const box = await c.getByTestId("telepathy-send").boundingBox();
    expect(box!.height).toBeGreaterThanOrEqual(40);
    await page.screenshot({ path: testInfo.outputPath("phone-card.png") });
    const reply = await replyOnCard(page, sent.id, "yes", new RegExp(`/api/issues/${issue.id}/comments$`));
    expect(reply.telepathy_reply.delivery).toBe("run");
    await expect(c).toHaveAttribute("data-telepathy-status", "answered");
    await page.screenshot({ path: testInfo.outputPath("phone-answered.png") });
  } finally {
    await tearDown(f);
  }
});

test("issue: --wait gets the reply as soon as it is sent, and a wait with no reply ends open", async ({ page }, testInfo) => {
  test.setTimeout(120_000);
  let f: Fixture | undefined;
  try {
    f = await setUp("wait");
    const { issue, turnId } = await runningIssueTurn(f, "Sign in to the vendor portal (wait)");

    const quiet = await daemonSend(f, turnId, "Anyone there?", "tool");
    const started = Date.now();
    const timedOut = await daemonWait(f, turnId, quiet.id, 2);
    expect(timedOut).toEqual(expect.objectContaining({ status: "open", run_live: true }));
    expect(Date.now() - started).toBeGreaterThanOrEqual(1_800);

    const sent = await daemonSend(f, turnId, "Approve the vendor sign-in?", "tool");
    const waiting = daemonWait(f, turnId, sent.id, 45);
    await expect.poll(async () => (await f!.db.query(`SELECT 1 FROM telepathy_message WHERE id = $1 AND wait_until > now()`, [sent.id])).rowCount).toBe(1);

    await signIn(page, f);
    await page.goto(`/${f.workspace.slug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
    const c = card(page, sent.id);
    await expect(c).toBeVisible({ timeout: 45_000 });
    await expect(c.getByTestId("telepathy-state")).toContainText("The agent is waiting for your reply");
    await page.screenshot({ path: testInfo.outputPath("wait-card.png") });

    const replyAt = Date.now();
    const reply = await replyOnCard(page, sent.id, "approved", new RegExp(`/api/issues/${issue.id}/comments$`));
    expect(reply.telepathy_reply.delivery).toBe("wait");
    const answer = await waiting;
    expect(answer.status).toBe("answered");
    expect(answer.reply).toEqual(expect.objectContaining({ content: "approved", delivery: "wait" }));
    expect(Date.now() - replyAt).toBeLessThan(5_000);
    await expect(c.getByTestId("telepathy-state")).toContainText("Received while the agent waited");
    await page.screenshot({ path: testInfo.outputPath("wait-answered.png") });
    // Handed to the waiting command, so not injected a second time.
    const pending = await f.db.query(`SELECT 1 FROM task_supplement WHERE comment_id = $1 AND status = 'pending'`, [reply.id]);
    expect(pending.rowCount).toBe(0);
  } finally {
    await tearDown(f);
  }
});

test("issue: a reply after the run ended starts the next run, and the card says so", async ({ page }, testInfo) => {
  test.setTimeout(120_000);
  let f: Fixture | undefined;
  try {
    f = await setUp("ended");
    const { issue, turnId } = await runningIssueTurn(f, "Rename the export job (ended)");
    const sent = await daemonSend(f, turnId, "Keep the old job name as an alias?", "tool");
    await f.db.query(`UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, [turnId]);

    await signIn(page, f);
    await page.goto(`/${f.workspace.slug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
    const c = card(page, sent.id);
    await expect(c).toBeVisible({ timeout: 45_000 });
    await expect(c).toHaveAttribute("data-telepathy-live", "false");
    await expect(c.getByTestId("telepathy-state")).toContainText("The run has ended");
    await page.screenshot({ path: testInfo.outputPath("ended-card.png") });

    const reply = await replyOnCard(page, sent.id, "No alias needed.", new RegExp(`/api/issues/${issue.id}/comments$`));
    expect(reply.telepathy_reply.delivery).toBe("follow_up");
    await expect(c.getByTestId("telepathy-state")).toContainText("Started a new run");
    const next = await f.db.query(`SELECT trigger_comment_id FROM agent_task_queue WHERE issue_id = $1 AND id <> $2`, [issue.id, turnId]);
    expect(next.rows).toEqual([{ trigger_comment_id: reply.id }]);
    await page.screenshot({ path: testInfo.outputPath("ended-answered.png") });
  } finally {
    await tearDown(f);
  }
});

test("issue: a sensitive reply reaches the run but never the history", async ({ page }, testInfo) => {
  test.setTimeout(120_000);
  let f: Fixture | undefined;
  try {
    f = await setUp("sensitive");
    const { issue, turnId } = await runningIssueTurn(f, "Sign in to the vendor portal (sensitive)");
    const sent = await daemonSend(f, turnId, "What is the sign-in code on your phone?", "tool", true);

    await signIn(page, f);
    await page.goto(`/${f.workspace.slug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
    const c = card(page, sent.id);
    await expect(c).toBeVisible({ timeout: 45_000 });
    await expect(c.getByTestId("telepathy-sensitive-toggle")).toHaveAttribute("aria-pressed", "true");
    await expect(c.getByTestId("telepathy-reply-input")).toHaveAttribute("type", "password");
    const reply = await replyOnCard(page, sent.id, "482913", new RegExp(`/api/issues/${issue.id}/comments$`));
    expect(reply.telepathy_reply).toEqual(expect.objectContaining({ sensitive: true, delivery: "run" }));
    expect(reply.content).not.toContain("482913");
    await expect(page.getByTestId("telepathy-sensitive-reply").first()).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("sensitive-answered.png") });

    await page.reload({ waitUntil: "domcontentloaded" });
    await expect(card(page, sent.id)).toBeVisible({ timeout: 45_000 });
    await expect(page.locator("body")).not.toContainText("482913");
    const stored = await f.db.query(`SELECT 1 FROM comment WHERE issue_id = $1 AND content LIKE '%482913%'`, [issue.id]);
    expect(stored.rowCount).toBe(0);
    // The value waits for the run, and only there.
    const value = await f.db.query(`SELECT reply_value FROM telepathy_message WHERE id = $1`, [sent.id]);
    expect(value.rows[0].reply_value).toBe("482913");
  } finally {
    await tearDown(f);
  }
});

/** A running chat turn with mid-run input, like a live daemon chat reply. */
async function runningChatTurn(f: Fixture) {
  const session = await f.db.query<{ id: string }>(
    `INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, status, explicitly_created_at)
     VALUES ($1, $2, $3, 'Orders export', 'active', now()) RETURNING id`,
    [f.workspace.id, f.agentId, f.userId],
  );
  const sessionId = session.rows[0]!.id;
  const turn = await f.db.query<{ id: string }>(
    `INSERT INTO agent_task_queue (agent_id, runtime_id, chat_session_id, status, dispatched_at, started_at)
     VALUES ($1, $2, $3, 'running', now() - interval '1 minute', now() - interval '1 minute') RETURNING id`,
    [f.agentId, f.runtimeId, sessionId],
  );
  const turnId = turn.rows[0]!.id;
  await f.db.query(`UPDATE agent_task_queue SET chat_input_task_id = id WHERE id = $1`, [turnId]);
  await f.db.query(
    `INSERT INTO chat_message (chat_session_id, task_id, role, content) VALUES ($1, $2, 'user', 'Export last month''s orders to CSV.')`,
    [sessionId, turnId],
  );
  await f.db.query(
    `INSERT INTO task_supplement_capability (task_id, workspace_id, capability) VALUES ($1, $2, 'task-supplement-v1')`,
    [turnId, f.workspace.id],
  );
  return { sessionId, turnId };
}

for (const source of ["tool", "marker"] as const) {
  test(`chat: a ${source} message mid-reply is answered on the card and steers the same reply`, async ({ page }, testInfo) => {
    test.setTimeout(120_000);
    let f: Fixture | undefined;
    try {
      f = await setUp(`chat-${source}`);
      const { sessionId, turnId } = await runningChatTurn(f);
      const sent = await daemonSend(f, turnId, "Include cancelled orders?", source);
      expect(sent.chat_message_id).toBeTruthy();

      await signIn(page, f);
      await page.goto(`/${f.workspace.slug}/chat?session=${sessionId}`, { waitUntil: "domcontentloaded" });
      const c = card(page, sent.id);
      await expect(c).toBeVisible({ timeout: 45_000 });
      await expect(c).toHaveAttribute("data-telepathy-live", "true");
      await page.screenshot({ path: testInfo.outputPath(`chat-${source}-card.png`) });

      const reply = await replyOnCard(page, sent.id, "No, completed orders only.", new RegExp(`/api/chat/sessions/${sessionId}/messages$`));
      expect(reply.telepathy_reply).toEqual(expect.objectContaining({ telepathy_id: sent.id, delivery: "run" }));
      await expect(c).toHaveAttribute("data-telepathy-status", "answered");
      await page.screenshot({ path: testInfo.outputPath(`chat-${source}-answered.png`) });
      const steered = await f.db.query(`SELECT task_id FROM chat_task_supplement WHERE message_id = $1`, [reply.message_id]);
      expect(steered.rows).toEqual([{ task_id: turnId }]);
      const turns = await f.db.query(`SELECT id FROM agent_task_queue WHERE chat_session_id = $1`, [sessionId]);
      expect(turns.rows).toHaveLength(1);
    } finally {
      await tearDown(f);
    }
  });
}

// The side exchange: the person asks into the running reply (steering), and
// the agent answers with Telepathy without stopping.
test("chat: a question into the running reply gets a Telepathy answer while the run goes on", async ({ page }, testInfo) => {
  test.setTimeout(120_000);
  let f: Fixture | undefined;
  try {
    f = await setUp("side-exchange");
    const { sessionId, turnId } = await runningChatTurn(f);
    await signIn(page, f);
    await page.goto(`/${f.workspace.slug}/chat?session=${sessionId}`, { waitUntil: "domcontentloaded" });
    const draft = page.locator("[data-mc=chat-input] .ProseMirror[contenteditable=true]").first();
    await draft.fill("How many orders so far?");
    const posted = page.waitForResponse((r) => r.request().method() === "POST" && r.url().endsWith(`/api/chat/sessions/${sessionId}/messages`));
    await page.locator("[data-mc=chat-input]").getByRole("button", { name: "Steer", exact: true }).click();
    const steer = await (await posted).json();
    expect(steer.steered).toBe(true);
    expect(steer.task_id).toBe(turnId);

    const sent = await daemonSend(f, turnId, "1,284 orders so far; still exporting.", "tool");
    const c = card(page, sent.id);
    await expect(c).toBeVisible({ timeout: 30_000 });
    await expect(c).toHaveAttribute("data-telepathy-live", "true");
    await page.screenshot({ path: testInfo.outputPath("side-exchange.png") });
    const turns = await f.db.query(`SELECT status FROM agent_task_queue WHERE chat_session_id = $1`, [sessionId]);
    expect(turns.rows).toEqual([{ status: "running" }]);
  } finally {
    await tearDown(f);
  }
});

// Ask and share side by side: the card shows which at a glance, an open ask
// stands out, and a share's reply is optional (one tap opens it).
for (const surface of ["issue", "chat"] as const) {
  test(`${surface}: an ask and a share show their kind, and a share takes an optional reply`, async ({ page }, testInfo) => {
    test.setTimeout(120_000);
    let f: Fixture | undefined;
    try {
      f = await setUp(`${surface}-kinds`);
      let path: string;
      let replyPath: RegExp;
      let turnId: string;
      if (surface === "issue") {
        const t = await runningIssueTurn(f, "Export orders (kinds)");
        turnId = t.turnId;
        path = `/${f.workspace.slug}/issues/${t.issue.identifier}`;
        replyPath = new RegExp(`/api/issues/${t.issue.id}/comments$`);
      } else {
        const t = await runningChatTurn(f);
        turnId = t.turnId;
        path = `/${f.workspace.slug}/chat?session=${t.sessionId}`;
        replyPath = new RegExp(`/api/chat/sessions/${t.sessionId}/messages$`);
      }
      const ask = await daemonSend(f, turnId, "Which region should the export use?", "tool");
      const share = await daemonSend(f, turnId, "Heads up: the eu-west bucket is 90% full.", "marker", false, "share");
      expect([ask.kind, share.kind]).toEqual(["ask", "share"]);

      await signIn(page, f);
      await page.goto(path, { waitUntil: "domcontentloaded" });
      const askCard = card(page, ask.id);
      const shareCard = card(page, share.id);
      await expect(askCard).toBeVisible({ timeout: 45_000 });
      await expect(shareCard).toBeVisible();
      await expect(askCard).toHaveAttribute("data-telepathy-kind", "ask");
      await expect(shareCard).toHaveAttribute("data-telepathy-kind", "share");
      // The open ask has its reply box ready; the share keeps it behind one tap.
      await expect(askCard.getByTestId("telepathy-reply-input")).toBeVisible();
      await expect(shareCard.getByTestId("telepathy-reply-input")).toHaveCount(0);
      await expect(shareCard.getByTestId("telepathy-sensitive-toggle")).toHaveCount(0);
      await shareCard.scrollIntoViewIfNeeded();
      await page.screenshot({ path: testInfo.outputPath(`${surface}-kinds.png`) });

      await shareCard.getByTestId("telepathy-reply-open").click();
      const reply = await replyOnCard(page, share.id, "Thanks, clear the old exports first.", replyPath);
      expect(reply.telepathy_reply).toEqual(expect.objectContaining({ telepathy_id: share.id, delivery: "run" }));
      await expect(shareCard).toHaveAttribute("data-telepathy-status", "answered");
      await expect(askCard).toHaveAttribute("data-telepathy-status", "open");
      await page.screenshot({ path: testInfo.outputPath(`${surface}-share-answered.png`) });
    } finally {
      await tearDown(f);
    }
  });
}

/** The daemon reports a run's steps, as it streams them. */
async function daemonReportSteps(f: Fixture, taskId: string, messages: Array<Record<string, unknown>>) {
  const res = await fetch(`${API_BASE}/api/daemon/tasks/${taskId}/messages`, {
    method: "POST",
    headers: { Authorization: `Bearer ${f.api.getToken()}`, "Content-Type": "application/json" },
    body: JSON.stringify({ messages }),
  });
  expect(res.status).toBe(200);
}

// Telepathy looks like itself everywhere: its step in the run's live steps,
// a marker line in the agent's text, the card's header (live, then ended) and
// the inbox item, in light and dark mode.
for (const scheme of ["light", "dark"] as const) {
  test(`chat (${scheme}): Telepathy has its own look in the live steps, the card and the marker line`, async ({ page }, testInfo) => {
    test.setTimeout(120_000);
    let f: Fixture | undefined;
    try {
      f = await setUp(`look-${scheme}`);
      const { sessionId, turnId } = await runningChatTurn(f);
      await daemonReportSteps(f, turnId, [
        { seq: 1, type: "tool_use", tool: "Bash", call_id: "c1", input: { command: "ls exports/" } },
        { seq: 2, type: "tool_result", tool: "Bash", call_id: "c1", output: "orders-2026-11.csv" },
        { seq: 3, type: "tool_use", tool: "mcp__multica__telepathy_send", call_id: "c2", input: { message: "Which region should the export use?", kind: "ask" } },
        { seq: 4, type: "text", content: "Exporting the orders now.\n⟪telepathy:share⟫ Heads up: the eu-west bucket is 90% full." },
      ]);
      const sent = await daemonSend(f, turnId, "Which region should the export use?", "tool");

      await page.emulateMedia({ colorScheme: scheme });
      await signIn(page, f);
      await page.goto(`/${f.workspace.slug}/chat?session=${sessionId}`, { waitUntil: "domcontentloaded" });
      const c = card(page, sent.id);
      await expect(c).toBeVisible({ timeout: 45_000 });
      await expect(c.getByTestId("telepathy-card-header")).toContainText("Telepathy · live run");
      await expect(page.getByRole("group", { name: "Telepathy question from Lambda, live run" })).toBeVisible();

      // The marker line in the agent's text is a Telepathy chip, not prose.
      await expect(page.getByTestId("telepathy-marker-chip").first()).toHaveAttribute("data-telepathy-kind", "share");
      // The answer has started, so the steps are folded; opening them shows the
      // Telepathy call as its own row.
      const steps = page.getByRole("button", { name: /, \d+ steps$/ });
      await expect(steps).toBeVisible({ timeout: 15_000 });
      await steps.click();
      await expect(page.getByTestId("telepathy-step").first()).toBeVisible({ timeout: 15_000 });
      await expect(page.getByTestId("telepathy-step").first()).toHaveAttribute("data-telepathy-kind", "ask");
      await page.screenshot({ path: testInfo.outputPath(`look-chat-${scheme}-live.png`) });

      // The run ends: the card says so and where a late reply goes.
      await f.db.query(`UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, [turnId]);
      await page.reload({ waitUntil: "domcontentloaded" });
      await expect(c.getByTestId("telepathy-card-header")).toContainText("Telepathy · run ended", { timeout: 30_000 });
      await expect(c).toHaveAttribute("data-telepathy-live", "false");
      await page.screenshot({ path: testInfo.outputPath(`look-chat-${scheme}-ended.png`) });
    } finally {
      await tearDown(f);
    }
  });
}

test("issue: a Telepathy question shows as Telepathy in the inbox", async ({ page }, testInfo) => {
  test.setTimeout(120_000);
  let f: Fixture | undefined;
  try {
    f = await setUp("look-inbox");
    const { turnId } = await runningIssueTurn(f, "Export orders (inbox)");
    await daemonSend(f, turnId, "Which region should the export use?", "tool");
    await signIn(page, f);
    await page.goto(`/${f.workspace.slug}/inbox`, { waitUntil: "domcontentloaded" });
    // The row carries Telepathy's mark, named for screen readers by kind.
    const mark = page.getByRole("region", { name: "Inbox" }).getByTestId("telepathy-inbox-mark").first();
    await expect(mark).toBeVisible({ timeout: 45_000 });
    await expect(mark).toHaveAttribute("data-telepathy-kind", "ask");
    await expect(mark).toContainText("Telepathy · Question");
    await page.screenshot({ path: testInfo.outputPath("look-inbox.png") });
  } finally {
    await tearDown(f);
  }
});

import "./env";

import { expect, test, type Locator } from "@playwright/test";
import pg from "pg";
import { API_BASE } from "./fixtures";
import { createTestApi } from "./helpers";

const questions = [
  { id: "scope", prompt: "What is the scope?", priority: "critical", mode: "single", options: [{ id: "mvp", label: "MVP" }, { id: "full", label: "Full scope" }], recommendation: "MVP" },
  { id: "surfaces", prompt: "Which surfaces?", priority: "high", mode: "multiple", options: [{ id: "issues", label: "Issues" }, { id: "chat", label: "Chat" }] },
  { id: "constraint", prompt: "What is the local constraint?", priority: "critical", mode: "single", options: [] },
  { id: "theme", prompt: "Which theme?", priority: "high", mode: "single", options: [{ id: "system", label: "System" }] },
  { id: "evidence", prompt: "Which evidence?", priority: "high", mode: "multiple", options: [{ id: "logs", label: "Logs" }, { id: "shot", label: "Screenshot" }] },
  { id: "review", prompt: "How should review be requested?", priority: "critical", mode: "single", options: [{ id: "member", label: "Ask the reviewer" }] },
];

const multicaRound = (id: string) => [
  "```multica-question",
  JSON.stringify({ version: 1, id, questions, decided: [
    { id: "format", prompt: "Which transport?", priority: "medium", answer: "Existing message API" },
    { id: "numbering", prompt: "How are questions numbered?", priority: "low", answer: "By position" },
  ] }, null, 2),
  "```",
].join("\n");

const askUserQuestionRound = () => [
  "```AskUserQuestion",
  JSON.stringify({ questions: questions.map(({ prompt, mode, options, recommendation }) => ({
    question: prompt,
    multiSelect: mode === "multiple",
    options: options.length
      ? options.map(({ label }) => ({ label: label === recommendation ? `${label} (Recommended)` : label }))
      : [{ label: "Use the default profile" }],
  })) }),
  "```",
].join("\n");

const grillingRound = (numbered: boolean) => questions.map(({ prompt, mode, options, recommendation }, index) => {
  const heading = numbered ? `## ${index + 1}. ${prompt} · Alta` : `❓ **Q${index + 1}** - **Decision**: ${prompt}`;
  const choices = options.length ? options : [{ label: "Use the default profile" }];
  const list = choices.map(({ label }, optionIndex) => {
    const prefix = mode === "multiple" ? "[ ] " : numbered ? `${String.fromCharCode(65 + optionIndex)} — ` : "";
    return `- ${prefix}${label}`;
  }).join("\n");
  const marker = numbered ? "**Recomendação**: " : "➡️ ";
  return `${heading}\n\n${list}\n\n${marker}${recommendation ?? choices[0]!.label}`;
}).join("\n\n---\n\n");

const formats = [
  { name: "multica-question", round: multicaRound, roundId: "issue-round", chatRoundId: "chat-round" },
  { name: "AskUserQuestion", round: askUserQuestionRound, roundId: "ask-user-question", chatRoundId: "ask-user-question" },
  { name: "grill-me", round: () => grillingRound(false), roundId: "grilling", chatRoundId: "grilling" },
  { name: "numbered priority Markdown", round: () => grillingRound(true), roundId: "grilling", chatRoundId: "grilling", lettered: true },
];

async function answer(card: Locator, lettered = false) {
  const choose = (label: string) => card.getByRole("radio", { name: lettered ? `A — ${label}` : label, exact: true }).check();
  await choose("MVP");
  await card.getByRole("checkbox", { name: "Issues", exact: true }).check();
  await card.getByRole("checkbox", { name: "Chat", exact: true }).check();
  const constraint = card.getByRole("group", { name: "3. What is the local constraint?", exact: true });
  await constraint.getByRole("radio", { name: "Other answer" }).check();
  await constraint.getByRole("textbox").fill("Keep the official app running");
  await choose("System");
  await card.getByRole("checkbox", { name: "Screenshot" }).check();
  await choose("Ask the reviewer");
}

let api: Awaited<ReturnType<typeof createTestApi>>;

test.beforeAll(async () => {
  api = await createTestApi();
});

for (const { name, round, roundId, chatRoundId, lettered } of formats) test(`${name} sends six answers as one member message and continues the agent`, async ({ page, request }, testInfo) => {
  test.setTimeout(120_000);
  const workspace = (await api.getWorkspaces())[0]!;
  const issue = await api.createIssue("Interactive questions verification");
  const db = new pg.Client(process.env.DATABASE_URL);
  await db.connect();
  let runtimeId: string | undefined;
  let agentId: string | undefined;
  let sessionId: string | undefined;
  try {
    const userId = (await db.query('SELECT id FROM "user" WHERE email = $1', [api.getEmail()])).rows[0].id as string;
    runtimeId = (await db.query(
      `INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, device_info, metadata, owner_id, last_seen_at)
       VALUES ($1, 'Question test runtime', 'cloud', 'e2e_questions', 'online', 'E2E fixture', '{}'::jsonb, $2, now()) RETURNING id`,
      [workspace.id, userId],
    )).rows[0].id;
    agentId = (await db.query(
      `INSERT INTO agent (workspace_id, name, description, instructions, runtime_mode, runtime_config, runtime_id, visibility, permission_mode, max_concurrent_tasks, owner_id)
       VALUES ($1, 'Question test agent', '', '', 'cloud', '{}'::jsonb, $2, 'private', 'private', 1, $3) RETURNING id`,
      [workspace.id, runtimeId, userId],
    )).rows[0].id;
    const oldId = (await db.query(
      `INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content, created_at)
       VALUES ($1, $2, 'agent', $3, $4, now() - interval '1 minute') RETURNING id`,
      [workspace.id, issue.id, agentId, round("superseded")],
    )).rows[0].id;
    const sourceId = (await db.query(
      `INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content, parent_id)
       VALUES ($1, $2, 'agent', $3, $4, $5) RETURNING id`,
      [workspace.id, issue.id, agentId, round("issue-round"), oldId],
    )).rows[0].id;

    const headers = { Authorization: `Bearer ${api.getToken()}`, "X-Workspace-Slug": workspace.slug };
    const post = async (path: string, data: object = {}) => {
      const response = await request.post(`${API_BASE}${path}`, { headers, data });
      expect(response.ok(), `POST ${path} returned ${response.status()}`).toBe(true);
      return response.json();
    };
    const claim = () => post(`/api/daemon/runtimes/${runtimeId}/tasks/claim`);
    const finish = async (id: string, output: string) => {
      await post(`/api/daemon/tasks/${id}/start`);
      await post(`/api/daemon/tasks/${id}/complete`, { output });
    };

    await page.addInitScript((token) => {
      localStorage.setItem("multica_token", token!);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1440, height: 1500 });
    await page.goto(`/${workspace.slug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });

    const oldCard = page.locator(`[data-comment-content="${oldId}"]`).getByRole("form", { name: "Questions" });
    const card = page.locator(`[data-comment-content="${sourceId}"]`).getByRole("form", { name: "Questions" });
    await expect(oldCard.getByText("Round replaced")).toBeVisible({ timeout: 30_000 });
    await expect(oldCard.getByRole("radio", { name: lettered ? "A — MVP" : "MVP", exact: true })).toBeDisabled();
    await expect(card.getByRole("group")).toHaveCount(6);
    await expect(card.getByText("Recommendation: MVP")).toBeVisible();
    if (name === "multica-question") await expect(card.getByText("Existing message API")).toBeVisible();
    const send = card.getByRole("button", { name: "Send answers" });
    await send.click();
    await expect(card.getByRole("alert")).toContainText("Answer all questions");

    await answer(card, lettered);
    await card.screenshot({ path: testInfo.outputPath("issue-round.png"), animations: "disabled" });
    const commentPath = `/api/issues/${issue.id}/comments`;
    let issuePosts = 0;
    page.on("request", (req) => {
      if (req.method() === "POST" && req.url().endsWith(commentPath)) issuePosts++;
    });
    await page.route((url) => url.pathname === commentPath, async (route) => {
      if (route.request().method() !== "POST") return route.continue();
      await route.fulfill({ status: 503, json: { error: "Fixture failure" } });
    }, { times: 1 });
    await send.click();
    await expect(card.getByRole("alert")).toContainText("Couldn't send answers");
    await expect(card.getByRole("textbox", { name: "What is the local constraint? · Other answer" })).toHaveValue("Keep the official app running");
    await expect(card.getByRole("checkbox", { name: "Chat", exact: true })).toBeChecked();

    const posted = page.waitForResponse((response) => response.request().method() === "POST" && response.url().endsWith(commentPath));
    await send.dblclick();
    const response = await posted;
    expect(response.status()).toBe(201);
    const reply = await response.json();
    expect(reply).toMatchObject({ author_type: "member", author_id: userId, parent_id: sourceId });
    expect(reply.content).toContain(`round \`${roundId}\` · source \`${sourceId}\``);
    expect(reply.content).toContain("[other] Keep the official app running");
    expect(reply.content).toContain(name === "multica-question" ? "[chat] Chat" : "[option-2] Chat");
    for (const [index, question] of questions.entries()) {
      expect(reply.content).toContain(`[${name === "multica-question" ? question.id : `q${index + 1}`}] ${question.prompt}`);
    }
    await expect(card.getByText("Answers sent")).toBeVisible();
    expect(issuePosts).toBe(2); // One failed request and one successful retry.
    const replies = await db.query("SELECT id FROM comment WHERE parent_id = $1 AND author_type = 'member'", [sourceId]);
    expect(replies.rows).toEqual([{ id: reply.id }]);

    const issueRun = (await claim()).task;
    expect(issueRun).toMatchObject({ agent_id: agentId, trigger_comment_id: reply.id, trigger_author_type: "member", trigger_comment_content: reply.content });
    await finish(issueRun.id, "Received the six issue answers.");

    await page.reload({ waitUntil: "domcontentloaded" });
    await expect(card.getByText("Answers sent")).toBeVisible();

    sessionId = (await db.query(
      `INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, status, explicitly_created_at)
       VALUES ($1, $2, $3, 'Questions verification', 'active', now()) RETURNING id`,
      [workspace.id, agentId, userId],
    )).rows[0].id;
    const chatPath = `/api/chat/sessions/${sessionId}/messages`;
    const initialChat = await post(chatPath, { content: "Please ask the six questions." });
    const initialRun = (await claim()).task;
    expect(initialRun.id).toBe(initialChat.task_id);
    await finish(initialRun.id, round("chat-round"));
    await page.goto(`/${workspace.slug}/chat?session=${sessionId}`, { waitUntil: "domcontentloaded" });

    const assistantRows = page.locator('[data-mc="chat-message"][data-role="assistant"]');
    const chatCard = assistantRows.getByRole("form", { name: "Questions" });
    await expect(chatCard.getByRole("group")).toHaveCount(6, { timeout: 30_000 });
    await answer(chatCard, lettered);
    await chatCard.screenshot({ path: testInfo.outputPath("chat-round.png"), animations: "disabled" });
    const chatSent = page.waitForResponse((response) => response.request().method() === "POST" && response.url().endsWith(chatPath));
    await chatCard.getByRole("button", { name: "Send answers" }).click();
    const chatResponse = await chatSent;
    expect(chatResponse.status()).toBe(201);
    const sent = await chatResponse.json();
    const chatRun = (await claim()).task;
    expect(chatRun).toMatchObject({ id: sent.task_id, agent_id: agentId, chat_message: expect.stringContaining("[other] Keep the official app running") });
    expect(chatRun.chat_message).toContain(`round \`${chatRoundId}\` · source \``);
    const messages = await db.query(
      `SELECT m.id, m.role, t.originator_user_id FROM chat_message m
       JOIN agent_task_queue t ON t.id = m.task_id WHERE m.chat_session_id = $1 AND m.content LIKE 'Multica question answers%'`,
      [sessionId],
    );
    expect(messages.rows).toEqual([{ id: sent.message_id, role: "user", originator_user_id: userId }]);
    await finish(chatRun.id, "Received the six chat answers.");
    await expect(assistantRows.getByText("Received the six chat answers.", { exact: true })).toBeVisible();
    await expect(chatCard.getByText("Answers sent")).toBeVisible();
  } finally {
    await api.cleanup();
    if (sessionId) await db.query("DELETE FROM chat_session WHERE id = $1", [sessionId]);
    if (agentId) await db.query("DELETE FROM agent WHERE id = $1", [agentId]);
    if (runtimeId) await db.query("DELETE FROM agent_runtime WHERE id = $1", [runtimeId]);
    await db.end();
  }
});

import "./env";

import { expect, test } from "@playwright/test";
import pg from "pg";
import { createTestApi } from "./helpers";

// Steering matrices live in the Go handler and composer tests. This browser
// regression covers the real path: a reply in a running agent's thread goes
// into that turn by default, and its receipt follows delivery.
for (const { provider, standalone } of [
  { provider: "codex", standalone: false },
  { provider: "pi", standalone: false },
  { provider: "codex", standalone: true },
]) {
  const title = standalone ? "steers a standalone run from its card"
    : `a reply steers the ${provider} thread agent's running turn and shows its receipt`;
  test(title, async ({ page }, testInfo) => {
    test.setTimeout(120_000);
    const api = await createTestApi();
    const db = new pg.Client(process.env.DATABASE_URL);
    await db.connect();
    let runtimeId: string | undefined;
    let agentId: string | undefined;
    try {
      const workspace = (await api.getWorkspaces())[0]!;
      const user = await db.query<{ id: string }>(`SELECT id FROM "user" WHERE email = $1`, [api.getEmail()]);
      const userId = user.rows[0]!.id;
      const runtime = await db.query<{ id: string }>(
        `INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, device_info, metadata, owner_id, last_seen_at)
         VALUES ($1, 'Steering verification', 'cloud', $3, 'online', 'E2E fixture', '{}'::jsonb, $2, now()) RETURNING id`,
        [workspace.id, userId, provider],
      );
      runtimeId = runtime.rows[0]!.id;
      const agent = await db.query<{ id: string }>(
        `INSERT INTO agent (workspace_id, name, description, instructions, runtime_mode, runtime_config, runtime_id, visibility, permission_mode, max_concurrent_tasks, owner_id)
         VALUES ($1, 'Lambda', '', '', 'cloud', '{}'::jsonb, $2, 'private', 'private', 1, $3) RETURNING id`,
        [workspace.id, runtimeId, userId],
      );
      agentId = agent.rows[0]!.id;
      const issue = await api.createIssue(`Fix the Safari 17 login page (${provider})`);
      const root = await db.query<{ id: string }>(
        `INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content)
         VALUES ($1, $2, 'member', $3, $4) RETURNING id`,
        [workspace.id, issue.id, userId, `[@Lambda](mention://agent/${agentId}) The login page is blank in Safari 17. Find the cause and fix it.`],
      );
      const rootId = root.rows[0]!.id;
      const turn = await db.query<{ id: string }>(
        `INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, trigger_comment_id, delivered_comment_ids, status, dispatched_at, started_at)
         VALUES ($1, $2, $3, $4, array_remove(ARRAY[$4]::uuid[], NULL), 'running', now() - interval '2 minutes', now() - interval '2 minutes') RETURNING id`,
        [agentId, runtimeId, issue.id, standalone ? null : rootId],
      );
      const turnId = turn.rows[0]!.id;
      await db.query(
        `INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability) VALUES ($1, $2, $3, 'task-supplement-v1')`,
        [turnId, workspace.id, issue.id],
      );

      await page.addInitScript((token) => {
        localStorage.setItem("multica_token", token!);
        localStorage.setItem("multica:chat:isOpen", "false");
      }, api.getToken());
      await page.setViewportSize({ width: 1440, height: 1000 });
      await page.goto(`/${workspace.slug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
      await expect(page.locator(`[data-run-id="${turnId}"]`)).toBeVisible({ timeout: 45_000 });

      if (standalone) {
        const card = page.locator(`[data-run-slot-id="${turnId}"]`);
        const steer = card.getByRole("button", { name: "Add to current run" });
        await expect(steer).toBeVisible();
        await card.screenshot({ path: testInfo.outputPath("standalone-run.png") });
        await steer.click();
        const editor = page.locator('[data-mc="comment-composer"] .ProseMirror');
        await expect(editor).toBeFocused();
        await expect(editor).toContainText("Lambda");
        await page.keyboard.type(" Please check the regression test.");
      } else {
        const shell = page.getByTestId("reply-composer-shell").first();
        await expect(shell).toHaveText("Leave a reply...");
        await shell.click();
        const placeholder = "Leave a reply...";
        const editor = page.locator(`.ProseMirror[data-placeholder="${placeholder}"], .ProseMirror:has([data-placeholder="${placeholder}"])`).first();
        await editor.fill("This PR only fixes web; leave the desktop login page alone.");
      }
      const chip = page.getByRole("button", { name: "Lambda trigger: Add to current run" });
      await expect(chip).toBeVisible({ timeout: 15_000 });
      await page.screenshot({ path: testInfo.outputPath("steer-composer.png") });
      await chip.click();
      await expect(page.getByRole("menuitemradio", { name: /Stop and start over/ })).toBeVisible();
      await page.screenshot({ path: testInfo.outputPath("steer-menu.png") });
      await page.keyboard.press("Escape");

      const posted = page.waitForResponse((response) => response.request().method() === "POST" && response.url().endsWith(`/api/issues/${issue.id}/comments`));
      const composer = standalone ? page.locator('[data-mc="comment-composer"]') : page;
      await composer.getByRole("button", { name: "Send", exact: true }).first().click();
      const response = await posted;
      expect(response.status()).toBe(201);
      const reply = await response.json();
      expect(reply.supplements).toEqual([expect.objectContaining({ task_id: turnId, agent_id: agentId, status: "pending" })]);
      const runs = await db.query(`SELECT id FROM agent_task_queue WHERE issue_id = $1`, [issue.id]);
      expect(runs.rows).toHaveLength(1);
      await expect(page.getByText("Waiting for Lambda to read it")).toBeVisible();
      await expect(page.getByText("Added to Lambda's run")).toBeVisible();
      await page.screenshot({ path: testInfo.outputPath("steer-sent.png") });

      await db.query(`UPDATE task_supplement SET status = 'delivered', delivered_at = now() WHERE comment_id = $1`, [reply.id]);
      await page.reload({ waitUntil: "domcontentloaded" });
      await expect(page.getByText("Read by Lambda")).toBeVisible({ timeout: 30_000 });
      await page.screenshot({ path: testInfo.outputPath("steer-delivered.png") });
    } finally {
      await api.cleanup();
      if (agentId) await db.query(`DELETE FROM agent_task_queue WHERE agent_id = $1`, [agentId]);
      if (agentId) await db.query(`DELETE FROM agent WHERE id = $1`, [agentId]);
      if (runtimeId) await db.query(`DELETE FROM agent_runtime WHERE id = $1`, [runtimeId]);
      await db.end();
    }
  });
}

// A comment carrying an attachment steers the running turn. Stays at
// the HTTP layer (auth → upload-file → comment with steer_task_ids + DB
// checks) — same shape as chat-attachments.spec.ts — because the composer's
// steer matrix is covered by the @multica/views component tests and the Go
// handler tests (receipt, metadata, reference injection). This spec is the
// end-to-end contract proof against a real server.
test("a comment with an attachment steers the running turn", async () => {
  test.setTimeout(120_000);
  const api = await createTestApi();
  const db = new pg.Client(process.env.DATABASE_URL);
  await db.connect();
  let runtimeId: string | undefined;
  let agentId: string | undefined;
  let attachmentId: string | undefined;
  let commentId: string | undefined;
  const token = api.getToken();
  try {
    const workspace = (await api.getWorkspaces())[0]!;
    const user = await db.query<{ id: string }>(`SELECT id FROM "user" WHERE email = $1`, [api.getEmail()]);
    const userId = user.rows[0]!.id;
    const runtime = await db.query<{ id: string }>(
      `INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, device_info, metadata, owner_id, last_seen_at)
       VALUES ($1, 'Steering attachment verification', 'cloud', 'codex', 'online', 'E2E fixture', '{}'::jsonb, $2, now()) RETURNING id`,
      [workspace.id, userId],
    );
    runtimeId = runtime.rows[0]!.id;
    const agent = await db.query<{ id: string }>(
      `INSERT INTO agent (workspace_id, name, description, instructions, runtime_mode, runtime_config, runtime_id, visibility, permission_mode, max_concurrent_tasks, owner_id)
       VALUES ($1, 'Lambda', '', '', 'cloud', '{}'::jsonb, $2, 'private', 'private', 1, $3) RETURNING id`,
      [workspace.id, runtimeId, userId],
    );
    agentId = agent.rows[0]!.id;
    const issue = await api.createIssue("Check the attached screenshot (steer)");
    const root = await db.query<{ id: string }>(
      `INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content)
       VALUES ($1, $2, 'member', $3, $4) RETURNING id`,
      [workspace.id, issue.id, userId, `[@Lambda](mention://agent/${agentId}) Compare this build against the reference shot.`],
    );
    const rootId = root.rows[0]!.id;
    const turn = await db.query<{ id: string }>(
      `INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, trigger_comment_id, delivered_comment_ids, status, dispatched_at, started_at)
       VALUES ($1, $2, $3, $4, ARRAY[$4]::uuid[], 'running', now() - interval '2 minutes', now() - interval '2 minutes') RETURNING id`,
      [agentId, runtimeId, issue.id, rootId],
    );
    const turnId = turn.rows[0]!.id;
    await db.query(
      `INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability) VALUES ($1, $2, $3, 'task-supplement-v1')`,
      [turnId, workspace.id, issue.id],
    );

    // Upload the screenshot as an unbound workspace attachment.
    const pngBytes = Buffer.from([
      0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, // PNG signature
      0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52, // IHDR
    ]);
    const form = new FormData();
    form.append("file", new Blob([new Uint8Array(pngBytes)], { type: "image/png" }), "steer-shot.png");
    const upload = await fetch(
      `${process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`}/api/upload-file`,
      {
        method: "POST",
        body: form,
        headers: { Authorization: `Bearer ${token}`, "X-Workspace-Slug": workspace.slug },
      },
    );
    expect(upload.status).toBe(200);
    attachmentId = ((await upload.json()) as { id: string }).id;

    // The steer request must now be accepted WITH the attachment bound.
    const posted = await fetch(
      `${process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`}/api/issues/${issue.id}/comments`,
      {
        method: "POST",
        headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json", "X-Workspace-Slug": workspace.slug },
        body: JSON.stringify({
          content: `[@Lambda](mention://agent/${agentId}) the footer is off by 4px — see the shot`,
          attachment_ids: [attachmentId],
          steer_task_ids: [turnId],
          parent_id: rootId,
        }),
      },
    );
    expect(posted.status).toBe(201);
    const reply = (await posted.json()) as {
      id: string;
      supplements: { task_id: string; status: string }[];
      attachments: { id: string }[];
    };
    commentId = reply.id;
    expect(reply.supplements).toEqual([expect.objectContaining({ task_id: turnId, agent_id: agentId, status: "pending" })]);
    expect(reply.attachments).toHaveLength(1);
    const bound = await db.query(`SELECT comment_id FROM attachment WHERE id = $1`, [attachmentId]);
    expect(bound.rows[0]?.comment_id).toBe(reply.id);
    // One running turn stays; the comment did not become a follow-up run.
    const runs = await db.query(`SELECT id FROM agent_task_queue WHERE issue_id = $1`, [issue.id]);
    expect(runs.rows).toHaveLength(1);
    const claimable = await db.query(
      `SELECT status FROM task_supplement WHERE task_id = $1 AND comment_id = $2`,
      [turnId, reply.id],
    );
    expect(claimable.rows[0]?.status).toBe("pending");
  } finally {
    if (commentId) await db.query(`DELETE FROM comment WHERE id = $1`, [commentId]);
    if (attachmentId) await db.query(`DELETE FROM attachment WHERE id = $1`, [attachmentId]);
    await api.cleanup();
    if (agentId) await db.query(`DELETE FROM agent_task_queue WHERE agent_id = $1`, [agentId]);
    if (agentId) await db.query(`DELETE FROM agent WHERE id = $1`, [agentId]);
    if (runtimeId) await db.query(`DELETE FROM agent_runtime WHERE id = $1`, [runtimeId]);
    await db.end();
  }
});

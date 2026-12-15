import { test, expect } from "@playwright/test";
import pg from "pg";
import { createTestApi } from "./helpers";

// A completed run the model's safety classifier
// interrupted shows its warning in the issue execution log and in the Runs
// dialog. Set RUN_WARNING_SCREENSHOT_DIR to also save screenshots of both.
test("completed run shows its safety classifier warning", async ({ page }) => {
  const api = await createTestApi();
  const db = new pg.Client(process.env.DATABASE_URL);
  await db.connect();
  let runtimeId = "";
  let agentId = "";
  const shots = process.env.RUN_WARNING_SCREENSHOT_DIR;
  try {
    const workspace = (await api.getWorkspaces())[0]!;
    const userId = (await db.query('SELECT id FROM "user" WHERE email=$1', [api.getEmail()])).rows[0].id;
    const issue = await api.createIssue("Run warning");
    runtimeId = (await db.query(`
      INSERT INTO agent_runtime (workspace_id,name,runtime_mode,provider,status,device_info,metadata,owner_id)
      VALUES ($1,'Run warning runtime','cloud','test','offline','Test','{}',$2) RETURNING id
    `, [workspace.id, userId])).rows[0].id;
    agentId = (await db.query(`
      INSERT INTO agent (workspace_id,name,description,instructions,runtime_mode,runtime_config,runtime_id,visibility,permission_mode,max_concurrent_tasks,owner_id)
      VALUES ($1,'Run warning agent','','','cloud','{}',$2,'private','private',1,$3) RETURNING id
    `, [workspace.id, runtimeId, userId])).rows[0].id;
    await db.query(`
      INSERT INTO agent_task_queue (agent_id,runtime_id,issue_id,status,result,started_at,completed_at)
      VALUES ($1,$2,$3,'completed',$4,now()-interval '2 minutes',now())
    `, [agentId, runtimeId, issue.id, JSON.stringify({
      output: "Could not post the report.",
      warnings: [{ code: "safeguards_interrupted", category: "frontier_llm", stops: 1, tool_calls_not_run: 1 }],
    })]);

    await page.setViewportSize({ width: 1440, height: 900 });
    await page.addInitScript((token) => {
      localStorage.setItem("multica_token", token!);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.goto(`/${workspace.slug}/issues/${issue.identifier}`);

    const label = "Stopped by the model's safety classifier (frontier_llm); the result may be incomplete";
    const sidebarReason = page.getByText(label);
    await expect(sidebarReason).toBeVisible();
    if (shots) {
      await sidebarReason.scrollIntoViewIfNeeded();
      await page.screenshot({ path: `${shots}/execution-log.png` });
    }

    await page.getByRole("button", { name: /^Open timeline/ }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog.getByLabel(label)).toBeVisible();
    if (shots) {
      await dialog.getByLabel(label).hover();
      await page.screenshot({ path: `${shots}/runs-dialog.png` });
    }
  } finally {
    await api.cleanup();
    if (agentId) await db.query("DELETE FROM agent_task_queue WHERE agent_id=$1", [agentId]);
    if (agentId) await db.query("DELETE FROM agent WHERE id=$1", [agentId]);
    if (runtimeId) await db.query("DELETE FROM agent_runtime WHERE id=$1", [runtimeId]);
    await db.end();
  }
});

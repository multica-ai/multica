/**
 * E2E: chat attachment upload + send back-fills the message link.
 *
 * The upload contract stays at the HTTP layer (auth → upload-file → send-chat-message → DB
 * check) so the test doesn't depend on a real agent runtime being online.
 * The UI wiring is covered by `chat-input.test.tsx` in @multica/views; this
 * spec is the end-to-end contract proof: the backend really does persist
 * chat_session_id at upload and back-fill chat_message_id at send. A separate
 * browser test uses the same chat fixture to exercise attachment previews.
 */
import "./env";
import { test, expect } from "@playwright/test";
import pg from "pg";
import { createTestApi, skipProjectsIntro } from "./helpers";
import type { TestApiClient } from "./fixtures";

const API_BASE =
  process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`;
const DATABASE_URL =
  process.env.DATABASE_URL ?? "postgres://multica:multica@localhost:5432/multica?sslmode=disable";

interface UploadRow {
  id: string;
  url: string;
  chat_session_id: string | null;
  chat_message_id: string | null;
}

async function authedFetch(api: TestApiClient, path: string, init?: RequestInit) {
  const token = api.getToken();
  if (!token) throw new Error("test api client not logged in");
  const headers: Record<string, string> = {
    Authorization: `Bearer ${token}`,
    ...((init?.headers as Record<string, string>) ?? {}),
  };
  return fetch(`${API_BASE}${path}`, { ...init, headers });
}

test.describe("Chat attachments", () => {
  let api: TestApiClient;
  let pgClient: pg.Client | null = null;
  let createdSessionId: string | null = null;
  let createdAgentId: string | null = null;
  let createdRuntimeId: string | null = null;

  test.beforeEach(async () => {
    api = await createTestApi();
    pgClient = new pg.Client(DATABASE_URL);
    await pgClient.connect();
  });

  test.afterEach(async () => {
    try {
      if (pgClient) {
        if (createdSessionId) {
          await pgClient.query(`DELETE FROM chat_session WHERE id = $1`, [createdSessionId]);
        }
        if (createdAgentId) {
          await pgClient.query(`DELETE FROM agent WHERE id = $1`, [createdAgentId]);
        }
        if (createdRuntimeId) {
          await pgClient.query(`DELETE FROM agent_runtime WHERE id = $1`, [createdRuntimeId]);
        }
      }
    } finally {
      if (pgClient) await pgClient.end();
      pgClient = null;
      createdSessionId = null;
      createdAgentId = null;
      createdRuntimeId = null;
      await api.cleanup();
    }
  });

  async function seedSession() {
    expect(pgClient).not.toBeNull();
    const pgc = pgClient!;

    // Resolve the workspace + caller so we can seed an agent/runtime/session
    // directly via SQL. Going through the HTTP API would require modelling
    // local-daemon ownership which isn't needed for this contract test.
    const workspaces = await api.getWorkspaces();
    const ws = workspaces[0]!;
    api.setWorkspaceSlug(ws.slug);
    api.setWorkspaceId(ws.id);

    const userRow = await pgc.query(
      `SELECT id FROM "user" WHERE email = $1 LIMIT 1`,
      [api.getEmail()],
    );
    if (userRow.rows.length === 0) throw new Error("e2e user missing");
    const userId = userRow.rows[0].id as string;

    // Seed runtime + agent + chat_session.
    const runtimeIns = await pgc.query(
      `INSERT INTO agent_runtime (
         workspace_id, daemon_id, name, runtime_mode, provider, status,
         device_info, metadata, last_seen_at
       )
       VALUES ($1, NULL, $2, 'cloud', $3, 'online', $4, '{}'::jsonb, now())
       RETURNING id`,
      [ws.id, `e2e chat runtime ${Date.now()}`, "e2e_chat_runtime", "E2E chat runtime"],
    );
    createdRuntimeId = runtimeIns.rows[0].id as string;

    const agentIns = await pgc.query(
      `INSERT INTO agent (
         workspace_id, name, description, runtime_mode, runtime_config,
         runtime_id, visibility, max_concurrent_tasks, owner_id
       )
       VALUES ($1, $2, '', 'cloud', '{}'::jsonb, $3, 'workspace', 1, $4)
       RETURNING id`,
      [ws.id, `E2E Chat Agent ${Date.now()}`, createdRuntimeId, userId],
    );
    createdAgentId = agentIns.rows[0].id as string;

    const sessionIns = await pgc.query(
      `INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, status, explicitly_created_at)
       VALUES ($1, $2, $3, 'E2E Chat Attachment Session', 'active', now())
       RETURNING id`,
      [ws.id, createdAgentId, userId],
    );
    createdSessionId = sessionIns.rows[0].id as string;
    return { ws, pgc, sessionId: createdSessionId };
  }

  test("a Chat image shares the draft and a document returns to the linked issue in either order", async ({ page, baseURL }) => {
    const local = (url: string) => ["localhost", "127.0.0.1", "[::1]"].includes(new URL(url).hostname);
    test.skip(!local(baseURL!) || !local(API_BASE), "Isolated local fixtures only");
    const { ws, pgc, sessionId } = await seedSession();
    const issue = await api.createIssue("Review the queue chart");
    const mention = `[${issue.identifier}](mention://issue/${issue.id})`;
    await page.route("**/queue-preview.svg", (route) => route.fulfill({
      contentType: "image/svg+xml",
      body: '<svg xmlns="http://www.w3.org/2000/svg" width="480" height="300"><rect width="480" height="300" fill="silver"/></svg>',
    }));
    const form = new FormData();
    form.append("file", new Blob(["# Queue report"], { type: "text/markdown" }), "queue.md");
    form.append("chat_session_id", sessionId);
    const upload = await authedFetch(api, "/api/upload-file", {
      method: "POST", body: form, headers: { "X-Workspace-Slug": ws.slug },
    });
    expect(upload.ok).toBeTruthy();
    const report = await upload.json();
    const message = await pgc.query(
      "INSERT INTO chat_message (chat_session_id, role, content) VALUES ($1, 'user', $2) RETURNING id",
      [sessionId, `${mention}\n\n![Queue chart](${baseURL}/queue-preview.svg)\n\n!file[queue.md](${report.markdown_url})`],
    );
    await pgc.query("UPDATE attachment SET chat_message_id = $1 WHERE id = $2", [message.rows[0].id, report.id]);
    await page.addInitScript((token) => localStorage.setItem("multica_token", token), api.getToken()!);
    await skipProjectsIntro(page, api.getToken());
    await page.setViewportSize({ width: 1480, height: 900 });
    await page.goto(`/${ws.slug}/chat?session=${sessionId}`);
    const chart = page.getByRole("img", { name: "Queue chart" });
    const draft = page.locator("[data-mc=chat-input] .ProseMirror[contenteditable=true]").first();
    await draft.fill("Check the peak");
    await chart.click({ timeout: 30000 });
    const image = page.getByRole("dialog", { name: "Queue chart" });
    await image.getByRole("button", { name: "Write a reply" }).click();
    await expect(image.locator(".ProseMirror[contenteditable=true]")).toHaveText("Check the peak");
    await draft.press("End");
    await page.keyboard.type(" again");
    await draft.press("Escape");
    await expect(image).toBeHidden();
    await expect(draft).toHaveText("Check the peak again");

    const viewer = page.getByRole("region", { name: "queue.md" });
    const preview = page.getByRole("button", { name: "Preview", exact: true }).first();
    const peek = page.locator("[data-issue-peek]");
    const openIssue = () => page.getByText(issue.identifier, { exact: true }).first().click({ modifiers: ["Shift"] });
    await preview.click();
    await expect(viewer).toBeVisible();
    await openIssue();
    await peek.getByRole("button", { name: "Back to queue.md" }).click();
    await expect(peek).toBeHidden();
    await viewer.getByRole("separator", { name: "Resize preview" }).hover();
    await viewer.getByRole("button", { name: "Close", exact: true }).click();
    await expect(viewer).toBeHidden();
    await openIssue();
    await expect(peek).toBeVisible();
    await preview.click();
    const back = viewer.getByRole("button", { name: `Back to ${issue.identifier}` });
    await expect(back).toBeVisible();
    await page.getByRole("button", { name: "Toggle right sidebar" }).first().click();
    await expect(page.locator('[role="region"][aria-label="queue.md"]')).toHaveAttribute("inert", "");
    await page.keyboard.press("ControlOrMeta+/");
    await back.click();
    await expect(viewer).toBeHidden();
    await expect(peek).toBeVisible();
    await expect(draft).toHaveText("Check the peak again");

    // A fullscreen image owns Escape even while the linked task is visible.
    await chart.click();
    await expect(image).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(image).toBeHidden();
    await expect(peek).toBeVisible();

    await chart.click();
    await image.getByRole("button", { name: "Write a reply" }).click();
    const sent = page.waitForResponse((response) =>
      response.url().endsWith(`/api/chat/sessions/${sessionId}/messages`) && response.request().method() === "POST",
    );
    await image.getByRole("button", { name: "Send", exact: true }).click();
    const response = await sent;
    expect(response.ok()).toBe(true);
    const body = response.request().postDataJSON();
    expect(body.content).toBe("Check the peak again");
    expect(body.attachment_ids ?? []).toEqual([]);
    await expect(image).toBeHidden();
    await expect(peek).toBeVisible();
  });

  test("chat tiles load thumbnails while the answer and the viewer keep original pixels", async ({ page, baseURL }) => {
    const local = (url: string) => ["localhost", "127.0.0.1", "[::1]"].includes(new URL(url).hostname);
    test.skip(!local(baseURL!) || !local(API_BASE), "Isolated local fixtures only");
    const { ws, pgc, sessionId } = await seedSession();
    const image = await page.evaluate(() => {
      const canvas = document.createElement("canvas");
      canvas.width = 2880;
      canvas.height = 1800;
      const ctx = canvas.getContext("2d")!;
      ctx.fillRect(0, 0, 1440, 900);
      return canvas.toDataURL().split(",")[1]!;
    });
    const upload = async (filename: string) => {
      const form = new FormData();
      form.append("file", new Blob([Buffer.from(image, "base64")], { type: "image/png" }), filename);
      form.append("chat_session_id", sessionId);
      const response = await authedFetch(api, "/api/upload-file", {
        method: "POST", body: form, headers: { "X-Workspace-Slug": ws.slug },
      });
      expect(response.ok).toBeTruthy();
      return response.json() as Promise<{ id: string; markdown_url: string }>;
    };
    const tile = await upload("overview.png");
    const detail = await upload("detail.png");
    for (const [role, content, file] of [
      ["user", "Check this chart", tile],
      ["assistant", `![Details](${detail.markdown_url})`, detail],
    ] as const) {
      const message = await pgc.query(
        "INSERT INTO chat_message (chat_session_id, role, content) VALUES ($1, $2, $3) RETURNING id",
        [sessionId, role, content],
      );
      await pgc.query("UPDATE attachment SET chat_message_id = $1 WHERE id = $2", [message.rows[0].id, file.id]);
    }

    // Same-origin image requests use the session cookie, just as on a signed-in page.
    await page.context().addCookies([
      { name: "multica_auth", value: api.getToken()!, httpOnly: true, url: baseURL! },
      { name: "multica_logged_in", value: "1", url: baseURL! },
    ]);
    const requests: string[] = [];
    page.on("request", (request) => requests.push(new URL(request.url()).pathname));
    await page.addInitScript((token) => localStorage.setItem("multica_token", token), api.getToken()!);
    await skipProjectsIntro(page, api.getToken());
    await page.goto(`/${ws.slug}/chat?session=${sessionId}`);
    const small = page.locator('[data-slot="user-message-media"] img');
    await expect(small).toBeVisible();
    await expect(page.getByRole("img", { name: "Details" })).toHaveJSProperty("naturalWidth", 2880);
    await expect.poll(() => small.evaluate((el: HTMLImageElement) => el.naturalWidth)).toBeGreaterThan(0);
    expect(requests).toContain(`/api/attachments/${tile.id}/thumbnail`);
    expect(requests).not.toContain(`/api/attachments/${tile.id}/download`);
    expect(requests).not.toContain(`/api/attachments/${detail.id}/thumbnail`);
    await small.click();
    await expect(page.getByRole("dialog").locator("img").first()).toHaveJSProperty("naturalWidth", 2880);
  });

  test("upload-file binds attachment to the chat_session; send back-fills chat_message_id", async () => {
    const { ws, pgc, sessionId } = await seedSession();

    // 1. Upload a small PNG against the chat session.
    const pngBytes = Buffer.from([
      0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, // PNG signature
      0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52, // IHDR
    ]);
    const form = new FormData();
    form.append("file", new Blob([new Uint8Array(pngBytes)], { type: "image/png" }), "e2e.png");
    form.append("chat_session_id", sessionId);
    const uploadRes = await authedFetch(api, "/api/upload-file", {
      method: "POST",
      body: form,
      headers: { "X-Workspace-Slug": ws.slug },
    });
    expect(uploadRes.status).toBe(200);
    const uploaded = (await uploadRes.json()) as UploadRow;
    expect(uploaded.chat_session_id).toBe(sessionId);
    expect(uploaded.chat_message_id).toBeNull();
    expect(uploaded.url).toBeTruthy();

    // 2. Send a chat message that references the attachment.
    const sendRes = await authedFetch(api, `/api/chat/sessions/${sessionId}/messages`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-Workspace-Slug": ws.slug,
      },
      body: JSON.stringify({
        content: `look at this ![](${uploaded.url})`,
        attachment_ids: [uploaded.id],
      }),
    });
    expect(sendRes.status).toBe(201);
    const sendBody = (await sendRes.json()) as { message_id: string; task_id: string };
    expect(sendBody.message_id).toBeTruthy();

    // 3. DB check: the attachment row's chat_message_id matches the new message.
    const after = await pgc.query<{ chat_message_id: string | null }>(
      `SELECT chat_message_id::text FROM attachment WHERE id = $1`,
      [uploaded.id],
    );
    expect(after.rows[0]?.chat_message_id).toBe(sendBody.message_id);

    // 4. Clean up the attachment we created (chat_session cascade handles the
    //    rest in afterEach via chat_session row deletion).
    await pgc.query(`DELETE FROM attachment WHERE id = $1`, [uploaded.id]);
  });
});

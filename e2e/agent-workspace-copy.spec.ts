import { expect, test } from "@playwright/test";
import { API_BASE, TestApiClient } from "./fixtures";

test("copy an agent into a different workspace with a new runtime", async ({ page, request }) => {
  const api = new TestApiClient();
  const run = Date.now().toString(36);
  await api.login(`copy-${run}@multica.ai`, "Workspace Copy");
  const source = await api.ensureWorkspace("Engineering", "engineering-" + run);
  await api.markUserOnboarded();
  const token = api.getToken();
  if (!token) throw new Error("Missing test token");
  const headers = { Authorization: "Bearer " + token };
  const destination = await request.post(API_BASE + "/api/workspaces", {
    headers, data: { name: "Design", slug: "design-" + run },
  });
  expect(destination.ok(), await destination.text()).toBeTruthy();
  const target = await destination.json();
  try {
    const runtime = await api.seedRuntime("Source Mac");
    api.setWorkspaceId(target.id);
    const otherRuntime = await api.seedRuntime("Destination Mac");
    const original = await request.post(API_BASE + "/api/agents", {
      headers: { ...headers, "X-Workspace-ID": source.id },
      data: { name: "Reviewer", instructions: "Read the diff", runtime_id: runtime },
    });
    expect(original.ok(), await original.text()).toBeTruthy();
    await page.addInitScript((value) => {
      localStorage.setItem("multica_token", value);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, token);
    await page.goto("/" + source.slug + "/agents", { waitUntil: "domcontentloaded" });
    await page.getByText("Reviewer", { exact: true }).first().hover({ timeout: 40000 });
    await page.getByRole("button", { name: "Row actions" }).first().click();
    await page.getByText("Copy to workspace...", { exact: true }).hover({ timeout: 8000 });
    const choice = page.getByRole("menuitem", { name: "Design" });
    await expect(choice).toBeVisible();
    await test.info().attach("workspace-menu", {
      body: await page.screenshot({ animations: "disabled" }), contentType: "image/png",
    });
    await choice.click();
    await expect(page).toHaveURL(new RegExp("/" + target.slug + "/agents/new/manual"), { timeout: 15000 });
    await expect(page.getByRole("textbox", { name: "Name", exact: true })).toHaveValue("Reviewer");
    await expect(page.getByText("Engineering → Design", { exact: true })).toBeVisible();
    await test.info().attach("copy-preview", {
      body: await page.screenshot({ animations: "disabled" }), contentType: "image/png",
    });
    await page.getByRole("button", { name: "Select a runtime first", disabled: false }).click({ timeout: 8000 });
    await page.getByRole("button", { name: /Destination Mac/ }).click({ timeout: 8000 });
    const result = page.waitForResponse((r) => r.url().includes("/copy-to-workspace") && r.request().method() === "POST");
    await page.getByRole("button", { name: "Create agent", exact: true }).click({ timeout: 8000 });
    const response = await result;
    expect(response.status(), await response.text()).toBe(201);
    const copy = await response.json();
    expect(copy).toMatchObject({
      name: "Reviewer", instructions: "Read the diff", workspace_id: target.id,
      runtime_id: otherRuntime, permission_mode: "private",
    });
    await expect(page).toHaveURL(new RegExp("/" + target.slug + "/agents/new/done/" + copy.id));
  } finally {
    for (const ws of [target, source]) {
      api.setWorkspaceId(ws.id);
      api.setWorkspaceSlug(ws.slug);
      await api.deleteWorkspace();
    }
  }
});

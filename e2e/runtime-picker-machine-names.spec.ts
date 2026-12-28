import "./env";

import { expect, test, type Page } from "@playwright/test";
import pg from "pg";
import { TestApiClient } from "./fixtures";

/**
 * MUL-12185: the agent settings runtime picker cuts off long machine names.
 * The full name must be readable on demand, and must not pop up by itself when
 * the picker opens. Both depend on real layout and on which control the
 * browser considers keyboard-focused, so jsdom cannot cover them.
 */
const PRIMARY = "build-server-frankfurt-linux-arm64-primary-rack-0001";
const STANDBY = "build-server-frankfurt-linux-arm64-standby-rack-0002";
const SHORT = "laptop";
const OWNER = "Maximiliana Featherstonehaugh-Cholmondeley of the Frankfurt Platform Team";

const tooltip = (page: Page) => page.locator("[data-slot=tooltip-content][data-open]");

test("shows cut-off machine names on hover and keyboard focus only", async ({ page }) => {
  const api = new TestApiClient();
  const run = `${Date.now()}-${process.pid}`;
  await api.login(`runtime-picker-${run}@localhost`, OWNER);
  const workspace = await api.ensureWorkspace("Runtime picker", `runtime-picker-${run}`);
  await api.markUserOnboarded();
  const db = new pg.Client(process.env.DATABASE_URL);
  await db.connect();
  try {
    await api.seedRuntime(`Claude (${PRIMARY})`);
    await api.seedRuntime(`Claude (${SHORT})`);
    const standbyId = await api.seedRuntime(`Claude (${STANDBY})`);
    await api.seedRuntime(`Codex (${STANDBY})`);
    const agent = await db.query<{ id: string }>(
      `INSERT INTO agent (workspace_id, name, description, instructions, runtime_mode, runtime_config, runtime_id, visibility, permission_mode, max_concurrent_tasks, owner_id)
       SELECT $1, 'Picker agent', '', '', 'local', '{}'::jsonb, $2, 'private', 'private', 1, id FROM "user" WHERE email = $3 RETURNING id`,
      [workspace.id, standbyId, api.getEmail()],
    );
    await page.addInitScript((token) => {
      localStorage.setItem("multica_token", token!);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.goto(`/${workspace.slug}/agents/${agent.rows[0]!.id}?tab=settings`);

    const field = page.getByRole("button", { name: new RegExp(STANDBY) }).last();
    const back = page.getByRole("button", { name: "Back to machines" });
    await expect(field).toBeVisible({ timeout: 30_000 });

    // Opened by mouse: the header takes focus but its name stays quiet.
    await field.click();
    await expect(back).toBeFocused();
    await page.waitForTimeout(800);
    await expect(tooltip(page)).toHaveCount(0);

    await back.hover();
    await expect(tooltip(page)).toHaveText(STANDBY);

    // Machine rows: the long name opens on hover, the short one never does,
    // even though its owner's name is cut off.
    await back.click();
    await page.getByRole("button", { name: new RegExp(`^${PRIMARY}`) }).hover();
    await expect(tooltip(page)).toHaveText(PRIMARY);
    const shortRow = page.getByRole("button", { name: new RegExp(`^${SHORT}`) });
    expect(
      await shortRow.getByText(OWNER).evaluate((el) => el.scrollWidth > el.clientWidth),
    ).toBe(true);
    await shortRow.hover();
    await page.waitForTimeout(800);
    await expect(tooltip(page)).toHaveCount(0);

    // Opened by keyboard: the focused header shows its full name.
    await page.keyboard.press("Escape");
    await expect(page.locator("[data-slot=popover-content]")).toHaveCount(0);
    await page.mouse.move(0, 0);
    await field.focus();
    await page.keyboard.press("Enter");
    await expect(back).toBeFocused();
    await expect(tooltip(page)).toHaveText(STANDBY);

    // Arrow keys through the machine list.
    await page.keyboard.press("Enter");
    await expect(back).toHaveCount(0);
    await expect(page.locator("[data-slot=popover-content]")).toBeFocused();
    // The popover focuses itself again on the next frame; let that pass.
    await page.evaluate(
      () => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))),
    );
    const shown = new Set<string>();
    for (let i = 0; i < 3; i++) {
      await page.keyboard.press("ArrowDown");
      const row = page.locator("[data-picker-item]:focus");
      await expect(row).toHaveCount(1);
      const name = await row.locator("[data-machine-name]").innerText();
      if (name === SHORT) await expect(tooltip(page)).toHaveCount(0);
      else await expect(tooltip(page)).toHaveText(name);
      shown.add(name);
    }
    expect(shown).toEqual(new Set([PRIMARY, STANDBY, SHORT]));
  } finally {
    await db.end();
    await api.deleteWorkspace();
  }
});

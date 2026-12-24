import { expect, test, type Page } from "@playwright/test";
import { loginAsDefault } from "./helpers";

async function openSkillsPage(page: Page, slug: string) {
  await page.goto(`/${slug}/skills`, { waitUntil: "domcontentloaded" });
  await expect(page.locator('[data-mc="page-header"]')).toBeVisible({
    timeout: 15000,
  });
}

test("end-to-end custom skill grouping: create, assign, filter, reorder, delete, and reload persistence", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1360, height: 900 });
  await page.emulateMedia({ reducedMotion: "reduce" });

  const consoleErrors: string[] = [];
  const failedResponses: string[] = [];
  page.on("console", (msg) => {
    if (msg.type() === "error") consoleErrors.push(msg.text());
  });
  page.on("response", (res) => {
    if (res.url().includes("/api/") && res.status() >= 400) {
      failedResponses.push(`${res.status()} ${res.request().method()} ${res.url()}`);
    }
  });

  const slug = await loginAsDefault(page);
  await openSkillsPage(page, slug);

  // 1. Create two custom skill groups via the header "New skill" menu -> "New group".
  const header = page.locator('[data-mc="page-header"]');
  await header.getByRole("button", { name: "New skill" }).click();
  await page.getByRole("menuitem", { name: /^New group/ }).click();
  const groupDialog = page.getByRole("dialog", { name: "New skill group" });
  await expect(groupDialog).toBeVisible();
  await groupDialog.getByLabel("Name").fill("Code Review");
  await groupDialog
    .getByLabel("Description (optional)")
    .fill("PR checklists and static review guides");
  await groupDialog.getByRole("button", { name: "Create group" }).click();
  await expect(groupDialog).toHaveCount(0);

  await expect(page.getByRole("button", { name: /^Code Review/ })).toBeVisible();

  await header.getByRole("button", { name: "New skill" }).click();
  await page.getByRole("menuitem", { name: /^New group/ }).click();
  const secondGroupDialog = page.getByRole("dialog", { name: "New skill group" });
  await secondGroupDialog.getByLabel("Name").fill("Release & Ops");
  await secondGroupDialog
    .getByLabel("Description (optional)")
    .fill("Deployment and release workflows");
  await secondGroupDialog.getByRole("button", { name: "Create group" }).click();
  await expect(secondGroupDialog).toHaveCount(0);
  await expect(page.getByRole("button", { name: /^Release & Ops/ })).toBeVisible();

  // 2. Create a skill directly into "Code Review" via its group header "+" button.
  await page.getByRole("button", { name: "New skill in Code Review" }).click();
  await page.getByRole("menuitem", { name: /^Create manually/ }).click();
  const createDialog = page.getByRole("dialog", { name: "Create manually" });
  await expect(createDialog).toBeVisible();
  // Group field should be pre-selected with "Code Review".
  await expect(createDialog.getByRole("button", { name: "Code Review" })).toBeVisible();
  await createDialog.getByLabel("Name").fill("pr-reviewer");
  await createDialog.getByLabel("Description").fill("Structured pull request review checklist");
  await createDialog.getByRole("button", { name: "Create skill" }).click();

  // Should navigate to the skill detail page with Group = "Code Review".
  await expect(page).toHaveURL(new RegExp(`/${slug}/skills/[0-9a-f-]+`), {
    timeout: 25000,
  });
  await expect(page.getByRole("button", { name: "Code Review" })).toBeVisible({ timeout: 15000 });

  // 3. Create three ungrouped skills via the header menu.
  for (const [name, desc] of [
    ["changelog-builder", "Generate categorized release notes from commits"],
    ["env-bootstrap", "Configure local development environment variables"],
    ["style-audit", "Verify token and accessibility compliance"],
  ] as const) {
    await openSkillsPage(page, slug);
    await page.locator('[data-mc="page-header"]').getByRole("button", { name: "New skill" }).click();
    await page.getByRole("menuitem", { name: /^Create manually/ }).click();
    const dlg = page.getByRole("dialog", { name: "Create manually" });
    await dlg.getByLabel("Name").fill(name);
    await dlg.getByLabel("Description").fill(desc);
    await dlg.getByRole("button", { name: "Create skill" }).click();
    await expect(page).toHaveURL(new RegExp(`/${slug}/skills/[0-9a-f-]+`), {
      timeout: 15000,
    });
  }

  await openSkillsPage(page, slug);

  // Verify group bands + Ungrouped band and counts.
  const codeReviewBand = page.getByRole("button", { name: /^Code Review/ });
  const releaseOpsBand = page.getByRole("button", { name: /^Release & Ops/ });
  const ungroupedBand = page.getByRole("button", { name: /^Ungrouped/ });
  await expect(codeReviewBand).toBeVisible();
  await expect(releaseOpsBand).toBeVisible();
  await expect(ungroupedBand).toBeVisible();
  await expect(codeReviewBand).toContainText("1");
  await expect(releaseOpsBand).toContainText("0");
  await expect(ungroupedBand).toContainText("3");

  // 4. Collapsible group band behavior.
  await expect(page.getByText("pr-reviewer")).toBeVisible();
  await codeReviewBand.click();
  await expect(codeReviewBand).toHaveAttribute("aria-expanded", "false");
  await expect(page.getByText("pr-reviewer")).not.toBeVisible();
  await codeReviewBand.click();
  await expect(codeReviewBand).toHaveAttribute("aria-expanded", "true");
  await expect(page.getByText("pr-reviewer")).toBeVisible();

  // 5. Single-row action menu: move "changelog-builder" into "Release & Ops".
  const changelogRow = page.getByRole("row").filter({ hasText: "changelog-builder" });
  await changelogRow.hover();
  await changelogRow.getByRole("button", { name: "Actions" }).click();
  await page.getByRole("menuitem", { name: "Move to group" }).hover();
  await page.getByRole("menuitem", { name: "Release & Ops" }).click();
  await expect(releaseOpsBand).toContainText("1");
  await expect(ungroupedBand).toContainText("2");

  // 6. Batch toolbar: select "env-bootstrap" & "style-audit" and create/assign to "Onboarding" inline.
  const envRow = page.getByRole("row").filter({ hasText: "env-bootstrap" });
  const styleRow = page.getByRole("row").filter({ hasText: "style-audit" });
  await envRow.getByRole("checkbox", { name: "Select row" }).first().click();
  await styleRow.getByRole("checkbox", { name: "Select row" }).first().click();

  await page.getByRole("button", { name: "Move to group" }).click();
  const groupSearch = page.getByPlaceholder("Search or create group...");
  await expect(groupSearch).toBeVisible();
  await groupSearch.fill("Onboarding");
  await page.getByRole("button", { name: 'Create "Onboarding"' }).click();

  const onboardingBand = page.getByRole("button", { name: /^Onboarding/ });
  await expect(onboardingBand).toBeVisible();
  await expect(onboardingBand).toContainText("2");
  await expect(ungroupedBand).toHaveCount(0);

  // 7. Properties panel on skill detail page: move "env-bootstrap" from Onboarding -> Release & Ops (instant save).
  await page.getByRole("row").filter({ hasText: "env-bootstrap" }).getByText("env-bootstrap").click();
  await expect(page).toHaveURL(new RegExp(`/${slug}/skills/[0-9a-f-]+`));
  await page.getByRole("button", { name: "Onboarding" }).click();
  await page.getByRole("button", { name: "Release & Ops" }).click();
  await expect(page.getByRole("button", { name: "Release & Ops" })).toBeVisible();
  // Reload detail page to confirm instant persistence without clicking Save.
  await page.reload({ waitUntil: "domcontentloaded" });
  await expect(page.getByRole("button", { name: "Release & Ops" })).toBeVisible({ timeout: 10000 });

  await openSkillsPage(page, slug);
  await expect(page.getByRole("button", { name: /^Release & Ops/ })).toContainText("2");
  await expect(page.getByRole("button", { name: /^Onboarding/ })).toContainText("1");

  // 8. Display menu grouping toggle: Group -> None -> Group.
  await page.getByRole("button", { name: "Display" }).click();
  await page.getByRole("button", { name: "Group", exact: true }).click();
  await page.getByRole("menuitemradio", { name: "None", exact: true }).click();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("button", { name: /^Code Review/ })).toHaveCount(0);
  await expect(page.getByText("pr-reviewer")).toBeVisible();
  await expect(page.getByText("changelog-builder")).toBeVisible();

  await page.getByRole("button", { name: "Display" }).click();
  await page.getByRole("button", { name: "None", exact: true }).click();
  await page.getByRole("menuitemradio", { name: "Group", exact: true }).click();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("button", { name: /^Code Review/ })).toBeVisible();

  // 9. Filter menu: filter by "Release & Ops", verify only its skills show, then reset.
  await page.getByRole("button", { name: /^Filter/ }).click();
  await page.getByRole("menuitem", { name: /^Group/ }).click();
  await page.getByRole("menuitemcheckbox", { name: /Release & Ops/ }).click();
  await page.keyboard.press("Escape");
  await page.keyboard.press("Escape");
  await expect(page.getByRole("menu")).toHaveCount(0);
  await expect(page.getByText("changelog-builder")).toBeVisible();
  await expect(page.getByText("env-bootstrap")).toBeVisible();
  await expect(page.getByText("pr-reviewer")).toHaveCount(0);
  await expect(page.getByRole("button", { name: /^Code Review/ })).toHaveCount(0);

  await page.getByRole("button", { name: "Reset" }).click();
  await expect(page.getByText("pr-reviewer")).toBeVisible();

  // 10. Rename "Onboarding" -> "Team Onboarding" and reorder it to the top.
  const onboardingHeader = page.getByRole("row").filter({ hasText: /^Onboarding/ });
  await onboardingHeader.getByRole("button", { name: "Group actions" }).click();
  await page.getByRole("menuitem", { name: "Edit group..." }).click();
  const editDialog = page.getByRole("dialog", { name: "Edit skill group" });
  await editDialog.getByLabel("Name").fill("Team Onboarding");
  await editDialog.getByRole("button", { name: "Save" }).click();
  await expect(editDialog).toHaveCount(0);
  await expect(page.getByRole("button", { name: /^Team Onboarding/ })).toBeVisible();

  const teamOnboardingHeader = page.getByRole("row").filter({ hasText: /^Team Onboarding/ });
  await teamOnboardingHeader.getByRole("button", { name: "Group actions" }).click();
  await page.getByRole("menuitem", { name: "Reorder groups..." }).click();
  const manageDialog = page.getByRole("dialog", { name: "Manage skill groups" });
  await expect(manageDialog).toBeVisible();
  // Team Onboarding is 3rd (index 2); move it up twice so it becomes 1st.
  const teamRowInManage = manageDialog
    .getByRole("listitem")
    .filter({ hasText: "Team Onboarding" });
  await teamRowInManage.getByRole("button", { name: "Move up" }).click();
  await expect(manageDialog.getByRole("listitem").nth(1)).toContainText("Team Onboarding");
  await teamRowInManage.getByRole("button", { name: "Move up" }).click();
  await expect(manageDialog.getByRole("listitem").nth(0)).toContainText("Team Onboarding");
  await manageDialog.getByRole("button", { name: "Done" }).click();
  await expect(manageDialog).toHaveCount(0);

  // Reload to verify renamed & reordered group state persisted.
  await page.reload({ waitUntil: "domcontentloaded" });
  await expect(page.getByRole("button", { name: /^Team Onboarding/ })).toBeVisible({ timeout: 10000 });
  const groupToggles = page.locator("button[data-group-toggle]");
  await expect(groupToggles.nth(0)).toContainText("Team Onboarding");
  await expect(groupToggles.nth(1)).toContainText("Code Review");
  await expect(groupToggles.nth(2)).toContainText("Release & Ops");

  // 11. Non-destructive delete of "Release & Ops": its 2 skills return to Ungrouped.
  const releaseHeader = page.getByRole("row").filter({ hasText: /^Release & Ops/ });
  await releaseHeader.getByRole("button", { name: "Group actions" }).click();
  await page.getByRole("menuitem", { name: "Delete group" }).click();
  const deleteDialog = page.getByRole("dialog", { name: 'Delete "Release & Ops"?' });
  await expect(deleteDialog).toContainText("2 skills will be kept and moved to Ungrouped");
  await deleteDialog.getByRole("button", { name: "Delete group" }).click();
  await expect(deleteDialog).toHaveCount(0);

  await expect(page.getByRole("button", { name: /^Release & Ops/ })).toHaveCount(0);
  const finalUngrouped = page.getByRole("button", { name: /^Ungrouped/ });
  await expect(finalUngrouped).toBeVisible();
  await expect(finalUngrouped).toContainText("2");
  await expect(page.getByText("changelog-builder")).toBeVisible();
  await expect(page.getByText("env-bootstrap")).toBeVisible();

  // Final reload persistence check.
  await page.reload({ waitUntil: "domcontentloaded" });
  await expect(page.getByRole("button", { name: /^Team Onboarding/ })).toBeVisible({ timeout: 10000 });
  await expect(page.getByRole("button", { name: /^Code Review/ })).toBeVisible();
  await expect(page.getByRole("button", { name: /^Ungrouped/ })).toContainText("2");
  await expect(page.getByRole("button", { name: /^Release & Ops/ })).toHaveCount(0);

  expect(consoleErrors, `Unexpected console errors: ${consoleErrors.join("\n")}`).toEqual([]);
  expect(failedResponses, `Unexpected failed API requests: ${failedResponses.join("\n")}`).toEqual([]);
});

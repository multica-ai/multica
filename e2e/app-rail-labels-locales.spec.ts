import { readFileSync } from "node:fs";
import { expect, test, type Page } from "@playwright/test";
import { SUPPORTED_LOCALES } from "../packages/core/i18n/types";
import { RAIL_SPACES as SPACES, type RailSpaceId } from "../packages/core/paths/spaces";
import { TestApiClient } from "./fixtures";

// Wide viewports render the app rail as icon-only buttons whose localized full
// names live in sr-only text and instant hover tooltips (with bound shortcuts).
// Narrow viewports render the same rail with visible short labels inside
// `CompactNavSheet`, where MUL-9942's truncation regression still applies:
// every language's `rail.*` label must fit whole in the 48px tile, both
// unselected and selected (heavier font weight).
//
// The tiles come from RAIL_SPACES, so a new rail space is checked as soon as
// it is added. A space behind a feature flag renders no tile until the flag is
// on, and this test then fails waiting for it: turn the flag on in CI's e2e
// job rather than skipping the space here.

interface LayoutLocale {
  rail: Record<RailSpaceId, string>;
  spaces: { work: string; team: string };
  nav: { docs: string; chat: string; autopilots: string };
}

const localeLabels = Object.fromEntries(
  SUPPORTED_LOCALES.map((locale) => {
    const layout = JSON.parse(
      readFileSync(new URL(`../packages/views/locales/${locale}/layout.json`, import.meta.url), "utf8"),
    ) as LayoutLocale;
    const full: Record<RailSpaceId, string> = {
      work: layout.spaces.work,
      docs: layout.nav.docs,
      team: layout.spaces.team,
      chat: layout.nav.chat,
      autopilots: layout.nav.autopilots,
    };
    return [locale, { rail: layout.rail, full }];
  }),
);

async function ensureCompactSheetOpen(page: Page) {
  const sheet = page.locator('[data-slot="compact-nav-sheet"]');
  if (await sheet.isVisible()) return sheet;
  const trigger = page.locator('[data-sidebar="trigger"]:visible').first();
  await expect(trigger).toBeVisible({ timeout: 15000 });
  await trigger.click();
  await expect(sheet).toBeVisible({ timeout: 15000 });
  return sheet;
}

test("app rail exposes localized tooltips on wide screens and shows every compact-sheet label whole in every language", async ({
  page,
  context,
  baseURL,
}) => {
  test.setTimeout(240000);
  if (!baseURL) throw new Error("The app rail label regression requires a baseURL");
  const railLabelSets = SUPPORTED_LOCALES.map((locale) =>
    SPACES.map((space) => localeLabels[locale]!.rail[space]).join(" / "),
  );
  expect(new Set(railLabelSets).size, "every language needs its own set of rail labels").toBe(
    SUPPORTED_LOCALES.length,
  );
  const fullLabelSets = SUPPORTED_LOCALES.map((locale) =>
    SPACES.map((space) => localeLabels[locale]!.full[space]).join(" / "),
  );
  expect(new Set(fullLabelSets).size, "every language needs its own set of full space names").toBe(
    SUPPORTED_LOCALES.length,
  );

  // An account of its own, so no stored language overrides the locale cookie.
  const api = new TestApiClient();
  const run = `${Date.now()}-${process.pid}`;
  await api.login(`rail-labels-${run}@localhost`, "Rail labels test");
  const workspace = await api.ensureWorkspace("Rail labels", `rail-labels-${run}`);
  await api.markUserOnboarded();
  try {
    // loginAsDefault waits for the English "New Issue" label, which never
    // appears once the language changes.
    await page.addInitScript((token) => {
      localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken()!);

    const wideTile = (space: string) => page.locator(`[data-slot="app-rail"] a[data-space="${space}"]`);
    const sheetTile = (space: string) =>
      page.locator(`[data-slot="compact-nav-sheet"] [data-slot="app-rail"] a[data-space="${space}"]`);
    const tooltip = page.locator('[data-slot="tooltip-content"]');
    const problems: string[] = [];

    for (const [index, locale] of SUPPORTED_LOCALES.entries()) {
      await context.addCookies([{ name: "multica-locale", value: locale, url: baseURL }]);
      await page.setViewportSize({ width: 1440, height: 900 });
      if (index === 0) await page.goto(`/${workspace.slug}/issues`, { waitUntil: "domcontentloaded" });
      else await page.reload({ waitUntil: "domcontentloaded" });

      // Wide viewport: icon-only rail keeps localized accessible names and
      // discloses localized full names on hover (plus bound shortcuts like Chat).
      for (const space of SPACES) {
        const expectedFull = localeLabels[locale]!.full[space];
        const link = wideTile(space);
        await expect(link, `${locale}: ${space} accessible name`).toHaveAccessibleName(expectedFull, {
          timeout: 30000,
        });
        await link.hover();
        await expect(tooltip, `${locale}: ${space} hover tooltip`).toContainText(expectedFull, {
          timeout: 5000,
        });
        if (space === "chat") {
          const keycaps = tooltip.locator('[data-slot="shortcut-keycaps"]').first();
          await expect(keycaps).toBeVisible();
          await expect(keycaps).toContainText(/G.*C/);
        }
      }
      await page.mouse.move(0, 0);

      // Narrow viewport: CompactNavSheet keeps visible short labels, so check
      // that none truncate in any language whether selected or not.
      await page.setViewportSize({ width: 390, height: 844 });
      await ensureCompactSheetOpen(page);
      for (const space of SPACES) {
        await expect(sheetTile(space), `${locale}: compact ${space} label`).toHaveText(
          localeLabels[locale]!.rail[space],
          { timeout: 15000 },
        );
      }
      await page.evaluate(() => document.fonts.ready);

      for (const selected of SPACES) {
        await ensureCompactSheetOpen(page);
        const target = sheetTile(selected);
        const alreadyActive = (await target.getAttribute("aria-current")) === "page";
        if (!alreadyActive) {
          await target.click();
          // Navigating to another route dismisses the compact sheet; reopen it
          // so the newly selected tile is measured in its bold/active state.
          await expect(page.locator('[data-slot="compact-nav-sheet"]')).toBeHidden({ timeout: 15000 });
          await ensureCompactSheetOpen(page);
        }
        await expect(sheetTile(selected)).toHaveAttribute("aria-current", "page", { timeout: 15000 });
        const found = await page.evaluate((spaces) => {
          const clipped: string[] = [];
          for (const space of spaces) {
            const link = document.querySelector(
              `[data-slot="compact-nav-sheet"] [data-slot="app-rail"] a[data-space="${space}"]`,
            )!;
            for (const el of [link, ...link.querySelectorAll<HTMLElement>("*")]) {
              if (!(el instanceof HTMLElement) || !el.textContent?.trim()) continue;
              if (el.scrollWidth > el.clientWidth) {
                clipped.push(
                  `${space} "${el.textContent.trim()}" is truncated (scrollWidth ${el.scrollWidth} > clientWidth ${el.clientWidth})`,
                );
              }
            }
          }
          return clipped;
        }, SPACES);
        problems.push(...found.map((problem) => `${locale} · ${selected} selected: ${problem}`));
      }
    }

    expect(problems).toEqual([]);
  } finally {
    await api.deleteWorkspace();
  }
});

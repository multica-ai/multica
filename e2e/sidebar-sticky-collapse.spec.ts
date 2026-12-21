import { expect, test, type Locator, type Page } from "@playwright/test";
import type { TestApiClient } from "./fixtures";
import { createTestApi, waitForPageText } from "./helpers";

const VIEWPORT = { width: 1280, height: 650 };

async function clearSidebarTreeState(page: Page) {
  await page.evaluate(() => {
    for (const key of Object.keys(localStorage)) {
      if (key.startsWith("multica_sidebar_tree")) localStorage.removeItem(key);
    }
  });
}

async function waitForScrollSettled(list: Locator) {
  await list.evaluate(
    (listEl) =>
      new Promise<void>((resolve) => {
        const isScrollable = (el: HTMLElement) => {
          const s = getComputedStyle(el);
          return (s.overflowY === "auto" || s.overflowY === "scroll") && el.scrollHeight > el.clientHeight;
        };
        let scroller = listEl.parentElement;
        while (scroller && !isScrollable(scroller)) scroller = scroller.parentElement;
        if (!scroller) {
          resolve();
          return;
        }
        let prev = scroller.scrollTop;
        let lastChange = performance.now();
        const step = () => {
          const cur = scroller!.scrollTop;
          const now = performance.now();
          if (Math.abs(cur - prev) >= 0.5) {
            prev = cur;
            lastChange = now;
          }
          if (now - lastChange >= 250) resolve();
          else requestAnimationFrame(step);
        };
        requestAnimationFrame(step);
      }),
  );
}

async function readStickyMetrics(list: Locator) {
  return list.evaluate((listEl) => {
    const isScrollable = (el: HTMLElement) => {
      const s = getComputedStyle(el);
      return (s.overflowY === "auto" || s.overflowY === "scroll") && el.scrollHeight > el.clientHeight;
    };
    let scroller = listEl.parentElement;
    const ancestorsBetween: Array<{ overflowX: string; overflowY: string }> = [];
    while (scroller && !isScrollable(scroller)) {
      const s = getComputedStyle(scroller);
      ancestorsBetween.push({ overflowX: s.overflowX, overflowY: s.overflowY });
      scroller = scroller.parentElement;
    }
    const footer = listEl.querySelector<HTMLElement>('[data-slot="panel-sticky-collapse"]');
    const sentinel = footer?.nextElementSibling as HTMLElement | null;
    const button = footer?.querySelector<HTMLElement>("button") ?? footer;
    if (!scroller || !footer || !button) return null;

    const panelRect = scroller.getBoundingClientRect();
    const footerRect = footer.getBoundingClientRect();
    const buttonRect = button.getBoundingClientRect();
    const sentinelRect = sentinel?.getBoundingClientRect();
    const cx = buttonRect.left + buttonRect.width / 2;
    const cy = Math.min(buttonRect.top + buttonRect.height / 2, panelRect.bottom - 2);
    const hitEl = document.elementFromPoint(cx, cy);

    return {
      stuck: footer.getAttribute("data-stuck"),
      scrollTop: Math.round(scroller.scrollTop),
      maxScrollTop: Math.round(scroller.scrollHeight - scroller.clientHeight),
      gap: Math.round(panelRect.bottom - footerRect.bottom),
      overflow: Math.round(footerRect.bottom - panelRect.bottom),
      sentinelDelta: sentinelRect ? Math.round(sentinelRect.top - panelRect.bottom) : null,
      hit: !!hitEl && (hitEl === button || button.contains(hitEl) || hitEl === footer || footer.contains(hitEl)),
      clippedAncestors: ancestorsBetween.filter(
        (s) => s.overflowX !== "visible" || s.overflowY !== "visible",
      ).length,
      horizontalOverflow: scroller.scrollWidth - scroller.clientWidth,
    };
  });
}

async function expandPaginateAndVerifyReverseScroll(
  page: Page,
  {
    token,
    slug,
    expectedText,
    toggle,
    listSelector,
    theme,
  }: {
    token: string;
    slug: string;
    expectedText: string;
    toggle: Locator;
    listSelector: string;
    theme: "light" | "dark";
  },
) {
  await page.setViewportSize(VIEWPORT);
  await page.emulateMedia({ colorScheme: theme, reducedMotion: "no-preference" });
  await page.addInitScript(
    ([authToken, nextTheme]) => {
      localStorage.setItem("multica_token", authToken);
      localStorage.setItem("theme", nextTheme);
      localStorage.setItem("multica:chat:isOpen", "false");
      for (const key of Object.keys(localStorage)) {
        if (key.startsWith("multica_sidebar_tree")) localStorage.removeItem(key);
      }
    },
    [token, theme],
  );
  await page.goto(`/${slug}/issues`, { waitUntil: "domcontentloaded" });
  await waitForPageText(page, expectedText);
  await clearSidebarTreeState(page);
  await expect(toggle).toBeVisible({ timeout: 30000 });
  await expect(toggle).toHaveAttribute("aria-expanded", "false");

  // First expand in this session (triggers PanelDisclosure height + opacity enter).
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "true");

  const list = page.locator(listSelector);
  const showLess = list.locator('[data-slot="panel-sticky-collapse"] button');
  const loadMore = list.getByRole("button", { name: /^Load more\b/ });
  await expect(loadMore).toBeVisible({ timeout: 15000 });

  for (let click = 0; click < 10; click++) {
    if ((await showLess.count()) > 0) break;
    await loadMore.click();
    await page.waitForFunction(
      (sel) => {
        const ul = document.querySelector(sel);
        if (!ul) return false;
        const btn = ul.querySelector<HTMLButtonElement>("button:disabled");
        return !btn;
      },
      listSelector,
    );
  }
  await expect(showLess).toBeVisible({ timeout: 10000 });

  // Wait for any 150ms PanelDisclosure animation to settle so overflow clears cleanly.
  await expect
    .poll(async () => (await readStickyMetrics(list))?.clippedAncestors, { timeout: 5000 })
    .toBe(0);

  // QA step 2: hover the expanded list and wheel UP 320px, then wait for
  // Chromium's wheel animation to finish before asserting or scrolling down.
  const listBox = await list.boundingBox();
  expect(listBox).not.toBeNull();
  const hoverY = Math.max(80, Math.min(VIEWPORT.height - 80, listBox!.y + Math.min(120, listBox!.height / 2)));
  await page.mouse.move(listBox!.x + listBox!.width / 2, hoverY);
  const beforeScrollTop = (await readStickyMetrics(list))!.scrollTop;
  await page.mouse.wheel(0, -320);
  await waitForScrollSettled(list);

  if (beforeScrollTop > 0) {
    expect((await readStickyMetrics(list))!.scrollTop).toBeLessThan(beforeScrollTop);
  }

  await expect
    .poll(async () => {
      const m = await readStickyMetrics(list);
      return m ? { stuck: m.stuck, gap: m.gap, overflow: m.overflow, hit: m.hit, hOverflow: m.horizontalOverflow } : null;
    })
    .toEqual({ stuck: "true", gap: 0, overflow: 0, hit: true, hOverflow: 0 });

  // A row brought into view the way "Show in sidebar" does it rests above the
  // pinned bar, not behind it.
  const located = await list.evaluate((listEl) => {
    const footer = listEl.querySelector<HTMLElement>('[data-slot="panel-sticky-collapse"]')!;
    const rows = Array.from(listEl.querySelectorAll<HTMLElement>("li")).filter((li) => li !== footer);
    const footerTop = footer.getBoundingClientRect().top;
    const covered = rows.find((li) => {
      const r = li.getBoundingClientRect();
      return r.bottom > footerTop && r.top < footerTop + footer.offsetHeight;
    });
    if (!covered) return null;
    covered.scrollIntoView({ block: "nearest" });
    return { rowBottom: covered.getBoundingClientRect().bottom, barTop: footer.getBoundingClientRect().top };
  });
  expect(located).not.toBeNull();
  expect(located!.rowBottom).toBeLessThanOrEqual(located!.barTop + 0.5);
  await waitForScrollSettled(list);

  // Wheel down to the natural end of the list -> seamless in-flow transition.
  const downDelta = await list.evaluate((listEl) => {
    const isScrollable = (el: HTMLElement) => {
      const s = getComputedStyle(el);
      return (s.overflowY === "auto" || s.overflowY === "scroll") && el.scrollHeight > el.clientHeight;
    };
    let el = listEl.parentElement;
    while (el && !isScrollable(el)) el = el.parentElement;
    if (!el) return 0;
    const rect = listEl.getBoundingClientRect();
    const sRect = el.getBoundingClientRect();
    return Math.max(0, Math.ceil(rect.bottom - sRect.bottom + 32));
  });
  if (downDelta > 0) {
    await page.mouse.wheel(0, downDelta);
    await waitForScrollSettled(list);
  }
  await expect
    .poll(async () => (await readStickyMetrics(list))?.stuck)
    .toBe("false");

  // Scroll back up to sticky state, then click Show less and verify collapse.
  await page.mouse.wheel(0, -320);
  await waitForScrollSettled(list);
  await expect
    .poll(async () => (await readStickyMetrics(list))?.stuck)
    .toBe("true");
  await showLess.click();
  await expect(loadMore).toBeVisible({ timeout: 10000 });
  // The collapsed list's Load more stays inside the panel and takes clicks.
  await expect
    .poll(() =>
      loadMore.evaluate((button) => {
        let scroller = button.parentElement;
        while (scroller && getComputedStyle(scroller).overflowY !== "auto") scroller = scroller.parentElement;
        if (!scroller) return null;
        const panel = scroller.getBoundingClientRect();
        const rect = button.getBoundingClientRect();
        const hit = document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2);
        return {
          inside: rect.top >= panel.top && rect.bottom <= panel.bottom,
          hit: !!hit && (hit === button || button.contains(hit)),
        };
      }),
    )
    .toEqual({ inside: true, hit: true });
}

test.describe("sidebar sticky collapse after fresh expand and pagination", () => {
  let api: TestApiClient;
  let slug: string;
  let token: string;

  test.beforeAll(async () => {
    api = await createTestApi();
    const authToken = api.getToken();
    if (!authToken) throw new Error("E2E test setup did not obtain an auth token");
    token = authToken;
    const remoteSlug = process.env.E2E_WORKSPACE_SLUG?.trim();
    slug = remoteSlug && process.env.E2E_AUTH_TOKEN?.trim()
      ? remoteSlug
      : (await api.getWorkspaces())[0]!.slug;
  });

  test.afterEach(async () => {
    await api.cleanup();
  });

  test.afterAll(async () => {
    if (!process.env.E2E_AUTH_TOKEN?.trim()) {
      await api?.deleteWorkspace().catch(() => {});
    }
  });

  test("light project first expand + load more + reverse scroll", async ({ page }) => {
    const project = await api.createProject("Core Platform");
    for (let i = 1; i <= 24; i++) {
      await api.createIssue(`Platform task ${String(i).padStart(2, "0")}`, {
        project_id: project.id,
      });
    }

    await expandPaginateAndVerifyReverseScroll(page, {
      token,
      slug,
      expectedText: "Core Platform",
      toggle: page.getByRole("button", { name: "Issues in Core Platform", exact: true }),
      listSelector: `[data-sidebar-list="project:${project.id}"]`,
      theme: "light",
    });
  });

  test("dark All issues view first expand + load more + reverse scroll", async ({ page }) => {
    for (let i = 1; i <= 24; i++) {
      await api.createIssue(`View backlog task ${String(i).padStart(2, "0")}`);
    }

    await expandPaginateAndVerifyReverseScroll(page, {
      token,
      slug,
      expectedText: "All issues",
      toggle: page.getByRole("button", { name: "Issues in All issues", exact: true }),
      listSelector: '[data-sidebar-list="builtin:all_issues"]',
      theme: "dark",
    });
  });

  test("light No project first expand + load more + reverse scroll", async ({ page }) => {
    for (let i = 1; i <= 24; i++) {
      await api.createIssue(`Triage task ${String(i).padStart(2, "0")}`);
    }

    await expandPaginateAndVerifyReverseScroll(page, {
      token,
      slug,
      expectedText: "No project",
      toggle: page.getByRole("button", { name: "No project", exact: true }),
      listSelector: '[data-sidebar-list="project:none"]',
      theme: "light",
    });
  });
});

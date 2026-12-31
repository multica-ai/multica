/**
 * Steps shared by the core-path benchmark and the Desktop resource scenarios
 * (MUL-9539, MUL-9612): waiting for an issue's content, and driving the Inbox
 * in the classic Work panel or on the Multica 1.0 Inbox page (PERF_LAYOUT).
 */
import { expect, type Locator, type Page, type Response } from "@playwright/test";
import { settle } from "./frame-metrics";
import type { Manifest, SeededIssue } from "./core-dataset";
import type { Sample } from "./perf-target";

/** The app shell a scenario runs in: the classic one, or Multica 1.0's single sidebar with its own Inbox list. */
export type Layout = "classic" | "v1";
export const LAYOUT: Layout = parseLayout(process.env.PERF_LAYOUT || "classic");

export function parseLayout(value: string): Layout {
  if (value !== "classic" && value !== "v1") throw new Error(`unknown layout "${value}"; use classic or v1`);
  return value;
}

/** An Inbox row: the classic Work panel's, or the 1.0 Inbox page's. */
export const INBOX_ROW: Record<Layout, string> = { classic: "li[data-inbox-row]", v1: '[data-mc="inbox-item"]' };

/** Where the Inbox rows are on screen: beside any page, or on the Inbox page. */
export const inboxPath = (slug: string, layout: Layout) => `/${slug}/${layout === "v1" ? "inbox" : "issues"}`;

/**
 * Pins the layout, so a sample does not depend on whether the API has
 * `multica_v1` on. The classic choice is the app's own per-user switch, which
 * refs without the 1.0 layout ignore. The 1.0 layout needs the flag: without
 * it the app would quietly come up classic, so that is an error here. Also
 * marks the classic layout's Projects introduction as seen.
 */
export async function layoutStorage(token: string, slug: string, layout: Layout): Promise<Record<string, string>> {
  const get = async (path: string) => {
    const base = process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`;
    const response = await fetch(`${base}${path}`, { headers: { Authorization: `Bearer ${token}` } });
    if (!response.ok) throw new Error(`GET ${path} returned ${response.status}`);
    return response.json();
  };
  if (layout === "v1") {
    const workspaces = (await get("/api/workspaces")) as { slug: string; feature_flags?: Record<string, boolean> }[];
    if (!workspaces.find((w) => w.slug === slug)?.feature_flags?.multica_v1) {
      throw new Error("the 1.0 layout needs FF_MULTICA_V1=true in the API's env file; see e2e/perf/README.md");
    }
  }
  const { id } = (await get("/api/me")) as { id: string };
  const classicByUserId = layout === "classic" ? { [id]: true } : {};
  return {
    multica_v1_layout_override: JSON.stringify({ state: { classicByUserId }, version: 0 }),
    // The one-time Projects introduction would open over the page being measured.
    multica_projects_feature_intro_seen: JSON.stringify({ state: { seenByUserId: { [id]: true } }, version: 0 }),
  };
}

/** The layout, and the classic Work panel's Inbox section at its largest limit, twenty rows. */
export async function inboxStorage(token: string, slug: string, layout: Layout = LAYOUT): Promise<Record<string, string>> {
  return {
    ...(await layoutStorage(token, slug, layout)),
    [`multica_sidebar_tree:${slug}`]: JSON.stringify({ state: { inboxSettings: { limit: 20 } }, version: 0 }),
  };
}

export const detailSelector = '[data-mc="issue-detail"][data-view="page"]';

/**
 * Resolves with page-clock marks once the issue's title and the target comment are on screen.
 *
 * `first-screen`: the first comment is mounted, or the history starts below
 * the first screen (a long description or sub-issue list above it). Virtuoso
 * renders no rows out of view, so a comment below the fold mounts only when
 * the reader scrolls to it — that is the scroll step's job, not the open's.
 */
export async function waitForIssue(page: Page, title: string, commentId: string, mode: "first-screen" | "in-view" | "title") {
  const handle = await page.waitForFunction(({ title, commentId, mode, detailSelector }) => {
    const marks = window.__corePerf.marks;
    const details = [...document.querySelectorAll(detailSelector)];
    const detail = details.find((d) => d.querySelector('[data-mc="issue-title"]')?.textContent?.includes(title));
    if (!detail) return false;
    marks.title ??= performance.now();
    if (mode === "title") return { title: marks.title, content: marks.title };
    const root = detail.querySelector<HTMLElement>("[data-tab-scroll-root]");
    const target = root?.querySelector<HTMLElement>(`[data-comment-content="${commentId}"]`);
    if (mode === "first-screen" && root && !target) {
      const activity = detail.querySelector<HTMLElement>('[data-mc="issue-activity"]');
      if (activity && activity.getBoundingClientRect().top >= root.getBoundingClientRect().bottom) {
        marks.content ??= performance.now();
        return { title: marks.title, content: marks.content };
      }
    }
    if (!root || !target || !target.textContent?.trim()) return false;
    const row = target.closest("[data-virtual-thread-mounted]");
    if (row?.getAttribute("data-virtual-thread-mounted") === "false") return false;
    const box = target.getBoundingClientRect();
    if (box.height === 0) return false;
    if (mode === "in-view") {
      const view = root.getBoundingClientRect();
      if (!(box.bottom > view.top && box.top < view.bottom)) return false;
    }
    marks.content ??= performance.now();
    return { title: marks.title, content: marks.content };
  }, { title, commentId, mode, detailSelector }, { polling: "raf", timeout: 60_000 });
  return (await handle.jsonValue()) as { title: number; content: number };
}

/**
 * Boots the app where the layout shows the Inbox and waits for its rows.
 * `all` first presses the Work panel's "Show N more", mounting every row. The
 * 1.0 list always holds the whole Inbox, so it has no such step.
 */
export async function openInbox(sample: Sample, manifest: Manifest, rowsShown: "20" | "all"): Promise<Locator> {
  const { page } = sample;
  if (LAYOUT === "v1" && rowsShown === "all") throw new Error("PERF_INBOX_ROWS=all applies to the classic layout only");
  const rows = page.locator(INBOX_ROW[LAYOUT]);
  // The API sheds Inbox reads under load (503, MUL-9456) and the panel then
  // shows "No notifications" instead of retrying. Nothing is measured before
  // the rows are there, so boot again rather than fail the run.
  for (let attempt = 1; ; attempt++) {
    let shed = false;
    const onResponse = (response: Response) => {
      if (new URL(response.url()).pathname === "/api/inbox" && response.status() === 503) shed = true;
    };
    page.on("response", onResponse);
    try {
      await sample.open(inboxPath(manifest.workspace.slug, LAYOUT));
      await expect.poll(async () => shed || (await rows.count()) > 0, { timeout: 60_000 }).toBe(true);
    } finally {
      page.off("response", onResponse);
    }
    if (!shed) break;
    if (attempt === 3) throw new Error("the API shed the Inbox read on three boots in a row");
    console.warn(`the API shed the Inbox read (attempt ${attempt}); booting again`);
  }
  await expect(rows.first()).toBeVisible();
  const firstTitle = manifest.issues[manifest.inbox[0]!.key]!.title;
  await expect(rows.filter({ hasText: firstTitle })).toHaveCount(1);
  if (rowsShown === "all") {
    const showMore = page.getByRole("button", { name: /^Show \d+ more/ }).first();
    const hidden = Number((await showMore.textContent())?.match(/\d+/)?.[0] ?? 0);
    expect(hidden, "the Inbox section hides hundreds of rows").toBeGreaterThan(500);
    await showMore.click();
    // A virtualized list mounts only the rows near the viewport, so the
    // expansion is read from the toggle rather than from the row count.
    await expect(page.getByRole("button", { name: "Show fewer" }).first()).toHaveAttribute("aria-expanded", "true");
  }
  await waitForInboxRows(rows, LAYOUT);
  await settle(page, 2000);
  return rows;
}

/** The classic section mounts all twenty measured rows; the 1.0 list is virtualized and mounts those near the viewport. */
export async function waitForInboxRows(rows: Locator, layout: Layout) {
  await expect.poll(() => rows.count(), "the Inbox shows the measured rows").toBeGreaterThanOrEqual(layout === "v1" ? 10 : 20);
}

/**
 * The element to click to open the issue's notification, on screen. Scrolls
 * the virtualized 1.0 list to it first, so scrolling is never in a sample.
 */
export async function inboxRowTarget(page: Page, rows: Locator, title: string, layout: Layout): Promise<Locator> {
  const row = rows.filter({ hasText: title });
  if (layout === "classic") return row.locator("a").first();
  for (const step of [-400, 400]) {
    for (let i = 0; i < 20 && (await row.count()) === 0; i++) {
      await rows.first().evaluate((el, dy) => el.closest("[data-tab-scroll-root]")?.scrollBy(0, dy), step);
      await settle(page, 50);
    }
  }
  await row.scrollIntoViewIfNeeded();
  await settle(page, 100);
  return row.getByText(title, { exact: true });
}

/** Clicks the issue's Inbox row and resolves once its content is on screen. */
export async function switchTo(page: Page, rows: Locator, issue: SeededIssue, mode: "in-view" | "title") {
  const target = await inboxRowTarget(page, rows, issue.title, LAYOUT);
  await page.evaluate(() => { window.__corePerf.marks = {}; });
  await target.click();
  return waitForIssue(page, issue.title, issue.targetCommentId, mode);
}

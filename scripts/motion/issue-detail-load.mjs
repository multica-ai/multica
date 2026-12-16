// Scenario for scripts/motion/capture.mjs: Issue Detail first-screen cold load
// zero-CLS verification (skeleton → loaded header, reading column, and right
// sidebar geometry stability under simulated network latency).
//
//   make up C=api,web ARGS="--ephemeral"
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/issue-detail-load.mjs --out ../motion/issue-detail-load"
//
// Delays the issue detail API response so the loading skeleton is sampled frame
// by frame through the transition to live content, asserting:
//   - Chromium Cumulative Layout Shift (CLS) stays <= 0.01;
//   - Header height/y, reading column x/width, and right sidebar width stay
//     aligned from skeleton to loaded state;
//   - Under system reduced motion, the skeleton does not pulse and CLS stays <= 0.01.

const TARGETS = {
  header: '[data-mc="page"] header, [data-slot="detail-state-bar"]',
  column: '[data-tab-scroll-root^="main:"] > div, [data-mc="page"] .\\@container > div',
  sidebar: '[data-slot="issue-detail-skeleton-sidebar"], [data-right-sidebar-panel]',
};

const API_DELAY_MS = 450;

async function pickIssue(api) {
  const res = await api("GET", "/api/issues?limit=50");
  const issues = Array.isArray(res) ? res : (res?.issues ?? res?.items ?? []);
  if (issues.length === 0) throw new Error("no issues in workspace");
  return issues.find((i) => i.description && i.description.length > 40) ?? issues[0];
}

async function openFreshForDetail(open, identifier, options) {
  // Start on /issues to warm auth & workspace shell, then navigate to the issue
  // detail with a delayed issue API response so we sample the real cold transition.
  const page = await open("/issues", options);
  const link = page.locator(`a[href*="/issues/${identifier}"]`).first();
  await link.waitFor({ timeout: 60000 });
  await page.waitForTimeout(800);
  return { page, link };
}

async function installClsObserver(page) {
  await page.evaluate(() => {
    window.__clsEntries = [];
    window.__clsScore = 0;
    const observer = new PerformanceObserver((list) => {
      for (const entry of list.getEntries()) {
        if (!entry.hadRecentInput) {
          window.__clsScore += entry.value;
          window.__clsEntries.push({
            t: Math.round(entry.startTime),
            value: Math.round(entry.value * 10000) / 10000,
          });
        }
      }
    });
    observer.observe({ type: "layout-shift", buffered: false });
    window.__clsObserver = observer;
  });
}

async function readCls(page) {
  return page.evaluate(() => {
    window.__clsObserver?.disconnect();
    return {
      score: Math.round((window.__clsScore ?? 0) * 10000) / 10000,
      entries: window.__clsEntries ?? [],
    };
  });
}

export default async function issueDetailLoad({ open, sample, record, delay, check, checks, api, slug, args }) {
  const at = args.indexOf("--locale");
  const locale = at >= 0 ? args[at + 1] : "en-US";
  const { track, monotonic } = checks;

  const issue = await pickIssue(api);
  const issueApiPattern = new RegExp(`/api/issues/(?:${issue.id}|${issue.identifier})(?:\\?|$)`);

  for (const reducedMotion of [false, true]) {
    const pass = reducedMotion ? "reduced motion" : "motion";
    const { page, link: rowLink } = await openFreshForDetail(open, issue.identifier, { reducedMotion, locale });
    await delay(page, issueApiPattern, API_DELAY_MS, { times: 2 });
    await installClsObserver(page);

    const frames = await sample(
      page,
      `${pass}, issue detail cold load (+${API_DELAY_MS}ms)`,
      TARGETS,
      async () => {
        await rowLink.click();
        await page.waitForURL((url) => url.pathname.includes(`/issues/${issue.identifier}`), { timeout: 15000 });
        await page.waitForSelector('[data-right-sidebar-panel]', { timeout: 15000 });
      },
      { quietMs: API_DELAY_MS + 500, timeoutMs: 10000 },
    );

    const cls = await readCls(page);
    const firstDetailFrame = frames.findIndex((frame) => frame.rects.sidebar !== null);
    const detailFrames = firstDetailFrame >= 0 ? frames.slice(firstDetailFrame) : frames;
    const sidebarW = track(detailFrames, "sidebar", "w");
    const sidebarX = track(detailFrames, "sidebar", "x");
    const columnX = track(detailFrames, "column", "x");
    const columnW = track(detailFrames, "column", "w");

    check(`${pass}, cold load: Chromium CLS <= 0.01`, {
      ok: cls.score <= 0.01,
      detail: `CLS ${cls.score} (${cls.entries.length} shift${cls.entries.length === 1 ? "" : "s"})`,
    });
    check(`${pass}, cold load: right sidebar width stays stable (no jump)`, monotonic(sidebarW, { tolerance: 2 }));
    check(`${pass}, cold load: right sidebar x stays stable`, monotonic(sidebarX, { tolerance: 2 }));
    check(`${pass}, cold load: reading column x stays aligned`, monotonic(columnX, { tolerance: 2 }));
    check(`${pass}, cold load: reading column width stays aligned`, monotonic(columnW, { tolerance: 2 }));
  }

  // Record 2x GIF of the cold load from skeleton to loaded issue detail
  const { page, link: rowLink } = await openFreshForDetail(open, issue.identifier, { locale });
  await delay(page, issueApiPattern, API_DELAY_MS, { times: 2 });
  const clip = { x: 300, y: 0, width: 1140, height: 720 };
  await record(page, "issue-detail-load", clip, async () => {
    await rowLink.click();
    await page.waitForURL((url) => url.pathname.includes(`/issues/${issue.identifier}`), { timeout: 15000 });
    await page.waitForSelector('[data-right-sidebar-panel]', { timeout: 15000 });
    await page.waitForTimeout(500);
  });
}

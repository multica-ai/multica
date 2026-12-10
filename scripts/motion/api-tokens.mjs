// Scenario for scripts/motion/capture.mjs: Settings -> API Tokens Usage help
// (`Collapsible`) and inline token creation reveal/collapse (`PanelDisclosure`).
//
//   make up C=api,web ARGS="--ephemeral"
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/api-tokens.mjs --out ../motion/api-tokens"
//
// Intercepts `/api/tokens` so no real personal access tokens are created or
// left behind in the workspace. Covers normal motion, OS
// `prefers-reduced-motion: reduce`, and the Appearance Reduce motion setting.

const PASSES = [
  { name: "motion", options: {} },
  { name: "system reduced motion", options: { reducedMotion: true }, reduced: true },
  {
    name: "Appearance Reduce motion",
    options: { storage: { multica_appearance: JSON.stringify({ state: { reduceMotion: true }, version: 0 }) } },
    reduced: true,
  },
];

const USAGE_TRIGGER = '[data-slot="collapsible-trigger"]';
const USAGE_PANEL = '[data-slot="collapsible-content"]';
const TOKEN_ROW = '[data-slot="token-row"]';
const REVEAL_PANEL = '[data-slot="token-reveal-panel"]';

function corsHeaders(request) {
  const origin = request.headers()["origin"];
  const reqHeaders = request.headers()["access-control-request-headers"];
  const headers = {
    "content-type": "application/json",
    "access-control-allow-credentials": "true",
    "access-control-allow-methods": "GET,POST,DELETE,OPTIONS",
  };
  if (origin) headers["access-control-allow-origin"] = origin;
  if (reqHeaders) headers["access-control-allow-headers"] = reqHeaders;
  return headers;
}

async function openTokensTab(open, options) {
  const page = await open("/settings?tab=tokens", options);
  const now = new Date().toISOString();
  const tokens = [
    {
      id: "pat-existing-1",
      name: "Existing CLI",
      token_prefix: "mul_existing",
      last_used_at: null,
      expires_at: null,
      created_at: now,
    },
  ];
  await page.route("**/api/tokens", async (route) => {
    const req = route.request();
    const headers = corsHeaders(req);
    if (req.method() === "OPTIONS") return route.fulfill({ status: 204, headers });
    if (req.method() === "GET") {
      return route.fulfill({ status: 200, headers, body: JSON.stringify(tokens) });
    }
    if (req.method() === "POST") {
      const body = JSON.parse(req.postData() || "{}");
      const created = {
        id: `pat-created-${tokens.length + 1}`,
        name: body.name || "Motion CLI",
        token_prefix: "mul_demo1234",
        token: "mul_demo1234_motion_verification_secret_token",
        last_used_at: null,
        expires_at: null,
        created_at: new Date().toISOString(),
      };
      tokens.unshift(created);
      return route.fulfill({ status: 201, headers, body: JSON.stringify(created) });
    }
    return route.continue();
  });
  await page.reload({ waitUntil: "domcontentloaded" });
  await page.waitForSelector(USAGE_TRIGGER, { timeout: 60000 });
  await page.waitForSelector(TOKEN_ROW, { timeout: 15000 });
  await page.waitForTimeout(800);
  return page;
}

export default async function apiTokens({ open, sample, record, check, checks, args }) {
  const at = args.indexOf("--locale");
  const locale = at >= 0 ? args[at + 1] : "en-US";
  const { track, monotonic, animated, instant } = checks;

  for (const pass of PASSES) {
    const page = await openTokensTab(open, { ...pass.options, locale });

    // 1. Usage guide Collapsible expand & collapse
    const usageTrigger = page.locator(USAGE_TRIGGER).first();
    const expandUsage = await sample(
      page,
      `${pass.name}, expand Usage guide`,
      { panel: USAGE_PANEL },
      () => usageTrigger.click(),
      { quietMs: 450 },
    );
    const usageHeightOpen = track(expandUsage, "panel", "h").filter((h) => h != null);
    check(`${pass.name}, expand Usage: panel height grows monotonically`, monotonic(usageHeightOpen));
    if (pass.reduced) {
      check(`${pass.name}, expand Usage: height snaps instantly`, instant(usageHeightOpen));
    } else {
      check(`${pass.name}, expand Usage: height eases smoothly`, animated(usageHeightOpen));
    }

    const collapseUsage = await sample(
      page,
      `${pass.name}, collapse Usage guide`,
      { panel: USAGE_PANEL },
      () => usageTrigger.click(),
      { quietMs: 450 },
    );
    const usageHeightClose = track(collapseUsage, "panel", "h").filter((h) => h != null);
    check(`${pass.name}, collapse Usage: panel height shrinks monotonically`, monotonic(usageHeightClose));
    if (pass.reduced) {
      check(`${pass.name}, collapse Usage: height snaps instantly`, instant(usageHeightClose));
    } else {
      check(`${pass.name}, collapse Usage: height eases smoothly`, animated(usageHeightClose));
    }

    // 2. Inline token reveal expand & dismiss collapse
    await page.fill('input[name="token-name"]', "Motion CLI");
    const submitBtn = page.locator('form button[type="submit"]').first();
    const expandReveal = await sample(
      page,
      `${pass.name}, create token inline reveal`,
      { list: '[data-slot="tokens-list"]' },
      () => submitBtn.click(),
      { quietMs: 500 },
    );
    await page.waitForSelector(REVEAL_PANEL, { timeout: 10000 });
    const listHeightOpen = track(expandReveal, "list", "h");
    check(`${pass.name}, inline reveal open: list grows monotonically`, monotonic(listHeightOpen));
    if (pass.reduced) {
      check(`${pass.name}, inline reveal open: height snaps instantly`, instant(listHeightOpen));
    } else {
      check(`${pass.name}, inline reveal open: height eases smoothly`, animated(listHeightOpen));
    }

    await page.locator(`${REVEAL_PANEL} [role="checkbox"]`).click();
    const doneBtn = page.locator(REVEAL_PANEL).getByRole("button", { name: /Done/i });
    const collapseReveal = await sample(
      page,
      `${pass.name}, dismiss token inline reveal`,
      { list: '[data-slot="tokens-list"]' },
      () => doneBtn.click(),
      { quietMs: 500 },
    );
    const listHeightClose = track(collapseReveal, "list", "h");
    check(`${pass.name}, inline reveal close: list shrinks monotonically`, monotonic(listHeightClose));
    if (pass.reduced) {
      check(`${pass.name}, inline reveal close: height snaps instantly`, instant(listHeightClose));
    } else {
      check(`${pass.name}, inline reveal close: height eases smoothly`, animated(listHeightClose));
    }
  }

  // Record 2x GIF of Usage guide Collapsible + inline token reveal/collapse
  const page = await openTokensTab(open, { locale });
  const scrollRoot = page.locator('[data-tab-scroll-root^="settings:tokens"]').first();
  const rootBox = await scrollRoot.boundingBox();
  const clip = {
    x: Math.max(0, rootBox.x + 24),
    y: Math.max(0, rootBox.y + 8),
    width: Math.min(820, rootBox.width - 48),
    height: Math.min(640, rootBox.height - 16),
  };
  await record(page, "api-tokens", clip, async () => {
    const usageTrigger = page.locator(USAGE_TRIGGER).first();
    await usageTrigger.click();
    await page.waitForTimeout(500);
    await usageTrigger.click();
    await page.waitForTimeout(400);
    await page.fill('input[name="token-name"]', "Motion CLI");
    await page.locator('form button[type="submit"]').first().click();
    await page.waitForSelector(REVEAL_PANEL, { timeout: 10000 });
    await page.waitForTimeout(650);
    await page.locator(`${REVEAL_PANEL} [role="checkbox"]`).click();
    await page.waitForTimeout(250);
    await page.locator(REVEAL_PANEL).getByRole("button", { name: /Done/i }).click();
    await page.waitForTimeout(500);
  });
}

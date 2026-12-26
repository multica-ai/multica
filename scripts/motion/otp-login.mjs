// Scenario for scripts/motion/capture.mjs: Login OTP card height morph and
// wrong-code shake feedback (`LoginPage` AnimatedHeight + OTP shake).
//
//   make up C=api,web ARGS="--ephemeral"
//   make env-exec ARGS="-- node scripts/motion/capture.mjs scripts/motion/otp-login.mjs --out ../motion/otp-login"
//
// Intercepts `/api/me`, `/api/auth/send-code`, and `/api/auth/verify-code` so
// the flow is deterministic without sending email or mutating auth state.
// Covers normal motion, OS `prefers-reduced-motion: reduce`, and the
// Appearance Reduce motion setting.

const CARD = '[data-slot="login-card"]';
const OTP_INPUT = 'input[data-slot="input-otp"]';
const OTP_GROUP = '[data-slot="input-otp-group"]';
const CODE_PANE = '[data-slot="login-step-pane"][data-step="code"]';

const PASSES = [
  { name: "motion", options: {} },
  { name: "system reduced motion", options: { reducedMotion: true }, reduced: true },
  {
    name: "Appearance Reduce motion",
    options: { storage: { multica_appearance: JSON.stringify({ state: { reduceMotion: true }, version: 0 }) } },
    reduced: true,
  },
];

function corsHeaders(request) {
  const origin = request.headers()["origin"];
  const reqHeaders = request.headers()["access-control-request-headers"];
  const headers = {
    "content-type": "application/json",
    "access-control-allow-credentials": "true",
    "access-control-allow-methods": "GET,POST,OPTIONS",
  };
  if (origin) headers["access-control-allow-origin"] = origin;
  if (reqHeaders) headers["access-control-allow-headers"] = reqHeaders;
  return headers;
}

async function openLogin(open, options) {
  const page = await open("/issues", options);
  const origin = new URL(page.url()).origin;
  await page.route("**/api/me", async (route) => {
    const req = route.request();
    const headers = corsHeaders(req);
    if (req.method() === "OPTIONS") return route.fulfill({ status: 204, headers });
    return route.fulfill({ status: 401, headers, body: JSON.stringify({ error: "unauthorized" }) });
  });
  await page.route("**/auth/send-code", async (route) => {
    const req = route.request();
    const headers = corsHeaders(req);
    if (req.method() === "OPTIONS") return route.fulfill({ status: 204, headers });
    return route.fulfill({ status: 200, headers, body: JSON.stringify({ ok: true }) });
  });
  await page.route("**/auth/verify-code", async (route) => {
    const req = route.request();
    const headers = corsHeaders(req);
    if (req.method() === "OPTIONS") return route.fulfill({ status: 204, headers });
    return route.fulfill({
      status: 400,
      headers,
      body: JSON.stringify({ error: "Invalid verification code" }),
    });
  });
  await page.evaluate(() => {
    localStorage.removeItem("multica_token");
  });
  await page.goto(`${origin}/login`, { waitUntil: "domcontentloaded" });
  await page.waitForSelector(`${CARD} input[type="email"]`, { timeout: 30000 });
  await page.waitForTimeout(800);
  return page;
}

export default async function otpLogin({ open, sample, record, check, checks, args }) {
  const at = args.indexOf("--locale");
  const locale = at >= 0 ? args[at + 1] : "en-US";
  const { track, monotonic, animated, instant } = checks;

  for (const pass of PASSES) {
    const page = await openLogin(open, { ...pass.options, locale });
    await page.fill(`${CARD} input[type="email"]`, "motion@multica.ai");
    await page.waitForSelector(`${CARD} button[type="submit"]:not([disabled])`, { timeout: 10000 });

    // 1. Email step -> OTP step height morph
    const stepFrames = await sample(
      page,
      `${pass.name}, email -> OTP`,
      { card: CARD },
      () => page.click(`${CARD} button[type="submit"]`),
      { quietMs: 500 },
    );
    await page.waitForSelector(CODE_PANE, { timeout: 10000 });
    await page.waitForSelector(OTP_GROUP, { timeout: 10000 });
    const cardHeight = track(stepFrames, "card", "h");

    if (Math.abs(cardHeight.at(-1) - cardHeight[0]) > 1) {
      check(`${pass.name}, email -> OTP: card height changes monotonically`, monotonic(cardHeight));
      if (pass.reduced) {
        check(`${pass.name}, email -> OTP: card height snaps instantly`, instant(cardHeight));
      } else {
        check(`${pass.name}, email -> OTP: card height eases smoothly`, animated(cardHeight));
      }
    }

    // 2. Wrong OTP code -> error reveal + horizontal shake (suppressed under reduced motion)
    await page.locator(OTP_INPUT).first().focus();
    const errorFrames = await sample(
      page,
      `${pass.name}, wrong OTP code`,
      { group: OTP_GROUP, card: CARD },
      () => page.keyboard.type("123456"),
      { quietMs: 650 },
    );
    const groupX = track(errorFrames, "group", "x");
    const minX = Math.min(...groupX);
    const maxX = Math.max(...groupX);
    const dx = Math.round((maxX - minX) * 10) / 10;

    if (pass.reduced) {
      check(`${pass.name}, wrong OTP: OTP group stays steady without shake`, {
        ok: dx <= 0.5,
        detail: `x span ${dx}px`,
      });
    } else {
      check(`${pass.name}, wrong OTP: OTP group shakes horizontally`, {
        ok: dx >= 4,
        detail: `x span ${dx}px`,
      });
    }
  }

  // Record 2x GIF of email -> OTP -> wrong code shake
  const page = await openLogin(open, { locale });
  const box = await page.locator(CARD).boundingBox();
  const clip = {
    x: Math.max(0, box.x - 24),
    y: Math.max(0, box.y - 24),
    width: box.width + 48,
    height: box.height + 160,
  };
  await record(page, "otp-login", clip, async () => {
    await page.fill(`${CARD} input[type="email"]`, "motion@multica.ai");
    await page.waitForSelector(`${CARD} button[type="submit"]:not([disabled])`, { timeout: 10000 });
    await page.waitForTimeout(250);
    await page.click(`${CARD} button[type="submit"]`);
    await page.waitForSelector(OTP_GROUP, { timeout: 10000 });
    await page.waitForTimeout(550);
    await page.locator(OTP_INPUT).first().focus();
    await page.keyboard.type("123456");
    await page.waitForTimeout(750);
  });
}

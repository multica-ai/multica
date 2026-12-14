#!/usr/bin/env node
/**
 * Verifies a built single-file interactive mockup inside an actual
 * `<iframe sandbox="allow-scripts" srcdoc="...">` (matching Multica's HTML
 * attachment viewer) with all external network requests blocked, and optionally
 * captures same-source 2x PNG screenshots.
 *
 * Usage:
 *   pnpm mock:capture <mock.html> --out <dir> [--shot name:query@WxH ...] [--spec <shots.mjs>] [--verify-only]
 *
 * Shot spec format (`--spec shots.mjs`):
 *   export default {
 *     shots: [
 *       {
 *         name: "A-overview",
 *         query: "?s=a&theme=light&shot=1",
 *         viewport: { width: 1440, height: 900 },
 *         async setup(frame) {
 *           await frame.getByRole("button", { name: "更多操作" }).click();
 *         },
 *       },
 *     ],
 *     async smoke(frame) {
 *       // Optional interactive smoke flow run with the control bar visible
 *     },
 *   };
 */

import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

export const repoRoot = resolve(import.meta.dirname, "../..");

const DEFAULT_VIEWPORT = { width: 1440, height: 900 };
const LEADING_DOCTYPE_RE = /^\s*(?:<!--[\s\S]*?-->\s*)*<!doctype[^>]*>/i;

export const INTERACTIVE_CONTROL_SELECTOR =
  'button, [role="button"], [role="tab"], [role="menuitem"], input, select, textarea, a[href]';

/**
 * Counts interactive controls belonging to the prototype stage itself,
 * excluding MockShell's own top control bar (`[data-mock-bar]`).
 */
export async function countStageInteractiveControls(frame) {
  const stage = frame.locator("[data-mock-stage]");
  if ((await stage.count()) > 0) {
    return stage.locator(INTERACTIVE_CONTROL_SELECTOR).count();
  }
  const root = frame.locator("#mock-root");
  const total = await root.locator(INTERACTIVE_CONTROL_SELECTOR).count();
  const bar = await root.locator("[data-mock-bar]").locator(INTERACTIVE_CONTROL_SELECTOR).count();
  return Math.max(0, total - bar);
}

export function parseViewport(raw) {
  if (!raw) return DEFAULT_VIEWPORT;
  const match = /^(\d+)x(\d+)$/i.exec(raw.trim());
  if (!match) throw new Error(`Invalid viewport "${raw}" (expected WxH, e.g. 1440x900)`);
  const width = Number(match[1]);
  const height = Number(match[2]);
  if (width < 200 || height < 200) throw new Error(`Viewport too small: ${raw}`);
  return { width, height };
}

/** Parses `name[:query][@WxH]` into a shot descriptor. */
export function parseShotFlag(raw) {
  const atIndex = raw.lastIndexOf("@");
  const viewportPart = atIndex > 0 ? raw.slice(atIndex + 1) : null;
  const head = atIndex > 0 ? raw.slice(0, atIndex) : raw;
  const colonIndex = head.indexOf(":");
  const name = (colonIndex >= 0 ? head.slice(0, colonIndex) : head).trim();
  if (!name) throw new Error(`Missing shot name in "${raw}"`);
  let query = colonIndex >= 0 ? head.slice(colonIndex + 1).trim() : "?shot=1";
  if (query && !query.startsWith("?") && !query.startsWith("#")) query = `?${query}`;
  return {
    name,
    query,
    viewport: parseViewport(viewportPart),
  };
}

export function parseCaptureArgs(argv) {
  const args = {
    html: null,
    out: null,
    spec: null,
    verifyOnly: false,
    scale: 2,
    shots: [],
  };
  for (let i = 0; i < argv.length; i += 1) {
    const token = argv[i];
    if (token === "--out" || token === "-o") args.out = argv[++i] ?? null;
    else if (token === "--spec") args.spec = argv[++i] ?? null;
    else if (token === "--verify-only") args.verifyOnly = true;
    else if (token === "--scale") args.scale = Number(argv[++i] ?? 2);
    else if (token === "--shot") args.shots.push(parseShotFlag(argv[++i] ?? ""));
    else if (!token.startsWith("-") && !args.html) args.html = token;
    else throw new Error(`Unknown or unexpected argument: ${token}`);
  }
  return args;
}

/**
 * Mirrors Multica's `withLocationBridge` initial-address rewrite so the
 * sandboxed `srcdoc` iframe boots with the exact `location.search` / `hash`
 * query string requested for the shot.
 */
export function injectInitialAddress(html, initialAddress) {
  if (!initialAddress) return html;
  const safe = JSON.stringify(initialAddress).replace(/</g, "\\u003c");
  const script = `<script>(function(){try{var B=location.href.split(/[?#]/)[0];history.replaceState(history.state,"",B+${safe})}catch(_){}})()</script>`;
  const doctype = LEADING_DOCTYPE_RE.exec(html)?.[0];
  return doctype ? doctype + script + html.slice(doctype.length) : script + html;
}

function escapeAttr(text) {
  return text.replace(/&/g, "&amp;").replace(/"/g, "&quot;");
}

export function buildSandboxHostHtml(innerHtml, initialAddress) {
  const srcdoc = injectInitialAddress(innerHtml, initialAddress);
  return [
    "<!doctype html><html><head><meta charset='utf-8'>",
    "<style>html,body{margin:0;padding:0;width:100%;height:100%;overflow:hidden;}iframe{display:block;width:100%;height:100%;border:0;}</style>",
    "</head><body>",
    `<iframe id="mock-frame" sandbox="allow-scripts" srcdoc="${escapeAttr(srcdoc)}"></iframe>`,
    "</body></html>",
  ].join("");
}

async function mountSandboxedPage(browser, rawHtml, { query, viewport, scale }) {
  const context = await browser.newContext({
    viewport,
    deviceScaleFactor: scale,
  });
  const blockedUrls = [];
  await context.route("**/*", (route) => {
    const url = route.request().url();
    if (url.startsWith("data:") || url.startsWith("about:") || url.startsWith("blob:")) {
      return route.continue();
    }
    blockedUrls.push(url);
    return route.abort();
  });

  const page = await context.newPage();
  const errors = [];
  page.on("pageerror", (err) => errors.push(`pageerror: ${err.message}`));
  page.on("console", (msg) => {
    if (msg.type() === "error") errors.push(`console.error: ${msg.text()}`);
  });

  await page.setContent(buildSandboxHostHtml(rawHtml, query), { waitUntil: "load" });
  const frameLocator = page.frameLocator("#mock-frame");
  await frameLocator.locator("#mock-root").waitFor({ state: "attached", timeout: 15000 });
  // Wait for React render + fonts + first animation frame.
  await page.waitForTimeout(250);

  return {
    context,
    page,
    frame: frameLocator,
    errors,
    blockedUrls,
    async countInteractive() {
      return countStageInteractiveControls(frameLocator);
    },
  };
}

/**
 * Runs sandbox parity verification, optional interactive smoke flow, and
 * same-source PNG capture.
 */
export async function verifyAndCaptureMock({
  htmlPath,
  outDir = null,
  shots = [],
  smoke = null,
  scale = 2,
  requireInteractive = true,
}) {
  const absHtml = resolve(htmlPath);
  if (!existsSync(absHtml)) throw new Error(`HTML file not found: ${absHtml}`);
  const rawHtml = readFileSync(absHtml, "utf8");

  const { chromium } = createRequire(join(repoRoot, "package.json"))("@playwright/test");
  const browser = await chromium.launch();
  const written = [];
  let interactiveCount = 0;

  try {
    // 1. Sandbox interactive verification pass (with control bar visible)
    const verifyRun = await mountSandboxedPage(browser, rawHtml, {
      query: "",
      viewport: DEFAULT_VIEWPORT,
      scale: 1,
    });
    try {
      interactiveCount = await verifyRun.countInteractive();
      if (requireInteractive && interactiveCount === 0) {
        throw new Error(
          "Interactive check failed: 0 interactive controls found in prototype stage (MockShell control bar excluded).",
        );
      }
      if (typeof smoke === "function") {
        await smoke(verifyRun.frame, verifyRun.page);
        await verifyRun.page.waitForTimeout(150);
      }
      if (verifyRun.blockedUrls.length > 0) {
        throw new Error(`External network requests blocked (must be offline): ${verifyRun.blockedUrls.join(", ")}`);
      }
      if (verifyRun.errors.length > 0) {
        throw new Error(`Runtime errors inside sandbox="allow-scripts":\n  ${verifyRun.errors.join("\n  ")}`);
      }
    } finally {
      await verifyRun.context.close();
    }

    // 2. Same-source PNG screenshots
    if (shots.length > 0) {
      if (!outDir) throw new Error("--out <dir> is required when capturing screenshots");
      const absOut = resolve(outDir);
      mkdirSync(absOut, { recursive: true });

      for (const shot of shots) {
        const run = await mountSandboxedPage(browser, rawHtml, {
          query: shot.query ?? "?shot=1",
          viewport: shot.viewport ?? DEFAULT_VIEWPORT,
          scale,
        });
        try {
          if (typeof shot.setup === "function") {
            await shot.setup(run.frame, run.page);
            await run.page.waitForTimeout(200);
          }
          if (run.blockedUrls.length > 0) {
            throw new Error(
              `Shot "${shot.name}" triggered external network requests: ${run.blockedUrls.join(", ")}`,
            );
          }
          if (run.errors.length > 0) {
            throw new Error(`Shot "${shot.name}" runtime errors:\n  ${run.errors.join("\n  ")}`);
          }
          const outFile = join(absOut, `${shot.name}.png`);
          writeFileSync(outFile, await run.page.screenshot({ animations: "disabled" }));
          written.push(outFile);
        } finally {
          await run.context.close();
        }
      }
    }

    return { interactiveCount, written };
  } finally {
    await browser.close();
  }
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  try {
    const args = parseCaptureArgs(process.argv.slice(2));
    if (!args.html) {
      console.error(
        "Usage: pnpm mock:capture <mock.html> [--out <dir>] [--spec <shots.mjs>] [--shot name:query@WxH ...] [--verify-only]",
      );
      process.exit(2);
    }
    const cwd = process.env.INIT_CWD ?? process.cwd();
    const htmlPath = resolve(cwd, args.html);
    let shots = [...args.shots];
    let smoke = null;
    if (args.spec) {
      const specPath = resolve(cwd, args.spec);
      const loaded = await import(pathToFileURL(specPath).href);
      const spec = loaded.default ?? loaded;
      if (Array.isArray(spec.shots)) shots = [...spec.shots, ...shots];
      if (typeof spec.smoke === "function") smoke = spec.smoke;
    }
    if (args.verifyOnly) shots = [];

    const result = await verifyAndCaptureMock({
      htmlPath,
      outDir: args.out ? resolve(cwd, args.out) : null,
      shots,
      smoke,
      scale: args.scale,
    });
    console.log(`✓ Sandbox verified (${result.interactiveCount} interactive controls, 0 errors, 0 external requests)`);
    for (const file of result.written) {
      console.log(`✓ Captured ${file}`);
    }
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    process.exit(1);
  }
}

import assert from "node:assert/strict";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import {
  PREVIEW_LIMIT_BYTES,
  assembleSingleFileHtml,
  buildMock,
  escapeHtmlText,
  parseBuildArgs,
  repoRoot,
} from "./build.mjs";
import {
  INTERACTIVE_CONTROL_SELECTOR,
  buildSandboxHostHtml,
  countStageInteractiveControls,
  injectInitialAddress,
  parseCaptureArgs,
  parseShotFlag,
  parseViewport,
  verifyAndCaptureMock,
} from "./capture.mjs";

const playwrightRequire = createRequire(join(repoRoot, "package.json"));
const { chromium } = playwrightRequire("@playwright/test");
const hasChromium = existsSync(chromium.executablePath());

test("parseBuildArgs parses positional entry and flags", () => {
  const args = parseBuildArgs([
    "../mock/app.tsx",
    "--out",
    "../mock/out.html",
    "--title",
    "Snooze Prototype",
    "--lang",
    "en",
    "--strict-size",
  ]);
  assert.deepEqual(args, {
    entry: "../mock/app.tsx",
    out: "../mock/out.html",
    title: "Snooze Prototype",
    lang: "en",
    strictSize: true,
  });
});

test("assembleSingleFileHtml escapes closing tags and title entities", () => {
  const html = assembleSingleFileHtml({
    title: 'A <B> & "C"',
    lang: "zh-CN",
    css: "body::after { content: '</style>'; }",
    js: 'const s = "</script><!--test-->";',
  });
  assert.match(html, /^<!doctype html><html lang="zh-CN">/);
  assert.match(html, /<title>A &lt;B&gt; &amp; &quot;C&quot;<\/title>/);
  assert.ok(!html.includes("'</style>'"), "CSS closing tag must be escaped");
  assert.ok(!html.includes('"</script>'), "JS closing script tag must be escaped");
  assert.equal(escapeHtmlText("a<b>c"), "a&lt;b&gt;c");
});

test("capture helpers parse shot flags, viewports, and sandbox host HTML", () => {
  assert.deepEqual(parseViewport("1280x720"), { width: 1280, height: 720 });
  assert.throws(() => parseViewport("wide"), /Invalid viewport/);

  const shot = parseShotFlag("overview:s=a&theme=dark&shot=1@1440x900");
  assert.deepEqual(shot, {
    name: "overview",
    query: "?s=a&theme=dark&shot=1",
    viewport: { width: 1440, height: 900 },
  });

  const parsed = parseCaptureArgs([
    "mock.html",
    "--out",
    "shots",
    "--shot",
    "dark:s=b&theme=dark&shot=1@1280x800",
    "--scale",
    "1",
  ]);
  assert.equal(parsed.html, "mock.html");
  assert.equal(parsed.out, "shots");
  assert.equal(parsed.scale, 1);
  assert.equal(parsed.shots.length, 1);

  const injected = injectInitialAddress("<!doctype html><html><body></body></html>", "?s=b&shot=1");
  assert.match(injected, /^<!doctype html><script>/);
  assert.ok(injected.includes('"?s=b&shot=1"'));

  const host = buildSandboxHostHtml("<!doctype html><html><body>hi</body></html>", "?s=a");
  assert.ok(host.includes('sandbox="allow-scripts"'));
  assert.ok(!host.includes("allow-same-origin"));
});

test("countStageInteractiveControls excludes MockShell bar controls", async () => {
  const makeFakeFrame = ({ hasStage, stageControls, rootControls, barControls }) => ({
    locator(selector) {
      if (selector === "[data-mock-stage]") {
        return {
          count: async () => (hasStage ? 1 : 0),
          locator(inner) {
            assert.equal(inner, INTERACTIVE_CONTROL_SELECTOR);
            return { count: async () => stageControls };
          },
        };
      }
      if (selector === "#mock-root") {
        return {
          locator(inner) {
            if (inner === INTERACTIVE_CONTROL_SELECTOR) return { count: async () => rootControls };
            if (inner === "[data-mock-bar]") {
              return {
                locator(barInner) {
                  assert.equal(barInner, INTERACTIVE_CONTROL_SELECTOR);
                  return { count: async () => barControls };
                },
              };
            }
            throw new Error(`Unexpected selector: ${inner}`);
          },
        };
      }
      throw new Error(`Unexpected root selector: ${selector}`);
    },
  });

  assert.equal(
    await countStageInteractiveControls(
      makeFakeFrame({ hasStage: true, stageControls: 0, rootControls: 5, barControls: 5 }),
    ),
    0,
  );
  assert.equal(
    await countStageInteractiveControls(
      makeFakeFrame({ hasStage: true, stageControls: 2, rootControls: 7, barControls: 5 }),
    ),
    2,
  );
  assert.equal(
    await countStageInteractiveControls(
      makeFakeFrame({ hasStage: false, stageControls: 0, rootControls: 4, barControls: 4 }),
    ),
    0,
  );
  assert.equal(
    await countStageInteractiveControls(
      makeFakeFrame({ hasStage: false, stageControls: 0, rootControls: 6, barControls: 4 }),
    ),
    2,
  );
});

test("buildMock compiles an external TSX entry using @multica/ui and @multica/mock-shell into one offline HTML file", async () => {
  const dir = mkdtempSync(join(tmpdir(), "multica-mock-test-"));
  try {
    const entry = join(dir, "demo.tsx");
    const out = join(dir, "demo.html");
    writeFileSync(
      entry,
      `
import { useState } from "react";
import { MockShell } from "@multica/mock-shell";
import { Button } from "@multica/ui/components/ui/button";
import { Check } from "@multica/ui/icons";

export default function DemoMock() {
  const [count, setCount] = useState(0);
  return (
    <MockShell
      title="Test Mock"
      options={[
        { id: "a", label: "Option A", badge: "Rec" },
        { id: "b", label: "Option B" },
      ]}
    >
      {({ option }) => (
        <main className="p-6 bg-surface text-foreground">
          <p data-testid="state">{option}:{count}</p>
          <Button type="button" onClick={() => setCount((c) => c + 1)}>
            <Check className="size-4" />
            Increment
          </Button>
        </main>
      )}
    </MockShell>
  );
}
`,
      "utf8",
    );

    const result = await buildMock({
      entry,
      out,
      title: "Test Interactive Mock",
      lang: "en",
      strictSize: true,
    });

    assert.equal(result.withinPreviewLimit, true);
    assert.ok(result.bytes < PREVIEW_LIMIT_BYTES);
    assert.ok(result.cssBytes > 1000, "compiled Multica CSS tokens must be inlined");
    assert.ok(result.jsBytes > 1000, "compiled React bundle must be inlined");

    const html = readFileSync(out, "utf8");
    assert.ok(html.startsWith('<!doctype html><html lang="en">'));
    assert.ok(html.includes("<title>Test Interactive Mock</title>"));
    assert.ok(html.includes("--page-canvas"), "Multica design tokens should be present in CSS");
    assert.ok(!/<script[^>]+src=/i.test(html), "must not reference external scripts");
    assert.ok(!/<link[^>]+rel=["']stylesheet["']/i.test(html), "must not reference external stylesheets");
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test(
  "verifyAndCaptureMock rejects text-only MockShell pages and accepts interactive stage controls",
  { skip: !hasChromium && "Playwright Chromium binary not installed" },
  async () => {
    const dir = mkdtempSync(join(tmpdir(), "multica-mock-gate-"));
    try {
      const staticEntry = join(dir, "static.tsx");
      const staticHtml = join(dir, "static.html");
      writeFileSync(
        staticEntry,
        `
import { MockShell } from "@multica/mock-shell";
export default function StaticMock() {
  return (
    <MockShell title="Static Only" options={[{ id: "a", label: "A" }, { id: "b", label: "B" }]}>
      <main className="p-6 text-foreground"><p>Pure static text without any interactive controls.</p></main>
    </MockShell>
  );
}
`,
        "utf8",
      );
      await buildMock({ entry: staticEntry, out: staticHtml, title: "Static", lang: "en" });

      await assert.rejects(
        () => verifyAndCaptureMock({ htmlPath: staticHtml }),
        /0 interactive controls found in prototype stage/,
      );

      const liveEntry = join(dir, "live.tsx");
      const liveHtml = join(dir, "live.html");
      writeFileSync(
        liveEntry,
        `
import { useState } from "react";
import { MockShell } from "@multica/mock-shell";
import { Button } from "@multica/ui/components/ui/button";
export default function LiveMock() {
  const [count, setCount] = useState(0);
  return (
    <MockShell
      title="MUL-11141 · 非收件箱延后"
      options={[
        { id: "a", label: "方案 A · 更多菜单入口", badge: "已拍板" },
        { id: "b", label: "方案 B · 页头常驻图标" },
      ]}
      locales={[{ id: "zh-CN", label: "中文" }, { id: "en", label: "English" }]}
      latencies={[0, 250, 600]}
    >
      {({ option, locale, latencyMs }) => (
        <main className="p-6 text-foreground">
          <p data-testid="state">{option}|{locale}|{latencyMs}|{count}</p>
          <Button type="button" data-testid="inc-btn" onClick={() => setCount((c) => c + 1)}>
            Increment
          </Button>
        </main>
      )}
    </MockShell>
  );
}
`,
        "utf8",
      );
      await buildMock({ entry: liveEntry, out: liveHtml, title: "Live", lang: "zh-CN" });

      const result = await verifyAndCaptureMock({
        htmlPath: liveHtml,
        async smoke(frame) {
          await frame.getByTestId("inc-btn").click();
          const text = await frame.getByTestId("state").textContent();
          assert.equal(text, "a|zh-CN|0|1");
        },
      });
      assert.equal(result.interactiveCount, 1, "only stage controls should be counted, not MockShell bar buttons");

      // Narrow viewport regression (390px and 600px): left and right bar groups must not overlap,
      // and clicking Option B must switch to Option B without hitting locale/latency controls.
      const browser = await chromium.launch();
      try {
        const rawHtml = readFileSync(liveHtml, "utf8");
        for (const viewport of [
          { width: 390, height: 844 },
          { width: 600, height: 800 },
        ]) {
          const context = await browser.newContext({ viewport });
          const page = await context.newPage();
          try {
            await page.setContent(buildSandboxHostHtml(rawHtml, ""), { waitUntil: "load" });
            const frame = page.frameLocator("#mock-frame");
            await frame.getByTestId("state").waitFor({ state: "visible", timeout: 15000 });

            const leftBox = await frame.locator("[data-mock-bar-left]").boundingBox();
            const rightBox = await frame.locator("[data-mock-bar-right]").boundingBox();
            assert.ok(leftBox && rightBox, `bar groups must have layout boxes at ${viewport.width}px`);
            assert.ok(
              leftBox.x + leftBox.width <= rightBox.x + 1,
              `bar groups overlapped at ${viewport.width}px: left ends at ${leftBox.x + leftBox.width}, right starts at ${rightBox.x}`,
            );

            const optionB = frame.locator('[data-mock-option-tab="b"]');
            await optionB.scrollIntoViewIfNeeded();
            await optionB.click();

            const stateText = await frame.getByTestId("state").textContent();
            assert.equal(
              stateText,
              "b|zh-CN|0|0",
              `clicking Option B at ${viewport.width}px must switch option to B without changing locale/latency`,
            );
          } finally {
            await context.close();
          }
        }
      } finally {
        await browser.close();
      }
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  },
);

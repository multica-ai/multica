import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import {
  PREVIEW_LIMIT_BYTES,
  assembleSingleFileHtml,
  buildMock,
  escapeHtmlText,
  parseBuildArgs,
} from "./build.mjs";
import {
  buildSandboxHostHtml,
  injectInitialAddress,
  parseCaptureArgs,
  parseShotFlag,
  parseViewport,
} from "./capture.mjs";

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

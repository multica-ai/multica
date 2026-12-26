import { expect, test, type Locator } from "@playwright/test";
import { createTestApi, loginAsDefault } from "./helpers";
import type { TestApiClient } from "./fixtures";

const html = `<style>html,body{margin:0;padding:0}</style>
<div style="height:480px"><input aria-label="Retained input" value="initial"></div>
${"<!-- long source -->\n".repeat(100)}`;
const content = `${"Paragraph before the preview.\n\n".repeat(60)}\`\`\`html\n${html}\n\`\`\``;

// Taller than the 720px collapse point, so the block sits collapsed behind
// "Show all" — enlarging it must not re-expand the inline layout.
const tallHtml = `<style>html,body{margin:0;padding:0}</style>
<div style="height:3000px"><input aria-label="Retained input" value="initial"></div>
${"<!-- long source -->\n".repeat(100)}`;
const tallContent = `${"Paragraph before the preview.\n\n".repeat(60)}\`\`\`html\n${tallHtml}\n\`\`\``;

function readScroll(element: HTMLElement) {
  return { top: element.scrollTop, height: element.scrollHeight };
}

async function scrollContainer(block: Locator) {
  return block.evaluateHandle((element) => {
    for (let parent = element.parentElement; parent; parent = parent.parentElement) {
      if (
        /auto|scroll/.test(getComputedStyle(parent).overflowY) &&
        parent.scrollHeight > parent.clientHeight
      ) {
        return parent;
      }
    }
    throw new Error("Expected the issue's outer scroll container");
  });
}

test.describe("HTML preview fullscreen", () => {
  let api: TestApiClient;
  let workspaceSlug: string;

  test.beforeEach(async ({ page, baseURL }) => {
    // These fixtures create isolated local workspaces, never shared-site data.
    const local = (url: string) =>
      ["localhost", "127.0.0.1", "[::1]"].includes(new URL(url).hostname);
    test.skip(
      !local(baseURL!) || !local(process.env.NEXT_PUBLIC_API_URL || "http://localhost:8080"),
      "Local fixtures only",
    );
    await page.setViewportSize({ width: 1440, height: 1080 });
    api = await createTestApi();
    workspaceSlug = await loginAsDefault(page);
  });

  test.afterEach(async () => {
    await api?.cleanup();
  });

  for (const location of ["description", "reply"] as const) {
    test(`${location} keeps its outer scroll position and loaded iframe`, async ({
      page,
    }, testInfo) => {
      const issue = await api.createIssue(`HTML preview ${location}`, {
        description: location === "description" ? content : "Reply preview regression",
      });
      const comment = location === "reply" ? await api.createComment(issue.id, content) : null;
      await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`, {
        waitUntil: "domcontentloaded",
      });
      const outer = await scrollContainer(
        page.getByText("Paragraph before the preview.", { exact: true }).first(),
      );
      await outer.evaluate((element) => {
        element.scrollTop = element.scrollHeight - element.clientHeight;
      });
      const block = page.locator(
        location === "description"
          ? '[data-dynamic-code-block] [data-dynamic-block="html"]'
          : `[data-comment-content="${comment!.id}"] [data-dynamic-block="html"]`,
      );
      await block.scrollIntoViewIfNeeded();
      const iframe = block.locator("iframe");
      await expect(iframe).toBeVisible();
      await expect.poll(async () => (await iframe.boundingBox())?.height).toBe(480);
      const input = iframe.contentFrame().getByRole("textbox", { name: "Retained input" });
      await expect(input).toBeVisible();
      const frameElement = await iframe.elementHandle();
      const frame = (await frameElement!.contentFrame())!;
      await input.fill("Keep this document");
      const timeOrigin = await frame.evaluate(() => performance.timeOrigin);
      const scroller = await scrollContainer(block);
      await scroller.evaluate((element) => {
        element.scrollTop = element.scrollHeight - element.clientHeight;
      });
      const before = await scroller.evaluate(readScroll);
      expect(before.top).toBeGreaterThan(480);
      const blockHeight = (await block.boundingBox())!.height;
      const opener = block.getByRole("button", { name: "Fullscreen" });
      await block.hover();
      await testInfo.attach(`${location}-inline`, {
        body: await page.screenshot(),
        contentType: "image/png",
      });
      await expect(opener).toBeInViewport();

      for (let round = 0; round < 3; round++) {
        await opener.click();
        const dialog = page.getByRole("dialog");
        await expect(dialog).toBeVisible();
        if (round === 0)
          await testInfo.attach(`${location}-enlarged`, {
            body: await page.screenshot(),
            contentType: "image/png",
          });
        expect(
          await dialog.locator("iframe").evaluate((element, original) => element === original, frameElement),
        ).toBe(true);
        expect((await dialog.boundingBox())!.height).toBe(972);
        await expect.poll(async () => scroller.evaluate(readScroll)).toEqual(before);
        expect((await block.boundingBox())!.height).toBe(blockHeight);
        await expect(input).toHaveValue("Keep this document");
        expect(await frame.evaluate(() => performance.timeOrigin)).toBe(timeOrigin);
        if (round === 0) {
          await page.getByRole("button", { name: "Close", exact: true }).click();
        } else if (round === 1) {
          await page.mouse.click(4, 4);
        } else {
          await page.keyboard.press("Escape");
        }
        await expect(page.getByRole("dialog")).toHaveCount(0);
        await expect.poll(async () => scroller.evaluate(readScroll)).toEqual(before);
        expect((await block.boundingBox())!.height).toBe(blockHeight);
        expect(
          await iframe.evaluate((element, original) => element === original, frameElement),
        ).toBe(true);
        expect(await frame.evaluate(() => performance.timeOrigin)).toBe(timeOrigin);
        await expect(opener).toBeFocused();
      }
      await testInfo.attach(`${location}-restored`, {
        body: await page.screenshot(),
        contentType: "image/png",
      });
      await testInfo.attach(`${location}-geometry`, {
        body: Buffer.from(
          JSON.stringify({
            before,
            after: await scroller.evaluate(readScroll),
            rounds: 3,
            blockHeight,
            iframeHeight: 480,
            fullscreenHeight: 972,
            documentRetained: true,
            inputRetained: true,
          }),
        ),
        contentType: "application/json",
      });

      if (location === "description") {
        await block.hover();
        await block.getByRole("button", { name: "Source", exact: true }).click();
        await opener.scrollIntoViewIfNeeded();
        const sourceHeight = (await block.boundingBox())!.height;
        const sourceScroll = await scroller.evaluate(readScroll);
        await opener.click();
        await expect(page.getByRole("dialog").locator("iframe")).toBeVisible();
        expect((await block.boundingBox())!.height).toBe(sourceHeight);
        expect(await scroller.evaluate(readScroll)).toEqual(sourceScroll);
        await page.keyboard.press("Escape");
        await expect(page.getByRole("dialog")).toHaveCount(0);
        expect((await block.boundingBox())!.height).toBe(sourceHeight);
        expect(await scroller.evaluate(readScroll)).toEqual(sourceScroll);
        expect(await frame.evaluate(() => performance.timeOrigin)).toBe(timeOrigin);
      }
    });
  }

  test("a narrow reply keeps the title, view switch and fullscreen action accessible", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 930 });
    const issue = await api.createIssue("Narrow preview");
    const title = "Release verification checklist";
    const comment = await api.createComment(issue.id, [
      '```html title="' + title + '"',
      '<style>body{margin:0}</style><main style="height:160px">Ready</main>',
      "```",
    ].join("\n"));
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
    const block = page.locator(`[data-comment-content="${comment.id}"] [data-dynamic-block="html"]`);
    await expect(block.locator("iframe")).toHaveCSS("height", "160px");
    const actions = block.locator("[data-dynamic-block-actions]");
    await block.hover();
    await expect(actions).toHaveCSS("opacity", "1");
    expect((await block.getByText(title).boundingBox())!.width).toBeGreaterThan(100);
    const bounds = (await block.boundingBox())!;
    const controls = (await actions.boundingBox())!;
    expect(controls.x + controls.width).toBeLessThanOrEqual(bounds.x + bounds.width);
    const sourceBtn = block.getByRole("button", { name: "Source", exact: true });
    await sourceBtn.hover();
    const tooltip = page.locator('[data-slot="tooltip-content"]');
    await expect(tooltip).toBeVisible();
    await expect(tooltip).toHaveText("Source");
    await sourceBtn.click();
    await expect(block.locator("pre")).toBeVisible();
    await block.getByRole("button", { name: "Preview", exact: true }).click();
    await block.hover();
    await block.getByRole("button", { name: "Fullscreen" }).click();
    await expect(page.getByRole("dialog").locator("iframe")).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(block.locator("iframe")).toHaveCSS("height", "160px");
  });

  test("Tab and fragment navigation reveal the destination without scrolling the clip", async ({ page }) => {
    const issue = await api.createIssue("Navigate a long preview");
    const source = `<style>body{margin:0}</style>
      <button id="first" style="position:absolute;top:440px;left:50%;transform:translateX(-50%)">Start</button>
      <div style="height:1800px"></div>
      <input id="last" aria-label="Notes"><section id="summary">Summary</section>
      <a name="legacy-anchor">Details</a>
      <a href="#summary" style="position:absolute;top:0;right:0">Jump</a>
      <a href="#legacy-anchor" style="position:absolute;top:0;left:0">Legacy</a>`;
    const comment = await api.createComment(issue.id, ["```html", source, "```"].join("\n"));
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
    const block = page.locator(`[data-comment-content="${comment.id}"] [data-dynamic-block="html"]`);
    const preview = block.frameLocator("iframe");
    const last = preview.locator("#last");
    const less = block.getByRole("button", { name: "Show less" });
    await expect(block.locator("[data-collapsed]")).toHaveCount(1);
    await preview.locator("#first").click();
    await expect(block.locator("[data-collapsed]")).toHaveCount(1);
    await page.keyboard.press("Tab");
    await expect(last).toBeFocused();
    await expect(less).toBeVisible();
    await expect(last).toBeInViewport();
    await last.fill("Keep me");
    await less.click();
    await expect(block).toHaveCSS("height", "754px");
    await expect(block.locator("[data-dynamic-block-header]")).toBeInViewport();
    await preview.getByText("Jump").click();
    await expect(less).toBeVisible();
    await expect(last).toBeInViewport();
    await expect(preview.locator("#summary")).toBeInViewport();
    await expect(last).toHaveValue("Keep me");
    await less.click();
    await expect(block).toHaveCSS("height", "754px");
    await preview.getByText("Legacy").click();
    await expect(less).toBeVisible();
    // An element can be in the iframe viewport but far below the outer page.
    const details = preview.getByText("Details");
    await expect.poll(async () => (await details.boundingBox())!.y).toBeLessThan(page.viewportSize()!.height);
    await expect(details).toBeInViewport();
  });

  test("collapsing a comment exposes the header without moving an already visible one", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 1360 });
    const issue = await api.createIssue("Collapse a long report");
    const source = '<style>body{margin:0}</style><main style="height:2000px"></main>';
    const comment = await api.createComment(issue.id, [
      "Introduction.\n\n".repeat(12), "```html", source, "```", "\nFollowing text.\n\n".repeat(20),
    ].join("\n"));
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
    const block = page.locator(`[data-comment-content="${comment.id}"] [data-dynamic-block="html"]`);
    const header = block.locator("[data-dynamic-block-header]");
    const more = block.getByRole("button", { name: "Show all" });
    const less = block.getByRole("button", { name: "Show less" });
    await more.click();
    await expect(block).toHaveCSS("height", "2082px");
    await less.scrollIntoViewIfNeeded();
    await expect(header).not.toBeInViewport();
    await less.click();
    await expect(block).toHaveCSS("height", "754px");
    // A sticky author bar can cover a header that is geometrically in view.
    await expect(header).toBeInViewport();
    expect(await header.evaluate((el) => {
      const r = el.getBoundingClientRect();
      return el.contains(document.elementFromPoint(r.right - 16, r.top + r.height / 2));
    })).toBe(true);

    await block.frameLocator("iframe").locator("main").evaluate((el) => { el.style.height = "760px"; });
    await more.click();
    await expect(block).toHaveCSS("height", "842px");
    await block.evaluate((el) => el.scrollIntoView({ block: "center" }));
    await expect(less).toBeInViewport();
    const top = (await header.boundingBox())!.y;
    await less.click();
    await expect(block).toHaveCSS("height", "754px");
    expect((await header.boundingBox())!.y).toBeCloseTo(top, 0);
  });

  test("fullscreen adds no disclosure row to a tall report's source or error panel", async ({ page }) => {
    const issue = await api.createIssue("Inactive tall HTML preview");
    const source = '<style>body{margin:0}</style><main style="height:900px"><button onclick="throw Error(123)">Fail</button></main>';
    const comment = await api.createComment(issue.id, ["```html", source, "```"].join("\n"));
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
    const block = page.locator(`[data-comment-content="${comment.id}"] [data-dynamic-block="html"]`);
    const verifyHeight = async () => {
      const before = (await block.boundingBox())!.height;
      await block.getByRole("button", { name: "Fullscreen" }).click();
      await expect(page.getByRole("dialog").locator("iframe")).toBeVisible();
      expect((await block.boundingBox())!.height).toBe(before);
      await page.keyboard.press("Escape");
      await expect(page.getByRole("dialog")).toHaveCount(0);
      expect((await block.boundingBox())!.height).toBe(before);
    };
    await block.getByRole("button", { name: "Show all" }).click();
    await expect(block).toHaveCSS("height", "982px");
    await block.getByRole("button", { name: "Source", exact: true }).click();
    await expect(block.locator("pre")).toBeVisible();
    await verifyHeight();
    await block.getByRole("button", { name: "Preview", exact: true }).click();
    await expect(block.getByRole("button", { name: "Show less" })).toBeVisible();
    await block.frameLocator("iframe").getByText("Fail").click();
    await expect(block.getByRole("button", { name: "Copy error" })).toBeVisible();
    await verifyHeight();
  });

  test("an expanded preview keeps its input and disclosure state across column reflow", async ({ page }) => {
    const issue = await api.createIssue("Responsive report");
    const source = `<style>body{margin:0}main{height:567px}@media(max-width:450px){main{height:880px}}</style>
      <main><input aria-label="Notes"></main>`;
    const comment = await api.createComment(issue.id, ["```html", source, "```"].join("\n"));
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
    const block = page.locator(`[data-comment-content="${comment.id}"] [data-dynamic-block="html"]`);
    const iframe = block.locator("iframe");
    const input = iframe.contentFrame().getByLabel("Notes");
    await expect(iframe).toHaveCSS("height", "567px");
    const resize = (width: string) => block.evaluate((el, w) => { el.style.width = w; }, width);
    await resize("390px");
    await input.fill("Keep me");
    await block.getByRole("button", { name: "Show all" }).click();
    await expect(block.getByRole("button", { name: "Show less" })).toBeVisible();
    await resize("");
    await expect(iframe).toHaveCSS("height", "567px");
    await resize("390px");
    await expect(iframe).toHaveCSS("height", "880px");
    await expect(block.getByRole("button", { name: "Show less" })).toBeVisible();
    await expect(input).toHaveValue("Keep me");
  });

  test("a live preview follows equal batches, stops viewport feedback and recovers", async ({ page }) => {
    const issue = await api.createIssue("Changing report height");
    const source = `<style>body{margin:0}</style><main style="height:220px"></main>`;
    const comment = await api.createComment(issue.id, ["```html", source, "```"].join("\n"));
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
    const iframe = page.locator(`[data-comment-content="${comment.id}"] iframe`);
    const content = iframe.contentFrame().locator("main");
    await expect(iframe).toHaveCSS("height", "220px");
    for (const height of [320, 420, 520, 620, 720, 160]) {
      await content.evaluate((el, h) => { el.style.height = h + "px"; }, height);
      await expect(iframe).toHaveCSS("height", height + "px");
    }
    await content.evaluate((el) => { el.style.height = "calc(100vh + 40px)"; });
    // After the feedback guard stops the loop, the document is one step
    // taller than the frame. An independent change must still be accepted.
    await expect(iframe).toHaveCSS("height", "280px");
    await expect(content).toHaveCSS("height", "320px");
    await content.evaluate((el) => { el.style.height = "200px"; });
    await expect(iframe).toHaveCSS("height", "200px");
  });

  test("hover keeps the reply in place before, during and after expansion", async ({ page }) => {
    const issue = await api.createIssue("Hovering a collapsible preview");
    const source = `<style>
      body { margin: 0 }
      main { height: 680px }
      footer { height: 72px }
      html:hover footer { display: none }
    </style>
    <main><button onclick="this.parentNode.style.height='160px';document.querySelector('footer').hidden=true">Filter</button></main>
    <footer>Summary</footer>`;
    const comment = await api.createComment(issue.id, ["```html", source, "```", "", "Next"].join("\n"));
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
    const reply = page.locator(`[data-comment-content="${comment.id}"]`);
    const block = reply.locator('[data-dynamic-block="html"]');
    const iframe = block.locator("iframe");
    const footer = iframe.contentFrame().locator("footer");
    const next = reply.getByText("Next", { exact: true });
    const expand = block.getByRole("button", { name: "Show all" });
    await expect(expand).toBeVisible();
    await block.evaluate((el) => el.scrollIntoView({ block: "center" }));
    const start = (await next.boundingBox())!.y;
    const hover = async () => {
      await iframe.hover({ position: { x: 60, y: 110 } });
      await expect(footer).toBeHidden();
      // Let the sandbox's ResizeObserver and its postMessage reach the host.
      await page.evaluate(() => new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      ));
    };
    await hover();
    await expect(expand).toBeVisible();
    expect((await next.boundingBox())!.y).toBe(start);

    await expand.click();
    await hover();
    await expect.poll(async () => (await next.boundingBox())!.y).toBe(start + 80);
    await page.mouse.move(1, 1);
    await expect(footer).toBeVisible();
    await hover();
    expect((await next.boundingBox())!.y).toBe(start + 80);

    await iframe.contentFrame().getByRole("button", { name: "Filter" }).click();
    await expect(iframe).toHaveCSS("height", "160px");
  });

  test("a panel finishes growing when the pointer crosses a child after clicking", async ({ page }) => {
    const issue = await api.createIssue("Expanding a checklist");
    const source = `<style>
      body { margin: 0 }
      header, section { height: 48px }
      main { height: 96px; transition: height 240ms linear }
      main.open { height: 240px }
    </style>
    <header><button onclick="document.querySelector('main').className='open'">Details</button></header>
    <main><section>Summary</section></main>
    <footer style="height:48px">Completed</footer>`;
    const comment = await api.createComment(issue.id, ["```html", source, "```"].join("\n"));
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
    const iframe = page.locator(`[data-comment-content="${comment.id}"] iframe`);
    await expect(iframe).toHaveCSS("height", "192px");
    const preview = iframe.contentFrame();
    await preview.getByRole("button", { name: "Details" }).click();
    await preview.locator("section").hover();
    await expect(preview.locator("body")).toHaveCSS("height", "336px");
    await expect(iframe).toHaveCSS("height", "336px");
  });

  // Regression: enlarging a collapsed tall block used to drop the inline clip
  // and reserve the document's full height in place, so the page re-expanded
  // for as long as the dialog was open (518px block growing to 3038px and
  // back) — the same total-height jump the collapse clamp exists to prevent.
  test("enlarging a collapsed reply block keeps its inline footprint at the clamp", async ({
    page,
  }, testInfo) => {
    const issue = await api.createIssue("Collapsed HTML preview fullscreen");
    const comment = await api.createComment(issue.id, tallContent);
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`, {
      waitUntil: "domcontentloaded",
    });
    const outer = await scrollContainer(
      page.getByText("Paragraph before the preview.", { exact: true }).first(),
    );
    await outer.evaluate((element) => {
      element.scrollTop = element.scrollHeight - element.clientHeight;
    });
    const block = page.locator(
      `[data-comment-content="${comment.id}"] [data-dynamic-block="html"]`,
    );
    await block.scrollIntoViewIfNeeded();
    const iframe = block.locator("iframe");
    await expect(iframe).toBeVisible();
    // 672px of content, a 48px disclosure, and 34px of frame chrome.
    await expect.poll(async () => (await block.boundingBox())?.height).toBe(754);
    const blockHeight = (await block.boundingBox())!.height;
    const frameElement = await iframe.elementHandle();
    const frame = (await frameElement!.contentFrame())!;
    const input = iframe.contentFrame().getByRole("textbox", { name: "Retained input" });
    await expect(input).toBeVisible();
    await input.fill("Keep this document");
    const timeOrigin = await frame.evaluate(() => performance.timeOrigin);
    const scroller = await scrollContainer(block);
    await scroller.evaluate((element) => {
      element.scrollTop = element.scrollHeight - element.clientHeight;
    });
    const before = await scroller.evaluate(readScroll);
    expect(before.top).toBeGreaterThan(480);
    const opener = block.getByRole("button", { name: "Fullscreen" });
    await block.hover();
    await testInfo.attach("collapsed-inline", {
      body: await page.screenshot(),
      contentType: "image/png",
    });
    await expect(opener).toBeInViewport();

    await opener.click();
    const dialog = page.getByRole("dialog");
    await expect(dialog).toBeVisible();
    await testInfo.attach("collapsed-enlarged", {
      body: await page.screenshot(),
      contentType: "image/png",
    });
    expect(
      await dialog.locator("iframe").evaluate((element, original) => element === original, frameElement),
    ).toBe(true);
    expect((await dialog.boundingBox())!.height).toBe(972);
    // The in-place footprint keeps holding the clamp while enlarged.
    await expect(block.locator("[data-collapsed]")).toHaveCount(1);
    expect((await block.boundingBox())!.height).toBe(blockHeight);
    await expect.poll(async () => scroller.evaluate(readScroll)).toEqual(before);
    await expect(input).toHaveValue("Keep this document");
    expect(await frame.evaluate(() => performance.timeOrigin)).toBe(timeOrigin);

    await page.getByRole("button", { name: "Close", exact: true }).click();
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await expect(block.locator("[data-collapsed]")).toHaveCount(1);
    expect((await block.boundingBox())!.height).toBe(blockHeight);
    await expect.poll(async () => scroller.evaluate(readScroll)).toEqual(before);
    expect(
      await iframe.evaluate((element, original) => element === original, frameElement),
    ).toBe(true);
    expect(await frame.evaluate(() => performance.timeOrigin)).toBe(timeOrigin);
    await expect(opener).toBeFocused();
    await testInfo.attach("collapsed-restored", {
      body: await page.screenshot(),
      contentType: "image/png",
    });
  });

  test("reply remeasures content changed while enlarged, including from source", async ({ page }) => {
    const interactiveHtml = `<style>html,body{margin:0;padding:0}</style>
<div id="content" style="height:200px">
  <input aria-label="Retained input" value="initial">
  <button onclick="document.getElementById('content').style.height='1200px'">Expand content</button>
  <button onclick="document.getElementById('content').style.height='200px'">Collapse content</button>
</div>`;
    const issue = await api.createIssue("HTML preview content resize");
    const comment = await api.createComment(issue.id, `\`\`\`html\n${interactiveHtml}\n\`\`\``);
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
    const block = page.locator(`[data-comment-content="${comment.id}"] [data-dynamic-block="html"]`);
    const iframe = block.locator("iframe");
    const frame = (await (await iframe.elementHandle())!.contentFrame())!;
    const input = iframe.contentFrame().getByRole("textbox", { name: "Retained input" });
    await input.fill("Keep this document");
    const timeOrigin = await frame.evaluate(() => performance.timeOrigin);
    const inlineHeight = () => iframe.evaluate((element) => element.parentElement!.style.height);
    await expect.poll(inlineHeight).toBe("200px");
    const resizeContent = async (action: string, height: number) => {
      const reported = iframe.evaluate((element, expected) => new Promise<void>((resolve) => {
        const onMessage = (event: MessageEvent) => {
          if (event.source !== (element as HTMLIFrameElement).contentWindow || event.data?.type !== "height" || event.data.height !== expected) return;
          window.removeEventListener("message", onMessage);
          resolve();
        };
        window.addEventListener("message", onMessage);
      }), height);
      await iframe.contentFrame().getByRole("button", { name: action }).click();
      // Reproduce the bridge deduplication before closing the enlarged preview.
      await reported;
    };

    for (const [action, height] of [["Expand content", 1200], ["Collapse content", 200]] as const) {
      await block.hover();
      await block.getByRole("button", { name: "Fullscreen" }).click();
      await resizeContent(action, height);
      await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
      await expect.poll(inlineHeight).toBe(`${height}px`);
      await expect(block.getByRole("button", { name: "Show all", exact: true })).toHaveCount(height > 720 ? 1 : 0);
      await expect(input).toHaveValue("Keep this document");
      expect(await frame.evaluate(() => performance.timeOrigin)).toBe(timeOrigin);
    }

    await block.hover();
    await block.getByRole("button", { name: "Source", exact: true }).click();
    await block.getByRole("button", { name: "Fullscreen" }).click();
    await resizeContent("Expand content", 1200);
    await page.getByRole("dialog").getByRole("button", { name: "Close", exact: true }).click();
    await expect(block.getByRole("button", { name: "Preview", exact: true })).toBeVisible();
    await block.getByRole("button", { name: "Preview", exact: true }).click();
    await expect.poll(inlineHeight).toBe("1200px");
    await expect(block.getByRole("button", { name: "Show all", exact: true })).toBeVisible();
    await expect(input).toHaveValue("Keep this document");
    expect(await frame.evaluate(() => performance.timeOrigin)).toBe(timeOrigin);
  });

  test("enlarging from expanded reply source preserves its panel and outer layout", async ({
    page,
  }, testInfo) => {
    const issue = await api.createIssue("Expanded HTML source regression");
    const comment = await api.createComment(issue.id, content);
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`, {
      waitUntil: "domcontentloaded",
    });
    const outer = await scrollContainer(
      page.getByText("Paragraph before the preview.", { exact: true }).first(),
    );
    await outer.evaluate((element) => {
      element.scrollTop = element.scrollHeight - element.clientHeight;
    });
    const block = page.locator(
      `[data-comment-content="${comment.id}"] [data-dynamic-block="html"]`,
    );
    await block.scrollIntoViewIfNeeded();
    await block.hover();
    await block.getByRole("button", { name: "Source", exact: true }).click();
    await block.getByRole("button", { name: "Show all" }).click();
    const source = block.locator("pre");
    // The click starts a max-height transition. Snapshot the fully open
    // source so the animation itself cannot be mistaken for a dialog resize.
    await expect(block.locator("[data-dynamic-block-source] > div"))
      .toHaveCSS("max-height", "none");
    const originalSource = await source.elementHandle();
    const beforeHeight = (await block.boundingBox())!.height;
    expect(beforeHeight).toBeGreaterThan(480);
    const scroller = await scrollContainer(block);
    const opener = block.getByRole("button", { name: "Fullscreen" });
    await opener.scrollIntoViewIfNeeded();
    const before = await scroller.evaluate(readScroll);
    await opener.click();
    await expect(page.getByRole("dialog").locator("iframe")).toBeVisible();
    expect(await originalSource!.evaluate((element) => element.isConnected)).toBe(true);
    expect((await block.boundingBox())!.height).toBe(beforeHeight);
    expect(await scroller.evaluate(readScroll)).toEqual(before);
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toHaveCount(0);
    expect(await source.evaluate((element, original) => element === original, originalSource)).toBe(
      true,
    );
    await expect(block.getByRole("button", { name: "Preview", exact: true })).toBeVisible();
    await expect(block.getByRole("button", { name: "Show all" })).toHaveCount(0);
    expect((await block.boundingBox())!.height).toBe(beforeHeight);
    expect(await scroller.evaluate(readScroll)).toEqual(before);
    await expect(opener).toBeFocused();
    await testInfo.attach("source-restored", {
      body: await page.screenshot(),
      contentType: "image/png",
    });
    await testInfo.attach("source-geometry", {
      body: Buffer.from(
        JSON.stringify({
          before,
          after: await scroller.evaluate(readScroll),
          sourceHeight: beforeHeight,
          expandedSourceRetained: true,
          sourceElementRetained: true,
        }),
      ),
      contentType: "application/json",
    });
  });

  // Regression (MUL-11755): untitled HTML preview controls must stay outside
  // the interactive iframe on both desktop hover and narrow touch, never shift
  // surrounding prose on hover, and never block top-left/top-right HTML buttons.
  test("untitled HTML top-corner controls remain clickable on desktop and touch without shifting prose", async ({
    page,
    browser,
  }) => {
    const cornerHtml = `<style>
      * { box-sizing: border-box; margin: 0; padding: 0; }
      main { position: relative; height: 140px; font-family: sans-serif; }
      #sort { position: absolute; top: 10px; left: 12px; width: 64px; height: 24px; }
      #filter { position: absolute; top: 10px; right: 12px; width: 64px; height: 24px; }
    </style>
    <main>
      <button id="sort" onclick="this.textContent='Sorted'">Sort</button>
      <button id="filter" onclick="this.textContent='Filtered'">Filter</button>
    </main>`;
    const untitledMarkdown = ["```html", cornerHtml, "```", "", "Following prose"].join("\n");
    const issue = await api.createIssue("Untitled HTML corner controls", {
      description: untitledMarkdown,
    });
    const comment = await api.createComment(issue.id, untitledMarkdown);

    // 1. Desktop: verify both editor description (left "Add title" + right actions)
    //    and readonly reply keep top-left/top-right buttons unobstructed and prose steady.
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`, {
      waitUntil: "domcontentloaded",
    });
    const descBlock = page.locator('[data-dynamic-code-block] [data-dynamic-block="html"]');
    const reply = page.locator(`[data-comment-content="${comment.id}"]`);
    const replyBlock = reply.locator('[data-dynamic-block="html"]');
    await expect(descBlock.locator("iframe")).toHaveCSS("height", "140px");
    await expect(replyBlock.locator("iframe")).toHaveCSS("height", "140px");

    const nextProse = reply.getByText("Following prose", { exact: true });
    const yBeforeHover = (await nextProse.boundingBox())!.y;
    await replyBlock.hover();
    await expect(replyBlock.locator("[data-dynamic-block-actions]")).toHaveCSS("opacity", "1");
    expect((await nextProse.boundingBox())!.y).toBe(yBeforeHover);

    // Click center of the 64x24 Filter button at (top:10px, right:12px) inside the reply iframe.
    const replyIframeBox = (await replyBlock.locator("iframe").boundingBox())!;
    await page.mouse.click(replyIframeBox.x + replyIframeBox.width - 12 - 32, replyIframeBox.y + 10 + 12);
    await expect(replyBlock.locator("iframe").contentFrame().locator("#filter")).toHaveText("Filtered");
    await expect(page.getByRole("dialog")).toHaveCount(0);

    // Editor description: hover to reveal "Add title" and actions, then click both corners.
    await descBlock.hover();
    const descIframeBox = (await descBlock.locator("iframe").boundingBox())!;
    await page.mouse.click(descIframeBox.x + 12 + 32, descIframeBox.y + 10 + 12);
    await expect(descBlock.locator("iframe").contentFrame().locator("#sort")).toHaveText("Sorted");
    await page.mouse.click(descIframeBox.x + descIframeBox.width - 12 - 32, descIframeBox.y + 10 + 12);
    await expect(descBlock.locator("iframe").contentFrame().locator("#filter")).toHaveText("Filtered");
    await expect(page.getByRole("dialog")).toHaveCount(0);

    // 2. Simulated touch (narrow 390px viewport, ~346px block): tap center of Filter.
    const token = api.getToken();
    const touchContext = await browser.newContext({
      viewport: { width: 390, height: 844 },
      hasTouch: true,
    });
    try {
      await touchContext.addInitScript((t) => {
        localStorage.setItem("multica_token", t!);
        localStorage.setItem("multica:chat:isOpen", "false");
      }, token);
      const touchPage = await touchContext.newPage();
      await touchPage.goto(`/${workspaceSlug}/issues/${issue.identifier}`, {
        waitUntil: "domcontentloaded",
      });
      const touchReplyBlock = touchPage.locator(
        `[data-comment-content="${comment.id}"] [data-dynamic-block="html"]`,
      );
      await expect(touchReplyBlock.locator("iframe")).toHaveCSS("height", "140px");
      await expect(touchReplyBlock.locator("[data-dynamic-block-actions]")).toHaveCSS("opacity", "1");
      const touchIframeBox = (await touchReplyBlock.locator("iframe").boundingBox())!;
      await touchPage.touchscreen.tap(
        touchIframeBox.x + touchIframeBox.width - 12 - 32,
        touchIframeBox.y + 10 + 12,
      );
      await expect(
        touchReplyBlock.locator("iframe").contentFrame().locator("#filter"),
      ).toHaveText("Filtered");
      await expect(touchPage.getByRole("dialog")).toHaveCount(0);
    } finally {
      await touchContext.close();
    }
  });

  // Regression (MUL-11755): pressing Enter on Source/Preview must keep keyboard
  // focus on the toggle button for consecutive round-trips on titled & untitled blocks.
  test("keyboard Enter toggles Source and Preview back and forth without losing focus", async ({
    page,
  }) => {
    const issue = await api.createIssue("Keyboard view toggle focus");
    const comment = await api.createComment(
      issue.id,
      [
        '```html title="Latency"',
        '<style>body{margin:0}</style><main style="height:120px">Titled</main>',
        "```",
        "",
        "```html",
        '<style>body{margin:0}</style><main style="height:120px">Untitled</main>',
        "```",
      ].join("\n"),
    );
    await page.goto(`/${workspaceSlug}/issues/${issue.identifier}`, {
      waitUntil: "domcontentloaded",
    });
    const blocks = page.locator(`[data-comment-content="${comment.id}"] [data-dynamic-block="html"]`);
    await expect(blocks).toHaveCount(2);

    for (const index of [0, 1]) {
      const block = blocks.nth(index);
      const header = block.locator("[data-dynamic-block-header]");
      const initialHeaderHeight = (await header.boundingBox())!.height;

      const sourceBtn = block.getByRole("button", { name: "Source", exact: true });
      await sourceBtn.focus();
      await expect(sourceBtn).toBeFocused();

      await page.keyboard.press("Enter");
      const previewBtn = block.getByRole("button", { name: "Preview", exact: true });
      await expect(previewBtn).toBeVisible();
      await expect(previewBtn).toBeFocused();
      expect((await header.boundingBox())!.height).toBe(initialHeaderHeight);

      await page.keyboard.press("Enter");
      await expect(sourceBtn).toBeVisible();
      await expect(sourceBtn).toBeFocused();
      expect((await header.boundingBox())!.height).toBe(initialHeaderHeight);
    }
  });
});

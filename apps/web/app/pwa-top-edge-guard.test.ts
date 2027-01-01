// @vitest-environment node
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import postcss from "postcss";
import tailwind from "@tailwindcss/postcss";
import { beforeAll, describe, expect, it } from "vitest";

/**
 * Guards the iOS 26 standalone PWA top scroll-edge blur fix (MUL-12750).
 *
 * WebKit's `LocalFrameView::fixedContainerEdges(BoxSide::Top)` only suppresses
 * the soft top `UIScrollEdgeEffect` blur when:
 *   1. `apple-mobile-web-app-status-bar-style` is `default` (not `black-translucent`).
 *   2. Hit-testing the top edge hits a real DOM element (not `::before`/`::after`,
 *      which `HitTestResult::setInnerNonSharedNode` unwraps to its host element).
 *   3. That element is `position: fixed`, spans >=90% width, has height > 10px
 *      (`thinBorderWidth = 10`), is visible, and paints an opaque background.
 *   4. Pinned top shells reserve `--pwa-top-inset` so headers never sit behind
 *      the guard when `env(safe-area-inset-top)` resolves to `0px`.
 */

const WEB_APP_DIR = __dirname;
const REPO_ROOT = resolve(WEB_APP_DIR, "../../..");

function collectRules(root: postcss.Root) {
  const entries: {
    atRules: string[];
    selector: string;
    decls: Record<string, string>;
  }[] = [];

  const walk = (container: postcss.Container, atRules: string[]) => {
    container.each((node) => {
      if (node.type === "atrule") {
        walk(node, [...atRules, `@${node.name} ${node.params}`]);
      } else if (node.type === "rule") {
        const decls: Record<string, string> = {};
        node.each((child) => {
          if (child.type === "decl") decls[child.prop] = child.value;
        });
        entries.push({ atRules, selector: node.selector, decls });
      }
    });
  };
  walk(root, []);
  return entries;
}

describe("iOS standalone PWA top edge guard", () => {
  let compiledCss = "";
  let rules: ReturnType<typeof collectRules> = [];

  beforeAll(async () => {
    const entry = resolve(WEB_APP_DIR, "globals.css");
    const built = await postcss([tailwind({ base: dirname(entry) })]).process(
      readFileSync(entry, "utf8"),
      { from: entry },
    );
    compiledCss = built.css;
    rules = collectRules(built.root);
  }, 60_000);

  it("keeps viewport-fit=cover and default status bar style for standalone iOS PWAs", () => {
    const layoutSource = readFileSync(resolve(WEB_APP_DIR, "layout.tsx"), "utf8");
    expect(layoutSource).toMatch(/viewportFit:\s*"cover"/);
    expect(layoutSource).toMatch(
      /appleWebApp:\s*\{[\s\S]*?capable:\s*true[\s\S]*?statusBarStyle:\s*"default"/,
    );
  });

  it("mounts a real hidden DOM element in RootLayout rather than a pseudo-element", () => {
    const layoutSource = readFileSync(resolve(WEB_APP_DIR, "layout.tsx"), "utf8");
    expect(layoutSource).toMatch(
      /<div\b[^>]*aria-hidden="true"[^>]*data-slot="pwa-top-edge-guard"[^>]*className="pwa-top-edge-guard"[^>]*\/>/,
    );
    expect(compiledCss).not.toMatch(/\.pwa-top-edge-guard::(?:before|after)/);
  });

  it("hides the guard outside iOS standalone mode and defaults --pwa-top-inset to safe-area-inset-top", () => {
    const rootDefault = rules.find(
      (r) => r.atRules.length === 0 && r.selector === ":root" && "--pwa-top-inset" in r.decls,
    );
    expect(rootDefault?.decls["--pwa-top-inset"]).toBe("env(safe-area-inset-top)");

    const guardDefault = rules.find(
      (r) => r.atRules.length === 0 && r.selector === ".pwa-top-edge-guard",
    );
    expect(guardDefault?.decls.display).toBe("none");
  });

  it("activates a fixed, full-width, opaque >10px guard only in iOS standalone PWAs", () => {
    const isIosStandalone = (atRules: string[]) =>
      atRules.some((a) => a.includes("@supports") && a.includes("-webkit-touch-callout: none")) &&
      atRules.some((a) => a.includes("@media") && a.includes("display-mode: standalone"));

    const insetOverride = rules.find(
      (r) => isIosStandalone(r.atRules) && r.selector === ":root" && "--pwa-top-inset" in r.decls,
    );
    expect(insetOverride?.decls["--pwa-top-inset"]).toBe("max(env(safe-area-inset-top), 12px)");

    // Ensure the floor stays strictly above WebKit's 10px thinBorderWidth threshold.
    const floorMatch = insetOverride?.decls["--pwa-top-inset"]?.match(/,\s*(\d+)px\)$/);
    expect(Number(floorMatch?.[1])).toBeGreaterThan(10);

    const guardRule = rules.find(
      (r) =>
        isIosStandalone(r.atRules) &&
        r.atRules.length === 2 &&
        r.selector === ".pwa-top-edge-guard",
    );
    expect(guardRule?.decls).toMatchObject({
      display: "block",
      position: "fixed",
      top: "0",
      left: "0",
      right: "0",
      height: "var(--pwa-top-inset)",
      "z-index": "var(--z-chrome)",
      "pointer-events": "none",
      "background-color": "var(--page-canvas)",
    });
    expect(guardRule?.decls["backdrop-filter"]).toBeUndefined();
    expect(guardRule?.decls["-webkit-backdrop-filter"]).toBeUndefined();
  });

  it("matches the top surface background across classic/v1 wide shells, dark attachment previews, and light landing pages", () => {
    const isIosStandalone = (atRules: string[]) =>
      atRules.some((a) => a.includes("@supports") && a.includes("-webkit-touch-callout: none")) &&
      atRules.some((a) => a.includes("@media") && a.includes("display-mode: standalone"));

    const classicWide = rules.find(
      (r) =>
        isIosStandalone(r.atRules) &&
        r.atRules.some((a) => a.includes("48rem")) &&
        r.selector.includes("[data-app-shell]:not([data-app-shell-v1])") &&
        r.selector.includes('[data-slot="app-shell-skeleton"]'),
    );
    expect(classicWide?.decls["background-color"]).toBe("var(--app-shell)");

    const v1Wide = rules.find(
      (r) =>
        isIosStandalone(r.atRules) &&
        r.atRules.some((a) => a.includes("901px")) &&
        r.selector.includes("[data-app-shell][data-app-shell-v1]"),
    );
    expect(v1Wide?.decls["background-color"]).toBe("var(--app-shell)");

    const attachmentPreview = rules.find(
      (r) =>
        isIosStandalone(r.atRules) &&
        r.selector.includes('[data-slot="attachment-preview-standalone"]'),
    );
    expect(attachmentPreview?.decls["background-color"]).toBe("rgb(0 0 0)");

    const landingLight = rules.find(
      (r) => isIosStandalone(r.atRules) && r.selector.includes(".landing-light"),
    );
    expect(landingLight?.decls["background-color"]).toBe("var(--multica-paper)");
  });

  it("wires --pwa-top-inset into full-bleed top shells and emits the Tailwind padding utility", () => {
    const expectedClass = "pt-[var(--pwa-top-inset,env(safe-area-inset-top))]";
    for (const relPath of [
      "packages/views/layout/dashboard-layout.tsx",
      "packages/views/layout/workspace-loader.tsx",
      "packages/views/editor/attachment-preview-modal.tsx",
      "packages/views/attachments/attachment-preview-page.tsx",
    ]) {
      const source = readFileSync(resolve(REPO_ROOT, relPath), "utf8");
      expect(source, relPath).toContain(expectedClass);
    }

    const ptUtility = rules.find(
      (r) =>
        /^var\(--pwa-top-inset,\s*env\(safe-area-inset-top\)\)$/.test(
          r.decls["padding-top"] ?? "",
        ),
    );
    expect(ptUtility).toBeDefined();
  });
});

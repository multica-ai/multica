import assert from "node:assert/strict";
import test from "node:test";
import { resolve } from "node:path";

import {
  isProductSource,
  visualTokenViolations,
} from "./check-ui-visual-tokens.mjs";

const probe = resolve("packages/views/zz-visual-token-probe.tsx");
const findings = (source) =>
  visualTokenViolations(source, probe).map(({ kind, token }) => `${kind}:${token}`);

test("rejects raw Tailwind palette colors, raw shadows, var shadows, cubic-bezier, arbitrary z, and default text size ramp", () => {
  assert.deepEqual(
    findings(`
      const el = (
        <div className="bg-amber-500/10 dark:text-emerald-400 border-rose-600 shadow-md hover:shadow-lg shadow-[var(--menu-shadow)] ease-[cubic-bezier(0.23,1,0.32,1)] z-[100] text-xs md:text-sm text-sm/relaxed text-xs/[1.4]" />
      );
    `),
    [
      "raw-color:bg-amber-500/10",
      "raw-color:dark:text-emerald-400",
      "raw-color:border-rose-600",
      "raw-shadow:shadow-md",
      "raw-shadow:hover:shadow-lg",
      "var-shadow:shadow-[var(--menu-shadow)]",
      "cubic-bezier:ease-[cubic-bezier(0.23,1,0.32,1)]",
      "arbitrary-z:z-[100]",
      "raw-text-size:text-xs",
      "raw-text-size:md:text-sm",
      "raw-text-size:text-sm/relaxed",
      "raw-text-size:text-xs/[1.4]",
    ],
  );
});

test("rejects undefined role-named type scale steps", () => {
  assert.deepEqual(
    findings(`
      const el = (
        <h3 className="text-title-md text-body-sm text-caption-lg text-display-chip-pressed-foreground" />
      );
    `),
    [
      "unknown-text-scale:text-title-md",
      "unknown-text-scale:text-body-sm",
      "unknown-text-scale:text-caption-lg",
    ],
  );
});

test("accepts semantic tokens, role-named typography scale, custom inset shadows, and standard utilities", () => {
  assert.deepEqual(
    findings(`
      const el = (
        <div className="bg-warning/10 text-success border-destructive/30 text-info text-caption text-body text-title shadow-surface shadow-menu shadow-floating shadow-page shadow-board-card shadow-none shadow-[inset_2px_0_0_var(--brand)] ease-ui-out data-ending-style:ease-ui-in z-popover z-devtools z-10 bg-black/90" />
      );
    `),
    [],
  );
});

test("excludes marketing site and test files from product scope", () => {
  assert.equal(isProductSource("packages/views/issues/list.tsx"), true);
  assert.equal(isProductSource("apps/desktop/src/renderer/src/App.tsx"), true);
  assert.equal(isProductSource("apps/web/features/landing/hero.tsx"), false);
  assert.equal(isProductSource("apps/web/app/(landing)/page.tsx"), false);
  assert.equal(isProductSource("packages/views/issues/list.test.tsx"), false);
});

import assert from "node:assert/strict";
import test from "node:test";
import { resolve } from "node:path";

import {
  cssOrphanRadiusViolations,
  radiusScaleViolations,
  radiusViolations,
  spacingGridViolations,
} from "./check-ui-radius-tokens.mjs";

const probe = resolve("packages/views/zz-radius-probe.tsx");

test("rejects bare radius utilities, including directions, variants, and templates", () => {
  const source = `
    const plain = "rounded border";
    const variant = \`hover:rounded data-open:rounded-t \${active ? "rounded-bl" : ""}\`;
  `;
  assert.deepEqual(
    radiusViolations(source, probe).map((finding) => finding.token),
    ["rounded", "hover:rounded", "data-open:rounded-t", "rounded-bl"],
  );
});

test("rejects fixed arbitrary product radii regardless of CSS unit", () => {
  const findings = radiusViolations(
    `const classes = "rounded-[4px] data-open:rounded-t-[0.75rem] rounded-b-[1em]";`,
    probe,
  );
  assert.deepEqual(
    findings.map((finding) => finding.token),
    ["rounded-[4px]", "data-open:rounded-t-[0.75rem]", "rounded-b-[1em]"],
  );
});

test("accepts named, concentric computed, and explicitly allowlisted micro-geometry", () => {
  assert.equal(
    radiusViolations(
      `const classes = "rounded-xs rounded-lg rounded-[max(0px,calc(var(--radius)-2px))]";`,
      probe,
    ).length,
    0,
  );
  assert.equal(
    radiusViolations(
      `const mark = "rounded-[2px]";`,
      resolve("packages/ui/components/ui/chart.tsx"),
    ).length,
    0,
  );
  assert.deepEqual(
    radiusViolations(
      `const legacy = "rounded-[calc(var(--radius)-3px)]";`,
      probe,
    ).map((finding) => finding.token),
    ["rounded-[calc(var(--radius)-3px)]"],
  );
});

test("rejects off-4px-grid container spacing across all product UI files (including packages/ee) while preserving micro-control exceptions", () => {
  const guarded = resolve("packages/views/modals/example-dialog.tsx");
  assert.deepEqual(
    spacingGridViolations(
      `const bad = "p-2.5 py-2.5 pt-2.5 pb-2.5 mt-2.5 mb-2.5 gap-2.5 gap-3.5 px-3.5 mb-3.5 p-[3px] px-2.5 gap-1.5 p-3";`,
      guarded,
    ).map((finding) => finding.token),
    ["p-2.5", "py-2.5", "pt-2.5", "pb-2.5", "mt-2.5", "mb-2.5", "gap-2.5", "gap-3.5", "px-3.5", "mb-3.5", "p-[3px]"],
  );
  assert.deepEqual(
    spacingGridViolations(
      `const ee = "flex items-start gap-2.5 py-2.5 px-2.5";`,
      resolve("packages/ee/secret-scanning/components.tsx"),
    ).map((finding) => finding.token),
    ["gap-2.5", "py-2.5"],
  );
  assert.equal(
    spacingGridViolations(
      `const landing = "p-2.5 py-2.5 gap-2.5 px-3.5";`,
      resolve("apps/web/features/landing/hero.tsx"),
    ).length,
    0,
  );
  assert.equal(
    spacingGridViolations(
      `const testFile = "p-2.5 py-2.5 gap-2.5 px-3.5";`,
      resolve("packages/views/modals/example.test.tsx"),
    ).length,
    0,
  );
});

test("rejects orphan 1.25x radius math in base.css", () => {
  assert.equal(cssOrphanRadiusViolations(`.mc-toast-card { border-radius: var(--radius-xl); }`).length, 0);
  assert.equal(cssOrphanRadiusViolations(`.mc-toast-card { border-radius: calc(var(--radius) * 1.25); }`).length, 1);
});

test("keeps the mobile radius scale aligned with resolved web tokens", () => {
  const webTokens = `
    --radius-xs: calc(var(--radius) * 0.375);
    --radius-sm: calc(var(--radius) * 0.5);
    --radius-md: calc(var(--radius) * 0.75);
    --radius-lg: var(--radius);
    --radius-xl: calc(var(--radius) * 1.5);
    --radius-2xl: calc(var(--radius) * 2);
    --radius-3xl: calc(var(--radius) * 2.5);
    --radius-4xl: calc(var(--radius) * 3);
    --radius: 0.5rem;
  `;
  const aligned = { xs: 3, sm: 4, md: 6, lg: 8, xl: 12, "2xl": 16, "3xl": 20, "4xl": 24 };
  assert.deepEqual(radiusScaleViolations(webTokens, aligned), []);
  assert.deepEqual(
    radiusScaleViolations(webTokens, { ...aligned, xl: 10 }),
    ["xl: web=12px mobile=10px"],
  );
});

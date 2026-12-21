import assert from "node:assert/strict";
import test from "node:test";
import { planViewsPrRun } from "./run-views-tests-pr.mjs";

test("selects related mode for TS/TSX edits inside packages/views", () => {
  const plan = planViewsPrRun([
    "packages/views/chat/components/stick-to-bottom.ts",
    "packages/views/chat/components/chat-message-list.autoscroll.test.tsx",
  ]);
  assert.equal(plan.mode, "related");
  assert.deepEqual(plan.relatedFiles, [
    "chat/components/chat-message-list.autoscroll.test.tsx",
    "chat/components/stick-to-bottom.ts",
  ]);
});

test("selects guards-only mode when only app UI files referenced by static views guards change", () => {
  const plan = planViewsPrRun([
    "apps/web/app/layout.tsx",
    "apps/web/components/header.tsx",
    "apps/desktop/src/renderer/App.tsx",
  ]);
  assert.equal(plan.mode, "guards-only");
});

test("uses related mode when both packages/views TS files and app UI files change", () => {
  const plan = planViewsPrRun([
    "packages/views/chat/components/stick-to-bottom.ts",
    "apps/web/app/layout.tsx",
  ]);
  assert.equal(plan.mode, "related");
  assert.deepEqual(plan.relatedFiles, ["chat/components/stick-to-bottom.ts"]);
});

test("falls back to full (Turbo cache eligible) when only unrelated frontend apps change", () => {
  const plan = planViewsPrRun(["apps/web/features/landing/i18n/en.ts", "apps/collab/src/server.ts"]);
  assert.equal(plan.mode, "full");
  assert.equal(plan.reason, "turbo-cache-eligible");
});

test("fails closed to full on shared dependencies, test harnesses, locales, configs, non-JS views assets, or deletions", () => {
  for (const files of [
    [],
    ["packages/core/types/issue.ts"],
    ["packages/ui/components/ui/button.tsx"],
    ["packages/ee/index.ts"],
    ["packages/views/test/setup.ts"],
    ["packages/views/locales/en/issues.json"],
    ["packages/views/vitest.config.ts"],
    ["packages/views/common/tokens.css"],
    ["docs/theming.md"],
    ["apps/mobile/package.json"],
    ["pnpm-lock.yaml"],
    [".github/workflows/ci.yml"],
  ]) {
    const plan = planViewsPrRun(files);
    assert.equal(plan.mode, "full", `expected full for ${JSON.stringify(files)}`);
  }

  const deletedPlan = planViewsPrRun(["packages/views/chat/removed.ts"], { fileExists: () => false });
  assert.equal(deletedPlan.mode, "full");
  assert.match(deletedPlan.reason, /^deleted-views-file:/);

  const manyFiles = Array.from({ length: 31 }, (_, i) => `packages/views/chat/f${i}.ts`);
  const largePlan = planViewsPrRun(manyFiles);
  assert.equal(largePlan.mode, "full");
  assert.match(largePlan.reason, /^too-many-views-files:/);
});

import assert from "node:assert/strict";
import { dirname, resolve } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { planViewsPrRun, scanLocaleConsumers } from "./run-views-tests-pr.mjs";

const stubScanner = {
  findEnNamespaceConsumers: (ns) =>
    ns === "common"
      ? Array.from({ length: 150 }, (_, i) => `mod/file-${i}.tsx`)
      : [`${ns}/${ns}-page.tsx`, `${ns}/${ns}-page.test.tsx`],
  findNonEnLocaleTests: (locale) => ["test/i18n.test.ts", `locales/${locale}-check.test.tsx`],
};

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

test("selects direct-tests mode when only views test files change", () => {
  const plan = planViewsPrRun([
    "packages/views/chat/components/chat-message-list.autoscroll.test.tsx",
  ]);
  assert.equal(plan.mode, "direct-tests");
  assert.deepEqual(plan.relatedFiles, [
    "chat/components/chat-message-list.autoscroll.test.tsx",
  ]);
});

test("traces packages/core, packages/ui, and packages/plugin-sdk source files via related mode", () => {
  const plan = planViewsPrRun([
    "packages/core/navigation/index.ts",
    "packages/ui/components/common/copy-check-icon.tsx",
    "packages/plugin-sdk/protocol.ts",
  ]);
  assert.equal(plan.mode, "related");
  assert.deepEqual(plan.relatedFiles, [
    "../core/navigation/index.ts",
    "../plugin-sdk/protocol.ts",
    "../ui/components/common/copy-check-icon.tsx",
  ]);
});

test("skips views tests when only unit tests inside sibling packages (core/ui/plugin-sdk) change", () => {
  const plan = planViewsPrRun([
    "packages/ui/components/common/__tests__/copy-check-icon.test.tsx",
    "packages/core/navigation/store.test.ts",
    "packages/ee/secret-scanning/components.test.tsx",
  ]);
  assert.equal(plan.mode, "skip");
  assert.equal(plan.reason, "dep-tests-only");
});

test("real locale consumer scanner scopes docs/skills, includes ru/mcp locale guards, and fails closed on common", () => {
  const viewsDir = resolve(dirname(fileURLToPath(import.meta.url)), "../packages/views");
  const scanner = scanLocaleConsumers(viewsDir);

  const docsPlan = planViewsPrRun(["packages/views/locales/en/docs.json"], scanner);
  assert.equal(docsPlan.mode, "related");
  assert.ok(docsPlan.relatedFiles.some((f) => f.startsWith("docs/")));

  const commonPlan = planViewsPrRun(["packages/views/locales/en/common.json"], scanner);
  assert.equal(commonPlan.mode, "full");
  assert.match(commonPlan.reason, /^high-fanout-locale:en\/common\.json:/);

  const ruPlan = planViewsPrRun(["packages/views/locales/ru/settings.json"], scanner);
  assert.equal(ruPlan.mode, "direct-tests");
  assert.ok(ruPlan.relatedFiles.includes("locales/russian-plurals.test.ts"));
  assert.ok(ruPlan.relatedFiles.includes("test/i18n.test.ts"));

  const zhAgentsPlan = planViewsPrRun(["packages/views/locales/zh-Hans/agents.json"], scanner);
  assert.equal(zhAgentsPlan.mode, "direct-tests");
  assert.ok(zhAgentsPlan.relatedFiles.includes("locales/mcp.test.ts"));
  assert.ok(zhAgentsPlan.relatedFiles.includes("test/i18n.test.ts"));
});

test("skips views tests for unrelated packages/ee files and guards packages/ee/index.ts and EE locales", () => {
  for (const eeFile of [
    "packages/ee/secret-scanning/components.tsx",
    "packages/ee/secret-scanning/secret-scanning.test.tsx",
  ]) {
    const unrelated = planViewsPrRun([eeFile]);
    assert.equal(unrelated.mode, "skip", `expected skip for ${eeFile}`);
    assert.equal(unrelated.reason, "ee-non-views-only");
  }

  const withViewsEdit = planViewsPrRun([
    "packages/ee/secret-scanning/components.tsx",
    "packages/views/chat/components/stick-to-bottom.ts",
  ]);
  assert.equal(withViewsEdit.mode, "related");
  assert.deepEqual(withViewsEdit.relatedFiles, ["chat/components/stick-to-bottom.ts"]);

  const withEeGuard = planViewsPrRun([
    "packages/ee/secret-scanning/components.tsx",
    "packages/ee/index.ts",
  ]);
  assert.equal(withEeGuard.mode, "guards-only");

  for (const guardFile of [
    "packages/ee/index.ts",
    "packages/ee/project-folders/locales/en.json",
  ]) {
    const plan = planViewsPrRun([guardFile]);
    assert.equal(plan.mode, "guards-only", `expected guards-only for ${guardFile}`);
  }
});

test("scopes English locale JSON edits to namespace consumers and fails closed on high-fanout namespaces", () => {
  const docsPlan = planViewsPrRun(["packages/views/locales/en/docs.json"], stubScanner);
  assert.equal(docsPlan.mode, "related");
  assert.deepEqual(docsPlan.relatedFiles, [
    "docs/docs-page.test.tsx",
    "docs/docs-page.tsx",
    "locales/mcp.test.ts",
    "locales/russian-plurals.test.ts",
    "test/i18n.test.ts",
  ]);

  const commonPlan = planViewsPrRun(["packages/views/locales/en/common.json"], stubScanner);
  assert.equal(commonPlan.mode, "full");
  assert.match(commonPlan.reason, /^high-fanout-locale:en\/common\.json:/);
});

test("scopes non-English locale JSON edits to direct locale tests plus locale guards", () => {
  const plan = planViewsPrRun(["packages/views/locales/zh-Hans/docs.json"], stubScanner);
  assert.equal(plan.mode, "direct-tests");
  assert.deepEqual(plan.relatedFiles, [
    "locales/mcp.test.ts",
    "locales/russian-plurals.test.ts",
    "locales/zh-Hans-check.test.tsx",
    "test/i18n.test.ts",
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

test("fails closed to full on shared assets, test harnesses, locale registrations, configs, or deletions", () => {
  for (const files of [
    [],
    ["packages/ui/styles/tokens.css"],
    ["packages/views/test/setup.ts"],
    ["packages/views/locales/index.ts"],
    ["packages/views/locales/en.ts"],
    ["packages/views/vitest.config.ts"],
    ["packages/views/common/tokens.css"],
    ["docs/theming.md"],
    ["apps/mobile/package.json"],
    ["pnpm-lock.yaml"],
    [".github/workflows/ci.yml"],
  ]) {
    const plan = planViewsPrRun(files, stubScanner);
    assert.equal(plan.mode, "full", `expected full for ${JSON.stringify(files)}`);
  }

  const deletedViews = planViewsPrRun(["packages/views/chat/removed.ts"], {
    ...stubScanner,
    fileExists: () => false,
  });
  assert.equal(deletedViews.mode, "full");
  assert.match(deletedViews.reason, /^deleted-views-file:/);

  const deletedCore = planViewsPrRun(["packages/core/navigation/removed.ts"], {
    ...stubScanner,
    fileExists: () => false,
  });
  assert.equal(deletedCore.mode, "full");
  assert.match(deletedCore.reason, /^deleted-shared-file:/);

  const deletedLocale = planViewsPrRun(["packages/views/locales/en/docs.json"], {
    ...stubScanner,
    fileExists: () => false,
  });
  assert.equal(deletedLocale.mode, "full");
  assert.match(deletedLocale.reason, /^deleted-locale-file:/);

  const manyFiles = Array.from({ length: 31 }, (_, i) => `packages/views/chat/f${i}.ts`);
  const largePlan = planViewsPrRun(manyFiles, stubScanner);
  assert.equal(largePlan.mode, "full");
  assert.match(largePlan.reason, /^too-many-views-files:/);
});

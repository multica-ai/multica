import assert from "node:assert/strict";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { ESLint } from "eslint";

function eslintFor(relDir) {
  return new ESLint({ cwd: fileURLToPath(new URL(relDir, import.meta.url)) });
}

async function ruleCount(eslint, code, filePath, ruleId) {
  const [result] = await eslint.lintText(code, { filePath });
  return result.messages.filter((m) => m.ruleId === ruleId).length;
}

test("packages/ui rejects @multica/core, @multica/views, next/*, and react-router-dom imports", async () => {
  const eslint = eslintFor("../../packages/ui");
  for (const mod of ["@multica/core", "@multica/core/types", "@multica/views/layout", "next/link", "react-router-dom"]) {
    assert.equal(
      await ruleCount(eslint, `import { x } from "${mod}";\nexport { x };\n`, "components/ui/probe.tsx", "no-restricted-imports"),
      1,
      mod,
    );
  }
  assert.equal(
    await ruleCount(eslint, `import { Plus } from "@multica/ui/icons";\nexport { Plus };\n`, "components/ui/probe.tsx", "no-restricted-imports"),
    0,
  );
});

test("packages/views rejects next/* and react-router-dom in source and tests, plus vi.mock of routers", async () => {
  const eslint = eslintFor("../../packages/views");
  for (const mod of ["next/navigation", "next/link", "react-router-dom"]) {
    assert.equal(
      await ruleCount(eslint, `import { x } from "${mod}";\nexport { x };\n`, "issues/probe.tsx", "no-restricted-imports"),
      1,
      `source:${mod}`,
    );
    assert.equal(
      await ruleCount(eslint, `import { x } from "${mod}";\nexport { x };\n`, "issues/probe.test.tsx", "no-restricted-imports"),
      1,
      `test:${mod}`,
    );
    assert.equal(
      await ruleCount(eslint, `import { vi } from "vitest";\nvi.mock("${mod}", () => ({}));\n`, "issues/probe.test.tsx", "no-restricted-syntax"),
      1,
      `mock:${mod}`,
    );
  }
  assert.equal(
    await ruleCount(eslint, `import { vi } from "vitest";\nvi.mock("next/navigation", () => ({}));\n`, "dev-toolbar/probe.test.tsx", "no-restricted-syntax"),
    1,
    "dev-toolbar test still rejects router mocks",
  );
  assert.equal(
    await ruleCount(eslint, `import { vi } from "vitest";\nvi.mock("@multica/core/api", () => ({}));\n`, "issues/probe.test.tsx", "no-restricted-syntax"),
    0,
  );
});

test("packages/core rejects direct api.* calls inside Zustand stores outside auth/store.ts", async () => {
  const eslint = eslintFor("../../packages/core");
  const badStore = `
import { create } from "zustand";
import { api } from "../api";
export const useProbeStore = create<{ load: () => void }>(() => ({
  load: () => { void api.listIssues({}); },
}));
`;
  assert.equal(
    await ruleCount(eslint, badStore, "issues/probe-store.ts", "multica-store/no-api-in-zustand-store"),
    1,
  );
  assert.equal(
    await ruleCount(eslint, badStore, "auth/store.ts", "multica-store/no-api-in-zustand-store"),
    0,
  );
  const goodHelperNextToStore = `
import { create } from "zustand";
import { api } from "../api";
export const useProbeStore = create<{ count: number }>(() => ({ count: 0 }));
export async function fetchFromQuery() { return api.listIssues({}); }
`;
  assert.equal(
    await ruleCount(eslint, goodHelperNextToStore, "issues/probe-store.ts", "multica-store/no-api-in-zustand-store"),
    0,
  );
});

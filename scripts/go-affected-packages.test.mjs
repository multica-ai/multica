import assert from "node:assert/strict";
import test from "node:test";
import {
  MODULE_PREFIX,
  parseConcatenatedJSON,
  REPO_WIDE_GUARD_PACKAGES,
  selectAffectedPackages,
} from "./go-affected-packages.mjs";

const SAMPLE_PACKAGES = [
  { ImportPath: `${MODULE_PREFIX}/internal/daemon`, Deps: [`${MODULE_PREFIX}/pkg/agent`] },
  { ImportPath: `${MODULE_PREFIX}/cmd/multica`, Deps: [`${MODULE_PREFIX}/internal/daemon`, `${MODULE_PREFIX}/pkg/agent`] },
  { ImportPath: `${MODULE_PREFIX}/pkg/agent`, Deps: [] },
  { ImportPath: `${MODULE_PREFIX}/internal/service`, Deps: [] },
  { ImportPath: `${MODULE_PREFIX}/internal/handler`, Deps: [`${MODULE_PREFIX}/internal/service`] },
  {
    ImportPath: `${MODULE_PREFIX}/internal/helper_consumer`,
    Deps: [],
    XTestImports: [`${MODULE_PREFIX}/internal/testhelper`],
  },
  { ImportPath: `${MODULE_PREFIX}/internal/testhelper`, Deps: [`${MODULE_PREFIX}/internal/service`] },
  { ImportPath: `${MODULE_PREFIX}/cmd/migrate`, Deps: [] },
  ...REPO_WIDE_GUARD_PACKAGES.map((ImportPath) => ({ ImportPath, Deps: [] })),
];

test("parseConcatenatedJSON parses multi-object go list streams with braces inside strings", () => {
  const stream = `{\n  "ImportPath": "a",\n  "Note": "{not a brace}"\n}\n{\n  "ImportPath": "b"\n}\n`;
  assert.deepEqual(parseConcatenatedJSON(stream), [
    { ImportPath: "a", Note: "{not a brace}" },
    { ImportPath: "b" },
  ]);
});

test("selects direct package, transitive reverse Deps, transitive TestImports/XTestImports, and repo-wide guards", () => {
  const res = selectAffectedPackages(["server/internal/service/issue.go"], SAMPLE_PACKAGES);
  assert.equal(res.mode, "subset");
  assert.deepEqual(res.packages, [
    ...REPO_WIDE_GUARD_PACKAGES,
    `${MODULE_PREFIX}/internal/handler`,
    `${MODULE_PREFIX}/internal/helper_consumer`,
    `${MODULE_PREFIX}/internal/service`,
    `${MODULE_PREFIX}/internal/testhelper`,
  ].sort());
});

test("test-only Go edits select only the owning package plus repo-wide guards without downstream packages", () => {
  const res = selectAffectedPackages(["server/pkg/agent/pi_test.go"], SAMPLE_PACKAGES);
  assert.equal(res.mode, "subset");
  assert.deepEqual(res.packages, [
    ...REPO_WIDE_GUARD_PACKAGES,
    `${MODULE_PREFIX}/pkg/agent`,
  ].sort());
});

test("daemon-only Go edits skip handler, agent, and migrate packages", () => {
  const res = selectAffectedPackages(["server/internal/daemon/gc.go"], SAMPLE_PACKAGES);
  assert.equal(res.mode, "subset");
  assert.deepEqual(res.packages, [
    ...REPO_WIDE_GUARD_PACKAGES,
    `${MODULE_PREFIX}/cmd/multica`,
    `${MODULE_PREFIX}/internal/daemon`,
  ].sort());
});

test("fails closed to ALL on non-server changes, non-Go files, migrations, go.mod, or unlisted packages", () => {
  for (const files of [
    [],
    ["packages/core/types/inbox.ts"],
    [".github/workflows/ci.yml"],
    ["server/go.mod"],
    ["server/migrations/999_test.up.sql"],
    ["server/internal/handler/reserved_slugs.json"],
    ["server/internal/integrations/vcs/testdata/hook.json"],
    ["server/internal/deletedpkg/foo.go"],
  ]) {
    const res = selectAffectedPackages(files, SAMPLE_PACKAGES);
    assert.equal(res.mode, "all", `expected ALL for ${JSON.stringify(files)}`);
  }
});

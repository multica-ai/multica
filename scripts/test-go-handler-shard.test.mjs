import assert from "node:assert/strict";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import {
  buildRegexChunks,
  HANDLER_IMPORT_PATH,
  isPackageAllowed,
  parseListedTests,
  partitionShardTests,
} from "./test-go-handler-shard.mjs";

test("parseListedTests extracts only valid top-level Test* names in sorted unique order", () => {
  const out = [
    "some diagnostic output",
    "TestZebra",
    "TestAlpha_1",
    "TestAlpha_1",
    "BenchmarkFoo",
    "ok  github.com/multica-ai/multica/server/internal/handler",
    "TestMiddle",
  ].join("\n");
  assert.deepEqual(parseListedTests(out), ["TestAlpha_1", "TestMiddle", "TestZebra"]);
});

test("partitionShardTests covers 100% of tests with zero overlap and balanced counts", () => {
  const all = Array.from({ length: 100 }, (_, i) => `TestCase_${String(i).padStart(3, "0")}`);
  const s1 = partitionShardTests(all, 1, 3);
  const s2 = partitionShardTests(all, 2, 3);
  const s3 = partitionShardTests(all, 3, 3);
  assert.equal(s1.length, 34);
  assert.equal(s2.length, 33);
  assert.equal(s3.length, 33);

  const combined = [...s1, ...s2, ...s3].sort();
  assert.deepEqual(combined, all);
  const set1 = new Set(s1);
  assert.equal(s2.some((x) => set1.has(x)), false);
  assert.equal(s3.some((x) => set1.has(x)), false);
});

test("buildRegexChunks bounds every chunk below maxChunkBytes and matches every name exactly", () => {
  const names = Array.from({ length: 200 }, (_, i) => `TestLongHandlerScenarioName_${String(i).padStart(4, "0")}`);
  const chunks = buildRegexChunks(names, 512);
  assert.ok(chunks.length > 5);
  for (const chunk of chunks) {
    assert.ok(Buffer.byteLength(chunk, "utf8") <= 512, `chunk exceeded 512 bytes: ${chunk.length}`);
  }
  const regexes = chunks.map((c) => new RegExp(c));
  for (const name of names) {
    const matches = regexes.filter((re) => re.test(name));
    assert.equal(matches.length, 1, `${name} should match exactly 1 chunk`);
  }
  // Ensure prefix collisions do not match unintended tests.
  assert.equal(regexes.some((re) => re.test("TestLongHandlerScenarioName_0000_Extra")), false);
});

test("isPackageAllowed respects ALL and package allowlists", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "handler-shard-test-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));

  const allFile = join(dir, "all.txt");
  writeFileSync(allFile, "ALL\n");
  assert.equal(isPackageAllowed(allFile), true);

  const hitFile = join(dir, "hit.txt");
  writeFileSync(hitFile, `github.com/multica-ai/multica/server/internal/daemon\n${HANDLER_IMPORT_PATH}\n`);
  assert.equal(isPackageAllowed(hitFile), true);

  const missFile = join(dir, "miss.txt");
  writeFileSync(missFile, "github.com/multica-ai/multica/server/internal/daemon\n");
  assert.equal(isPackageAllowed(missFile), false);
});

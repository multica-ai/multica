import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";

import { cacheFileHash, pruneTurboCache, usedHashes } from "./prune-turbo-cache.mjs";

function fixture(t, { cacheFiles, summaries }) {
  const root = mkdtempSync(join(tmpdir(), "prune-turbo-cache-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const cacheDir = join(root, "cache");
  const runsDir = join(root, "runs");
  mkdirSync(cacheDir);
  mkdirSync(runsDir);
  for (const name of cacheFiles) writeFileSync(join(cacheDir, name), "");
  summaries.forEach((tasks, i) => {
    writeFileSync(join(runsDir, `run${i}.json`), JSON.stringify({ tasks }));
  });
  return { cacheDir, runsDir };
}

test("cacheFileHash reads the archive and its sidecars, nothing else", () => {
  assert.equal(cacheFileHash("460d509655fbd934.tar.zst"), "460d509655fbd934");
  assert.equal(cacheFileHash("460d509655fbd934-meta.json"), "460d509655fbd934");
  assert.equal(cacheFileHash("460d509655fbd934-manifest.json"), "460d509655fbd934");
  assert.equal(cacheFileHash("README"), null);
  assert.equal(cacheFileHash("460d509655fbd934.tar.zst.tmp"), null);
});

test("usedHashes merges every summary in the runs directory", (t) => {
  const { runsDir } = fixture(t, {
    cacheFiles: [],
    summaries: [[{ hash: "aaa" }, { hash: "bbb" }], [{ hash: "ccc" }, { hash: "" }, {}]],
  });
  assert.deepEqual([...usedHashes(runsDir)].sort(), ["aaa", "bbb", "ccc"]);
});

test("pruneTurboCache keeps this run's tasks and drops everything else", (t) => {
  const { cacheDir, runsDir } = fixture(t, {
    cacheFiles: [
      "aaa.tar.zst", "aaa-meta.json", "aaa-manifest.json",
      "bbb.tar.zst", "bbb-meta.json",
      "ddd.tar.zst", "ddd-meta.json",
      "stray",
    ],
    summaries: [[{ hash: "aaa" }], [{ hash: "bbb" }, { hash: "ccc" }]],
  });
  const { kept, removed } = pruneTurboCache(cacheDir, runsDir);
  assert.equal(kept, 3);
  assert.deepEqual(removed.sort(), ["ddd-meta.json", "ddd.tar.zst", "stray"]);
  assert.deepEqual(readdirSync(cacheDir).sort(), [
    "aaa-manifest.json", "aaa-meta.json", "aaa.tar.zst", "bbb-meta.json", "bbb.tar.zst",
  ]);
});

test("pruneTurboCache refuses to empty the cache without a summary", (t) => {
  const { cacheDir, runsDir } = fixture(t, { cacheFiles: ["aaa.tar.zst"], summaries: [] });
  assert.throws(() => pruneTurboCache(cacheDir, runsDir), /No task hashes/);
  assert.deepEqual(readdirSync(cacheDir), ["aaa.tar.zst"]);
});

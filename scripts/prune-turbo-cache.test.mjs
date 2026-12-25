import assert from "node:assert/strict";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { pruneTurboCache } from "./prune-turbo-cache.mjs";

function makeTempDirs(t) {
  const root = mkdtempSync(join(tmpdir(), "prune-turbo-cache-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const cacheDir = join(root, "cache");
  const runsDir = join(root, "runs");
  mkdirSync(cacheDir, { recursive: true });
  mkdirSync(runsDir, { recursive: true });
  return { root, cacheDir, runsDir };
}

test("keeps cache artifacts for active hit and miss hashes and removes stale entries", (t) => {
  const { cacheDir, runsDir } = makeTempDirs(t);
  writeFileSync(
    join(runsDir, "run-1.json"),
    JSON.stringify({
      tasks: [
        { taskId: "@multica/core#typecheck", hash: "799618c04830d687", cache: { status: "HIT" } },
        { taskId: "@multica/web#build", hash: "abcdef0123456789", cache: { status: "MISS" } },
      ],
    }),
  );

  for (const name of [
    "799618c04830d687.tar.zst",
    "799618c04830d687-meta.json",
    "799618c04830d687-manifest.json",
    "abcdef0123456789.tar.zst",
    "deadbeef00000001.tar.zst",
    "deadbeef00000001-meta.json",
    "stray.tmp",
  ]) {
    writeFileSync(join(cacheDir, name), "payload");
  }

  const result = pruneTurboCache({ cacheDir, runsDir });
  assert.equal(result.pruned, true);
  assert.equal(result.activeHashes, 2);
  assert.equal(result.keptFiles, 4);
  assert.equal(result.removedFiles, 3);
  assert.equal(existsSync(join(cacheDir, "799618c04830d687.tar.zst")), true);
  assert.equal(existsSync(join(cacheDir, "799618c04830d687-meta.json")), true);
  assert.equal(existsSync(join(cacheDir, "799618c04830d687-manifest.json")), true);
  assert.equal(existsSync(join(cacheDir, "abcdef0123456789.tar.zst")), true);
  assert.equal(existsSync(join(cacheDir, "deadbeef00000001.tar.zst")), false);
  assert.equal(existsSync(join(cacheDir, "deadbeef00000001-meta.json")), false);
  assert.equal(existsSync(join(cacheDir, "stray.tmp")), false);
});

test("fails safe without deleting cache entries when no run summary exists", (t) => {
  const { cacheDir, runsDir } = makeTempDirs(t);
  writeFileSync(join(cacheDir, "799618c04830d687.tar.zst"), "keep-me");

  const result = pruneTurboCache({ cacheDir, runsDir });
  assert.equal(result.pruned, false);
  assert.equal(result.reason, "no-active-hashes");
  assert.equal(existsSync(join(cacheDir, "799618c04830d687.tar.zst")), true);
});

test("reports pruned=false when no cache files match the active hashes", (t) => {
  const { cacheDir, runsDir } = makeTempDirs(t);
  writeFileSync(
    join(runsDir, "run-1.json"),
    JSON.stringify({ tasks: [{ taskId: "@multica/core#typecheck", hash: "799618c04830d687" }] }),
  );
  writeFileSync(join(cacheDir, "deadbeef00000001.tar.zst"), "stale");

  const result = pruneTurboCache({ cacheDir, runsDir });
  assert.equal(result.pruned, false);
  assert.equal(result.reason, "no-matching-cache-files");
  assert.equal(result.removedFiles, 1);
});

test("CLI writes pruned output to GITHUB_OUTPUT", (t) => {
  const { root, cacheDir, runsDir } = makeTempDirs(t);
  writeFileSync(
    join(runsDir, "run-1.json"),
    JSON.stringify({ tasks: [{ taskId: "@multica/core#typecheck", hash: "799618c04830d687" }] }),
  );
  writeFileSync(join(cacheDir, "799618c04830d687.tar.zst"), "payload");
  const outputPath = join(root, "github-output");
  const script = fileURLToPath(new URL("./prune-turbo-cache.mjs", import.meta.url));

  const run = spawnSync(process.execPath, [script, "--cache-dir", cacheDir, "--runs-dir", runsDir], {
    env: { ...process.env, GITHUB_OUTPUT: outputPath },
    encoding: "utf8",
  });
  assert.equal(run.status, 0, run.stderr);
  assert.match(readFileSync(outputPath, "utf8"), /^pruned=true$/m);
});

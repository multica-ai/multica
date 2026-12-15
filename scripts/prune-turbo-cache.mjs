#!/usr/bin/env node
// Keeps a CI turbo cache to the tasks this job's runs used before it is saved.
// A restored entry plus this run's new outputs only ever grows, so without this
// every published entry would carry every earlier commit's build outputs too.
import { readdirSync, readFileSync, realpathSync, rmSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

// Every task hash named by the run summaries `turbo run --summarize` wrote.
export function usedHashes(runsDir) {
  const hashes = new Set();
  for (const name of readdirSync(runsDir)) {
    if (!name.endsWith(".json")) continue;
    const summary = JSON.parse(readFileSync(join(runsDir, name), "utf8"));
    for (const task of summary.tasks ?? []) {
      if (typeof task.hash === "string" && task.hash !== "") hashes.add(task.hash);
    }
  }
  return hashes;
}

// Cache files are `<hash>.tar.zst` plus `<hash>-<kind>.json` sidecars.
export function cacheFileHash(name) {
  const match = /^([0-9a-f]+)(?:\.tar\.zst|-[a-z]+\.json)$/.exec(name);
  return match ? match[1] : null;
}

// Removes every cache file whose task this job did not run. Refuses to prune
// without a summary: an empty set would otherwise delete the whole cache.
export function pruneTurboCache(cacheDir, runsDir) {
  const keep = usedHashes(runsDir);
  if (keep.size === 0) {
    throw new Error(`No task hashes in ${runsDir}; was turbo run with --summarize?`);
  }
  const removed = [];
  for (const name of readdirSync(cacheDir)) {
    const hash = cacheFileHash(name);
    if (hash !== null && keep.has(hash)) continue;
    rmSync(join(cacheDir, name), { recursive: true, force: true });
    removed.push(name);
  }
  return { kept: keep.size, removed };
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  const [cacheDir, runsDir] = process.argv.slice(2);
  if (!cacheDir || !runsDir) {
    console.error("Usage: node scripts/prune-turbo-cache.mjs <cache-dir> <runs-dir>");
    process.exit(2);
  }
  try {
    const { kept, removed } = pruneTurboCache(cacheDir, runsDir);
    console.log(`Kept files for ${kept} task hashes; removed ${removed.length} files.`);
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}

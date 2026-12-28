#!/usr/bin/env node
// Prunes a rolling Turbo filesystem cache down to the task hashes used by the
// current run (hits and misses alike) before CI saves it from main.
//
// Unlike Go's GOCACHE, Turborepo does not refresh mtime on cache hits, so
// mtime-based pruning would drop every reused entry. Instead, main pushes set
// TURBO_RUN_SUMMARY=true and this script keeps only cache artifacts whose hash
// prefix appears in `.turbo/runs/*.json`.
import { appendFileSync, existsSync, lstatSync, readdirSync, readFileSync, realpathSync, rmSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

function entrySize(targetPath) {
  const stat = lstatSync(targetPath);
  if (!stat.isDirectory()) return stat.size;
  let total = 0;
  for (const child of readdirSync(targetPath)) {
    total += entrySize(join(targetPath, child));
  }
  return total;
}

export function collectActiveHashes(runsDir) {
  const hashes = new Set();
  if (!existsSync(runsDir)) return hashes;
  for (const name of readdirSync(runsDir)) {
    if (!name.endsWith(".json")) continue;
    let parsed;
    try {
      parsed = JSON.parse(readFileSync(join(runsDir, name), "utf8"));
    } catch {
      continue;
    }
    if (!Array.isArray(parsed?.tasks)) continue;
    for (const task of parsed.tasks) {
      if (typeof task?.hash === "string" && /^[0-9a-f]+$/i.test(task.hash)) {
        hashes.add(task.hash.toLowerCase());
      }
    }
  }
  return hashes;
}

export function pruneTurboCache({
  cacheDir = process.env.TURBO_CACHE_DIR || ".turbo/cache",
  runsDir = ".turbo/runs",
} = {}) {
  const activeHashes = collectActiveHashes(runsDir);
  if (activeHashes.size === 0) {
    return {
      pruned: false,
      reason: "no-active-hashes",
      activeHashes: 0,
      keptFiles: 0,
      removedFiles: 0,
      beforeBytes: 0,
      afterBytes: 0,
    };
  }
  if (!existsSync(cacheDir)) {
    return {
      pruned: false,
      reason: "missing-cache-dir",
      activeHashes: activeHashes.size,
      keptFiles: 0,
      removedFiles: 0,
      beforeBytes: 0,
      afterBytes: 0,
    };
  }

  let keptFiles = 0;
  let removedFiles = 0;
  let beforeBytes = 0;
  let afterBytes = 0;

  for (const entry of readdirSync(cacheDir, { withFileTypes: true })) {
    const fullPath = join(cacheDir, entry.name);
    const size = entrySize(fullPath);
    beforeBytes += size;
    const match = /^([0-9a-f]+)(?:[.-].*)?$/i.exec(entry.name);
    if (match && activeHashes.has(match[1].toLowerCase())) {
      keptFiles += 1;
      afterBytes += size;
    } else {
      rmSync(fullPath, { recursive: true, force: true });
      removedFiles += 1;
    }
  }

  return {
    // Do not publish an empty archive under a newer commit SHA prefix.
    pruned: keptFiles > 0,
    reason: keptFiles > 0 ? "ok" : "no-matching-cache-files",
    activeHashes: activeHashes.size,
    keptFiles,
    removedFiles,
    beforeBytes,
    afterBytes,
  };
}

function formatMB(bytes) {
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

function readFlag(argv, name) {
  const i = argv.indexOf(name);
  return i !== -1 && argv[i + 1] ? argv[i + 1] : undefined;
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  const cacheDir = readFlag(process.argv.slice(2), "--cache-dir") ?? (process.env.TURBO_CACHE_DIR || ".turbo/cache");
  const runsDir = readFlag(process.argv.slice(2), "--runs-dir") ?? ".turbo/runs";
  const result = pruneTurboCache({ cacheDir, runsDir });
  if (result.pruned) {
    console.log(
      `Pruned Turbo cache (${cacheDir}): kept ${result.keptFiles} file(s) for ${result.activeHashes} active task(s), removed ${result.removedFiles} stale entry(s) (${formatMB(result.beforeBytes)} -> ${formatMB(result.afterBytes)}).`,
    );
  } else {
    console.log(`Skipped Turbo cache save (${result.reason}) for ${cacheDir}.`);
  }
  if (process.env.GITHUB_OUTPUT) {
    appendFileSync(process.env.GITHUB_OUTPUT, `pruned=${result.pruned}\n`);
  }
}

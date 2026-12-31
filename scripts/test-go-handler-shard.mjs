#!/usr/bin/env node
// Runs a deterministic shard of `server/internal/handler` Go tests by compiling
// the test binary once (`go test -c`) and executing its shard slice in bounded
// `-test.run` regex chunks (staying well under Linux's 128 KB MAX_ARG_STRLEN).
//
// Round-robin assignment over sorted top-level `Test*` names spreads feature
// groups (`TestChat*`, `TestIssue*`, `TestWorkspace*`, ...) evenly across
// shards and guarantees the union of shards 1..N executes 100% of tests once.
import { execFileSync, spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, realpathSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

export const HANDLER_IMPORT_PATH = "github.com/multica-ai/multica/server/internal/handler";
export const REPO_WIDE_SQL_FENCE_TEST = "^TestWorkspaceScopedTablesHaveNoRawInserts$";
export const DEFAULT_MAX_CHUNK_BYTES = 32 * 1024;

const TOP_LEVEL_TEST_RE = /^Test[A-Za-z0-9_]+$/;

export function parseListedTests(stdout) {
  const unique = new Set();
  for (const raw of stdout.split("\n")) {
    const line = raw.trim();
    if (TOP_LEVEL_TEST_RE.test(line)) {
      unique.add(line);
    }
  }
  return [...unique].sort();
}

export function partitionShardTests(testNames, shardIndex, shardTotal) {
  if (!Number.isInteger(shardIndex) || !Number.isInteger(shardTotal) || shardTotal < 1 || shardIndex < 1 || shardIndex > shardTotal) {
    throw new Error(`Invalid shard ${shardIndex}/${shardTotal}`);
  }
  const sorted = [...new Set(testNames)].sort();
  const slice = [];
  for (let i = 0; i < sorted.length; i++) {
    if ((i % shardTotal) + 1 === shardIndex) {
      slice.push(sorted[i]);
    }
  }
  return slice;
}

export function buildRegexChunks(names, maxChunkBytes = DEFAULT_MAX_CHUNK_BYTES) {
  if (names.length === 0) return [];
  const chunks = [];
  let current = [];
  // Account for "^(" + ")$" = 4 bytes.
  let currentBytes = 4;

  for (const name of names) {
    const escaped = name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    const addBytes = (current.length > 0 ? 1 : 0) + Buffer.byteLength(escaped, "utf8");
    if (current.length > 0 && currentBytes + addBytes > maxChunkBytes) {
      chunks.push(`^(${current.join("|")})$`);
      current = [escaped];
      currentBytes = 4 + Buffer.byteLength(escaped, "utf8");
    } else {
      current.push(escaped);
      currentBytes += addBytes;
    }
  }
  if (current.length > 0) {
    chunks.push(`^(${current.join("|")})$`);
  }
  return chunks;
}

export function isPackageAllowed(packagesFile, targetImportPath = HANDLER_IMPORT_PATH) {
  if (!packagesFile) return true;
  const lines = readFileSync(packagesFile, "utf8")
    .split("\n")
    .map((line) => line.trim())
    .filter(Boolean);
  if (lines.includes("ALL")) return true;
  return lines.includes(targetImportPath);
}

function parseArgs(argv) {
  const opts = {
    shard: null,
    race: false,
    packagesFile: null,
    pkgRel: "./internal/handler",
    timeout: "10m",
  };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === "--race") {
      opts.race = true;
    } else if (arg === "--shard" && argv[i + 1]) {
      opts.shard = argv[++i];
    } else if (arg === "--packages-file" && argv[i + 1]) {
      opts.packagesFile = argv[++i];
    } else if (arg === "--pkg" && argv[i + 1]) {
      opts.pkgRel = argv[++i];
    } else if (arg === "--timeout" && argv[i + 1]) {
      opts.timeout = argv[++i];
    } else {
      throw new Error(`Unknown or incomplete option: ${arg}`);
    }
  }
  if (!opts.shard || !/^\d+\/\d+$/.test(opts.shard)) {
    throw new Error("Usage: node scripts/test-go-handler-shard.mjs --shard <index>/<total> [--race] [--packages-file <path>]");
  }
  const [index, total] = opts.shard.split("/").map(Number);
  if (total < 1 || index < 1 || index > total) {
    throw new Error(`Invalid shard: ${opts.shard}`);
  }
  return { ...opts, shardIndex: index, shardTotal: total };
}

function runInherited(cmd, args, options) {
  const res = spawnSync(cmd, args, { ...options, stdio: "inherit" });
  if (res.error) throw res.error;
  if (res.status !== 0) process.exit(res.status ?? 1);
}

function main(argv) {
  let opts;
  try {
    opts = parseArgs(argv);
  } catch (error) {
    console.error(error.message);
    process.exit(2);
  }

  const scriptDir = dirname(fileURLToPath(import.meta.url));
  const repoRoot = resolve(scriptDir, "..");
  const serverDir = join(repoRoot, "server");
  const pkgDir = resolve(serverDir, opts.pkgRel);
  const guardScript = join(scriptDir, "go-test-with-agent-cli-guard.sh");

  const env = { ...process.env };
  if (opts.race) {
    env.GORACE = env.GORACE ? `${env.GORACE} atexit_sleep_ms=0` : "atexit_sleep_ms=0";
  }

  if (opts.packagesFile && !isPackageAllowed(opts.packagesFile)) {
    if (opts.shardIndex === 1) {
      console.log(
        `[handler-shard ${opts.shard}] internal/handler unaffected by this PR; running repo-wide SQL fence guard only (full suite runs in Merge Queue).`,
      );
      const goArgs = ["test", ...(opts.race ? ["-race"] : []), "-run", REPO_WIDE_SQL_FENCE_TEST, opts.pkgRel];
      runInherited(guardScript, ["--", "go", ...goArgs], { cwd: serverDir, env });
    } else {
      console.log(
        `[handler-shard ${opts.shard}] internal/handler unaffected by this PR; SQL fence guard runs on shard 1; skipping (full suite runs in Merge Queue).`,
      );
    }
    return;
  }

  const workDir = mkdtempSync(join(tmpdir(), "multica-handler-shard-"));
  const testBin = join(workDir, "handler.test");
  try {
    const buildArgs = ["test", "-c", ...(opts.race ? ["-race"] : []), "-o", testBin, opts.pkgRel];
    console.log(`[handler-shard ${opts.shard}] Compiling ${opts.pkgRel} test binary...`);
    runInherited("go", buildArgs, { cwd: serverDir, env });

    const listOut = execFileSync(testBin, ["-test.list", "^Test"], {
      cwd: pkgDir,
      env,
      encoding: "utf8",
      maxBuffer: 16 * 1024 * 1024,
      stdio: ["ignore", "pipe", "inherit"],
    });
    const allTests = parseListedTests(listOut);
    if (allTests.length === 0) {
      console.error(`[handler-shard ${opts.shard}] Refusing to pass: no top-level tests listed for ${opts.pkgRel}`);
      process.exit(1);
    }

    const shardTests = partitionShardTests(allTests, opts.shardIndex, opts.shardTotal);
    const chunks = buildRegexChunks(shardTests);
    console.log(
      `[handler-shard ${opts.shard}] Running ${shardTests.length}/${allTests.length} top-level tests in ${chunks.length} chunk(s).`,
    );

    for (let i = 0; i < chunks.length; i++) {
      console.log(`[handler-shard ${opts.shard}] Chunk ${i + 1}/${chunks.length} (${Buffer.byteLength(chunks[i], "utf8")} bytes)...`);
      runInherited(guardScript, ["--", testBin, `-test.timeout=${opts.timeout}`, "-test.run", chunks[i]], {
        cwd: pkgDir,
        env,
      });
    }
  } finally {
    rmSync(workDir, { recursive: true, force: true });
  }
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  main(process.argv.slice(2));
}

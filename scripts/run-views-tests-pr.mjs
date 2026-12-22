#!/usr/bin/env node
// Runs PR-scoped `@multica/views` Vitest tests using Vitest's module-graph
// `related` mode while failing closed to the full Turbo-sharded suite on any
// shared dependency, config, fixture, deletion, or git error.
//
// Used only on `pull_request` in CI's `frontend-views-test` matrix; Merge Queue
// (`merge_group`), `push` to `main`, and scheduled/manual full runs always
// invoke the full 3-shard `turbo test` command directly.
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, realpathSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

export const STATIC_GUARD_TESTS = [
  "common/embed-tokens.test.ts",
  "common/safe-area.test.ts",
  "common/theme-anchors.test.ts",
  "common/theme-variables.test.ts",
  "locales/copy-hygiene.test.ts",
  "locales/parity.test.ts",
  "rich-content/package-exports.test.ts",
];

const MAX_RELATED_FILES = 30;
const VIEWS_SOURCE_EXT = /\.(?:ts|tsx|js|jsx)$/;

const FULL_SUITE_PREFIXES = [
  ".github/",
  "scripts/",
  "patches/",
  "packages/core/",
  "packages/ui/",
  "packages/ee/",
  "packages/plugin-sdk/",
  "packages/vitest-setup/",
  "packages/tsconfig/",
  "packages/eslint-config/",
  "packages/views/test/",
  "packages/views/locales/",
];

const FULL_SUITE_FILES = new Set([
  "package.json",
  "pnpm-lock.yaml",
  "pnpm-workspace.yaml",
  ".npmrc",
  "turbo.json",
  "docs/theming.md",
  "packages/views/package.json",
  "packages/views/tsconfig.json",
  "packages/views/turbo.json",
  "packages/views/vitest.config.ts",
  "packages/views/eslint.config.mjs",
  "packages/views/eslint-i18n-guard.mjs",
]);

const APP_GUARD_PREFIXES = [
  "apps/desktop/src/renderer/",
  "apps/web/app/",
  "apps/web/components/",
];

function isPackageManifest(file) {
  return /^(?:apps|packages)\/[^/]+\/package\.json$/.test(file);
}

export function planViewsPrRun(changedFiles, { fileExists = () => true } = {}) {
  if (!Array.isArray(changedFiles) || changedFiles.length === 0) {
    return { mode: "full", reason: "no-changed-files", relatedFiles: [] };
  }

  const relatedFiles = [];
  let touchesAppGuardInput = false;

  for (const raw of changedFiles) {
    const file = raw.trim();
    if (!file) continue;

    if (
      FULL_SUITE_FILES.has(file) ||
      isPackageManifest(file) ||
      FULL_SUITE_PREFIXES.some((prefix) => file.startsWith(prefix))
    ) {
      return { mode: "full", reason: `shared-input:${file}`, relatedFiles: [] };
    }

    if (file.startsWith("packages/views/")) {
      const rel = file.slice("packages/views/".length);
      if (!VIEWS_SOURCE_EXT.test(rel)) {
        return { mode: "full", reason: `non-js-views-file:${file}`, relatedFiles: [] };
      }
      if (!fileExists(file)) {
        return { mode: "full", reason: `deleted-views-file:${file}`, relatedFiles: [] };
      }
      relatedFiles.push(rel);
      continue;
    }

    if (APP_GUARD_PREFIXES.some((prefix) => file.startsWith(prefix))) {
      touchesAppGuardInput = true;
    }
  }

  if (relatedFiles.length > MAX_RELATED_FILES) {
    return { mode: "full", reason: `too-many-views-files:${relatedFiles.length}`, relatedFiles: [] };
  }

  if (relatedFiles.length > 0) {
    return { mode: "related", reason: "ok", relatedFiles: relatedFiles.sort() };
  }

  if (touchesAppGuardInput) {
    return { mode: "guards-only", reason: "app-ui-inputs-only", relatedFiles: [] };
  }

  // No views files and no app-UI guard inputs changed: Turbo's @multica/views
  // test hash matches main and gets an instant cache hit.
  return { mode: "full", reason: "turbo-cache-eligible", relatedFiles: [] };
}

function readFlag(argv, name) {
  const i = argv.indexOf(name);
  return i !== -1 && argv[i + 1] ? argv[i + 1] : undefined;
}

function runCommand(cmd, args, cwd) {
  const res = spawnSync(cmd, args, { cwd, stdio: "inherit" });
  if (res.error) throw res.error;
  if (res.status !== 0) process.exit(res.status ?? 1);
}

function main(argv) {
  const shard = readFlag(argv, "--shard");
  const base = readFlag(argv, "--base") ?? "HEAD^1";
  const head = readFlag(argv, "--head") ?? "HEAD";
  if (!shard || !/^\d+\/\d+$/.test(shard)) {
    console.error("Usage: node scripts/run-views-tests-pr.mjs --shard <index>/<total> [--base HEAD^1] [--head HEAD]");
    process.exit(2);
  }
  const shardIndex = Number(shard.split("/")[0]);
  const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");

  let changedFiles = null;
  try {
    const out = execFileSync("git", ["diff", "--name-only", base, head], {
      cwd: repoRoot,
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
    });
    changedFiles = out.split("\n").map((line) => line.trim()).filter(Boolean);
  } catch (error) {
    console.error(`[views-pr] mode=full reason=git-diff-failed (${error.message})`);
  }

  const plan = planViewsPrRun(changedFiles, {
    fileExists: (relPath) => existsSync(join(repoRoot, relPath)),
  });

  if (plan.mode === "full") {
    console.log(`[views-pr] mode=full reason=${plan.reason} shard=${shard}`);
    runCommand("pnpm", ["exec", "turbo", "test", "--filter=@multica/views", "--", `--shard=${shard}`], repoRoot);
    return;
  }

  if (plan.mode === "guards-only") {
    console.log(`[views-pr] mode=guards-only reason=${plan.reason} shard=${shard}`);
    if (shardIndex === 1) {
      runCommand("pnpm", ["--filter", "@multica/views", "exec", "vitest", "run", ...STATIC_GUARD_TESTS], repoRoot);
    } else {
      console.log(`[views-pr] shard ${shard}: static guard tests run on shard 1; skipping (full suite runs in Merge Queue).`);
    }
    return;
  }

  console.log(`[views-pr] mode=related files=${plan.relatedFiles.length} shard=${shard}`);
  if (shardIndex === 1) {
    runCommand("pnpm", ["--filter", "@multica/views", "exec", "vitest", "run", ...STATIC_GUARD_TESTS], repoRoot);
  }
  runCommand(
    "pnpm",
    [
      "--filter",
      "@multica/views",
      "exec",
      "vitest",
      "related",
      ...plan.relatedFiles,
      "--run",
      `--shard=${shard}`,
      "--passWithNoTests",
    ],
    repoRoot,
  );
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  main(process.argv.slice(2));
}

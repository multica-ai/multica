#!/usr/bin/env node
// Runs PR-scoped `@multica/views` Vitest tests using Vitest's module-graph
// `related` mode while failing closed to the full Turbo-sharded suite on any
// shared config, harness, high-fanout locale, deletion, or git error.
//
// Used only on `pull_request` in CI's `frontend-views-test` matrix; Merge Queue
// (`merge_group`), `push` to `main`, and scheduled/manual full runs always
// invoke the full sharded `turbo test` command directly.
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, readdirSync, readFileSync, realpathSync } from "node:fs";
import { dirname, join, relative, resolve } from "node:path";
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

export const LOCALE_GUARD_TESTS = [
  "locales/mcp.test.ts",
  "locales/russian-plurals.test.ts",
  "test/i18n.test.ts",
];

const MAX_CHANGED_SOURCE_FILES = 30;
const MAX_LOCALE_CONSUMER_FILES = 120;
const VIEWS_SOURCE_EXT = /\.(?:ts|tsx|js|jsx)$/;
const TEST_FILE_RE = /\.test\.[jt]sx?$/;
const WORKSPACE_TEST_FILE_RE = /(?:^|\/)__tests__\/|\.(?:test|spec)\.[jt]sx?$|^packages\/(?:core|ui|ee|plugin-sdk)\/test\//;
const LOCALE_JSON_RE = /^packages\/views\/locales\/([^/]+)\/([a-z0-9-]+)\.json$/;
const EE_LOCALE_JSON_RE = /^packages\/ee\/project-folders\/locales\/[^/]+\.json$/;
const TRACEABLE_DEP_PREFIXES = [
  "packages/core/",
  "packages/ui/",
  "packages/plugin-sdk/",
];

const FULL_SUITE_PREFIXES = [
  ".github/",
  "scripts/",
  "patches/",
  "packages/vitest-setup/",
  "packages/tsconfig/",
  "packages/eslint-config/",
  "packages/views/test/",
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

function escapeRegExp(value) {
  return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

function walkViewsTsFiles(viewsDir) {
  const out = [];
  function visit(dir) {
    for (const ent of readdirSync(dir, { withFileTypes: true })) {
      if (ent.name === "node_modules") continue;
      const fullPath = join(dir, ent.name);
      if (ent.isDirectory()) {
        visit(fullPath);
      } else if (/\.(?:ts|tsx)$/.test(ent.name)) {
        out.push(fullPath);
      }
    }
  }
  visit(viewsDir);
  return out;
}

export function scanLocaleConsumers(viewsDir) {
  let cachedFiles = null;
  function getFiles() {
    if (cachedFiles) return cachedFiles;
    cachedFiles = walkViewsTsFiles(viewsDir)
      .map((fullPath) => ({
        rel: relative(viewsDir, fullPath).replaceAll("\\", "/"),
        src: readFileSync(fullPath, "utf8"),
      }))
      // Skip locale barrel/registration source files (`locales/index.ts`,
      // `locales/en.ts`, etc.), while keeping `locales/*.test.ts` so domain
      // locale tests (e.g. russian-plurals, mcp) are discovered automatically.
      .filter(({ rel }) => !rel.startsWith("locales/") || TEST_FILE_RE.test(rel));
    return cachedFiles;
  }

  return {
    findEnNamespaceConsumers(namespace) {
      const escaped = escapeRegExp(namespace);
      const useTRe = new RegExp(`\\buseT\\(\\s*(?:["']${escaped}["']|\\[[^\\]]*["']${escaped}["'][^\\]]*\\])`);
      const fixedTRe = new RegExp(`getFixedT\\([^,]+,\\s*["']${escaped}["']`);
      const jsonImportRe = new RegExp(`locales/[^/]+/${escaped}\\.json`);
      const prefixedKeyRe = new RegExp(`["'\`]${escaped}:[a-zA-Z0-9_.-]+["'\`]`);
      const fullBundleRe = /from\s+["'](?:\.\.\/)+locales["']/;

      const matched = [];
      for (const { rel, src } of getFiles()) {
        if (
          useTRe.test(src) ||
          fixedTRe.test(src) ||
          jsonImportRe.test(src) ||
          prefixedKeyRe.test(src) ||
          fullBundleRe.test(src)
        ) {
          matched.push(rel);
        }
      }
      return matched;
    },

    findNonEnLocaleTests(locale) {
      const escaped = escapeRegExp(locale);
      const localeRefRe = new RegExp(`["'\`]${escaped}["'\`]|locales/${escaped}/|from\\s+["'](?:\\.\\.\\/)+locales["']`);
      const matched = [...LOCALE_GUARD_TESTS];
      for (const { rel, src } of getFiles()) {
        if (!TEST_FILE_RE.test(rel)) continue;
        if (localeRefRe.test(src)) {
          matched.push(rel);
        }
      }
      return [...new Set(matched)];
    },
  };
}

export function planViewsPrRun(
  changedFiles,
  {
    fileExists = () => true,
    findEnNamespaceConsumers,
    findNonEnLocaleTests,
  } = {},
) {
  if (!Array.isArray(changedFiles) || changedFiles.length === 0) {
    return { mode: "full", reason: "no-changed-files", relatedFiles: [] };
  }

  const relatedSet = new Set();
  const touchedEnNamespaces = new Set();
  const touchedNonEnLocales = new Set();
  let changedSourceCount = 0;
  let touchesGuardInput = false;
  let hasIgnoredDepTest = false;
  let hasIgnoredEeFile = false;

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

    // `packages/ee` depends on `@multica/views`, not vice versa. Only the two
    // static guard inputs listed in `packages/views/turbo.json` are read by
    // views tests; all other EE files cannot affect `@multica/views`.
    if (file.startsWith("packages/ee/")) {
      if (file === "packages/ee/index.ts" || EE_LOCALE_JSON_RE.test(file)) {
        if (!fileExists(file)) {
          return { mode: "full", reason: `deleted-ee-guard-input:${file}`, relatedFiles: [] };
        }
        touchesGuardInput = true;
      } else {
        hasIgnoredEeFile = true;
      }
      continue;
    }

    // Trace workspace dependency source edits through Vitest's module graph,
    // while ignoring sibling package unit tests that views never imports.
    if (TRACEABLE_DEP_PREFIXES.some((prefix) => file.startsWith(prefix))) {
      if (WORKSPACE_TEST_FILE_RE.test(file)) {
        hasIgnoredDepTest = true;
        continue;
      }
      if (!VIEWS_SOURCE_EXT.test(file)) {
        return { mode: "full", reason: `shared-asset:${file}`, relatedFiles: [] };
      }
      if (!fileExists(file)) {
        return { mode: "full", reason: `deleted-shared-file:${file}`, relatedFiles: [] };
      }
      relatedSet.add(`../${file.slice("packages/".length)}`);
      changedSourceCount++;
      continue;
    }

    if (file.startsWith("packages/views/locales/")) {
      const match = LOCALE_JSON_RE.exec(file);
      if (!match) {
        return { mode: "full", reason: `shared-input:${file}`, relatedFiles: [] };
      }
      if (!fileExists(file)) {
        return { mode: "full", reason: `deleted-locale-file:${file}`, relatedFiles: [] };
      }
      const [, locale, namespace] = match;
      touchesGuardInput = true;
      if (locale === "en") {
        touchedEnNamespaces.add(namespace);
      } else {
        touchedNonEnLocales.add(locale);
      }
      continue;
    }

    if (file.startsWith("packages/views/")) {
      const rel = file.slice("packages/views/".length);
      if (!VIEWS_SOURCE_EXT.test(rel)) {
        return { mode: "full", reason: `non-js-views-file:${file}`, relatedFiles: [] };
      }
      if (!fileExists(file)) {
        return { mode: "full", reason: `deleted-views-file:${file}`, relatedFiles: [] };
      }
      relatedSet.add(rel);
      changedSourceCount++;
      continue;
    }

    if (APP_GUARD_PREFIXES.some((prefix) => file.startsWith(prefix))) {
      touchesGuardInput = true;
    }
  }

  if (changedSourceCount > MAX_CHANGED_SOURCE_FILES) {
    return { mode: "full", reason: `too-many-views-files:${changedSourceCount}`, relatedFiles: [] };
  }

  if (touchedEnNamespaces.size > 0 || touchedNonEnLocales.size > 0) {
    if (!findEnNamespaceConsumers || !findNonEnLocaleTests) {
      return { mode: "full", reason: "locale-scanner-unavailable", relatedFiles: [] };
    }

    let localeConsumerCount = 0;
    for (const namespace of touchedEnNamespaces) {
      const consumers = findEnNamespaceConsumers(namespace);
      localeConsumerCount += consumers.length;
      if (localeConsumerCount > MAX_LOCALE_CONSUMER_FILES) {
        return {
          mode: "full",
          reason: `high-fanout-locale:en/${namespace}.json:${localeConsumerCount}`,
          relatedFiles: [],
        };
      }
      for (const guardTest of LOCALE_GUARD_TESTS) {
        relatedSet.add(guardTest);
      }
      for (const consumer of consumers) {
        relatedSet.add(consumer);
      }
    }

    for (const locale of touchedNonEnLocales) {
      for (const guardTest of LOCALE_GUARD_TESTS) {
        relatedSet.add(guardTest);
      }
      for (const testFile of findNonEnLocaleTests(locale)) {
        relatedSet.add(testFile);
      }
    }
  }

  if (relatedSet.size > 0) {
    const relatedFiles = [...relatedSet].sort();
    const directTestsOnly = relatedFiles.every(
      (file) => !file.startsWith("../") && TEST_FILE_RE.test(file),
    );
    return {
      mode: directTestsOnly ? "direct-tests" : "related",
      reason: "ok",
      relatedFiles,
    };
  }

  if (touchesGuardInput) {
    return { mode: "guards-only", reason: "guard-inputs-only", relatedFiles: [] };
  }

  if (hasIgnoredDepTest || hasIgnoredEeFile) {
    return {
      mode: "skip",
      reason: hasIgnoredDepTest ? "dep-tests-only" : "ee-non-views-only",
      relatedFiles: [],
    };
  }

  // No views files and no guard inputs changed: Turbo's @multica/views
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
  const viewsDir = join(repoRoot, "packages/views");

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

  const localeScanner = scanLocaleConsumers(viewsDir);
  const plan = planViewsPrRun(changedFiles, {
    fileExists: (relPath) => existsSync(join(repoRoot, relPath)),
    ...localeScanner,
  });

  if (plan.mode === "skip") {
    console.log(`[views-pr] mode=skip reason=${plan.reason} shard=${shard}`);
    return;
  }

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

  if (plan.mode === "direct-tests") {
    console.log(`[views-pr] mode=direct-tests files=${plan.relatedFiles.length} shard=${shard}`);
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
        "run",
        ...plan.relatedFiles,
        `--shard=${shard}`,
        "--passWithNoTests",
      ],
      repoRoot,
    );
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

#!/usr/bin/env node
// Computes the minimal set of Go packages affected by a PR diff using the
// exact transitive reverse-import graph from `go list`.
//
// Fail-closed contract: any non-.go change, out-of-server change, missing git
// base, deleted/unlisted package, or error prints `ALL` so scripts/test-go.sh
// runs the full suite. Used on pull_request only; merge_group, push to main,
// and scheduled/manual full runs never narrow Go tests.
import { execFileSync } from "node:child_process";
import { realpathSync } from "node:fs";
import { dirname, posix, resolve } from "node:path";
import { fileURLToPath } from "node:url";

export const MODULE_PREFIX = "github.com/multica-ai/multica/server";

// Packages whose tests walk the whole server/ tree statically rather than
// importing the packages they inspect. Always run on any Go change.
export const REPO_WIDE_GUARD_PACKAGES = [
  `${MODULE_PREFIX}/internal/agentsecret`,
  `${MODULE_PREFIX}/internal/extension`,
  `${MODULE_PREFIX}/internal/testutil`,
];

export function parseConcatenatedJSON(text) {
  const items = [];
  let depth = 0;
  let inString = false;
  let escaped = false;
  let start = -1;

  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (inString) {
      if (escaped) {
        escaped = false;
      } else if (ch === "\\") {
        escaped = true;
      } else if (ch === '"') {
        inString = false;
      }
      continue;
    }
    if (ch === '"') {
      inString = true;
      continue;
    }
    if (ch === "{") {
      if (depth === 0) start = i;
      depth++;
    } else if (ch === "}") {
      depth--;
      if (depth === 0 && start !== -1) {
        items.push(JSON.parse(text.slice(start, i + 1)));
        start = -1;
      }
    }
  }
  if (depth !== 0) {
    throw new Error("Truncated JSON stream from go list");
  }
  return items;
}

export function selectAffectedPackages(changedFiles, packages) {
  if (!Array.isArray(changedFiles) || changedFiles.length === 0) {
    return { mode: "all", reason: "no-changed-files", packages: [] };
  }
  if (!Array.isArray(packages) || packages.length === 0) {
    return { mode: "all", reason: "no-go-packages", packages: [] };
  }

  const known = new Map();
  for (const pkg of packages) {
    if (typeof pkg?.ImportPath === "string") {
      known.set(pkg.ImportPath, {
        importPath: pkg.ImportPath,
        deps: new Set(Array.isArray(pkg.Deps) ? pkg.Deps : []),
        testImports: [
          ...(Array.isArray(pkg.TestImports) ? pkg.TestImports : []),
          ...(Array.isArray(pkg.XTestImports) ? pkg.XTestImports : []),
        ],
      });
    }
  }

  const codeChanged = new Set();
  const testOnlyChanged = new Set();

  for (const rawFile of changedFiles) {
    const file = rawFile.trim();
    if (!file) continue;
    // Any change outside server/ (cross-repo contracts, scripts, workflows,
    // compose/env files) can be read by Go tests over the filesystem.
    if (!file.startsWith("server/")) {
      return { mode: "all", reason: `non-server-change:${file}`, packages: [] };
    }
    // Fail closed on non-Go files (go.mod, go.sum, migrations, embedded JSON,
    // fixtures/testdata read across packages, sqlc.yaml, etc.).
    if (!file.endsWith(".go")) {
      return { mode: "all", reason: `non-go-change:${file}`, packages: [] };
    }
    const rel = file.slice("server/".length);
    const dir = posix.dirname(rel);
    const importPath = dir === "." ? MODULE_PREFIX : `${MODULE_PREFIX}/${dir}`;
    if (!known.has(importPath)) {
      return { mode: "all", reason: `unlisted-package:${importPath}`, packages: [] };
    }
    if (file.endsWith("_test.go")) {
      testOnlyChanged.add(importPath);
    } else {
      codeChanged.add(importPath);
    }
  }

  if (codeChanged.size === 0 && testOnlyChanged.size === 0) {
    return { mode: "all", reason: "no-go-files-classified", packages: [] };
  }

  const selected = new Set([...codeChanged, ...testOnlyChanged]);
  for (const guard of REPO_WIDE_GUARD_PACKAGES) {
    if (known.has(guard)) selected.add(guard);
  }

  if (codeChanged.size > 0) {
    for (const [pkgPath, info] of known.entries()) {
      if (selected.has(pkgPath)) continue;
      let affected = false;
      for (const changed of codeChanged) {
        if (info.deps.has(changed)) {
          affected = true;
          break;
        }
      }
      if (!affected) {
        for (const testImp of info.testImports) {
          if (codeChanged.has(testImp)) {
            affected = true;
            break;
          }
          const testImpInfo = known.get(testImp);
          if (testImpInfo) {
            for (const changed of codeChanged) {
              if (testImpInfo.deps.has(changed)) {
                affected = true;
                break;
              }
            }
          }
          if (affected) break;
        }
      }
      if (affected) selected.add(pkgPath);
    }
  }

  return {
    mode: "subset",
    reason: "ok",
    codeChanged: [...codeChanged].sort(),
    testOnlyChanged: [...testOnlyChanged].sort(),
    packages: [...selected].sort(),
  };
}

function readFlag(argv, name) {
  const i = argv.indexOf(name);
  return i !== -1 && argv[i + 1] ? argv[i + 1] : undefined;
}

function main(argv) {
  const base = readFlag(argv, "--base") ?? "HEAD^1";
  const head = readFlag(argv, "--head") ?? "HEAD";
  const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");

  let changedFiles;
  try {
    const out = execFileSync("git", ["diff", "--name-only", base, head], {
      cwd: repoRoot,
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
    });
    changedFiles = out.split("\n").map((line) => line.trim()).filter(Boolean);
  } catch (error) {
    console.error(`[go-affected] mode=all reason=git-diff-failed (${error.message})`);
    console.log("ALL");
    return;
  }

  let packages;
  try {
    const out = execFileSync(
      "go",
      ["list", "-json=ImportPath,Deps,TestImports,XTestImports", "./..."],
      {
        cwd: resolve(repoRoot, "server"),
        encoding: "utf8",
        maxBuffer: 64 * 1024 * 1024,
        stdio: ["ignore", "pipe", "pipe"],
      },
    );
    packages = parseConcatenatedJSON(out);
  } catch (error) {
    console.error(`[go-affected] mode=all reason=go-list-failed (${error.message})`);
    console.log("ALL");
    return;
  }

  const result = selectAffectedPackages(changedFiles, packages);
  if (result.mode === "all") {
    console.error(`[go-affected] mode=all reason=${result.reason}`);
    console.log("ALL");
    return;
  }

  console.error(
    `[go-affected] mode=subset selected=${result.packages.length}/${packages.length} codeChanged=${result.codeChanged.length} testOnlyChanged=${result.testOnlyChanged.length}`,
  );
  for (const pkg of result.packages) {
    console.log(pkg);
  }
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  main(process.argv.slice(2));
}

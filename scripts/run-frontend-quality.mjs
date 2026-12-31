#!/usr/bin/env node
// Runs the shared frontend quality checks concurrently with buffered output so
// independent read-only scripts do not serialize on a multi-core runner, while
// every failure is still reported together.
import { spawn } from "node:child_process";
import { realpathSync } from "node:fs";
import { availableParallelism } from "node:os";
import { fileURLToPath } from "node:url";

// Ordered longest-first (LPT) so slow checks start immediately and short
// scripts fill the remaining worker slots.
export const CHECKS = [
  { name: "Test repository scripts", command: "pnpm", args: ["test:scripts"] },
  { name: "Check UI focus outlines", command: process.execPath, args: ["scripts/check-ui-focus-outlines.mjs"] },
  { name: "Check UI transition properties", command: process.execPath, args: ["scripts/check-ui-transition-properties.mjs"] },
  { name: "Check for dead code and phantom dependencies (knip)", command: "pnpm", args: ["knip"] },
  { name: "Check packages/ui wildcard exports", command: process.execPath, args: ["scripts/check-ui-wildcard-exports.mjs"] },
  { name: "Check UI radius tokens", command: process.execPath, args: ["scripts/check-ui-radius-tokens.mjs"] },
  { name: "Check tests declare the files they read outside their package", command: process.execPath, args: ["scripts/check-test-cache-inputs.mjs"] },
  { name: "Check UI reduced-motion utilities", command: process.execPath, args: ["scripts/check-ui-reduced-motion.mjs"] },
  { name: "Check UI motion tokens", command: process.execPath, args: ["scripts/check-ui-motion-tokens.mjs"] },
  { name: "Check UI visual tokens", command: process.execPath, args: ["scripts/check-ui-visual-tokens.mjs"] },
  { name: "Check shared dependencies use the pnpm catalog", command: process.execPath, args: ["scripts/check-dependency-catalog.mjs"] },
];

function runOne(check, { cwd, env }) {
  return new Promise((resolve) => {
    const started = performance.now();
    const chunks = [];
    const child = spawn(check.command, check.args, {
      cwd,
      env,
      stdio: ["ignore", "pipe", "pipe"],
    });
    child.stdout.on("data", (chunk) => chunks.push(chunk));
    child.stderr.on("data", (chunk) => chunks.push(chunk));
    child.on("error", (error) => {
      chunks.push(Buffer.from(`${error.message}\n`));
      resolve({
        name: check.name,
        ok: false,
        code: null,
        signal: null,
        durationMs: performance.now() - started,
        output: Buffer.concat(chunks).toString("utf8"),
      });
    });
    child.on("close", (code, signal) => {
      resolve({
        name: check.name,
        ok: code === 0 && signal === null,
        code,
        signal,
        durationMs: performance.now() - started,
        output: Buffer.concat(chunks).toString("utf8"),
      });
    });
  });
}

export async function runChecks(
  checks,
  {
    concurrency = Math.max(1, Math.min(checks.length, availableParallelism())),
    cwd = process.cwd(),
    env = process.env,
  } = {},
) {
  const results = new Array(checks.length);
  let next = 0;

  async function worker() {
    while (next < checks.length) {
      const index = next++;
      results[index] = await runOne(checks[index], { cwd, env });
    }
  }

  const workers = Array.from({ length: Math.max(1, Math.min(concurrency, checks.length)) }, () => worker());
  await Promise.all(workers);
  return results;
}

function formatDuration(ms) {
  return `${(ms / 1000).toFixed(2)}s`;
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) {
  const started = performance.now();
  const requested = Number.parseInt(process.env.FRONTEND_QUALITY_CONCURRENCY ?? "", 10);
  const concurrency = Number.isFinite(requested) && requested > 0
    ? Math.min(requested, CHECKS.length)
    : Math.max(1, Math.min(CHECKS.length, availableParallelism()));

  const results = await runChecks(CHECKS, { concurrency });
  const inActions = process.env.GITHUB_ACTIONS === "true";

  for (const result of results) {
    const status = result.ok ? "PASS" : "FAIL";
    const header = `${status} ${result.name} (${formatDuration(result.durationMs)})`;
    const body = result.output.trimEnd();
    if (inActions) {
      if (result.ok) {
        if (body) {
          console.log(`::group::${header}`);
          console.log(body);
          console.log("::endgroup::");
        } else {
          console.log(header);
        }
      } else {
        console.log(`::error::${header}`);
        if (body) console.log(body);
      }
    } else {
      console.log(header);
      if (!result.ok && body) {
        console.error(body);
      }
    }
  }

  const failed = results.filter((result) => !result.ok);
  console.log(
    `Frontend quality: ${results.length - failed.length}/${results.length} passed in ${formatDuration(performance.now() - started)} (concurrency=${concurrency})`,
  );
  if (failed.length > 0) {
    console.error(`Failed checks (${failed.length}): ${failed.map((result) => result.name).join(", ")}`);
    process.exitCode = 1;
  }
}

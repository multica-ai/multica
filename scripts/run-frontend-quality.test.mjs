import assert from "node:assert/strict";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { CHECKS, runChecks } from "./run-frontend-quality.mjs";

test("CHECKS covers every required frontend quality gate", () => {
  const commands = CHECKS.map((check) => [check.command, ...check.args].join(" "));
  for (const required of [
    "pnpm test:scripts",
    "scripts/check-ui-wildcard-exports.mjs",
    "scripts/check-ui-radius-tokens.mjs",
    "scripts/check-ui-visual-tokens.mjs",
    "scripts/check-ui-reduced-motion.mjs",
    "scripts/check-ui-motion-tokens.mjs",
    "scripts/check-ui-transition-properties.mjs",
    "scripts/check-ui-focus-outlines.mjs",
    "scripts/check-test-cache-inputs.mjs",
    "scripts/check-dependency-catalog.mjs",
    "pnpm knip",
  ]) {
    assert.ok(commands.some((cmd) => cmd.includes(required)), `Missing check: ${required}`);
  }
});

test("runChecks runs every check even when earlier checks fail and reports all failures", async () => {
  const results = await runChecks(
    [
      { name: "fail-first", command: process.execPath, args: ["-e", "console.error('boom-1'); process.exit(1)"] },
      { name: "pass-second", command: process.execPath, args: ["-e", "console.log('ok-2')"] },
      { name: "fail-third", command: process.execPath, args: ["-e", "console.error('boom-3'); process.exit(2)"] },
    ],
    { concurrency: 2 },
  );

  assert.equal(results.length, 3);
  assert.equal(results[0].ok, false);
  assert.equal(results[0].code, 1);
  assert.match(results[0].output, /boom-1/);
  assert.equal(results[1].ok, true);
  assert.match(results[1].output, /ok-2/);
  assert.equal(results[2].ok, false);
  assert.equal(results[2].code, 2);
  assert.match(results[2].output, /boom-3/);
});

test("runChecks executes independent checks concurrently", async (t) => {
  // Deterministic concurrency proof without wall-clock thresholds: each worker
  // creates its own marker file and waits for the peer marker to appear. A
  // sequential runner would never create the second marker while the first runs.
  const dir = mkdtempSync(join(tmpdir(), "frontend-quality-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const peerScript = `
    const fs = require("node:fs");
    const [mine, peer] = process.argv.slice(1);
    fs.writeFileSync(mine, "ready");
    const deadline = Date.now() + 10_000;
    const poll = () => {
      if (fs.existsSync(peer)) process.exit(0);
      if (Date.now() > deadline) {
        console.error("timed out waiting for peer worker");
        process.exit(1);
      }
      setTimeout(poll, 10);
    };
    poll();
  `;
  const a = join(dir, "a.ready");
  const b = join(dir, "b.ready");
  const results = await runChecks(
    [
      { name: "a", command: process.execPath, args: ["-e", peerScript, a, b] },
      { name: "b", command: process.execPath, args: ["-e", peerScript, b, a] },
    ],
    { concurrency: 2 },
  );
  assert.ok(results.every((r) => r.ok), results.map((r) => r.output).join("\n"));
});

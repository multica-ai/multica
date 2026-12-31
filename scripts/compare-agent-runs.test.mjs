import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { compareRuns } from "./compare-agent-runs.mjs";

function run(caseId, seconds, id, pass = true) {
  return {
    caseId, seconds, runId: id, runtime: "test", channel: "chat",
    checks: { evidence: pass, delivered: true },
  };
}

test("pairs by case and flags losses even when the overall score is unchanged", () => {
  const { timings, regressions } = compareRuns(
    [run("a", 10, "1"), run("b", 30, "2", false), run("c", 50, "3")],
    [run("c", 10, "4"), run("a", 11, "5", false), run("b", 26, "6")],
  );
  assert.equal(timings[0].count, 3);
  assert.equal(timings[0].totalCount, 3);
  assert.equal(timings[0].pairedMedianDeltaSeconds, -4);
  assert.equal(timings[0].faster, 2);
  assert.deepEqual(regressions, [
    { caseId: "a", runtime: "test", channel: "chat", check: "evidence", runId: "5" },
  ]);
});

test("requires distinct runs, matching cases, valid times and identical check names", () => {
  const a = run("a", 10, "1");
  const b = run("a", 20, "2");
  for (const candidate of [
    [], [a], [b, { ...b, runId: "3" }], [{ ...b, seconds: -1 }],
    [{ ...b, runtime: "different" }], [{ ...b, channel: "issue" }],
    [{ ...b, checks: {} }], [{ ...b, checks: { evidence: 1 } }],
    [{ ...b, checks: { evidence: true, other: false } }],
  ]) {
    assert.throws(() => compareRuns([a], candidate));
  }
  assert.equal(compareRuns([a], [b]).regressions.length, 0);
});

test("a failed delivery cannot count as a faster answer", () => {
  const failed = run("a", 1, "2");
  failed.checks.delivered = false;
  const result = compareRuns([run("a", 10, "1")], [failed]);
  assert.equal(result.regressions[0].check, "delivered");
  assert.equal(result.timings[0].count, 0);
  assert.equal(result.timings[0].totalCount, 1);
  assert.equal(result.timings[0].pairedMedianDeltaSeconds, null);
});

test("CLI prints usage and exits 2 when arguments are missing", () => {
  const script = fileURLToPath(new URL("./compare-agent-runs.mjs", import.meta.url));
  assert.throws(
    () => execFileSync(process.execPath, [script], { encoding: "utf8", stdio: "pipe" }),
    (err) => err.status === 2 && /Usage:/.test(err.stderr),
  );
});

// Usage: node scripts/compare-agent-runs.mjs baseline.json candidate.json
// Each input is a JSON array of independently graded runs. Example row:
// { "caseId": "prompt-and-revision-digest", "runtime": "model + effort",
//   "channel": "chat", "runId": "unique-id", "seconds": 42,
//   "checks": { "delivered": true, "reproduction": true, "evidence": true } }
// Keep the rubric fixed. Use a separate caseId per repeat. This command
// never invokes an agent. It rejects incomplete pairs and reports each
// lost check, even if other cases improved by more.
import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

function index(rows, seen) {
  if (!Array.isArray(rows) || !rows.length) throw new Error("Expected a nonempty run array");
  const byCase = new Map();
  for (const row of rows) {
    const { caseId, runtime, channel, runId, seconds, checks } = row;
    const key = JSON.stringify([caseId, runtime, channel]);
    if (![caseId, runtime, channel, runId].every((x) => typeof x === "string" && x.trim())) {
      throw new Error("Missing case, runtime, channel or run identity");
    }
    if (seen.has(runId) || byCase.has(key)) throw new Error(`Duplicate run or case ${key}`);
    if (!Number.isFinite(seconds) || seconds <= 0) throw new Error(`Invalid time ${key}`);
    if (
      !checks || typeof checks !== "object" || Array.isArray(checks) ||
      typeof checks.delivered !== "boolean" ||
      !Object.values(checks).every((v) => typeof v === "boolean")
    ) throw new Error(`Invalid checks ${key}`);
    seen.add(runId);
    byCase.set(key, row);
  }
  return byCase;
}

function median(numbers) {
  if (!numbers.length) return null;
  const sorted = numbers.toSorted((a, b) => a - b);
  const mid = Math.floor(sorted.length / 2);
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
}

export function compareRuns(before, after) {
  const seen = new Set();
  const baseline = index(before, seen);
  const candidate = index(after, seen);
  if (baseline.size !== candidate.size) throw new Error("Different sample counts");
  const groups = new Map();
  const regressions = [];
  for (const [key, a] of baseline) {
    const b = candidate.get(key);
    if (!b) throw new Error(`Missing pair ${key}`);
    const { caseId, runtime, channel } = a;
    const group = JSON.stringify([runtime, channel]);
    if (!groups.has(group)) groups.set(group, { totalCount: 0, pairs: [] });
    const entry = groups.get(group);
    entry.totalCount += 1;
    if (a.checks.delivered && b.checks.delivered) entry.pairs.push([a.seconds, b.seconds]);
    const checks = Object.keys(a.checks);
    if (checks.length !== Object.keys(b.checks).length ||
        checks.some((name) => !Object.hasOwn(b.checks, name))) {
      throw new Error(`Changed rubric ${key}`);
    }
    for (const check of checks) {
      if (a.checks[check] && !b.checks[check]) {
        regressions.push({ caseId, runtime, channel, check, runId: b.runId });
      }
    }
  }
  const timings = Array.from(groups, ([key, { totalCount, pairs }]) => {
    const [runtime, channel] = JSON.parse(key);
    return {
      runtime, channel, count: pairs.length, totalCount,
      baselineMedianSeconds: median(pairs.map(([a]) => a)),
      candidateMedianSeconds: median(pairs.map(([, b]) => b)),
      pairedMedianDeltaSeconds: median(pairs.map(([a, b]) => b - a)),
      faster: pairs.filter(([a, b]) => b < a).length,
    };
  });
  return { timings, regressions };
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  if (!process.argv[2] || !process.argv[3]) {
    console.error("Usage: node scripts/compare-agent-runs.mjs <baseline.json> <candidate.json>");
    process.exitCode = 2;
  } else {
    const read = (file) => JSON.parse(readFileSync(file, "utf8"));
    const report = compareRuns(read(process.argv[2]), read(process.argv[3]));
    console.log(JSON.stringify(report, null, 2));
    if (report.regressions.length) process.exitCode = 1;
  }
}

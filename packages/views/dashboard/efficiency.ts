import type { DashboardUsageByAgent, DashboardUsageBySquad, DashboardUsageDaily } from "@multica/core/types";
import { estimateCacheSavings, rawCacheHitRatePercent, weekStartIso } from "../runtimes/utils";
import { buildWeekShells, DELETED_AGENTS_ROW_ID, formatDateLabel, normalizeSquadBucketId, RESTRICTED_AGENTS_ROW_ID } from "./utils";

type SpeedBins = Record<string, number>;

function addSpeedBins(target: SpeedBins, bins: SpeedBins | undefined) {
  for (const [key, count] of Object.entries(bins ?? {})) {
    const index = Number(key);
    if (!Number.isInteger(index) || Math.abs(index) > 2000 || !Number.isSafeInteger(count) || count <= 0) continue;
    target[index] = (target[index] ?? 0) + count;
  }
}

// The wire carries counts per logarithmic 2% interval. Merge counts before
// locating both middle ranks, including when combining days or squad members.
export function medianSpeed(
  bins: SpeedBins | undefined, count: number, tokens: number, durationMs: number,
): number | null {
  if (count === 1 && tokens > 0 && durationMs > 0) return (1000 * tokens) / durationMs;
  if (!bins || count < 2) return null;
  const low = Math.floor((count - 1) / 2);
  const high = Math.floor(count / 2);
  let seen = 0;
  let sum = 0;
  for (const key of Object.keys(bins).map(Number).sort((a, b) => a - b)) {
    const size = bins[key] ?? 0;
    if (!Number.isInteger(key) || Math.abs(key) > 2000 || !Number.isSafeInteger(size) || size <= 0) return null;
    const next = seen + size;
    const midpoint = 1.02 ** (key + 0.5);
    if (seen <= low && low < next) sum += midpoint;
    if (seen <= high && high < next) sum += midpoint;
    seen = next;
  }
  return seen === count ? sum / 2 : null;
}

export function computeAvgTtftMs(
  ttftMsSum: number,
  ttftSampleCount: number,
): number | null {
  if (ttftSampleCount <= 0 || ttftMsSum < 0) return null;
  const avg = ttftMsSum / ttftSampleCount;
  if (!Number.isFinite(avg) || avg < 0) return null;
  return Math.round(avg);
}

export function formatTokensPerSecond(tps: number | null): string {
  if (tps == null || !Number.isFinite(tps) || tps <= 0) return "—";
  const value = tps >= 100 ? Math.round(tps).toString() : tps.toFixed(1);
  return `${value} tok/s`;
}

export function formatTtft(ms: number | null): string {
  if (ms == null || !Number.isFinite(ms) || ms < 0) return "—";
  if (ms < 1000) return `${Math.round(ms)}ms`;
  return `${(ms / 1000).toFixed(1)}s`;
}

// Reserve a displayed 100% for a true complete hit.
export function displayCacheRate(rate: number): number {
  return rate > 0 && rate < 100 ? Math.max(0.1, Math.min(rate, 99.9)) : rate;
}

export const cacheRateFormat = { minimumFractionDigits: 1, maximumFractionDigits: 1 };

export function formatCacheRate(rate: number | null | undefined, locales: Intl.LocalesArgument): string {
  if (rate == null) return "—";
  return displayCacheRate(rate).toLocaleString(locales, cacheRateFormat) + "%";
}

type Usage = DashboardUsageByAgent | DashboardUsageDaily;

export function efficiency(rows: readonly Usage[]) {
  let input = 0, read = 0, write = 0, savings = 0;
  let tokens = 0, duration = 0, count = 0, waits = 0, samples = 0;
  const bins: SpeedBins = {};
  for (const row of rows) {
    input += row.input_tokens;
    read += row.cache_read_tokens;
    write += row.cache_write_tokens;
    savings += estimateCacheSavings(row);
    const n = row.timed_task_count ?? 0;
    const ms = row.generation_duration_ms ?? 0;
    const output = row.timed_output_tokens ?? 0;
    if (!n || !ms || !output || !row.speed_bins) continue;
    if (Object.values(row.speed_bins).reduce((sum, size) => sum + size, 0) !== n) continue;
    tokens += output;
    duration += ms;
    count += n;
    addSpeedBins(bins, row.speed_bins);
    if (row.ttft_ms_sum != null && row.ttft_sample_count) {
      waits += row.ttft_ms_sum;
      samples += row.ttft_sample_count;
    }
  }
  return {
    hit: rawCacheHitRatePercent(input, read, write), read, savings,
    speed: medianSpeed(bins, count, tokens, duration), count,
    ttft: computeAvgTtftMs(waits, samples),
  };
}

export type Efficiency = ReturnType<typeof efficiency>;

function grouped<T extends Usage>(rows: T[], key: (row: T) => string | null) {
  const groups = Map.groupBy(rows, key);
  const result = new Map<string, Efficiency>();
  for (const [id, group] of groups) if (id !== null) result.set(id, efficiency(group));
  return result;
}

export function leaderboardEfficiency(
  agents: DashboardUsageByAgent[], squads: DashboardUsageBySquad[],
  known: ReadonlySet<string> | null, knownSquads: ReadonlySet<string> | null,
) {
  const agent = (id: string) => !known || known.has(id) || id === RESTRICTED_AGENTS_ROW_ID ? id : DELETED_AGENTS_ROW_ID;
  const squad = (row: DashboardUsageBySquad) => normalizeSquadBucketId(row.squad_id, knownSquads);
  return {
    agents: grouped(agents, row => agent(row.agent_id)),
    squads: grouped(squads, squad),
    members: grouped(squads, row => squad(row) ? squad(row) + "/" + agent(row.agent_id) : null),
  };
}

export function efficiencyTrends(
  daily: DashboardUsageDaily[], all: DashboardUsageDaily[], tz: string,
  weeks: number, earliest: string | null,
) {
  const byDay = grouped(daily, row => row.date);
  const byWeek = grouped(all, row => earliest && row.date < earliest ? null : weekStartIso(row.date));
  return {
    daily: [...byDay.keys()].sort().map(date => ({
      label: formatDateLabel(date), ...byDay.get(date)!,
    })),
    weekly: buildWeekShells(tz, weeks, earliest).map(week => ({
      ...week, ...(byWeek.get(week.weekStart) ?? efficiency([])),
    })),
  };
}

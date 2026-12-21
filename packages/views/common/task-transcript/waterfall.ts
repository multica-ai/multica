import {
  timelineTicks,
  type TraceCallStep,
  type TraceGroupRow,
  type TraceStep,
} from "./build-steps";

export interface WaterfallWindow {
  /** Epoch ms for the left edge of the axis. */
  startMs: number;
  /** Epoch ms for the right edge of the axis. */
  endMs: number;
  /** Positive duration covered by the axis (`endMs - startMs`). */
  totalMs: number;
  /** Round offsets (ms from `startMs`) rendered as axis ticks and gridlines. */
  ticks: number[];
}

export type WaterfallBarTone = "model" | "tool" | "group" | "error" | "running";

export interface WaterfallBarSpan {
  /** Offset in ms from `window.startMs`, clamped to `[0, window.totalMs]`. */
  startMs: number;
  /** Span duration in ms, clamped to `[0, window.totalMs - startMs]`. */
  durationMs: number;
  tone: WaterfallBarTone;
}

export interface SlowestCallMatch {
  step: TraceCallStep;
  /** How many calls in the run had a positive measured duration. */
  timedCount: number;
}

function parseMs(iso: string | undefined): number | undefined {
  if (!iso) return undefined;
  const ms = Date.parse(iso);
  return Number.isFinite(ms) ? ms : undefined;
}

/**
 * Derive the wall-clock axis shared by every row in the transcript waterfall.
 *
 * Returns `null` when the events carry no usable timestamps or collapse to
 * zero duration — callers omit the waterfall track rather than drawing empty
 * gridlines that mean nothing.
 */
export function buildWaterfallWindow(
  steps: readonly TraceStep[],
  runStart: string | undefined,
  runEnd: string | undefined,
  nowMs?: number,
): WaterfallWindow | null {
  const stamps = steps
    .flatMap((step) => [
      parseMs(step.startedAt),
      parseMs(step.kind === "call" ? step.endedAt : undefined),
    ])
    .filter((ms): ms is number => ms !== undefined);

  if (stamps.length === 0) return null;

  const startMs = Math.min(parseMs(runStart) ?? Infinity, ...stamps);
  const endCandidates = [parseMs(runEnd), nowMs, ...stamps].filter(
    (ms): ms is number => ms !== undefined,
  );
  const endMs = Math.max(...endCandidates);
  const totalMs = endMs - startMs;

  if (!Number.isFinite(totalMs) || totalMs <= 0) return null;

  return {
    startMs,
    endMs,
    totalMs,
    ticks: timelineTicks(totalMs, 6),
  };
}

function clampSpan(
  startMs: number,
  durationMs: number,
  totalMs: number,
  tone: WaterfallBarTone,
): WaterfallBarSpan {
  const clampedStart = Math.min(Math.max(0, startMs), totalMs);
  const clampedDuration = Math.min(Math.max(0, durationMs), Math.max(0, totalMs - clampedStart));
  return {
    startMs: clampedStart,
    durationMs: clampedDuration,
    tone,
  };
}

/**
 * Compute each step's position on the shared waterfall axis.
 *
 * Tool calls use their measured `[startedAt, endedAt]` interval (growing to
 * `window.endMs` while still in flight during a live run). Message steps
 * (`thinking` / `error`) carry a single arrival timestamp, so their bar spans
 * the gap to the next chronological step (falling back to the gap from the
 * previous step's end when the next step shares the same timestamp).
 */
export function computeStepSpans(
  steps: readonly TraceStep[],
  window: WaterfallWindow | null,
  isLive: boolean,
): Map<number, WaterfallBarSpan> {
  const spans = new Map<number, WaterfallBarSpan>();
  if (!window) return spans;

  let prevEndMs = window.startMs;

  for (let i = 0; i < steps.length; i++) {
    const step = steps[i]!;
    const startEpoch = parseMs(step.startedAt);

    if (step.kind === "call") {
      if (startEpoch === undefined) continue;
      const endEpoch = parseMs(step.endedAt);
      const pending = isLive && !step.result;
      const durationMs =
        step.durationMs !== undefined && step.durationMs > 0
          ? step.durationMs
          : pending
            ? Math.max(0, window.endMs - startEpoch)
            : 0;
      const tone: WaterfallBarTone = pending ? "running" : "tool";
      spans.set(step.seq, clampSpan(startEpoch - window.startMs, durationMs, window.totalMs, tone));
      const effectiveEnd = endEpoch ?? (pending ? window.endMs : startEpoch);
      if (effectiveEnd > prevEndMs) prevEndMs = effectiveEnd;
      continue;
    }

    if (startEpoch === undefined) continue;

    let nextStartEpoch: number | undefined;
    for (let j = i + 1; j < steps.length; j++) {
      const candidate = parseMs(steps[j]!.startedAt);
      if (candidate !== undefined) {
        nextStartEpoch = candidate;
        break;
      }
    }

    const forwardEnd = nextStartEpoch ?? window.endMs;
    let spanStart = startEpoch;
    let spanDuration = Math.max(0, forwardEnd - startEpoch);
    if (spanDuration === 0 && startEpoch > prevEndMs) {
      spanStart = prevEndMs;
      spanDuration = startEpoch - prevEndMs;
    }

    const tone: WaterfallBarTone = step.kind === "error" ? "error" : "model";
    spans.set(step.seq, clampSpan(spanStart - window.startMs, spanDuration, window.totalMs, tone));
    const effectiveEnd = spanStart + spanDuration;
    if (effectiveEnd > prevEndMs) prevEndMs = effectiveEnd;
  }

  return spans;
}

/** Compute the parent spanning bar for a folded/expanded group of tool calls. */
export function computeGroupSpan(
  group: TraceGroupRow,
  window: WaterfallWindow | null,
  isLive: boolean,
): WaterfallBarSpan | null {
  if (!window) return null;
  const startEpoch = parseMs(group.startedAt);
  if (startEpoch === undefined) return null;
  const anyPending = isLive && group.steps.some((step) => !step.result);
  const endEpoch = parseMs(group.endedAt);
  const durationMs =
    group.durationMs !== undefined && group.durationMs > 0
      ? group.durationMs
      : anyPending
        ? Math.max(0, window.endMs - startEpoch)
        : endEpoch !== undefined
          ? Math.max(0, endEpoch - startEpoch)
          : 0;
  return clampSpan(
    startEpoch - window.startMs,
    durationMs,
    window.totalMs,
    anyPending ? "running" : "group",
  );
}

/**
 * Find the single slowest measured tool call across the run.
 *
 * Returns `timedCount` alongside the winner so the UI can show the slowest
 * call in the summary header as soon as one timed call exists, while reserving
 * the inline row badge for runs with at least two timed calls to compare.
 */
export function findSlowestCall(steps: readonly TraceStep[]): SlowestCallMatch | null {
  let slowest: TraceCallStep | null = null;
  let timedCount = 0;

  for (const step of steps) {
    if (step.kind !== "call" || step.durationMs === undefined || step.durationMs <= 0) {
      continue;
    }
    timedCount += 1;
    if (!slowest || step.durationMs > (slowest.durationMs ?? 0)) {
      slowest = step;
    }
  }

  return slowest ? { step: slowest, timedCount } : null;
}

/** Format an axis tick offset in compact units (`0s`, `30s`, `1m`, `1m 30s`, `2h`). */
export function formatWaterfallTick(ms: number): string {
  const totalSeconds = Math.round(ms / 1000);
  if (totalSeconds < 60) return `${totalSeconds}s`;
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  if (minutes < 60) return seconds === 0 ? `${minutes}m` : `${minutes}m ${seconds}s`;
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  return rest === 0 ? `${hours}h` : `${hours}h ${rest}m`;
}

/** Format a model/tool aggregate total (`42s`, `1m 15s`, `2h 04m`). */
export function formatLaneTotal(ms: number): string {
  const totalSeconds = Math.round(ms / 1000);
  if (totalSeconds < 60) return `${totalSeconds}s`;
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  if (minutes < 60) return `${minutes}m ${String(seconds).padStart(2, "0")}s`;
  const hours = Math.floor(minutes / 60);
  return `${hours}h ${String(minutes % 60).padStart(2, "0")}m`;
}

const BAR_MIN_PX = 3;

/**
 * CSS left/width positioning for a bar inside the waterfall track.
 * Clamps `left` by the bar's rendered width floor so a trailing sliver never
 * overflows the track's right edge.
 */
export function waterfallBarPosition(
  span: Pick<WaterfallBarSpan, "startMs" | "durationMs">,
  totalMs: number,
): { left: string; width: string } {
  const width = `max(${BAR_MIN_PX}px, ${(span.durationMs / totalMs) * 100}%)`;
  return {
    left: `min(${(span.startMs / totalMs) * 100}%, 100% - ${width})`,
    width,
  };
}

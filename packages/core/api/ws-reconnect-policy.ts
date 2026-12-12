/**
 * Tiered WebSocket reconnect backoff policy.
 *
 * Spreads reconnect traffic after deploys or network blips by widening the
 * uniform jitter windows and separating foreground (visible) tabs from
 * background (hidden) tabs.
 */

export interface WsReconnectDelayContext {
  isHidden: boolean;
  random?: () => number;
}

/** Minimum interval between connect attempts before visibility resume can cut a backoff timer short. */
export const WS_RECONNECT_ACCELERATE_THROTTLE_MS = 1_500;

/** Small jitter window on foreground resume so multiple windows resuming together do not dial in lockstep. */
export const WS_RECONNECT_ACCELERATE_JITTER_MS = 300;

const FOREGROUND_DELAY_WINDOWS_MS: readonly (readonly [number, number])[] = [
  [1_000, 8_000],
  [2_000, 16_000],
  [4_000, 30_000],
  [8_000, 30_000],
];

const BACKGROUND_DELAY_WINDOWS_MS: readonly (readonly [number, number])[] = [
  [10_000, 45_000],
  [15_000, 45_000],
  [15_000, 60_000],
];

/**
 * Computes a tiered uniform-jitter reconnect delay (ms) for the given 0-based
 * retry attempt.
 */
export function computeWsReconnectDelay(
  attempt: number,
  ctx: WsReconnectDelayContext,
): number {
  const safeAttempt = Number.isFinite(attempt) ? Math.max(0, Math.floor(attempt)) : 0;
  const windows = ctx.isHidden ? BACKGROUND_DELAY_WINDOWS_MS : FOREGROUND_DELAY_WINDOWS_MS;
  const [minMs, maxMs] = windows[Math.min(safeAttempt, windows.length - 1)]!;
  const rawRandom = (ctx.random ?? Math.random)();
  const unit = Number.isFinite(rawRandom) ? Math.min(1, Math.max(0, rawRandom)) : 0.5;
  return Math.round(minMs + (maxMs - minMs) * unit);
}

/**
 * Strictly checks `document.visibilityState === "hidden"` (not focus), so
 * visible unfocused desktop or secondary-monitor windows keep foreground timing.
 * Falls back to `false` in SSR / non-DOM environments.
 */
export function isDocumentHidden(): boolean {
  return typeof document !== "undefined" && document.visibilityState === "hidden";
}

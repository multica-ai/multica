import type { RuntimeRateLimitWindow } from "../types";

// Runtime rate limits (MUL-9427): the plan windows (5-hour session, weekly)
// of the account a runtime's agent CLI runs under, as the CLI last reported
// them. These helpers turn one reported window into what the UI shows: tone,
// whether usage runs ahead of the time elapsed, and when it would run out.

/** Providers whose CLI or official read-only probe reports subscription rate limits. */
const RATE_LIMIT_PROVIDERS = new Set([
  "claude",
  "codex",
  "antigravity",
  "grok",
]);

export function runtimeReportsRateLimits(provider: string): boolean {
  return RATE_LIMIT_PROVIDERS.has(provider);
}

const LEGACY_ANTIGRAVITY_BUCKET_RE =
  /^(?:5h|5[- ]?hour(?: limit)?(?: remaining)?|five[- ]?hour(?: limit)?(?: remaining)?|weekly(?: limit)?(?: remaining)?|7d|7[- ]?day(?: limit)?(?: remaining)?|monthly(?: limit)?(?: remaining)?|30d)$/i;

const RATE_LIMIT_WINDOW_ORDER: Record<RuntimeRateLimitWindow["kind"], number> = {
  session: 0,
  weekly: 1,
  weekly_opus: 2,
  weekly_sonnet: 3,
  monthly: 4,
  other: 5,
};

function splitPoolLabel(label: string): { head: string; tail: string } | undefined {
  const sep = label.lastIndexOf(" · ");
  if (sep <= 0) return undefined;
  const head = label.slice(0, sep).trim();
  const tail = label.slice(sep + 3).trim();
  if (!head || !tail) return undefined;
  return { head, tail };
}

/**
 * The model pool a window meters, in the provider's own words, or undefined
 * for a window that covers the whole plan.
 */
export function rateLimitPoolName(
  window: RuntimeRateLimitWindow,
  provider?: string,
): string | undefined {
  const explicit = window.pool?.trim();
  if (explicit) return explicit;
  const label = window.label?.trim();
  if (!label) return undefined;
  const parts = splitPoolLabel(label);
  if (parts && (provider === "antigravity" || LEGACY_ANTIGRAVITY_BUCKET_RE.test(parts.tail))) {
    return parts.head;
  }
  if (
    provider === "antigravity" &&
    (window.kind === "session" || window.kind === "weekly" || window.kind === "monthly")
  ) {
    return label;
  }
  return undefined;
}

/**
 * For pooled `other` windows whose label was encoded as `<pool> · <bucket>`,
 * returns the provider's bucket name when distinct from the pool header.
 */
export function rateLimitCustomBucketName(
  window: RuntimeRateLimitWindow,
  provider?: string,
): string | undefined {
  if (window.kind !== "other") return undefined;
  const label = window.label?.trim();
  if (!label) return undefined;
  const parts = splitPoolLabel(label);
  if (!parts) return undefined;
  const pool = rateLimitPoolName(window, provider);
  return pool && parts.head === pool ? parts.tail : undefined;
}

function isGeminiPool(pool: string | undefined): boolean {
  return Boolean(pool?.toLowerCase().includes("gemini"));
}

/**
 * Groups pooled rate-limit windows so Gemini pools appear first, followed by
 * other pools in first-seen order without interleaving, and orders windows
 * within each pool by window duration/kind. Non-pooled snapshots keep their
 * original order.
 */
export function sortRateLimitWindows(
  windows: readonly RuntimeRateLimitWindow[],
  provider?: string,
): RuntimeRateLimitWindow[] {
  const entries = windows.map((window, index) => ({
    window,
    index,
    pool: rateLimitPoolName(window, provider),
  }));
  if (!entries.some((entry) => entry.pool !== undefined)) {
    return [...windows];
  }
  const poolFirstIndex = new Map<string, number>();
  for (const entry of entries) {
    if (!entry.pool) continue;
    const key = entry.pool.toLowerCase();
    if (!poolFirstIndex.has(key)) {
      poolFirstIndex.set(key, entry.index);
    }
  }
  entries.sort((a, b) => {
    const aGemini = isGeminiPool(a.pool);
    const bGemini = isGeminiPool(b.pool);
    if (aGemini !== bGemini) return aGemini ? -1 : 1;

    const aKey = a.pool?.toLowerCase() ?? "";
    const bKey = b.pool?.toLowerCase() ?? "";
    if (aKey !== bKey) {
      const aIdx = poolFirstIndex.get(aKey);
      const bIdx = poolFirstIndex.get(bKey);
      if (aIdx !== undefined && bIdx !== undefined) {
        if (aIdx !== bIdx) return aIdx - bIdx;
      } else if (aIdx !== undefined || bIdx !== undefined) {
        return aIdx !== undefined ? -1 : 1;
      }
    }

    const orderDiff =
      RATE_LIMIT_WINDOW_ORDER[a.window.kind] - RATE_LIMIT_WINDOW_ORDER[b.window.kind];
    if (orderDiff !== 0) return orderDiff;

    const minuteDiff = a.window.window_minutes - b.window.window_minutes;
    if (minuteDiff !== 0) return minuteDiff;

    return a.index - b.index;
  });
  return entries.map((entry) => entry.window);
}

export const RATE_LIMIT_WARNING_PERCENT = 70;
export const RATE_LIMIT_CRITICAL_PERCENT = 90;
/** Usage this many points ahead of the elapsed time counts as over pace. */
export const RATE_LIMIT_PACE_TOLERANCE = 5;
/** Below this share of the window elapsed, a pace verdict is noise. */
const MIN_ELAPSED_FOR_PACE = 0.03;

export type RateLimitTone = "normal" | "warning" | "critical";

export interface RateLimitWindowView {
  window: RuntimeRateLimitWindow;
  /** Reported share used, 0-100. Undefined when the CLI did not say. */
  used?: number;
  /** Reported share remaining, 0-100. Undefined when reset or unreported. */
  remaining?: number;
  /** The window reset after the report, so its usage belongs to the last one. */
  hasReset: boolean;
  /** At or past the limit: the provider rejected requests or usage hit 100%. */
  limited: boolean;
  tone: RateLimitTone;
  /** Share of the window elapsed when the usage was reported, 0-100. */
  elapsedPercent?: number;
  /** Share of the window remaining when the usage was reported, 0-100. */
  remainingTimePercent?: number;
  /** Points by which usage ran ahead of the elapsed time (only when ahead). */
  aheadOfPace?: number;
  /** Minutes from now until the window runs out at the reported pace (only when ahead). */
  runsOutInMinutes?: number;
  /** Minutes from now until the window resets. */
  resetsInMinutes?: number;
}

function parseTime(value: string | undefined): number | undefined {
  if (!value) return undefined;
  const ms = Date.parse(value);
  return Number.isFinite(ms) ? ms : undefined;
}

export function describeRateLimitWindow(
  window: RuntimeRateLimitWindow,
  observedAt: string,
  now: number,
): RateLimitWindowView {
  const resetMs = parseTime(window.resets_at);
  const observedMs = parseTime(observedAt) ?? now;
  const hasReset = resetMs !== undefined && resetMs <= now;
  const used = hasReset ? undefined : window.used_percent;
  const limited =
    !hasReset && (window.status === "rejected" || (used !== undefined && used >= 100));

  let tone: RateLimitTone = "normal";
  if (limited || (used !== undefined && used >= RATE_LIMIT_CRITICAL_PERCENT)) {
    tone = "critical";
  } else if (
    !hasReset &&
    (window.status === "warning" || (used !== undefined && used >= RATE_LIMIT_WARNING_PERCENT))
  ) {
    tone = "warning";
  }

  const remaining = hasReset
    ? undefined
    : limited
      ? 0
      : used !== undefined
        ? Math.max(0, Math.min(100, 100 - used))
        : undefined;

  const view: RateLimitWindowView = { window, used, remaining, hasReset, limited, tone };
  if (resetMs !== undefined && !hasReset) {
    view.resetsInMinutes = Math.max(0, Math.round((resetMs - now) / 60_000));
  }

  const windowMs = window.window_minutes * 60_000;
  if (hasReset || resetMs === undefined || windowMs <= 0) return view;
  const startMs = resetMs - windowMs;
  const elapsed = Math.min(1, Math.max(0, (observedMs - startMs) / windowMs));
  view.elapsedPercent = elapsed * 100;
  view.remainingTimePercent = (1 - elapsed) * 100;
  if (used === undefined || limited || elapsed < MIN_ELAPSED_FOR_PACE) return view;

  const ahead = used - view.elapsedPercent;
  if (ahead < RATE_LIMIT_PACE_TOLERANCE) return view;
  view.aheadOfPace = Math.round(ahead);
  // Project the observed burn rate forward from the moment it was observed.
  // Running ahead of the elapsed time always runs out before the reset.
  const usedPerMs = used / (observedMs - startMs);
  const runsOutAt = observedMs + (100 - used) / usedPerMs;
  view.runsOutInMinutes = Math.max(0, Math.round((runsOutAt - now) / 60_000));
  return view;
}

/**
 * The window closest to its limit, which is what a one-line summary shows.
 * A limited window always wins; windows without a reported share rank last.
 */
export function tightestRateLimitWindow(
  views: readonly RateLimitWindowView[],
): RateLimitWindowView | undefined {
  let best: RateLimitWindowView | undefined;
  const rank = (v: RateLimitWindowView) => (v.limited ? 1000 : (v.used ?? -1));
  for (const view of views) {
    if (!best || rank(view) > rank(best)) best = view;
  }
  return best;
}

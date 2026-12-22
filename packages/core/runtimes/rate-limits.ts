import type {
  RuntimeRateLimits,
  RuntimeRateLimitWindow,
} from "../types";

// Runtime rate limits (MUL-9427 / MUL-11840): the plan windows (5-hour session,
// weekly, model-pool buckets) of the account a runtime's agent CLI runs under,
// as the CLI last reported them. These helpers turn reported windows into a
// calm, pace-aware view model shared across the rail popover, runtime list,
// and runtime detail page.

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

/** Used % that triggers warning when consumption runs ahead of elapsed time. */
export const RATE_LIMIT_WARNING_PERCENT = 70;
/** Used % that triggers critical when consumption runs ahead of elapsed time. */
export const RATE_LIMIT_CRITICAL_PERCENT = 90;
/** Remaining % at or below which a window is always critical regardless of pace. */
export const RATE_LIMIT_CRITICAL_REMAINING_FLOOR = 5;
/** Used % that triggers warning when no pace projection is available. */
export const RATE_LIMIT_NO_PACE_WARNING_PERCENT = 85;
/** Usage this many points ahead of the elapsed time counts as over pace. */
export const RATE_LIMIT_PACE_TOLERANCE = 5;
/** Below this share of the window elapsed, a pace verdict is noise. */
const MIN_ELAPSED_FOR_PACE = 0.03;

export type RateLimitTone = "normal" | "warning" | "critical";
export type RateLimitPeriodHint = "session" | "weekly" | "monthly";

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

export interface ParsedRateLimitLabel {
  /** Normalized model/pool name when the window targets a specific pool (e.g. "Gemini", "Claude / GPT"). */
  pool: string | null;
  /** Standardized period when a provider-supplied label suffix encodes one. */
  period: RateLimitPeriodHint | null;
  /** Preserved non-period suffix (e.g. a custom tier name). */
  customSuffix: string | null;
}

export interface RateLimitCellSummary {
  kind: "partial_limit" | "single";
  tone: RateLimitTone;
  /** Tightest window (always set when kind === "single", also provided for fallback). */
  tightest: RateLimitWindowView;
  /** Up to two windows represented by the compact stacked bars. */
  barViews: RateLimitWindowView[];
}

function parseTime(value: string | undefined): number | undefined {
  if (!value) return undefined;
  const ms = Date.parse(value);
  return Number.isFinite(ms) ? ms : undefined;
}

function cleanPoolName(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  const cleaned = trimmed
    .replace(/\s+and\s+/gi, " / ")
    .replace(/\s+models$/i, "")
    .replace(/\s+/g, " ")
    .trim();
  return cleaned || trimmed;
}

function detectPeriodSuffix(raw: string): RateLimitPeriodHint | null {
  const normalized = raw
    .trim()
    .toLowerCase()
    .replace(/[_-]+/g, " ")
    .replace(/\s+/g, " ");
  if (/^(5\s*h|5\s*hour|five\s*hour|session)(\s*limit)?$/.test(normalized)) {
    return "session";
  }
  if (/^(weekly|week|7\s*d|7\s*day|seven\s*day)(\s*limit)?$/.test(normalized)) {
    return "weekly";
  }
  if (/^(monthly|month|30\s*d|30\s*day)(\s*limit)?$/.test(normalized)) {
    return "monthly";
  }
  return null;
}

/**
 * Normalizes verbose provider-supplied window labels (such as Antigravity's
 * "Gemini Models · Five Hour", "Gemini Models · Weekly Limit", and
 * "Claude and GPT models") into a concise pool name plus an optional standard
 * period hint so every surface can group by pool and localize periods cleanly
 * without truncating mid-word.
 */
export function parseRateLimitWindowLabel(
  window: Pick<RuntimeRateLimitWindow, "label" | "kind">,
): ParsedRateLimitLabel {
  const raw = window.label?.trim() ?? "";
  if (!raw) {
    return { pool: null, period: null, customSuffix: null };
  }
  const sepIdx = raw.indexOf(" · ");
  if (sepIdx !== -1) {
    const left = raw.slice(0, sepIdx).trim();
    const right = raw.slice(sepIdx + 3).trim();
    const pool = cleanPoolName(left);
    const period = detectPeriodSuffix(right);
    return {
      pool: pool || null,
      period,
      customSuffix: period ? null : right || null,
    };
  }
  const standalonePeriod = detectPeriodSuffix(raw);
  if (standalonePeriod) {
    return { pool: null, period: standalonePeriod, customSuffix: null };
  }
  return {
    pool: cleanPoolName(raw) || raw,
    period: null,
    customSuffix: null,
  };
}

/**
 * Stable grouping key identifying which independent model pool a window belongs
 * to. Account-wide windows share `"__default"`; model-specific windows group by
 * normalized pool name or dedicated kind.
 */
export function rateLimitWindowPoolKey(
  window: Pick<RuntimeRateLimitWindow, "label" | "kind">,
): string {
  const parsed = parseRateLimitWindowLabel(window);
  if (parsed.pool) return `pool:${parsed.pool.toLowerCase()}`;
  if (window.kind === "weekly_opus") return "kind:opus";
  if (window.kind === "weekly_sonnet") return "kind:sonnet";
  return "__default";
}

function windowDurationRank(window: RuntimeRateLimitWindow): number {
  switch (window.kind) {
    case "session":
      return 0;
    case "weekly":
      return 1;
    case "weekly_opus":
      return 2;
    case "weekly_sonnet":
      return 3;
    case "monthly":
      return 4;
    default:
      return 5;
  }
}

/**
 * Orders window views so windows sharing a model pool stay adjacent (short to
 * long duration within each pool), preventing multi-pool runtimes like
 * Antigravity from splitting Gemini's 5h and weekly limits around another pool.
 */
export function orderRateLimitWindowViews(
  views: readonly RateLimitWindowView[],
): RateLimitWindowView[] {
  if (views.length <= 1) return [...views];

  const poolOrder: string[] = [];
  const byPool = new Map<string, RateLimitWindowView[]>();
  for (const view of views) {
    const key = rateLimitWindowPoolKey(view.window);
    const list = byPool.get(key);
    if (list) {
      list.push(view);
    } else {
      poolOrder.push(key);
      byPool.set(key, [view]);
    }
  }

  // Keep account-wide ("__default") windows ahead of model-specific sub-pools
  // while preserving first-seen order among named pools.
  poolOrder.sort((a, b) => {
    if (a === "__default" && b !== "__default") return -1;
    if (b === "__default" && a !== "__default") return 1;
    return 0;
  });

  const ordered: RateLimitWindowView[] = [];
  for (const key of poolOrder) {
    const group = byPool.get(key)!;
    group.sort((a, b) => {
      const kindDelta = windowDurationRank(a.window) - windowDurationRank(b.window);
      if (kindDelta !== 0) return kindDelta;
      const aMin = a.window.window_minutes > 0 ? a.window.window_minutes : Number.MAX_SAFE_INTEGER;
      const bMin = b.window.window_minutes > 0 ? b.window.window_minutes : Number.MAX_SAFE_INTEGER;
      return aMin - bMin;
    });
    ordered.push(...group);
  }
  return ordered;
}

/** True only when credits carry an active value worth displaying (hides "None"). */
export function hasActiveRateLimitCredits(
  credits: RuntimeRateLimits["credits"] | null | undefined,
): boolean {
  if (!credits) return false;
  if (credits.unlimited) return true;
  return Boolean(credits.has_credits && credits.balance.trim() !== "");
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

  const remaining = hasReset
    ? undefined
    : limited
      ? 0
      : used !== undefined
        ? Math.max(0, Math.min(100, 100 - used))
        : undefined;

  const view: RateLimitWindowView = {
    window,
    used,
    remaining,
    hasReset,
    limited,
    tone: "normal",
  };
  if (resetMs !== undefined && !hasReset) {
    view.resetsInMinutes = Math.max(0, Math.round((resetMs - now) / 60_000));
  }

  let hasPace = false;
  const windowMs = window.window_minutes * 60_000;
  if (!hasReset && resetMs !== undefined && windowMs > 0) {
    const startMs = resetMs - windowMs;
    const elapsed = Math.min(1, Math.max(0, (observedMs - startMs) / windowMs));
    view.elapsedPercent = elapsed * 100;
    view.remainingTimePercent = (1 - elapsed) * 100;
    if (used !== undefined && !limited && elapsed >= MIN_ELAPSED_FOR_PACE) {
      hasPace = true;
      const ahead = used - view.elapsedPercent;
      if (ahead >= RATE_LIMIT_PACE_TOLERANCE) {
        view.aheadOfPace = Math.round(ahead);
        // Project the observed burn rate forward from the moment it was observed.
        // Running ahead of the elapsed time always runs out before the reset.
        const usedPerMs = used / (observedMs - startMs);
        const runsOutAt = observedMs + (100 - used) / usedPerMs;
        view.runsOutInMinutes = Math.max(0, Math.round((runsOutAt - now) / 60_000));
      }
    }
  }

  // Pace-aware restrained tone:
  // - Exhausted / <= 5% left is always critical.
  // - When pace is known, staying on or behind pace (remaining >= remaining time
  //   within tolerance) stays calm/normal even below 30% remaining (e.g. 29%
  //   left on a weekly window resetting tomorrow).
  // - Only ahead-of-pace burn crosses into warning (>= 70% used) or critical
  //   (>= 90% used).
  // - Without pace info, fall back to <= 15% remaining for warning.
  if (limited) {
    view.tone = "critical";
  } else if (used !== undefined) {
    if (used >= 100 - RATE_LIMIT_CRITICAL_REMAINING_FLOOR) {
      view.tone = "critical";
    } else if (hasPace) {
      if (view.aheadOfPace !== undefined) {
        if (used >= RATE_LIMIT_CRITICAL_PERCENT) {
          view.tone = "critical";
        } else if (used >= RATE_LIMIT_WARNING_PERCENT) {
          view.tone = "warning";
        }
      }
    } else if (used >= RATE_LIMIT_NO_PACE_WARNING_PERCENT) {
      view.tone = "warning";
    }
  } else if (!hasReset && window.status === "warning") {
    view.tone = "warning";
  }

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

/**
 * Compact summary for the runtimes table cell. When a multi-pool runtime (e.g.
 * Antigravity with Gemini + Claude/GPT pools) hits the cap on one pool while
 * another independent pool still has remaining quota, report a calm partial
 * limit instead of mislabeling the entire runtime as 0% dead.
 */
export function summarizeRateLimitViews(
  views: readonly RateLimitWindowView[],
): RateLimitCellSummary | undefined {
  const tightest = tightestRateLimitWindow(views);
  if (!tightest) return undefined;

  const active = views.filter((v) => !v.hasReset);
  const pools = new Map<string, RateLimitWindowView[]>();
  for (const view of active) {
    const key = rateLimitWindowPoolKey(view.window);
    const list = pools.get(key);
    if (list) list.push(view);
    else pools.set(key, [view]);
  }

  if (pools.size > 1) {
    let limitedPoolView: RateLimitWindowView | undefined;
    let healthyPoolView: RateLimitWindowView | undefined;
    for (const group of pools.values()) {
      const capped = group.find((v) => v.limited);
      if (capped) {
        if (!limitedPoolView) limitedPoolView = capped;
      } else {
        const poolTightest = tightestRateLimitWindow(group);
        if (poolTightest && !healthyPoolView) {
          healthyPoolView = poolTightest;
        }
      }
    }
    if (limitedPoolView && healthyPoolView) {
      return {
        kind: "partial_limit",
        tone: "warning",
        tightest,
        barViews: [healthyPoolView, limitedPoolView],
      };
    }
  }

  return {
    kind: "single",
    tone: tightest.tone,
    tightest,
    barViews: views.slice(0, 2),
  };
}

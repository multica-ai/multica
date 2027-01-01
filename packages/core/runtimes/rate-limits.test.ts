// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { RuntimeRateLimitWindow } from "../types";
import {
  describeRateLimitWindow,
  hasActiveRateLimitCredits,
  orderRateLimitWindowViews,
  parseRateLimitWindowLabel,
  runtimeReportsRateLimits,
  summarizeRateLimitViews,
  tightestRateLimitWindow,
} from "./rate-limits";

const HOUR = 60 * 60_000;
const DAY = 24 * HOUR;
// The 5-hour window below runs 09:00-14:00 UTC.
const RESET = Date.parse("2026-11-16T14:00:00Z");

function session(used: number | undefined, extra: Partial<RuntimeRateLimitWindow> = {}): RuntimeRateLimitWindow {
  return {
    kind: "session",
    used_percent: used,
    window_minutes: 300,
    resets_at: new Date(RESET).toISOString(),
    status: "",
    ...extra,
  };
}

describe("describeRateLimitWindow", () => {
  it("projects when a window that runs ahead of pace will run out", () => {
    // 72% used at 11:46, 2h46m (55%) into the window.
    const observed = new Date(RESET - 2 * HOUR - 14 * 60_000).toISOString();
    const view = describeRateLimitWindow(session(72), observed, Date.parse(observed));
    expect(view.tone).toBe("warning");
    expect(view.remaining).toBe(28);
    expect(view.elapsedPercent).toBeCloseTo(55.3, 0);
    expect(view.remainingTimePercent).toBeCloseTo(44.7, 0);
    expect(view.aheadOfPace).toBe(17);
    // 28% left at 72%/166min burns in ~65 minutes, before the 14:00 reset.
    expect(view.runsOutInMinutes).toBe(65);
    expect(view.resetsInMinutes).toBe(134);
  });

  it("keeps an on-pace window calm even at 29% remaining (no false yellow alarm)", () => {
    // Weekly window with 29% remaining (71% used) and only 17% of the week left.
    const now = RESET;
    const weekly: RuntimeRateLimitWindow = {
      kind: "weekly",
      label: "Gemini Models · Weekly Limit",
      used_percent: 71,
      window_minutes: 10080,
      resets_at: new Date(now + Math.round(7 * DAY * 0.17)).toISOString(),
      status: "warning",
    };
    const view = describeRateLimitWindow(weekly, new Date(now).toISOString(), now);
    expect(view.remaining).toBe(29);
    expect(view.aheadOfPace).toBeUndefined();
    expect(view.tone).toBe("normal");
  });

  it("keeps a behind-pace window calm even at 4% remaining right before reset", () => {
    const now = RESET;
    const weekly: RuntimeRateLimitWindow = {
      kind: "weekly",
      used_percent: 96,
      window_minutes: 10080,
      resets_at: new Date(now + 2 * HOUR).toISOString(),
      status: "warning",
    };
    const view = describeRateLimitWindow(weekly, new Date(now).toISOString(), now);
    expect(view.remaining).toBe(4);
    expect(view.aheadOfPace).toBeUndefined();
    expect(view.tone).toBe("normal");
  });

  it("marks ahead-of-pace usage critical at <= 10% remaining", () => {
    const observed = new Date(RESET - 3 * HOUR).toISOString();
    const view = describeRateLimitWindow(session(92), observed, Date.parse(observed));
    expect(view.aheadOfPace).toBeGreaterThan(0);
    expect(view.tone).toBe("critical");
  });

  it("counts the projection from now, not from the report", () => {
    const observed = RESET - 2 * HOUR - 14 * 60_000;
    const view = describeRateLimitWindow(session(72), new Date(observed).toISOString(), observed + 20 * 60_000);
    expect(view.runsOutInMinutes).toBe(45);
  });

  it("gives no runout when usage stays behind the elapsed time", () => {
    const observed = new Date(RESET - 2 * HOUR).toISOString();
    const view = describeRateLimitWindow(session(40), observed, Date.parse(observed));
    expect(view.tone).toBe("normal");
    expect(view.aheadOfPace).toBeUndefined();
    expect(view.runsOutInMinutes).toBeUndefined();
  });

  it("ignores usage within the pace tolerance", () => {
    // 84% used 4h in (80% elapsed) is ahead by less than the tolerance -> calm normal.
    const observed = new Date(RESET - HOUR).toISOString();
    const close = describeRateLimitWindow(session(84), observed, Date.parse(observed));
    expect(close.aheadOfPace).toBeUndefined();
    expect(close.tone).toBe("normal");
    const over = describeRateLimitWindow(session(86), observed, Date.parse(observed));
    expect(over.aheadOfPace).toBe(6);
    expect(over.tone).toBe("warning");
    // 14% left at 86%/240min lasts ~39 minutes.
    expect(over.runsOutInMinutes).toBe(39);
  });

  it("marks a limited window critical without a pace verdict", () => {
    const observed = new Date(RESET - HOUR).toISOString();
    for (const window of [session(100), session(40, { status: "rejected" })]) {
      const view = describeRateLimitWindow(window, observed, Date.parse(observed));
      expect(view.limited).toBe(true);
      expect(view.remaining).toBe(0);
      expect(view.tone).toBe("critical");
      expect(view.aheadOfPace).toBeUndefined();
    }
  });

  it("drops the usage of a window that reset after the report", () => {
    const view = describeRateLimitWindow(session(95), new Date(RESET - HOUR).toISOString(), RESET + 60_000);
    expect(view.hasReset).toBe(true);
    expect(view.used).toBeUndefined();
    expect(view.remaining).toBeUndefined();
    expect(view.tone).toBe("normal");
    expect(view.limited).toBe(false);
    expect(view.resetsInMinutes).toBeUndefined();
  });

  it("uses the provider's warning status when no share is reported", () => {
    const observed = new Date(RESET - HOUR).toISOString();
    const view = describeRateLimitWindow(session(undefined, { status: "warning" }), observed, Date.parse(observed));
    expect(view.tone).toBe("warning");
    expect(view.used).toBeUndefined();
  });

  it("keeps a window without pace evidence calm even at 12% remaining", () => {
    const observed = new Date(RESET - HOUR).toISOString();
    const noDur = describeRateLimitWindow(session(80, { window_minutes: 0 }), observed, Date.parse(observed));
    expect(noDur.elapsedPercent).toBeUndefined();
    expect(noDur.tone).toBe("normal");

    const lowNoReset = describeRateLimitWindow(
      session(88, { resets_at: undefined, status: "warning" }),
      observed,
      Date.parse(observed),
    );
    expect(lowNoReset.elapsedPercent).toBeUndefined();
    expect(lowNoReset.remaining).toBe(12);
    expect(lowNoReset.tone).toBe("normal");
  });
});

describe("parseRateLimitWindowLabel & orderRateLimitWindowViews", () => {
  it("normalizes Antigravity verbose labels into clean pool + period pairs", () => {
    expect(parseRateLimitWindowLabel({ kind: "session", label: "Gemini Models · Five Hour" })).toEqual({
      pool: "Gemini",
      period: "session",
      customSuffix: null,
    });
    expect(parseRateLimitWindowLabel({ kind: "weekly", label: "Gemini Models · Weekly Limit" })).toEqual({
      pool: "Gemini",
      period: "weekly",
      customSuffix: null,
    });
    expect(parseRateLimitWindowLabel({ kind: "other", label: "Claude and GPT models" })).toEqual({
      pool: "Claude / GPT",
      period: null,
      customSuffix: null,
    });
    expect(parseRateLimitWindowLabel({ kind: "monthly", label: "Premium" })).toEqual({
      pool: "Premium",
      period: null,
      customSuffix: null,
    });
  });

  it("groups multi-pool windows by pool and orders short-to-long within each pool", () => {
    const observed = new Date(RESET - HOUR).toISOString();
    const now = Date.parse(observed);
    const gemini5h = describeRateLimitWindow(
      { kind: "session", label: "Gemini Models · Five Hour", used_percent: 3, window_minutes: 300, resets_at: new Date(RESET).toISOString(), status: "allowed" },
      observed,
      now,
    );
    const claudeGpt = describeRateLimitWindow(
      { kind: "other", label: "Claude and GPT models", used_percent: 100, window_minutes: 10080, resets_at: new Date(RESET + 3 * DAY).toISOString(), status: "rejected" },
      observed,
      now,
    );
    const geminiWeekly = describeRateLimitWindow(
      { kind: "weekly", label: "Gemini Models · Weekly Limit", used_percent: 71, window_minutes: 10080, resets_at: new Date(RESET + DAY).toISOString(), status: "warning" },
      observed,
      now,
    );

    const ordered = orderRateLimitWindowViews([gemini5h, claudeGpt, geminiWeekly]);
    expect(ordered.map((v) => v.window.label)).toEqual([
      "Gemini Models · Five Hour",
      "Gemini Models · Weekly Limit",
      "Claude and GPT models",
    ]);
  });
});

describe("summarizeRateLimitViews", () => {
  const observed = new Date(RESET - HOUR).toISOString();
  const now = Date.parse(observed);

  it("groups Oh-My-Pi windows by anonymous account and treats reserves as a partial limit", () => {
    const views = [
      session(25, { label: "Anthropic #1 · 5h" }),
      session(85, { label: "Anthropic #1 · Weekly", kind: "weekly", window_minutes: 10080, status: "rejected" }),
      session(30, { label: "Anthropic #2 · 5h" }),
    ].map((window) => describeRateLimitWindow(window, observed, now));
    const summary = summarizeRateLimitViews(views);
    expect(summary?.kind).toBe("partial_limit");
    expect(summary?.barViews).toEqual([views[2], views[1]]);
  });

  it("reports partial_limit when only one pool of a multi-pool runtime is capped", () => {
    const gemini5h = describeRateLimitWindow(
      { kind: "session", label: "Gemini Models · Five Hour", used_percent: 3, window_minutes: 300, resets_at: new Date(RESET).toISOString(), status: "allowed" },
      observed,
      now,
    );
    const geminiWeekly = describeRateLimitWindow(
      { kind: "weekly", label: "Gemini Models · Weekly Limit", used_percent: 71, window_minutes: 10080, resets_at: new Date(RESET + DAY).toISOString(), status: "warning" },
      observed,
      now,
    );
    const claudeGpt = describeRateLimitWindow(
      { kind: "other", label: "Claude and GPT models", used_percent: 100, window_minutes: 10080, resets_at: new Date(RESET + 3 * DAY).toISOString(), status: "rejected" },
      observed,
      now,
    );

    const summary = summarizeRateLimitViews([gemini5h, geminiWeekly, claudeGpt]);
    expect(summary?.kind).toBe("partial_limit");
    expect(summary?.tone).toBe("warning");
    expect(summary?.barViews).toEqual([geminiWeekly, claudeGpt]);
  });

  it("treats an account-wide limit as full critical even when a model sub-pool has quota left", () => {
    const accountSession = describeRateLimitWindow(
      { kind: "session", used_percent: 100, window_minutes: 300, resets_at: new Date(RESET).toISOString(), status: "rejected" },
      observed,
      now,
    );
    const sonnetWeekly = describeRateLimitWindow(
      { kind: "weekly_sonnet", used_percent: 20, window_minutes: 10080, resets_at: new Date(RESET + 3 * DAY).toISOString(), status: "allowed" },
      observed,
      now,
    );
    const summary = summarizeRateLimitViews([accountSession, sonnetWeekly]);
    expect(summary?.kind).toBe("single");
    expect(summary?.tone).toBe("critical");
    expect(summary?.tightest).toBe(accountSession);
  });

  it("reports partial_limit when account-wide windows stay healthy and only a sub-pool is capped", () => {
    const accountSession = describeRateLimitWindow(
      { kind: "session", used_percent: 28, window_minutes: 300, resets_at: new Date(RESET).toISOString(), status: "allowed" },
      observed,
      now,
    );
    const opusWeekly = describeRateLimitWindow(
      { kind: "weekly_opus", used_percent: 100, window_minutes: 10080, resets_at: new Date(RESET + 3 * DAY).toISOString(), status: "rejected" },
      observed,
      now,
    );
    const summary = summarizeRateLimitViews([accountSession, opusWeekly]);
    expect(summary?.kind).toBe("partial_limit");
    expect(summary?.tone).toBe("warning");
    expect(summary?.barViews).toEqual([accountSession, opusWeekly]);
  });

  it("reports single critical when all pools are capped or on a single-pool runtime", () => {
    const capped1 = describeRateLimitWindow(
      { kind: "session", label: "Gemini Models · Five Hour", used_percent: 100, window_minutes: 300, resets_at: new Date(RESET).toISOString(), status: "rejected" },
      observed,
      now,
    );
    const capped2 = describeRateLimitWindow(
      { kind: "other", label: "Claude and GPT models", used_percent: 100, window_minutes: 10080, resets_at: new Date(RESET + DAY).toISOString(), status: "rejected" },
      observed,
      now,
    );
    const summary = summarizeRateLimitViews([capped1, capped2]);
    expect(summary?.kind).toBe("single");
    expect(summary?.tone).toBe("critical");
  });
});

describe("hasActiveRateLimitCredits", () => {
  it("hides empty/none credits and shows unlimited or non-empty balances", () => {
    expect(hasActiveRateLimitCredits(undefined)).toBe(false);
    expect(hasActiveRateLimitCredits({ has_credits: false, unlimited: false, balance: "" })).toBe(false);
    expect(hasActiveRateLimitCredits({ has_credits: true, unlimited: false, balance: "  " })).toBe(false);
    expect(hasActiveRateLimitCredits({ has_credits: false, unlimited: true, balance: "" })).toBe(true);
    expect(hasActiveRateLimitCredits({ has_credits: true, unlimited: false, balance: "240" })).toBe(true);
  });
});

describe("tightestRateLimitWindow", () => {
  const observed = new Date(RESET - HOUR).toISOString();
  const now = Date.parse(observed);

  it("picks the highest share, and a limited window over any share", () => {
    const weekly = describeRateLimitWindow({ ...session(93), kind: "weekly", window_minutes: 10080 }, observed, now);
    const five = describeRateLimitWindow(session(18), observed, now);
    expect(tightestRateLimitWindow([five, weekly])).toBe(weekly);
    const limited = describeRateLimitWindow(session(undefined, { status: "rejected" }), observed, now);
    expect(tightestRateLimitWindow([weekly, limited])).toBe(limited);
    expect(tightestRateLimitWindow([])).toBeUndefined();
  });
});

describe("runtimeReportsRateLimits", () => {
  it("covers the CLIs that report rate limits", () => {
    expect(runtimeReportsRateLimits("claude")).toBe(true);
    expect(runtimeReportsRateLimits("codex")).toBe(true);
    expect(runtimeReportsRateLimits("antigravity")).toBe(true);
    expect(runtimeReportsRateLimits("grok")).toBe(true);
    expect(runtimeReportsRateLimits("omp")).toBe(true);
    expect(runtimeReportsRateLimits("copilot")).toBe(false);
    expect(runtimeReportsRateLimits("kimi")).toBe(false);
    expect(runtimeReportsRateLimits("cursor")).toBe(false);
  });
});

// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { RuntimeRateLimitWindow } from "../types";
import {
  describeRateLimitWindow,
  rateLimitCustomBucketName,
  rateLimitPoolName,
  runtimeReportsRateLimits,
  sortRateLimitWindows,
  tightestRateLimitWindow,
} from "./rate-limits";

const HOUR = 60 * 60_000;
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
    // 84% used 4h in (80% elapsed) is ahead by less than the tolerance.
    const observed = new Date(RESET - HOUR).toISOString();
    const close = describeRateLimitWindow(session(84), observed, Date.parse(observed));
    expect(close.aheadOfPace).toBeUndefined();
    const over = describeRateLimitWindow(session(86), observed, Date.parse(observed));
    expect(over.aheadOfPace).toBe(6);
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

  it("skips the pace verdict without a duration or reset", () => {
    const observed = new Date(RESET - HOUR).toISOString();
    expect(describeRateLimitWindow(session(80, { window_minutes: 0 }), observed, Date.parse(observed)).elapsedPercent).toBeUndefined();
    expect(describeRateLimitWindow(session(80, { resets_at: undefined }), observed, Date.parse(observed)).elapsedPercent).toBeUndefined();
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
    expect(runtimeReportsRateLimits("copilot")).toBe(false);
    expect(runtimeReportsRateLimits("kimi")).toBe(false);
    expect(runtimeReportsRateLimits("cursor")).toBe(false);
  });
});

describe("rateLimitPoolName", () => {
  it("uses explicit pool metadata and parses legacy Antigravity labels without matching unrelated labels", () => {
    expect(rateLimitPoolName(session(1, { kind: "session", pool: "Gemini Models" }))).toBe("Gemini Models");
    expect(
      rateLimitPoolName(
        session(1, { kind: "session", label: "Claude and GPT models · Five Hour Limit Remaining" }),
      ),
    ).toBe("Claude and GPT models");
    expect(
      rateLimitPoolName(
        session(1, { kind: "weekly", label: "Gemini Models · Weekly Limit Remaining" }),
      ),
    ).toBe("Gemini Models");
    expect(
      rateLimitPoolName(
        session(1, { kind: "session", label: "Gemini Models" }),
        "antigravity",
      ),
    ).toBe("Gemini Models");
    expect(
      rateLimitPoolName(
        session(1, { kind: "other", label: "Gemini Models · Experimental" }),
        "antigravity",
      ),
    ).toBe("Gemini Models");
    expect(
      rateLimitCustomBucketName(
        session(1, { kind: "other", label: "Gemini Models · Experimental" }),
        "antigravity",
      ),
    ).toBe("Experimental");
    expect(
      rateLimitPoolName(session(1, { kind: "monthly", label: "Premium" }), "copilot"),
    ).toBeUndefined();
    expect(rateLimitPoolName(session(1))).toBeUndefined();
  });
});

describe("sortRateLimitWindows", () => {
  it("puts Gemini pools first and groups each pool contiguously for legacy snapshots", () => {
    const windows: RuntimeRateLimitWindow[] = [
      session(0, { kind: "session", label: "Claude and GPT models · Five Hour Limit Remaining" }),
      session(10, { kind: "session", label: "Gemini Models · Five Hour Limit Remaining" }),
      session(0, { kind: "weekly", window_minutes: 10080, label: "Claude and GPT models · Weekly Limit Remaining" }),
      session(41, { kind: "weekly", window_minutes: 10080, label: "Gemini Models · Weekly Limit Remaining" }),
    ];
    expect(sortRateLimitWindows(windows, "antigravity").map((w) => w.label)).toEqual([
      "Gemini Models · Five Hour Limit Remaining",
      "Gemini Models · Weekly Limit Remaining",
      "Claude and GPT models · Five Hour Limit Remaining",
      "Claude and GPT models · Weekly Limit Remaining",
    ]);
  });

  it("orders explicit pool snapshots Gemini-first and preserves non-Gemini first-seen order", () => {
    const windows: RuntimeRateLimitWindow[] = [
      session(0, { kind: "weekly", window_minutes: 10080, pool: "Claude and GPT models" }),
      session(5, { kind: "session", pool: "Alpha Pool" }),
      session(41, { kind: "weekly", window_minutes: 10080, pool: "Gemini Models" }),
      session(10, { kind: "session", pool: "Gemini Models" }),
      session(0, { kind: "session", pool: "Claude and GPT models" }),
    ];
    expect(sortRateLimitWindows(windows).map((w) => `${w.pool}:${w.kind}`)).toEqual([
      "Gemini Models:session",
      "Gemini Models:weekly",
      "Claude and GPT models:session",
      "Claude and GPT models:weekly",
      "Alpha Pool:session",
    ]);
  });

  it("keeps non-pooled snapshots in their original order", () => {
    const windows: RuntimeRateLimitWindow[] = [
      session(41, { kind: "weekly", window_minutes: 10080 }),
      session(10, { kind: "session" }),
    ];
    expect(sortRateLimitWindows(windows, "claude")).toEqual(windows);
  });
});

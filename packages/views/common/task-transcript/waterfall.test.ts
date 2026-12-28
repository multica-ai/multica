// @vitest-environment node
import { describe, expect, it } from "vitest";
import { buildSteps, groupSteps, type TraceGroupRow } from "./build-steps";
import type { TimelineItem } from "./build-timeline";
import {
  buildWaterfallWindow,
  computeGroupSpan,
  computeStepSpans,
  findSlowestCall,
  formatLaneTotal,
  formatWaterfallTick,
  waterfallBarPosition,
} from "./waterfall";

const T0 = "2026-08-15T10:00:00.000Z";
function at(seconds: number): string {
  return new Date(Date.parse(T0) + seconds * 1000).toISOString();
}

describe("buildWaterfallWindow", () => {
  it("returns null when steps have no timestamps", () => {
    const steps = buildSteps([
      { seq: 1, type: "tool_use", tool: "Bash" },
      { seq: 2, type: "tool_result", tool: "Bash", output: "ok" },
    ]);

    expect(buildWaterfallWindow(steps, undefined, undefined)).toBeNull();
  });

  it("returns null for zero-duration runs", () => {
    const steps = buildSteps([
      { seq: 1, type: "tool_use", tool: "Bash", created_at: at(0) },
      { seq: 2, type: "tool_result", tool: "Bash", output: "ok", created_at: at(0) },
    ]);

    expect(buildWaterfallWindow(steps, at(0), at(0))).toBeNull();
  });

  it("stretches to nowMs for a live run past the last recorded event", () => {
    const steps = buildSteps([
      { seq: 1, type: "tool_use", tool: "Bash", created_at: at(5) },
    ]);

    const win = buildWaterfallWindow(steps, at(0), undefined, Date.parse(at(30)))!;

    expect(win.totalMs).toBe(30_000);
    expect(win.ticks[0]).toBe(0);
    expect(win.ticks.at(-1)).toBe(30_000);
  });
});

describe("computeStepSpans", () => {
  it("maps thinking, tool calls, and errors onto the shared wall-clock axis", () => {
    const items: TimelineItem[] = [
      { seq: 1, type: "thinking", content: "plan", created_at: at(0) },
      { seq: 2, type: "tool_use", tool: "Bash", created_at: at(10) },
      { seq: 3, type: "tool_result", tool: "Bash", output: "ok", created_at: at(40) },
      { seq: 4, type: "error", content: "boom", created_at: at(45) },
    ];
    const steps = buildSteps(items);
    const win = buildWaterfallWindow(steps, at(0), at(60))!;
    const spans = computeStepSpans(steps, win, false);

    expect(spans.get(1)).toEqual({ startMs: 0, durationMs: 10_000, tone: "model" });
    expect(spans.get(2)).toEqual({ startMs: 10_000, durationMs: 30_000, tone: "tool" });
    expect(spans.get(4)).toEqual({ startMs: 45_000, durationMs: 15_000, tone: "error" });
  });

  it("grows an unfinished call to the live window end", () => {
    const steps = buildSteps([
      { seq: 1, type: "tool_use", tool: "Bash", created_at: at(10) },
    ]);
    const win = buildWaterfallWindow(steps, at(0), undefined, Date.parse(at(35)))!;
    const spans = computeStepSpans(steps, win, true);

    expect(spans.get(1)).toEqual({ startMs: 10_000, durationMs: 25_000, tone: "running" });
  });

  it("falls back to the gap since the prior step when a message shares the next step's timestamp", () => {
    const steps = buildSteps([
      { seq: 1, type: "tool_use", tool: "Read", created_at: at(0) },
      { seq: 2, type: "tool_result", tool: "Read", output: "ok", created_at: at(5) },
      { seq: 3, type: "thinking", content: "done thinking", created_at: at(15) },
      { seq: 4, type: "tool_use", tool: "Edit", created_at: at(15) },
      { seq: 5, type: "tool_result", tool: "Edit", output: "ok", created_at: at(20) },
    ]);
    const win = buildWaterfallWindow(steps, at(0), at(20))!;
    const spans = computeStepSpans(steps, win, false);

    expect(spans.get(3)).toEqual({ startMs: 5_000, durationMs: 10_000, tone: "model" });
  });

  it("gives a Telepathy wait its own tone, while it holds and once it is answered", () => {
    const steps = buildSteps([
      { seq: 1, type: "tool_use", tool: "Bash", input: { command: "multica telepathy send --wait 'Ready?'" }, created_at: at(0) },
      { seq: 2, type: "tool_result", tool: "Bash", output: "yes", created_at: at(30) },
      { seq: 3, type: "tool_use", tool: "mcp__multica-telepathy__telepathy_wait", input: { id: "tp-1" }, created_at: at(30) },
    ]);
    const win = buildWaterfallWindow(steps, at(0), undefined, Date.parse(at(60)))!;
    const spans = computeStepSpans(steps, win, true);

    expect(spans.get(1)).toEqual({ startMs: 0, durationMs: 30_000, tone: "telepathy" });
    expect(spans.get(3)).toEqual({ startMs: 30_000, durationMs: 30_000, tone: "telepathy" });
  });
});

describe("computeGroupSpan", () => {
  it("spans from the first call start to the last call end", () => {
    const steps = buildSteps([
      { seq: 1, type: "tool_use", tool: "Read", created_at: at(5) },
      { seq: 2, type: "tool_result", tool: "Read", output: "a", created_at: at(7) },
      { seq: 3, type: "tool_use", tool: "Read", created_at: at(8) },
      { seq: 4, type: "tool_result", tool: "Read", output: "b", created_at: at(10) },
      { seq: 5, type: "tool_use", tool: "Read", created_at: at(11) },
      { seq: 6, type: "tool_result", tool: "Read", output: "c", created_at: at(15) },
    ]);
    const [group] = groupSteps(steps);
    const win = buildWaterfallWindow(steps, at(0), at(30))!;

    expect(computeGroupSpan(group as TraceGroupRow, win, false)).toEqual({
      startMs: 5_000,
      durationMs: 10_000,
      tone: "group",
    });
  });
});

describe("findSlowestCall", () => {
  it("picks the longest positive-duration call and counts all timed calls", () => {
    const steps = buildSteps([
      { seq: 1, type: "tool_use", tool: "Read", created_at: at(0) },
      { seq: 2, type: "tool_result", tool: "Read", output: "a", created_at: at(1) },
      { seq: 3, type: "tool_use", tool: "Bash", created_at: at(2) },
      { seq: 4, type: "tool_result", tool: "Bash", output: "b", created_at: at(34) },
      { seq: 5, type: "tool_use", tool: "Edit", created_at: at(35) },
      { seq: 6, type: "tool_result", tool: "Edit", output: "c", created_at: at(35) },
    ]);

    const match = findSlowestCall(steps);
    expect(match?.step.seq).toBe(3);
    expect(match?.timedCount).toBe(2);
  });

  it("returns null when no call has a positive duration", () => {
    const steps = buildSteps([
      { seq: 1, type: "tool_use", tool: "Bash" },
      { seq: 2, type: "tool_result", tool: "Bash", output: "ok" },
    ]);

    expect(findSlowestCall(steps)).toBeNull();
  });
});

describe("formatting & bar geometry", () => {
  it("formats compact ticks and lane totals cleanly", () => {
    expect(formatWaterfallTick(0)).toBe("0s");
    expect(formatWaterfallTick(30_000)).toBe("30s");
    expect(formatWaterfallTick(60_000)).toBe("1m");
    expect(formatWaterfallTick(90_000)).toBe("1m 30s");
    expect(formatWaterfallTick(3_600_000)).toBe("1h");
    expect(formatWaterfallTick(4_500_000)).toBe("1h 15m");

    expect(formatLaneTotal(45_000)).toBe("45s");
    expect(formatLaneTotal(65_000)).toBe("1m 05s");
    expect(formatLaneTotal(3_900_000)).toBe("1h 05m");
  });

  it("clamps bar left so minimum-width slivers stay inside the track", () => {
    expect(waterfallBarPosition({ startMs: 99_900, durationMs: 100 }, 100_000)).toEqual({
      left: "min(99.9%, 100% - max(3px, 0.1%))",
      width: "max(3px, 0.1%)",
    });
  });
});

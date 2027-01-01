// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentTask, TaskUsage } from "@multica/core/types";
import {
  buildRunTimeline,
  cacheHitRate,
  cumulativeCostAt,
  cumulativeCostStatusAt,
  groupRunsByDay,
  idleSpanAround,
  niceTicks,
  runIndexAt,
  shortModelName,
  stepCurvePath,
  timeTicks,
} from "./issue-run-timeline";

function makeTask(overrides: Partial<AgentTask> = {}): AgentTask {
  return {
    id: "task-1",
    agent_id: "agent-1",
    runtime_id: "runtime-1",
    issue_id: "issue-1",
    status: "completed",
    priority: 0,
    dispatched_at: null,
    started_at: "2026-09-24T10:00:00",
    completed_at: "2026-09-24T10:30:00",
    result: null,
    error: null,
    created_at: "2026-09-24T09:59:00",
    ...overrides,
  };
}

// claude-opus-5 at 5 / 25 / 0.50 / 6.25 per million: 1M output = $25.
function usage(outputTokens: number): TaskUsage[] {
  return [
    {
      provider: "anthropic",
      model: "claude-opus-5",
      input_tokens: 0,
      output_tokens: outputTokens,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
    },
  ];
}

const NOW = new Date("2026-09-27T18:00:00").getTime();

describe("buildRunTimeline", () => {
  it("orders runs by start and falls back to dispatch, then creation", () => {
    const timeline = buildRunTimeline(
      [
        makeTask({ id: "late", started_at: "2026-09-25T09:00:00", completed_at: "2026-09-25T09:10:00" }),
        makeTask({
          id: "never-started",
          status: "cancelled",
          started_at: null,
          dispatched_at: null,
          created_at: "2026-09-24T08:00:00",
          completed_at: null,
        }),
        makeTask({ id: "dispatched", started_at: null, dispatched_at: "2026-09-24T09:00:00" }),
      ],
      NOW,
    );

    expect(timeline.runs.map((r) => r.task.id)).toEqual(["never-started", "dispatched", "late"]);
    // A run cancelled before it started still lands on the axis, as a sliver.
    const sliver = timeline.runs[0]!;
    expect(sliver.endMs).toBe(sliver.startMs);
  });

  it("stretches active runs to now and keeps them out of agent time", () => {
    const timeline = buildRunTimeline(
      [
        makeTask({ id: "done" }),
        makeTask({ id: "live", status: "running", started_at: "2026-09-27T17:00:00", completed_at: null }),
      ],
      NOW,
    );

    const live = timeline.runs.find((r) => r.task.id === "live")!;
    expect(live.active).toBe(true);
    expect(live.endMs).toBe(NOW);
    expect(timeline.activeCount).toBe(1);
    expect(timeline.agentMs).toBe(30 * 60 * 1000);
    // Elapsed runs from the first start to now, while a run is still going.
    expect(timeline.elapsedMs).toBe(NOW - new Date("2026-09-24T10:00:00").getTime());
  });

  it("ignores deferred runs, which the execution log does not list", () => {
    const timeline = buildRunTimeline([makeTask({ status: "deferred" })], NOW);
    expect(timeline.runs).toHaveLength(0);
  });

  it("steps the cumulative cost at completion, in completion order", () => {
    // `a` starts first but finishes last; the curve must still only rise.
    const timeline = buildRunTimeline(
      [
        makeTask({ id: "a", started_at: "2026-09-24T10:00:00", completed_at: "2026-09-24T12:00:00", usage: usage(400_000) }),
        makeTask({ id: "b", started_at: "2026-09-24T10:30:00", completed_at: "2026-09-24T11:00:00", usage: usage(200_000) }),
        makeTask({ id: "unpriced", started_at: "2026-09-24T13:00:00", completed_at: "2026-09-24T13:05:00" }),
      ],
      NOW,
    );

    expect(timeline.cumulative.map((s) => s.cost)).toEqual([5, 15]);
    expect(timeline.cumulative.map((s) => s.t)).toEqual([
      new Date("2026-09-24T11:00:00").getTime(),
      new Date("2026-09-24T12:00:00").getTime(),
    ]);
    expect(timeline.totalCost).toBe(15);
    expect(timeline.pricedCount).toBe(2);
    expect(timeline.maxRunCost).toBe(10);
  });

  it("totals cost, tokens and the priciest run over priced runs only", () => {
    const timeline = buildRunTimeline(
      [
        makeTask({ id: "a", usage: usage(400_000) }),
        makeTask({ id: "b", started_at: "2026-09-24T11:00:00", completed_at: "2026-09-24T11:30:00", usage: usage(200_000) }),
        makeTask({ id: "unpriced", started_at: "2026-09-24T13:00:00", completed_at: "2026-09-24T13:05:00" }),
      ],
      NOW,
    );

    expect(timeline.totalCost).toBe(15);
    expect(timeline.pricedCount).toBe(2);
    expect(timeline.maxRunCost).toBe(10);
    expect(timeline.tokens).toEqual({ input: 0, output: 600_000, cacheRead: 0, cacheWrite: 0, total: 600_000 });
  });

  it("splits the spend by agent and by model, largest first", () => {
    const timeline = buildRunTimeline(
      [
        makeTask({ id: "a", agent_id: "agent-a", usage: usage(200_000) }),
        makeTask({
          id: "b",
          agent_id: "agent-b",
          started_at: "2026-09-24T11:00:00",
          usage: [
            ...usage(400_000),
            // claude-sonnet-5 at 2 / 10: 2M output = $20.
            { provider: "anthropic", model: "claude-sonnet-5", input_tokens: 0, output_tokens: 2_000_000, cache_read_tokens: 0, cache_write_tokens: 0 },
          ],
        }),
      ],
      NOW,
    );

    expect(timeline.costByAgent).toEqual([
      {
        key: "agent-b",
        cost: 30,
        costStatus: "complete",
        costCompleteness: {
          status: "complete",
          hasPendingOrFailed: false,
          hasMissingRates: false,
          hasPricedRows: true,
        },
      },
      {
        key: "agent-a",
        cost: 5,
        costStatus: "complete",
        costCompleteness: {
          status: "complete",
          hasPendingOrFailed: false,
          hasMissingRates: false,
          hasPricedRows: true,
        },
      },
    ]);
    // A run that used two models counts toward each at its own rate.
    expect(timeline.costByModel).toEqual([
      {
        key: "claude-sonnet-5",
        cost: 20,
        costStatus: "complete",
        costCompleteness: {
          status: "complete",
          hasPendingOrFailed: false,
          hasMissingRates: false,
          hasPricedRows: true,
        },
      },
      {
        key: "claude-opus-5",
        cost: 15,
        costStatus: "complete",
        costCompleteness: {
          status: "complete",
          hasPendingOrFailed: false,
          hasMissingRates: false,
          hasPricedRows: true,
        },
      },
    ]);
    expect(timeline.costStatus).toBe("complete");
  });

  it("marks timeline and day totals partial when priced and unpriced runs are mixed", () => {
    const timeline = buildRunTimeline(
      [
        makeTask({
          id: "priced",
          agent_id: "agent-a",
          started_at: "2026-09-24T10:00:00",
          usage: usage(200_000), // $5
        }),
        makeTask({
          id: "unpriced",
          agent_id: "agent-b",
          started_at: "2026-09-24T11:00:00",
          usage: [
            {
              provider: "acme",
              model: "unknown-model-x",
              input_tokens: 1_000_000,
              output_tokens: 0,
              cache_read_tokens: 0,
              cache_write_tokens: 0,
            },
          ],
        }),
      ],
      NOW,
    );

    expect(timeline.costStatus).toBe("partial");
    expect(timeline.peak).toBeNull();
    expect(timeline.costByAgent).toEqual([
      {
        key: "agent-a",
        cost: 5,
        costStatus: "complete",
        costCompleteness: {
          status: "complete",
          hasPendingOrFailed: false,
          hasMissingRates: false,
          hasPricedRows: true,
        },
      },
      {
        key: "agent-b",
        cost: 0,
        costStatus: "unavailable",
        costCompleteness: {
          status: "unavailable",
          hasPendingOrFailed: false,
          hasMissingRates: true,
          hasPricedRows: false,
        },
      },
    ]);
    const days = groupRunsByDay(timeline.runs);
    expect(days[0]?.costStatus).toBe("partial");
  });

  it("tracks cumulative cost completeness in completion order rather than reusing the final status", () => {
    // Unpriced run finishes first (10:30), $5 priced run finishes second (15:10).
    // Final timeline status is "partial", but at 10:30 and during the idle
    // stretch between them no priced run has finished yet -> "unavailable".
    const timeline = buildRunTimeline(
      [
        makeTask({
          id: "unpriced-first",
          started_at: "2026-09-24T10:00:00",
          completed_at: "2026-09-24T10:30:00",
          usage: [
            {
              provider: "acme",
              model: "unknown-model-x",
              input_tokens: 1_000_000,
              output_tokens: 0,
              cache_read_tokens: 0,
              cache_write_tokens: 0,
            },
          ],
        }),
        makeTask({
          id: "priced-second",
          started_at: "2026-09-24T15:00:00",
          completed_at: "2026-09-24T15:10:00",
          usage: usage(200_000), // $5
        }),
      ],
      NOW,
    );

    expect(timeline.costStatus).toBe("partial");
    expect(timeline.cumulative.map((s) => ({ cost: s.cost, costStatus: s.costStatus }))).toEqual([
      { cost: 0, costStatus: "unavailable" },
      { cost: 5, costStatus: "partial" },
    ]);
    expect(timeline.runs[0]?.costSoFarStatus).toBe("unavailable");
    expect(timeline.runs[1]?.costSoFarStatus).toBe("partial");
    expect(
      cumulativeCostStatusAt(timeline.cumulative, new Date("2026-09-24T12:00:00").getTime()),
    ).toBe("unavailable");
    expect(
      cumulativeCostStatusAt(timeline.cumulative, new Date("2026-09-24T16:00:00").getTime()),
    ).toBe("partial");

    // Reverse order: priced run finishes first -> complete during/after run 1,
    // then becomes partial only after the unpriced run finishes.
    const reverse = buildRunTimeline(
      [
        makeTask({
          id: "priced-first",
          started_at: "2026-09-24T10:00:00",
          completed_at: "2026-09-24T10:30:00",
          usage: usage(200_000),
        }),
        makeTask({
          id: "unpriced-second",
          started_at: "2026-09-24T15:00:00",
          completed_at: "2026-09-24T15:10:00",
          usage: [
            {
              provider: "acme",
              model: "unknown-model-x",
              input_tokens: 1_000_000,
              output_tokens: 0,
              cache_read_tokens: 0,
              cache_write_tokens: 0,
            },
          ],
        }),
      ],
      NOW,
    );
    expect(reverse.runs[0]?.costSoFarStatus).toBe("complete");
    expect(reverse.runs[1]?.costSoFarStatus).toBe("partial");
    expect(
      cumulativeCostStatusAt(reverse.cumulative, new Date("2026-09-24T12:00:00").getTime()),
    ).toBe("complete");
    expect(
      cumulativeCostStatusAt(reverse.cumulative, new Date("2026-09-24T16:00:00").getTime()),
    ).toBe("partial");
  });

  it("keeps a run without usage at no figure, not $0", () => {
    const timeline = buildRunTimeline([makeTask({ usage: [] })], NOW);
    expect(timeline.runs[0]!.usage).toBeNull();
    expect(timeline.runs[0]!.breakdown).toBeNull();
    expect(timeline.pricedCount).toBe(0);
  });

  it("splits a run's cost by what was billed", () => {
    const timeline = buildRunTimeline([makeTask({ usage: usage(1_000_000) })], NOW);
    expect(timeline.runs[0]!.breakdown).toEqual({ input: 0, output: 25, cacheRead: 0, cacheWrite: 0 });
  });

  it("puts each agent in its own lane, in order of first appearance", () => {
    const timeline = buildRunTimeline(
      [
        makeTask({ id: "b1", agent_id: "agent-b", started_at: "2026-09-24T11:00:00" }),
        makeTask({ id: "a1", agent_id: "agent-a", started_at: "2026-09-24T10:00:00" }),
        makeTask({ id: "a2", agent_id: "agent-a", started_at: "2026-09-24T12:00:00", completed_at: "2026-09-24T12:30:00" }),
      ],
      NOW,
    );

    expect(timeline.lanes.map((l) => [l.agentId, l.runs.map((r) => r.task.id)])).toEqual([
      ["agent-a", ["a1", "a2"]],
      ["agent-b", ["b1"]],
    ]);
  });

  it("names a peak only when one run moved the total enough", () => {
    const dominant = buildRunTimeline(
      [
        makeTask({ id: "big", usage: usage(800_000) }),
        makeTask({ id: "small", started_at: "2026-09-24T11:00:00", completed_at: "2026-09-24T11:10:00", usage: usage(200_000) }),
      ],
      NOW,
    );
    expect(dominant.peak?.task.id).toBe("big");

    // Ten equal runs: the biggest is 10% of the total, which explains nothing.
    const even = buildRunTimeline(
      Array.from({ length: 10 }, (_, i) =>
        makeTask({
          id: `run-${i}`,
          started_at: `2026-09-24T1${i}:00:00`,
          completed_at: `2026-09-24T1${i}:10:00`,
          usage: usage(100_000),
        }),
      ),
      NOW,
    );
    expect(even.peak).toBeNull();
  });

  it("counts failed and cancelled runs", () => {
    const timeline = buildRunTimeline(
      [makeTask({ status: "failed" }), makeTask({ status: "cancelled" }), makeTask({ status: "cancelled" })],
      NOW,
    );
    expect([timeline.failedCount, timeline.cancelledCount]).toEqual([1, 2]);
  });

  it("widens a short span so a single run does not fill the axis", () => {
    const timeline = buildRunTimeline(
      [makeTask({ started_at: "2026-09-24T10:00:00", completed_at: "2026-09-24T10:00:14" })],
      NOW,
    );
    const [d0, d1] = timeline.domain;
    expect(d1 - d0).toBeGreaterThanOrEqual(60 * 60 * 1000);
  });
});

describe("credits", () => {
  const credits = (micros: number, provider = "qoder_cloud"): TaskUsage[] => [
    {
      provider,
      model: "",
      input_tokens: 0,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
      credits_micros: micros,
    },
  ];

  it("totals credits separately from USD, per timeline and per day", () => {
    const timeline = buildRunTimeline(
      [
        makeTask({ id: "a", usage: credits(1_000_000) }),
        makeTask({ id: "b", started_at: "2026-09-24T11:00:00", completed_at: "2026-09-24T11:30:00", usage: credits(500_000) }),
        makeTask({ id: "c", started_at: "2026-09-25T11:00:00", completed_at: "2026-09-25T11:30:00", usage: usage(200_000) }),
      ],
      NOW,
    );

    expect(timeline.totalCredits).toEqual(new Map([["qoder_cloud", 1.5]]));
    expect(timeline.totalCost).toBe(5);
    expect(groupRunsByDay(timeline.runs).map((g) => g.credits)).toEqual([new Map(), new Map([["qoder_cloud", 1.5]])]);
  });

  it("keeps different providers separate in timeline and day totals", () => {
    const timeline = buildRunTimeline([
      makeTask({ id: "a", usage: credits(1_000_000) }),
      makeTask({ id: "b", usage: credits(2_000_000, "other") }),
      makeTask({ id: "c", usage: credits(500_000) }),
    ], NOW);
    const expected = new Map([["qoder_cloud", 1.5], ["other", 2]]);
    expect(timeline.totalCredits).toEqual(expected);
    expect(groupRunsByDay(timeline.runs)[0]?.credits).toEqual(expected);
  });

  it("reports no credits when no run was billed in credits", () => {
    expect(buildRunTimeline([makeTask({ usage: usage(200_000) })], NOW).totalCredits.size).toBe(0);
  });
});

describe("costSoFar", () => {
  it("reads the curve at each run's end, unpriced runs included", () => {
    const timeline = buildRunTimeline(
      [
        makeTask({ id: "a", started_at: "2026-09-24T10:00:00", completed_at: "2026-09-24T10:30:00", usage: usage(400_000) }),
        makeTask({ id: "gap", status: "cancelled", started_at: "2026-09-24T11:00:00", completed_at: "2026-09-24T11:00:05" }),
        makeTask({ id: "b", started_at: "2026-09-24T12:00:00", completed_at: "2026-09-24T12:30:00", usage: usage(200_000) }),
      ],
      NOW,
    );
    expect(timeline.runs.map((r) => [r.task.id, r.costSoFar])).toEqual([
      ["a", 10],
      ["gap", 10],
      ["b", 15],
    ]);
  });
});

describe("runIndexAt", () => {
  const MINUTE = 60_000;
  const { runs } = buildRunTimeline(
    [
      makeTask({ id: "a", started_at: "2026-09-24T10:00:00", completed_at: "2026-09-24T10:30:00" }),
      makeTask({ id: "b", started_at: "2026-09-24T14:00:00", completed_at: "2026-09-24T14:00:20" }),
    ],
    NOW,
  );
  const at = (iso: string, slopMs = MINUTE) => {
    const i = runIndexAt(runs, new Date(iso).getTime(), slopMs);
    return i < 0 ? null : runs[i]!.task.id;
  };

  it("picks the run under the pointer", () => {
    expect(at("2026-09-24T10:15:00")).toBe("a");
  });

  it("reaches a sliver of a run within the slop", () => {
    // `b` lasts 20s; the pointer lands a few pixels — here 40s — off it.
    expect(at("2026-09-24T13:59:20")).toBe("b");
    expect(at("2026-09-24T14:01:00")).toBe("b");
  });

  it("reports no run between runs instead of snapping across the gap", () => {
    // Review repro (MUL-7780): the crosshair used to jump to whichever run
    // was nearest, hundreds of pixels from the pointer.
    expect(at("2026-09-24T11:00:00")).toBeNull();
    expect(at("2026-09-24T13:00:00")).toBeNull();
    expect(at("2026-09-25T00:00:00")).toBeNull();
  });

  it("prefers the run the pointer is inside over one it is merely near", () => {
    const { runs: adjacent } = buildRunTimeline(
      [
        makeTask({ id: "long", started_at: "2026-09-24T10:00:00", completed_at: "2026-09-24T11:00:00" }),
        makeTask({ id: "blip", started_at: "2026-09-24T11:00:30", completed_at: "2026-09-24T11:00:40" }),
      ],
      NOW,
    );
    const i = runIndexAt(adjacent, new Date("2026-09-24T10:59:50").getTime(), MINUTE);
    expect(adjacent[i]!.task.id).toBe("long");
  });

  it("reaches a run nested inside a longer one", () => {
    // Review repro: A 09:00–12:00 wraps B 10:00–11:00. Over B, B must win.
    const { runs: nested } = buildRunTimeline(
      [
        makeTask({ id: "outer", started_at: "2026-09-24T09:00:00", completed_at: "2026-09-24T12:00:00" }),
        makeTask({ id: "inner", started_at: "2026-09-24T10:00:00", completed_at: "2026-09-24T11:00:00" }),
      ],
      NOW,
    );
    const pick = (iso: string) => nested[runIndexAt(nested, new Date(iso).getTime(), MINUTE)]!.task.id;
    expect(pick("2026-09-24T10:30:00")).toBe("inner");
    expect(pick("2026-09-24T09:30:00")).toBe("outer");
    expect(pick("2026-09-24T11:30:00")).toBe("outer");
  });

  it("stays in the lane the pointer is over", () => {
    const { runs: lanes } = buildRunTimeline(
      [
        makeTask({ id: "lambda", agent_id: "agent-lambda", started_at: "2026-09-24T10:00:00", completed_at: "2026-09-24T10:20:00" }),
        makeTask({ id: "emacs", agent_id: "agent-emacs", started_at: "2026-09-24T09:00:00", completed_at: "2026-09-24T12:00:00" }),
      ],
      NOW,
    );
    const t = new Date("2026-09-24T10:10:00").getTime();
    expect(lanes[runIndexAt(lanes, t, MINUTE)]!.task.id).toBe("lambda");
    expect(lanes[runIndexAt(lanes, t, MINUTE, "agent-emacs")]!.task.id).toBe("emacs");
  });

  it("has nothing to point at without runs", () => {
    expect(runIndexAt([], 0, MINUTE)).toBe(-1);
  });
});

describe("cumulativeCostAt", () => {
  const timeline = buildRunTimeline(
    [
      makeTask({ id: "a", started_at: "2026-09-24T10:00:00", completed_at: "2026-09-24T10:30:00", usage: usage(400_000) }),
      makeTask({ id: "b", started_at: "2026-09-24T11:00:00", completed_at: "2026-09-24T11:30:00", usage: usage(200_000) }),
    ],
    NOW,
  );
  const at = (iso: string) => cumulativeCostAt(timeline.cumulative, new Date(iso).getTime());

  it("reads the curve: flat until a run finishes, then up by its cost", () => {
    expect(at("2026-09-24T09:00:00")).toBe(0);
    // Mid-run nothing has been billed yet — usage lands at completion.
    expect(at("2026-09-24T10:15:00")).toBe(0);
    expect(at("2026-09-24T10:30:00")).toBe(10);
    expect(at("2026-09-24T10:45:00")).toBe(10);
    expect(at("2026-09-24T12:00:00")).toBe(15);
  });
});

describe("idleSpanAround", () => {
  const { runs } = buildRunTimeline(
    [
      makeTask({ id: "a", agent_id: "agent-lambda", started_at: "2026-09-24T10:00:00", completed_at: "2026-09-24T10:30:00" }),
      makeTask({ id: "b", agent_id: "agent-emacs", started_at: "2026-09-24T11:00:00", completed_at: "2026-09-24T11:10:00" }),
      makeTask({ id: "c", agent_id: "agent-lambda", started_at: "2026-09-24T12:00:00", completed_at: "2026-09-24T12:30:00" }),
    ],
    NOW,
  );
  const ms = (iso: string) => new Date(iso).getTime();

  it("spans from the last run's end to the next run's start", () => {
    expect(idleSpanAround(runs, ms("2026-09-24T10:45:00"))).toEqual({
      fromMs: ms("2026-09-24T10:30:00"),
      toMs: ms("2026-09-24T11:00:00"),
    });
  });

  it("reads one lane's quiet stretch", () => {
    expect(idleSpanAround(runs, ms("2026-09-24T10:45:00"), "agent-lambda")).toEqual({
      fromMs: ms("2026-09-24T10:30:00"),
      toMs: ms("2026-09-24T12:00:00"),
    });
  });

  it("leaves an open side before the first run and after the last", () => {
    expect(idleSpanAround(runs, ms("2026-09-24T09:00:00")).fromMs).toBeNull();
    expect(idleSpanAround(runs, ms("2026-09-24T13:00:00")).toMs).toBeNull();
  });
});

describe("stepCurvePath", () => {
  it("rises at each step and holds flat to the right edge", () => {
    const { line, area } = stepCurvePath(
      [
        { t: 250, cost: 5, costStatus: "complete" },
        { t: 750, cost: 10, costStatus: "complete" },
      ],
      [0, 1000],
      10,
    );
    expect(line).toBe("M0,100 L250.00,100.00 L250.00,50.00 L750.00,50.00 L750.00,0.00 L1000,0.00");
    expect(area).toBe(`${line} L1000,100 L0,100 Z`);
  });
});

describe("cacheHitRate", () => {
  it("is the share of prompt tokens served from cache", () => {
    expect(cacheHitRate({ input: 100, cacheRead: 800, cacheWrite: 100 })).toBe(0.8);
  });

  it("has no rate without prompt tokens", () => {
    expect(cacheHitRate({ input: 0, cacheRead: 0, cacheWrite: 0 })).toBeNull();
  });
});

describe("niceTicks", () => {
  it("steps in clean values and tops out at or above the max", () => {
    expect(niceTicks(166)).toEqual([50, 100, 150, 200]);
    expect(niceTicks(100)).toEqual([25, 50, 75, 100]);
    expect(niceTicks(2)).toEqual([0.5, 1, 1.5, 2]);
    expect(niceTicks(0.37)).toEqual([0.1, 0.2, 0.3, 0.4]);
  });

  it("has nothing to mark without a total", () => {
    expect(niceTicks(0)).toEqual([]);
  });
});

describe("timeTicks", () => {
  it("marks local midnights across a multi-day issue", () => {
    const ticks = timeTicks([
      new Date("2026-09-23T20:00:00").getTime(),
      new Date("2026-09-27T18:00:00").getTime(),
    ]);
    expect(ticks.every((t) => t.kind === "day")).toBe(true);
    expect(ticks.map((t) => new Date(t.t).getDate())).toEqual([24, 25, 26, 27]);
    expect(ticks.every((t) => new Date(t.t).getHours() === 0)).toBe(true);
  });

  it("marks whole hours when the issue fits in a day", () => {
    const ticks = timeTicks([
      new Date("2026-09-24T09:40:00").getTime(),
      new Date("2026-09-24T15:10:00").getTime(),
    ]);
    expect(ticks.every((t) => t.kind === "hour")).toBe(true);
    expect(ticks.map((t) => new Date(t.t).getHours())).toEqual([10, 11, 12, 13, 14, 15]);
  });

  it("thins daily ticks on a long issue", () => {
    const ticks = timeTicks([
      new Date("2026-08-01T00:00:00").getTime(),
      new Date("2026-09-27T00:00:00").getTime(),
    ]);
    expect(ticks.length).toBeLessThanOrEqual(8);
  });
});

describe("groupRunsByDay", () => {
  it("lists newest day first, newest run first, with day totals", () => {
    const { runs } = buildRunTimeline(
      [
        makeTask({ id: "d1-a", started_at: "2026-09-24T10:00:00", completed_at: "2026-09-24T10:30:00", usage: usage(200_000) }),
        makeTask({ id: "d1-b", started_at: "2026-09-24T15:00:00", completed_at: "2026-09-24T15:10:00", usage: usage(400_000) }),
        makeTask({ id: "d2-a", started_at: "2026-09-25T09:00:00", completed_at: "2026-09-25T09:20:00" }),
      ],
      NOW,
    );

    const groups = groupRunsByDay(runs);
    expect(groups.map((g) => g.runs.map((r) => r.task.id))).toEqual([["d2-a"], ["d1-b", "d1-a"]]);
    expect(groups[1]!.cost).toBe(15);
    expect(groups[1]!.agentMs).toBe(40 * 60 * 1000);
  });
});

describe("shortModelName", () => {
  it("shortens the families it knows", () => {
    expect(shortModelName("claude-opus-5-5-high")).toBe("Opus 5.5 high");
    expect(shortModelName("claude-sonnet-4-5-20250929")).toBe("Sonnet 4.5");
    expect(shortModelName("anthropic/claude-opus-5[1m]")).toBe("Opus 5");
    expect(shortModelName("gpt-6.1-sol")).toBe("GPT-6.1 Sol");
    expect(shortModelName("gemini-2.5-pro")).toBe("Gemini 2.5 Pro");
  });

  it("leaves an unfamiliar id as it is", () => {
    expect(shortModelName("kimi-k2")).toBe("kimi-k2");
  });
});

// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  buildLanes,
  buildSteps,
  groupSteps,
  laneSegmentPosition,
  rowCalls,
  timelineTicks,
  toolKindTotals,
  type TraceCallStep,
} from "./build-steps";
import { buildTimeline, type TimelineItem } from "./build-timeline";

const T0 = "2026-08-15T10:00:00.000Z";
function at(seconds: number): string {
  return new Date(Date.parse(T0) + seconds * 1000).toISOString();
}

let seq = 0;
function call(tool: string, seconds: number, input?: Record<string, unknown>): TimelineItem {
  return { seq: ++seq, type: "tool_use", tool, input, created_at: at(seconds) };
}
function result(tool: string, seconds: number, output = "ok"): TimelineItem {
  return { seq: ++seq, type: "tool_result", tool, output, created_at: at(seconds) };
}
function text(seconds: number, content = "done"): TimelineItem {
  return { seq: ++seq, type: "text", content, created_at: at(seconds) };
}

describe("buildSteps", () => {
  it("pairs parallel same-tool results by call ID after timeline projection", () => {
    const messages = [
      { ...call("Bash", 0, { command: "slow-A" }), call_id: "attempt-1:A" },
      { ...call("Bash", 1, { command: "fast-B" }), call_id: "attempt-1:B" },
      { ...result("Bash", 3, "B finished"), call_id: "attempt-1:B" },
      { ...result("Bash", 10, "A finished"), call_id: "attempt-1:A" },
    ].map((item) => ({ ...item, task_id: "task-1", issue_id: "issue-1" }));
    // Live snapshots and a fresh history response must use the same pairing.
    for (const rows of [messages.slice(0, 3), messages, structuredClone(messages)]) {
      const steps = buildSteps(buildTimeline(rows)) as TraceCallStep[];
      expect(steps).toHaveLength(2);
      expect(steps[1]!.result?.output).toBe("B finished");
      expect(steps[1]!.durationMs).toBe(2000);
      if (rows.length === 4) {
        expect(steps[0]!.result?.output).toBe("A finished");
        expect(steps[0]!.durationMs).toBe(10000);
      } else {
        expect(steps[0]!.result).toBeUndefined();
      }
    }
  });

  it("folds a call and its result into one step", () => {
    const steps = buildSteps([call("Bash", 0), result("Bash", 4)]);

    expect(steps).toHaveLength(1);
    const step = steps[0] as TraceCallStep;
    expect(step.kind).toBe("call");
    expect(step.tool).toBe("Bash");
    expect(step.call).toBeDefined();
    expect(step.result).toBeDefined();
    expect(step.durationMs).toBe(4000);
  });

  it("hides both payloads when either paired side is hidden, including orphan results", () => {
    const steps = buildSteps([
      { seq: 1, type: "tool_use", tool: "Bash", input: { command: "sentinel-input" } },
      {
        seq: 2,
        type: "tool_result",
        tool: "Bash",
        detailsHidden: true,
        get output(): string { throw new Error("hidden output was read"); },
      },
      {
        seq: 3,
        type: "tool_use",
        tool: "Bash",
        detailsHidden: true,
        get input(): Record<string, unknown> { throw new Error("hidden input was read"); },
      },
      { seq: 4, type: "tool_result", tool: "Bash", output: "sentinel-output" },
      {
        seq: 5,
        type: "tool_result",
        tool: "Bash",
        detailsHidden: true,
        get output(): string { throw new Error("hidden output was read"); },
      },
    ]) as TraceCallStep[];

    expect(steps).toHaveLength(3);
    expect(steps.every((step) => step.call?.input === undefined && step.result?.output === undefined)).toBe(true);
    expect(steps.slice(0, 2).every((step) => step.call?.detailsHidden && step.result?.detailsHidden)).toBe(true);
    expect(steps[2]?.result?.detailsHidden).toBe(true);
    expect(JSON.stringify(steps)).not.toContain("sentinel-input");
    expect(JSON.stringify(steps)).not.toContain("sentinel-output");
  });

  it("pairs same-tool calls FIFO when two are in flight", () => {
    const first = call("Bash", 0, { command: "one" });
    const second = call("Bash", 1, { command: "two" });
    const steps = buildSteps([
      first,
      second,
      result("Bash", 5, "first done"),
      result("Bash", 9, "second done"),
    ]) as TraceCallStep[];

    expect(steps).toHaveLength(2);
    expect(steps[0]!.call?.input).toEqual({ command: "one" });
    expect(steps[0]!.result?.output).toBe("first done");
    expect(steps[1]!.result?.output).toBe("second done");
  });

  it("uses identity when a result omits its tool name", () => {
    const steps = buildSteps([
      { ...call("Bash", 0), callId: "A" },
      { ...result("", 2), callId: "A" },
    ]) as TraceCallStep[];
    expect(steps).toHaveLength(1);
    expect(steps[0]!.tool).toBe("Bash");
    expect(steps[0]!.durationMs).toBe(2000);
  });

  it("keeps unmatched identified results separate from other IDs and legacy calls", () => {
    const steps = buildSteps([
      { ...call("Bash", 0), callId: "previous:A" },
      call("Bash", 1),
      { ...result("Bash", 2, "orphan"), callId: "retry:A" },
      result("Bash", 3, "legacy"),
      { ...result("Bash", 4, "previous"), callId: "previous:A" },
    ]) as TraceCallStep[];
    expect(steps).toHaveLength(3);
    expect(steps[0]!.result?.output).toBe("previous");
    expect(steps[1]!.result?.output).toBe("legacy");
    expect(steps[2]!.call).toBeUndefined();
    expect(steps[2]!.result?.output).toBe("orphan");
    expect(steps[2]!.durationMs).toBeUndefined();
  });

  it("does not attach a result without identity to an identified call", () => {
    const steps = buildSteps([
      { ...call("Bash", 0), callId: "A" },
      result("Bash", 1),
    ]) as TraceCallStep[];
    expect(steps).toHaveLength(2);
    expect(steps[0]!.result).toBeUndefined();
    expect(steps[1]!.call).toBeUndefined();
  });

  it("keeps duplicate results as orphans once their identified call is closed", () => {
    const steps = buildSteps([
      { ...call("Bash", 0), callId: "A" },
      { ...call("Bash", 1), callId: "B" },
      { ...result("Bash", 2), callId: "A" },
      { ...result("Bash", 3), callId: "A" },
    ]) as TraceCallStep[];
    expect(steps).toHaveLength(3);
    expect(steps[0]!.durationMs).toBe(2000);
    expect(steps[1]!.result).toBeUndefined();
    expect(steps[2]!.call).toBeUndefined();
  });

  it("does not pair across different tools", () => {
    const steps = buildSteps([call("Read", 0), result("Bash", 1)]) as TraceCallStep[];

    expect(steps).toHaveLength(2);
    expect(steps[0]!.result).toBeUndefined();
    expect(steps[1]!.call).toBeUndefined();
    expect(steps[1]!.result).toBeDefined();
  });

  it("keeps a call with no result yet — a running call is not a dropped one", () => {
    const steps = buildSteps([call("Bash", 0)]) as TraceCallStep[];

    expect(steps).toHaveLength(1);
    expect(steps[0]!.result).toBeUndefined();
    expect(steps[0]!.durationMs).toBeUndefined();
  });

  it("keeps prose, thinking and errors as their own steps", () => {
    const steps = buildSteps([
      { seq: 1, type: "thinking", content: "hmm", created_at: at(0) },
      { seq: 2, type: "text", content: "here is the plan", created_at: at(1) },
      { seq: 3, type: "error", content: "boom", created_at: at(2) },
    ]);

    expect(steps.map((s) => s.kind)).toEqual(["thinking", "text", "error"]);
  });

  it("leaves duration undefined rather than guessing when a timestamp is missing", () => {
    const steps = buildSteps([
      { seq: 1, type: "tool_use", tool: "Bash" },
      { seq: 2, type: "tool_result", tool: "Bash", output: "ok" },
    ]) as TraceCallStep[];

    expect(steps[0]!.durationMs).toBeUndefined();
  });
});

describe("groupSteps", () => {
  it("spans until the last completion when parallel calls finish out of order", () => {
    const items = [
      { ...call("Read", 0), callId: "A" },
      { ...call("Read", 1), callId: "B" },
      { ...call("Read", 2), callId: "C" },
      { ...result("Read", 3), callId: "B" },
      { ...result("Read", 4), callId: "C" },
      { ...result("Read", 10), callId: "A" },
    ];
    const [group] = groupSteps(buildSteps(items));
    expect(group?.kind).toBe("group");
    if (group?.kind !== "group") throw new Error("expected a group");
    expect(group.endedAt).toBe(at(10));
    expect(group.durationMs).toBe(10000);
    const [pending] = groupSteps(buildSteps(items.slice(0, -1)));
    expect(pending?.kind === "group" && pending.durationMs).toBeUndefined();
  });

  it("folds three or more consecutive same-tool calls", () => {
    const steps = buildSteps([
      call("Read", 0),
      result("Read", 1),
      call("Read", 2),
      result("Read", 3),
      call("Read", 4),
      result("Read", 5),
    ]);

    const rows = groupSteps(steps);

    expect(rows).toHaveLength(1);
    expect(rows[0]!.kind).toBe("group");
    expect(rowCalls(rows[0]!)).toHaveLength(3);
    expect(rows[0]!.kind === "group" && rows[0]!.durationMs).toBe(5000);
  });

  it("leaves two consecutive calls alone — two commands are two things to read", () => {
    const steps = buildSteps([
      call("Bash", 0),
      result("Bash", 1),
      call("Bash", 2),
      result("Bash", 3),
    ]);

    expect(groupSteps(steps).map((r) => r.kind)).toEqual(["call", "call"]);
  });

  it("never folds shell commands — five commands are five things that happened", () => {
    const items: TimelineItem[] = [];
    for (let i = 0; i < 5; i++) {
      items.push(
        { seq: ++seq, type: "tool_use", tool: "Bash", input: { command: `step ${i}` }, created_at: at(i * 10) },
        { seq: ++seq, type: "tool_result", tool: "Bash", output: "ok", created_at: at(i * 10 + 1) },
      );
    }

    const rows = groupSteps(buildSteps(items));

    expect(rows).toHaveLength(5);
    expect(rows.every((row) => row.kind === "call")).toBe(true);
  });

  it("does not group across a different tool or across prose", () => {
    const steps = buildSteps([
      call("Read", 0),
      result("Read", 1),
      call("Read", 2),
      result("Read", 3),
      text(4),
      call("Read", 5),
      result("Read", 6),
    ]);

    expect(groupSteps(steps).map((r) => r.kind)).toEqual(["call", "call", "text", "call"]);
  });

  it("folds only consecutive calls with the same resolved Skill or MCP identity", () => {
    const differentMcp = groupSteps(buildSteps([
      call("call_mcp_tool", 0, { ServerName: "docs", ToolName: "search" }),
      call("call_mcp_tool", 1, { ServerName: "docs", ToolName: "search" }),
      call("call_mcp_tool", 2, { ServerName: "docs", ToolName: "fetch" }),
    ]));
    const sameMcp = groupSteps(buildSteps([
      call("call_mcp_tool", 3, { ServerName: "docs", ToolName: "search" }),
      call("call_mcp_tool", 4, { ServerName: "docs", ToolName: "search" }),
      call("call_mcp_tool", 5, { ServerName: "docs", ToolName: "search" }),
    ]));
    const differentSkills = groupSteps(buildSteps([
      call("Skill", 6, { skill: "ponytail" }),
      call("Skill", 7, { skill: "ponytail" }),
      call("Skill", 8, { skill: "pr" }),
    ]));
    const differentServers = groupSteps(buildSteps([
      call("read_file", 9, { server: "filesystem", arguments: { path: "a" } }),
      call("read_file", 10, { server: "filesystem", arguments: { path: "b" } }),
      call("read_file", 11, { server: "git", arguments: { path: "c" } }),
    ]));

    expect(differentMcp.map((row) => row.kind)).toEqual(["call", "call", "call"]);
    expect(sameMcp.map((row) => row.kind)).toEqual(["group"]);
    expect(differentSkills.map((row) => row.kind)).toEqual(["call", "call", "call"]);
    expect(differentServers.map((row) => row.kind)).toEqual(["call", "call", "call"]);
  });

  it("does not read hidden input while falling back to raw-tool grouping", () => {
    const items = [0, 1, 2].flatMap((index) => [
      {
        ...call("Bash", index * 2),
        detailsHidden: true,
        get input(): Record<string, unknown> { throw new Error("hidden input was read"); },
      },
      result("Bash", index * 2 + 1),
    ]);

    expect(groupSteps(buildSteps(items)).map((row) => row.kind)).toEqual(["group"]);
  });
});

describe("buildLanes", () => {
  it("splits tool spans from the model gaps that surround them", () => {
    // 0-10 model, 10-40 tool, 40-60 model.
    const steps = buildSteps([call("Bash", 10), result("Bash", 40)]);

    const lanes = buildLanes(steps, at(0), at(60))!;

    expect(lanes.tool).toEqual([{ startMs: 10_000, durationMs: 30_000, kind: "tool" }]);
    expect(lanes.model).toEqual([
      { startMs: 0, durationMs: 10_000, kind: "think" },
      { startMs: 40_000, durationMs: 20_000, kind: "think" },
    ]);
    expect(lanes.toolMs).toBe(30_000);
    expect(lanes.modelMs).toBe(30_000);
    expect(lanes.totalMs).toBe(60_000);
  });

  it("marks the gap a report landed in", () => {
    const steps = buildSteps([call("Bash", 0), result("Bash", 10), text(20)]);

    const lanes = buildLanes(steps, at(0), at(30))!;

    expect(lanes.model).toEqual([{ startMs: 10_000, durationMs: 20_000, kind: "report" }]);
  });

  it("marks the gap an error landed in, outranking a report", () => {
    const steps = buildSteps([
      call("Bash", 0),
      result("Bash", 5),
      text(10),
      { seq: 99, type: "error", content: "boom", created_at: at(12) },
    ]);

    const lanes = buildLanes(steps, at(0), at(20))!;

    expect(lanes.model.at(-1)!.kind).toBe("error");
  });

  it("merges overlapping tool spans so parallel calls are not double-counted", () => {
    const steps = buildSteps([
      call("Bash", 0),
      call("Bash", 5),
      result("Bash", 20),
      result("Bash", 30),
    ]);

    const lanes = buildLanes(steps, at(0), at(30))!;

    expect(lanes.tool).toHaveLength(1);
    expect(lanes.toolMs).toBe(30_000);
    expect(lanes.modelMs).toBe(0);
  });

  it("counts in-flight tool calls up to nowMs and deduplicates parallel live calls", () => {
    // 0-5s model, 5-30s still-running command (plus an overlapping live command from 10s).
    const single = buildSteps([call("Bash", 5, { command: "pnpm test" })]);
    const singleLanes = buildLanes(single, at(0), undefined, Date.parse(at(30)))!;

    expect(singleLanes.totalMs).toBe(30_000);
    expect(singleLanes.modelMs).toBe(5_000);
    expect(singleLanes.toolMs).toBe(25_000);
    expect(singleLanes.tool).toEqual([{ startMs: 5_000, durationMs: 25_000, kind: "tool" }]);

    const parallel = buildSteps([
      { ...call("Bash", 5, { command: "cmd-a" }), callId: "a" },
      { ...call("Bash", 10, { command: "cmd-b" }), callId: "b" },
    ]);
    const parallelLanes = buildLanes(parallel, at(0), undefined, Date.parse(at(30)))!;

    expect(parallelLanes.totalMs).toBe(30_000);
    expect(parallelLanes.modelMs).toBe(5_000);
    expect(parallelLanes.toolMs).toBe(25_000);
    expect(parallelLanes.tool).toHaveLength(1);

    expect(toolKindTotals(single, Date.parse(at(30))).command).toBe(25_000);
  });

  it("returns null when no event carries a timestamp", () => {
    const steps = buildSteps([
      { seq: 1, type: "tool_use", tool: "Bash" },
      { seq: 2, type: "tool_result", tool: "Bash", output: "ok" },
    ]);

    expect(buildLanes(steps, undefined, undefined)).toBeNull();
  });

  it("returns null for a zero-length run rather than dividing by it", () => {
    const steps = buildSteps([call("Bash", 0), result("Bash", 0)]);

    expect(buildLanes(steps, at(0), at(0))).toBeNull();
  });
});

describe("timelineTicks", () => {
  it("keeps tick density constant as the track is zoomed", () => {
    const total = 30 * 60_000;

    // Same run, four times the width: four times the labels, so the on-screen
    // spacing between them does not thin out.
    expect(timelineTicks(total, 6).length).toBeLessThanOrEqual(7);
    expect(timelineTicks(total, 24).length).toBeGreaterThan(timelineTicks(total, 6).length);
  });

  it("returns nothing for a run with no length", () => {
    expect(timelineTicks(0)).toEqual([]);
  });

  it("omits a round tick that would crowd the exact run end", () => {
    expect(timelineTicks(2 * 60_000 + 2_000, 6)).toEqual([
      0,
      30_000,
      60_000,
      90_000,
      122_000,
    ]);
  });
});

describe("laneSegmentPosition", () => {
  const total = 39 * 60_000;

  it("gives a sub-pixel call a visible, clickable minimum width", () => {
    // 40ms of a 39-minute run is well under a pixel at any sane track width,
    // so the floor is what the reader actually sees.
    const { width } = laneSegmentPosition({ startMs: 0, durationMs: 40, kind: "tool" }, total);
    const [, truePct] = width.match(/^max\(3px, ([\d.e-]+)%\)$/) ?? [];
    expect(Number(truePct)).toBeCloseTo(0.0017, 4);
  });

  it("keeps a widened sliver inside the axis instead of past its end", () => {
    // The last thing a run does ends at the run's end, so the final segment is
    // routinely a sliver at ~100%. Left unclamped, its 3px minimum lands beyond
    // the track, and those 3px of scrollable overflow are what gave the
    // timeline a scrollbar it could not settle on (#6278). Capping the offset
    // by the bar's own width is what keeps `left + width` on the axis.
    const last = laneSegmentPosition(
      { startMs: total - 300, durationMs: 300, kind: "think" },
      total,
    );
    expect(last.left).toBe(`min(${((total - 300) / total) * 100}%, 100% - ${last.width})`);
  });

  it("leaves a segment wider than the minimum where it belongs", () => {
    // min() picks the raw offset here: 25% + 50% is comfortably inside 100%.
    const mid = laneSegmentPosition(
      { startMs: total / 4, durationMs: total / 2, kind: "tool" },
      total,
    );
    expect(mid).toEqual({ left: "min(25%, 100% - max(3px, 50%))", width: "max(3px, 50%)" });
  });
});

describe("toolKindTotals", () => {
  it("splits tool time by what the calls were doing", () => {
    const steps = buildSteps([
      { seq: ++seq, type: "tool_use", tool: "Bash", input: { command: "pnpm test" }, created_at: at(0) },
      { seq: ++seq, type: "tool_result", tool: "Bash", output: "ok", created_at: at(60) },
      { seq: ++seq, type: "tool_use", tool: "Edit", input: { file_path: "a.ts", old_string: "a", new_string: "b" }, created_at: at(60) },
      { seq: ++seq, type: "tool_result", tool: "Edit", output: "ok", created_at: at(62) },
      { seq: ++seq, type: "tool_use", tool: "Read", input: { file_path: "b.ts" }, created_at: at(62) },
      { seq: ++seq, type: "tool_result", tool: "Read", output: "ok", created_at: at(63) },
    ]);

    // The lopsidedness is the point: one kind dominates, which is why this is
    // a tooltip and not three more lanes.
    expect(toolKindTotals(steps)).toEqual({
      command: 60_000,
      write: 2_000,
      read: 1_000,
      other: 0,
    });
  });

  it("counts hidden calls as other without inspecting their input", () => {
    const steps = buildSteps([
      {
        ...call("Bash", 0),
        detailsHidden: true,
        get input(): Record<string, unknown> { throw new Error("hidden input was read"); },
      },
      result("Bash", 4),
    ]);

    expect(toolKindTotals(steps)).toEqual({ command: 0, write: 0, read: 0, other: 4_000 });
  });
});

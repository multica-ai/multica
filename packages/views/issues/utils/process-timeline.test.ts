// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentTask, TimelineEntry } from "@multica/core/types";
import { isQuietRun, type CommentRun } from "../components/comment-runs";
import {
  buildActivityOnlyStream,
  groupTimelineWithProcess,
  PROCESS_GROUP_FOLD_MIN,
  resolveProcessGroupDisplay,
  summarizeProcessGroup,
  TRAILING_PROCESS_VISIBLE_LIMIT,
  trailingProcessGroupId,
  type ProcessEvent,
} from "./process-timeline";

function makeRun(
  id: string,
  overrides: Partial<AgentTask> = {},
  placement: Partial<CommentRun> = {},
): CommentRun {
  const task: AgentTask = {
    id,
    agent_id: "babysitter",
    runtime_id: "runtime",
    issue_id: "issue",
    status: "completed",
    priority: 0,
    created_at: "2026-12-02T00:00:00Z",
    started_at: null,
    dispatched_at: null,
    completed_at: "2026-12-02T00:01:00Z",
    result: null,
    error: null,
    ...overrides,
  };
  return { task, hasReply: false, ...placement };
}

function makeActivity(
  id: string,
  overrides: Partial<TimelineEntry> = {},
): TimelineEntry {
  return {
    id,
    type: "activity",
    action: "status_changed",
    actor_type: "member",
    actor_id: "user-1",
    details: { from: "todo", to: "in_progress" },
    created_at: "2026-12-02T00:00:00Z",
    ...overrides,
  };
}

function makeComment(id: string, overrides: Partial<TimelineEntry> = {}): TimelineEntry {
  return {
    id,
    type: "comment",
    actor_type: "member",
    actor_id: "user-1",
    content: "Hello",
    created_at: "2026-12-02T01:00:00Z",
    ...overrides,
  };
}

const actEvent = (id: string, overrides: Partial<TimelineEntry> = {}): ProcessEvent => ({
  kind: "activity",
  entry: makeActivity(id, overrides),
});

const quietEvent = (id: string, overrides: Partial<AgentTask> = {}): ProcessEvent => ({
  kind: "quiet-run",
  run: makeRun(id, overrides),
});

describe("isQuietRun", () => {
  it("matches completed top-level runs with no reply or output", () => {
    expect(isQuietRun(makeRun("a"))).toBe(true);
    expect(isQuietRun(makeRun("b", { status: "failed" }))).toBe(false);
    expect(isQuietRun(makeRun("c", { status: "running" }))).toBe(false);
    expect(isQuietRun(makeRun("d", {}, { hasReply: true, commentId: "c1" }))).toBe(false);
    expect(isQuietRun(makeRun("e", {}, { anchorCommentId: "c1" }))).toBe(false);
    expect(isQuietRun(makeRun("f", { result: { comment: "Done" } }))).toBe(false);
  });
});

describe("groupTimelineWithProcess", () => {
  it("merges a single quiet run into adjacent activities instead of splitting them", () => {
    const a1 = makeActivity("a1");
    const q1 = makeRun("r1");
    const a2 = makeActivity("a2");
    const c1 = makeComment("c1");
    const groups = groupTimelineWithProcess([a1, q1, a2, c1], new Map([[c1.id, c1]]));

    expect(groups).toHaveLength(2);
    expect(groups[0]).toMatchObject({ type: "activities", id: "a1" });
    if (groups[0]?.type === "activities") {
      expect(groups[0].events.map((e) => e.kind)).toEqual(["activity", "quiet-run", "activity"]);
    }
    expect(groups[1]?.type).toBe("comment");
  });

  it("keeps failed, active, and output-bearing runs outside process groups", () => {
    const a1 = makeActivity("a1");
    const failed = makeRun("r-fail", { status: "failed" });
    const active = makeRun("r-live", { status: "running" });
    const withOutput = makeRun("r-out", { result: { comment: "Report" } });
    const a2 = makeActivity("a2");
    const groups = groupTimelineWithProcess([a1, failed, active, withOutput, a2], new Map());

    expect(groups.map((g) => g.type)).toEqual(["activities", "run", "run", "run", "activities"]);
  });

  it("keys a quiet-run-leading process group on its first task so open state survives appends", () => {
    const g2 = groupTimelineWithProcess([makeRun("r1"), makeRun("r2")], new Map());
    const g3 = groupTimelineWithProcess([makeRun("r1"), makeRun("r2"), makeRun("r3")], new Map());
    expect(g2[0]).toMatchObject({ type: "activities", id: "run-fold:r1" });
    expect(g3[0]).toMatchObject({ type: "activities", id: "run-fold:r1" });
  });
});

describe("trailingProcessGroupId", () => {
  it("returns the trailing group id only when nothing follows it", () => {
    const c1 = makeComment("c1");
    const withTrailing = groupTimelineWithProcess([c1, makeActivity("a1")], new Map([[c1.id, c1]]));
    expect(trailingProcessGroupId(withTrailing)).toBe("a1");

    const endsWithComment = groupTimelineWithProcess([makeActivity("a1"), c1], new Map([[c1.id, c1]]));
    expect(trailingProcessGroupId(endsWithComment)).toBeNull();

    const endsWithFailedRun = groupTimelineWithProcess(
      [makeActivity("a1"), makeRun("r-fail", { status: "failed" })],
      new Map(),
    );
    expect(trailingProcessGroupId(endsWithFailedRun)).toBeNull();
  });
});

describe("resolveProcessGroupDisplay", () => {
  const base = { manuallyExpanded: false, manuallyCollapsed: false, showOlder: false };

  it("never folds 1 or 2 ordinary activities and hides the header", () => {
    for (const count of [1, 2]) {
      const events = Array.from({ length: count }, (_, i) => actEvent(`a${i}`));
      for (const isTrailing of [false, true]) {
        const display = resolveProcessGroupDisplay({ ...base, events, isTrailing });
        expect(display).toEqual({
          collapsible: false,
          expanded: true,
          showHeader: false,
          hiddenOlderCount: 0,
          visibleEvents: events,
        });
      }
    }
  });

  it("folds non-trailing blocks with >= PROCESS_GROUP_FOLD_MIN events by default", () => {
    const events = Array.from({ length: PROCESS_GROUP_FOLD_MIN }, (_, i) => actEvent(`a${i}`));
    const collapsed = resolveProcessGroupDisplay({ ...base, events, isTrailing: false });
    expect(collapsed).toEqual({
      collapsible: true,
      expanded: false,
      showHeader: true,
      hiddenOlderCount: 0,
      visibleEvents: [],
    });

    const expanded = resolveProcessGroupDisplay({
      ...base,
      events,
      isTrailing: false,
      manuallyExpanded: true,
    });
    expect(expanded.expanded).toBe(true);
    expect(expanded.showHeader).toBe(true);
    expect(expanded.visibleEvents).toHaveLength(PROCESS_GROUP_FOLD_MIN);
  });

  it("shows a short trailing block (3–4 events) directly with no redundant header", () => {
    const events = Array.from({ length: TRAILING_PROCESS_VISIBLE_LIMIT }, (_, i) => actEvent(`a${i}`));
    const display = resolveProcessGroupDisplay({ ...base, events, isTrailing: true });
    expect(display).toEqual({
      collapsible: false,
      expanded: true,
      showHeader: false,
      hiddenOlderCount: 0,
      visibleEvents: events,
    });
  });

  it("truncates long trailing blocks to the 4 most recent events until Show more is clicked", () => {
    const events = Array.from({ length: 7 }, (_, i) => actEvent(`a${i}`));
    const truncated = resolveProcessGroupDisplay({ ...base, events, isTrailing: true });
    expect(truncated.expanded).toBe(true);
    expect(truncated.showHeader).toBe(false);
    expect(truncated.hiddenOlderCount).toBe(3);
    expect(truncated.visibleEvents.map((e) => (e.kind === "activity" ? e.entry.id : ""))).toEqual([
      "a3",
      "a4",
      "a5",
      "a6",
    ]);

    const revealed = resolveProcessGroupDisplay({ ...base, events, isTrailing: true, showOlder: true });
    expect(revealed.expanded).toBe(true);
    expect(revealed.showHeader).toBe(true);
    expect(revealed.hiddenOlderCount).toBe(0);
    expect(revealed.visibleEvents).toHaveLength(7);

    const foldedBack = resolveProcessGroupDisplay({
      ...base,
      events,
      isTrailing: true,
      showOlder: true,
      manuallyCollapsed: true,
    });
    expect(foldedBack.expanded).toBe(false);
    expect(foldedBack.showHeader).toBe(true);
    expect(foldedBack.visibleEvents).toHaveLength(0);
  });

  it("folds 2+ consecutive quiet-only runs even at the tail of the timeline", () => {
    const events = [quietEvent("r1"), quietEvent("r2")];
    const display = resolveProcessGroupDisplay({ ...base, events, isTrailing: true });
    expect(display).toEqual({
      collapsible: true,
      expanded: false,
      showHeader: true,
      hiddenOlderCount: 0,
      visibleEvents: [],
    });
  });

  it("renders a single quiet run directly without folding", () => {
    const events = [quietEvent("r1")];
    const display = resolveProcessGroupDisplay({ ...base, events, isTrailing: true });
    expect(display.collapsible).toBe(false);
    expect(display.expanded).toBe(true);
    expect(display.visibleEvents).toHaveLength(1);
  });

  it("keeps a preserved ex-trailing 3-4 event block expanded while allowing manual collapse and re-expand", () => {
    const events = Array.from({ length: 3 }, (_, i) => actEvent(`a${i}`));
    const preserved = resolveProcessGroupDisplay({
      ...base,
      events,
      isTrailing: false,
      preserveExpanded: true,
    });
    expect(preserved).toEqual({
      collapsible: true,
      expanded: true,
      showHeader: true,
      hiddenOlderCount: 0,
      visibleEvents: events,
    });

    const collapsed = resolveProcessGroupDisplay({
      ...base,
      events,
      isTrailing: false,
      preserveExpanded: true,
      manuallyCollapsed: true,
    });
    expect(collapsed).toEqual({
      collapsible: true,
      expanded: false,
      showHeader: true,
      hiddenOlderCount: 0,
      visibleEvents: [],
    });

    const reopened = resolveProcessGroupDisplay({
      ...base,
      events,
      isTrailing: false,
      preserveExpanded: true,
      manuallyExpanded: true,
    });
    expect(reopened).toEqual({
      collapsible: true,
      expanded: true,
      showHeader: true,
      hiddenOlderCount: 0,
      visibleEvents: events,
    });
  });

  it("preserves the 4-row trailing window for a preserved 5+ event block until Show more is clicked", () => {
    const events = Array.from({ length: 7 }, (_, i) => actEvent(`a${i}`));
    const preserved = resolveProcessGroupDisplay({
      ...base,
      events,
      isTrailing: false,
      preserveExpanded: true,
    });
    expect(preserved.expanded).toBe(true);
    expect(preserved.showHeader).toBe(false);
    expect(preserved.hiddenOlderCount).toBe(3);
    expect(preserved.visibleEvents.map((e) => (e.kind === "activity" ? e.entry.id : ""))).toEqual([
      "a3",
      "a4",
      "a5",
      "a6",
    ]);

    const expandedAll = resolveProcessGroupDisplay({
      ...base,
      events,
      isTrailing: false,
      preserveExpanded: true,
      showOlder: true,
    });
    expect(expandedAll.expanded).toBe(true);
    expect(expandedAll.showHeader).toBe(true);
    expect(expandedAll.hiddenOlderCount).toBe(0);
    expect(expandedAll.visibleEvents).toHaveLength(7);

    const folded = resolveProcessGroupDisplay({
      ...base,
      events,
      isTrailing: false,
      preserveExpanded: true,
      showOlder: true,
      manuallyCollapsed: true,
    });
    expect(folded.expanded).toBe(false);
    expect(folded.showHeader).toBe(true);
    expect(folded.visibleEvents).toHaveLength(0);
  });

  it("keeps 2+ quiet-only runs folded even when preserveExpanded is set", () => {
    const events = [quietEvent("r1"), quietEvent("r2")];
    const display = resolveProcessGroupDisplay({
      ...base,
      events,
      isTrailing: false,
      preserveExpanded: true,
    });
    expect(display.expanded).toBe(false);
    expect(display.showHeader).toBe(true);
  });
});

describe("summarizeProcessGroup", () => {
  it("prioritizes latest status change over handoff and assignee, collects unique actors and quiet runs", () => {
    const summary = summarizeProcessGroup([
      actEvent("a1", {
        actor_type: "agent",
        actor_id: "xeon",
        action: "assignee_changed",
        details: { to_type: "agent", to_id: "lambda" },
        created_at: "2026-12-02T01:00:00Z",
      }),
      actEvent("a2", {
        actor_type: "agent",
        actor_id: "xeon",
        action: "status_changed",
        details: { from: "todo", to: "in_progress" },
        created_at: "2026-12-02T01:05:00Z",
      }),
      quietEvent("r1", { agent_id: "babysitter", completed_at: "2026-12-02T01:30:00Z" }),
      actEvent("a3", {
        actor_type: "system",
        actor_id: "sys",
        action: "wakeup_triggered",
        details: {},
        created_at: "2026-12-02T01:45:00Z",
      }),
      actEvent("a4", {
        actor_type: "agent",
        actor_id: "lambda",
        action: "status_changed",
        details: { from: "in_progress", to: "in_review" },
        created_at: "2026-12-02T02:00:00Z",
      }),
    ]);

    expect(summary.actors.map((a) => `${a.type}:${a.id}`)).toEqual([
      "agent:xeon",
      "agent:babysitter",
      "agent:lambda",
    ]);
    expect(summary.highlight).toEqual({ kind: "status", status: "in_review" });
    expect(summary.quietRuns).toHaveLength(1);
    expect(summary.allQuietRuns).toBe(false);
    expect(summary.firstAt).toBe("2026-12-02T01:00:00Z");
    expect(summary.lastAt).toBe("2026-12-02T02:00:00Z");
    expect(summary.count).toBe(5);
  });

  it("falls back to squad handoff, then assignee, then null", () => {
    const handoff = summarizeProcessGroup([
      actEvent("a1", {
        action: "assignee_changed",
        details: { to_type: "agent", to_id: "lambda" },
      }),
      actEvent("a2", {
        action: "squad_handoff",
        details: { kind: "member", to_type: "agent", to_id: "emacs" },
      }),
    ]);
    expect(handoff.highlight).toEqual({ kind: "handoff", actorType: "agent", actorId: "emacs" });

    const assignee = summarizeProcessGroup([
      actEvent("a1", {
        action: "assignee_changed",
        details: { to_type: "agent", to_id: "lambda" },
      }),
    ]);
    expect(assignee.highlight).toEqual({ kind: "assignee", actorType: "agent", actorId: "lambda" });

    const plain = summarizeProcessGroup([
      actEvent("a1", { action: "description_updated", details: {} }),
    ]);
    expect(plain.highlight).toBeNull();
  });

  it("detects quiet-only groups", () => {
    const summary = summarizeProcessGroup([quietEvent("r1"), quietEvent("r2")]);
    expect(summary.allQuietRuns).toBe(true);
    expect(summary.quietRuns).toHaveLength(2);
  });
});

describe("buildActivityOnlyStream", () => {
  it("flattens events while keeping a single quiet run inline and aggregating 2+ consecutive quiet runs", () => {
    const rows = buildActivityOnlyStream([
      actEvent("a1"),
      quietEvent("r1"),
      actEvent("a2"),
      quietEvent("r2"),
      quietEvent("r3"),
      quietEvent("r4"),
      actEvent("a3"),
    ]);

    expect(rows.map((r) => ({ kind: r.kind, id: r.id }))).toEqual([
      { kind: "event", id: "a1" },
      { kind: "event", id: "run-fold:r1" },
      { kind: "event", id: "a2" },
      { kind: "quiet-stretch", id: "run-fold:r2" },
      { kind: "event", id: "a3" },
    ]);
    const stretch = rows[3];
    expect(stretch?.kind).toBe("quiet-stretch");
    if (stretch?.kind === "quiet-stretch") {
      expect(stretch.runs.map((r) => r.task.id)).toEqual(["r2", "r3", "r4"]);
    }
  });

  it("handles a trailing consecutive quiet-run stretch cleanly", () => {
    const rows = buildActivityOnlyStream([actEvent("a1"), quietEvent("r1"), quietEvent("r2")]);
    expect(rows.map((r) => ({ kind: r.kind, id: r.id }))).toEqual([
      { kind: "event", id: "a1" },
      { kind: "quiet-stretch", id: "run-fold:r1" },
    ]);
  });

  it("interleaves projected comments chronologically and splits quiet-run stretches around comments", () => {
    const c1 = makeComment("c1", { created_at: "2026-01-17T00:05:00Z" });
    const c2 = makeComment("c2", { parent_id: "c1", created_at: "2026-01-17T00:15:00Z" });
    const rows = buildActivityOnlyStream(
      [
        actEvent("a1", { created_at: "2026-01-17T00:00:00Z" }),
        quietEvent("r1", { completed_at: "2026-01-17T00:10:00Z", created_at: "2026-01-17T00:10:00Z" }),
        quietEvent("r2", { completed_at: "2026-01-17T00:20:00Z", created_at: "2026-01-17T00:20:00Z" }),
        quietEvent("r3", { completed_at: "2026-01-17T00:25:00Z", created_at: "2026-01-17T00:25:00Z" }),
      ],
      [c2, c1],
    );

    expect(rows.map((r) => ({ kind: r.kind, id: r.id }))).toEqual([
      { kind: "event", id: "a1" },
      { kind: "comment", id: "c1" },
      { kind: "event", id: "run-fold:r1" },
      { kind: "comment", id: "c2" },
      { kind: "quiet-stretch", id: "run-fold:r2" },
    ]);
  });
});

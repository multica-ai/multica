// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { TimelineEntry } from "../types";
import {
  extractAgentMentions,
  extractCommentMentions,
  hasHumanMention,
  indexSquadHandoffs,
  partitionThreadHandoffRows,
  partitionTopLevelHandoffs,
  resolveHandoffDisplayUnits,
  type HandoffTaskRef,
} from "./agent-handoff-fold";

const MEMBER_ID = "11111111-1111-4111-8111-111111111111";
const LEADER_ID = "22222222-2222-4222-8222-222222222222";
const BUILDER_ID = "33333333-3333-4333-8333-333333333333";
const REVIEWER_ID = "44444444-4444-4444-8444-444444444444";
const ANALYST_ID = "55555555-5555-4555-8555-555555555555";

function comment(overrides: Partial<TimelineEntry> & { id: string }): TimelineEntry {
  return {
    type: "comment",
    actor_type: "agent",
    actor_id: BUILDER_ID,
    created_at: "2026-12-18T10:00:00Z",
    content: "hello",
    ...overrides,
  };
}

function handoffActivity(
  id: string,
  commentId: string,
  kind: "dispatch" | "member" | "leader" | "human",
  toId: string,
  round?: number,
): TimelineEntry {
  return {
    type: "activity",
    id,
    actor_type: "agent",
    actor_id: LEADER_ID,
    action: "squad_handoff",
    created_at: "2026-12-18T10:00:01Z",
    details: {
      comment_id: commentId,
      kind,
      to_type: kind === "human" ? "member" : "agent",
      to_id: toId,
      ...(round ? { round: String(round) } : {}),
    },
  };
}

describe("extractCommentMentions & hasHumanMention", () => {
  it("parses canonical member, all, agent, and squad mentions while ignoring code spans and fenced blocks", () => {
    const md = [
      `Please check [@Alice](mention://member/${MEMBER_ID}) and [@Reviewer](mention://agent/${REVIEWER_ID}).`,
      "",
      `Inline code \`[@Nobody](mention://member/${MEMBER_ID})\` and \`[@all](mention://all/all)\` are ignored.`,
      "",
      "```md",
      `[@FakeHuman](mention://member/99999999-9999-4999-8999-999999999999)`,
      "```",
    ].join("\n");

    const mentions = extractCommentMentions(md);
    expect(mentions).toEqual([
      { type: "member", id: MEMBER_ID },
      { type: "agent", id: REVIEWER_ID },
    ]);
    expect(hasHumanMention(md)).toBe(true);
    expect(extractAgentMentions(md)).toEqual([{ type: "agent", id: REVIEWER_ID }]);
  });

  it("recognizes inline-code formatted mention labels matching Go util.ParseMentions", () => {
    const md = `Ready for [@\`Alice\`](mention://member/${MEMBER_ID}) to review.`;
    expect(extractCommentMentions(md)).toEqual([{ type: "member", id: MEMBER_ID }]);
    expect(hasHumanMention(md)).toBe(true);
  });

  it("ignores mentions that appear only inside inline code or fenced blocks", () => {
    const md = [
      "Syntax example: `[@Alice](mention://member/" + MEMBER_ID + ")`",
      "```",
      `[@All](mention://all/all)`,
      "```",
    ].join("\n");
    expect(extractCommentMentions(md)).toEqual([]);
    expect(hasHumanMention(md)).toBe(false);
  });

  it("treats @all as a human mention", () => {
    expect(hasHumanMention("Heads up [@All](mention://all/all)")).toBe(true);
  });
});

describe("indexSquadHandoffs", () => {
  it("keeps kind=human precedence over companion agent handoff records", () => {
    const handoffs = indexSquadHandoffs([
      handoffActivity("a1", "c1", "member", REVIEWER_ID, 2),
      handoffActivity("a2", "c1", "human", MEMBER_ID),
      handoffActivity("a3", "c1", "leader", LEADER_ID, 3),
    ]);
    expect(handoffs.get("c1")?.kind).toBe("human");
  });
});

describe("partitionThreadHandoffRows", () => {
  it("folds consecutive middle agent-to-agent handoffs with real routing proof while keeping settled tail visible", () => {
    const c1 = comment({
      id: "c1",
      actor_id: BUILDER_ID,
      content: `PR ready [@Reviewer](mention://agent/${REVIEWER_ID})`,
      created_at: "2026-12-18T10:01:00Z",
    });
    const c2 = comment({
      id: "c2",
      actor_id: REVIEWER_ID,
      content: `Request Changes [@Builder](mention://agent/${BUILDER_ID})`,
      created_at: "2026-12-18T10:05:00Z",
    });
    const c3 = comment({
      id: "c3",
      actor_id: BUILDER_ID,
      content: `Fixed [@Reviewer](mention://agent/${REVIEWER_ID})`,
      created_at: "2026-12-18T10:09:00Z",
    });
    const c4 = comment({
      id: "c4",
      actor_id: REVIEWER_ID,
      content: `Approved! [@Alice](mention://member/${MEMBER_ID})`,
      created_at: "2026-12-18T10:12:00Z",
    });

    const handoffs = indexSquadHandoffs([
      handoffActivity("a1", "c1", "member", REVIEWER_ID, 1),
      handoffActivity("a2", "c2", "member", BUILDER_ID, 2),
      handoffActivity("a3", "c3", "member", REVIEWER_ID, 3),
    ]);

    const units = partitionThreadHandoffRows([c1, c2, c3, c4], (e) => ({ entry: e }), {
      enabled: true,
      handoffsByComment: handoffs,
    });

    expect(units).toHaveLength(2);
    expect(units[0]?.kind).toBe("handoff-fold");
    if (units[0]?.kind === "handoff-fold") {
      expect(units[0].commentIds).toEqual(["c1", "c2", "c3"]);
      expect(units[0].summary.count).toBe(3);
      expect(units[0].summary.maxRound).toBe(3);
      expect(units[0].summary.actors.map((a) => a.id)).toEqual([BUILDER_ID, REVIEWER_ID]);
    }
    expect(units[1]).toEqual({ kind: "row", row: c4 });
  });

  it("does NOT fold when two agents independently answer the same human request", () => {
    const cA = comment({
      id: "cA",
      actor_id: BUILDER_ID,
      source_task_id: "tA",
      content: "Builder independent report.",
      created_at: "2026-12-18T10:01:00Z",
    });
    const cB = comment({
      id: "cB",
      actor_id: REVIEWER_ID,
      source_task_id: "tB",
      content: "Reviewer independent report.",
      created_at: "2026-12-18T10:02:00Z",
    });
    const tasks: HandoffTaskRef[] = [
      { id: "tA", agent_id: BUILDER_ID, status: "completed", created_at: "2026-12-18T10:00:00Z", trigger_comment_id: "human-root" },
      { id: "tB", agent_id: REVIEWER_ID, status: "completed", created_at: "2026-12-18T10:00:01Z", trigger_comment_id: "human-root" },
    ];

    const units = partitionThreadHandoffRows([cA, cB], (e) => ({ entry: e }), {
      enabled: true,
      tasks,
    });
    expect(units.every((u) => u.kind === "row")).toBe(true);
  });

  it("keeps final report visible when a triggered leader task completes silently with no comment", () => {
    const cReport = comment({
      id: "cReport",
      actor_id: BUILDER_ID,
      source_task_id: "t1",
      content: "Completed all checks.",
      created_at: "2026-12-18T10:01:00Z",
    });
    const cHuman = comment({
      id: "cHuman",
      actor_type: "member",
      actor_id: MEMBER_ID,
      content: "Thanks!",
      created_at: "2026-12-18T10:05:00Z",
    });
    const tasks: HandoffTaskRef[] = [
      { id: "tLeader", agent_id: LEADER_ID, status: "completed", created_at: "2026-12-18T10:01:02Z", trigger_comment_id: "cReport" },
    ];
    const handoffs = indexSquadHandoffs([
      handoffActivity("a1", "cReport", "leader", LEADER_ID),
    ]);

    const units = partitionThreadHandoffRows([cReport, cHuman], (e) => ({ entry: e }), {
      enabled: true,
      handoffsByComment: handoffs,
      tasks,
    });
    expect(units.every((u) => u.kind === "row")).toBe(true);
  });

  it("respects server-authoritative handoff_foldable=false even when agent mentions appear", () => {
    const c1 = comment({
      id: "c1",
      actor_id: BUILDER_ID,
      handoff_foldable: false,
      content: `FYI [@Reviewer](mention://agent/${REVIEWER_ID})`,
      created_at: "2026-12-18T10:01:00Z",
    });
    const c2 = comment({
      id: "c2",
      actor_id: REVIEWER_ID,
      handoff_foldable: false,
      content: "Noted.",
      created_at: "2026-12-18T10:02:00Z",
    });
    const units = partitionThreadHandoffRows([c1, c2], (e) => ({ entry: e }), { enabled: true });
    expect(units.every((u) => u.kind === "row")).toBe(true);
  });

  it("never folds inline-code @human mention or squad_handoff kind=human even when followed by another agent", () => {
    const c1 = comment({
      id: "c1",
      actor_id: BUILDER_ID,
      content: `Need input from [@\`Alice\`](mention://member/${MEMBER_ID})`,
      created_at: "2026-12-18T10:01:00Z",
    });
    const c2 = comment({
      id: "c2",
      actor_id: REVIEWER_ID,
      content: "Added extra benchmark.",
      created_at: "2026-12-18T10:02:00Z",
    });
    const handoffs = indexSquadHandoffs([
      handoffActivity("a1", "c1", "human", MEMBER_ID),
    ]);
    const units = partitionThreadHandoffRows([c1, c2], (e) => ({ entry: e }), {
      enabled: true,
      handoffsByComment: handoffs,
    });
    expect(units.every((u) => u.kind === "row")).toBe(true);
  });

  it("keeps mid-turn dual mention (@human + @agent) expanded as a boundary anchor splitting surrounding handoffs", () => {
    const c1 = comment({
      id: "c1",
      actor_id: LEADER_ID,
      content: `[@Builder](mention://agent/${BUILDER_ID}) start`,
      created_at: "2026-12-18T10:01:00Z",
    });
    const c2 = comment({
      id: "c2",
      actor_id: BUILDER_ID,
      content: `Decision needed [@Alice](mention://member/${MEMBER_ID}), meanwhile [@Reviewer](mention://agent/${REVIEWER_ID}) check perf`,
      created_at: "2026-12-18T10:04:00Z",
    });
    const c3 = comment({
      id: "c3",
      actor_id: REVIEWER_ID,
      content: `Perf checked [@Builder](mention://agent/${BUILDER_ID})`,
      created_at: "2026-12-18T10:07:00Z",
    });
    const c4 = comment({
      id: "c4",
      actor_id: BUILDER_ID,
      content: `All done [@Alice](mention://member/${MEMBER_ID})`,
      created_at: "2026-12-18T10:10:00Z",
    });

    const units = partitionThreadHandoffRows([c1, c2, c3, c4], (e) => ({ entry: e }), {
      enabled: true,
    });

    expect(units.map((u) => u.kind)).toEqual(["handoff-fold", "row", "handoff-fold", "row"]);
    expect(units[1]).toEqual({ kind: "row", row: c2 });
    expect(units[3]).toEqual({ kind: "row", row: c4 });
  });

  it("keeps pinned, question, system notice, and active/failed runs visible", () => {
    const c1 = comment({ id: "c1", actor_id: LEADER_ID, content: `[@Builder](mention://agent/${BUILDER_ID})` });
    const cPinned = comment({ id: "c2", actor_id: BUILDER_ID, pinned_at: "2026-12-18T10:02:00Z" });
    const cQuestion = comment({
      id: "c3",
      actor_id: REVIEWER_ID,
      question: { questions: [{ id: "q1", type: "single", title: "Pick one", options: [], allow_other: false }] },
    });
    const cSystem = comment({ id: "c4", actor_id: BUILDER_ID, comment_type: "system", content: "Run failed" });
    const c5 = comment({ id: "c5", actor_id: BUILDER_ID, content: `[@Analyst](mention://agent/${ANALYST_ID})` });
    const activeRunRow = {
      entry: undefined,
      task: { id: "t-run", agent_id: ANALYST_ID, status: "running" as const, created_at: "2026-12-18T10:06:00Z" },
    };

    const rows = [
      { entry: c1 },
      { entry: cPinned },
      { entry: cQuestion },
      { entry: cSystem },
      { entry: c5 },
      activeRunRow,
    ];

    const units = partitionThreadHandoffRows(rows, (r) => r, { enabled: true });
    expect(units.map((u) => u.kind)).toEqual([
      "handoff-fold", // c1
      "row", // pinned
      "row", // question
      "row", // system
      "handoff-fold", // c5 (followed by active run of ANALYST_ID)
      "row", // active run stays visible
    ]);
  });

  it("never folds solo-agent consecutive updates", () => {
    const c1 = comment({ id: "c1", actor_id: BUILDER_ID, content: "Step 1 done" });
    const c2 = comment({ id: "c2", actor_id: BUILDER_ID, content: "Step 2 done" });
    const c3 = comment({ id: "c3", actor_id: BUILDER_ID, content: "Step 3 done" });
    const units = partitionThreadHandoffRows([c1, c2, c3], (e) => ({ entry: e }), { enabled: true });
    expect(units.every((u) => u.kind === "row")).toBe(true);
  });

  it("never folds a failed steer in client-fallback mode even with @agent mention and later agent replies", () => {
    const cSteer = comment({
      id: "cSteer",
      actor_id: BUILDER_ID,
      content: `Hey [@Reviewer](mention://agent/${REVIEWER_ID}) check this too`,
      created_at: "2026-12-18T10:01:00Z",
      supplements: [{ task_id: "tB", status: "failed" }],
    });
    const cB = comment({
      id: "cB",
      actor_id: REVIEWER_ID,
      source_task_id: "tB",
      content: "Original review answer",
      created_at: "2026-12-18T10:02:00Z",
    });
    const tasks: HandoffTaskRef[] = [
      { id: "tB", agent_id: REVIEWER_ID, status: "completed", created_at: "2026-12-18T10:00:00Z", trigger_comment_id: "human-root" },
    ];
    const units = partitionThreadHandoffRows([cSteer, cB], (e) => ({ entry: e }), {
      enabled: true,
      tasks,
    });
    expect(units.every((u) => u.kind === "row")).toBe(true);
  });

  it("never folds a steer delivered after target's only reply when target stayed silent afterwards", () => {
    const cB = comment({
      id: "cB",
      actor_id: REVIEWER_ID,
      source_task_id: "tB",
      content: "Early review comment",
      created_at: "2026-12-18T10:01:00Z",
    });
    const cSteer = comment({
      id: "cSteer",
      actor_id: BUILDER_ID,
      content: `Follow up [@Reviewer](mention://agent/${REVIEWER_ID})`,
      created_at: "2026-12-18T10:02:00Z",
      supplements: [{ task_id: "tB", status: "delivered", delivered_at: "2026-12-18T10:02:05Z" }],
    });
    const cParallel = comment({
      id: "cParallel",
      actor_id: ANALYST_ID,
      source_task_id: "tC",
      content: "Parallel analyst note",
      created_at: "2026-12-18T10:03:00Z",
    });
    const tasks: HandoffTaskRef[] = [
      { id: "tB", agent_id: REVIEWER_ID, status: "completed", created_at: "2026-12-18T10:00:00Z", trigger_comment_id: "human-root" },
      { id: "tC", agent_id: ANALYST_ID, status: "completed", created_at: "2026-12-18T10:00:00Z", trigger_comment_id: "human-root" },
    ];
    const units = partitionThreadHandoffRows([cB, cSteer, cParallel], (e) => ({ entry: e }), {
      enabled: true,
      tasks,
    });
    expect(units.every((u) => u.kind === "row")).toBe(true);
  });

  it("folds both coalesced ad-hoc dispatches in delivered_comment_ids once target replies", () => {
    const c1 = comment({
      id: "c1",
      actor_id: BUILDER_ID,
      content: "Coalesced part 1",
      created_at: "2026-12-18T10:01:00Z",
    });
    const c2 = comment({
      id: "c2",
      actor_id: BUILDER_ID,
      content: "Coalesced part 2",
      created_at: "2026-12-18T10:01:30Z",
    });
    const cReply = comment({
      id: "cReply",
      actor_id: REVIEWER_ID,
      source_task_id: "tB",
      content: "Handled both",
      created_at: "2026-12-18T10:03:00Z",
    });
    const tasks: HandoffTaskRef[] = [
      {
        id: "tB",
        agent_id: REVIEWER_ID,
        status: "completed",
        created_at: "2026-12-18T10:01:31Z",
        trigger_comment_id: "c2",
        delivered_comment_ids: ["c1", "c2"],
      },
    ];
    const units = partitionThreadHandoffRows([c1, c2, cReply], (e) => ({ entry: e }), {
      enabled: true,
      tasks,
    });
    expect(units.map((u) => u.kind)).toEqual(["handoff-fold", "row"]);
    if (units[0]?.kind === "handoff-fold") {
      expect(units[0].commentIds).toEqual(["c1", "c2"]);
    }
  });

  it("direct-mode client fallback: never folds member report excluded from claimed leader run (running or cancelled), and folds once follow-up task is enqueued", () => {
    const cMember = comment({
      id: "c-member",
      actor_id: BUILDER_ID,
      source_task_id: "t-member",
      content: "Work done, handing back",
      created_at: "2026-01-01T00:01:00Z",
    });
    const cLeader1 = comment({
      id: "c-leader-1",
      actor_id: LEADER_ID,
      source_task_id: "t-leader-1",
      content: "Answering original request",
      created_at: "2026-01-01T00:02:00Z",
    });
    const handoffsByComment = indexSquadHandoffs([
      {
        type: "activity",
        id: "act-direct-leader",
        actor_type: "agent",
        actor_id: BUILDER_ID,
        action: "squad_handoff",
        details: {
          comment_id: "c-member",
          kind: "leader",
          to_type: "agent",
          to_id: LEADER_ID,
        },
        created_at: "2026-01-01T00:01:01Z",
      },
    ]);

    // 1. Claimed leader run excludes c-member (only in coalesced_comment_ids).
    const runningTasks: HandoffTaskRef[] = [
      { id: "t-member", agent_id: BUILDER_ID, status: "completed", created_at: "2026-01-01T00:00:10Z", trigger_comment_id: "c-root" },
      {
        id: "t-leader-1",
        agent_id: LEADER_ID,
        status: "running",
        created_at: "2026-01-01T00:00:05Z",
        trigger_comment_id: "c-root",
        delivered_comment_ids: ["c-root"],
        coalesced_comment_ids: ["c-root", "c-member"],
      },
    ];
    const whileRunning = partitionThreadHandoffRows([cMember, cLeader1], (e) => ({ entry: e }), {
      enabled: true,
      handoffsByComment,
      tasks: runningTasks,
    });
    expect(whileRunning.map((u) => u.kind)).toEqual(["row", "row"]);

    // 2. Leader run is cancelled and its planned coalesced_comment_ids are cleared.
    const cancelledTasks: HandoffTaskRef[] = [
      runningTasks[0]!,
      {
        id: "t-leader-1",
        agent_id: LEADER_ID,
        status: "cancelled",
        created_at: "2026-01-01T00:00:05Z",
        trigger_comment_id: "c-root",
        delivered_comment_ids: ["c-root"],
        coalesced_comment_ids: [],
      },
    ];
    const afterCancel = partitionThreadHandoffRows([cMember, cLeader1], (e) => ({ entry: e }), {
      enabled: true,
      handoffsByComment,
      tasks: cancelledTasks,
    });
    expect(afterCancel.map((u) => u.kind)).toEqual(["row", "row"]);

    // 3. Control: real follow-up task t-leader-2 is queued for c-member -> folds.
    const queuedFollowUpTasks: HandoffTaskRef[] = [
      runningTasks[0]!,
      { ...runningTasks[1]!, status: "completed" },
      {
        id: "t-leader-2",
        agent_id: LEADER_ID,
        status: "queued",
        created_at: "2026-01-01T00:02:10Z",
        trigger_comment_id: "c-member",
        coalesced_comment_ids: ["c-member"],
      },
    ];
    const withFollowUp = partitionThreadHandoffRows([cMember, cLeader1], (e) => ({ entry: e }), {
      enabled: true,
      handoffsByComment,
      tasks: queuedFollowUpTasks,
    });
    expect(withFollowUp.map((u) => u.kind)).toEqual(["handoff-fold", "row"]);
  });
});

describe("resolveHandoffDisplayUnits", () => {
  it("preserves per-comment expansion when a middle comment is unpinned or a new handoff arrives", () => {
    const c1 = comment({ id: "c1", actor_id: BUILDER_ID, handoff_foldable: true });
    const c2 = comment({ id: "c2", actor_id: REVIEWER_ID, handoff_foldable: true });
    const c3 = comment({ id: "c3", actor_id: BUILDER_ID, handoff_foldable: true });
    const tail = comment({ id: "tail", actor_id: REVIEWER_ID, handoff_foldable: false });

    const units = partitionThreadHandoffRows([c1, c2, c3, tail], (e) => ({ entry: e }), { enabled: true });
    // User had expanded c1 and c3 while c2 was pinned, then unpinned c2.
    const resolved = resolveHandoffDisplayUnits(units, new Set(["c1", "c3"]));

    expect(resolved.map((u) => u.kind)).toEqual([
      "handoff-expanded",
      "handoff-folded",
      "handoff-expanded",
      "row",
    ]);
    if (resolved[1]?.kind === "handoff-folded") {
      expect(resolved[1].commentIds).toEqual(["c2"]);
      expect(resolved[1].summary.count).toBe(1);
    }
  });
});

describe("partitionTopLevelHandoffs", () => {
  it("keeps first discussion visible, never folds top-level discussions with protected runs, and folds middle standalone handoffs", () => {
    const firstHuman = comment({ id: "t1", actor_type: "member", actor_id: MEMBER_ID, content: "Please fix" });
    const topWithActiveRun = comment({
      id: "t2",
      actor_id: LEADER_ID,
      handoff_foldable: true,
      content: `[@Builder](mention://agent/${BUILDER_ID}) start`,
    });
    const standaloneHandoff = comment({
      id: "t3",
      actor_id: BUILDER_ID,
      handoff_foldable: true,
      content: `PR ready [@Reviewer](mention://agent/${REVIEWER_ID})`,
    });
    const tailReport = comment({
      id: "t4",
      actor_id: REVIEWER_ID,
      handoff_foldable: false,
      content: `Approved [@Alice](mention://member/${MEMBER_ID})`,
    });

    const items = [
      { id: "t1", entry: firstHuman, hasProtectedRuns: false },
      { id: "t2", entry: topWithActiveRun, hasProtectedRuns: true },
      { id: "t3", entry: standaloneHandoff, hasProtectedRuns: false },
      { id: "t4", entry: tailReport, hasProtectedRuns: false },
    ];

    const units = partitionTopLevelHandoffs(
      items,
      (it) => ({
        isDiscussion: true,
        entry: it.entry,
        liveReplyCount: 0,
        hasProtectedRuns: it.hasProtectedRuns,
      }),
      { enabled: true },
    );

    expect(units.map((u) => u.kind)).toEqual(["row", "row", "handoff-fold", "row"]);
    if (units[2]?.kind === "handoff-fold") {
      expect(units[2].commentIds).toEqual(["t3"]);
    }
  });

  it("keeps two independent top-level agent reports without source_task_id unfolded", () => {
    const r1 = comment({ id: "r1", actor_id: BUILDER_ID, content: "Daily build report" });
    const r2 = comment({ id: "r2", actor_id: REVIEWER_ID, content: "Daily security report" });
    const units = partitionTopLevelHandoffs(
      [r1, r2],
      (entry) => ({ isDiscussion: true, entry, liveReplyCount: 0 }),
      { enabled: true },
    );
    expect(units.every((u) => u.kind === "row")).toBe(true);
  });

  it("direct-mode top-level client fallback: stays unfolded after leader cancel without follow-up, folds once follow-up task is enqueued", () => {
    const root = comment({ id: "c-root", actor_type: "member", actor_id: MEMBER_ID, content: "Start", created_at: "2026-01-01T00:00:00Z" });
    const cMember = comment({ id: "c-member", actor_id: BUILDER_ID, source_task_id: "t-member", content: "Report", created_at: "2026-01-01T00:01:00Z" });
    const cLeader1 = comment({ id: "c-leader-1", actor_id: LEADER_ID, source_task_id: "t-leader-1", content: "Original reply", created_at: "2026-01-01T00:02:00Z" });
    const handoffsByComment = indexSquadHandoffs([
      {
        type: "activity",
        id: "act-top-leader",
        actor_type: "agent",
        actor_id: BUILDER_ID,
        action: "squad_handoff",
        details: { comment_id: "c-member", kind: "leader", to_type: "agent", to_id: LEADER_ID },
        created_at: "2026-01-01T00:01:01Z",
      },
    ]);

    const cancelledUnits = partitionTopLevelHandoffs(
      [root, cMember, cLeader1],
      (entry) => ({ isDiscussion: true, entry, liveReplyCount: 0 }),
      {
        enabled: true,
        handoffsByComment,
        tasks: [
          { id: "t-member", agent_id: BUILDER_ID, status: "completed", created_at: "2026-01-01T00:00:10Z", trigger_comment_id: "c-root" },
          { id: "t-leader-1", agent_id: LEADER_ID, status: "cancelled", created_at: "2026-01-01T00:00:05Z", trigger_comment_id: "c-root", delivered_comment_ids: ["c-root"], coalesced_comment_ids: [] },
        ],
      },
    );
    expect(cancelledUnits.map((u) => u.kind)).toEqual(["row", "row", "row"]);

    const enqueuedUnits = partitionTopLevelHandoffs(
      [root, cMember, cLeader1],
      (entry) => ({ isDiscussion: true, entry, liveReplyCount: 0 }),
      {
        enabled: true,
        handoffsByComment,
        tasks: [
          { id: "t-member", agent_id: BUILDER_ID, status: "completed", created_at: "2026-01-01T00:00:10Z", trigger_comment_id: "c-root" },
          { id: "t-leader-1", agent_id: LEADER_ID, status: "completed", created_at: "2026-01-01T00:00:05Z", trigger_comment_id: "c-root", delivered_comment_ids: ["c-root"] },
          { id: "t-leader-2", agent_id: LEADER_ID, status: "queued", created_at: "2026-01-01T00:02:10Z", trigger_comment_id: "c-member", coalesced_comment_ids: ["c-member"] },
        ],
      },
    );
    expect(enqueuedUnits.map((u) => u.kind)).toEqual(["row", "handoff-fold", "row"]);
  });
});

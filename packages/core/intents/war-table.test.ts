// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { Intent, IntentCard, IntentWaitingItem } from "../types/intent";
import {
  barSegments,
  buildIntentTree,
  cardHasIssues,
  groupIssuesByBucket,
  sortWaiting,
  summarizeWarTable,
} from "./war-table";
import { affectsIntentBoards } from "./realtime";

function intent(id: string, parent: string | null = null, status = "on_track"): Intent {
  return {
    id,
    workspace_id: "ws",
    title: `Outcome ${id}`,
    measure: "",
    status,
    status_changed_at: "",
    owner_id: null,
    target_date: null,
    parent_intent_id: parent,
    position: 0,
    created_by_type: "member",
    created_by_id: "u",
    created_at: "",
    updated_at: "",
  };
}

function card(value: Intent | null, patch: Partial<IntentCard> = {}): IntentCard {
  return {
    intent: value,
    counts: { todo: 0, in_progress: 0, in_review: 0, blocked: 0, done_7d: 0, open: 0 },
    active_runs: [],
    last_movement: null,
    waiting: [],
    stuck: { blocked: 0, stalled_runs: 0, stale_reviews: 0 },
    tokens_7d: null,
    children: [],
    ...patch,
  };
}

function waiting(id: string, forViewer: boolean, since: string): IntentWaitingItem {
  return {
    issue_id: id,
    issue_identifier: id,
    issue_title: id,
    kind: "review",
    assignee_type: "member",
    assignee_id: "u",
    since,
    for_viewer: forViewer,
  };
}

describe("sortWaiting", () => {
  it("puts the viewer's items first, oldest first within each group", () => {
    const sorted = sortWaiting([
      waiting("a", false, "2026-11-01"),
      waiting("b", true, "2026-11-03"),
      waiting("c", true, "2026-11-02"),
      waiting("d", false, "2026-10-01"),
    ]);
    expect(sorted.map((item) => item.issue_id)).toEqual(["c", "b", "d", "a"]);
  });
});

describe("buildIntentTree", () => {
  it("nests children under their parent and keeps orphans as roots", () => {
    const tree = buildIntentTree([
      card(intent("root")),
      card(intent("child", "root")),
      card(intent("grandchild", "child")),
      card(intent("orphan", "missing")),
    ]);
    expect(tree.map((node) => node.card.intent.id)).toEqual(["root", "orphan"]);
    expect(tree[0]!.children[0]!.card.intent.id).toBe("child");
    expect(tree[0]!.children[0]!.children[0]!.card.intent.id).toBe("grandchild");
  });

  it("places every card once even through a parent cycle", () => {
    const tree = buildIntentTree([card(intent("a", "b")), card(intent("b", "a"))]);
    const ids: string[] = [];
    const walk = (nodes: typeof tree) => nodes.forEach((node) => { ids.push(node.card.intent.id); walk(node.children); });
    walk(tree);
    expect(ids.sort()).toEqual(["a", "b"]);
  });

  it("skips the unassigned card", () => {
    expect(buildIntentTree([card(null)])).toEqual([]);
  });
});

describe("barSegments", () => {
  it("orders parts and drops empty ones", () => {
    const segments = barSegments({ todo: 2, in_progress: 0, in_review: 1, blocked: 1, done_7d: 4, open: 4 });
    expect(segments.map((segment) => segment.key)).toEqual(["done_7d", "in_review", "todo", "blocked"]);
    expect(segments.reduce((sum, segment) => sum + segment.share, 0)).toBeCloseTo(1);
  });

  it("draws nothing for an intent with no issues", () => {
    expect(barSegments({ todo: 0, in_progress: 0, in_review: 0, blocked: 0, done_7d: 0, open: 0 })).toEqual([]);
  });
});

describe("summarizeWarTable and cardHasIssues", () => {
  it("counts the viewer's waiting items, stuck intents and live runs", () => {
    const run = { task_id: "t", agent_id: "a", issue_id: "i", issue_identifier: "I", issue_title: "", status: "running", started_at: null, last_progress_at: null, stalled: false };
    const summary = summarizeWarTable({
      generated_at: "",
      viewer_id: "u",
      intents: [
        card(intent("a", null, "stuck"), { waiting: [waiting("x", true, "")], active_runs: [run] }),
        card(intent("b"), { stuck: { blocked: 0, stalled_runs: 1, stale_reviews: 0 } }),
        card(intent("c")),
      ],
      unassigned: card(null, { waiting: [waiting("y", true, ""), waiting("z", false, "")] }),
    });
    expect(summary).toEqual({ waitingOnYou: 2, stuckIntents: 2, liveRuns: 1 });
  });

  it("treats a card with no open or recent issues as empty", () => {
    expect(cardHasIssues(card(null))).toBe(false);
    expect(cardHasIssues(card(null, { counts: { todo: 1, in_progress: 0, in_review: 0, blocked: 0, done_7d: 0, open: 1 } }))).toBe(true);
  });
});

describe("groupIssuesByBucket", () => {
  it("groups in display order, files unknown buckets under to do and leaves empty groups out", () => {
    const issue = (id: string, bucket: string) => ({
      id, identifier: id, title: id, status: "", status_category: "", bucket, assignee_type: null,
      assignee_id: null, priority: "none", updated_at: "", parent_issue_id: null, explicit: true,
    });
    const groups = groupIssuesByBucket([issue("a", "done"), issue("b", "blocked"), issue("c", "mystery")]);
    expect(groups.map((group) => [group.bucket, group.issues.map((i) => i.id)])).toEqual([
      ["blocked", ["b"]],
      ["todo", ["c"]],
      ["done", ["a"]],
    ]);
  });
});

describe("affectsIntentBoards", () => {
  it("refreshes on issue, comment, run and intent events, not on usage ticks", () => {
    expect(affectsIntentBoards("issue:updated")).toBe(true);
    expect(affectsIntentBoards("comment:created")).toBe(true);
    expect(affectsIntentBoards("task:running")).toBe(true);
    expect(affectsIntentBoards("intent:updated")).toBe(true);
    expect(affectsIntentBoards("issue_intent:changed")).toBe(true);
    expect(affectsIntentBoards("task:usage")).toBe(false);
    expect(affectsIntentBoards("skill:created")).toBe(false);
  });
});

// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseWithFallback } from "./schema";
import {
  EMPTY_INTENT_DETAIL,
  EMPTY_INTENT_WAR_TABLE,
  IntentDetailSchema,
  IntentWarTableSchema,
  ListIntentsResponseSchema,
  EMPTY_LIST_INTENTS_RESPONSE,
} from "./intent-schemas";

const intent = {
  id: "i-1",
  workspace_id: "ws-1",
  title: "Checkout flow converts on mobile",
  measure: "Mobile conversion within 5% of desktop",
  status: "on_track",
  status_changed_at: "2026-11-01T00:00:00Z",
  owner_id: "u-1",
  target_date: null,
  parent_intent_id: null,
  position: 1,
  created_by_type: "member",
  created_by_id: "u-1",
  created_at: "2026-11-01T00:00:00Z",
  updated_at: "2026-11-01T00:00:00Z",
};

describe("intent schemas", () => {
  it("parses a full war table", () => {
    const board = parseWithFallback(
      {
        generated_at: "2026-11-02T00:00:00Z",
        viewer_id: "u-1",
        intents: [
          {
            intent,
            counts: { todo: 2, in_progress: 1, in_review: 1, blocked: 0, done_7d: 3, open: 4 },
            active_runs: [{ task_id: "t-1", agent_id: "a-1", issue_id: "x", issue_identifier: "ACME-12", issue_title: "Fix", status: "running", started_at: null, last_progress_at: null, stalled: false }],
            last_movement: null,
            waiting: [],
            stuck: { blocked: 0, stalled_runs: 0, stale_reviews: 0 },
            tokens_7d: 1200,
            children: [],
          },
        ],
        unassigned: { intent: null, counts: { todo: 1, in_progress: 0, in_review: 0, blocked: 0, done_7d: 0, open: 1 } },
      },
      IntentWarTableSchema,
      EMPTY_INTENT_WAR_TABLE,
      { endpoint: "test" },
    );
    expect(board.intents).toHaveLength(1);
    expect(board.intents[0]!.active_runs[0]!.issue_identifier).toBe("ACME-12");
    expect(board.unassigned.counts.open).toBe(1);
    expect(board.unassigned.waiting).toEqual([]);
  });

  it("keeps unknown status values and drops malformed cards instead of failing the board", () => {
    const board = parseWithFallback(
      {
        intents: [
          { intent: { ...intent, status: "someday" } },
          { intent: { title: 42 }, counts: "nope" },
          "garbage",
        ],
      },
      IntentWarTableSchema,
      EMPTY_INTENT_WAR_TABLE,
      { endpoint: "test" },
    );
    expect(board.intents.map((card) => card.intent?.status)).toEqual(["someday", undefined]);
    // The malformed intent falls back to null; its counts to zero.
    expect(board.intents[1]!.intent).toBeNull();
    expect(board.intents[1]!.counts.open).toBe(0);
    expect(board.unassigned.intent).toBeNull();
  });

  it("falls back to the empty board for a body that is not an object", () => {
    expect(parseWithFallback("oops", IntentWarTableSchema, EMPTY_INTENT_WAR_TABLE, { endpoint: "test" })).toBe(
      EMPTY_INTENT_WAR_TABLE,
    );
  });

  it("drops list entries without an id", () => {
    const list = parseWithFallback(
      { intents: [intent, { title: "no id" }], total: 2 },
      ListIntentsResponseSchema,
      EMPTY_LIST_INTENTS_RESPONSE,
      { endpoint: "test" },
    );
    expect(list.intents.map((entry) => entry.id)).toEqual(["i-1"]);
  });

  it("defaults every detail section", () => {
    const detail = parseWithFallback({ intent }, IntentDetailSchema, EMPTY_INTENT_DETAIL, { endpoint: "test" });
    expect(detail.issues).toEqual([]);
    expect(detail.timeline).toEqual([]);
    expect(detail.decisions).toEqual([]);
    expect(detail.card.counts.todo).toBe(0);
  });
});

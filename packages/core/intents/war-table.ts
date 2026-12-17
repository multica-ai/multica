import type {
  Intent,
  IntentBucket,
  IntentCard,
  IntentCounts,
  IntentDetailIssue,
  IntentWaitingItem,
  IntentWarTable,
} from "../types/intent";

export type BarSegmentKey = "done_7d" | "in_review" | "in_progress" | "todo" | "blocked";

/**
 * Bar order: finished work first, then work moving toward it, then work not
 * started, and blocked last as the tail that needs a person. The order also
 * keeps the red and yellow fills apart, which a deuteranope can't tell from
 * each other when they touch.
 */
export const BAR_SEGMENT_ORDER: readonly BarSegmentKey[] = [
  "done_7d",
  "in_review",
  "in_progress",
  "todo",
  "blocked",
];

export interface BarSegment {
  key: BarSegmentKey;
  value: number;
  /** Share of the bar, 0..1. */
  share: number;
}

/** The bar's non-empty parts, in {@link BAR_SEGMENT_ORDER}. */
export function barSegments(counts: IntentCounts): BarSegment[] {
  const total = BAR_SEGMENT_ORDER.reduce((sum, key) => sum + Math.max(0, counts[key] ?? 0), 0);
  if (total === 0) return [];
  return BAR_SEGMENT_ORDER.flatMap((key) => {
    const value = Math.max(0, counts[key] ?? 0);
    return value > 0 ? [{ key, value, share: value / total }] : [];
  });
}

/** Waiting on the viewer first; within each group, longest-waiting first. */
export function sortWaiting(items: readonly IntentWaitingItem[]): IntentWaitingItem[] {
  return [...items].sort((a, b) => {
    if (a.for_viewer !== b.for_viewer) return a.for_viewer ? -1 : 1;
    return (a.since || "").localeCompare(b.since || "");
  });
}

/** True when the card has any issue to show: open, or done in the last 7 days. */
export function cardHasIssues(card: IntentCard): boolean {
  const c = card.counts;
  return c.open + c.done_7d + c.todo + c.in_progress + c.in_review + c.blocked > 0;
}

export function stuckSignalTotal(card: IntentCard): number {
  return card.stuck.blocked + card.stuck.stalled_runs + card.stuck.stale_reviews;
}

export interface IntentTreeNode {
  card: IntentCard & { intent: Intent };
  children: IntentTreeNode[];
}

/**
 * Nest the board's flat card list by `parent_intent_id`. A card whose parent
 * isn't on the board is a root. Cycles can't hang the walk: a card is placed
 * at most once, and anything left over (a cycle) becomes a root.
 */
export function buildIntentTree(cards: readonly IntentCard[]): IntentTreeNode[] {
  const withIntent = cards.filter((card): card is IntentCard & { intent: Intent } => card.intent !== null);
  const byId = new Map(withIntent.map((card) => [card.intent.id, card]));
  const childrenOf = new Map<string, Array<IntentCard & { intent: Intent }>>();
  const roots: Array<IntentCard & { intent: Intent }> = [];
  for (const card of withIntent) {
    const parentId = card.intent.parent_intent_id;
    if (parentId && parentId !== card.intent.id && byId.has(parentId)) {
      const list = childrenOf.get(parentId) ?? [];
      list.push(card);
      childrenOf.set(parentId, list);
    } else {
      roots.push(card);
    }
  }
  const placed = new Set<string>();
  const build = (card: IntentCard & { intent: Intent }): IntentTreeNode => {
    placed.add(card.intent.id);
    const children = (childrenOf.get(card.intent.id) ?? [])
      .filter((child) => !placed.has(child.intent.id))
      .map(build);
    return { card, children };
  };
  const tree = roots.map(build);
  for (const card of withIntent) {
    if (!placed.has(card.intent.id)) tree.push(build(card));
  }
  return tree;
}

export interface WarTableSummary {
  waitingOnYou: number;
  stuckIntents: number;
  liveRuns: number;
}

/** The figures the strip above the board leads with. */
export function summarizeWarTable(board: IntentWarTable): WarTableSummary {
  const cards = [...board.intents, board.unassigned];
  let waitingOnYou = 0;
  let liveRuns = 0;
  let stuckIntents = 0;
  for (const card of cards) {
    waitingOnYou += card.waiting.filter((item) => item.for_viewer).length;
    liveRuns += card.active_runs.length;
  }
  for (const card of board.intents) {
    if (card.intent?.status === "stuck" || card.stuck.stalled_runs > 0) stuckIntents += 1;
  }
  return { waitingOnYou, stuckIntents, liveRuns };
}

export const DETAIL_BUCKET_ORDER: readonly IntentBucket[] = [
  "blocked",
  "in_review",
  "in_progress",
  "todo",
  "done",
];

/** Issues grouped by bucket in {@link DETAIL_BUCKET_ORDER}; empty groups are left out. */
export function groupIssuesByBucket(
  issues: readonly IntentDetailIssue[],
): Array<{ bucket: IntentBucket; issues: IntentDetailIssue[] }> {
  const groups = new Map<IntentBucket, IntentDetailIssue[]>();
  for (const issue of issues) {
    const bucket = (DETAIL_BUCKET_ORDER as readonly string[]).includes(issue.bucket)
      ? (issue.bucket as IntentBucket)
      : "todo";
    const list = groups.get(bucket) ?? [];
    list.push(issue);
    groups.set(bucket, list);
  }
  return DETAIL_BUCKET_ORDER.flatMap((bucket) => {
    const list = groups.get(bucket);
    return list && list.length > 0 ? [{ bucket, issues: list }] : [];
  });
}

/**
 * Patch one intent everywhere the board caches hold it. Used for optimistic
 * edits; the server's answer replaces it on settle.
 */
export function patchIntentInWarTable(
  board: IntentWarTable | undefined,
  id: string,
  patch: Partial<Intent>,
): IntentWarTable | undefined {
  if (!board) return board;
  return {
    ...board,
    intents: board.intents.map((card) =>
      card.intent?.id === id ? { ...card, intent: { ...card.intent, ...patch } } : card,
    ),
  };
}

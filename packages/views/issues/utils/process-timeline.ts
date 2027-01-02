import type { Issue, TimelineEntry } from "@multica/core/types";
import { isQuietRun, type CommentRun } from "../components/comment-runs";

/** Minimum consecutive process events before a non-trailing block folds. */
export const PROCESS_GROUP_FOLD_MIN = 3;

/** Consecutive quiet-only runs fold at 2+ even at the tail (MUL-10549). */
export const QUIET_ONLY_FOLD_MIN = 2;

/** Trailing process block shows at most this many recent events by default. */
export const TRAILING_PROCESS_VISIBLE_LIMIT = 4;

export interface ChildActivityEvent {
  kind: "activity";
  entry: TimelineEntry;
  child: Pick<Issue, "id" | "identifier" | "title">;
}

/** One non-discussion event on the unified process track. */
export type ProcessEvent =
  | { kind: "activity"; entry: TimelineEntry; child?: ChildActivityEvent["child"] }
  | { kind: "quiet-run"; run: CommentRun };

export type UnifiedTimelineGroup =
  | { type: "comment"; entries: TimelineEntry[] }
  | { type: "run"; run: CommentRun; entry?: TimelineEntry }
  | { type: "activities"; id: string; events: ProcessEvent[] };

export function isChildEvent(event: ProcessEvent | undefined): event is ChildActivityEvent {
  return event?.kind === "activity" && !!event.child;
}

export function processEventId(event: ProcessEvent): string {
  return event.kind === "activity" ? event.entry.id : `run-fold:${event.run.task.id}`;
}

export function processEventTimestamp(event: ProcessEvent): string {
  return event.kind === "activity"
    ? event.entry.created_at
    : (event.run.task.completed_at ?? event.run.task.created_at);
}

/**
 * Group chronological top-level items into discussion items (comments, active/
 * failed/output runs) and unified process groups (consecutive activities and
 * quiet runs). A single quiet run joins its adjacent activities instead of
 * splitting them with a standalone run card.
 */
export function groupTimelineWithProcess(
  chronological: readonly (TimelineEntry | CommentRun)[],
  entryById: ReadonlyMap<string, TimelineEntry>,
  childEvents?: ReadonlyMap<string, ChildActivityEvent>,
): UnifiedTimelineGroup[] {
  const groups: UnifiedTimelineGroup[] = [];
  const pushProcess = (event: ProcessEvent) => {
    const last = groups[groups.length - 1];
    // A child milestone must never summarize a change to the parent.
    if (last?.type === "activities" && isChildEvent(last.events[0]) === isChildEvent(event)) {
      last.events.push(event);
    } else {
      groups.push({ type: "activities", id: processEventId(event), events: [event] });
    }
  };

  for (const item of chronological) {
    if ("task" in item) {
      if (isQuietRun(item)) {
        pushProcess({ kind: "quiet-run", run: item });
      } else {
        groups.push({
          type: "run",
          run: item,
          entry: item.hasReply && item.commentId ? entryById.get(item.commentId) : undefined,
        });
      }
    } else if (item.type === "activity") {
      pushProcess(childEvents?.get(item.id) ?? { kind: "activity", entry: item });
    } else {
      groups.push({ type: "comment", entries: [item] });
    }
  }
  return groups;
}

/**
 * ID of the trailing process group — ONLY when the very last group in the
 * timeline is a process group (nothing came after it). An activity block that
 * sits before a newer comment is historical, not trailing.
 */
export function trailingProcessGroupId(groups: readonly UnifiedTimelineGroup[]): string | null {
  const last = groups[groups.length - 1];
  return last?.type === "activities" ? last.id : null;
}

export interface ProcessGroupDisplayState {
  /** Whether the group can be folded into a summary header. */
  collapsible: boolean;
  /** Whether event rows are currently shown. */
  expanded: boolean;
  /** Whether the disclosure summary header row renders above the events. */
  showHeader: boolean;
  /** Older events hidden behind "Show N more activities" (trailing block only). */
  hiddenOlderCount: number;
  /** Events rendered right now, in chronological order. */
  visibleEvents: readonly ProcessEvent[];
}

export function resolveProcessGroupDisplay({
  events,
  isTrailing,
  preserveExpanded = false,
  manuallyExpanded,
  manuallyCollapsed,
  showOlder,
}: {
  events: readonly ProcessEvent[];
  isTrailing: boolean;
  /**
   * True when this block was trailing right before the user posted a comment
   * below it in the current viewing session: keep its expanded state and
   * visible window instead of collapsing on send, while still exposing the
   * summary header on 3–4 event blocks so the user can manually fold/reopen it.
   */
  preserveExpanded?: boolean;
  manuallyExpanded: boolean;
  manuallyCollapsed: boolean;
  showOlder: boolean;
}): ProcessGroupDisplayState {
  const allQuietRuns = events.length > 0 && events.every((event) => event.kind === "quiet-run");

  // 2+ consecutive quiet-only runs always fold by default, even at the tail of
  // an issue (MUL-10549: scheduled babysitter checks with nothing to report).
  if (isChildEvent(events[0]) || (allQuietRuns && events.length >= QUIET_ONLY_FOLD_MIN)) {
    const expanded = manuallyExpanded && !manuallyCollapsed;
    return {
      collapsible: true,
      expanded,
      showHeader: true,
      hiddenOlderCount: 0,
      visibleEvents: expanded ? events : [],
    };
  }

  // 1–2 events never fold and never show a redundant collapse header.
  if (events.length < PROCESS_GROUP_FOLD_MIN) {
    return {
      collapsible: false,
      expanded: true,
      showHeader: false,
      hiddenOlderCount: 0,
      visibleEvents: events,
    };
  }

  if (isTrailing || preserveExpanded) {
    // A short truly-trailing block (3–4 events) renders directly on the spine
    // with no redundant header. Once a comment lands below it (`preserveExpanded`
    // without `isTrailing`), fall through so the block stays expanded with its
    // summary header visible and remains manually collapsible/re-expandable.
    if (isTrailing && events.length <= TRAILING_PROCESS_VISIBLE_LIMIT) {
      return {
        collapsible: false,
        expanded: true,
        showHeader: false,
        hiddenOlderCount: 0,
        visibleEvents: events,
      };
    }

    const expanded = manuallyExpanded ? true : !manuallyCollapsed;
    if (!expanded) {
      return {
        collapsible: true,
        expanded: false,
        showHeader: true,
        hiddenOlderCount: 0,
        visibleEvents: [],
      };
    }

    const hiddenOlderCount =
      showOlder || events.length <= TRAILING_PROCESS_VISIBLE_LIMIT
        ? 0
        : events.length - TRAILING_PROCESS_VISIBLE_LIMIT;
    return {
      collapsible: true,
      expanded: true,
      // Keep the single "Show N more" control uncluttered until older entries
      // are revealed, then surface the summary header so the user can fold back.
      showHeader: hiddenOlderCount === 0,
      hiddenOlderCount,
      visibleEvents: hiddenOlderCount > 0 ? events.slice(-TRAILING_PROCESS_VISIBLE_LIMIT) : events,
    };
  }

  // Non-trailing block with >= PROCESS_GROUP_FOLD_MIN events: collapsed by default,
  // expanding reveals every event in place without trailing truncation.
  const expanded = manuallyExpanded && !manuallyCollapsed;
  return {
    collapsible: true,
    expanded,
    showHeader: true,
    hiddenOlderCount: 0,
    visibleEvents: expanded ? events : [],
  };
}

export interface ProcessGroupActor {
  type: string;
  id: string;
  name?: string;
  avatarUrl?: string | null;
}

export type ProcessGroupHighlight =
  | { kind: "status"; status: string }
  | { kind: "handoff"; actorType: string; actorId: string }
  | { kind: "assignee"; actorType: string; actorId: string };

export interface ProcessGroupSummary {
  actors: ProcessGroupActor[];
  quietRuns: CommentRun[];
  allQuietRuns: boolean;
  highlight: ProcessGroupHighlight | null;
  firstAt: string;
  lastAt: string;
  count: number;
}

/**
 * Derive a scannable summary for a collapsed process group: participating
 * actors, the highest-signal milestone (status > handoff > assignee), quiet
 * run count, and time span.
 */
export function summarizeProcessGroup(events: readonly ProcessEvent[]): ProcessGroupSummary {
  const seenActors = new Set<string>();
  const actors: ProcessGroupActor[] = [];
  const quietRuns: CommentRun[] = [];

  let statusHighlight: Extract<ProcessGroupHighlight, { kind: "status" }> | null = null;
  let handoffHighlight: Extract<ProcessGroupHighlight, { kind: "handoff" }> | null = null;
  let assigneeHighlight: Extract<ProcessGroupHighlight, { kind: "assignee" }> | null = null;

  const pushActor = (actor: ProcessGroupActor) => {
    if (!actor.id || actor.type === "system") return;
    const key = `${actor.type}:${actor.id}`;
    if (seenActors.has(key)) return;
    seenActors.add(key);
    actors.push(actor);
  };

  for (const event of events) {
    if (event.kind === "quiet-run") {
      quietRuns.push(event.run);
      pushActor({ type: "agent", id: event.run.task.agent_id });
      continue;
    }

    const { entry } = event;
    pushActor({
      type: entry.actor_type,
      id: entry.actor_id,
      name: entry.actor_name,
      avatarUrl: entry.actor_avatar_url,
    });

    const details = (entry.details ?? {}) as Record<string, string>;
    if (entry.action === "status_changed" && details.to) {
      statusHighlight = { kind: "status", status: details.to };
    } else if (entry.action === "duplicate_marked") {
      statusHighlight = { kind: "status", status: "cancelled" };
    } else if (entry.action === "duplicate_unmarked" && details.to) {
      statusHighlight = { kind: "status", status: details.to };
    } else if (entry.action === "squad_handoff" && details.to_type && details.to_id) {
      handoffHighlight = { kind: "handoff", actorType: details.to_type, actorId: details.to_id };
    } else if (entry.action === "assignee_changed" && details.to_type && details.to_id) {
      assigneeHighlight = { kind: "assignee", actorType: details.to_type, actorId: details.to_id };
    }
  }

  const first = events[0];
  const last = events[events.length - 1];
  return {
    actors,
    quietRuns,
    allQuietRuns: events.length > 0 && quietRuns.length === events.length,
    highlight: statusHighlight ?? handoffHighlight ?? assigneeHighlight,
    firstAt: first ? processEventTimestamp(first) : "",
    lastAt: last ? processEventTimestamp(last) : "",
    count: events.length,
  };
}

/** One row in the flattened Activity-only filter view. */
export type ActivityStreamRow =
  | { kind: "event"; id: string; event: ProcessEvent }
  | { kind: "quiet-stretch"; id: string; runs: CommentRun[] }
  | { kind: "comment"; id: string; entry: TimelineEntry };

type StreamEntry =
  | { kind: "event"; event: ProcessEvent; timestamp: string; id: string }
  | { kind: "comment"; entry: TimelineEntry; timestamp: string; id: string };

function compareStreamEntries(a: StreamEntry, b: StreamEntry): number {
  const left = Date.parse(a.timestamp);
  const right = Date.parse(b.timestamp);
  if (Number.isFinite(left) && Number.isFinite(right) && left !== right) {
    return left < right ? -1 : 1;
  }
  return a.timestamp.localeCompare(b.timestamp) || a.id.localeCompare(b.id);
}

/**
 * Flatten every process event (and optional comment entries) into a single
 * continuous chronological timeline for the Activity filter: comment-driven
 * block boundaries are removed so no arbitrary secondary folds appear, while
 * 2+ consecutive quiet-only runs still aggregate into one compact stretch to
 * prevent scheduled-check spam.
 */
export function buildActivityOnlyStream(
  events: readonly ProcessEvent[],
  comments: readonly TimelineEntry[] = [],
): ActivityStreamRow[] {
  const merged: StreamEntry[] = events.map((event) => ({
    kind: "event",
    event,
    timestamp: processEventTimestamp(event),
    id: event.kind === "activity" ? event.entry.id : event.run.task.id,
  }));

  if (comments.length > 0) {
    for (const entry of comments) {
      merged.push({
        kind: "comment",
        entry,
        timestamp: entry.created_at,
        id: entry.id,
      });
    }
    merged.sort(compareStreamEntries);
  }

  const rows: ActivityStreamRow[] = [];
  for (let i = 0; i < merged.length; ) {
    const current = merged[i]!;
    if (current.kind === "comment") {
      rows.push({ kind: "comment", id: current.entry.id, entry: current.entry });
      i += 1;
      continue;
    }
    if (current.event.kind === "quiet-run") {
      const runs: CommentRun[] = [current.event.run];
      let j = i + 1;
      while (j < merged.length) {
        const next = merged[j]!;
        if (next.kind !== "event" || next.event.kind !== "quiet-run") break;
        runs.push(next.event.run);
        j += 1;
      }
      if (runs.length >= QUIET_ONLY_FOLD_MIN) {
        rows.push({ kind: "quiet-stretch", id: `run-fold:${runs[0]!.task.id}`, runs });
      } else {
        rows.push({ kind: "event", id: processEventId(current.event), event: current.event });
      }
      i = j;
      continue;
    }
    rows.push({ kind: "event", id: processEventId(current.event), event: current.event });
    i += 1;
  }
  return rows;
}

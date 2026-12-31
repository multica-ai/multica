import { normalizeDelegatedFailureTimeline } from "@multica/core/issues/delegated-failure";
import type { AgentTask, TimelineEntry } from "@multica/core/types";
import { groupTimelineWithProcess, type ChildActivityEvent } from "../utils/process-timeline";
import { activityLabels } from "./activity-text";
import { buildCommentRunView, commentRunOutput, isQuietRun, orderTimelineWithRuns, type CommentRun, type CommentRunLog } from "./comment-runs";
import { collectThreadReplies } from "./thread-utils";

function wakeupRuleId(entry: TimelineEntry): string | undefined {
  const wakeup = entry.details?.wakeup;
  if (!wakeup || typeof wakeup !== "object") return undefined;
  const id = (wakeup as { id?: unknown }).id;
  return typeof id === "string" && id ? id : undefined;
}

function wakeupManualActorId(entry: TimelineEntry): string | undefined {
  const details = entry.details as Record<string, unknown> | undefined;
  if (!details) return undefined;
  if (typeof details.triggered_by_id === "string" && details.triggered_by_id) {
    return details.triggered_by_id;
  }
  if (
    entry.action === "wakeup_triggered" &&
    Array.isArray(details.events) &&
    details.events.includes("wakeup.manual") &&
    typeof details.actor_id === "string" &&
    details.actor_id
  ) {
    return details.actor_id;
  }
  return undefined;
}

function canCoalesceWakeupCheckin(prev: TimelineEntry, next: TimelineEntry): boolean {
  if (wakeupManualActorId(prev) || wakeupManualActorId(next)) return false;
  const prevId = wakeupRuleId(prev);
  const nextId = wakeupRuleId(next);
  return Boolean(prevId && nextId && prevId === nextId);
}

// A silent check-in already replaces the run's trigger announcement on the
// timeline with a single quiet note carrying the rule chip. Keep merged or
// acknowledged trigger records, and keep triggers whose run did not check in.
function isQuietCompletedRun(run: CommentRun): boolean {
  return run.task.status === "completed" && !run.hasReply && !commentRunOutput(run.task);
}

function isSupersededWakeupTrigger(
  entry: TimelineEntry,
  checkinRuleByTaskId: Map<string, string | undefined>,
): boolean {
  if (entry.type !== "activity" || entry.action !== "wakeup_triggered") return false;
  const taskId = typeof entry.details?.task_id === "string" ? entry.details.task_id : "";
  if (!taskId || !checkinRuleByTaskId.has(taskId)) return false;
  const outcome = typeof entry.details?.outcome === "string" ? entry.details.outcome : "";
  if (outcome && outcome !== "woke") return false;
  const checkinRuleId = checkinRuleByTaskId.get(taskId);
  const triggerRuleId = wakeupRuleId(entry);
  if (checkinRuleId && triggerRuleId && checkinRuleId !== triggerRuleId) return false;
  return true;
}

// Shallow array equality by element identity. Used to reuse the previous
// render's per-thread reply slice when nothing in *this* thread changed,
// even if the surrounding `timeline` array was rebuilt by a WS event in
// some unrelated thread.
function shallowEqualEntries(a: TimelineEntry[], b: TimelineEntry[]): boolean {
  if (a === b) return true;
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

export type IssueTimelineIndex = ReturnType<typeof buildIndex>;

// Both inputs are immutable Query snapshots. Either changing (including a
// pending local comment) invalidates the projection. Weak keys let Query GC
// or sign-out release it without a second cache lifetime or persisted data.
// Never cache an incomplete pair, e.g. a guest without a runs query.
const indexes = new WeakMap<readonly TimelineEntry[], WeakMap<readonly AgentTask[], IssueTimelineIndex>>();

export function issueTimelineIndex(
  timeline: readonly TimelineEntry[],
  tasks: readonly AgentTask[] | undefined,
  previous: IssueTimelineIndex | null,
  childEvents?: ReadonlyMap<string, ChildActivityEvent>,
): IssueTimelineIndex {
  // A live view can retain the last visible run anchor while a new trigger
  // is still in flight. That decision is local to the view. It must neither
  // read nor populate a cold mount's snapshot.
  if (!tasks || previous?.commentRuns.size || childEvents?.size) {
    return buildIndex(timeline, tasks ?? [], previous, childEvents);
  }
  let byTasks = indexes.get(timeline);
  if (!byTasks) {
    byTasks = new WeakMap();
    indexes.set(timeline, byTasks);
  }
  const hit = byTasks.get(tasks);
  if (hit) return hit;
  const index = buildIndex(timeline, tasks, previous);
  byTasks.set(tasks, index);
  return index;
}

function buildIndex(
  timeline: readonly TimelineEntry[],
  tasks: readonly AgentTask[],
  previous: {
    commentRuns: Map<string, CommentRun[]>;
    earlierLogs: Map<string, Map<string, CommentRunLog>>;
    timelineView: { threadReplies: Map<string, TimelineEntry[]> };
  } | null,
  childEvents?: ReadonlyMap<string, ChildActivityEvent>,
) {
  const { entries: normalizedTimeline, anchorRedirects } = normalizeDelegatedFailureTimeline(timeline);
  const { runs: commentRuns, timeline: displayTimeline, standaloneRuns, earlierLogs } = buildCommentRunView(
    tasks, normalizedTimeline, previous?.commentRuns, anchorRedirects, previous?.earlierLogs,
  );
  // Legacy run-terminal activities carry no details and duplicate first-class
  // comment/run surfaces (MUL-11181). Filtered server-side too; dropping them
  // here keeps mixed-version rollouts and in-flight WS events consistent.
  const HIDDEN_ACTIVITY_ACTIONS = new Set(["task_completed", "task_failed"]);

  // Group entries: top-level = activities + root comments; replies are
  // bucketed under their parent's id and rendered nested inside CommentCard.
  // No orphan rescue needed: the timeline is fetched in full, so every
  // reply's parent is always in the same array.
  const topLevel = displayTimeline.filter(
    (e) => (e.type === "activity" ? !HIDDEN_ACTIVITY_ACTIONS.has(e.action ?? "") : !e.parent_id),
  );
  const repliesByParent = new Map<string, TimelineEntry[]>();
  for (const e of displayTimeline) {
    if (e.type === "comment" && e.parent_id) {
      const list = repliesByParent.get(e.parent_id) ?? [];
      list.push(e);
      repliesByParent.set(e.parent_id, list);
    }
  }

  // Pre-flatten each top-level comment's thread subtree (parent + every
  // descendant in render order). Reuse the previous array reference when
  // the thread is unchanged so unrelated CommentCards keep their memo.
  const threadReplies = new Map<string, TimelineEntry[]>();
  for (const root of topLevel) {
    if (root.type !== "comment") continue;
    const fresh = collectThreadReplies(root.id, repliesByParent);
    const previousReplies = previous?.timelineView.threadReplies.get(root.id);
    threadReplies.set(
      root.id,
      previousReplies && shallowEqualEntries(previousReplies, fresh) ? previousReplies : fresh,
    );
  }

  // Coalesce consecutive activities from the same actor + action.
  // - wakeup_checkin: no time limit (scheduled checks and repeating event rules repeat across runs)
  // - all other actions: within a 2-minute window
  // - squad_leader_evaluated: never coalesce; outcome/reason are audit data
  const COALESCE_MS = 2 * 60 * 1000;
  const NO_TIME_LIMIT_ACTIONS = new Set(["wakeup_checkin"]);
  // Actions that name a distinct target or audit trail item must not overwrite each other.
  const NEVER_COALESCE_ACTIONS = new Set([
    "squad_leader_evaluated",
    "squad_handoff",
    "wakeup_created",
    "wakeup_enabled",
    "wakeup_disabled",
    "wakeup_deleted",
    "wakeup_triggered",
    "wakeup_timed_out",
    "wakeup_paused",
    "duplicate_marked",
    "duplicate_unmarked",
    "duplicate_added",
    "duplicate_removed",
    "project_changed",
    "parent_changed",
    "stage_changed",
    "blocker_added",
    "blocker_removed",
    "pr_linked",
    "pr_unlinked",
    "property_changed",
    "task_cancelled",
    "task_rerun",
    "task_reassigned",
  ]);
  // A wakeup check-in replaces its run's quiet-run row (whether standalone or
  // anchored to a --parent thread) and preceding wakeup_triggered row ONLY once
  // that run has actually completed silently (no comment/reply, not still
  // running, not failed/cancelled). While running or if the run later fails or
  // comments, wakeup_triggered stays visible. For manual "Wake now" triggers,
  // carry the operator onto the check-in row so who triggered it stays visible
  // on the same line (MUL-11181, MUL-11617).
  const quietCompletedTaskIds = new Set<string>();
  for (const run of standaloneRuns) {
    if (isQuietRun(run)) quietCompletedTaskIds.add(run.task.id);
  }
  for (const runs of commentRuns.values()) {
    for (const run of runs) {
      if (isQuietCompletedRun(run)) quietCompletedTaskIds.add(run.task.id);
    }
  }
  const checkinRuleByTaskId = new Map<string, string | undefined>();
  for (const entry of topLevel) {
    if (entry.type !== "activity" || entry.action !== "wakeup_checkin") continue;
    const taskId = typeof entry.details?.task_id === "string" ? entry.details.task_id : "";
    if (taskId && quietCompletedTaskIds.has(taskId)) {
      checkinRuleByTaskId.set(taskId, wakeupRuleId(entry));
    }
  }
  const manualActorByTaskId = new Map<string, { type: string; id: string }>();
  const visibleTopLevel: TimelineEntry[] = [];
  if (checkinRuleByTaskId.size > 0) {
    for (const entry of topLevel) {
      if (isSupersededWakeupTrigger(entry, checkinRuleByTaskId)) {
        const taskId = typeof entry.details?.task_id === "string" ? entry.details.task_id : "";
        const actorId = wakeupManualActorId(entry);
        if (taskId && actorId) {
          const actorType = typeof entry.details?.actor_type === "string" && entry.details.actor_type
            ? entry.details.actor_type
            : "member";
          manualActorByTaskId.set(taskId, { type: actorType, id: actorId });
        }
        continue;
      }
      if (entry.type === "activity" && entry.action === "wakeup_checkin" && !wakeupManualActorId(entry)) {
        const taskId = typeof entry.details?.task_id === "string" ? entry.details.task_id : "";
        const manual = taskId ? manualActorByTaskId.get(taskId) : undefined;
        if (manual) {
          visibleTopLevel.push({
            ...entry,
            details: {
              ...(entry.details ?? {}),
              triggered_by_type: manual.type,
              triggered_by_id: manual.id,
            },
          });
          continue;
        }
      }
      visibleTopLevel.push(entry);
    }
  } else {
    visibleTopLevel.push(...topLevel);
  }
  const visibleStandaloneRuns = checkinRuleByTaskId.size > 0
    ? standaloneRuns.filter((run) => !(isQuietRun(run) && checkinRuleByTaskId.has(run.task.id)))
    : standaloneRuns;
  let visibleCommentRuns = commentRuns;
  if (checkinRuleByTaskId.size > 0 && commentRuns.size > 0) {
    let changedCommentRuns = false;
    const nextCommentRuns = new Map<string, CommentRun[]>();
    for (const [anchorId, runs] of commentRuns) {
      const filtered = runs.filter((run) => !(isQuietCompletedRun(run) && checkinRuleByTaskId.has(run.task.id)));
      if (filtered.length !== runs.length) {
        changedCommentRuns = true;
        if (filtered.length > 0) nextCommentRuns.set(anchorId, filtered);
      } else {
        nextCommentRuns.set(anchorId, runs);
      }
    }
    if (changedCommentRuns) visibleCommentRuns = nextCommentRuns;
  }

  // Unanchored runs keep their enqueue-time slot while working, then use
  // the published reply's time or the run's end time.
  const entryById = new Map(displayTimeline.map((entry) => [entry.id, entry]));
  // Only the display track sees these rows. They cannot become parent
  // comments, run anchors, handoffs, deliverables or unread markers.
  childEvents?.forEach(({ entry }) => visibleTopLevel.push(entry));
  const chronological = orderTimelineWithRuns(visibleTopLevel, visibleStandaloneRuns, entryById);
  const coalesced: (TimelineEntry | CommentRun)[] = [];
  for (const entry of chronological) {
    if ("task" in entry) {
      coalesced.push(entry);
      continue;
    }
    if (entry.type === "activity") {
      const prev = coalesced[coalesced.length - 1];
      if (
        !childEvents?.has(entry.id) &&
        !NEVER_COALESCE_ACTIONS.has(entry.action!) &&
        prev && !("task" in prev) && prev.type === "activity" &&
        !childEvents?.has(prev.id) &&
        prev.action === entry.action &&
        prev.actor_type === entry.actor_type &&
        prev.actor_id === entry.actor_id &&
        (entry.action !== "wakeup_checkin" || canCoalesceWakeupCheckin(prev, entry)) &&
        (NO_TIME_LIMIT_ACTIONS.has(entry.action!) ||
          Math.abs(new Date(entry.created_at).getTime() - new Date(prev.created_at).getTime()) <= COALESCE_MS)
      ) {
        if (entry.action === "label_added" || entry.action === "label_removed") {
          const merged = [...activityLabels(prev)];
          for (const item of activityLabels(entry)) {
            const dup = merged.some((m) => (item.id && m.id ? m.id === item.id : m.name === item.name));
            if (!dup) merged.push(item);
          }
          coalesced[coalesced.length - 1] = {
            ...entry,
            details: { ...(entry.details ?? {}), labels: merged },
            coalesced_count: merged.length,
          };
          continue;
        }
        coalesced[coalesced.length - 1] = { ...entry, coalesced_count: (prev.coalesced_count ?? 1) + 1 };
        continue;
      }
    }
    coalesced.push(entry);
  }

  const timelineView = { threadReplies, groups: groupTimelineWithProcess(coalesced, entryById, childEvents) };
  return { normalizedTimeline, commentRuns: visibleCommentRuns, earlierLogs, displayTimeline, timelineView };
}

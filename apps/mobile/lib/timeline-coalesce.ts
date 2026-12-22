/**
 * Coalesces consecutive identical activity entries. The exact rule is mirrored
 * from packages/views/issues/components/issue-detail.tsx:841-866 — this is a
 * behavioral parity gate: mobile must show the same N timeline entries as
 * web/desktop after coalescing.
 *
 * Rule (ASC chronological input):
 *   - Drop legacy `task_completed` / `task_failed` activities defensively so
 *     older servers or in-flight WS events match the server-side filter
 *     (MUL-11181).
 *   - Walk the array in order. If the next entry is an activity with
 *     identical (action, actor_type, actor_id) as the previous coalesced
 *     entry, AND either
 *       (a) the action is `wakeup_checkin` (no time limit), or
 *       (b) the gap is ≤ 2 minutes,
 *     merge it: bump `coalesced_count` and replace the previous entry's body
 *     with the newer one (preserves the newest timestamp/actor).
 *   - `squad_leader_evaluated` NEVER coalesces — each entry carries unique
 *     audit data (outcome + reason) and merging would drop the second
 *     evaluation's context. Matches web.
 *   - Comments never coalesce (each is its own entry).
 *
 * Returns a new array; the input is not mutated.
 */
import type { AgentTask, TimelineEntry } from "@multica/core/types";

const COALESCE_MS = 2 * 60 * 1000;
const HIDDEN_ACTIVITY_ACTIONS = new Set(["task_completed", "task_failed"]);
const NO_TIME_LIMIT_ACTIONS = new Set(["wakeup_checkin"]);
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
]);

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

function isQuietCompletedTask(
  task: Pick<AgentTask, "id" | "status" | "result">,
  commentedTaskIds: ReadonlySet<string>,
): boolean {
  if (task.status !== "completed" || commentedTaskIds.has(task.id)) return false;
  if (
    task.result &&
    typeof task.result === "object" &&
    "comment" in task.result &&
    typeof task.result.comment === "string" &&
    task.result.comment.trim()
  ) {
    return false;
  }
  return true;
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

export function coalesceTimeline(
  entries: TimelineEntry[],
  tasks?: readonly Pick<AgentTask, "id" | "status" | "result">[],
): TimelineEntry[] {
  const commentedTaskIds = new Set<string>();
  for (const entry of entries) {
    if (entry.type === "comment" && entry.source_task_id) {
      commentedTaskIds.add(entry.source_task_id);
    }
  }
  const quietCompletedTaskIds = new Set<string>();
  for (const task of tasks ?? []) {
    if (isQuietCompletedTask(task, commentedTaskIds)) {
      quietCompletedTaskIds.add(task.id);
    }
  }
  const checkinRuleByTaskId = new Map<string, string | undefined>();
  for (const entry of entries) {
    if (entry.type !== "activity" || entry.action !== "wakeup_checkin") continue;
    const taskId = typeof entry.details?.task_id === "string" ? entry.details.task_id : "";
    if (taskId && quietCompletedTaskIds.has(taskId)) {
      checkinRuleByTaskId.set(taskId, wakeupRuleId(entry));
    }
  }
  const manualActorByTaskId = new Map<string, { type: string; id: string }>();

  const out: TimelineEntry[] = [];
  for (const rawEntry of entries) {
    let entry = rawEntry;
    if (entry.type === "activity") {
      if (HIDDEN_ACTIVITY_ACTIONS.has(entry.action ?? "")) continue;
      if (checkinRuleByTaskId.size > 0 && isSupersededWakeupTrigger(entry, checkinRuleByTaskId)) {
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
      if (entry.action === "wakeup_checkin" && !wakeupManualActorId(entry)) {
        const taskId = typeof entry.details?.task_id === "string" ? entry.details.task_id : "";
        const manual = taskId ? manualActorByTaskId.get(taskId) : undefined;
        if (manual) {
          entry = {
            ...entry,
            details: {
              ...(entry.details ?? {}),
              triggered_by_type: manual.type,
              triggered_by_id: manual.id,
            },
          };
        }
      }
      const prev = out[out.length - 1];
      if (
        !NEVER_COALESCE_ACTIONS.has(entry.action ?? "") &&
        prev?.type === "activity" &&
        prev.action === entry.action &&
        prev.actor_type === entry.actor_type &&
        prev.actor_id === entry.actor_id &&
        (entry.action !== "wakeup_checkin" || canCoalesceWakeupCheckin(prev, entry)) &&
        (NO_TIME_LIMIT_ACTIONS.has(entry.action ?? "") ||
          Math.abs(
            new Date(entry.created_at).getTime() -
              new Date(prev.created_at).getTime(),
          ) <= COALESCE_MS)
      ) {
        out[out.length - 1] = {
          ...entry,
          coalesced_count: (prev.coalesced_count ?? 1) + 1,
        };
        continue;
      }
    }
    out.push(entry);
  }
  return out;
}

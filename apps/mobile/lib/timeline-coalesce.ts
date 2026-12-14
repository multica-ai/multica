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
import type { TimelineEntry } from "@multica/core/types";

const COALESCE_MS = 2 * 60 * 1000;
const HIDDEN_ACTIVITY_ACTIONS = new Set(["task_completed", "task_failed"]);
const NO_TIME_LIMIT_ACTIONS = new Set(["wakeup_checkin"]);
const NEVER_COALESCE_ACTIONS = new Set(["squad_leader_evaluated", "squad_handoff"]);

function wakeupCheckinRuleId(entry: TimelineEntry): string | undefined {
  const wakeup = entry.details?.wakeup;
  if (!wakeup || typeof wakeup !== "object") return undefined;
  const id = (wakeup as { id?: unknown }).id;
  return typeof id === "string" && id ? id : undefined;
}

function canCoalesceWakeupCheckin(prev: TimelineEntry, next: TimelineEntry): boolean {
  const prevId = wakeupCheckinRuleId(prev);
  const nextId = wakeupCheckinRuleId(next);
  return Boolean(prevId && nextId && prevId === nextId);
}

export function coalesceTimeline(
  entries: TimelineEntry[],
): TimelineEntry[] {
  const out: TimelineEntry[] = [];
  for (const entry of entries) {
    if (entry.type === "activity") {
      if (HIDDEN_ACTIVITY_ACTIONS.has(entry.action ?? "")) continue;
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

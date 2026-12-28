import type { ChatWakeup } from "@multica/core/types";
import type { WakeupFilters } from "./workspace-wakeups";

export type FollowupFilters = Pick<WakeupFilters, "scope" | "kind" | "source" | "agent_id">;

export const DEFAULT_FOLLOWUP_FILTERS: FollowupFilters = { scope: "active", kind: "all", source: "", agent_id: "" };

export function countFollowupFilters({ scope, kind, source, agent_id }: FollowupFilters): number {
  return [scope !== "active", kind !== "all", !!source, !!agent_id].filter(Boolean).length;
}

/** When a conversation's follow-up comes back next; null while it waits on a condition. */
export function followupTime(wakeup: ChatWakeup): string | null {
  return wakeup.kind === "at" ? wakeup.fire_at : wakeup.kind === "check" ? wakeup.next_eval_at : null;
}

/**
 * Conversation follow-ups under the filters the server applies to issue
 * follow-ups: agents set them up, and none is ever paused or switched off.
 * Ended ones come newest first.
 */
export function filterConversationFollowups(
  wakeups: readonly ChatWakeup[],
  { scope, kind, source, agent_id }: FollowupFilters,
): ChatWakeup[] {
  if (scope === "paused" || scope === "disabled") return [];
  if (source === "member" || source === "system") return [];
  const kindOf = { condition: "event", at: "at", check: "recurring" } as const;
  return wakeups
    .filter(
      (w) =>
        (scope === "all" || (scope === "active") === (w.status === "active")) &&
        (!agent_id || w.agent_id === agent_id) &&
        (kind === "all" || kindOf[w.kind] === kind),
    )
    .sort((a, b) => Date.parse(b.ended_at ?? b.updated_at) - Date.parse(a.ended_at ?? a.updated_at));
}

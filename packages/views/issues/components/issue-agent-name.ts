import { useCallback } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { issueKeys } from "@multica/core/issues/queries";
import { useActorName } from "@multica/core/workspace/hooks";
import type { TimelineEntry } from "@multica/core/types";

/** The name the server attached to this agent's own rows in an issue timeline. */
export function timelineAgentName(entries: readonly TimelineEntry[] | undefined, agentId: string): string | undefined {
  return entries?.find((entry) => entry.actor_type === "agent" && entry.actor_id === agentId && entry.actor_name)?.actor_name;
}

/**
 * An agent's name for run headers and steer receipts.
 * A plain member cannot list another member's private agents, so the
 * directory lookup said "Unknown Agent". The issue timeline names
 * every agent that wrote in it, so prefer that name and fall back to the
 * directory. It reads the timeline the page already loaded instead of
 * observing it: rendering a receipt must not start or subscribe to queries.
 */
export function useIssueAgentName(issueId: string) {
  const queryClient = useQueryClient();
  const { getActorName } = useActorName();
  return useCallback((agentId: string) => {
    const timeline = issueId ? queryClient.getQueryData<TimelineEntry[]>(issueKeys.timeline(issueId)) : undefined;
    return timelineAgentName(timeline, agentId) ?? getActorName("agent", agentId);
  }, [getActorName, issueId, queryClient]);
}

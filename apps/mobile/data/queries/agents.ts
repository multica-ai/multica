import { queryOptions } from "@tanstack/react-query";
import { api } from "@/data/api";

/** Agents the viewer meets but cannot list. Display only, as on web. */
export const agentNameListOptions = (wsId: string | null) =>
  queryOptions({
    queryKey: ["agent-names", wsId] as const,
    queryFn: ({ signal }) => api.listAgentNames({ signal }),
    enabled: !!wsId,
  });

export const agentListOptions = (wsId: string | null, opts?: { includeArchived?: boolean }) =>
  queryOptions({
    queryKey: opts?.includeArchived
      ? ["agents", wsId, { includeArchived: true }] as const
      : ["agents", wsId] as const,
    queryFn: ({ signal }) => api.listAgents({ signal, includeArchived: opts?.includeArchived }),
    enabled: !!wsId,
    // Mirrors Web/Desktop: projected unstable ages offline without an event, so
    // poll only then. daemon:register and reconnect cover other transitions.
    refetchInterval: (query) =>
      query.state.data?.some(
        (agent) =>
          !agent.archived_at && agent.runtime_availability === "unstable",
      )
        ? 30_000
        : false,
  });

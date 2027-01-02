import {
  focusManager,
  onlineManager,
  queryOptions,
  type QueryClient,
} from "@tanstack/react-query";
import { api } from "../api";
import type { Agent, AgentDetail, Squad, Workspace } from "../types";

export const workspaceKeys = {
  all: (wsId: string) => ["workspaces", wsId] as const,
  list: () => ["workspaces", "list"] as const,
  members: (wsId: string) => ["workspaces", wsId, "members"] as const,
  invitations: (wsId: string) => ["workspaces", wsId, "invitations"] as const,
  shareLinks: (wsId: string) => ["workspaces", wsId, "share-links"] as const,
  myInvitations: () => ["invitations", "mine"] as const,
  agents: (wsId: string) => ["workspaces", wsId, "agents"] as const,
  agent: (wsId: string, agentId: string) =>
    ["workspaces", wsId, "agents", "detail", agentId] as const,
  /** Not under `agents`: every run status change of an agent the viewer cannot
   *  list refetches that key, and none of them changes a name. */
  agentNames: (wsId: string) => ["workspaces", wsId, "agent-names"] as const,
  squads: (wsId: string) => ["workspaces", wsId, "squads"] as const,
  /** Under `squads` so membership changes refetch it. */
  involvedSquads: (wsId: string) => ["workspaces", wsId, "squads", "involved"] as const,
  // Per-squad member status. Lives under the workspace key tree so
  // workspace switches naturally drop the cache, and so a broad
  // `["workspaces", wsId, "squads"]` invalidation covers it.
  squadMemberStatus: (wsId: string, squadId: string, userId: string) =>
    ["workspaces", wsId, "squads", squadId, "members-status", userId] as const,
  squadBriefs: (wsId: string, squadId: string) =>
    ["workspaces", wsId, "squads", squadId, "briefs"] as const,
  skills: (wsId: string) => ["workspaces", wsId, "skills"] as const,
  mcpServers: (wsId: string) => ["workspaces", wsId, "mcp-servers"] as const,
};

export function workspaceListOptions() {
  return queryOptions({
    queryKey: workspaceKeys.list(),
    queryFn: () => api.listWorkspaces(),
  });
}

/** Resolves the workspace whose slug matches, from the cached workspace list. */
export function workspaceBySlugOptions(slug: string) {
  return queryOptions({
    ...workspaceListOptions(),
    select: (list: Workspace[]) => list.find((w) => w.slug === slug) ?? null,
  });
}

export function memberListOptions(wsId: string) {
  return queryOptions({
    queryKey: workspaceKeys.members(wsId),
    queryFn: () => api.listMembers(wsId),
  });
}

export const AGENT_AVAILABILITY_POLL_MS = 30_000;

export function agentListOptions(wsId: string) {
  return queryOptions({
    queryKey: workspaceKeys.agents(wsId),
    queryFn: () =>
      api.listAgents({ workspace_id: wsId, include_archived: true }),
    // Projected unstable ages offline without an event, so poll only then.
    // Every other transition is covered by daemon:register and reconnect.
    // Compute the remaining delay from the last server attempt so in-place
    // status patches (which preserve dataUpdatedAt) do not postpone the poll.
    refetchInterval: (query) => {
      const shouldPoll = query.state.data?.some(
        (agent) =>
          !agent.archived_at && agent.runtime_availability === "unstable",
      );
      if (!shouldPoll) return false;

      if (query.state.fetchStatus && query.state.fetchStatus !== "idle") {
        return AGENT_AVAILABILITY_POLL_MS;
      }

      const lastServerAttemptAt = Math.max(
        query.state.dataUpdatedAt ?? 0,
        query.state.errorUpdatedAt ?? 0,
      );
      if (lastServerAttemptAt <= 0) {
        return AGENT_AVAILABILITY_POLL_MS;
      }

      const elapsed = Date.now() - lastServerAttemptAt;
      if (elapsed <= 0) {
        return AGENT_AVAILABILITY_POLL_MS;
      }

      const remaining = AGENT_AVAILABILITY_POLL_MS - elapsed;
      if (!focusManager.isFocused() || !onlineManager.isOnline()) {
        return AGENT_AVAILABILITY_POLL_MS;
      }
      return Math.max(1, remaining);
    },
  });
}

/** Names of the agents the viewer meets but cannot list; see `api.listAgentNames`. */
export function agentNameListOptions(wsId: string) {
  return queryOptions({
    queryKey: workspaceKeys.agentNames(wsId),
    queryFn: () => api.listAgentNames(),
  });
}

/**
 * TanStack Query recomputes refetchInterval only when the query updates or
 * observer options change, not when the tab loses focus or goes offline. A
 * short catch-up interval armed while focused would otherwise keep ticking
 * (and skipping the fetch) in a background tab. Re-applying each observer's
 * own options on focus and connectivity changes recomputes the interval:
 * hidden or offline gets the full 30s, focus gets the remaining delay.
 */
export function subscribeAgentListPollResync(
  qc: QueryClient,
  wsId: string,
): () => void {
  const resync = () => {
    const query = qc
      .getQueryCache()
      .find({ queryKey: workspaceKeys.agents(wsId), exact: true });
    for (const observer of query?.observers ?? []) {
      observer.setOptions(observer.options);
    }
  };
  const unsubscribeFocus = focusManager.subscribe(resync);
  const unsubscribeOnline = onlineManager.subscribe(resync);
  return () => {
    unsubscribeFocus();
    unsubscribeOnline();
  };
}

export function agentDetailOptions(wsId: string, agentId: string) {
  return queryOptions({
    queryKey: workspaceKeys.agent(wsId, agentId),
    queryFn: () => api.getAgent(agentId),
    enabled: !!wsId && !!agentId,
    retry: false,
  });
}

/**
 * Makes an authoritative agent response immediately visible to both agent
 * detail and list consumers. A cold list stays cold so one agent is never
 * mistaken for the complete workspace list.
 */
export function cacheAgentResponse(
  queryClient: QueryClient,
  wsId: string,
  agent: AgentDetail,
  options: { insertIntoList?: boolean } = {},
) {
  queryClient.setQueryData(workspaceKeys.agent(wsId, agent.id), agent);
  queryClient.setQueryData<Agent[]>(workspaceKeys.agents(wsId), (current) => {
    if (!current) return current;
    const existingIndex = current.findIndex((item) => item.id === agent.id);
    if (existingIndex === -1) {
      return options.insertIntoList === false ? current : [...current, agent];
    }
    return current.map((item, index) =>
      index === existingIndex ? agent : item,
    );
  });
}

export function squadListOptions(wsId: string) {
  return queryOptions<Squad[]>({
    queryKey: workspaceKeys.squads(wsId),
    queryFn: () => api.listSquads(),
    enabled: !!wsId,
  });
}

/**
 * The squads behind the viewer's "my agents" relation, for evaluating it on
 * rows the client filters itself.
 */
export function involvedSquadIdsOptions(wsId: string) {
  return queryOptions({
    queryKey: workspaceKeys.involvedSquads(wsId),
    queryFn: () => api.listInvolvedSquadIds(),
    enabled: !!wsId,
  });
}

// Per-squad members status snapshot. The freshness signal is the WS task /
// agent / runtime invalidation wired in use-realtime-sync (which broadly
// invalidates `["workspaces", wsId, "squads"]`); the staleTime is a
// tab-focus safety net.
export function squadMemberStatusOptions(wsId: string, squadId: string, userId: string) {
  return queryOptions({
    queryKey: workspaceKeys.squadMemberStatus(wsId, squadId, userId),
    queryFn: () => api.getSquadMemberStatus(squadId),
    enabled: !!wsId && !!squadId && !!userId,
    staleTime: 30 * 1000,
    // Personal configuration can change without a workspace broadcast, and
    // unstable heartbeats age offline even when no new event arrives.
    refetchInterval: 30_000,
    refetchOnWindowFocus: true,
  });
}

export function squadBriefsOptions(wsId: string, squadId: string) {
  return queryOptions({
    queryKey: workspaceKeys.squadBriefs(wsId, squadId),
    queryFn: () => api.getSquadBriefs(squadId),
    enabled: !!wsId && !!squadId,
  });
}

export function skillListOptions(wsId: string) {
  return queryOptions({
    queryKey: workspaceKeys.skills(wsId),
    queryFn: () => api.listSkills(),
  });
}

export function skillDetailOptions(wsId: string, skillId: string) {
  return queryOptions({
    queryKey: [...workspaceKeys.skills(wsId), skillId] as const,
    queryFn: () => api.getSkill(skillId),
    enabled: !!skillId,
  });
}

// Nested under the skill detail key so skill realtime events, which
// invalidate the workspace skills prefix, refresh history too.
export function skillVersionsOptions(wsId: string, skillId: string) {
  return queryOptions({
    queryKey: [...workspaceKeys.skills(wsId), skillId, "versions"] as const,
    queryFn: () => api.listSkillVersions(skillId),
    enabled: !!skillId,
  });
}

// A version never changes once written.
export function skillVersionDetailOptions(
  wsId: string,
  skillId: string,
  version: number | null,
) {
  return queryOptions({
    queryKey: [...workspaceKeys.skills(wsId), skillId, "versions", version] as const,
    queryFn: () => api.getSkillVersion(skillId, version as number),
    enabled: !!skillId && version !== null,
    staleTime: Infinity,
  });
}

/**
 * Builds a `Map<skillId, Agent[]>` from the cached agent list. The server
 * already returns each agent with its full skill list inline, so no extra
 * request is needed — "which agents use skill X" is pure client-side fold.
 *
 * Exposed as a plain helper rather than a `queryOptions` with `select` so
 * the Map's identity is stable across unrelated agent-cache rerenders —
 * callers wrap this in `useMemo(..., [agents])` and only re-fold when the
 * agent array identity actually changes. Previously this was `{ select }`,
 * which returned a new Map every subscription tick and triggered cascading
 * re-renders on every `agent:updated` WS event.
 */
export function selectSkillAssignments(
  agents: Agent[] | undefined,
): Map<string, Agent[]> {
  const map = new Map<string, Agent[]>();
  if (!agents) return map;
  for (const a of agents) {
    if (a.archived_at) continue;
    for (const s of a.skills ?? []) {
      const existing = map.get(s.id);
      if (existing) existing.push(a);
      else map.set(s.id, [a]);
    }
  }
  return map;
}

export function invitationListOptions(wsId: string) {
  return queryOptions({
    queryKey: workspaceKeys.invitations(wsId),
    queryFn: () => api.listWorkspaceInvitations(wsId),
  });
}

export function shareLinkListOptions(wsId: string, enabled = true) {
  return queryOptions({
    queryKey: workspaceKeys.shareLinks(wsId),
    queryFn: () => api.listShareLinks(wsId),
    enabled: enabled && !!wsId,
  });
}

export function myInvitationListOptions() {
  return queryOptions({
    queryKey: workspaceKeys.myInvitations(),
    queryFn: () => api.listMyInvitations(),
    // Recover missed realtime events without refetching on every tab switch.
    staleTime: 30 * 1000,
    refetchOnWindowFocus: true,
  });
}

/**
 * The workspace's MCP server library. Fetched for plain members too — the
 * payload is names and transports only, and an agent owner needs to see what
 * is available to assign.
 */
export function workspaceMcpServersOptions(wsId: string) {
  return queryOptions({
    queryKey: workspaceKeys.mcpServers(wsId),
    queryFn: () => api.listWorkspaceMcpServers(wsId),
    enabled: wsId !== "",
  });
}

/** The workspace MCP servers assigned to one agent, with their toggles. */
export function agentMcpServersOptions(agentId: string) {
  return queryOptions({
    queryKey: ["agents", agentId, "mcp-servers"] as const,
    queryFn: () => api.listAgentMcpServers(agentId),
    enabled: agentId !== "",
  });
}

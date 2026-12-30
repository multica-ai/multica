"use client";

import { useCallback, useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import type { Agent, AgentName, MemberWithUser, Squad, Workspace } from "../types";
import { useWorkspaceId } from "../hooks";
import {
  memberListOptions,
  agentListOptions,
  agentNameListOptions,
  squadListOptions,
  workspaceListOptions,
} from "./queries";
import { resolvePublicFileUrl } from "./avatar-url";
import { useFeatureEnabled } from "../config";
import { PLUGINS_V1_FLAG } from "../feature-flags";
import { pluginInstallationsOptions } from "../plugins";

// Stable empties for the still-loading directory queries. A fresh `= []`
// default allocates a new array on every render while `data` is undefined,
// which makes `useMemo(..., [members, agents, squads])` recompute
// `getActorName` on every render during cold load. Consumers that list
// `getActorName` in their own memo deps (BoardView's `groups`, SwimLaneView's
// `laneGroups`) then churn a fresh value each render, and the board/list
// column resync `useEffect(setColumns, [groups])` re-fires without end — an
// infinite re-render that react-virtuoso turns into "Maximum update depth
// exceeded" on the Issues route (MUL-4985). Sharing one reference keeps the
// loading snapshot referentially stable.
const EMPTY_MEMBERS: MemberWithUser[] = [];
const EMPTY_AGENTS: Agent[] = [];
const EMPTY_SQUADS: Squad[] = [];
const EMPTY_WORKSPACES: Workspace[] = [];

/**
 * Shared authoritative-state contract for the workspace list.
 *
 * TanStack Query's `isFetched` also becomes true after an initial failure, so
 * it cannot distinguish "the account has no workspaces" from "the first
 * request failed before any list arrived". Data presence can: a successful
 * empty response is `[]`, while an initial failure remains `undefined`.
 * Background failures retain cached data and therefore remain ready.
 */
export function useWorkspaceList({ enabled = true }: { enabled?: boolean } = {}) {
  const query = useQuery({
    ...workspaceListOptions(),
    enabled,
  });
  const ready = query.data !== undefined;

  return {
    workspaces: query.data ?? EMPTY_WORKSPACES,
    ready,
    unavailable: enabled && !ready && query.isLoadingError,
    isFetching: query.isFetching,
    refetch: query.refetch,
  };
}

/**
 * Pure actor-name resolution over explicit directory snapshots. Async flows
 * (e.g. CSV export) must resolve names from directories they have awaited
 * themselves — a hook-bound getActorName closes over whatever the queries
 * held at render time, silently naming everyone "Unknown*" while the
 * directories are still loading.
 */
export function buildActorNameResolver(directories: {
  members: readonly { user_id: string; name: string }[];
  agents: readonly { id: string; name: string }[];
  squads: readonly { id: string; name: string }[];
  /**
   * Installed plugins. Optional because most callers have no reason to load
   * them, and an event-written row then falls back to a generic "Plugin" —
   * vague, but not wrong the way "System" would be.
   */
  plugins?: readonly { id: string; name: string }[];
}) {
  const memberNames = new Map(directories.members.map((m) => [m.user_id, m.name]));
  const agentNames = new Map(directories.agents.map((a) => [a.id, a.name]));
  const squadNames = new Map(directories.squads.map((s) => [s.id, s.name]));
  const pluginNames = new Map((directories.plugins ?? []).map((p) => [p.id, p.name]));
  return (type: string, id: string) => {
    if (type === "member") return memberNames.get(id) ?? "Unknown";
    if (type === "agent") return agentNames.get(id) ?? "Unknown Agent";
    if (type === "squad") return squadNames.get(id) ?? "Unknown Squad";
    // An event-triggered hook writes as the installation itself: there is no
    // person behind it, and borrowing the last member who touched the issue
    // would be a lie the audit trail cannot undo. An id that no longer
    // resolves means the plugin was uninstalled — the row stays readable.
    if (type === "plugin") return pluginNames.get(id) ?? "Plugin";
    if (type === "system") return "Multica";
    return "System";
  };
}

export function useActorName() {
  const wsId = useWorkspaceId();
  const { data: memberData, isLoading: memberLoading } = useQuery(memberListOptions(wsId));
  const { data: agentData, isLoading: agentLoading } = useQuery(agentListOptions(wsId));
  const { data: agentNameData } = useQuery(agentNameListOptions(wsId));
  const { data: squadData, isLoading: squadLoading } = useQuery(squadListOptions(wsId));
  const members = memberData ?? EMPTY_MEMBERS;
  const agents = agentData ?? EMPTY_AGENTS;
  const squads = squadData ?? EMPTY_SQUADS;
  // Agents to name, which is more than the ones the viewer may open: a private
  // agent of someone else is shown where it took part. `hasActor` stays on the
  // directory, so nothing links to a profile the viewer cannot see.
  const namedAgents = useMemo<readonly AgentName[]>(
    () => (agentNameData?.length ? [...agents, ...agentNameData] : agents),
    [agents, agentNameData],
  );
  // Only for naming a plugin-authored row. Gated on the flag so a workspace
  // without plugins does not fetch a list it can never render an author from.
  const pluginsEnabled = useFeatureEnabled(PLUGINS_V1_FLAG, false);
  const { data: pluginData, isLoading: pluginLoading } = useQuery({
    ...pluginInstallationsOptions(wsId),
    enabled: pluginsEnabled && wsId.length > 0,
  });

  const getMemberName = useCallback((userId: string) => {
    const m = members.find((m) => m.user_id === userId);
    return m?.name ?? "Unknown";
  }, [members]);

  const getAgentName = useCallback((agentId: string) => {
    const a = namedAgents.find((a) => a.id === agentId);
    return a?.name ?? "Unknown Agent";
  }, [namedAgents]);

  const getSquadName = useCallback((squadId: string) => {
    const s = squads.find((s) => s.id === squadId);
    return s?.name ?? "Unknown Squad";
  }, [squads]);

  const getActorName = useMemo(
    () => buildActorNameResolver({ members, agents: namedAgents, squads, plugins: pluginData?.plugins }),
    [namedAgents, members, squads, pluginData],
  );

  const getActorInitials = useCallback(
    (type: string, id: string, nameOverride?: string) => {
      const name = nameOverride ?? getActorName(type, id);
      return name
        .split(" ")
        .map((w) => w[0])
        .join("")
        .toUpperCase()
        .slice(0, 2);
    },
    [getActorName],
  );

  const getActorAvatarUrl = useCallback((type: string, id: string): string | null => {
    if (type === "member") return resolvePublicFileUrl(members.find((m) => m.user_id === id)?.avatar_url);
    if (type === "agent") return resolvePublicFileUrl(namedAgents.find((a) => a.id === id)?.avatar_url);
    if (type === "squad") return resolvePublicFileUrl(squads.find((s) => s.id === id)?.avatar_url);
    return null;
  }, [namedAgents, members, squads]);

  const isActorLoading = useCallback((type: string) => {
    if (type === "member") return memberLoading;
    if (type === "agent") return agentLoading;
    if (type === "squad") return squadLoading;
    return type === "plugin" && pluginLoading;
  }, [agentLoading, memberLoading, pluginLoading, squadLoading]);

  const hasActor = useCallback(
    (type: string, id: string): boolean | undefined => {
      // undefined means the relevant directory has not produced an
      // authoritative snapshot yet; it must not be treated as a missing actor.
      if (type === "member") {
        return memberData === undefined
          ? undefined
          : members.some((m) => m.user_id === id);
      }
      if (type === "agent") {
        return agentData === undefined
          ? undefined
          : agents.some((a) => a.id === id);
      }
      if (type === "squad") {
        return squadData === undefined
          ? undefined
          : squads.some((s) => s.id === id);
      }
      if (type === "plugin") {
        return pluginData?.plugins.some((p) => p.id === id);
      }
      return type === "system";
    },
    [agentData, agents, memberData, members, pluginData, squadData, squads],
  );

  return useMemo(
    () => ({
      getMemberName,
      getAgentName,
      getSquadName,
      getActorName,
      getActorInitials,
      getActorAvatarUrl,
      hasActor,
      isActorLoading,
    }),
    [
      getActorAvatarUrl,
      getActorInitials,
      getActorName,
      getAgentName,
      getMemberName,
      getSquadName,
      hasActor,
      isActorLoading,
    ],
  );
}

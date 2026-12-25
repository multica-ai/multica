"use client";

import { useCallback, useEffect, useMemo, useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  issueViewPreferenceOptions,
  useUpdateIssueViewPreference,
} from "../issue-views/preferences";
import {
  DEFAULT_V1_SIDEBAR_PREFS,
  computeAddAgent,
  computeAddProject,
  computeRemoveAgent,
  computeRemoveProject,
  computeReorderAgents,
  computeReorderProjects,
  computeReorderSections,
  computeResetSidebarLayout,
  computeSectionCollapsed,
  computeSetInboxWorkingCollapsed,
  computeSetInboxWorkingOthersCollapsed,
  computeSetInboxWorkingCompact,
  computeSetInboxWorkingScope,
  computeSetInboxWorkingShowInSidebar,
  computeSetSectionVisible,
  computeSetTopItemVisible,
  v1SidebarPrefsFromDoc,
  v1SidebarPrefsToDoc,
  type V1AgentEntryKey,
  type V1InboxWorkingScope,
  type V1SidebarSectionKey,
  type V1TopGlobalItemKey,
  type V1WorkspaceSidebarPrefs,
} from "./v1-sidebar-store";

export const V1_SIDEBAR_PREFS_SCOPE = { scope_type: "v1_sidebar" } as const;

const projectScope = { scope_type: "v1_projects" } as const;

/**
 * Cross-device cloud-synced Multica 1.0 sidebar preferences.
 * Only project surfaces opt into the independent list, because its first read
 * captures membership. Both documents live in React Query with
 * no device-local localStorage mirror, so switching accounts on a shared browser
 * can never leak one user's sidebar state into another user's cloud document.
 */
export function useV1SidebarPrefs(
  wsId: string,
  options?: { enabled?: boolean; projects?: boolean },
): V1WorkspaceSidebarPrefs & { loaded: boolean; loading: boolean; projectsLoading?: boolean } {
  const enabled = (options?.enabled ?? true) && !!wsId;
  const { data, isSuccess, isLoading } = useQuery({
    ...issueViewPreferenceOptions(wsId, V1_SIDEBAR_PREFS_SCOPE),
    enabled,
    retry: false,
  });
  const saved = data?.updated_at ? data.prefs : null;
  const prefs = useMemo(
    () => (saved ? v1SidebarPrefsFromDoc(saved) : DEFAULT_V1_SIDEBAR_PREFS),
    [saved],
  );
  const projects = useQuery({
    ...issueViewPreferenceOptions(wsId, projectScope),
    enabled: enabled && !!options?.projects,
    retry: 2,
  });
  const list = useMemo(() => v1SidebarPrefsFromDoc(projects.data?.prefs ?? {}), [projects.data]);
  if (!options?.projects) return { ...prefs, loaded: isSuccess, loading: isLoading };
  return {
    ...prefs,
    projectsInitialized: true,
    projectOrder: list.projectOrder,
    addedProjectIds: list.addedProjectIds,
    removedProjectIds: list.removedProjectIds,
    loaded: isSuccess && projects.isSuccess,
    loading: isLoading,
    projectsLoading: projects.isLoading,
  };
}

/**
 * Mutations for Multica 1.0 sidebar preferences. Writes go directly through
 * `useUpdateIssueViewPreference` (optimistic React Query patch + rollback on
 * failure + real-time WebSocket sync via `issue_view_preference:changed`).
 * Each action's promise resolves once its write has settled.
 */
export function useV1SidebarActions(
  wsId: string,
  options?: { enabled?: boolean; projects?: boolean },
) {
  const enabled = (options?.enabled ?? true) && !!wsId;
  const commit = useSidebarCommit(wsId, enabled, V1_SIDEBAR_PREFS_SCOPE);
  const commitProjects = useSidebarCommit(wsId, enabled && !!options?.projects, projectScope);

  return useMemo(
    () => ({
      addAgent: (key: V1AgentEntryKey, visibleKeys?: readonly V1AgentEntryKey[]) =>
        commit((prev) => computeAddAgent(prev, key, visibleKeys)),
      removeAgent: (key: V1AgentEntryKey, removedAt = Date.now()) =>
        commit((prev) => computeRemoveAgent(prev, key, removedAt)),
      reorderAgents: (orderedKeys: V1AgentEntryKey[]) =>
        commit((prev) => computeReorderAgents(prev, orderedKeys)),
      addProject: (projectId: string) =>
        commitProjects((prev) => computeAddProject(prev, projectId)),
      removeProject: (projectId: string) =>
        commitProjects((prev) => computeRemoveProject(prev, projectId)),
      reorderProjects: (orderedIds: string[]) =>
        commitProjects((prev) => computeReorderProjects(prev, orderedIds)),
      setSectionCollapsed: (section: "agents" | "projects" | "issues", collapsed: boolean) =>
        commit((prev) => computeSectionCollapsed(prev, section, collapsed)),
      setInboxWorkingCollapsed: (collapsed: boolean) =>
        commit((prev) => computeSetInboxWorkingCollapsed(prev, collapsed)),
      setInboxWorkingOthersCollapsed: (collapsed: boolean) =>
        commit((prev) => computeSetInboxWorkingOthersCollapsed(prev, collapsed)),
      setInboxWorkingCompact: (compact: boolean) =>
        commit((prev) => computeSetInboxWorkingCompact(prev, compact)),
      setInboxWorkingScope: (scope: V1InboxWorkingScope) =>
        commit((prev) => computeSetInboxWorkingScope(prev, scope)),
      setInboxWorkingShowInSidebar: (showInSidebar: boolean) =>
        commit((prev) => computeSetInboxWorkingShowInSidebar(prev, showInSidebar)),
      setTopItemVisible: (item: V1TopGlobalItemKey, visible: boolean) =>
        commit((prev) => computeSetTopItemVisible(prev, item, visible)),
      setSectionVisible: (section: V1SidebarSectionKey, visible: boolean) =>
        commit((prev) => computeSetSectionVisible(prev, section, visible)),
      reorderSections: (orderedSections: V1SidebarSectionKey[]) =>
        commit((prev) => computeReorderSections(prev, orderedSections)),
      resetSidebarLayout: () => commit((prev) => computeResetSidebarLayout(prev)),
    }),
    [commit, commitProjects],
  );
}

function useSidebarCommit(
  wsId: string,
  enabled: boolean,
  scope: typeof projectScope | typeof V1_SIDEBAR_PREFS_SCOPE,
) {
  const { data, isSuccess: loaded, dataUpdatedAt } = useQuery({
    ...issueViewPreferenceOptions(wsId, scope),
    enabled,
    retry: scope === projectScope ? 2 : false,
  });
  const saved = data?.updated_at ? data.prefs : null;
  const prefs = useMemo(
    () => (saved ? v1SidebarPrefsFromDoc(saved) : DEFAULT_V1_SIDEBAR_PREFS),
    [saved],
  );
  const saveRemote = useUpdateIssueViewPreference(wsId, scope);

  // Tracks the latest pending optimistic document within the active query
  // generation so back-to-back clicks before React Query flushes compose
  // cleanly and automatically reset on query cache clear / account switch.
  const latestRef = useRef<{
    wsId: string;
    dataUpdatedAt: number;
    prefs: V1WorkspaceSidebarPrefs;
  }>({ wsId, dataUpdatedAt, prefs });

  useEffect(() => {
    latestRef.current = { wsId, dataUpdatedAt, prefs };
  }, [wsId, dataUpdatedAt, prefs]);

  const commit = useCallback(
    async (updater: (prev: V1WorkspaceSidebarPrefs) => V1WorkspaceSidebarPrefs): Promise<void> => {
      if (!wsId || !loaded) return;
      const base =
        latestRef.current.wsId === wsId && latestRef.current.dataUpdatedAt === dataUpdatedAt
          ? latestRef.current.prefs
          : prefs;
      const next = updater(base);
      latestRef.current = { wsId, dataUpdatedAt, prefs: next };
      await saveRemote(scope === projectScope ? {
        projectOrder: next.projectOrder,
        addedProjectIds: next.addedProjectIds,
        removedProjectIds: next.removedProjectIds,
      } : v1SidebarPrefsToDoc(next));
    },
    [wsId, loaded, dataUpdatedAt, prefs, saveRemote, scope],
  );

  return commit;
}

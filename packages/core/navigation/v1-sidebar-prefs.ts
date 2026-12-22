"use client";

import { useCallback, useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  issueViewPreferenceOptions,
  useUpdateIssueViewPreference,
} from "../issue-views/preferences";
import {
  DEFAULT_V1_SIDEBAR_PREFS,
  computeAddProject,
  computeDismissAgent,
  computePinAgent,
  computeRemoveProject,
  computeReorderPinnedAgents,
  computeReorderProjects,
  computeReorderSections,
  computeResetSidebarLayout,
  computeSectionCollapsed,
  computeSetSectionVisible,
  computeSetTopItemVisible,
  normalizeV1SidebarPrefs,
  useV1SidebarStore,
  v1SidebarPrefsFromDoc,
  v1SidebarPrefsToDoc,
  type V1AgentEntryKey,
  type V1SidebarSectionKey,
  type V1TopGlobalItemKey,
  type V1WorkspaceSidebarPrefs,
} from "./v1-sidebar-store";

export const V1_SIDEBAR_PREFS_SCOPE = { scope_type: "v1_sidebar" } as const;

/**
 * Cross-device cloud-synced Multica 1.0 sidebar preferences.
 * Reads from `issue_view_preference` (`scope_type: "v1_sidebar"`) with instant
 * fallback to the device-local `useV1SidebarStore` until the first server
 * save (or while running against an older backend that predates `v1_sidebar`).
 */
export function useV1SidebarPrefs(wsId: string): V1WorkspaceSidebarPrefs & { loaded: boolean } {
  const { data, isSuccess } = useQuery({
    ...issueViewPreferenceOptions(wsId, V1_SIDEBAR_PREFS_SCOPE),
    retry: false,
  });
  const localRaw = useV1SidebarStore((s) => (wsId ? s.byWorkspace[wsId] : undefined));
  const local = useMemo(
    () => (localRaw ? normalizeV1SidebarPrefs(localRaw) : DEFAULT_V1_SIDEBAR_PREFS),
    [localRaw],
  );
  const saved = data?.updated_at ? data.prefs : null;
  const prefs = useMemo(
    () => (saved ? v1SidebarPrefsFromDoc(saved) : local),
    [saved, local],
  );
  return { ...prefs, loaded: isSuccess };
}

/**
 * Mutations for Multica 1.0 sidebar preferences. Every action mirrors locally
 * for instant resilience and persists wholesale to `v1_sidebar` so Web and
 * Desktop stay in sync in real time via `issue_view_preference:changed`.
 */
export function useV1SidebarActions(wsId: string) {
  const { loaded, ...prefs } = useV1SidebarPrefs(wsId);
  const setLocal = useV1SidebarStore((s) => s.setWorkspacePrefs);
  const saveRemote = useUpdateIssueViewPreference(wsId, V1_SIDEBAR_PREFS_SCOPE);

  const commit = useCallback(
    (updater: (prev: V1WorkspaceSidebarPrefs) => V1WorkspaceSidebarPrefs) => {
      if (!wsId) return;
      const next = updater(prefs);
      setLocal(wsId, next);
      if (loaded) {
        saveRemote(v1SidebarPrefsToDoc(next));
      }
    },
    [wsId, prefs, setLocal, loaded, saveRemote],
  );

  return useMemo(
    () => ({
      setAgentPinned: (key: V1AgentEntryKey, pinned: boolean) =>
        commit((prev) => computePinAgent(prev, key, pinned)),
      reorderPinnedAgents: (orderedKeys: V1AgentEntryKey[]) =>
        commit((prev) => computeReorderPinnedAgents(prev, orderedKeys)),
      dismissAgent: (key: V1AgentEntryKey, dismissedAt = Date.now()) =>
        commit((prev) => computeDismissAgent(prev, key, dismissedAt)),
      addProject: (projectId: string) =>
        commit((prev) => computeAddProject(prev, projectId)),
      removeProject: (projectId: string) =>
        commit((prev) => computeRemoveProject(prev, projectId)),
      reorderProjects: (orderedIds: string[]) =>
        commit((prev) => computeReorderProjects(prev, orderedIds)),
      setSectionCollapsed: (section: "agents" | "projects" | "issues", collapsed: boolean) =>
        commit((prev) => computeSectionCollapsed(prev, section, collapsed)),
      setTopItemVisible: (item: V1TopGlobalItemKey, visible: boolean) =>
        commit((prev) => computeSetTopItemVisible(prev, item, visible)),
      setSectionVisible: (section: V1SidebarSectionKey, visible: boolean) =>
        commit((prev) => computeSetSectionVisible(prev, section, visible)),
      reorderSections: (orderedSections: V1SidebarSectionKey[]) =>
        commit((prev) => computeReorderSections(prev, orderedSections)),
      resetSidebarLayout: () => commit((prev) => computeResetSidebarLayout(prev)),
    }),
    [commit],
  );
}

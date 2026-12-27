"use client";

import { useCallback, useMemo } from "react";
import { useQuery, useQueryClient, type Query } from "@tanstack/react-query";
import {
  issueViewPreferenceOptions,
  useUpdateIssueViewPreference,
} from "../issue-views/preferences";
import type { IssueViewPreference } from "../api/schemas";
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

type SidebarScope = typeof projectScope | typeof V1_SIDEBAR_PREFS_SCOPE;

/** Asking again can help when the server broke or never answered, not when it refused. */
function retryProjects(failureCount: number, error: unknown): boolean {
  const status = (error as { status?: unknown } | null)?.status;
  return failureCount < 2 && (typeof status !== "number" || status >= 500);
}

function sidebarDocOptions(wsId: string, scope: SidebarScope) {
  return {
    ...issueViewPreferenceOptions(wsId, scope),
    retry: scope === projectScope ? retryProjects : false,
  };
}

function prefsFromSaved(saved: IssueViewPreference | undefined): V1WorkspaceSidebarPrefs {
  return saved?.updated_at ? v1SidebarPrefsFromDoc(saved.prefs) : DEFAULT_V1_SIDEBAR_PREFS;
}

/**
 * Cross-device cloud-synced Multica 1.0 sidebar preferences.
 * Only project surfaces opt into the independent list, because its first read
 * captures membership. Both documents live in React Query with
 * no device-local localStorage mirror, so switching accounts on a shared browser
 * can never leak one user's sidebar state into another user's cloud document.
 *
 * `loading` and `projectsLoading` cover a document's first read only. A failed
 * one is read again by every later mount, and what is on screen by then must
 * not hide for it.
 */
export function useV1SidebarPrefs(
  wsId: string,
  options?: { enabled?: boolean; projects?: boolean },
): V1WorkspaceSidebarPrefs & { loaded: boolean; loading: boolean; projectsLoading?: boolean } {
  const enabled = (options?.enabled ?? true) && !!wsId;
  const { data, isSuccess, isLoading, isFetched } = useQuery({
    ...sidebarDocOptions(wsId, V1_SIDEBAR_PREFS_SCOPE),
    enabled,
  });
  const loading = isLoading && !isFetched;
  const prefs = useMemo(() => prefsFromSaved(data), [data]);
  const projects = useQuery({
    ...sidebarDocOptions(wsId, projectScope),
    enabled: enabled && !!options?.projects,
  });
  const list = useMemo(() => v1SidebarPrefsFromDoc(projects.data?.prefs ?? {}), [projects.data]);
  if (!options?.projects) return { ...prefs, loaded: isSuccess, loading };
  return {
    ...prefs,
    projectsInitialized: true,
    projectOrder: list.projectOrder,
    addedProjectIds: list.addedProjectIds,
    removedProjectIds: list.removedProjectIds,
    loaded: isSuccess && projects.isSuccess,
    loading,
    projectsLoading: projects.isLoading && !projects.isFetched,
  };
}

/**
 * Mutations for Multica 1.0 sidebar preferences. Writes go directly through
 * `useUpdateIssueViewPreference` (optimistic React Query patch + rollback on
 * failure + real-time WebSocket sync via `issue_view_preference:changed`).
 * Each action's promise resolves once its write has settled.
 *
 * A write replaces its whole document, so it only ever builds on one that was
 * read. An action on a document that is not loaded reads it first, and
 * `onReadError` hears about the ones dropped because that failed.
 */
export function useV1SidebarActions(
  wsId: string,
  options?: { enabled?: boolean; projects?: boolean; onReadError?: () => void },
) {
  const enabled = (options?.enabled ?? true) && !!wsId;
  const onReadError = options?.onReadError;
  const commit = useSidebarCommit(wsId, enabled, V1_SIDEBAR_PREFS_SCOPE, onReadError);
  const commitProjects = useSidebarCommit(
    wsId,
    enabled && !!options?.projects,
    projectScope,
    onReadError,
  );

  return useMemo(
    () => ({
      addAgent: (key: V1AgentEntryKey, visibleKeys?: readonly V1AgentEntryKey[]) =>
        commit((prev) => computeAddAgent(prev, key, visibleKeys)),
      removeAgent: (key: V1AgentEntryKey, removedAt = Date.now()) =>
        commit((prev) => computeRemoveAgent(prev, key, removedAt)),
      reorderAgents: (orderedKeys: V1AgentEntryKey[]) =>
        commit((prev) => computeReorderAgents(prev, orderedKeys), true),
      addProject: (projectId: string) =>
        commitProjects((prev) => computeAddProject(prev, projectId)),
      removeProject: (projectId: string) =>
        commitProjects((prev) => computeRemoveProject(prev, projectId)),
      reorderProjects: (orderedIds: string[]) =>
        commitProjects((prev) => computeReorderProjects(prev, orderedIds), true),
      setSectionCollapsed: (section: "agents" | "projects" | "issues", collapsed: boolean) =>
        commit((prev) => computeSectionCollapsed(prev, section, collapsed)),
      setInboxWorkingCollapsed: (collapsed: boolean) =>
        commit((prev) => computeSetInboxWorkingCollapsed(prev, collapsed)),
      expandInboxWorkingWithOthers: () =>
        commit((prev) => ({ ...prev, inboxWorkingCollapsed: false, inboxWorkingOthersCollapsed: false })),
      setInboxWorkingOthersCollapsed: (collapsed: boolean) =>
        commit((prev) => computeSetInboxWorkingOthersCollapsed(prev, collapsed)),
      setInboxNotificationsCompact: (compact: boolean) =>
        commit((prev) => ({ ...prev, inboxNotificationsCompact: compact })),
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
        commit((prev) => computeReorderSections(prev, orderedSections), true),
      resetSidebarLayout: () => commit((prev) => computeResetSidebarLayout(prev)),
    }),
    [commit, commitProjects],
  );
}

/**
 * The latest document sent for each cached one, until the cache moves past the
 * version it was built on: back-to-back clicks compose before React Query
 * applies the first one's optimistic patch. Kept per query, not per hook, since
 * every project row has its own hook; a cleared cache takes its entries along.
 */
const latestSent = new WeakMap<Query, { dataUpdatedAt: number; prefs: V1WorkspaceSidebarPrefs }>();

function useSidebarCommit(
  wsId: string,
  enabled: boolean,
  scope: SidebarScope,
  onReadError?: () => void,
) {
  const qc = useQueryClient();
  const saveRemote = useUpdateIssueViewPreference(wsId, scope);

  return useCallback(
    async (
      updater: (prev: V1WorkspaceSidebarPrefs) => V1WorkspaceSidebarPrefs,
      // The change is an order the user dragged on what was on screen.
      ordersShownItems = false,
    ): Promise<void> => {
      if (!enabled) return;
      const options = issueViewPreferenceOptions(wsId, scope);
      // Read from the cache, not the fetch: a logout while it was in flight
      // clears the cache, and the write must not follow into the next account.
      const read = () => {
        const query = qc.getQueryCache().find({ queryKey: options.queryKey });
        return query?.state.status === "success" ? query : undefined;
      };
      let current = read();
      if (!current) {
        await qc
          .fetchQuery({ ...options, retry: false, staleTime: 0 })
          .catch(() => undefined);
        current = read();
        // An order dragged on the defaults says nothing about the saved items.
        if (!current || ordersShownItems) {
          onReadError?.();
          return;
        }
      }
      const { data, dataUpdatedAt } = current.state;
      const latest = latestSent.get(current);
      const base =
        latest?.dataUpdatedAt === dataUpdatedAt
          ? latest.prefs
          : prefsFromSaved(data as IssueViewPreference | undefined);
      const next = updater(base);
      latestSent.set(current, { dataUpdatedAt, prefs: next });
      const toDoc = (from: V1WorkspaceSidebarPrefs) => scope === projectScope ? {
        projectOrder: from.projectOrder,
        addedProjectIds: from.addedProjectIds,
        removedProjectIds: from.removedProjectIds,
      } : v1SidebarPrefsToDoc(from);
      await saveRemote(toDoc(next), toDoc(base));
    },
    [qc, wsId, enabled, scope, saveRemote, onReadError],
  );
}

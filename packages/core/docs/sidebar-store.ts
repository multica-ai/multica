"use client";

import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import {
  createWorkspaceAwareStorage,
  registerForWorkspaceRehydration,
} from "../platform/workspace-storage";
import { defaultStorage } from "../platform/storage";
import type { DocTreeSort } from "./tree";

interface DocSidebarState {
  /** Expanded folder IDs in the current workspace. Empty by default. */
  expandedFolderIds: string[];
  /** Local display sort; `manual` follows team-shared server positions. */
  sort: DocTreeSort;
  /** Whether folders display their recursive doc count at rest. */
  showCount: boolean;
  /** Whether the workspace docs section is collapsed. */
  workspaceCollapsed: boolean;
  /** Whether the private docs section is collapsed. */
  privateCollapsed: boolean;
  /** Last navigated doc/folder key whose ancestors were auto-revealed. */
  lastRevealedKey: string | null;
  setFolderExpanded: (folderId: string, expanded: boolean) => void;
  expandFolders: (folderIds: readonly string[]) => void;
  revealTarget: (key: string, ancestorIds: readonly string[]) => void;
  collapseAllFolders: () => void;
  expandAllFolders: (folderIds: readonly string[]) => void;
  setSort: (sort: DocTreeSort) => void;
  setShowCount: (showCount: boolean) => void;
  setWorkspaceCollapsed: (collapsed: boolean) => void;
  setPrivateCollapsed: (collapsed: boolean) => void;
}

type PersistedDocSidebar = Pick<
  DocSidebarState,
  | "expandedFolderIds"
  | "sort"
  | "showCount"
  | "workspaceCollapsed"
  | "privateCollapsed"
  | "lastRevealedKey"
>;

const INITIAL: PersistedDocSidebar = {
  expandedFolderIds: [],
  sort: "manual",
  showCount: false,
  workspaceCollapsed: false,
  privateCollapsed: false,
  lastRevealedKey: null,
};

const VALID_SORTS: readonly DocTreeSort[] = ["manual", "name", "updated", "created"];

function normalizeSort(value: unknown): DocTreeSort {
  return typeof value === "string" && (VALID_SORTS as readonly string[]).includes(value)
    ? (value as DocTreeSort)
    : "manual";
}

export const useDocSidebarStore = create<DocSidebarState>()(
  persist(
    (set) => ({
      ...INITIAL,
      setFolderExpanded: (folderId, expanded) =>
        set((s) => {
          const has = s.expandedFolderIds.includes(folderId);
          if (has === expanded) return s;
          return {
            expandedFolderIds: expanded
              ? [...s.expandedFolderIds, folderId]
              : s.expandedFolderIds.filter((id) => id !== folderId),
          };
        }),
      expandFolders: (folderIds) =>
        set((s) => {
          const missing = folderIds.filter((id) => !s.expandedFolderIds.includes(id));
          if (missing.length === 0) return s;
          return { expandedFolderIds: [...s.expandedFolderIds, ...missing] };
        }),
      revealTarget: (key, ancestorIds) =>
        set((s) => {
          if (s.lastRevealedKey === key) return s;
          const missing = ancestorIds.filter((id) => !s.expandedFolderIds.includes(id));
          return {
            lastRevealedKey: key,
            ...(missing.length > 0
              ? { expandedFolderIds: [...s.expandedFolderIds, ...missing] }
              : {}),
          };
        }),
      collapseAllFolders: () =>
        set((s) => (s.expandedFolderIds.length === 0 ? s : { expandedFolderIds: [] })),
      expandAllFolders: (folderIds) =>
        set({ expandedFolderIds: Array.from(new Set(folderIds)) }),
      setSort: (sort) => set({ sort }),
      setShowCount: (showCount) => set({ showCount }),
      setWorkspaceCollapsed: (workspaceCollapsed) => set({ workspaceCollapsed }),
      setPrivateCollapsed: (privateCollapsed) => set({ privateCollapsed }),
    }),
    {
      name: "multica_doc_sidebar",
      storage: createJSONStorage(() => createWorkspaceAwareStorage(defaultStorage)),
      version: 1,
      partialize: (state): PersistedDocSidebar => ({
        expandedFolderIds: state.expandedFolderIds,
        sort: state.sort,
        showCount: state.showCount,
        workspaceCollapsed: state.workspaceCollapsed,
        privateCollapsed: state.privateCollapsed,
        lastRevealedKey: state.lastRevealedKey,
      }),
      // Workspace switches rehydrate into the previous workspace's in-memory state:
      // always start from INITIAL so state never bleeds across workspaces.
      merge: (persisted, current) => {
        const p = (persisted ?? {}) as Partial<PersistedDocSidebar>;
        const expandedFolderIds = Array.isArray(p.expandedFolderIds)
          ? p.expandedFolderIds.filter((id): id is string => typeof id === "string")
          : INITIAL.expandedFolderIds;
        return {
          ...current,
          ...INITIAL,
          expandedFolderIds,
          sort: normalizeSort(p.sort),
          showCount: typeof p.showCount === "boolean" ? p.showCount : INITIAL.showCount,
          workspaceCollapsed:
            typeof p.workspaceCollapsed === "boolean"
              ? p.workspaceCollapsed
              : INITIAL.workspaceCollapsed,
          privateCollapsed:
            typeof p.privateCollapsed === "boolean"
              ? p.privateCollapsed
              : INITIAL.privateCollapsed,
          lastRevealedKey: typeof p.lastRevealedKey === "string" ? p.lastRevealedKey : null,
        };
      },
    },
  ),
);

registerForWorkspaceRehydration(() => useDocSidebarStore.persist.rehydrate());

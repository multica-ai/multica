import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { defaultStorage } from "../platform/storage";
import {
  EMPTY_CHAT_FILTERS,
  isChatFiltersEmpty,
  sanitizeChatFilters,
  type ChatActivityPreset,
  type ChatAgentStateFilter,
  type ChatFilters,
  type ChatNegatableDimension,
  type ChatTab,
} from "./filters";

export type ChatFilterDimension =
  | "unread"
  | "agent"
  | "project"
  | "activity"
  | "agentState"
  | "waiting";

interface ChatFilterState {
  filtersByWorkspace: Record<string, ChatFilters>;
  setUnreadOnly: (wsId: string, unreadOnly: boolean) => void;
  toggleAgent: (wsId: string, agentId: string) => void;
  toggleProject: (wsId: string, projectId: string) => void;
  setActivity: (wsId: string, activity: ChatActivityPreset | null) => void;
  setAgentState: (wsId: string, agentState: ChatAgentStateFilter | null) => void;
  setWaitingOnly: (wsId: string, waitingOnly: boolean) => void;
  setNegated: (
    wsId: string,
    dimension: ChatNegatableDimension,
    negated: boolean,
  ) => void;
  clearDimension: (wsId: string, dimension: ChatFilterDimension) => void;
  clearTabFilters: (wsId: string, tab: ChatTab) => void;
  clearFilters: (wsId: string) => void;
}

function updateWorkspaceFilters(
  state: ChatFilterState,
  wsId: string,
  updater: (current: ChatFilters) => ChatFilters,
): Partial<ChatFilterState> {
  if (!wsId) return state;
  const current = state.filtersByWorkspace[wsId] ?? EMPTY_CHAT_FILTERS;
  const next = sanitizeChatFilters(updater(current));
  if (isChatFiltersEmpty(next)) {
    if (!(wsId in state.filtersByWorkspace)) return state;
    const { [wsId]: _, ...rest } = state.filtersByWorkspace;
    return { filtersByWorkspace: rest };
  }
  return {
    filtersByWorkspace: {
      ...state.filtersByWorkspace,
      [wsId]: next,
    },
  };
}

function toggleListValue(list: readonly string[], value: string): string[] {
  return list.includes(value)
    ? list.filter((item) => item !== value)
    : [...list, value];
}

export const useChatFilterStore = create<ChatFilterState>()(
  persist(
    (set) => ({
      filtersByWorkspace: {},
      setUnreadOnly: (wsId, unreadOnly) =>
        set((state) =>
          updateWorkspaceFilters(state, wsId, (current) => ({
            ...current,
            unreadOnly,
          })),
        ),
      toggleAgent: (wsId, agentId) =>
        set((state) =>
          updateWorkspaceFilters(state, wsId, (current) => ({
            ...current,
            agentIds: toggleListValue(current.agentIds, agentId),
          })),
        ),
      toggleProject: (wsId, projectId) =>
        set((state) =>
          updateWorkspaceFilters(state, wsId, (current) => ({
            ...current,
            projectIds: toggleListValue(current.projectIds, projectId),
          })),
        ),
      setActivity: (wsId, activity) =>
        set((state) =>
          updateWorkspaceFilters(state, wsId, (current) => ({
            ...current,
            activity,
          })),
        ),
      setAgentState: (wsId, agentState) =>
        set((state) =>
          updateWorkspaceFilters(state, wsId, (current) => ({
            ...current,
            agentState,
          })),
        ),
      setWaitingOnly: (wsId, waitingOnly) =>
        set((state) =>
          updateWorkspaceFilters(state, wsId, (current) => ({
            ...current,
            waitingOnly,
          })),
        ),
      setNegated: (wsId, dimension, negated) =>
        set((state) =>
          updateWorkspaceFilters(state, wsId, (current) => {
            const has = current.negated.includes(dimension);
            if (has === negated) return current;
            return {
              ...current,
              negated: negated
                ? [...current.negated, dimension]
                : current.negated.filter((d) => d !== dimension),
            };
          }),
        ),
      clearDimension: (wsId, dimension) =>
        set((state) =>
          updateWorkspaceFilters(state, wsId, (current) => {
            switch (dimension) {
              case "unread":
                return { ...current, unreadOnly: false };
              case "agent":
                return {
                  ...current,
                  agentIds: [],
                  negated: current.negated.filter((d) => d !== "agent"),
                };
              case "project":
                return {
                  ...current,
                  projectIds: [],
                  negated: current.negated.filter((d) => d !== "project"),
                };
              case "activity":
                return { ...current, activity: null };
              case "agentState":
                return { ...current, agentState: null };
              case "waiting":
                return { ...current, waitingOnly: false };
            }
          }),
        ),
      clearTabFilters: (wsId, tab) =>
        set((state) =>
          updateWorkspaceFilters(state, wsId, (current) => ({
            ...current,
            unreadOnly: false,
            agentIds: [],
            projectIds: [],
            activity: null,
            negated: [],
            agentState: tab === "chats" ? null : current.agentState,
            waitingOnly: tab === "chats" ? false : current.waitingOnly,
          })),
        ),
      clearFilters: (wsId) =>
        set((state) => {
          if (!wsId || !(wsId in state.filtersByWorkspace)) return state;
          const { [wsId]: _, ...rest } = state.filtersByWorkspace;
          return { filtersByWorkspace: rest };
        }),
    }),
    {
      name: "multica_chat_filters_v1",
      storage: createJSONStorage(() => defaultStorage),
      partialize: (state) => ({ filtersByWorkspace: state.filtersByWorkspace }),
      merge: (persisted, current) => {
        const stored = (persisted as { filtersByWorkspace?: unknown } | undefined)
          ?.filtersByWorkspace;
        const filtersByWorkspace: Record<string, ChatFilters> = {};
        if (stored && typeof stored === "object") {
          for (const [wsId, raw] of Object.entries(stored)) {
            const filters = sanitizeChatFilters(raw);
            if (!isChatFiltersEmpty(filters)) {
              filtersByWorkspace[wsId] = filters;
            }
          }
        }
        return { ...current, filtersByWorkspace };
      },
    },
  ),
);

export function useChatFilters(wsId: string): ChatFilters {
  return useChatFilterStore((s) => s.filtersByWorkspace[wsId] ?? EMPTY_CHAT_FILTERS);
}

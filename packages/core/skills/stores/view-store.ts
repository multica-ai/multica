"use client";

import {
  createCollectionViewStore,
  type CollectionSortDirection,
  type CollectionViewCore,
} from "../../collections/view-store";

// View preferences for the skills list page: sort, grouping, column visibility,
// and filters. Persisted per workspace (workspace-aware storage), per user/device
// (localStorage). Search text and row selection are deliberately NOT stored —
// they are session-scoped, and persisting them would greet returning users
// with an inexplicably narrowed list.

export type SkillSortField = "name" | "usedBy" | "updated" | "created";

export type SkillSortDirection = CollectionSortDirection;

export type SkillGroupBy = "group" | "none";

/** Per-field direction applied when the user switches TO that field. */
export const SKILL_SORT_DEFAULT_DIRECTION: Record<
  SkillSortField,
  SkillSortDirection
> = {
  name: "asc",
  usedBy: "desc",
  updated: "desc",
  created: "desc",
};

export type SkillOriginType =
  | "manual"
  | "runtime_local"
  | "clawhub"
  | "skills_sh"
  | "github";

/** Multi-select filter state. Empty array per dimension = inactive. */
export interface SkillListFilters {
  usage: ("used" | "unused")[];
  origins: SkillOriginType[];
  agents: string[];
  creators: string[];
  labels: string[];
  groups: string[];
}

export const EMPTY_SKILL_FILTERS: SkillListFilters = {
  usage: [],
  origins: [],
  agents: [],
  creators: [],
  labels: [],
  groups: [],
};

// User-hideable columns. Name and the structural columns (checkbox, kebab)
// are always visible.
export type SkillColumnKey =
  | "group"
  | "usedBy"
  | "source"
  | "creator"
  | "updated"
  | "created";

/** Group, source, and created are opt-in: hidden until the user enables them. */
export const DEFAULT_HIDDEN_COLUMNS: SkillColumnKey[] = [
  "group",
  "source",
  "created",
];

interface SkillsExtraState {
  groupBy: SkillGroupBy;
}

interface SkillsExtraActions {
  setGroupBy: (groupBy: SkillGroupBy) => void;
}

export type SkillsViewState = CollectionViewCore<
  SkillSortField,
  SkillColumnKey,
  SkillListFilters
> &
  SkillsExtraState &
  SkillsExtraActions;

export const useSkillsViewStore = createCollectionViewStore<
  SkillSortField,
  SkillColumnKey,
  SkillListFilters,
  SkillsExtraState,
  SkillsExtraActions
>({
  name: "multica_skills_view",
  version: 1,
  migrate: (persisted, version) => {
    const state =
      persisted && typeof persisted === "object"
        ? ({ ...(persisted as Record<string, unknown>) } as Record<string, unknown>)
        : {};
    if (version < 1) {
      if (state.groupBy !== "group" && state.groupBy !== "none") {
        state.groupBy = "group";
      }
      if (Array.isArray(state.hiddenColumns) && !state.hiddenColumns.includes("group")) {
        state.hiddenColumns = [...state.hiddenColumns, "group"];
      }
    }
    return state;
  },
  defaultSortField: "updated",
  sortDefaultDirection: SKILL_SORT_DEFAULT_DIRECTION,
  defaultHiddenColumns: DEFAULT_HIDDEN_COLUMNS,
  emptyFilters: EMPTY_SKILL_FILTERS,
  extraState: {
    groupBy: "group",
  },
  extraActions: (set) => ({
    setGroupBy: (groupBy) => set({ groupBy }),
  }),
});

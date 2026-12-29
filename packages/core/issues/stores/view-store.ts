"use client";

import { useEffect, useRef } from "react";
import { z } from "zod";
import { create } from "zustand";
import { createStore, type StoreApi } from "zustand/vanilla";
import { createJSONStorage, persist } from "zustand/middleware";
import type { IssueStatus, IssuePriority, ProjectStatus, PropertyFilterValue } from "../../types";
import type { WorkspaceIssueActorKind } from "../surface/scope";
import { PROJECT_STATUS_ORDER } from "../../projects/config";
import { createWorkspaceAwareStorage, registerForWorkspaceRehydration } from "../../platform/workspace-storage";
import { defaultStorage } from "../../platform/storage";
import {
  advancedFilterFromSimple,
  DUE_DATE_FILTERS,
  EMPTY_SIMPLE_FILTER_FIELDS,
  foldPropertyFiltersIntoTree,
  ISSUE_RELATION_FILTERS,
  NEGATABLE_FILTER_DIMENSIONS,
  sanitizeAdvancedFilter,
  simpleFromAdvancedFilter,
  type AdvancedFilterGroup,
  type DueDateFilter,
  type IssueRelationFilter,
  type NegatableFilterDimension,
} from "./filter-tree";
import { sanitizeIssueDateFilter, type IssueDateFilter } from "./date-filter";

export type { IssueDateField, IssueDateFilter, IssueDatePreset } from "./date-filter";

export {
  DUE_DATE_FILTERS,
  ISSUE_RELATION_FILTERS,
  NEGATABLE_FILTER_DIMENSIONS,
  type AdvancedFilterGroup,
  type DueDateFilter,
  type IssueRelationFilter,
  type NegatableFilterDimension,
};

const columnWorkflowIdSchema = z.guid().toLowerCase().nullable().catch(null);

export function sanitizeColumnWorkflowId(value: unknown): string | null {
  return columnWorkflowIdSchema.parse(value);
}

export type ViewMode = "board" | "list" | "table" | "gantt" | "swimlane";
export type GanttZoom = "day" | "week" | "month";
/**
 * Board grouping. Besides the three built-ins, a select-type custom property
 * groups columns by its options via the `property:<definitionId>` form.
 * Persisted values may reference a since-archived definition — consumers must
 * fall back to "status" when the definition can't be resolved.
 */
export type IssueGrouping =
  | "status"
  | "assignee"
  | "project"
  | `property:${string}`;
export type ListGrouping = "status" | "none";
export type SwimlaneGrouping = "parent" | "project" | "assignee";
/**
 * Sort key. `property:<definitionId>` is resolved server-side against the
 * active property catalog; stale or unsupported definitions degrade to
 * position order.
 */
export type SortField =
  | "position"
  | "status"
  | "priority"
  | "start_date"
  | "due_date"
  | "created_at"
  | "updated_at"
  | "title"
  | `property:${string}`;
export type SortDirection = "asc" | "desc";

export type TableSystemColumnKey =
  | "title"
  | "identifier"
  | "status"
  | "priority"
  | "assignee"
  | "labels"
  | "project"
  | "start_date"
  | "due_date"
  | "created_at"
  | "updated_at"
  | "child_progress"
  | "pull_requests"
  | "creator";
export type TableColumnKey = TableSystemColumnKey | `property:${string}`;
export interface TableColumnConfig {
  key: TableColumnKey;
  width?: number;
}
export type TableGrouping =
  | "none"
  | "status"
  | "assignee"
  | "project"
  | `property:${string}`;
export type TableCalculation = "none" | "sum" | "average" | "count";

export const TABLE_SYSTEM_COLUMNS: readonly TableSystemColumnKey[] = [
  "title",
  "identifier",
  "status",
  "priority",
  "assignee",
  "labels",
  "project",
  "start_date",
  "due_date",
  "created_at",
  "updated_at",
  "child_progress",
  "pull_requests",
  "creator",
];

export const DEFAULT_TABLE_COLUMNS: readonly TableColumnConfig[] = [
  { key: "title", width: 360 },
  { key: "status", width: 150 },
  { key: "priority", width: 130 },
  { key: "assignee", width: 180 },
  { key: "due_date", width: 140 },
  { key: "labels", width: 220 },
];

export const SWIMLANE_GROUPINGS: SwimlaneGrouping[] = ["parent", "project", "assignee"];

export interface CardProperties {
  priority: boolean;
  description: boolean;
  assignee: boolean;
  startDate: boolean;
  dueDate: boolean;
  project: boolean;
  childProgress: boolean;
  labels: boolean;
  pullRequests: boolean;
}

export interface ActorFilterValue {
  type: "member" | "agent" | "squad";
  id: string;
}

/** The query-defining filter fields as one value — what a saved view fixes,
 *  and what resets restore. */
export interface FilterSnapshot {
  assigneeTypeFilter: WorkspaceIssueActorKind;
  statusFilters: IssueStatus[];
  priorityFilters: IssuePriority[];
  assigneeFilters: ActorFilterValue[];
  includeNoAssignee: boolean;
  creatorFilters: ActorFilterValue[];
  projectFilters: string[];
  includeNoProject: boolean;
  projectStatusFilters: ProjectStatus[];
  labelFilters: string[];
  relationFilters: IssueRelationFilter[];
  dueDateFilters: DueDateFilter[];
  negatedFilters: NegatableFilterDimension[];
  propertyFilters: Record<string, PropertyFilterValue[]>;
  advancedFilter: AdvancedFilterGroup | null;
  /** Only issues an agent is running on right now. */
  agentRunningFilter: boolean;
  /** Only issues without running or queued agent work. */
  agentIdleFilter: boolean;
  /** Only issues with an agent result the viewer has not seen yet. */
  unreadFilter: boolean;
  /** Created/updated date condition, outside advanced mode like the agent
   *  flags. */
  dateFilter: IssueDateFilter | null;
}

/** Filter-bar chip dimensions. Date is excluded: its chip clears through
 *  `setDateFilter`. */
export type FilterDimension = NegatableFilterDimension | `property:${string}`;

/** Whether a negatable dimension has anything selected. */
export function filterDimensionHasSelection(
  state: Omit<FilterSnapshot, "negatedFilters" | "propertyFilters" | "advancedFilter">,
  dimension: NegatableFilterDimension,
): boolean {
  switch (dimension) {
    case "status":
      return state.statusFilters.length > 0;
    case "priority":
      return state.priorityFilters.length > 0;
    case "assignee":
      return state.assigneeFilters.length > 0 || state.includeNoAssignee;
    case "creator":
      return state.creatorFilters.length > 0;
    case "project":
      return state.projectFilters.length > 0 || state.includeNoProject;
    case "projectStatus":
      return state.projectStatusFilters.length > 0;
    case "label":
      return state.labelFilters.length > 0;
    case "relation":
      return state.relationFilters.length > 0;
    case "dueDate":
      return state.dueDateFilters.length > 0;
  }
}

/**
 * The negations that actually change the result, in canonical order. "Is
 * not" on a dimension with nothing selected is a UI state, not a filter.
 */
export function effectiveNegatedFilters(
  state: Omit<FilterSnapshot, "propertyFilters" | "advancedFilter">,
): NegatableFilterDimension[] {
  const negated = new Set(state.negatedFilters);
  return NEGATABLE_FILTER_DIMENSIONS.filter(
    (dimension) => negated.has(dimension) && filterDimensionHasSelection(state, dimension),
  );
}

export const PROPERTY_VIEW_PREFIX = "property:";

export function propertyIdFromViewKey(key: string): string | null {
  return key.startsWith(PROPERTY_VIEW_PREFIX) ? key.slice(PROPERTY_VIEW_PREFIX.length) : null;
}

export type StaticSortField = Exclude<SortField, `property:${string}`>;
export type StaticIssueGrouping = Exclude<IssueGrouping, `property:${string}`>;

export const SORT_OPTIONS: { value: StaticSortField; label: string }[] = [
  { value: "position", label: "Manual" },
  { value: "status", label: "Status" },
  { value: "priority", label: "Priority" },
  { value: "start_date", label: "Start date" },
  { value: "due_date", label: "Due date" },
  { value: "created_at", label: "Created date" },
  { value: "updated_at", label: "Updated date" },
  { value: "title", label: "Title" },
];

export const GROUPING_OPTIONS: { value: StaticIssueGrouping; label: string }[] = [
  { value: "status", label: "Status" },
  { value: "assignee", label: "Assignee" },
  { value: "project", label: "Project" },
];

export const CARD_PROPERTY_OPTIONS: { key: keyof CardProperties; label: string }[] = [
  { key: "priority", label: "Priority" },
  { key: "description", label: "Description" },
  { key: "assignee", label: "Assignee" },
  { key: "startDate", label: "Start date" },
  { key: "dueDate", label: "Due date" },
  { key: "project", label: "Project" },
  { key: "labels", label: "Labels" },
  { key: "childProgress", label: "Sub-issue progress" },
  { key: "pullRequests", label: "Pull requests" },
];

export const DEFAULT_CARD_PROPERTIES: Readonly<CardProperties> = {
  priority: true,
  description: false,
  assignee: true,
  startDate: false,
  dueDate: true,
  project: true,
  childProgress: true,
  labels: false,
  pullRequests: false,
};

export const DEFAULT_HIDDEN_STATUSES: readonly IssueStatus[] = [
  "cancelled",
];

export function defaultSortDirection(field: SortField): SortDirection {
  return field === "created_at" || field === "updated_at" ? "desc" : "asc";
}

/** Only expose card controls that the active renderer can honor. */
export function cardPropertyOptionsForView(viewMode: ViewMode) {
  if (viewMode === "table" || viewMode === "gantt") return [];
  if (viewMode === "list") {
    return CARD_PROPERTY_OPTIONS.filter((option) => option.key !== "description");
  }
  return CARD_PROPERTY_OPTIONS;
}

export function sortOptionsForView(
  viewMode: ViewMode,
  grouping: IssueGrouping,
  listGrouping: ListGrouping = "status",
) {
  if (grouping !== "status" || (viewMode === "list" && listGrouping !== "status")) {
    return SORT_OPTIONS.filter((option) => option.value !== "position");
  }
  return SORT_OPTIONS;
}

/**
 * Manual order is one shared `issue.position` sequence per status column. It
 * has no honest meaning while another grouping is active — or in an ungrouped
 * list where rows from different statuses interleave: reordering there would
 * otherwise rewrite the status board behind the user's back. Keep this
 * invariant at every store boundary (actions and persisted-state hydration),
 * not only in the display menu.
 */
export function normalizeSortForGrouping(
  grouping: IssueGrouping,
  sortBy: SortField,
  sortDirection: SortDirection,
  viewMode: ViewMode = "board",
  listGrouping: ListGrouping = "status",
): Pick<IssueViewState, "sortBy" | "sortDirection"> {
  const disallowed =
    grouping !== "status" || (viewMode === "list" && listGrouping !== "status");
  return disallowed && sortBy === "position"
    ? { sortBy: "updated_at", sortDirection: "desc" }
    : { sortBy, sortDirection };
}

export interface IssueViewState {
  viewMode: ViewMode;
  /** Only drives status columns. Null follows the surface's own workflow. */
  columnWorkflowId: string | null;
  grouping: IssueGrouping;
  listGrouping: ListGrouping;
  /** Coarse assignee-type filter ("all" | "members" | "agents") on workspace
   *  and project surfaces. Saved views persist this in `scope_variant`. */
  assigneeTypeFilter: WorkspaceIssueActorKind;
  statusFilters: IssueStatus[];
  priorityFilters: IssuePriority[];
  assigneeFilters: ActorFilterValue[];
  includeNoAssignee: boolean;
  creatorFilters: ActorFilterValue[];
  projectFilters: string[];
  includeNoProject: boolean;
  /**
   * Lifecycle status of the parent project. Its own dimension next to
   * `projectFilters` (AND across the two, OR within): "show me everything in
   * the projects that are in progress" without naming them one by one. An
   * issue with no project never matches.
   */
  projectStatusFilters: ProjectStatus[];
  labelFilters: string[];
  relationFilters: IssueRelationFilter[];
  dueDateFilters: DueDateFilter[];
  /**
   * Dimensions whose selection is excluded instead of matched ("status is
   * not done"). The selection itself lives in the dimension's own field; an
   * entry here with nothing selected filters nothing.
   */
  negatedFilters: NegatableFilterDimension[];
  /**
   * Custom-property filters: definition id → selected values (checkbox
   * definitions use the pseudo-options "true"/"false"; scalars hold the
   * committed value as a bare string, or an operator object per
   * `PropertyFilterValue`, plus the "__none__" sentinel). Empty array = no
   * filter for that definition; matching is OR within a definition and AND
   * across definitions, mirroring the other filter groups.
   */
  propertyFilters: Record<string, PropertyFilterValue[]>;
  /**
   * Advanced mode: a rule tree that can "or" across dimensions. Non-null
   * means the surface is in advanced mode; entering moves the simple value
   * fields into the tree, so they sit empty while it is set. Custom-property
   * filters stay where they are and still apply.
   */
  advancedFilter: AdvancedFilterGroup | null;
  dateFilter: IssueDateFilter | null;
  // When true, the list only shows issues that currently have at least one
  // agent task in `running` status. Saved into views and persisted like the
  // other filters.
  agentRunningFilter: boolean;
  agentIdleFilter: boolean;
  // When true, the list only shows the viewer's unread issues (the sidebar's
  // unread dot). Saved into views; resolved per viewer.
  unreadFilter: boolean;
  sortBy: SortField;
  sortDirection: SortDirection;
  /** Last explicit direction per field, so switching fields is reversible. */
  sortDirections: Partial<Record<SortField, SortDirection>>;
  cardProperties: CardProperties;
  /** Custom property definition ids whose values render on board/list cards. */
  cardPropertyIds: string[];
  // When false, issues that have a parent (sub-issues) are hidden from the
  // board / list / swimlane so users can focus on top-level parent issues.
  // Purely a display filter — it never touches the parent/child relationship.
  showSubIssues: boolean;
  listCollapsedStatuses: IssueStatus[];
  /**
   * Board / list columns the user hid, as concrete status keys.
   *
   * Column visibility used to be expressed by writing the surviving statuses
   * into `statusFilters`, which stopped being correct once a category can hold
   * more than one status: hiding Backlog wrote the other 6 built-in keys and
   * so silently filtered out every CUSTOM status too. Display state and the
   * exact-key filter are different questions and now have different fields.
   * (MUL-6243)
   */
  hiddenStatuses: IssueStatus[];
  ganttZoom: GanttZoom;
  ganttShowCompleted: boolean;
  /** Active swimlane grouping dimension. */
  swimlaneGrouping: SwimlaneGrouping;
  /** Persisted lane order, keyed by grouping. Entries are raw lane ids
   *  (parent issue id, project id, or `<assigneeType>:<assigneeId>`). */
  swimlaneOrders: Record<SwimlaneGrouping, string[]>;
  /** Persisted collapsed lanes, keyed by grouping. Same id space as
   *  `swimlaneOrders`, plus the sentinel `"none"` for the pinned
   *  no-X lane and `"__orphans__"` for the parent-grouping fallback. */
  collapsedSwimlanes: Record<SwimlaneGrouping, string[]>;
  /** Ordered table columns. Title is mandatory and normalized to the front. */
  tableColumns: TableColumnConfig[];
  tableGrouping: TableGrouping;
  tableCollapsedGroups: string[];
  tableCollapsedParents: string[];
  tableHierarchy: boolean;
  tableCalculation: TableCalculation;
  setViewMode: (mode: ViewMode) => void;
  setGanttZoom: (zoom: GanttZoom) => void;
  toggleGanttShowCompleted: () => void;
  setGrouping: (grouping: IssueGrouping) => void;
  setColumnWorkflowId: (id: string | null) => void;
  setListGrouping: (listGrouping: ListGrouping) => void;
  setAssigneeTypeFilter: (value: WorkspaceIssueActorKind) => void;
  toggleStatusFilter: (status: IssueStatus) => void;
  togglePriorityFilter: (priority: IssuePriority) => void;
  toggleAssigneeFilter: (value: ActorFilterValue) => void;
  toggleNoAssignee: () => void;
  toggleCreatorFilter: (value: ActorFilterValue) => void;
  toggleProjectFilter: (projectId: string) => void;
  toggleNoProject: () => void;
  toggleProjectStatusFilter: (status: ProjectStatus) => void;
  toggleLabelFilter: (labelId: string) => void;
  toggleRelationFilter: (relation: IssueRelationFilter) => void;
  toggleDueDateFilter: (bucket: DueDateFilter) => void;
  setFilterNegated: (dimension: NegatableFilterDimension, negated: boolean) => void;
  togglePropertyFilter: (propertyId: string, optionId: string) => void;
  /** Replace a property's full filter value set (used by scalar value inputs
   *  for text/number/date/url, which build the array including "__none__"). */
  setPropertyFilterValues: (propertyId: string, optionIds: PropertyFilterValue[]) => void;
  setDateFilter: (filter: IssueDateFilter | null) => void;
  /** Replace the advanced tree; null leaves advanced mode without carrying
   *  anything back. */
  setAdvancedFilter: (filter: AdvancedFilterGroup | null) => void;
  /** Move the simple value filters into a tree and switch to advanced mode. */
  enterAdvancedFilter: () => void;
  /** Back to simple mode with the same filter. A no-op when the tree is
   *  something simple mode cannot say (`simpleFromAdvancedFilter`). */
  exitAdvancedFilter: () => void;
  toggleAgentRunningFilter: () => void;
  toggleAgentIdleFilter: () => void;
  toggleUnreadFilter: () => void;
  hideStatus: (status: IssueStatus) => void;
  showStatus: (status: IssueStatus) => void;
  clearFilters: () => void;
  /** Clear one filter dimension (a filter-bar chip). `property:<id>` clears
   *  that definition's entry only. Paired boolean flags (no-assignee /
   *  no-project) clear with their dimension. */
  clearFilterDimension: (dimension: FilterDimension) => void;
  /** Replace every filter field at once — how "reset inside a saved view"
   *  returns to the view's own conditions instead of to nothing. */
  resetFiltersTo: (snapshot: FilterSnapshot) => void;
  setSortBy: (field: SortField) => void;
  setSortDirection: (dir: SortDirection) => void;
  toggleCardProperty: (key: keyof CardProperties) => void;
  toggleCardPropertyId: (propertyId: string) => void;
  toggleShowSubIssues: () => void;
  toggleListCollapsed: (status: IssueStatus) => void;
  setSwimlaneGrouping: (grouping: SwimlaneGrouping) => void;
  /** Update the lane order for the currently active swimlane grouping. */
  setSwimlaneOrder: (order: string[]) => void;
  /** Toggle a lane key in the currently active swimlane grouping. */
  toggleSwimlaneCollapsed: (key: string) => void;
  toggleTableColumn: (key: TableColumnKey) => void;
  reorderTableColumn: (active: TableColumnKey, over: TableColumnKey) => void;
  setTableColumnWidth: (key: TableColumnKey, width?: number) => void;
  setTableGrouping: (grouping: TableGrouping) => void;
  toggleTableGroupCollapsed: (key: string) => void;
  toggleTableParentCollapsed: (issueId: string) => void;
  toggleTableHierarchy: () => void;
  setTableCalculation: (calculation: TableCalculation) => void;
}

export const viewStoreSlice = (set: StoreApi<IssueViewState>["setState"]): IssueViewState => ({
  viewMode: "board",
  columnWorkflowId: null,
  grouping: "status",
  listGrouping: "status",
  assigneeTypeFilter: "all",
  statusFilters: [],
  priorityFilters: [],
  assigneeFilters: [],
  includeNoAssignee: false,
  creatorFilters: [],
  projectFilters: [],
  includeNoProject: false,
  projectStatusFilters: [],
  labelFilters: [],
  relationFilters: [],
  dueDateFilters: [],
  negatedFilters: [],
  propertyFilters: {},
  advancedFilter: null,
  dateFilter: null,
  agentRunningFilter: false,
  agentIdleFilter: false,
  unreadFilter: false,
  sortBy: "updated_at",
  sortDirection: "desc",
  sortDirections: { updated_at: "desc" },
  cardProperties: { ...DEFAULT_CARD_PROPERTIES },
  cardPropertyIds: [],
  showSubIssues: true,
  listCollapsedStatuses: [],
  hiddenStatuses: [...DEFAULT_HIDDEN_STATUSES],
  ganttZoom: "week",
  ganttShowCompleted: false,
  swimlaneGrouping: "assignee",
  swimlaneOrders: { parent: [], project: [], assignee: [] },
  collapsedSwimlanes: { parent: [], project: [], assignee: [] },
  tableColumns: DEFAULT_TABLE_COLUMNS.map((column) => ({ ...column })),
  tableGrouping: "none",
  tableCollapsedGroups: [],
  tableCollapsedParents: [],
  tableHierarchy: true,
  tableCalculation: "none",

  setViewMode: (mode) =>
    set((state) => ({
      viewMode: mode,
      ...normalizeSortForGrouping(
        state.grouping,
        state.sortBy,
        state.sortDirection,
        mode,
        state.listGrouping,
      ),
    })),
  setGanttZoom: (zoom) => set({ ganttZoom: zoom }),
  toggleGanttShowCompleted: () =>
    set((state) => ({ ganttShowCompleted: !state.ganttShowCompleted })),
  setColumnWorkflowId: (id) => set({ columnWorkflowId: id }),
  setGrouping: (grouping) =>
    set((state) => ({
      grouping,
      ...normalizeSortForGrouping(
        grouping,
        state.sortBy,
        state.sortDirection,
        state.viewMode,
        state.listGrouping,
      ),
    })),
  setListGrouping: (listGrouping) =>
    set((state) => ({
      listGrouping,
      ...normalizeSortForGrouping(
        state.grouping,
        state.sortBy,
        state.sortDirection,
        state.viewMode,
        listGrouping,
      ),
    })),
  setAssigneeTypeFilter: (assigneeTypeFilter) => set({ assigneeTypeFilter }),
  toggleStatusFilter: (status) =>
    set((state) => ({
      statusFilters: state.statusFilters.includes(status)
        ? state.statusFilters.filter((s) => s !== status)
        : [...state.statusFilters, status],
    })),
  togglePriorityFilter: (priority) =>
    set((state) => ({
      priorityFilters: state.priorityFilters.includes(priority)
        ? state.priorityFilters.filter((p) => p !== priority)
        : [...state.priorityFilters, priority],
    })),
  toggleAssigneeFilter: (value) =>
    set((state) => {
      const exists = state.assigneeFilters.some(
        (f) => f.type === value.type && f.id === value.id,
      );
      return {
        assigneeFilters: exists
          ? state.assigneeFilters.filter(
              (f) => !(f.type === value.type && f.id === value.id),
            )
          : [...state.assigneeFilters, value],
      };
    }),
  toggleNoAssignee: () =>
    set((state) => ({ includeNoAssignee: !state.includeNoAssignee })),
  toggleCreatorFilter: (value) =>
    set((state) => {
      const exists = state.creatorFilters.some(
        (f) => f.type === value.type && f.id === value.id,
      );
      return {
        creatorFilters: exists
          ? state.creatorFilters.filter(
              (f) => !(f.type === value.type && f.id === value.id),
            )
          : [...state.creatorFilters, value],
      };
    }),
  toggleProjectFilter: (projectId) =>
    set((state) => ({
      projectFilters: state.projectFilters.includes(projectId)
        ? state.projectFilters.filter((id) => id !== projectId)
        : [...state.projectFilters, projectId],
    })),
  toggleNoProject: () =>
    set((state) => ({ includeNoProject: !state.includeNoProject })),
  toggleProjectStatusFilter: (status) =>
    set((state) => ({
      projectStatusFilters: state.projectStatusFilters.includes(status)
        ? state.projectStatusFilters.filter((s) => s !== status)
        : [...state.projectStatusFilters, status],
    })),
  toggleLabelFilter: (labelId) =>
    set((state) => ({
      labelFilters: state.labelFilters.includes(labelId)
        ? state.labelFilters.filter((id) => id !== labelId)
        : [...state.labelFilters, labelId],
    })),
  toggleRelationFilter: (relation) =>
    set((state) => ({
      relationFilters: state.relationFilters.includes(relation)
        ? state.relationFilters.filter((r) => r !== relation)
        : [...state.relationFilters, relation],
    })),
  toggleDueDateFilter: (bucket) =>
    set((state) => ({
      dueDateFilters: state.dueDateFilters.includes(bucket)
        ? state.dueDateFilters.filter((b) => b !== bucket)
        : [...state.dueDateFilters, bucket],
    })),
  setFilterNegated: (dimension, negated) =>
    set((state) => {
      if (state.negatedFilters.includes(dimension) === negated) return state;
      return {
        negatedFilters: negated
          ? [...state.negatedFilters, dimension]
          : state.negatedFilters.filter((d) => d !== dimension),
      };
    }),
  togglePropertyFilter: (propertyId, optionId) =>
    set((state) => {
      const current = state.propertyFilters[propertyId] ?? [];
      const next = current.includes(optionId)
        ? current.filter((id) => id !== optionId)
        : [...current, optionId];
      const propertyFilters = { ...state.propertyFilters };
      if (next.length === 0) delete propertyFilters[propertyId];
      else propertyFilters[propertyId] = next;
      return { propertyFilters };
    }),
  setPropertyFilterValues: (propertyId, optionIds) =>
    set((state) => {
      const propertyFilters = { ...state.propertyFilters };
      if (optionIds.length === 0) delete propertyFilters[propertyId];
      else propertyFilters[propertyId] = optionIds;
      return { propertyFilters };
    }),
  setDateFilter: (filter) => set({ dateFilter: filter }),
  setAdvancedFilter: (advancedFilter) => set({ advancedFilter }),
  enterAdvancedFilter: () =>
    set((state) =>
      state.advancedFilter
        ? state
        : {
            ...EMPTY_SIMPLE_FILTER_FIELDS,
            advancedFilter: advancedFilterFromSimple(state, effectiveNegatedFilters(state)),
          },
    ),
  exitAdvancedFilter: () =>
    set((state) => {
      if (!state.advancedFilter) return state;
      const simple = simpleFromAdvancedFilter(state.advancedFilter);
      return simple ? { ...simple, advancedFilter: null } : state;
    }),
  toggleAgentRunningFilter: () =>
    set((state) => ({ agentRunningFilter: !state.agentRunningFilter, agentIdleFilter: false })),
  toggleAgentIdleFilter: () =>
    set((state) => ({ agentIdleFilter: !state.agentIdleFilter, agentRunningFilter: false })),
  toggleUnreadFilter: () =>
    set((state) => ({ unreadFilter: !state.unreadFilter })),
  hideStatus: (status) =>
    set((state) =>
      state.hiddenStatuses.includes(status)
        ? state
        : { hiddenStatuses: [...state.hiddenStatuses, status] },
    ),
  showStatus: (status) =>
    set((state) => ({
      hiddenStatuses: state.hiddenStatuses.filter((key) => key !== status),
    })),
  clearFilters: () =>
    set({
      assigneeTypeFilter: "all",
      statusFilters: [],
      priorityFilters: [],
      assigneeFilters: [],
      includeNoAssignee: false,
      creatorFilters: [],
      projectFilters: [],
      includeNoProject: false,
      projectStatusFilters: [],
      labelFilters: [],
      relationFilters: [],
      dueDateFilters: [],
      negatedFilters: [],
      propertyFilters: {},
      advancedFilter: null,
      dateFilter: null,
      agentRunningFilter: false,
      agentIdleFilter: false,
      unreadFilter: false,
    }),
  resetFiltersTo: (snapshot) => set({ ...snapshot }),
  clearFilterDimension: (dimension) =>
    set((state) => {
      const negatedFilters = state.negatedFilters.filter((d) => d !== dimension);
      switch (dimension) {
        case "status":
          return { statusFilters: [], negatedFilters };
        case "priority":
          return { priorityFilters: [], negatedFilters };
        case "assignee":
          return { assigneeFilters: [], includeNoAssignee: false, negatedFilters };
        case "creator":
          return { creatorFilters: [], negatedFilters };
        case "project":
          return { projectFilters: [], includeNoProject: false, negatedFilters };
        case "projectStatus":
          return { projectStatusFilters: [], negatedFilters };
        case "label":
          return { labelFilters: [], negatedFilters };
        case "relation":
          return { relationFilters: [], negatedFilters };
        case "dueDate":
          return { dueDateFilters: [], negatedFilters };
        default: {
          const propertyId = propertyIdFromViewKey(dimension);
          if (!propertyId || !(propertyId in state.propertyFilters)) return state;
          const propertyFilters = { ...state.propertyFilters };
          delete propertyFilters[propertyId];
          return { propertyFilters };
        }
      }
    }),
  setSortBy: (field) =>
    set((state) => {
      const next = normalizeSortForGrouping(
        state.grouping,
        field,
        state.sortDirections[field] ?? defaultSortDirection(field),
        state.viewMode,
        state.listGrouping,
      );
      return {
        ...next,
        sortDirections: {
          ...state.sortDirections,
          [next.sortBy]: next.sortDirection,
        },
      };
    }),
  setSortDirection: (dir) =>
    set((state) => ({
      sortDirection: dir,
      sortDirections: { ...state.sortDirections, [state.sortBy]: dir },
    })),
  toggleCardProperty: (key) =>
    set((state) => ({
      cardProperties: {
        ...state.cardProperties,
        [key]: !state.cardProperties[key],
      },
    })),
  toggleCardPropertyId: (propertyId) =>
    set((state) => ({
      cardPropertyIds: state.cardPropertyIds.includes(propertyId)
        ? state.cardPropertyIds.filter((id) => id !== propertyId)
        : [...state.cardPropertyIds, propertyId],
    })),
  toggleShowSubIssues: () =>
    set((state) => ({ showSubIssues: !state.showSubIssues })),
  toggleListCollapsed: (status) =>
    set((state) => ({
      listCollapsedStatuses: state.listCollapsedStatuses.includes(status)
        ? state.listCollapsedStatuses.filter((s) => s !== status)
        : [...state.listCollapsedStatuses, status],
    })),
  setSwimlaneGrouping: (grouping) => set({ swimlaneGrouping: grouping }),
  setSwimlaneOrder: (order) =>
    set((state) => ({
      swimlaneOrders: { ...state.swimlaneOrders, [state.swimlaneGrouping]: order },
    })),
  toggleSwimlaneCollapsed: (key) =>
    set((state) => {
      const grouping = state.swimlaneGrouping;
      const current = state.collapsedSwimlanes[grouping];
      const next = current.includes(key)
        ? current.filter((k) => k !== key)
        : [...current, key];
      return {
        collapsedSwimlanes: { ...state.collapsedSwimlanes, [grouping]: next },
      };
    }),
  toggleTableColumn: (key) =>
    set((state) => {
      if (key === "title") return state;
      const exists = state.tableColumns.some((column) => column.key === key);
      return {
        tableColumns: exists
          ? state.tableColumns.filter((column) => column.key !== key)
          : [...state.tableColumns, { key }],
      };
    }),
  reorderTableColumn: (active, over) =>
    set((state) => {
      if (active === "title" || over === "title" || active === over) return state;
      const from = state.tableColumns.findIndex((column) => column.key === active);
      const to = state.tableColumns.findIndex((column) => column.key === over);
      if (from < 0 || to < 0) return state;
      const tableColumns = [...state.tableColumns];
      const [moved] = tableColumns.splice(from, 1);
      if (!moved) return state;
      tableColumns.splice(to, 0, moved);
      return { tableColumns };
    }),
  setTableColumnWidth: (key, width) =>
    set((state) => ({
      tableColumns: state.tableColumns.map((column) =>
        column.key === key
          ? { ...column, ...(width === undefined ? { width: undefined } : { width }) }
          : column,
      ),
    })),
  setTableGrouping: (tableGrouping) => set({ tableGrouping }),
  toggleTableGroupCollapsed: (key) =>
    set((state) => ({
      tableCollapsedGroups: state.tableCollapsedGroups.includes(key)
        ? state.tableCollapsedGroups.filter((item) => item !== key)
        : [...state.tableCollapsedGroups, key],
    })),
  toggleTableParentCollapsed: (issueId) =>
    set((state) => ({
      tableCollapsedParents: state.tableCollapsedParents.includes(issueId)
        ? state.tableCollapsedParents.filter((id) => id !== issueId)
        : [...state.tableCollapsedParents, issueId],
    })),
  toggleTableHierarchy: () =>
    set((state) => ({ tableHierarchy: !state.tableHierarchy })),
  setTableCalculation: (tableCalculation) => set({ tableCalculation }),
});

export const viewStorePersistOptions = (name: string) => ({
  name,
  storage: createJSONStorage(() => createWorkspaceAwareStorage(defaultStorage)),
  partialize: (state: IssueViewState) => ({
    viewMode: state.viewMode,
    columnWorkflowId: state.columnWorkflowId,
    grouping: state.grouping,
    listGrouping: state.listGrouping,
    assigneeTypeFilter: state.assigneeTypeFilter,
    statusFilters: state.statusFilters,
    priorityFilters: state.priorityFilters,
    assigneeFilters: state.assigneeFilters,
    includeNoAssignee: state.includeNoAssignee,
    creatorFilters: state.creatorFilters,
    projectFilters: state.projectFilters,
    includeNoProject: state.includeNoProject,
    projectStatusFilters: state.projectStatusFilters,
    labelFilters: state.labelFilters,
    relationFilters: state.relationFilters,
    dueDateFilters: state.dueDateFilters,
    negatedFilters: state.negatedFilters,
    propertyFilters: state.propertyFilters,
    advancedFilter: state.advancedFilter,
    agentRunningFilter: state.agentRunningFilter,
    agentIdleFilter: state.agentIdleFilter,
    unreadFilter: state.unreadFilter,
    dateFilter: state.dateFilter,
    sortBy: state.sortBy,
    sortDirection: state.sortDirection,
    sortDirections: state.sortDirections,
    cardProperties: state.cardProperties,
    cardPropertyIds: state.cardPropertyIds,
    showSubIssues: state.showSubIssues,
    listCollapsedStatuses: state.listCollapsedStatuses,
    hiddenStatuses: state.hiddenStatuses,
    ganttZoom: state.ganttZoom,
    ganttShowCompleted: state.ganttShowCompleted,
    swimlaneGrouping: state.swimlaneGrouping,
    swimlaneOrders: state.swimlaneOrders,
    collapsedSwimlanes: state.collapsedSwimlanes,
    tableColumns: state.tableColumns,
    tableGrouping: state.tableGrouping,
    tableCollapsedGroups: state.tableCollapsedGroups,
    tableCollapsedParents: state.tableCollapsedParents,
    tableHierarchy: state.tableHierarchy,
    tableCalculation: state.tableCalculation,
  }),
  // Default Zustand merge is shallow, so a persisted `cardProperties` snapshot
  // saved before a new toggle was introduced wins entirely and the new key is
  // missing — the dropdown switch then reads `undefined` and renders unchecked
  // even though defaults treat it as on. Deep-merge `cardProperties` so newly
  // added toggles inherit their default value for existing users.
  merge: mergeViewStatePersisted,
});

/**
 * Reusable persist `merge` for view-state stores. Generic over T so the same
 * deep-merge for `cardProperties` works for both the issues view store and
 * the my-issues view store (which extends IssueViewState).
 */
export function mergeViewStatePersisted<T extends IssueViewState>(
  persisted: unknown,
  current: T,
): T {
  const p = (persisted ?? {}) as Partial<T>;
  // Read the old category-named field once; new snapshots persist exact keys.
  const legacy = persisted as { hiddenStatusCategories?: unknown } | null;
  const statusesFromStorage = (value: unknown, fallback: IssueStatus[], legacyCategories = false) => {
    if (!Array.isArray(value)) return fallback;
    const aliases: Record<string, string[]> = {
      unstarted: ["backlog", "todo"],
      started: ["in_progress", "in_review", "blocked"],
      completed: ["done"],
      closed: ["cancelled"],
      canceled: ["cancelled"],
    };
    return [...new Set(value.flatMap((key) =>
      typeof key === "string" ? (legacyCategories ? aliases[key] ?? [key] : [key]) : [],
    ))];
  };
  // `collapsedSwimlanes` changed shape from `string[]` to
  // `Record<SwimlaneGrouping, string[]>`. A snapshot saved in the old
  // shape would otherwise overwrite the default record with an array
  // and crash on first read — fall back to the default when the
  // persisted value isn't a plain object.
  const isRecord = (v: unknown): v is Record<string, unknown> =>
    v !== null && typeof v === "object" && !Array.isArray(v);
  const persistedSortDirections = isRecord(p.sortDirections)
    ? Object.fromEntries(
        Object.entries(p.sortDirections).filter(
          (entry): entry is [string, SortDirection] =>
            entry[1] === "asc" || entry[1] === "desc",
        ),
      )
    : {};
  const persistedTableColumns = Array.isArray(p.tableColumns)
    ? p.tableColumns.filter(
        (column): column is TableColumnConfig =>
          !!column &&
          typeof column === "object" &&
          typeof (column as TableColumnConfig).key === "string",
      )
    : current.tableColumns;
  const dedupedTableColumns = Array.from(
    new Map(persistedTableColumns.map((column) => [column.key, column])).values(),
  ).filter((column) => column.key !== "title");
  const persistedTitle = persistedTableColumns.find(
    (column) => column.key === "title",
  );
  const merged = {
    ...current,
    ...p,
    columnWorkflowId: sanitizeColumnWorkflowId(p.columnWorkflowId),
    listGrouping:
      p.listGrouping === "none" || p.listGrouping === "status"
        ? p.listGrouping
        : current.listGrouping,
    hiddenStatuses: statusesFromStorage(p.hiddenStatuses ?? legacy?.hiddenStatusCategories, current.hiddenStatuses, p.hiddenStatuses === undefined),
    assigneeTypeFilter:
      p.assigneeTypeFilter === "members" ||
      p.assigneeTypeFilter === "agents" ||
      p.assigneeTypeFilter === "all"
        ? p.assigneeTypeFilter
        : current.assigneeTypeFilter,
    listCollapsedStatuses: statusesFromStorage(p.listCollapsedStatuses, current.listCollapsedStatuses, p.hiddenStatuses === undefined),
    cardProperties: {
      ...current.cardProperties,
      ...(p.cardProperties ?? {}),
    },
    sortDirections: {
      ...current.sortDirections,
      ...persistedSortDirections,
    },
    swimlaneOrders: isRecord(p.swimlaneOrders)
      ? { ...current.swimlaneOrders, ...p.swimlaneOrders }
      : current.swimlaneOrders,
    collapsedSwimlanes: isRecord(p.collapsedSwimlanes)
      ? { ...current.collapsedSwimlanes, ...p.collapsedSwimlanes }
      : current.collapsedSwimlanes,
    tableColumns: [
      persistedTitle ?? current.tableColumns[0] ?? { key: "title" },
      ...dedupedTableColumns,
    ],
    tableCollapsedGroups: Array.isArray(p.tableCollapsedGroups)
      ? p.tableCollapsedGroups
      : current.tableCollapsedGroups,
    tableCollapsedParents: Array.isArray(p.tableCollapsedParents)
      ? p.tableCollapsedParents
      : current.tableCollapsedParents,
    // A saved view is a server-owned blob and a persisted snapshot can be
    // hand-edited, so an unknown member can arrive here. It cannot be
    // represented: the backend rejects it with a 400 and the filter chip
    // resolves its dot through PROJECT_STATUS_CONFIG. Drop it, like
    // `baselineFromQuery` does on the read side.
    projectStatusFilters: Array.isArray(p.projectStatusFilters)
      ? p.projectStatusFilters.filter((status): status is ProjectStatus =>
          (PROJECT_STATUS_ORDER as readonly string[]).includes(status as string),
        )
      : current.projectStatusFilters,
    relationFilters: Array.isArray(p.relationFilters)
      ? p.relationFilters.filter((relation): relation is IssueRelationFilter =>
          (ISSUE_RELATION_FILTERS as readonly unknown[]).includes(relation),
        )
      : current.relationFilters,
    dueDateFilters: Array.isArray(p.dueDateFilters)
      ? [...new Set(p.dueDateFilters.filter((bucket): bucket is DueDateFilter =>
          (DUE_DATE_FILTERS as readonly unknown[]).includes(bucket),
        ))]
      : current.dueDateFilters,
    advancedFilter: p.advancedFilter === undefined
      ? current.advancedFilter
      : sanitizeAdvancedFilter(p.advancedFilter),
    agentRunningFilter: p.agentRunningFilter === undefined
      ? current.agentRunningFilter
      : p.agentRunningFilter === true,
    agentIdleFilter: (p.agentRunningFilter ?? current.agentRunningFilter) !== true &&
      (p.agentIdleFilter === undefined ? current.agentIdleFilter : p.agentIdleFilter === true),
    unreadFilter: p.unreadFilter === undefined
      ? current.unreadFilter
      : p.unreadFilter === true,
    dateFilter: p.dateFilter === undefined
      ? current.dateFilter
      : sanitizeIssueDateFilter(p.dateFilter),
    negatedFilters: Array.isArray(p.negatedFilters)
      ? [...new Set(p.negatedFilters.filter((dimension): dimension is NegatableFilterDimension =>
          (NEGATABLE_FILTER_DIMENSIONS as readonly unknown[]).includes(dimension),
        ))]
      : current.negatedFilters,
  };
  // Property filters are conditions in advanced mode; flat ones stored next to
  // a tree (by an earlier build) would otherwise filter without being shown.
  if (merged.advancedFilter && Object.keys(merged.propertyFilters ?? {}).length > 0) {
    const folded = foldPropertyFiltersIntoTree(merged.advancedFilter, merged.propertyFilters);
    if (folded) Object.assign(merged, { advancedFilter: folded, propertyFilters: {} });
  }
  return {
    ...merged,
    ...normalizeSortForGrouping(
      merged.grouping,
      merged.sortBy,
      merged.sortDirection,
      merged.viewMode,
      merged.listGrouping,
    ),
  };
}

/** Factory: creates a vanilla StoreApi for use with React Context. */
export function createIssueViewStore(persistKey: string): StoreApi<IssueViewState> {
  const store = createStore<IssueViewState>()(
    persist(viewStoreSlice, viewStorePersistOptions(persistKey))
  );
  registerForWorkspaceRehydration(() => store.persist.rehydrate());
  return store;
}

/** Factory: creates an ephemeral (non-persisted) vanilla StoreApi with initial overrides. */
export function createScopedIssueViewStore(
  overrides?: Partial<IssueViewState>,
): StoreApi<IssueViewState> {
  return createStore<IssueViewState>()((set) => ({
    ...viewStoreSlice(set),
    ...overrides,
  }));
}

/** Global singleton for the /issues page. */
export const useIssueViewStore = create<IssueViewState>()(
  persist(viewStoreSlice, viewStorePersistOptions("multica_issues_view"))
);

registerForWorkspaceRehydration(() => useIssueViewStore.persist.rehydrate());

/**
 * Clears the given view store's filters whenever the workspace id changes.
 *
 * URL-driven: wsId arrives from `useWorkspaceId()` (Context fed by the
 * `[workspaceSlug]` route). We track the previous id via ref so the first
 * render doesn't wipe persisted filters — clearing only fires on transitions
 * from one defined workspace to another.
 */
export function useClearFiltersOnWorkspaceChange(
  store: StoreApi<IssueViewState> | { getState: () => IssueViewState },
  wsId: string | undefined,
) {
  const prevIdRef = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (prevIdRef.current && wsId && wsId !== prevIdRef.current) {
      store.getState().clearFilters();
    }
    prevIdRef.current = wsId;
  }, [wsId, store]);
}

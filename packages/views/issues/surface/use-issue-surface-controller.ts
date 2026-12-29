"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { hashKey, keepPreviousData, useQuery } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import type {
  Issue,
  IssueStatus,
  IssueTableFacetSpec,
  IssueTableFacetsResponse,
  IssueTableGroupsRequest,
  IssueTableNegatableFilter,
  IssueTableQuerySpec,
  Project,
  WorkingAgentSummary,
} from "@multica/core/types";
import { agentTaskSnapshotOptions, workspaceWorkingAgentsOptions } from "@multica/core/agents/queries";
import { deriveIssueSurfaceActivity } from "./activity";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { workflowColumns } from "../utils/workflow-columns";
import { orderStatusesForList, statusFilterColumns, visibleStatusKeys } from "@multica/core/issues";
import { todayDateOnly } from "@multica/core/issues/date";
import { useIssueUnreadIds } from "@multica/core/issues/unread";
import {
  advancedFilterToTableQuery,
  advancedFilterUsesField,
  advancedFilterUsesValue,
  FILTER_DIMENSION_TABLE_FIELD,
  statusColumnFilter,
  propertyIdOfField,
  withoutAdvancedFilterConditions,
} from "@multica/core/issues/stores/filter-tree";
import type { IssueSortParam } from "@multica/core/issues/queries";
import { issueTableFacetsOptions } from "@multica/core/issues/queries";
import {
  buildIssueSurfaceQueryPlan,
  type IssueSurfaceQueryPlan,
} from "@multica/core/issues/surface/query-plan";
import {
  assigneeTypesForActorKind,
  type IssueScope,
  type WorkspaceIssueActorKind,
} from "@multica/core/issues/surface/scope";
import {
  combineFilterDependencies,
  filterDependencyState,
  statusCatalogSource,
  type FilterDependencyState,
} from "@multica/core/issues/surface/filter-dependency";
import type {
  IssueDateFilter,
  NegatableFilterDimension,
  SortField,
} from "@multica/core/issues/stores/view-store";
import { propertyListOptions } from "@multica/core/properties";
import {
  effectiveNegatedFilters,
  propertyIdFromViewKey,
} from "@multica/core/issues/stores/view-store";
import { issueDateFilterRange } from "@multica/core/issues/stores/date-filter";
import { useViewStore } from "@multica/core/issues/stores/view-store-context";
import { useAuthStore } from "@multica/core/auth";
import { agentListOptions, involvedSquadIdsOptions } from "@multica/core/workspace/queries";
import { subscribedIssueIdsOptions } from "@multica/core/issues/subscribed";
import { useShallow } from "zustand/react/shallow";
import type { IssueFilters, IssueRelationContext } from "../utils/filter";
import type { ChildProgress } from "../components/list-row";
import { IssueTableExportIntegrityError } from "../components/table-view-model";
import type { IssueSurfaceMode } from "./types";
import type { IssueSurfaceActions } from "./actions-context";
import {
  type IssueSurfaceSelection,
  useCreateIssueSurfaceSelection,
} from "./selection-context";
import type { IssueCreateDefaults } from "./types";
import {
  useIssueSurfaceActions,
  type MoveIssueUpdates,
} from "./use-issue-surface-actions";
import { useIssueSurfaceData } from "./use-issue-surface-data";
import { useWorkflowSwitch, type WorkflowSwitch } from "./use-workflow-switch";
import {
  useIssueStatusBranches,
  type IssueStatusPageState,
  type IssueStatusPagination,
} from "./use-issue-status-branches";
import { useIssueFlatList } from "./use-issue-flat-list";
import {
  useIssueGroupBranches,
  type IssueGroupBranches,
} from "./use-issue-group-branches";

/** Which filter's data failed, for the error state's copy. */
export type FilterDependencyKind = "status" | "working" | "unread" | "relation";

export interface FilterDependencyError {
  kind: FilterDependencyKind;
  retry: () => void;
}

interface UseIssueSurfaceControllerInput {
  scope: IssueScope;
  modes: IssueSurfaceMode[];
  createDefaults?: IssueCreateDefaults;
  search?: string;
}

export interface IssueSurfaceController {
  scopeKey: string;
  projectId?: string;
  createDefaults: IssueCreateDefaults;
  /** The view's workflow switch (MUL-12100): options, effective selection
   *  and setter. The header renders it in the title dropdown. */
  workflowSwitch: WorkflowSwitch;
  viewMode: IssueSurfaceMode;
  allowGantt: boolean;
  surfaceIssues: Issue[];
  projectIssues: Issue[];
  issues: Issue[];
  swimlaneIssues: Issue[];
  /** Agents currently working inside THIS surface, under the surface's active
   *  filters — the header chip's count, so clicking it leaves exactly these
   *  agents' rows (MUL-4884, MUL-5525). `undefined` means the projection has
   *  not resolved yet; the chip renders an indeterminate state rather than a
   *  number it cannot stand behind. */
  workingAgents: WorkingAgentSummary[] | undefined;
  filteredGanttIssues: Issue[];
  sort: IssueSortParam;
  ganttIssues: Issue[];
  visibleStatuses: IssueStatus[];
  /** Columns the viewer can show or hide from Display, in column order. */
  columnStatuses: IssueStatus[];
  /** Exact server counts plus cursor controls for List/status Board. */
  statusPagination?: IssueStatusPagination;
  /** Cursor controls for ungrouped List view (`listGrouping === "none"`). */
  flatPagination?: IssueStatusPageState;
  /** Exact group catalog plus independent row cursors for Assignee/Property
   * Board and compound Swimlane cells. */
  groupBranches?: IssueGroupBranches;
  activeFilters: Omit<IssueFilters, "statusFilters">;
  /** Any filter that `clearFilters()` would reset is on. Lets an empty surface
   *  say "your filters hid everything" instead of "there is nothing here". */
  hasActiveFilters: boolean;
  actions: IssueSurfaceActions;
  selection: IssueSurfaceSelection;
  childProgressMap: Map<string, ChildProgress>;
  projectMap: Map<string, Project> | undefined;
  resolveTableExportLookups: (needs: {
    projects: boolean;
    childProgress: boolean;
  }) => Promise<{
    projectMap: Map<string, Project>;
    childProgressMap: Map<string, ChildProgress>;
  }>;
  tableSearch: string;
  /** Canonical server-owned Table membership. */
  tableQuerySpec: IssueTableQuerySpec;
  /** Exact disjunctive counts for the active server-backed filter submenu. */
  tableFacetCounts?: IssueTableFacetsResponse;
  /** Whether scopedIssues is a complete client window for local count use. */
  facetCountsExact: boolean;
  /** Load one server facet when its filter submenu is opened. */
  setActiveTableFacet: (facet: IssueTableFacetSpec | null) => void;
  setTableSearch: (query: string) => void;
  exportTableIssues: () => Promise<Issue[]>;
  isLoading: boolean;
  /** See IssueSurfaceData.isRefreshing — placeholder-backed revalidation. */
  isRefreshing: boolean;
  isEmpty: boolean;
  /** Data an active filter needs failed to load, so the filter cannot be
   *  honoured. The surface shows a retryable error instead of rows. */
  filterDependencyError: FilterDependencyError | null;
  openCreateIssue: (defaults?: IssueCreateDefaults) => void;
  moveIssue: (
    issueId: string,
    updates: MoveIssueUpdates,
    onSettled?: () => void,
  ) => void;
}

function issueDateFilterToApiParams(filter: IssueDateFilter | null, today: string) {
  const range = filter ? issueDateFilterRange(filter, today) : null;
  if (!range) return {};
  return {
    date_field: range.field,
    date_start: range.start,
    date_end: range.end,
  };
}

function useDebouncedTableSearch(value: string, delayMs = 250) {
  const trimmed = value.trim();
  const [debouncedValue, setDebouncedValue] = useState(trimmed);

  useEffect(() => {
    if (!trimmed) {
      setDebouncedValue("");
      return;
    }
    const timer = window.setTimeout(() => setDebouncedValue(trimmed), delayMs);
    return () => window.clearTimeout(timer);
  }, [delayMs, trimmed]);

  return trimmed ? debouncedValue : "";
}

/** One shared reference for every un-settled list default in this hook.
 *
 * `const { data = [] } = useQuery(...)` allocates a new array on every render
 * for as long as the query has no data — which is the whole window right after
 * a workspace switch. Downstream that array is a memo dependency, so the empty
 * default alone was enough to rebuild the derived Sets, the table query spec,
 * and the branch query list once per render (MUL-5477). */
const EMPTY_LIST: never[] = [];

const TABLE_NEGATE_FIELD: Record<NegatableFilterDimension, IssueTableNegatableFilter> =
  FILTER_DIMENSION_TABLE_FIELD;

/**
 * Pin a derived value's identity to its CONTENT.
 *
 * `tableQuerySpec` is rebuilt from 17 dependencies, so any one of them losing
 * referential stability hands every consumer a new object even though the query
 * it describes is unchanged. Consumers use it as a memo dependency and, in the
 * Table's case, as the source of a `useQueries` list — so a new-but-equal spec
 * rebuilt that list on every render.
 *
 * Hashed with TanStack's own `hashKey` rather than `JSON.stringify` so this
 * agrees exactly with how the same spec is hashed into a `queryKey`: object
 * keys are sorted, so two specs that resolve to one query also resolve to one
 * identity here.
 */
function useStableByContent<T>(value: T): T {
  const contentKey = hashKey([value]);
  // eslint-disable-next-line react-hooks/exhaustive-deps -- identity follows the content hash, not the reference
  return useMemo(() => value, [contentKey]);
}

export function useIssueSurfaceController({
  scope,
  modes,
  createDefaults,
  search = "",
}: UseIssueSurfaceControllerInput): IssueSurfaceController {
  const wsId = useWorkspaceId();
  const storedAssigneeTypeFilter = useViewStore((s) => s.assigneeTypeFilter);
  const canFilterAssigneeType = scope.type === "workspace" || scope.type === "project";
  const assigneeTypeFilter: WorkspaceIssueActorKind = canFilterAssigneeType
    ? storedAssigneeTypeFilter
    : "all";
  const effectiveActorKind: WorkspaceIssueActorKind = canFilterAssigneeType
    ? scope.actorKind && scope.actorKind !== "all"
      ? scope.actorKind
      : assigneeTypeFilter
    : "all";
  const queryPlan = useMemo<IssueSurfaceQueryPlan>(() => {
    const base = buildIssueSurfaceQueryPlan(scope);
    const assigneeTypes = assigneeTypesForActorKind(effectiveActorKind);
    if (!assigneeTypes || base.queryFilter.assignee_types) return base;
    return {
      ...base,
      queryFilter: { ...base.queryFilter, assignee_types: assigneeTypes },
    };
  }, [effectiveActorKind, scope]);
  const scopeKey = queryPlan.scopeKey;
  const projectId = scope.type === "project" ? scope.projectId : undefined;

  const viewMode = useViewStore((s) => s.viewMode);
  const setViewMode = useViewStore((s) => s.setViewMode);
  const grouping = useViewStore((s) => s.grouping);
  const listGrouping = useViewStore((s) => s.listGrouping ?? "status");
  const sortBy = useViewStore((s) => s.sortBy);
  const sortDirection = useViewStore((s) => s.sortDirection);
  const dateFilter = useViewStore((s) => s.dateFilter);
  const statusFilters = useViewStore((s) => s.statusFilters);
  const priorityFilters = useViewStore((s) => s.priorityFilters);
  const assigneeFilters = useViewStore((s) => s.assigneeFilters);
  const includeNoAssignee = useViewStore((s) => s.includeNoAssignee);
  const creatorFilters = useViewStore((s) => s.creatorFilters);
  const projectFilters = useViewStore((s) => s.projectFilters);
  const includeNoProject = useViewStore((s) => s.includeNoProject);
  const projectStatusFilters = useViewStore((s) => s.projectStatusFilters);
  const labelFilters = useViewStore((s) => s.labelFilters);
  const storedRelationFilters = useViewStore((s) => s.relationFilters);
  const dueDateFilters = useViewStore((s) => s.dueDateFilters);
  const storedAdvancedFilter = useViewStore((s) => s.advancedFilter);
  const negatedFilters = useViewStore(useShallow(effectiveNegatedFilters));
  const propertyFilters = useViewStore((s) => s.propertyFilters);
  const agentRunningFilter = useViewStore((s) => s.agentRunningFilter);
  const agentIdleFilter = useViewStore((s) => s.agentIdleFilter);
  const unreadFilter = useViewStore((s) => s.unreadFilter);
  const showSubIssues = useViewStore((s) => s.showSubIssues);
  const ganttShowCompleted = useViewStore((s) => s.ganttShowCompleted);
  const cardProperties = useViewStore((s) => s.cardProperties);
  const swimlaneGrouping = useViewStore((s) => s.swimlaneGrouping);
  const tableColumns = useViewStore((s) => s.tableColumns);
  const tableGrouping = useViewStore((s) => s.tableGrouping);
  const listCollapsedStatuses = useViewStore((s) => s.listCollapsedStatuses);
  const hiddenStatusKeys = useViewStore((s) => s.hiddenStatuses);
  const catalog = useIssueStatuses(wsId);
  const statusNegated = negatedFilters.includes("status");
  const [tableSearch, setTableSearch] = useState("");
  // A "my issues" surface already scopes by relation; the menu hides the
  // dimension there, and a persisted value must not silently narrow it.
  const relationFilters = scope.type === "my" ? EMPTY_LIST : storedRelationFilters;
  // Active property catalog. Persisted view state can outlive definitions
  // (archive/delete): filters keyed by a non-active definition are stripped
  // before they reach the predicates, and a sort on a non-active definition
  // degrades to manual order — matching what the header already shows.
  const { data: workspaceProperties = EMPTY_LIST, isSuccess: catalogSettled } = useQuery(propertyListOptions(wsId));
  const activePropertyIds = useMemo(
    () => new Set(workspaceProperties.map((p) => p.id)),
    [workspaceProperties],
  );
  // The same rule for the rule tree, and a project surface already fixes the
  // project; conditions on a non-active property go like flat ones do.
  // Pruned: empty rows the panel is still editing filter nothing.
  const advancedFilter = useMemo(() => {
    const fixed: readonly string[] = [
      ...(scope.type === "my" ? ["relation"] : []),
      ...(scope.type === "project" ? ["project"] : []),
    ];
    return withoutAdvancedFilterConditions(storedAdvancedFilter, (condition) => {
      if (fixed.includes(condition.field)) return true;
      const propertyId = propertyIdOfField(condition.field);
      return propertyId !== null && catalogSettled && !activePropertyIds.has(propertyId);
    });
  }, [activePropertyIds, catalogSettled, scope.type, storedAdvancedFilter]);
  // Columns follow a status the tree requires as they follow the simple one.
  const columnStatus = useMemo(
    () => statusColumnFilter(statusFilters, statusNegated, advancedFilter, hiddenStatusKeys),
    [advancedFilter, hiddenStatusKeys, statusFilters, statusNegated],
  );
  // The workflow switch (MUL-12100): a project surface offers the project's
  // bindings in order, every other surface the whole workspace. The choice
  // persists per user per view and drives the columns, the status option
  // lists, and the `workflow_id` row filter.
  const storedWorkflowId = useViewStore((s) => s.workflowId);
  const setWorkflowId = useViewStore((s) => s.setWorkflowId);
  const workflowSwitch = useWorkflowSwitch(wsId, projectId, storedWorkflowId, setWorkflowId);
  const selectedWorkflow = workflowSwitch.selected;
  const selectedWorkflowId = selectedWorkflow?.id ?? null;
  const hasPositiveStatusFilter = columnStatus.statuses.length > 0 && !columnStatus.negated;
  // Columns follow the selected workflow; an explicit exact-key status filter
  // overrides the columns, as it overrides hidden ones.
  const columnWorkflow = hasPositiveStatusFilter ? null : selectedWorkflow;
  const advancedTableFilter = useMemo(
    () => advancedFilterToTableQuery(advancedFilter),
    [advancedFilter],
  );
  // Due-date buckets resolve against the viewer's calendar day. Sent only
  // when a bucket is in play, so other queries keep one cache key across
  // midnight.
  const usesDueDates =
    dueDateFilters.length > 0 || advancedFilterUsesField(advancedFilter, "dueDate");
  const today = usesDueDates ? todayDateOnly() : undefined;
  const userId = useAuthStore((s) => s.user?.id);
  // Each relation value reads only its own dependency, so a slow or failed
  // agent list never switches off "subscribed" (and vice versa).
  const usesMyAgents =
    relationFilters.includes("my_agents") ||
    advancedFilterUsesValue(advancedFilter, "relation", "my_agents");
  const usesSubscribed =
    relationFilters.includes("subscribed") ||
    advancedFilterUsesValue(advancedFilter, "relation", "subscribed");
  const agentsQuery = useQuery({
    ...agentListOptions(wsId),
    enabled: usesMyAgents,
  });
  const agents = agentsQuery.data;
  const involvedSquadIdsQuery = useQuery({
    ...involvedSquadIdsOptions(wsId),
    enabled: usesMyAgents,
  });
  const involvedSquadIds = involvedSquadIdsQuery.data;
  const subscribedIssueIdsQuery = useQuery({
    ...subscribedIssueIdsOptions(wsId),
    enabled: usesSubscribed,
  });
  const subscribedIssueIds = subscribedIssueIdsQuery.data;
  const relationSources = [
    usesMyAgents && agentsQuery,
    usesMyAgents && involvedSquadIdsQuery,
    usesSubscribed && subscribedIssueIdsQuery,
  ];
  const relationContext = useMemo<IssueRelationContext | undefined>(() => {
    if (!userId) return undefined;
    return {
      userId,
      ...(usesMyAgents && agents
        ? {
            myAgentIds: new Set(
              agents.filter((agent) => agent.owner_id === userId).map((agent) => agent.id),
            ),
          }
        : {}),
      ...(usesMyAgents && involvedSquadIds ? { mySquadIds: new Set(involvedSquadIds) } : {}),
      ...(usesSubscribed && subscribedIssueIds
        ? { subscribedIssueIds: new Set(subscribedIssueIds) }
        : {}),
    };
  }, [agents, involvedSquadIds, subscribedIssueIds, userId, usesMyAgents, usesSubscribed]);

  const allowedModes = useMemo(() => new Set<IssueSurfaceMode>(modes), [modes]);
  const fallbackMode = modes[0] ?? "list";
  const effectiveViewMode = allowedModes.has(viewMode as IssueSurfaceMode)
    ? (viewMode as IssueSurfaceMode)
    : fallbackMode;

  useEffect(() => {
    if (!allowedModes.has(viewMode as IssueSurfaceMode)) {
      setViewMode(fallbackMode);
    }
  }, [allowedModes, fallbackMode, setViewMode, viewMode]);

  const resolvedCreateDefaults = useMemo(
    () => ({
      ...queryPlan.createDefaults,
      ...createDefaults,
      // A new issue belongs to the view's selected workflow (MUL-12100).
      // The create dialog still checks it against the project the user picks
      // there and falls back to that project's default.
      ...(selectedWorkflowId ? { workflow_id: selectedWorkflowId } : {}),
    }),
    [createDefaults, queryPlan.createDefaults, selectedWorkflowId],
  );

  // A preset resolves against the viewer's current day, so its range moves
  // with the calendar; a custom range never does.
  const dateToday = todayDateOnly();
  const dateParams = useMemo(
    () => issueDateFilterToApiParams(dateFilter, dateToday),
    [dateFilter, dateToday],
  );
  const effectivePropertyFilters = useMemo(() => {
    // While the catalog is still loading (or errored), persisted filters are
    // passed through UNCHANGED: treating a cold catalog as confirmed-empty
    // would silently drop the user's filters on first paint (clean-room
    // review F6). Old servers 404 into a SETTLED empty catalog, so the
    // stripping below still protects that path.
    if (!catalogSettled) return propertyFilters;
    const entries = Object.entries(propertyFilters).filter(
      ([propertyId, selected]) => selected.length > 0 && activePropertyIds.has(propertyId),
    );
    if (entries.length === Object.keys(propertyFilters).length) return propertyFilters;
    return Object.fromEntries(entries);
  }, [activePropertyIds, catalogSettled, propertyFilters]);

  // Custom-property sorts and filters are served by the backend: the sort
  // param carries `property:<id>` (typed ORDER BY expression server-side)
  // and the window bag carries the property filter, so results are correct
  // across pagination — not just the loaded window. A sort pinned to a
  // non-active definition degrades to position order.
  const rawPropertySortId = propertyIdFromViewKey(sortBy);
  const propertySortId =
    rawPropertySortId && (!catalogSettled || activePropertyIds.has(rawPropertySortId))
      ? rawPropertySortId
      : null;
  const sort = useMemo<IssueSortParam>(() => {
    const sortBy_: IssueSortParam["sort_by"] = propertySortId
      ? `property:${propertySortId}`
      : rawPropertySortId
        ? "position"
        : (sortBy as Exclude<SortField, `property:${string}`>);
    return {
      sort_by: sortBy_,
      sort_direction: sortBy_ !== "position" ? sortDirection : undefined,
      ...dateParams,
      ...(Object.keys(effectivePropertyFilters).length > 0
        ? { properties: effectivePropertyFilters }
        : {}),
    };
  }, [dateParams, effectivePropertyFilters, propertySortId, rawPropertySortId, sortBy, sortDirection]);

  const groupingPropertyId = propertyIdFromViewKey(grouping);
  const activeGroupingProperty = groupingPropertyId
    ? workspaceProperties.find(
        (property) =>
          property.id === groupingPropertyId && property.type === "select",
      ) ?? null
    : null;
  const effectiveGrouping =
    groupingPropertyId && catalogSettled && !activeGroupingProperty
      ? "status"
      : grouping;
  const usesGantt = effectiveViewMode === "gantt" && !!projectId;
  const usesTable = effectiveViewMode === "table";
  const usesFlatList = effectiveViewMode === "list" && listGrouping === "none";
  const activeSearch = usesTable ? tableSearch : search;
  const debouncedActiveSearch = useDebouncedTableSearch(activeSearch);
  const usesServerStatusSurface =
    (effectiveViewMode === "list" && !usesFlatList) ||
    (effectiveViewMode === "board" && effectiveGrouping === "status");
  const usesServerGroupSurface =
    (effectiveViewMode === "board" && effectiveGrouping !== "status") ||
    effectiveViewMode === "swimlane";
  const usesServerFacets =
    usesTable || usesServerStatusSurface || usesServerGroupSurface || usesFlatList;
  const statusColumnsForFilters = useMemo(
    // Exclusion needs no category: it only removes the listed keys.
    () =>
      columnStatus.negated
        ? ({ state: "resolved", columns: new Set<IssueStatus>() } as const)
        : statusFilterColumns(columnStatus.statuses, catalog),
    [catalog, columnStatus],
  );
  /**
   * A custom-status filter is routed through the catalog, and status columns
   * come from it. Until it answers, fetching is suspended: with the filter
   * unresolved the visible column set falls back to ALL categories, so
   * fetching anyway would briefly show the UNFILTERED board to someone who
   * opened a saved `qa` view.
   */
  const statusDependency = filterDependencyState(
    statusColumnsForFilters.state !== "resolved" ||
      usesServerStatusSurface ||
      usesFlatList ||
      effectiveViewMode === "swimlane",
    [statusCatalogSource(catalog)],
  );
  const statusFilterUnresolved = statusDependency.unresolved;

  // Display preferences hide individual columns and workflows scope which
  // statuses belong to the surface; explicit positive status filters override
  // both. Grouped and ungrouped List share this pre-collapse visible set.
  const uncollapsedVisibleStatuses = useMemo<IssueStatus[]>(
    () =>
      workflowColumns(
        visibleStatusKeys(
          columnStatus.statuses,
          columnStatus.hiddenStatuses,
          catalog,
          columnStatus.negated,
        ),
        columnWorkflow,
      ),
    [catalog, columnStatus, columnWorkflow],
  );

  const serverStatuses = useMemo<IssueStatus[]>(
    () =>
      effectiveViewMode === "list"
        ? orderStatusesForList(uncollapsedVisibleStatuses, catalog.categoryOf).filter(
            (status) => !listCollapsedStatuses.includes(status),
          )
        : uncollapsedVisibleStatuses,
    [
      catalog.categoryOf,
      effectiveViewMode,
      listCollapsedStatuses,
      uncollapsedVisibleStatuses,
    ],
  );

  const projectFilterState = useMemo(
    () => ({
      projectFilters: scope.type === "project" ? [] : projectFilters,
      includeNoProject: scope.type === "project" ? false : includeNoProject,
    }),
    [includeNoProject, projectFilters, scope.type],
  );
  const { projectFilters: viewProjectFilters, includeNoProject: viewIncludeNoProject } =
    projectFilterState;

  // Exactly the filters `clearFilters()` resets, so an empty surface that
  // reports "filters hid everything" can always offer a button that fixes it.
  // Display toggles (show sub-issues) and per-surface search are deliberately
  // out: they have their own affordances and clearing filters would not undo
  // them.
  const hasActiveFilters =
    assigneeTypeFilter !== "all" ||
    statusFilters.length > 0 ||
    priorityFilters.length > 0 ||
    assigneeFilters.length > 0 ||
    includeNoAssignee ||
    creatorFilters.length > 0 ||
    viewProjectFilters.length > 0 ||
    viewIncludeNoProject ||
    projectStatusFilters.length > 0 ||
    labelFilters.length > 0 ||
    relationFilters.length > 0 ||
    dueDateFilters.length > 0 ||
    advancedFilter !== null ||
    Object.keys(effectivePropertyFilters).length > 0 ||
    dateFilter != null ||
    agentRunningFilter === true ||
    agentIdleFilter === true ||
    unreadFilter === true;

  const workingAgentMineRelation =
    scope.type === "my"
      ? scope.relation === "all"
        ? "any"
        : scope.relation
      : undefined;
  const workingAgentsProjection = useQuery({
    ...workspaceWorkingAgentsOptions(wsId, "issue", workingAgentMineRelation),
    // Ordinary surfaces get their chip count from the scoped facet. Only an
    // active working filter or Gantt's canvas count consumes the issue ids.
    enabled: usesGantt || agentRunningFilter,
  });
  const workspaceWorkingAgents = workingAgentsProjection.data ?? EMPTY_LIST;
  const idleTasksProjection = useQuery({
    ...agentTaskSnapshotOptions(wsId),
    enabled: agentIdleFilter,
  });
  const idleTasks = agentIdleFilter ? idleTasksProjection.data : undefined;
  const activeIssueIDs = useMemo(
    () => idleTasks === undefined
      ? undefined
      : new Set(deriveIssueSurfaceActivity(idleTasks).activityByIssueId.keys()),
    [idleTasks],
  );
  const workingDependency = combineFilterDependencies(
    filterDependencyState(agentRunningFilter, [workingAgentsProjection]),
    filterDependencyState(agentIdleFilter, [idleTasksProjection]),
  );
  const workingFilterUnresolved = workingDependency.unresolved;
  const workingIssueIDs = useMemo(() => {
    const issueIDs = new Set<string>();
    for (const agent of workspaceWorkingAgents) {
      for (const issueID of agent.issue_ids) issueIDs.add(issueID);
    }
    return issueIDs;
  }, [workspaceWorkingAgents]);

  // The unread filter matches the viewer's unread list. An issue read while
  // the filter is on stays in the set, so it keeps its place on screen (and
  // the query keeps its identity) until the filter turns off or the surface
  // unmounts; a newly unread issue grows the set and refetches.
  const unreadProjection = useIssueUnreadIds(wsId, unreadFilter);
  const unreadIssueList = unreadProjection.data;
  const unreadDependency = filterDependencyState(unreadFilter, [unreadProjection]);
  const unreadFilterUnresolved = unreadDependency.unresolved;
  const keptUnreadRef = useRef<Set<string>>(new Set());
  const unreadIssueIDs = useMemo<ReadonlySet<string>>(() => {
    if (!unreadFilter) {
      keptUnreadRef.current = new Set();
      return keptUnreadRef.current;
    }
    for (const issueID of unreadIssueList ?? EMPTY_LIST) keptUnreadRef.current.add(issueID);
    return new Set(keptUnreadRef.current);
  }, [unreadFilter, unreadIssueList]);
  const membershipUnresolved = workingFilterUnresolved || unreadFilterUnresolved;

  const derivedTableQuerySpec = useMemo<IssueTableQuerySpec>(() => {
    let queryScope: IssueTableQuerySpec["scope"];
    switch (scope.type) {
      case "workspace": {
        const assigneeTypes = assigneeTypesForActorKind(effectiveActorKind);
        queryScope = {
          kind: "workspace",
          ...(assigneeTypes ? { assignee_types: assigneeTypes } : {}),
        };
        break;
      }
      case "project": {
        const assigneeTypes = assigneeTypesForActorKind(effectiveActorKind);
        queryScope = {
          kind: "project",
          project_id: scope.projectId,
          ...(assigneeTypes ? { assignee_types: assigneeTypes } : {}),
        };
        break;
      }
      case "my":
        queryScope = {
          kind: "my",
          relation: scope.relation === "all" ? "any" : scope.relation,
        };
        break;
      case "actor":
        queryScope = {
          kind: scope.relation === "assigned" ? "assignee" : "creator",
          actor: { type: scope.actorType, id: scope.actorId },
        };
        break;
      case "team":
        throw new Error("Team issue scope is not supported by the Table query");
    }

    const date =
      dateParams.date_field && dateParams.date_start && dateParams.date_end
        ? {
            field: dateParams.date_field,
            start: dateParams.date_start,
            end: dateParams.date_end,
          }
        : undefined;
    const negate = negatedFilters
      .filter((dimension) =>
        // A project surface drops the project dimension; and on a "my"
        // surface the relation dimension (see `relationFilters`).
        dimension === "project"
          ? viewProjectFilters.length > 0 || viewIncludeNoProject
          : dimension === "relation"
            ? relationFilters.length > 0
            : true,
      )
      .map((dimension) => TABLE_NEGATE_FIELD[dimension]);
    return {
      scope: queryScope,
      filters: {
        ...(statusFilters.length > 0 ? { statuses: statusFilters } : {}),
        ...(priorityFilters.length > 0 ? { priorities: priorityFilters } : {}),
        ...(assigneeFilters.length > 0 ? { assignees: assigneeFilters } : {}),
        ...(includeNoAssignee ? { include_no_assignee: true } : {}),
        ...(creatorFilters.length > 0 ? { creators: creatorFilters } : {}),
        ...(viewProjectFilters.length > 0
          ? { project_ids: viewProjectFilters }
          : {}),
        ...(viewIncludeNoProject ? { include_no_project: true } : {}),
        ...(projectStatusFilters.length > 0
          ? { project_statuses: projectStatusFilters }
          : {}),
        ...(labelFilters.length > 0 ? { label_ids: labelFilters } : {}),
        ...(relationFilters.length > 0 ? { relations: relationFilters } : {}),
        ...(dueDateFilters.length > 0 ? { due_dates: dueDateFilters } : {}),
        ...(today ? { today } : {}),
        ...(negate.length > 0 ? { negate } : {}),
        ...(advancedTableFilter ? { advanced: advancedTableFilter } : {}),
        ...(Object.keys(effectivePropertyFilters).length > 0
          ? { properties: effectivePropertyFilters }
          : {}),
        ...(date ? { date } : {}),
        // Unknown membership must not create a temporary match-nothing query
        // key. Dependent fetches stay gated until the projection resolves.
        ...(agentRunningFilter && !workingFilterUnresolved
          ? { working_issue_ids: [...workingIssueIDs] }
          : {}),
        ...(agentIdleFilter ? { idle_only: true } : {}),
        ...(unreadFilter && !unreadFilterUnresolved
          ? { unread_issue_ids: [...unreadIssueIDs].sort() }
          : {}),
        include_sub_issues: showSubIssues,
        // Narrow to the view's selected workflow (MUL-12100): members of it,
        // plus the NULL rows whose project default resolves to it.
        ...(selectedWorkflowId ? { workflow_id: selectedWorkflowId } : {}),
      },
      ...(debouncedActiveSearch ? { search: debouncedActiveSearch } : {}),
      sort: {
        field: sort.sort_by ?? "position",
        direction: sort.sort_direction ?? "asc",
      },
    };
  }, [
    advancedTableFilter,
    agentRunningFilter,
    agentIdleFilter,
    assigneeFilters,
    creatorFilters,
    dateParams,
    debouncedActiveSearch,
    dueDateFilters,
    effectiveActorKind,
    effectivePropertyFilters,
    includeNoAssignee,
    labelFilters,
    negatedFilters,
    priorityFilters,
    projectStatusFilters,
    relationFilters,
    scope,
    selectedWorkflowId,
    showSubIssues,
    sort.sort_by,
    sort.sort_direction,
    statusFilters,
    today,
    unreadFilter,
    unreadFilterUnresolved,
    unreadIssueIDs,
    viewIncludeNoProject,
    viewProjectFilters,
    workingFilterUnresolved,
    workingIssueIDs,
  ]);
  // Every consumer below — the facet request, the status/group branch hooks and
  // the Table's own `useQueries` list — keys off this object's identity. Pin it
  // to the content so an unstable dependency upstream cannot rebuild all of
  // them for a query that did not change.
  const tableQuerySpec = useStableByContent(derivedTableQuerySpec);

  const [activeTableFacet, setActiveTableFacet] =
    useState<IssueTableFacetSpec | null>(null);
  const requestedFacets = useMemo<IssueTableFacetSpec[]>(() => {
    const facets: IssueTableFacetSpec[] = [];
    if (usesServerStatusSurface) facets.push({ kind: "status" });
    if (
      activeTableFacet &&
      !facets.some(
        (facet) =>
          facet.kind === activeTableFacet.kind &&
          (facet.kind !== "property" ||
            activeTableFacet.kind !== "property" ||
            facet.property_id === activeTableFacet.property_id),
      )
    ) {
      facets.push(activeTableFacet);
    }
    // The request shape remains total while disabled.
    return facets.length > 0 ? facets : [{ kind: "status" }];
  }, [activeTableFacet, usesServerStatusSurface]);
  const tableFacetRequest = useMemo(
    () => ({
      query: tableQuerySpec,
      facets: requestedFacets,
      // Status surfaces consume the facet total as their authoritative empty
      // state. Table rows/groups already own the displayed total.
      include_total: usesServerStatusSurface,
    }),
    [requestedFacets, tableQuerySpec, usesServerStatusSurface],
  );
  const tableFacetsQuery = useQuery({
    ...issueTableFacetsOptions(wsId, tableFacetRequest),
    placeholderData: keepPreviousData,
    // Counts are only visible inside one open filter submenu. Eagerly loading
    // every custom-property facet made a Table mount issue up to 47 SQL
    // statements and repeatedly scan the issue table after invalidation.
    enabled:
      !membershipUnresolved && (
        usesServerStatusSurface ||
        ((usesTable || usesServerGroupSurface || usesFlatList) && activeTableFacet !== null)
      ),
  });
  // Opening a submenu changes the requested counts, not the issue set.
  // Only trust a carried-over total from this workspace and query.
  const totalKey = useMemo(() => hashKey([wsId, tableQuerySpec]), [wsId, tableQuerySpec]);
  const lastTotalKey = useRef<string | null>(null);
  useEffect(() => {
    if (tableFacetsQuery.data && !tableFacetsQuery.isPlaceholderData) {
      lastTotalKey.current = usesServerStatusSurface ? totalKey : null;
    }
  }, [tableFacetsQuery.data, tableFacetsQuery.isPlaceholderData, totalKey, usesServerStatusSurface]);

  // The header chip's count, kept on its own query rather than folded into the
  // submenu facet request above. Two reasons: that request is deliberately
  // lazy (an always-on facet would re-enable it for Table/grouped surfaces on
  // mount), and this spec drops both activity filters so toggling the filter
  // does not change the query identity — the number must not flicker when you
  // click the very chip it labels.
  const workingAgentsQuerySpec = useMemo<IssueTableQuerySpec>(() => {
    if (!agentRunningFilter && !agentIdleFilter) return tableQuerySpec;
    const { working_issue_ids: _working, idle_only: _idle, ...filters } = tableQuerySpec.filters;
    return { ...tableQuerySpec, filters };
  }, [agentRunningFilter, agentIdleFilter, tableQuerySpec]);
  const workingAgentsFacetRequest = useMemo(
    () => ({
      query: workingAgentsQuerySpec,
      facets: [{ kind: "working_agents" } as const],
      include_total: false,
    }),
    [workingAgentsQuerySpec],
  );
  const workingAgentsFacetQuery = useQuery({
    ...issueTableFacetsOptions(wsId, workingAgentsFacetRequest),
    placeholderData: keepPreviousData,
    // Gantt owns its own count: its canvas projection is client-side and not
    // expressible as a Table query spec, so a facet answer would over-count.
    //
    // The actor panel (member / agent detail) renders no agents-working chip at
    // all, so nothing would read the answer; its filter menu toggles
    // `agentRunningFilter` through the issue ids above, not this count. Skip
    // the aggregation rather than pay for it on every panel mount. Adding the
    // chip to that header means dropping this clause.
    enabled: !usesGantt && scope.type !== "actor",
  });
  const facetWorkingAgents = useMemo<WorkingAgentSummary[] | undefined>(() => {
    const facet = workingAgentsFacetQuery.data?.facets.find(
      (candidate) => candidate.kind === "working_agents",
    );
    // A backend without this facet (older deploy) answers with an error or a
    // response that omits it. Stay indeterminate instead of claiming zero.
    if (!facet) return undefined;
    return facet.values.map((value) => ({
      id: value.key,
      running_task_count: value.count,
    }));
  }, [workingAgentsFacetQuery.data]);
  useEffect(() => {
    if (!usesServerFacets) setActiveTableFacet(null);
  }, [usesServerFacets]);
  const requestActiveTableFacet = useCallback(
    (facet: IssueTableFacetSpec | null) => {
      setActiveTableFacet(usesServerFacets ? facet : null);
    },
    [usesServerFacets],
  );
  // Ungrouped List shares the exact pre-collapse visible status set (workflow
  // scoping, hidden statuses, and explicit positive/negated status filters)
  // applied server-side before pagination so toggling grouping never changes
  // which issues belong to the list.
  const flatVisibleStatuses = usesFlatList ? uncollapsedVisibleStatuses : EMPTY_LIST;
  const derivedFlatListQuerySpec = useMemo<IssueTableQuerySpec>(() => {
    if (!usesFlatList || flatVisibleStatuses.length === 0) return tableQuerySpec;
    const existingNegate = tableQuerySpec.filters.negate ?? [];
    const otherNegate = existingNegate.filter((field) => field !== "statuses");
    const { negate: _negate, ...restFilters } = tableQuerySpec.filters;
    return {
      ...tableQuerySpec,
      filters: {
        ...restFilters,
        statuses: flatVisibleStatuses,
        ...(otherNegate.length > 0 ? { negate: otherNegate } : {}),
      },
    };
  }, [flatVisibleStatuses, tableQuerySpec, usesFlatList]);
  const flatListQuerySpec = useStableByContent(derivedFlatListQuerySpec);

  const serverStatusBranches = useIssueStatusBranches({
    wsId,
    query: tableQuerySpec,
    statuses: serverStatuses,
    facets: tableFacetsQuery.data,
    facetsUpdatedAt: tableFacetsQuery.dataUpdatedAt,
    facetsPending: tableFacetsQuery.isPending,
    facetsPlaceholder: tableFacetsQuery.isPlaceholderData && lastTotalKey.current !== totalKey,
    facetsFetching: tableFacetsQuery.isFetching,
    relocateLiveStatusPatches: effectiveViewMode === "list",
    enabled: usesServerStatusSurface && !statusFilterUnresolved && !membershipUnresolved,
  });
  const flatListBranches = useIssueFlatList({
    wsId,
    query: flatListQuerySpec,
    allowedStatuses: flatVisibleStatuses,
    enabled: usesFlatList && !statusFilterUnresolved && !membershipUnresolved,
  });
  const serverGroupSpec = useMemo<IssueTableGroupsRequest["group"]>(() => {
    if (effectiveViewMode === "swimlane") {
      return {
        kind: "compound",
        primary: swimlaneGrouping,
        secondary: "status",
        secondary_values: serverStatuses,
      };
    }
    if (effectiveGrouping === "project") return { kind: "project" };
    const propertyId = propertyIdFromViewKey(effectiveGrouping);
    if (propertyId) {
      return {
        kind: "property",
        property_id: propertyId,
        include_empty: true,
      };
    }
    return { kind: "assignee" };
  }, [
    effectiveGrouping,
    effectiveViewMode,
    serverStatuses,
    swimlaneGrouping,
  ]);
  const serverGroupQuery = useMemo<IssueTableQuerySpec>(() => {
    if (effectiveViewMode !== "swimlane") return tableQuerySpec;
    // Status is the secondary axis here: its columns already apply it.
    const { statuses: _statuses, negate, ...filters } = tableQuerySpec.filters;
    const otherNegate = negate?.filter((field) => field !== "statuses") ?? [];
    return {
      ...tableQuerySpec,
      filters: { ...filters, ...(otherNegate.length > 0 ? { negate: otherNegate } : {}) },
    };
  }, [effectiveViewMode, tableQuerySpec]);
  const serverGroupBranches = useIssueGroupBranches({
    wsId,
    query: serverGroupQuery,
    group: serverGroupSpec,
    secondaryValues:
      effectiveViewMode === "swimlane" ? serverStatuses : undefined,
    observeEmptyBranches:
      effectiveViewMode === "swimlane" ||
      (effectiveViewMode === "board" && activeGroupingProperty !== null),
    enabled: usesServerGroupSurface && !statusFilterUnresolved && !membershipUnresolved,
  });

  // Selection is only meaningful within the current membership window: batch
  // actions act on selected ids while export/common-field consumers intersect
  // with visible rows, so a selection that survives a membership change lets
  // "1 selected" mean different sets to different consumers (round-2 review
  // P1#2). Reset whenever any membership-affecting input changes. Sort is
  // excluded on purpose — reordering does not change membership. The live
  // running set is also excluded: while the agents-working filter is on, a
  // task finishing should not wipe the user's selection mid-action.
  const membershipKey = useMemo(
    () =>
      JSON.stringify([
        effectiveActorKind,
        statusFilters,
        priorityFilters,
        assigneeFilters,
        includeNoAssignee,
        creatorFilters,
        viewProjectFilters,
        viewIncludeNoProject,
        projectStatusFilters,
        labelFilters,
        relationFilters,
        dueDateFilters,
        advancedTableFilter,
        today,
        negatedFilters,
        effectivePropertyFilters,
        agentRunningFilter,
        agentIdleFilter,
        unreadFilter,
        showSubIssues,
        dateParams,
        debouncedActiveSearch,
        flatVisibleStatuses,
        selectedWorkflowId,
      ]),
    [
      advancedTableFilter,
      agentRunningFilter,
      agentIdleFilter,
      unreadFilter,
      assigneeFilters,
      creatorFilters,
      dateParams,
      debouncedActiveSearch,
      dueDateFilters,
      effectiveActorKind,
      effectivePropertyFilters,
      flatVisibleStatuses,
      includeNoAssignee,
      labelFilters,
      negatedFilters,
      priorityFilters,
      projectStatusFilters,
      relationFilters,
      selectedWorkflowId,
      showSubIssues,
      statusFilters,
      today,
      viewIncludeNoProject,
      viewProjectFilters,
    ],
  );
  const selection = useCreateIssueSurfaceSelection(
    scopeKey,
    `${scopeKey}:${effectiveViewMode}:${membershipKey}`,
  );

  const data = useIssueSurfaceData({
    wsId,
    queryPlan,
    projectId,
    usesGantt,
    usesTable,
    serverStatusBranches,
    flatListBranches,
    serverGroupBranches,
    ganttShowCompleted,
    selectedWorkflowId,
    assigneeTypeFilter: effectiveActorKind,
    statusFilters,
    hiddenStatusKeys,
    statusDependency,
    priorityFilters,
    assigneeFilters,
    includeNoAssignee,
    agentRunningFilter,
    unreadFilter,
    agentIdleFilter,
    activeIssueIDs,
    creatorFilters,
    projectFilters: viewProjectFilters,
    includeNoProject: viewIncludeNoProject,
    projectStatusFilters,
    labelFilters,
    relationFilters,
    relationContext,
    relationSources,
    dueDateFilters,
    advancedFilter,
    today,
    negatedFilters,
    propertyFilters: effectivePropertyFilters,
    workingIssueIDs,
    unreadIssueIDs,
    showSubIssues,
    loadProjects:
      // The client-side project-status predicate (Gantt / swimlane extras)
      // cannot be evaluated without the catalog, so the filter itself has to
      // pull it in.
      projectStatusFilters.length > 0 ||
      advancedFilterUsesField(advancedFilter, "projectStatus") ||
      cardProperties.project ||
      (usesTable && tableColumns.some((column) => column.key === "project")) ||
      // Project group headers resolve their title through the projects query,
      // so grouping by project has to load it even when no card/column shows
      // the project itself.
      (usesTable && tableGrouping === "project") ||
      (effectiveViewMode === "board" && effectiveGrouping === "project") ||
      (effectiveViewMode === "swimlane" && swimlaneGrouping === "project"),
  });

  // Gantt draws a client-materialized canvas, so its chip counts the agents
  // holding those canvas rows. Every other view mode takes the server facet.
  const workingAgents = useMemo<WorkingAgentSummary[] | undefined>(() => {
    if (!usesGantt) return facetWorkingAgents;
    const rows = data.ganttWorkingScopeIssues;
    if (!rows || workingAgentsProjection.data === undefined) return undefined;
    const visible = new Set(rows.map((issue) => issue.id));
    const summaries: WorkingAgentSummary[] = [];
    for (const agent of workspaceWorkingAgents) {
      const running = agent.issue_ids.filter((id) => visible.has(id)).length;
      if (running > 0) {
        summaries.push({ id: agent.id, running_task_count: running });
      }
    }
    return summaries;
  }, [
    data.ganttWorkingScopeIssues,
    facetWorkingAgents,
    usesGantt,
    workspaceWorkingAgents,
    workingAgentsProjection.data,
  ]);

  const exportTableIssues = useCallback(async () => {
    const issues: Issue[] = [];
    const seenIssueIds = new Set<string>();
    const seenCursors = new Set<string>();
    let fingerprint: string | null = null;
    let expectedTotal: number | null = null;
    let cursor: string | null = null;
    do {
      if (cursor !== null) {
        if (seenCursors.has(cursor)) throw new IssueTableExportIntegrityError();
        seenCursors.add(cursor);
      }
      const page = await api.listIssueTableRows({
        query: tableQuerySpec,
        group: { kind: "none" },
        group_key: null,
        hierarchy: { enabled: false },
        parent_id: null,
        page: { limit: 100, cursor },
      });
      // parseWithFallback deliberately protects interactive views from schema
      // drift with an empty response. Export must fail closed instead: an empty
      // fingerprint is the fallback sentinel and must never create a truncated
      // CSV that looks successful.
      if (!page.query_fingerprint) throw new IssueTableExportIntegrityError();
      fingerprint ??= page.query_fingerprint;
      if (cursor === null) expectedTotal = page.total;
      if (
        page.query_fingerprint !== fingerprint ||
        page.group_key !== null ||
        page.parent_id !== null
      ) {
        throw new IssueTableExportIntegrityError();
      }
      for (const row of page.rows) {
        if (seenIssueIds.has(row.issue.id)) {
          throw new IssueTableExportIntegrityError();
        }
        seenIssueIds.add(row.issue.id);
        issues.push(row.issue);
      }
      cursor = page.next_cursor;
    } while (cursor);
    if (issues.length !== (expectedTotal ?? 0)) {
      throw new IssueTableExportIntegrityError();
    }
    return issues;
  }, [tableQuerySpec]);

  const { actions, openCreateIssue, moveIssue } = useIssueSurfaceActions({
    createDefaults: resolvedCreateDefaults,
  });

  const {
    ganttWorkingScopeIssues: _ganttWorkingScope,
    projectCatalogDependency,
    relationDependency,
    ...surfaceData
  } = data;
  // In the order the surface reports them when several fail at once.
  const dependencies: [FilterDependencyKind, FilterDependencyState][] = [
    ["status", combineFilterDependencies(statusDependency, projectCatalogDependency)],
    ["working", workingDependency],
    ["unread", unreadDependency],
    ["relation", relationDependency],
  ];
  const failedDependency = dependencies.find(([, state]) => state.error);

  return {
    scopeKey,
    projectId,
    createDefaults: resolvedCreateDefaults,
    workflowSwitch,
    viewMode: effectiveViewMode,
    allowGantt: allowedModes.has("gantt") && !!projectId,
    ...surfaceData,
    isLoading: data.isLoading || workingDependency.pending || unreadDependency.pending,
    workingAgents,
    hasActiveFilters,
    statusPagination: usesServerStatusSurface
      ? data.statusPagination
      : undefined,
    flatPagination: usesFlatList
      ? flatListBranches.pagination
      : undefined,
    groupBranches: usesServerGroupSurface
      ? serverGroupBranches
      : undefined,
    // Keep TableView mounted for an empty search result so its local search
    // control remains available to refine or clear the query. Include the
    // debounced value as well to avoid a brief empty-screen flash while a
    // cleared query is waiting to re-fetch the unsearched window.
    isEmpty:
      !membershipUnresolved &&
      data.isEmpty &&
      activeSearch.trim() === debouncedActiveSearch &&
      !(usesTable && (tableSearch.trim() || debouncedActiveSearch)),
    filterDependencyError: failedDependency
      ? { kind: failedDependency[0], retry: failedDependency[1].retry }
      : null,
    sort,
    actions,
    selection,
    tableSearch,
    tableQuerySpec,
    tableFacetCounts:
      usesServerStatusSurface ||
      ((usesTable || usesServerGroupSurface || usesFlatList) && activeTableFacet !== null)
        ? tableFacetsQuery.data
        : undefined,
    facetCountsExact:
      !usesTable && !usesServerStatusSurface && !usesServerGroupSurface && !usesFlatList,
    setActiveTableFacet: requestActiveTableFacet,
    setTableSearch,
    openCreateIssue,
    moveIssue,
    exportTableIssues,
  };
}

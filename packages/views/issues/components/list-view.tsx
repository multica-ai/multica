"use client";

import { orderStatusesForList } from "@multica/core/issues";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { useWorkspaceId } from "@multica/core/hooks";

import { ListAnchorContext, useListAnchor } from "./list-anchor";
import { Fragment, memo, useContext, useState, useCallback, useMemo, useEffect, useRef } from "react";
import { AnimatePresence } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { Plus } from "@multica/ui/icons";
import {
  Accordion,
  AccordionHeader,
  AccordionItem,
  AccordionPanel,
  AccordionTrigger,
} from "@multica/ui/components/ui/accordion";
import {
  DndContext,
  DragOverlay,
  useDroppable,
  useSensor,
  useSensors,
  type DragStartEvent,
  type DragEndEvent,
  type DragOverEvent,
} from "@dnd-kit/core";
import { SortableContext, verticalListSortingStrategy, arrayMove } from "@dnd-kit/sortable";
import { Virtuoso } from "react-virtuoso";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import type { Issue, IssueStatus, Project } from "@multica/core/types";
import { useViewStore } from "@multica/core/issues/stores/view-store-context";
import { StatusHeading } from "./status-heading";
import { ListReplyProvider } from "./list-reply-indicator";
import { ListRow, DraggableListRow, rowParity, type ChildProgress } from "./list-row";
import { useDragSettle } from "./use-drag-settle";
import { createIssueDropAnimation, ISSUE_DRAG_OVERLAY_CLASS } from "./drag-drop-animation";
import { ListLoadMoreFooter } from "./list-load-more-footer";
import {
  AnimatedListRow,
  AnimatedStatusGroup,
  LIST_VIRTUALIZE_THRESHOLD,
  listRowMotionKey,
  selectPlainAnimatedStatuses,
  useListLiveMotion,
  type ListRowArrivalMark,
} from "./list-motion";
import { useT } from "../../i18n";
import {
  type DragMoveUpdates,
  makeKanbanCollision,
  statusGroupId,
  buildColumns,
  computePosition,
  findColumn,
  getMoveAnchors,
  insertIdByPosition,
  issueMatchesGroup,
  getMoveUpdates,
  IssueCardPointerSensor,
} from "../utils/drag-utils";
import type { BoardColumnGroup } from "./board-column";
import { useIssuePeekActions } from "../surface/peek-context";
import type { IssueCreateDefaults } from "../surface/types";
import type {
  IssueStatusPageState,
  IssueStatusPagination,
} from "../surface/use-issue-status-branches";
import { VirtuosoSeed, VIRTUOSO_SEED_COUNT } from "../../common/virtuoso-seed";
import { DeferredTooltip } from "../../common/deferred-tooltip";
import { useRestoredScrollRef } from "../../platform";
import { toast } from "sonner";

// The seed must use the same CSS height as ListRow before scroll restoration
// runs at ref-attach. Virtuoso receives the seed's resolved pixel height below.
const LIST_ROW_HEIGHT = "var(--issue-row-height)";

// Cap per-section loading placeholders so huge collapsed groups stay lightweight
// while typical groups reserve their exact row height without jumping on load.
const LIST_BRANCH_SKELETON_MAX = 10;

// Viewport-bounded collapse/expand curtain for large/paginated virtualized
// groups: size the curtain and closing preview snapshot from the actual visible
// scroll container height (+ 1 row buffer) so the next status group always
// moves past the fold before `data-settled` releases to `height: auto`, while
// capping preview DOM rows so very tall/unbounded viewports stay lightweight.
const VIRTUAL_GROUP_DEFAULT_ROW_HEIGHT = 36;
const VIRTUAL_GROUP_MIN_PREVIEW_ROWS = 12;
const VIRTUAL_GROUP_MAX_PREVIEW_ROWS = 60;
const VIRTUAL_GROUP_DEFAULT_VIEWPORT_HEIGHT = 720;

function computeVirtualGroupCurtain(
  viewportHeight: number,
  rowHeight: number | undefined,
): { previewRows: number; maxTransitionHeight: string } {
  const effectiveRowHeight =
    rowHeight && rowHeight > 0 ? rowHeight : VIRTUAL_GROUP_DEFAULT_ROW_HEIGHT;
  const fallbackViewport =
    typeof window !== "undefined" && window.innerHeight > 0
      ? window.innerHeight
      : VIRTUAL_GROUP_DEFAULT_VIEWPORT_HEIGHT;
  const effectiveViewport = viewportHeight > 0 ? viewportHeight : fallbackViewport;
  const previewRows = Math.min(
    VIRTUAL_GROUP_MAX_PREVIEW_ROWS,
    Math.max(
      VIRTUAL_GROUP_MIN_PREVIEW_ROWS,
      Math.ceil(effectiveViewport / effectiveRowHeight) + 1,
    ),
  );
  return {
    previewRows,
    maxTransitionHeight: `${Math.ceil(previewRows * effectiveRowHeight)}px`,
  };
}

const EMPTY_PROGRESS_MAP = new Map<string, ChildProgress>();
const EMPTY_IDS: string[] = [];
const EMPTY_STATUS_PAGE: IssueStatusPageState = {
  total: 0, loaded: 0, hasMore: false, isLoading: false,
  isFetching: false, isError: false, loadMore: () => {}, retry: () => {},
};

function DisclosureCaret({
  expanded,
  muted = false,
}: {
  expanded: boolean;
  muted?: boolean;
}) {
  return (
    <svg
      viewBox="0 0 10 10"
      data-slot="issue-group-caret"
      aria-hidden="true"
      className={`size-2.5 shrink-0 transition-transform duration-200 ease-ui-out motion-reduce:transition-none ${
        expanded ? "rotate-90" : ""
      } ${muted ? "text-faint-foreground" : "text-muted-foreground"}`}
      fill="currentColor"
    >
      <path d="M3.2 2.1a.6.6 0 0 1 .93-.5l3.6 2.4a.6.6 0 0 1 0 1l-3.6 2.4a.6.6 0 0 1-.93-.5V2.1Z" />
    </svg>
  );
}

function buildListGroups(visibleStatuses: IssueStatus[]): BoardColumnGroup[] {
  return visibleStatuses.map((status) => ({
    id: statusGroupId(status),
    title: status,
    status,
    createData: { status: status },
  }));
}

interface ListViewProps {
  issues: Issue[];
  visibleStatuses: IssueStatus[];
  childProgressMap?: Map<string, ChildProgress>;
  projectMap?: Map<string, Project>;
  statusPagination?: IssueStatusPagination;
  flatPagination?: IssueStatusPageState;
  projectId?: string;
  compact?: boolean;
  querySignature?: string;
  isRefreshing?: boolean;
  onMoveIssue?: (issueId: string, updates: DragMoveUpdates, onSettled?: () => void) => void;
  onCreateIssue?: (defaults: IssueCreateDefaults) => void;
}

const EMPTY_STATUS_PAGINATION = {} as IssueStatusPagination;

function useListScrollerProps(issues: Issue[], compact: boolean) {
  // Rows share a workspace prefix and tabular digits. Size against the longest
  // loaded identifier across groups, even when its row is outside the viewport.
  const sample = useMemo(() => {
    let longest = "";
    for (const { identifier } of issues) {
      if (identifier.length > longest.length) longest = identifier;
    }
    return longest;
  }, [issues]);

  return {
    className: compact
      ? "flex-1 min-h-0 overflow-y-auto [scrollbar-gutter:stable] pb-20 pt-2 @container/workbench-list"
      : "flex-1 min-h-0 overflow-y-auto scrollbar-gutter-panel pb-4 pt-2",
    style: { "--issue-identifier-sample": JSON.stringify(sample) } as React.CSSProperties,
  };
}

function FlatListView({
  issues,
  childProgressMap = EMPTY_PROGRESS_MAP,
  projectMap,
  flatPagination = EMPTY_STATUS_PAGE,
  projectId,
  compact = false,
}: Pick<
  ListViewProps,
  "issues" | "childProgressMap" | "projectMap" | "flatPagination" | "projectId" | "compact"
>) {
  const { t } = useT("issues");
  const peek = useIssuePeekActions();

  useEffect(() => {
    peek?.publishColumns([issues.map((issue) => issue.id)]);
  }, [peek, issues]);
  useEffect(() => () => peek?.publishColumns(null), [peek]);

  const [scrollEl, setScrollEl] = useState<HTMLDivElement | null>(null);
  const [rowHeight, setRowHeight] = useState<number>();
  const restoreScrollRef = useRestoredScrollRef("list");

  const attachScroller = useCallback(
    (el: HTMLDivElement | null) => {
      const row = el?.querySelector<HTMLElement>('[data-slot="issue-list-row"]');
      const height = row ? Number.parseFloat(getComputedStyle(row).height) : 0;
      setRowHeight(height > 0 ? height : undefined);
      setScrollEl(el);
      restoreScrollRef(el);
    },
    [restoreScrollRef],
  );

  const listComponents = useMemo(
    () => ({
      Footer: () => (
        <ListLoadMoreFooter
          hasMore={flatPagination.hasMore}
          isLoading={flatPagination.isLoading || flatPagination.isFetching}
          total={flatPagination.total}
          onLoadMore={flatPagination.loadMore}
          isError={flatPagination.isError}
          onRetry={flatPagination.retry}
        />
      ),
    }),
    [flatPagination],
  );

  const computeItemKey = useCallback((_index: number, issue: Issue) => issue.id, []);
  const itemContent = useCallback(
    (index: number, issue: Issue) => (
      <ListRow
        issue={issue}
        parity={rowParity(index)}
        childProgress={childProgressMap.get(issue.id)}
        project={
          issue.project_id && issue.project_id !== projectId
            ? projectMap?.get(issue.project_id)
            : undefined
        }
        hideProjectSlot={!!projectId}
        compact={compact}
      />
    ),
    [childProgressMap, compact, projectId, projectMap],
  );

  const scrollerProps = useListScrollerProps(issues, compact);

  const usePlainRows =
    !flatPagination.hasMore && issues.length <= LIST_VIRTUALIZE_THRESHOLD;

  const content =
    issues.length === 0 && flatPagination.isError ? (
      <ListLoadMoreFooter
        hasMore={flatPagination.hasMore}
        isLoading={flatPagination.isLoading || flatPagination.isFetching}
        total={flatPagination.total}
        onLoadMore={flatPagination.loadMore}
        isError
        onRetry={flatPagination.retry}
        errorLabel={t(($) => $.detail.section_load_failed_retry)}
      />
    ) : issues.length === 0 && !flatPagination.isLoading ? (
      <p className="py-6 text-center text-caption text-muted-foreground">
        {t(($) => $.list.empty_status)}
      </p>
    ) : usePlainRows ? (
      <>
        {issues.map((issue, index) => (
          <Fragment key={issue.id}>{itemContent(index, issue)}</Fragment>
        ))}
        <ListLoadMoreFooter
          hasMore={flatPagination.hasMore}
          isLoading={flatPagination.isLoading || flatPagination.isFetching}
          total={flatPagination.total}
          onLoadMore={flatPagination.loadMore}
          isError={flatPagination.isError}
          onRetry={flatPagination.retry}
        />
      </>
    ) : scrollEl ? (
      <Virtuoso
        customScrollParent={scrollEl}
        data={issues}
        computeItemKey={computeItemKey}
        initialItemCount={Math.min(issues.length, VIRTUOSO_SEED_COUNT)}
        // During the seed handoff Virtuoso briefly renders just its first
        // window without spacers. Preserve the rows' CSS minimum so the
        // browser cannot clamp a restored offset. Compact rows can grow.
        style={{ minHeight: `calc(${issues.length} * ${LIST_ROW_HEIGHT})` }}
        defaultItemHeight={rowHeight}
        increaseViewportBy={{ top: 400, bottom: 400 }}
        components={listComponents}
        itemContent={itemContent}
      />
    ) : (
      <VirtuosoSeed
        data={issues}
        itemContent={itemContent}
        computeItemKey={computeItemKey}
        estimatedItemHeight={LIST_ROW_HEIGHT}
      />
    );

  return (
    <div
      ref={attachScroller}
      data-tab-scroll-root="list"
      data-slot="issue-flat-list"
      {...scrollerProps}
    >
      {content}
    </div>
  );
}

function ListViewImpl(props: ListViewProps) {
  const listGrouping = useViewStore((s) => s.listGrouping ?? "status");
  return (
    <ListReplyProvider>
      {listGrouping === "none" ? (
        <FlatListView
          issues={props.issues}
          childProgressMap={props.childProgressMap}
          projectMap={props.projectMap}
          flatPagination={props.flatPagination}
          projectId={props.projectId}
          compact={props.compact}
        />
      ) : (
        <GroupedListView {...props} />
      )}
    </ListReplyProvider>
  );
}

function GroupedListView({
  issues,
  visibleStatuses,
  childProgressMap = EMPTY_PROGRESS_MAP,
  projectMap,
  statusPagination = EMPTY_STATUS_PAGINATION,
  projectId,
  compact = false,
  querySignature = "default",
  isRefreshing = false,
  onMoveIssue,
  onCreateIssue,
}: ListViewProps) {
  const reducedMotion = useReducedMotion();
  const listCollapsedStatuses = useViewStore(
    (s) => s.listCollapsedStatuses
  );
  const toggleListCollapsed = useViewStore(
    (s) => s.toggleListCollapsed
  );
  const sortBy = useViewStore((s) => s.sortBy);
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const catalog = useIssueStatuses(wsId);

  const disableSorting = sortBy !== "position";

  const orderedVisibleStatuses = useMemo(
    () => orderStatusesForList(visibleStatuses, catalog.categoryOf),
    [visibleStatuses, catalog],
  );

  const expandedStatuses = useMemo(
    () =>
      orderedVisibleStatuses.filter(
        (s) => !listCollapsedStatuses.includes(s)
      ),
    [orderedVisibleStatuses, listCollapsedStatuses]
  );

  const dragEnabled = !!onMoveIssue;

  // Side peek steps through the list top to bottom, skipping collapsed groups.
  const peek = useIssuePeekActions();

  const groups = useMemo(
    () => buildListGroups(orderedVisibleStatuses),
    [orderedVisibleStatuses],
  );
  const groupIds = useMemo(
    () => new Set(groups.map((g) => g.id)),
    [groups],
  );
  const groupMap = useMemo(
    () => new Map(groups.map((g) => [g.id, g])),
    [groups],
  );

  // --- Drag state ---
  const [activeIssue, setActiveIssue] = useState<Issue | null>(null);
  const skipDropAnimationRef = useRef(false);
  const dropAnimation = useMemo(() => createIssueDropAnimation(skipDropAnimationRef), []);
  // Shared drag/settle primitive (see use-drag-settle) — derives columns
  // synchronously from `issues` between drags so newly-expanded status groups
  // never lag a frame behind `issues` and flash empty.
  const derivedColumns = useMemo(
    () => buildColumns(issues, groups, "status"),
    [issues, groups],
  );
  const {
    columns,
    setColumns,
    clearColumns,
    beginDrag,
    columnsRef,
    isDraggingRef,
    isSettlingRef,
    recentlyMovedRef,
    beginSettle,
  } = useDragSettle(derivedColumns);

  const issueMap = useMemo(() => {
    const map = new Map<string, Issue>();
    for (const issue of issues) map.set(issue.id, issue);
    return map;
  }, [issues]);

  const issueMapRef = useRef(issueMap);
  if (!isDraggingRef.current && !isSettlingRef.current) {
    issueMapRef.current = issueMap;
  }

  useEffect(() => {
    peek?.publishColumns([
      expandedStatuses.flatMap((status) => columns[statusGroupId(status)] ?? EMPTY_IDS),
    ]);
  }, [peek, expandedStatuses, columns]);
  useEffect(() => () => peek?.publishColumns(null), [peek]);

  const collisionDetection = useMemo(
    () => makeKanbanCollision(groupIds),
    [groupIds],
  );

  const sensors = useSensors(
    useSensor(IssueCardPointerSensor, {
      activationConstraint: { distance: 5 },
    })
  );

  const handleDragStart = useCallback(
    (event: DragStartEvent) => {
      skipDropAnimationRef.current = false;
      beginDrag();
      const issue = issueMapRef.current.get(event.active.id as string) ?? null;
      setActiveIssue(issue);
    },
    [beginDrag],
  );

  const handleDragOver = useCallback(
    (event: DragOverEvent) => {
      const { active, over } = event;
      if (!over || recentlyMovedRef.current) return;

      const activeId = active.id as string;
      const overId = over.id as string;

      setColumns((prev) => {
        const activeCol = findColumn(prev, activeId, groupIds);
        const overCol = findColumn(prev, overId, groupIds);
        if (!activeCol || !overCol || activeCol === overCol) return prev;
        const targetStatus = groups.find((group) => group.id === overCol)?.status;
        if (targetStatus && catalog.entryOf(targetStatus)?.archived_at) return prev;

        if (sortBy !== "position") return prev;

        recentlyMovedRef.current = true;
        const oldIds = prev[activeCol]!.filter((id) => id !== activeId);
        const newIds = [...prev[overCol]!];
        const overIndex = newIds.indexOf(overId);
        const insertIndex = overIndex >= 0 ? overIndex : newIds.length;
        newIds.splice(insertIndex, 0, activeId);
        return { ...prev, [activeCol]: oldIds, [overCol]: newIds };
      });
    },
    [groupIds, groups, catalog, sortBy, recentlyMovedRef, setColumns],
  );

  const handleDragEnd = useCallback(
    (event: DragEndEvent) => {
      const { active, over } = event;
      isDraggingRef.current = false;
      setActiveIssue(null);

      const resetColumns = () => {
        skipDropAnimationRef.current = true;
        clearColumns();
      };

      if (!over || !onMoveIssue) {
        resetColumns();
        return;
      }

      const activeId = active.id as string;
      const overId = over.id as string;

      const cols = columnsRef.current;
      const activeCol = findColumn(cols, activeId, groupIds);
      const overCol = findColumn(cols, overId, groupIds);
      if (!activeCol || !overCol) {
        resetColumns();
        return;
      }

      let finalColumns = cols;
      if (activeCol === overCol && sortBy === "position") {
        const ids = cols[activeCol]!;
        const oldIndex = ids.indexOf(activeId);
        const newIndex = ids.indexOf(overId);
        if (oldIndex !== -1 && newIndex !== -1 && oldIndex !== newIndex) {
          const reordered = arrayMove(ids, oldIndex, newIndex);
          finalColumns = { ...cols, [activeCol]: reordered };
          setColumns(finalColumns);
        }
      }

      const finalCol = sortBy === "position"
        ? findColumn(finalColumns, activeId, groupIds)
        : overCol;
      if (!finalCol) {
        resetColumns();
        return;
      }
      const finalGroup = groupMap.get(finalCol);
      if (!finalGroup) {
        resetColumns();
        return;
      }

      const map = issueMapRef.current;
      if (finalGroup.status && map.get(activeId)?.status !== finalGroup.status && catalog.entryOf(finalGroup.status)?.archived_at) {
        resetColumns();
        return;
      }

      if (sortBy !== "position") {
        const currentIssue = map.get(activeId);
        if (!currentIssue || issueMatchesGroup(currentIssue, finalGroup)) {
          resetColumns();
          if (activeId !== overId) {
            toast.info(t(($) => $.board.manual_reorder_hint), {
              id: "issue-manual-reorder-hint",
            });
          }
          return;
        }
        // Optimistically move the row into the target group *now*. Without this
        // the sortBy != "position" branch never touched local columns on drop,
        // so the row sat in its origin group for the whole request and only
        // jumped across when the mutation settled — the same "snaps back, then
        // moves" glitch the board view had. Placement mirrors the cache
        // (insertIdByPosition) so the settle rebuild is a visual no-op.
        const targetIds = insertIdByPosition(
          (cols[finalCol] ?? []).filter((id) => id !== activeId),
          activeId,
          currentIssue.position,
          map,
        );
        setColumns((prev) => {
          const fromIds = (prev[activeCol] ?? []).filter((cid) => cid !== activeId);
          return { ...prev, [activeCol]: fromIds, [finalCol]: targetIds };
        });
        onMoveIssue(
          activeId,
          {
            ...getMoveUpdates(finalGroup, currentIssue.position, currentIssue),
            ...getMoveAnchors(targetIds, activeId),
          },
          beginSettle(),
        );
        return;
      }

      const finalIds = finalColumns[finalCol]!;
      const newPosition = computePosition(finalIds, activeId, map);
      const currentIssue = map.get(activeId);

      if (
        currentIssue &&
        issueMatchesGroup(currentIssue, finalGroup) &&
        currentIssue.position === newPosition
      ) {
        clearColumns();
        return;
      }

      // beginSettle() holds the settle lock until the mutation settles so a
      // failed position move reverts instead of stranding the row at the drop target.
      onMoveIssue(
        activeId,
        {
          ...getMoveUpdates(finalGroup, newPosition, currentIssue),
          ...getMoveAnchors(finalIds, activeId),
        },
        beginSettle(),
      );
    },
    [onMoveIssue, groupIds, groupMap, sortBy, beginSettle, clearColumns, setColumns, columnsRef, isDraggingRef, catalog, t],
  );

  // dnd-kit fires onDragCancel — never onDragEnd — when an active drag is
  // aborted: pointercancel, window resize, tab hide, or Escape. Touch browsers
  // hit that path constantly, because a scroll gesture that starts on a row
  // moves past the 5px activation distance and *then* the browser takes the
  // gesture over for native scrolling and cancels the pointer. Without this
  // handler `isDraggingRef` stayed true for the rest of the session, which
  // froze the column mirror against cache updates and — because the accordion's
  // onValueChange is guarded by the same ref — made tapping a status header a
  // no-op, so groups could no longer be collapsed at all (MUL-6240).
  const handleDragCancel = useCallback(() => {
    skipDropAnimationRef.current = true;
    isDraggingRef.current = false;
    setActiveIssue(null);
    clearColumns();
  }, [clearColumns, isDraggingRef]);

  // The single scroll container is shared by every status panel's Virtuoso as
  // its customScrollParent, so a callback ref hands the element to the panels
  // once it mounts. Keeping one scroller (rather than one per panel) preserves
  // the current sticky-header + cross-section scroll behavior; only the rows
  // inside each expanded panel virtualize.
  const [scrollEl, setScrollEl] = useState<HTMLDivElement | null>(null);
  const [rowHeight, setRowHeight] = useState<number>();
  const [viewportHeight, setViewportHeight] = useState<number>(0);
  // Pull-based scroll restoration (MUL-4741): assign the saved offset when
  // the shared scroller attaches — the per-status seeds plus their estimate
  // spacers give it a truthful height on the first commit.
  const anchor = useContext(ListAnchorContext);
  const restoreScrollRef = useRestoredScrollRef("list", { disabled: !!anchor });
  const locate = useCallback((id: string) => {
    for (const status of orderedVisibleStatuses) {
      const index = columns[statusGroupId(status)]?.indexOf(id) ?? -1;
      if (index >= 0) return { status, index };
    }
    return undefined;
  }, [columns, orderedVisibleStatuses]);
  useListAnchor(scrollEl, anchor, locate);
  useEffect(() => {
    if (!scrollEl) return;
    const syncViewport = () => {
      const next = Math.ceil(scrollEl.clientHeight);
      if (next > 0) setViewportHeight((prev) => (prev === next ? prev : next));
    };
    syncViewport();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(syncViewport);
    observer.observe(scrollEl);
    return () => observer.disconnect();
  }, [scrollEl]);
  const attachScroller = useCallback(
    (el: HTMLDivElement | null) => {
      const row = el?.querySelector<HTMLElement>('[data-slot="issue-list-row"]');
      // Read the rendered height, not parseFloat of the custom property: the
      // source token may be a rem/calc length. With no seed rows, let Virtuoso
      // measure its first item when a group is expanded or data arrives.
      const height = row ? Number.parseFloat(getComputedStyle(row).height) : 0;
      setRowHeight(height > 0 ? height : undefined);
      const clientHeight = el ? Math.ceil(el.clientHeight) : 0;
      if (clientHeight > 0) setViewportHeight(clientHeight);
      setScrollEl(el);
      restoreScrollRef(el);
    },
    [restoreScrollRef],
  );
  const virtualCurtain = useMemo(
    () => computeVirtualGroupCurtain(viewportHeight, rowHeight),
    [viewportHeight, rowHeight],
  );

  const prevRenderedStatusesRef = useRef<Set<IssueStatus>>(new Set());

  const renderedStatuses = useMemo(
    () =>
      compact
        ? orderedVisibleStatuses.filter((status) => {
            const ids = columns[statusGroupId(status)] ?? EMPTY_IDS;
            const page = statusPagination[status] ?? EMPTY_STATUS_PAGE;
            const isCollapsed = listCollapsedStatuses.includes(status);
            // When a brand-new 0→1 expanded group's facet arrives a few ms
            // before its row page, wait for the row instead of mounting an
            // empty group header first.
            const awaitingFirstRow =
              !isCollapsed &&
              ids.length === 0 &&
              (page.isLoading || page.isFetching) &&
              !page.isError &&
              prevRenderedStatusesRef.current.size > 0 &&
              !prevRenderedStatusesRef.current.has(status);
            if (awaitingFirstRow) return false;
            // Collapsed list branches intentionally skip row fetches (`ids` is
            // empty), while server facets keep `page.total` authoritative.
            return page.total > 0 || ids.length > 0 || page.isLoading || page.isError;
          })
        : orderedVisibleStatuses,
    [compact, orderedVisibleStatuses, columns, statusPagination, listCollapsedStatuses],
  );

  useEffect(() => {
    prevRenderedStatusesRef.current = new Set(renderedStatuses);
  }, [renderedStatuses]);

  const expandedRenderedStatuses = useMemo(
    () =>
      renderedStatuses.filter((s) => !listCollapsedStatuses.includes(s)),
    [renderedStatuses, listCollapsedStatuses],
  );

  const plainAnimatedStatuses = useMemo(
    () =>
      selectPlainAnimatedStatuses(
        renderedStatuses,
        expandedRenderedStatuses,
        columns,
        statusPagination,
      ),
    [renderedStatuses, expandedRenderedStatuses, columns, statusPagination],
  );

  const motionState = useListLiveMotion({
    querySignature,
    isRefreshing,
    renderedStatuses,
    expandedStatuses: expandedRenderedStatuses,
    columns,
    statusPagination,
    dragSuppress: activeIssue !== null || isSettlingRef.current,
    reducedMotion,
  });

  const allowGroupExitRef = useRef(false);
  allowGroupExitRef.current = motionState.allowExit;

  const renderGroupItem = (status: IssueStatus) => {
    const isExpanded = expandedRenderedStatuses.includes(status);
    const usePlainRows = plainAnimatedStatuses.has(status);
    const allowRowExit =
      motionState.allowExit && !motionState.suppressedRowExitStatuses.has(status);
    return (
      <StatusAccordionItem
        status={status}
        issueIds={columns[statusGroupId(status)] ?? EMPTY_IDS}
        issueMap={issueMapRef.current}
        childProgressMap={childProgressMap}
        projectMap={projectMap}
        page={statusPagination[status] ?? EMPTY_STATUS_PAGE}
        projectId={projectId}
        compact={compact}
        onCreateIssue={onCreateIssue}
        dragEnabled={dragEnabled}
        isExpanded={isExpanded}
        disableSorting={disableSorting}
        scrollParent={scrollEl}
        rowHeight={rowHeight}
        virtualPreviewRows={virtualCurtain.previewRows}
        virtualMaxTransitionHeight={virtualCurtain.maxTransitionHeight}
        usePlainRows={usePlainRows}
        reducedMotion={reducedMotion}
        allowRowExit={allowRowExit}
        enterRowKeys={motionState.enterRowKeys}
        enterEmptyState={motionState.enterEmptyStatuses.has(status)}
        arrivalMarks={motionState.arrivalMarks}
      />
    );
  };

  const renderedStatusSet = useMemo(
    () => new Set(renderedStatuses),
    [renderedStatuses],
  );

  const content = (
    <>
      <Accordion
        multiple
        className="space-y-1.5"
        value={expandedRenderedStatuses}
        onValueChange={(value: string[]) => {
          if (isDraggingRef.current) return;
          for (const status of renderedStatuses) {
            const wasExpanded = expandedRenderedStatuses.includes(status);
            const isExpanded = value.includes(status);
            if (wasExpanded !== isExpanded) {
              toggleListCollapsed(status as IssueStatus);
            }
          }
        }}
      >
        {reducedMotion ? (
          renderedStatuses.map((status) => (
            <Fragment key={status}>{renderGroupItem(status)}</Fragment>
          ))
        ) : (
          // One AnimatePresence slot per canonical status preserves status
          // ordering during simultaneous 1→0 / 0→1 compact transitions (a
          // single AnimatePresence reconciles exiting siblings by old array
          // index, which can splice a lower exiting group above a middle group).
          orderedVisibleStatuses.map((status) => (
            <AnimatePresence key={status} initial={false}>
              {renderedStatusSet.has(status) ? (
                <AnimatedStatusGroup
                  key={status}
                  enterAnimated={motionState.enterGroupKeys.has(status)}
                  allowExitRef={allowGroupExitRef}
                >
                  {renderGroupItem(status)}
                </AnimatedStatusGroup>
              ) : null}
            </AnimatePresence>
          ))
        )}
      </Accordion>
    </>
  );

  const scrollerProps = useListScrollerProps(issues, compact);

  if (!dragEnabled) {
    return (
      <div
        ref={attachScroller}
        data-tab-scroll-root="list"
        {...scrollerProps}
      >
        {content}
      </div>
    );
  }

  return (
    <DndContext
      sensors={sensors}
      collisionDetection={collisionDetection}
      onDragStart={handleDragStart}
      onDragOver={handleDragOver}
      onDragEnd={handleDragEnd}
      onDragCancel={handleDragCancel}
    >
      <div
        ref={attachScroller}
        data-tab-scroll-root="list"
        {...scrollerProps}
      >
        {content}
      </div>

      <DragOverlay dropAnimation={dropAnimation}>
        {activeIssue ? (
          <div className={`max-w-2xl rounded-md border border-border bg-card px-4 py-2 ${ISSUE_DRAG_OVERLAY_CLASS}`}>
            <span className="text-caption text-muted-foreground mr-2">{activeIssue.identifier}</span>
            <span className="text-body">{activeIssue.title}</span>
          </div>
        ) : null}
      </DragOverlay>
    </DndContext>
  );
}

function StatusAccordionItem({
  status,
  issueIds,
  issueMap,
  childProgressMap,
  projectMap,
  page,
  projectId,
  compact = false,
  onCreateIssue,
  dragEnabled,
  isExpanded,
  disableSorting,
  scrollParent,
  rowHeight,
  virtualPreviewRows,
  virtualMaxTransitionHeight,
  usePlainRows,
  reducedMotion,
  allowRowExit,
  enterRowKeys,
  enterEmptyState,
  arrivalMarks,
}: {
  status: IssueStatus;
  issueIds: string[];
  issueMap: Map<string, Issue>;
  childProgressMap: Map<string, ChildProgress>;
  projectMap?: Map<string, Project>;
  page: IssueStatusPageState;
  projectId?: string;
  compact?: boolean;
  onCreateIssue?: (defaults: IssueCreateDefaults) => void;
  dragEnabled: boolean;
  isExpanded: boolean;
  disableSorting: boolean;
  scrollParent: HTMLElement | null;
  rowHeight: number | undefined;
  virtualPreviewRows: number;
  virtualMaxTransitionHeight: string;
  usePlainRows: boolean;
  reducedMotion: boolean;
  allowRowExit: boolean;
  enterRowKeys: ReadonlySet<string>;
  enterEmptyState: boolean;
  arrivalMarks: ReadonlyMap<string, ListRowArrivalMark>;
}) {
  const { t } = useT("issues");

  const issues = useMemo(
    () => issueIds.flatMap((id) => {
      const issue = issueMap.get(id);
      return issue ? [issue] : [];
    }),
    [issueIds, issueMap],
  );

  const statusWsId = useWorkspaceId();
  const statusCatalog = useIssueStatuses(statusWsId);
  const { setNodeRef: setDroppableRef, isOver: droppableIsOver } = useDroppable({
    id: statusGroupId(status),
    disabled: !dragEnabled,
  });
  const isOver = droppableIsOver && !statusCatalog.entryOf(status)?.archived_at;

  const addIssueLabel = t(($) => $.list.add_issue_tooltip);

  const footer = (
    <ListLoadMoreFooter
      hasMore={page.hasMore}
      isLoading={page.isLoading || page.isFetching}
      total={page.total}
      onLoadMore={page.loadMore}
      isError={page.isError}
      onRetry={page.retry}
    />
  );

  // The infinite-scroll sentinel rides Virtuoso's Footer so it sits at the true
  // end of the virtualized rows and still fires loadMore when scrolled to it.
  const listComponents = useMemo(
    () => ({
      // Always a non-undefined object: react-virtuoso throws if `components`
      // is ever undefined (MUL-4474). The footer itself renders null for a
      // short, non-paginated section.
      Footer: () => (
        <ListLoadMoreFooter
          hasMore={page.hasMore}
          isLoading={page.isLoading || page.isFetching}
          total={page.total}
          onLoadMore={page.loadMore}
          isError={page.isError}
          onRetry={page.retry}
        />
      ),
    }),
    [page],
  );

  const computeItemKey = (_index: number, issue: Issue) => issue.id;
  const itemContent = (index: number, issue: Issue) => {
    const arrival = arrivalMarks.get(listRowMotionKey(status, issue.id));
    const revealOnArrival = !usePlainRows && !!arrival;
    return dragEnabled ? (
      <DraggableListRow
        issue={issue}
        parity={rowParity(index)}
        childProgress={childProgressMap.get(issue.id)}
        project={
          issue.project_id && issue.project_id !== projectId
            ? projectMap?.get(issue.project_id)
            : undefined
        }
        hideProjectSlot={!!projectId}
        compact={compact}
        disableSorting={disableSorting}
        arrival={arrival}
        revealOnArrival={revealOnArrival}
      />
    ) : (
      <ListRow
        issue={issue}
        parity={rowParity(index)}
        childProgress={childProgressMap.get(issue.id)}
        project={
          issue.project_id && issue.project_id !== projectId
            ? projectMap?.get(issue.project_id)
            : undefined
        }
        hideProjectSlot={!!projectId}
        compact={compact}
        arrival={arrival}
        revealOnArrival={revealOnArrival}
      />
    );
  };

  const allowRowExitRef = useRef(allowRowExit);
  allowRowExitRef.current = allowRowExit;

  const emptyStatusLabel = t(($) => $.list.empty_status);
  const showErrorFooter = issues.length === 0 && page.isError;
  const showEmptyStatus =
    issues.length === 0 &&
    !page.isError &&
    !(page.total > 0 && (page.isLoading || page.isFetching));

  // Snapshot bounded rows when collapsing so Base UI's AccordionPanel can ease
  // smoothly from its visible height to 0 even though the controller drops rows
  // for a collapsed status on frame 0. Plain-DOM groups keep their bounded rows
  // (<= 40); large/paginated virtualized groups keep only one viewport's worth
  // (`virtualPreviewRows`) and never retain full virtualized arrays.
  // Clear the snapshot on collapse settle via `onTransitionEnd` / unmount.
  const closingSnapshotRef = useRef<{
    issues: Issue[];
    showEmptyStatus: boolean;
    wasVirtualized: boolean;
  }>({ issues: [], showEmptyStatus: false, wasVirtualized: false });
  const canAnimatePanel = !reducedMotion;
  if (isExpanded && canAnimatePanel) {
    closingSnapshotRef.current = {
      issues: usePlainRows ? issues : issues.slice(0, virtualPreviewRows),
      showEmptyStatus,
      wasVirtualized: !usePlainRows,
    };
  } else if (!canAnimatePanel) {
    closingSnapshotRef.current = {
      issues: [],
      showEmptyStatus: false,
      wasVirtualized: false,
    };
  }
  // On a restored tab, Base UI measures an already-open panel before
  // marking it settled. Capping that first measurement to one viewport
  // clamps the scroll root. Only cap after a real collapse or expand.
  const [openSinceMount, setOpenSinceMount] = useState(isExpanded);
  if (openSinceMount && !isExpanded) setOpenSinceMount(false);
  const isVirtualizedPanel = isExpanded
    ? !usePlainRows
    : closingSnapshotRef.current.wasVirtualized;

  // Keep `AnimatePresence` mounted across `1 ↔ 0` transitions in plain-DOM
  // groups so the last leaving row finishes its smooth exit collapse while the
  // empty placeholder enters (and vice versa on `0 → 1`), instead of snapping.
  // When collapsing, render the bounded closing snapshot so AccordionPanel eases
  // smoothly to 0; Base UI marks the closing panel `inert` and unmounts it once
  // the exit ends.
  const panelContent = !isExpanded ? (
    canAnimatePanel ? (
      <>
        {closingSnapshotRef.current.issues.map((issue, index) => (
          <Fragment key={issue.id}>{itemContent(index, issue)}</Fragment>
        ))}
        {closingSnapshotRef.current.showEmptyStatus ? (
          <p className="py-6 text-center text-caption text-muted-foreground">
            {emptyStatusLabel}
          </p>
        ) : null}
      </>
    ) : null
  ) : showErrorFooter ? (
    <ListLoadMoreFooter
      hasMore={page.hasMore}
      isLoading={page.isLoading || page.isFetching}
      total={page.total}
      onLoadMore={page.loadMore}
      isError
      onRetry={page.retry}
      errorLabel={t(($) => $.detail.section_load_failed_retry)}
    />
  ) : issues.length === 0 && page.isLoading && page.total > 0 ? (
    <StatusBranchSkeleton
      count={Math.min(page.total, LIST_BRANCH_SKELETON_MAX)}
      compact={compact}
    />
  ) : usePlainRows ? (
    <>
      {reducedMotion ? (
        <>
          {issues.map((issue, index) => (
            <Fragment key={issue.id}>{itemContent(index, issue)}</Fragment>
          ))}
          {showEmptyStatus ? (
            <p className="py-6 text-center text-caption text-muted-foreground">
              {emptyStatusLabel}
            </p>
          ) : null}
        </>
      ) : (
        <AnimatePresence initial={false}>
          {issues.map((issue, index) => (
            <AnimatedListRow
              key={issue.id}
              enterAnimated={enterRowKeys.has(listRowMotionKey(status, issue.id))}
              allowExitRef={allowRowExitRef}
            >
              {itemContent(index, issue)}
            </AnimatedListRow>
          ))}
          {showEmptyStatus ? (
            <AnimatedListRow
              key="__empty__"
              enterAnimated={enterEmptyState}
              allowExitRef={allowRowExitRef}
              slideY={0}
            >
              <p className="py-6 text-center text-caption text-muted-foreground">
                {emptyStatusLabel}
              </p>
            </AnimatedListRow>
          ) : null}
        </AnimatePresence>
      )}
      {issues.length > 0 ? footer : null}
    </>
  ) : issues.length > 0 ? (
    scrollParent ? (
      <Virtuoso
        customScrollParent={scrollParent}
        data={issues}
        computeItemKey={computeItemKey}
        initialItemCount={Math.min(issues.length, VIRTUOSO_SEED_COUNT)}
        // During the seed handoff Virtuoso briefly renders just its first
        // window without spacers. Preserve the rows' CSS minimum so the
        // browser cannot clamp a restored offset. Compact rows can grow.
        style={{ minHeight: `calc(${issues.length} * ${LIST_ROW_HEIGHT})` }}
        defaultItemHeight={rowHeight}
        increaseViewportBy={{ top: 400, bottom: 400 }}
        components={listComponents}
        itemContent={itemContent}
      />
    ) : (
      <VirtuosoSeed
        data={issues}
        itemContent={itemContent}
        computeItemKey={computeItemKey}
        estimatedItemHeight={LIST_ROW_HEIGHT}
      />
    )
  ) : showEmptyStatus ? (
    <p className="py-6 text-center text-caption text-muted-foreground">
      {emptyStatusLabel}
    </p>
  ) : null;

  const headerInsetClass = compact
    ? "sticky top-0 z-10 bg-page-canvas pl-3 pr-[max(0.125rem,calc(0.75rem-var(--sb-gutter,0px)))]"
    : "sticky top-0 z-10 bg-page-canvas px-[var(--page-padding-x,var(--space-md,1rem))]";

  return (
    <AccordionItem value={status} ref={dragEnabled ? setDroppableRef : undefined}>
      {/* Opaque page-canvas backing behind the sticky header so themes with
          transparent headers (Blueprint, Notion), translucent hover fills
          (GitHub, Blueprint, Notion), or rounded corners never let scrolled
          rows bleed through. */}
      <div className={headerInsetClass}>
        <AccordionHeader
          data-slot="issue-group-header"
          data-mc="issue-group-header"
          data-status={status}
          className={`group/header flex h-[var(--issue-group-header-height,2.125rem)] items-center rounded-issue-group-header bg-issue-group-header px-[var(--issue-row-padding-x,0.625rem)] transition-colors hover:bg-issue-group-header-hover ${
            isOver && !isExpanded
              ? "ring-2 ring-brand/25 bg-accent/15"
              : ""
          }`}
        >
          {/* Left Track 1 (16px): always-clickable disclosure caret aligned
              over row checkboxes below; batch selection happens per-row so
              hovering a group header never steals the collapse toggle. */}
          <AccordionTrigger className="group/trigger flex h-full min-w-0 flex-1 cursor-pointer items-center gap-2 text-left outline-none">
            <span
              aria-hidden="true"
              className="flex size-4 shrink-0 items-center justify-center"
            >
              <DisclosureCaret expanded={isExpanded} muted={page.total === 0} />
            </span>
            <StatusHeading status={status} count={page.total} variant="list" />
          </AccordionTrigger>
          {onCreateIssue && !statusCatalog.entryOf(status)?.archived_at && (
            <div className="ml-2 flex w-6 shrink-0 items-center justify-center">
              {/* Lazy-mounted tooltip machinery — see DeferredTooltip. */}
              <DeferredTooltip
                content={addIssueLabel}
                trigger={
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    className="size-6 text-faint-foreground transition-colors hover:text-foreground"
                    aria-label={addIssueLabel}
                    onClick={() => {
                      const defaults = {
                        status: status,
                        ...(projectId ? { project_id: projectId } : {}),
                      };
                      onCreateIssue(defaults);
                    }}
                  >
                    <Plus className="size-3.5" />
                  </Button>
                }
              />
            </div>
          )}
        </AccordionHeader>
      </div>
      <AccordionPanel
        animated={canAnimatePanel}
        maxTransitionHeight={isVirtualizedPanel && !openSinceMount ? virtualMaxTransitionHeight : undefined}
        onTransitionEnd={(e) => {
          if (e.target === e.currentTarget && e.propertyName === "height" && !isExpanded) {
            closingSnapshotRef.current = {
              issues: [],
              showEmptyStatus: false,
              wasVirtualized: false,
            };
          }
        }}
      >
        {panelContent ? (
          <div className="pt-0.5 pb-1.5">
            {dragEnabled ? (
              <SortableContext items={issueIds} strategy={verticalListSortingStrategy}>
                {panelContent}
              </SortableContext>
            ) : (
              panelContent
            )}
          </div>
        ) : null}
      </AccordionPanel>
    </AccordionItem>
  );
}

function StatusBranchSkeleton({
  count,
  compact,
}: {
  count: number;
  compact: boolean;
}) {
  return (
    <div
      data-slot="issue-group-loading"
      aria-busy="true"
      className="pointer-events-none"
    >
      {Array.from({ length: count }).map((_, index) => (
        <div
          key={index}
          className={
            compact
              ? "ml-3 mr-[max(0.125rem,calc(0.75rem-var(--sb-gutter,0px)))] flex min-h-[var(--issue-row-height)] items-center gap-2 rounded-md px-[var(--issue-row-padding-x,0.625rem)] py-1.5 @[440px]/workbench-list:h-[var(--issue-row-height)] @[440px]/workbench-list:py-0"
              : "mx-[var(--page-padding-x,var(--space-md,1rem))] flex h-[var(--issue-row-height)] items-center gap-2 rounded-md px-[var(--issue-row-padding-x,0.625rem)]"
          }
        >
          <span className="size-4 shrink-0" aria-hidden />
          {compact ? (
            <span className="hidden min-w-[7.5ch] shrink-0 @[440px]/workbench-list:inline-flex">
              <Skeleton className="h-3 w-12" />
            </span>
          ) : (
            <span className="min-w-[8.5ch] shrink-0">
              <Skeleton className="h-3 w-12" />
            </span>
          )}
          <Skeleton className="size-3.5 shrink-0 rounded-full" />
          <Skeleton
            className={`h-3.5 ${
              index % 3 === 0 ? "w-3/5" : index % 3 === 1 ? "w-2/3" : "w-1/2"
            } max-w-80`}
          />
        </div>
      ))}
    </div>
  );
}

/**
 * Memoized: the surface controller re-renders on loading-flag flips (e.g. a
 * query enabling when the view changes) — without memo every such flip
 * re-rendered this entire view tree (hundreds of ms). All props are
 * referentially stable useMemo/useCallback outputs from the controller.
 */
export const ListView = memo(ListViewImpl);

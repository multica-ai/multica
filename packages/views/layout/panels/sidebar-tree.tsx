"use client";

import { forwardRef, memo, useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { keepPreviousData, useQuery, useQueryClient } from "@tanstack/react-query";
import { useDraggable } from "@dnd-kit/core";
import { CSS } from "@dnd-kit/utilities";
import { Bell, ChevronDown, ChevronRight, ChevronUp, Clock3, Lock } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { ShimmerText } from "@multica/ui/components/common/shimmer-text";
import { ProgressRing } from "@multica/ui/components/ui/progress-ring";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { issueStatusCategory } from "@multica/core/issues";
import {
  childIssueProgressOptions,
  issueDetailOptions,
  sidebarIssuesOptions,
} from "@multica/core/issues/queries";
import { SIDEBAR_FIRST_PAGE, SIDEBAR_PAGE_STEP, type SidebarIssuesRequest } from "@multica/core/issues/sidebar-list";
import { useSidebarKeptStore } from "@multica/core/issues/stores/sidebar-kept-store";
import { useSidebarTreeStore } from "@multica/core/issues/stores/sidebar-tree-store";
import { issueUnreadTarget, useIssueUnread } from "@multica/core/issues/unread";
import { useWorkspacePaths, issueRouteRef } from "@multica/core/paths";
import { useActorName } from "@multica/core/workspace/hooks";
import type { Issue, IssueUnread, IssueWaitingSummaryRow, IssueWakeupSummaryRow } from "@multica/core/types";
import { AppLink, useWarmRoute } from "../../navigation";
import { AgentAvatarStack } from "../../agents/components/agent-avatar-stack";
import { StatusIcon } from "../../issues/components/status-icon";
import { StatusPicker } from "../../issues/components/pickers/status-picker";
import { IssueActionsContextMenu } from "../../issues/actions";
import { useIssueActions } from "../../issues/actions/use-issue-actions";
import { type IssueAgentState, type IssueWaitingWakeup, useIssueAgentState, useIssueWaitingWakeup } from "../../issues/surface/use-issue-agent-state";
import { useWakeupText } from "../../issues/components/wakeup-presentation";
import { useStatusLabel } from "../../issues/utils/status-label";
import { DeferredPopup } from "../../common/deferred-popup";
import { useT, useTimeAgo } from "../../i18n";
import {
  PANEL_ROW_CLASS,
  PanelDisclosure,
  PanelStickyCollapse,
  keepCollapsedTargetInView,
  panelRowAnchor,
  panelRowStateClass,
  usePanelDisclosureSettled,
  usePanelScrollRef,
} from "../panel-nav";
import { V1_UNREAD_DOT_SLOT_CLASS } from "../rail-styles";
import {
  sidebarIssueDragId,
  type SidebarIssueDragData,
} from "./sidebar-issue-drag";

/** A working agent's issue title: dimmer at rest and a wider highlight than
 *  the default shimmer, so the sweep reads at sidebar size. */
export const SIDEBAR_SHIMMER_CLASS =
  "[--shimmer-text-base:var(--faint-foreground)] [--shimmer-text-spread:22%]";

export const TREE_ROW_BUTTON_CLASS =
  "relative z-10 flex size-5 shrink-0 items-center justify-center rounded-md outline-none transition-[color,opacity] hover:text-foreground focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring";

interface TreeRowProps extends React.ComponentProps<"div"> {
  href: string;
  label: string;
  icon: React.ReactNode;
  active: boolean;
  /** The open issue sits under this collapsed row, which no list shows. */
  located?: boolean;
  /** Omit the expand props for a row that only opens its page. */
  expanded?: boolean;
  onExpandedChange?: (expanded: boolean) => void;
  listId?: string;
  /** Label for the expand toggle; `aria-expanded` carries its state. */
  toggleLabel?: string;
  onPrefetch?: () => void;
  /** Right after the label, which truncates before it: a marker like a lock. */
  labelSuffix?: React.ReactNode;
  /** End of the row: a count, or a settings button. */
  trailing?: React.ReactNode;
  onNavigate?: (event: React.MouseEvent<HTMLAnchorElement>) => void;
  onNavigateInPlace?: () => void;
  rowRef?: React.Ref<HTMLDivElement>;
}

// A step below the selected row: no fill, so it marks the place without
// competing with a lit row.
const TREE_ROW_LOCATED_CLASS =
  "data-located:font-medium data-located:text-foreground";

function treeRowKeyHandler(expanded: boolean, onExpandedChange: ((expanded: boolean) => void) | undefined) {
  return (event: React.KeyboardEvent) => {
    if (!onExpandedChange) return;
    if (event.key === "ArrowRight" && !expanded) {
      event.preventDefault();
      onExpandedChange(true);
    } else if (event.key === "ArrowLeft" && expanded) {
      event.preventDefault();
      onExpandedChange(false);
    }
  };
}

interface TreeToggleRowProps extends React.ComponentProps<"div"> {
  label: string;
  icon: React.ReactNode;
  located?: boolean;
  expanded: boolean;
  onExpandedChange: (expanded: boolean) => void;
  listId: string;
  onPrefetch?: () => void;
  trailing?: React.ReactNode;
  rowRef?: React.Ref<HTMLDivElement>;
}

/**
 * A tree row with no page of its own: the whole row expands it in place, and
 * the chevron takes the icon's place on hover as on `TreeRow`.
 */
export const TreeToggleRow = forwardRef<HTMLButtonElement, TreeToggleRowProps>(function TreeToggleRow(
  { label, icon, located = false, expanded, onExpandedChange, listId, onPrefetch, trailing, rowRef, className, ...rowProps },
  buttonRef,
) {
  const onKeyDown = treeRowKeyHandler(expanded, onExpandedChange);
  return (
    <div
      {...rowProps}
      ref={rowRef}
      data-located={located ? "" : undefined}
      className={cn(
        PANEL_ROW_CLASS,
        panelRowStateClass(false),
        "group/row relative",
        expanded && "text-foreground",
        TREE_ROW_LOCATED_CLASS,
        className,
      )}
    >
      <span className="relative flex size-4 shrink-0 items-center justify-center">
        <span className="flex group-hover/row:opacity-0 group-has-[:focus-visible]/row:opacity-0 [@media(pointer:coarse)]:opacity-0">
          {icon}
        </span>
        <ChevronRight
          aria-hidden
          className={cn(
            "absolute size-3.5 text-muted-foreground opacity-0 transition-transform duration-200 ease-ui-out group-hover/row:opacity-100 group-has-[:focus-visible]/row:opacity-100 motion-reduce:transition-none [@media(pointer:coarse)]:opacity-100",
            expanded && "rotate-90",
          )}
        />
      </span>
      <TruncatedTooltip content={label}>
        <button
          ref={buttonRef}
          type="button"
          aria-expanded={expanded}
          aria-controls={expanded ? listId : undefined}
          onClick={() => onExpandedChange(!expanded)}
          onKeyDown={onKeyDown}
          onPointerEnter={onPrefetch}
          className="min-w-0 flex-1 truncate text-left outline-none after:absolute after:inset-0 after:rounded-lg focus-visible:after:outline-2 focus-visible:after:outline-ring"
        >
          {label}
        </button>
      </TruncatedTooltip>
      {trailing}
    </div>
  );
});

/**
 * A nav row that expands in place. The link stretches over the whole row so
 * the row still opens its page; the chevron, shown in the icon's place on
 * hover, only toggles.
 */
export const TreeRow = forwardRef<HTMLAnchorElement, TreeRowProps>(function TreeRow(
  {
    href,
    label,
    icon,
    active,
    located = false,
    expanded,
    onExpandedChange,
    listId,
    toggleLabel,
    onPrefetch,
    labelSuffix,
    trailing,
    onNavigate,
    onNavigateInPlace,
    rowRef,
    className,
    ...rowProps
  },
  linkRef,
) {
  const onKeyDown = treeRowKeyHandler(!!expanded, onExpandedChange);

  return (
    <div
      {...rowProps}
      {...panelRowAnchor(active)}
      ref={rowRef}
      data-located={located && !active ? "" : undefined}
      className={cn(
        PANEL_ROW_CLASS,
        panelRowStateClass(active),
        "group/row relative",
        expanded && !active && "text-foreground",
        TREE_ROW_LOCATED_CLASS,
        className,
      )}
    >
      {onExpandedChange ? (
        // The toggle takes the icon's place on hover, so the label keeps the
        // row's width.
        <span className="relative flex size-4 shrink-0 items-center justify-center">
          <span className="flex group-hover/row:opacity-0 group-has-[:focus-visible]/row:opacity-0 [@media(pointer:coarse)]:opacity-0">
            {icon}
          </span>
          <button
            type="button"
            aria-label={toggleLabel}
            aria-expanded={expanded}
            aria-controls={expanded ? listId : undefined}
            onClick={() => onExpandedChange(!expanded)}
            onKeyDown={onKeyDown}
            onPointerDown={(event) => event.stopPropagation()}
            onPointerEnter={onPrefetch}
            className={cn(
              TREE_ROW_BUTTON_CLASS,
              "absolute text-muted-foreground opacity-0 transition-none group-hover/row:opacity-100 group-has-[:focus-visible]/row:opacity-100 [@media(pointer:coarse)]:opacity-100",
            )}
          >
            <ChevronRight
              className={cn(
                "size-3.5 transition-transform duration-200 ease-ui-out motion-reduce:transition-none",
                expanded && "rotate-90",
              )}
            />
          </button>
        </span>
      ) : (
        icon
      )}
      <TruncatedTooltip content={label}>
        <AppLink
          ref={linkRef}
          href={href}
          newTabTitle={label}
          draggable={false}
          aria-current={active ? "page" : undefined}
          onKeyDown={onKeyDown}
          onClick={onNavigate}
          onNavigateInPlace={onNavigateInPlace}
          className="flex min-w-0 flex-1 items-center gap-1.5 outline-none after:absolute after:inset-0 after:rounded-lg focus-visible:after:outline-2 focus-visible:after:outline-ring"
        >
          <span className="min-w-0 truncate">{label}</span>
          {labelSuffix}
        </AppLink>
      </TruncatedTooltip>
      {trailing}
    </div>
  );
});

/** Marks a private project, which only its members can see. It sits above
 *  the row link's stretched hit area so its tooltip opens; a click still
 *  reaches the link. */
export function PrivateProjectLock() {
  const { t } = useT("layout");
  const label = t(($) => $.panels.work.private_project);
  return (
    <TooltipHint label={label}>
      <span
        role="img"
        aria-label={label}
        className="relative z-10 flex shrink-0 text-faint-foreground in-data-[active=true]:text-muted-foreground"
      >
        <Lock className="size-3" />
      </span>
    </TooltipHint>
  );
}

/** Issues under an expanded row sit flush and a step smaller than the rows
 *  around them, so a group reads as one block. */
const TREE_CHILD_ROW_CLASS =
  "flex min-h-[26px] w-full items-center gap-2 rounded-lg px-2 py-[3px] text-left text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring";

/** An issue row whose context menu is open stays lit as if hovered. The
 *  selected row keeps its own fill. */
export function issueRowMenuOpenClass(active: boolean) {
  return active ? undefined : "data-popup-open:bg-surface-hover data-popup-open:text-foreground";
}

const EMPTY_PARAMS: SidebarIssuesRequest = {
  table: { scope: { kind: "workspace" }, filters: {}, sort: { field: "position", direction: "asc" } },
};
const EMPTY_ISSUES: Issue[] = [];

export const sidebarSubIssueExpansionKey = (issueId: string) => `subissues:${issueId}`;

/**
 * Resolve every ancestor of an open issue and reveal its branches. Detail
 * queries are reused from the cache, and the walk stops before a malformed
 * parent cycle can mount an unbounded tree.
 */
function useSidebarOpenIssueAncestors(
  wsId: string,
  openIssue: Issue | undefined,
): readonly string[] {
  const qc = useQueryClient();
  const [ancestorIds, setAncestorIds] = useState<readonly string[]>([]);
  const openIssueId = openIssue?.id;
  const firstParentId = openIssue?.parent_issue_id;

  useEffect(() => {
    setAncestorIds([]);
    if (!openIssueId || !firstParentId) return;
    let cancelled = false;
    void (async () => {
      const seen = new Set([openIssueId]);
      const ids: string[] = [];
      let parentId: string | null | undefined = firstParentId;
      while (parentId && !seen.has(parentId)) {
        seen.add(parentId);
        let parent: Issue;
        try {
          parent = await qc.fetchQuery(issueDetailOptions(wsId, parentId));
        } catch {
          return;
        }
        if (cancelled) return;
        ids.push(parent.id);
        setAncestorIds([...ids]);
        useSidebarTreeStore
          .getState()
          .setExpanded(sidebarSubIssueExpansionKey(parent.id), true);
        parentId = parent.parent_issue_id;
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [firstParentId, openIssueId, qc, wsId]);

  return ancestorIds;
}

/**
 * `items` with the open item put back at its last place in `list` once it
 * drops out, until another item opens: an edit on its page (marking it done,
 * reassigning it, moving it) must not take away its row or move the
 * highlight elsewhere. `latest` is the open item's current data; without it
 * (deleted, or not loaded) nothing is kept.
 */
export function useKeptActiveItem<T extends { id: string }>(
  list: string,
  items: readonly T[],
  activeId: string | null,
  latest: T | undefined,
): readonly T[] {
  const index = activeId ? items.findIndex((item) => item.id === activeId) : -1;
  const held = useSidebarKeptStore((s) => s.held[list]);
  useLayoutEffect(() => {
    if (activeId && index !== -1) useSidebarKeptStore.getState().hold(list, activeId, index);
  }, [list, activeId, index]);
  if (index !== -1 || !activeId || !held || held.id !== activeId || !latest || latest.id !== activeId) return items;
  const at = Math.min(held.index, items.length);
  return [...items.slice(0, at), latest, ...items.slice(at)];
}

/**
 * The issues under an expanded row: the first page, then "Load more" in
 * steps. `params: null` means the row's settings can match nothing;
 * `undefined` that they are still resolving, or — with `paramsError` — that
 * they could not resolve, which `onRetry` tries again. `activeIssueId` is the
 * row that lights; the open issue `openIssueId` names is listed last when
 * `ownsOpen` claims it and no loaded page has it, lit or not.
 */
export function SidebarIssueList({
  ...props
}: SidebarIssueListProps) {
  const { wsId, params, activeIssueId, openIssueId = activeIssueId, ownsOpen } = props;
  const openId = activeIssueId ?? openIssueId;
  const { data: openIssue } = useQuery({
    ...issueDetailOptions(wsId, openId ?? ""),
    enabled: false,
  });
  const { data: childProgress } = useQuery({
    ...childIssueProgressOptions(wsId),
    enabled: !!params && params.table.filters.include_sub_issues !== false,
  });
  const canRevealOpenIssue =
    params?.table.filters.include_sub_issues !== false &&
    !!openIssue &&
    !!ownsOpen?.(openIssue);
  const openAncestorIds = useSidebarOpenIssueAncestors(
    wsId,
    canRevealOpenIssue ? openIssue : undefined,
  );
  return (
    <SidebarIssueBranch
      {...props}
      parentId={null}
      depth={0}
      openId={openId}
      openIssue={openIssue}
      openAncestorIds={openAncestorIds}
      childProgress={childProgress}
    />
  );
}

interface SidebarIssueListProps {
  id: string;
  wsId: string;
  source: string;
  params: SidebarIssuesRequest | null | undefined;
  paramsError?: boolean;
  onRetry?: () => void;
  activeIssueId: string | null;
  openIssueId?: string | null;
  ownsOpen?: (issue: Issue) => boolean;
  onCollapse: () => void;
  /** Rows become draggable so an issue can be dropped on another project's
   *  row (or "No project") to move it there. Only the projects section's
   *  DndContext can catch those drops. */
  issueDragEnabled?: boolean;
}

interface SidebarIssueBranchProps extends SidebarIssueListProps {
  parentId: string | null;
  depth: number;
  openId: string | null;
  openIssue: Issue | undefined;
  openAncestorIds: readonly string[];
  childProgress: ReadonlyMap<string, { done: number; total: number }> | undefined;
}

function SidebarIssueBranch({
  id,
  wsId,
  source,
  params,
  paramsError = false,
  onRetry,
  activeIssueId,
  ownsOpen,
  onCollapse,
  issueDragEnabled = false,
  parentId,
  depth,
  openId,
  openIssue,
  openAncestorIds,
  childProgress,
}: SidebarIssueBranchProps) {
  const { t } = useT("layout");
  const p = useWorkspacePaths();
  const statusCatalog = useIssueStatuses(wsId);
  const statusLabel = useStatusLabel(wsId);
  const [limit, setLimit] = useState(SIDEBAR_FIRST_PAGE);
  const query = useQuery({
    ...sidebarIssuesOptions(wsId, source, params ?? EMPTY_PARAMS, limit, parentId),
    enabled: !!params,
    placeholderData: keepPreviousData,
  });
  const listed = params ? (query.data?.issues ?? EMPTY_ISSUES) : EMPTY_ISSUES;
  useWarmRoute("issue", listed[0] ? p.issueDetail(issueRouteRef(listed[0])) : null);
  const total = params ? (query.data?.total ?? 0) : 0;
  const directChildCounts = query.data?.directChildCounts;
  // The list no longer carries a kept issue; the detail cache follows its
  // edits, and dropping it on delete ends the keep.
  const branchListKey = parentId ? `${source}:sub-issues:${parentId}` : source;
  const held = useKeptActiveItem(branchListKey, listed, activeIssueId, openIssue);
  const openAncestorInList =
    !parentId &&
    !!openIssue?.parent_issue_id &&
    listed.some((issue) => openAncestorIds.includes(issue.id));
  const kept = openAncestorInList ? held.filter((issue) => issue.id !== openIssue.id) : held;
  const openBelongsHere =
    !!openIssue &&
    openIssue.id === openId &&
    ownsOpen?.(openIssue) &&
    (parentId
      ? openIssue.parent_issue_id === parentId
      : !openIssue.parent_issue_id ||
        (!openAncestorInList && !kept.some((issue) => issue.id === openIssue.parent_issue_id)));
  const issues =
    openIssue &&
    openBelongsHere &&
    !kept.some((issue) => issue.id === openIssue.id)
      ? [...kept, openIssue]
      : kept;
  const locating = useSidebarTreeStore(
    (s) => !!activeIssueId && s.locate?.source === source && s.locate.issueId === activeIssueId,
  );
  const settled = usePanelDisclosureSettled();
  const listRef = useRef<HTMLUListElement>(null);
  const scrollRef = usePanelScrollRef();
  const collapseRestoreRef = useRef(false);

  // Restore once the first page itself renders: with a cold cache,
  // `keepPreviousData` keeps the expanded rows on screen until it arrives,
  // and measuring then would scroll against the old, longer list.
  const showingFirstPage = limit === SIDEBAR_FIRST_PAGE && !query.isPlaceholderData;
  useLayoutEffect(() => {
    if (!collapseRestoreRef.current || !showingFirstPage) return;
    collapseRestoreRef.current = false;
    keepCollapsedTargetInView(scrollRef?.current ?? null, listRef.current);
  }, [showingFirstPage, scrollRef]);

  const onKeyDown = (event: React.KeyboardEvent) => {
    if (event.key !== "ArrowLeft") return;
    event.preventDefault();
    onCollapse();
  };

  const tailClass = cn(TREE_CHILD_ROW_CLASS, panelRowStateClass(false), "gap-1.5 min-h-6 text-caption text-faint-foreground");
  const hierarchy = parentId !== null || params?.table.filters.include_sub_issues !== false;
  const hasMore = query.data?.hasMore ?? total > listed.length;

  // The connector sits on the parent icon's centre line (`ml-5`), and the
  // child icons on the parent's label column: 1px border + 9px + the child
  // row's 8px reaches the parent row's 12px + 16px icon + 10px gap.
  return (
    <ul
      ref={listRef}
      id={id}
      data-sidebar-list={source}
      className={cn(
        "border-l border-surface-border",
        depth === 0 ? "mb-2 ml-5 pl-[9px]" : "mb-1 ml-2 pl-2",
      )}
    >
      {params === undefined && paramsError ? (
        <li className="flex h-[26px] items-center gap-2 px-2 text-caption text-faint-foreground">
          <span className="min-w-0 truncate">{t(($) => $.panels.work.project_issues_error)}</span>
          {onRetry && (
            <button
              type="button"
              className="shrink-0 text-muted-foreground hover:text-foreground"
              onKeyDown={onKeyDown}
              onClick={onRetry}
            >
              {t(($) => $.panels.work.project_issues_retry)}
            </button>
          )}
        </li>
      ) : params === undefined || (params && query.isPending) ? (
        <>
          {(depth === 0 ? ["w-28", "w-20", "w-24"] : ["w-24"]).map((widthClass, i) => (
            <li key={i} className="flex h-[26px] items-center gap-2 px-2">
              <Skeleton className="size-3 shrink-0 rounded-full" />
              <Skeleton className={cn("h-3", widthClass)} />
            </li>
          ))}
        </>
      ) : query.isError || issues.length === 0 ? (
        <li className="flex h-[26px] items-center px-2 text-caption text-faint-foreground">
          {query.isError
            ? t(($) => $.panels.work.project_issues_error)
            : t(($) => $.panels.work.project_issues_empty)}
        </li>
      ) : (
        <>
          {issues.map((issue) => (
            <SidebarIssueTreeItem
              key={issue.id}
              wsId={wsId}
              source={source}
              params={params}
              paramsError={paramsError}
              onRetry={onRetry}
              issue={issue}
              href={p.issueDetail(issueRouteRef(issue))}
              activeIssueId={activeIssueId}
              openId={openId}
              openIssue={openIssue}
              openAncestorIds={openAncestorIds}
              ownsOpen={ownsOpen}
              issueDragEnabled={issueDragEnabled}
              hierarchy={hierarchy}
              depth={depth}
              directChildCount={directChildCounts?.[issue.id] ?? 0}
              childProgressMap={childProgress}
              progress={childProgress?.get(issue.id)}
              statusColor={statusCatalog.colorOf(issue.status)}
              statusIcon={statusCatalog.iconOf(issue.status)}
              statusLabel={statusLabel(issue.status)}
              locating={locating && settled && issue.id === activeIssueId}
              onKeyDown={onKeyDown}
            />
          ))}
          {hasMore ? (
            <li>
              <button
                type="button"
                className={tailClass}
                disabled={query.isFetching}
                onKeyDown={onKeyDown}
                onClick={() => setLimit(listed.length + SIDEBAR_PAGE_STEP)}
              >
                <ChevronDown className="size-3.5" />
                {t(($) => $.panels.work.load_more)}
                {!hierarchy && total > listed.length && (
                  <>
                    {" "}
                    <span className="tabular-nums">{total - listed.length}</span>
                  </>
                )}
              </button>
            </li>
          ) : (
            limit > SIDEBAR_FIRST_PAGE &&
            listed.length > SIDEBAR_FIRST_PAGE && (
              <PanelStickyCollapse active as="li" bleed="tree">
                <button
                  type="button"
                  className={tailClass}
                  onKeyDown={onKeyDown}
                  onClick={() => {
                    collapseRestoreRef.current = true;
                    setLimit(SIDEBAR_FIRST_PAGE);
                  }}
                >
                  <ChevronUp className="size-3.5" />
                  {t(($) => $.panels.work.show_less)}
                </button>
              </PanelStickyCollapse>
            )
          )}
        </>
      )}
    </ul>
  );
}

function SidebarIssueTreeItem({
  wsId,
  source,
  params,
  paramsError,
  onRetry,
  issue,
  href,
  activeIssueId,
  openId,
  openIssue,
  openAncestorIds,
  ownsOpen,
  issueDragEnabled,
  hierarchy,
  depth,
  directChildCount,
  childProgressMap,
  progress,
  statusColor,
  statusIcon,
  statusLabel,
  locating,
  onKeyDown,
}: {
  wsId: string;
  source: string;
  params: SidebarIssuesRequest | null | undefined;
  paramsError?: boolean;
  onRetry?: () => void;
  issue: Issue;
  href: string;
  activeIssueId: string | null;
  openId: string | null;
  openIssue: Issue | undefined;
  openAncestorIds: readonly string[];
  ownsOpen?: (issue: Issue) => boolean;
  issueDragEnabled: boolean;
  hierarchy: boolean;
  depth: number;
  directChildCount: number;
  childProgressMap:
    | ReadonlyMap<string, { done: number; total: number }>
    | undefined;
  progress: { done: number; total: number } | undefined;
  statusColor: string | null;
  statusIcon: string | null;
  statusLabel: string;
  locating: boolean;
  onKeyDown: (event: React.KeyboardEvent) => void;
}) {
  const { t: tIssues } = useT("issues");
  const listId = useId();
  const branchKey = sidebarSubIssueExpansionKey(issue.id);
  const expanded = useSidebarTreeStore((state) => state.expanded.includes(branchKey));
  const setExpanded = useSidebarTreeStore((state) => state.setExpanded);
  const opensHere = openIssue?.parent_issue_id === issue.id;
  const onOpenPath = openAncestorIds.includes(issue.id);
  const hasBranch = directChildCount > 0 || opensHere || onOpenPath;

  const count = directChildCount > 0 ? directChildCount : (progress?.total ?? 0);
  const toggleLabel = tIssues(
    ($) => (expanded ? $.detail.task_tree_collapse : $.detail.task_tree_expand),
    { identifier: issue.identifier, count },
  );
  const progressLabel = progress
    ? tIssues(($) => $.detail.sub_issues_nav_progress, {
        done: progress.done,
        total: progress.total,
      })
    : undefined;
  const handleKeyDown = (event: React.KeyboardEvent) => {
    if (hasBranch && event.key === "ArrowRight" && !expanded) {
      event.preventDefault();
      setExpanded(branchKey, true);
      return;
    }
    if (hasBranch && event.key === "ArrowLeft" && expanded) {
      event.preventDefault();
      setExpanded(branchKey, false);
      return;
    }
    onKeyDown(event);
  };
  const rowProps = {
    wsId,
    issue,
    href,
    active: issue.id === activeIssueId,
    locating,
    statusColor,
    statusIcon,
    statusLabel,
    hierarchy,
    expandable: hasBranch,
    expanded,
    childrenId: listId,
    toggleLabel,
    onToggle: hasBranch ? () => setExpanded(branchKey, !expanded) : undefined,
    progress,
    progressLabel,
    onKeyDown: handleKeyDown,
  };

  return (
    <li>
      {issueDragEnabled ? <SidebarDraggableIssueRow {...rowProps} /> : <SidebarIssueRow {...rowProps} />}
      {hasBranch && (
        <PanelDisclosure open={expanded}>
          <SidebarIssueBranch
            id={listId}
            wsId={wsId}
            source={source}
            params={params}
            paramsError={paramsError}
            onRetry={onRetry}
            activeIssueId={activeIssueId}
            openIssueId={openId}
            ownsOpen={ownsOpen}
            issueDragEnabled={issueDragEnabled}
            onCollapse={() => setExpanded(branchKey, false)}
            parentId={issue.id}
            depth={depth + 1}
            openId={openId}
            openIssue={openIssue}
            openAncestorIds={openAncestorIds}
            childProgress={childProgressMap}
          />
        </PanelDisclosure>
      )}
    </li>
  );
}

export { type IssueAgentState, useIssueAgentState, useIssueWaitingWakeup };

/** What an issue waits for while no agent runs on it: an active one-shot
 *  continuation wakeup (e.g. waiting for CI). Quieter than the unread dot. */
export function IssueWaitingBadge({
  wsId,
  wakeup,
}: {
  wsId?: string;
  wakeup: IssueWaitingSummaryRow | IssueWakeupSummaryRow;
}) {
  const { t } = useT("issues");
  const text = useWakeupText(wsId);
  const waitingSource = "waiting_source" in wakeup ? wakeup.waiting_source : "self";
  const label =
    waitingSource === "blockers_done"
      ? t(($) => $.wakeups.wait.blockers_done)
      : waitingSource === "child_done" && !wakeup.condition
        ? t(($) => $.wakeups.wait.children_all)
        : text.waiting(wakeup);
  const Icon = wakeup.kind === "event" ? Bell : Clock3;
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span
            role="img"
            aria-label={label}
            className="flex size-4 shrink-0 items-center justify-center text-muted-foreground"
          >
            <Icon className="size-3" aria-hidden="true" />
          </span>
        }
      />
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
}

export function IssueAgentBadge({ agents }: { agents: NonNullable<IssueAgentState> }) {
  const { t } = useT("issues");
  return (
    <>
      <AgentAvatarStack
        agentIds={agents.agentIds}
        actors={agents.actors}
        size="xs"
        max={2}
        opacity={agents.running ? "full" : "half"}
      />
      <span className="sr-only">
        {agents.running
          ? t(($) => $.agent_activity.status_running)
          : t(($) => $.agent_activity.status_queued)}
      </span>
    </>
  );
}

/** The link of an issue row whose status icon sits beside it: it stretches
 *  over the whole row, under the icon's button. */
export const ISSUE_ROW_LINK_CLASS =
  "flex min-w-0 flex-1 items-center gap-2 outline-none after:absolute after:inset-0 after:rounded-lg focus-visible:after:outline-2 focus-visible:after:outline-ring";

/**
 * An issue row's status icon, which opens the status picker. The picker
 * mounts on the first click, so a long tree pays for none of them.
 */
export function SidebarIssueStatus({
  issue,
  color,
  icon,
  label,
  className,
}: {
  issue: Issue;
  color: string | null;
  icon: string | null;
  label: string;
  className: string;
}) {
  const statusIcon = (
    <StatusIcon
      status={issue.status}
      color={color}
      icon={icon}
      category={issueStatusCategory(issue) ?? undefined}
      className={cn(className, "shrink-0")}
    />
  );
  const button = (
    <button
      type="button"
      aria-label={label}
      // A pinned row is draggable; pressing its icon must not pick it up.
      onPointerDown={(event) => event.stopPropagation()}
      className="relative z-10 -m-1 flex shrink-0 items-center justify-center rounded-md p-1 outline-none transition-colors hover:bg-surface-selected focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-surface-selected"
    />
  );
  return (
    <DeferredPopup trigger={statusIcon} triggerRender={button} tooltip={label}>
      {(open, onOpenChange) => (
        <SidebarStatusPicker
          issue={issue}
          open={open}
          onOpenChange={onOpenChange}
          trigger={statusIcon}
          triggerRender={button}
          tooltip={label}
        />
      )}
    </DeferredPopup>
  );
}

function SidebarStatusPicker({
  issue,
  ...picker
}: {
  issue: Issue;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  trigger: React.ReactNode;
  triggerRender: React.ReactElement;
  tooltip: string;
}) {
  const { updateField } = useIssueActions(issue);
  return (
    <StatusPicker
      {...picker}
      status={issue.status}
      onUpdate={updateField}
      projectId={issue.project_id}
      issue={issue}
      align="start"
    />
  );
}

/** An unread issue opens on what its run left instead of at the top. */
export function unreadIssueHref(href: string, unread: IssueUnread | null): string {
  const target = issueUnreadTarget(unread);
  return target ? `${href}#comment-${target}` : href;
}

/** An agent result the viewer has not seen yet. */
function IssueUnreadDot({ unread, v1 }: { unread: IssueUnread; v1: boolean }) {
  const { t } = useT("issues");
  const timeAgo = useTimeAgo();
  const { getActorName } = useActorName();
  const label =
    unread.outcome === "manual" || !unread.agent_id
      ? t(($) => $.agent_activity.unread_manual)
      : unread.outcome === "failed"
        ? t(($) => $.agent_activity.unread_failed, { agent: getActorName("agent", unread.agent_id), time: timeAgo(unread.created_at) })
        : t(($) => $.agent_activity.unread_completed, { agent: getActorName("agent", unread.agent_id), time: timeAgo(unread.created_at) });
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span
            role="img"
            aria-label={label}
            className={v1 ? cn(V1_UNREAD_DOT_SLOT_CLASS, "h-4") : "flex size-4 shrink-0 items-center justify-center"}
          >
            <span className={cn("rounded-full bg-brand", v1 ? "size-1.5" : "size-2")} />
          </span>
        }
      />
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
}

/** The right edge of an issue row: who works on the issue or else what it waits
 *  for, then a dot for an unread result. One request can have its result while
 *  another still runs or waits, so the dot never replaces them. */
export function IssueRowSignals({
  wsId,
  agents,
  waitingWakeup,
  unread,
  v1 = false,
  className,
}: {
  wsId: string;
  agents: IssueAgentState;
  waitingWakeup: IssueWaitingWakeup | null;
  unread: IssueUnread | null;
  /** Sizes the dot to match the other rows of the Multica 1.0 sidebar. */
  v1?: boolean;
  className?: string;
}) {
  if (!agents && !waitingWakeup && !unread) return null;
  return (
    <span className={cn("flex shrink-0 items-center gap-1", className)}>
      {agents ? (
        <IssueAgentBadge agents={agents} />
      ) : (
        waitingWakeup && <IssueWaitingBadge wsId={wsId} wakeup={waitingWakeup} />
      )}
      {unread && <IssueUnreadDot unread={unread} v1={v1} />}
    </span>
  );
}

/**
 * The row the projects section can drag: the row itself picks it up (a 5px
 * press, the section's PointerSensor), while a plain click still opens the
 * issue and its controls stop the press from lifting it. Nested sub-issue
 * branches sit outside this wrapper, so dragging a parent never drags a tree.
 */
interface SidebarIssueRowProps {
  wsId: string;
  issue: Issue;
  href: string;
  active: boolean;
  locating: boolean;
  statusColor: string | null;
  statusIcon: string | null;
  statusLabel: string;
  hierarchy?: boolean;
  expandable?: boolean;
  expanded?: boolean;
  childrenId?: string;
  toggleLabel?: string;
  onToggle?: () => void;
  progress?: { done: number; total: number };
  progressLabel?: string;
  onKeyDown: (event: React.KeyboardEvent) => void;
}

export function SidebarDraggableIssueRow(props: SidebarIssueRowProps) {
  // The pointer listeners ride the row wrapper; useDraggable's attributes stay off —
  // they make the row a focusable button around its link and status button
  // while only a pointer sensor is registered, so keyboard focus would land
  // on a control that can do nothing.
  const { listeners, setNodeRef, transform, isDragging } = useDraggable({
    id: sidebarIssueDragId(props.issue.id),
    data: { issue: props.issue } satisfies SidebarIssueDragData,
  });
  return (
    <div
      ref={setNodeRef}
      style={{ transform: CSS.Translate.toString(transform) }}
      className={cn(isDragging && "opacity-30")}
      {...listeners}
    >
      <SidebarIssueRow {...props} />
    </div>
  );
}

function SidebarIssueDisclosure({
  hierarchy,
  expandable,
  expanded,
  childrenId,
  toggleLabel,
  onToggle,
}: Pick<
  SidebarIssueRowProps,
  "hierarchy" | "expandable" | "expanded" | "childrenId" | "toggleLabel" | "onToggle"
>) {
  if (!hierarchy) return null;
  if (!expandable || !onToggle) return <span aria-hidden="true" className="size-3.5 shrink-0" />;
  return (
    <button
      type="button"
      aria-label={toggleLabel}
      aria-expanded={expanded}
      aria-controls={expanded ? childrenId : undefined}
      onPointerDown={(event) => event.stopPropagation()}
      onClick={onToggle}
      className={cn(TREE_ROW_BUTTON_CLASS, "-m-1 text-muted-foreground hover:text-foreground")}
    >
      <ChevronRight
        aria-hidden="true"
        className={cn(
          "size-3 transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
          expanded && "rotate-90",
        )}
      />
    </button>
  );
}

function SidebarChildProgress({
  progress,
  label,
}: {
  progress: { done: number; total: number };
  label: string;
}) {
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span
            role="img"
            aria-label={label}
            className="relative z-10 inline-flex shrink-0 items-center gap-1 text-micro font-medium text-muted-foreground tabular-nums"
          >
            <ProgressRing done={progress.done} total={progress.total} size={12} />
            <span>
              {progress.done}/{progress.total}
            </span>
          </span>
        }
      />
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
}

/** The title shimmers while an agent runs on the issue; queued agents show
 *  dimmed. An unread result brightens the title. */
const SidebarIssueRow = memo(function SidebarIssueRow({
  wsId,
  issue,
  href,
  active,
  locating,
  statusColor,
  statusIcon,
  statusLabel,
  hierarchy = false,
  expandable = false,
  expanded = false,
  childrenId = "",
  toggleLabel = "",
  onToggle,
  progress,
  progressLabel,
  onKeyDown,
}: SidebarIssueRowProps) {
  const agents = useIssueAgentState(wsId, issue.id);
  const unread = useIssueUnread(wsId, issue.id);
  const waitingWakeup = useIssueWaitingWakeup(wsId, agents ? "" : issue.id);
  const rowRef = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (!locating) return;
    rowRef.current?.scrollIntoView?.({ block: "nearest" });
    useSidebarTreeStore.getState().requestLocate(null);
  }, [locating]);

  return (
    <IssueActionsContextMenu issue={issue}>
      <div
        {...panelRowAnchor(active)}
        ref={rowRef}
        className={cn(TREE_CHILD_ROW_CLASS, panelRowStateClass(active), issueRowMenuOpenClass(active), "relative")}
      >
        <SidebarIssueDisclosure
          hierarchy={hierarchy}
          expandable={expandable}
          expanded={expanded}
          childrenId={childrenId}
          toggleLabel={toggleLabel}
          onToggle={onToggle}
        />
        <SidebarIssueStatus
          issue={issue}
          color={statusColor}
          icon={statusIcon}
          label={statusLabel}
          className="size-3"
        />
        <AppLink
          href={unreadIssueHref(href, unread)}
          newTabTitle={issue.title}
          data-issue-id={issue.id}
          aria-current={active ? "page" : undefined}
          onKeyDown={onKeyDown}
          className={ISSUE_ROW_LINK_CLASS}
        >
          <ShimmerText
            active={!!agents?.running}
            className={cn("min-w-0 flex-1 truncate", SIDEBAR_SHIMMER_CLASS, unread && "text-foreground")}
          >
            {issue.title}
          </ShimmerText>
          {progress && progress.total > 0 && progressLabel && (
            <SidebarChildProgress progress={progress} label={progressLabel} />
          )}
          {/* Above the link's stretched ::after, or their tooltips never open. */}
          <IssueRowSignals
            wsId={wsId}
            agents={agents}
            waitingWakeup={waitingWakeup}
            unread={unread}
            className="relative z-10"
          />
        </AppLink>
      </div>
    </IssueActionsContextMenu>
  );
});

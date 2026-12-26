"use client";

import { ProjectReplyMark, useHasProjectReply } from "../../projects/components/project-chat-activity";
import { useCallback, useEffect, useLayoutEffect, useId, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  DndContext,
  PointerSensor,
  useSensor,
  useSensors,
  closestCenter,
  type DragEndEvent,
} from "@dnd-kit/core";
import { SortableContext, verticalListSortingStrategy, arrayMove } from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { Archive, ChevronRight, Folder, X } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { ShimmerText } from "@multica/ui/components/common/shimmer-text";
import { ApiError } from "@multica/core/api";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { projectDetailOptions } from "@multica/core/projects/queries";
import { pinListOptions } from "@multica/core/pins/queries";
import { useSidebarTreeStore } from "@multica/core/issues/stores/sidebar-tree-store";
import { useDeletePin, useReorderPins } from "@multica/core/pins/mutations";
import { useIssueUnread } from "@multica/core/issues/unread";
import { useWorkspacePaths, issueRouteRef } from "@multica/core/paths";
import type { Issue, PinnedItem, Project } from "@multica/core/types";
import { useRowMenu } from "../../common/point-menu";
import { SidebarProjectMenu } from "../sidebar-project-menu";
import { AppLink } from "../../navigation";
import { IssueActionsContextMenu } from "../../issues/actions";
import { useStatusLabel } from "../../issues/utils/status-label";
import { ProjectIcon } from "../../projects/components/project-icon";
import { useT } from "../../i18n";
import {
  PANEL_ROW_CLASS,
  PanelDisclosure,
  PanelList,
  PanelSection,
  PanelStickyCollapse,
  isPathWithin,
  panelRowAnchor,
  panelRowStateClass,
} from "../panel-nav";
import { V1_UNREAD_DOT_SLOT_CLASS } from "../rail-styles";
import { useDragClickGuard } from "../use-drag-click-guard";
import { useSortableRow } from "../use-sortable-list";
import {
  PinnedSectionSettings,
  SECTION_SETTINGS_REVEAL_CLASS,
  V1_SECTION_ACTIONS_REVEAL_CLASS,
} from "./sidebar-settings";
import {
  ISSUE_ROW_LINK_CLASS,
  IssueRowSignals,
  PrivateProjectLock,
  SIDEBAR_SHIMMER_CLASS,
  SidebarIssueStatus,
  issueRowMenuOpenClass,
  unreadIssueHref,
  useIssueAgentState,
  useIssueWaitingWakeup,
} from "./sidebar-tree";

// Stable empty default: an inline `= []` on useQuery is a new reference every
// render while the query is disabled, which re-fires the sync effect below.
const EMPTY_PINS: PinnedItem[] = [];

/**
 * Pin list state for the Issues panel. Lifted out of the section so the
 * panel can keep its plain rows unlit while a pinned item is the page on
 * screen.
 *
 * An issue pin matches by id, not by path: the address names the issue by
 * UUID or by its `MUL-123` identifier.
 */
export function usePanelPins(
  wsId: string | undefined,
  userId: string | undefined,
  pathname: string,
  currentIssueId: string | null,
) {
  const p = useWorkspacePaths();
  const { data: allPins = EMPTY_PINS, isLoading } = useQuery({
    ...pinListOptions(wsId ?? "", userId ?? ""),
    enabled: !!wsId && !!userId,
  });
  // View pins moved into the Views section's starred list; a reorder here
  // still carries them so the cache keeps them.
  const pinnedItems = useMemo(() => allPins.filter((pin) => pin.item_type !== "view"), [allPins]);
  const viewPins = useMemo(() => allPins.filter((pin) => pin.item_type === "view"), [allPins]);

  // Local presentational copy for drop-animation stability. Follows the query
  // at rest; frozen during a drag so a mid-drag cache write (our own
  // optimistic update, or a WS refetch) cannot reorder the DOM under dnd-kit
  // while its drop animation is still interpolating.
  const [localPinned, setLocalPinned] = useState<PinnedItem[]>(pinnedItems);
  const [localPinnedWsId, setLocalPinnedWsId] = useState<string | null>(wsId ?? null);
  const [expandedWsId, setExpandedWsId] = useState<string | null>(null);
  const isDraggingRef = useRef(false);
  useLayoutEffect(() => {
    if (!isDraggingRef.current) setLocalPinned(pinnedItems);
    setLocalPinnedWsId(wsId ?? null);
  }, [pinnedItems, wsId]);

  const visible = localPinnedWsId === (wsId ?? null) ? localPinned : EMPTY_PINS;
  const expanded = expandedWsId === (wsId ?? null);
  const limit = useSidebarTreeStore((s) => s.pinnedLimit);
  const displayed = expanded ? visible : visible.slice(0, limit);
  const isPinActive = (pin: PinnedItem) =>
    pin.item_type === "issue"
      ? pin.item_id === currentIssueId
      : isPathWithin(pathname, p.projectDetail(pin.item_id));
  // A collapsed section shows no rows, so it must not keep the tree unlit.
  const pinnedCollapsed = useSidebarTreeStore((s) => s.pinnedCollapsed);
  const isActivePinnedRoute = !pinnedCollapsed && displayed.some(isPinActive);

  return {
    isLoading,
    visible,
    displayed,
    expanded,
    limit,
    isActivePinnedRoute,
    pinnedCollapsed,
    isPinActive,
    setExpanded: (next: boolean) => setExpandedWsId(next ? wsId ?? null : null),
    setLocalPinned,
    isDraggingRef,
    viewPins,
  };
}

type PanelPins = ReturnType<typeof usePanelPins>;

export function PinnedSection({
  pins,
  wsId,
  variant = "panel",
}: {
  pins: PanelPins;
  wsId: string;
  variant?: "panel" | "v1";
}) {
  const { t } = useT("layout");
  const headingId = useId();
  const contentId = useId();
  const deletePin = useDeletePin();
  const reorderPins = useReorderPins();
  const sensors = useSensors(useSensor(PointerSensor, { activationConstraint: { distance: 5 } }));
  const { visible, displayed, expanded, limit, setExpanded, setLocalPinned, isDraggingRef, viewPins, isPinActive } = pins;
  const collapsed = useSidebarTreeStore((s) => s.pinnedCollapsed);
  const setCollapsed = useSidebarTreeStore((s) => s.setPinnedCollapsed);
  const { arm: armClickGuard, release: releaseClickGuard } = useDragClickGuard();

  const handleDragStart = useCallback(() => {
    isDraggingRef.current = true;
    armClickGuard();
  }, [armClickGuard, isDraggingRef]);
  const handleDragCancel = useCallback(() => {
    isDraggingRef.current = false;
    releaseClickGuard();
  }, [isDraggingRef, releaseClickGuard]);
  const handleDragEnd = useCallback(
    (event: DragEndEvent) => {
      isDraggingRef.current = false;
      releaseClickGuard();
      const { active, over } = event;
      if (!over || active.id === over.id) return;
      const oldIndex = visible.findIndex((pin) => pin.id === active.id);
      const newIndex = visible.findIndex((pin) => pin.id === over.id);
      if (oldIndex === -1 || newIndex === -1) return;
      const reordered = arrayMove(visible, oldIndex, newIndex);
      setLocalPinned(reordered);
      reorderPins.mutate([...reordered, ...viewPins]);
    },
    [isDraggingRef, releaseClickGuard, reorderPins, setLocalPinned, viewPins, visible],
  );

  if (visible.length === 0) return null;

  const v1 = variant === "v1";
  const body = (
    <>
      <DndContext
        sensors={sensors}
        collisionDetection={closestCenter}
        onDragStart={handleDragStart}
        onDragEnd={handleDragEnd}
        onDragCancel={handleDragCancel}
      >
        <SortableContext items={displayed.map((pin) => pin.id)} strategy={verticalListSortingStrategy}>
          <PanelList>
            {displayed.map((pin) => (
              <PinRow
                key={pin.id}
                pin={pin}
                active={isPinActive(pin)}
                onUnpin={() => deletePin.mutate({ itemType: pin.item_type, itemId: pin.item_id })}
                wsId={wsId}
                v1={v1}
              />
            ))}
          </PanelList>
        </SortableContext>
      </DndContext>
      {visible.length > limit && (
        <PanelStickyCollapse active={expanded}>
          <button
            type="button"
            aria-expanded={expanded}
            className={cn(
              PANEL_ROW_CLASS,
              panelRowStateClass(false),
              v1 ? "min-h-[26px] py-0 pr-2 pl-8 text-caption" : "pl-[2.375rem] text-caption",
            )}
            onClick={() => setExpanded(!expanded)}
          >
            {expanded
              ? t(($) => $.sidebar.show_fewer_pins)
              : t(($) => $.sidebar.show_more_pins, { count: visible.length - limit })}
          </button>
        </PanelStickyCollapse>
      )}
    </>
  );

  if (v1) {
    return (
      <section
        data-pinned-section
        aria-labelledby={headingId}
        className="group/section mt-5 shrink-0"
      >
        <div className="mb-0.5 flex h-5 items-center justify-between pr-0.5 pl-2">
          <h3 id={headingId} className="flex min-w-0 items-center">
            <button
              type="button"
              aria-expanded={!collapsed}
              aria-controls={collapsed ? undefined : contentId}
              onClick={() => setCollapsed(!collapsed)}
              className="inline-flex items-center gap-1 rounded-sm text-micro font-medium text-faint-foreground transition-colors outline-none hover:text-muted-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
            >
              <span>{t(($) => $.sidebar.pinned_label)}</span>
              <ChevronRight
                className={cn(
                  "size-3 transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                  !collapsed && "rotate-90",
                )}
                aria-hidden="true"
              />
            </button>
          </h3>
          <div className={V1_SECTION_ACTIONS_REVEAL_CLASS}>
            <PinnedSectionSettings variant="v1" />
          </div>
        </div>
        <PanelDisclosure open={!collapsed} id={contentId}>
          {body}
        </PanelDisclosure>
      </section>
    );
  }

  return (
    <PanelSection
      data-pinned-section
      label={t(($) => $.sidebar.pinned_label)}
      collapsed={collapsed}
      onCollapsedChange={setCollapsed}
      action={<PinnedSectionSettings className={SECTION_SETTINGS_REVEAL_CLASS} />}
    >
      {body}
    </PanelSection>
  );
}

function SortablePinItem({
  pin,
  href,
  onUnpin,
  label,
  iconNode,
  active,
  running = false,
  unread = false,
  labelSuffix,
  trailing,
  issue,
  project,
  v1 = false,
}: {
  pin: PinnedItem;
  href: string;
  onUnpin: () => void;
  label: string;
  iconNode: React.ReactNode;
  active: boolean;
  /** Shimmers the label while an agent works on the pinned issue. */
  running?: boolean;
  /** Brightens the label while the issue has an unread agent result. */
  unread?: boolean;
  /** Right after the label, which truncates before it. */
  labelSuffix?: React.ReactNode;
  trailing?: React.ReactNode;
  /** A pinned issue's row opens the issue context menu on right-click. */
  issue?: Issue;
  project?: Project;
  v1?: boolean;
}) {
  const { t } = useT("layout");
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortableRow(pin.id);

  const rowMenu = useRowMenu();
  const row = (
    <div
      {...panelRowAnchor(active)}
      onContextMenu={project ? (event) => {
        event.stopPropagation();
        rowMenu.openAtPointer(event);
      } : undefined}
      className={cn(
        PANEL_ROW_CLASS,
        panelRowStateClass(active),
        issue && issueRowMenuOpenClass(active),
        "relative",
        v1 && "min-h-7 py-0 pl-2",
        trailing ? "pr-2" : "pr-8",
        isDragging && "pointer-events-none",
      )}
    >
      {iconNode}
      <AppLink
        href={href}
        newTabTitle={label}
        data-issue-id={issue?.id}
        draggable={false}
        aria-current={active ? "page" : undefined}
        className={cn(ISSUE_ROW_LINK_CLASS, "gap-2")}
      >
        <span className="flex min-w-0 flex-1 items-center gap-1.5">
          <ShimmerText
            active={running}
            className={cn("min-w-0 truncate", SIDEBAR_SHIMMER_CLASS, unread && "text-foreground")}
          >
            {label}
          </ShimmerText>
          {labelSuffix}
        </span>
        {/* Holds the same right-edge slot as a tree row's avatars, and yields
            it to the unpin button on hover. */}
        {trailing && (
          <span className="flex shrink-0 items-center transition-opacity duration-150 motion-reduce:transition-none group-hover/pin:opacity-0 group-focus-visible/pin:opacity-0 group-has-[:focus-visible]/pin:opacity-0 [@media(hover:none)]:group-focus-within/pin:opacity-0">
            {trailing}
          </span>
        )}
      </AppLink>
    </div>
  );

  return (
    <li
      ref={setNodeRef}
      style={{ transform: CSS.Translate.toString(transform), transition }}
      className={cn("group/pin relative transition-opacity duration-150 ease-ui-out motion-reduce:transition-none", isDragging && "opacity-30")}
      {...attributes}
      {...listeners}
    >
      {issue ? <IssueActionsContextMenu issue={issue}>{row}</IssueActionsContextMenu> : row}
      {project && <SidebarProjectMenu project={project} rowMenu={rowMenu} />}
      <TooltipHint label={t(($) => $.sidebar.unpin_tooltip)}>
        <button
          type="button"
          aria-label={t(($) => $.sidebar.unpin_tooltip)}
          className={cn(
            "pointer-events-none absolute top-1/2 flex size-5 -translate-y-1/2 items-center justify-center rounded-md text-muted-foreground opacity-0 transition-[opacity,background-color,color] duration-150 motion-reduce:transition-none group-hover/pin:pointer-events-auto group-hover/pin:opacity-100 group-focus-visible/pin:pointer-events-auto group-has-[:focus-visible]/pin:pointer-events-auto [@media(hover:none)]:group-focus-within/pin:pointer-events-auto group-focus-visible/pin:opacity-100 group-has-[:focus-visible]/pin:opacity-100 [@media(hover:none)]:group-focus-within/pin:opacity-100 focus-visible:pointer-events-auto focus-visible:opacity-100 hover:bg-surface-selected hover:text-foreground",
            v1 ? "right-0.5" : "right-1.5",
          )}
          onPointerDown={(event) => event.stopPropagation()}
          onClick={(event) => {
            event.preventDefault();
            event.stopPropagation();
            onUnpin();
          }}
        >
          <X className="size-3" />
        </button>
      </TooltipHint>
    </li>
  );
}

/**
 * Resolves a pin's display data (label + status/icon) from the issue /
 * project / view detail cache. All three queries are declared unconditionally
 * with `enabled` gates so the hook order stays stable regardless of
 * `pin.item_type`.
 *
 * Loading renders a flat skeleton so the panel height doesn't jump. A missing
 * item (deleted / 404) renders nothing and unpins itself.
 */
function PinRow({
  pin,
  active,
  onUnpin,
  wsId,
  v1 = false,
}: {
  pin: PinnedItem;
  active: boolean;
  onUnpin: () => void;
  wsId: string;
  v1?: boolean;
}) {
  const { t: tProjects } = useT("projects");
  const p = useWorkspacePaths();
  const isIssue = pin.item_type === "issue";
  const agents = useIssueAgentState(wsId, isIssue ? pin.item_id : "");
  const unread = useIssueUnread(wsId, isIssue ? pin.item_id : "");
  const waitingWakeup = useIssueWaitingWakeup(wsId, isIssue && !agents ? pin.item_id : "");
  const hasReply = useHasProjectReply(isIssue ? "" : pin.item_id);
  const statusCatalog = useIssueStatuses(wsId);
  const statusLabel = useStatusLabel(wsId);
  const issueQuery = useQuery({ ...issueDetailOptions(wsId, pin.item_id), enabled: isIssue });
  const projectQuery = useQuery({
    ...projectDetailOptions(wsId, pin.item_id),
    enabled: pin.item_type === "project",
  });

  const triggeredRef = useRef(false);
  useEffect(() => {
    const err = isIssue ? issueQuery.error : projectQuery.error;
    if (err instanceof ApiError && err.status === 404 && !triggeredRef.current) {
      triggeredRef.current = true;
      onUnpin();
    }
  }, [isIssue, issueQuery.error, onUnpin, projectQuery.error]);

  if (isIssue) {
    if (issueQuery.isPending) return <PinSkeleton v1={v1} />;
    if (issueQuery.isError || !issueQuery.data) return null;
    const issue = issueQuery.data;
    const statusNode = (
      <SidebarIssueStatus
        issue={issue}
        color={statusCatalog.colorOf(issue.status)}
        icon={statusCatalog.iconOf(issue.status)}
        label={statusLabel(issue.status)}
        className="size-3.5"
      />
    );
    return (
      <SortablePinItem
        pin={pin}
        href={unreadIssueHref(p.issueDetail(issueRouteRef(issue)), unread)}
        onUnpin={onUnpin}
        label={issue.title}
        active={active}
        running={!!agents?.running}
        unread={!!unread}
        trailing={
          (agents || waitingWakeup || unread) && (
            <IssueRowSignals wsId={wsId} agents={agents} waitingWakeup={waitingWakeup} unread={unread} v1={v1} />
          )
        }
        issue={issue}
        v1={v1}
        iconNode={
          v1 ? (
            <span className="flex size-4 shrink-0 items-center justify-center">{statusNode}</span>
          ) : (
            statusNode
          )
        }
      />
    );
  }

  if (projectQuery.isPending) return <PinSkeleton v1={v1} />;
  if (projectQuery.isError || !projectQuery.data) return null;
  const project = projectQuery.data;
  return (
    <SortablePinItem
      pin={pin}
      href={p.projectDetail(pin.item_id)}
      onUnpin={onUnpin}
      label={project.title}
      project={v1 ? project : undefined}
      active={active}
      v1={v1}
      labelSuffix={project.visibility === "private" && <PrivateProjectLock />}
      trailing={
        (project.archived_at || hasReply) && (
          <span className="flex items-center gap-1">
            {project.archived_at && (
              <Archive
                role="img"
                aria-label={tProjects(($) => $.archive.badge)}
                className="size-3 shrink-0 text-muted-foreground"
              />
            )}
            <ProjectReplyMark projectId={project.id} className={v1 ? V1_UNREAD_DOT_SLOT_CLASS : "size-4"} />
          </span>
        )
      }
      iconNode={
        v1 ? (
          <span className="flex size-4 shrink-0 items-center justify-center">
            <ProjectIcon
              project={project}
              size="sm"
              className={cn(active ? "text-foreground" : "text-muted-foreground")}
            />
          </span>
        ) : project.icon ? (
          <ProjectIcon project={project} size="md" />
        ) : (
          <Folder className="size-4 shrink-0" />
        )
      }
    />
  );
}

function PinSkeleton({ v1 = false }: { v1?: boolean }) {
  return (
    <li className={cn(PANEL_ROW_CLASS, v1 && "min-h-7 py-0 pl-2")}>
      <div className={cn("shrink-0 rounded-sm bg-muted", v1 ? "size-4" : "size-3.5")} />
      <div className="h-3 w-24 rounded-xs bg-muted" />
    </li>
  );
}

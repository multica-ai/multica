"use client";

import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
  type RefObject,
} from "react";
import { useQuery } from "@tanstack/react-query";
import {
  DndContext,
  PointerSensor,
  useSensor,
  useSensors,
  closestCenter,
  type DragEndEvent,
} from "@dnd-kit/core";
import {
  SortableContext,
  verticalListSortingStrategy,
  useSortable,
  arrayMove,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { motion } from "motion/react";
import {
  ArrowRight,
  BarChart3,
  Bot,
  ChevronRight,
  CircleUser,
  Cloud,
  EyeOff,
  FileText,
  Folder,
  GripVertical,
  Inbox,
  Layers,
  Link2,
  ListTodo,
  Lock,
  MessageSquare,
  Monitor,
  MoreHorizontal,
  Pin,
  PinOff,
  Plus,
  RotateCcw,
  Settings,
  SlidersHorizontal,
  TriangleAlert,
  User,
  Users,
  X,
  Zap,
} from "@multica/ui/icons";
import { toast } from "sonner";
import { copyText } from "@multica/ui/lib/clipboard";
import { useReducedMotion } from "@multica/core/appearance";
import { agentTaskSnapshotOptions, workspaceWorkingAgentsOptions } from "@multica/core/agents";
import { useAuthStore } from "@multica/core/auth";
import { deriveDocsEnabled } from "@multica/core/docs";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { chatSessionsOptions } from "@multica/core/chat/queries";
import {
  deduplicateInboxItems,
  inboxListOptions,
  snoozedInboxOptions,
  useInboxUnreadCount,
} from "@multica/core/inbox/queries";
import { useInboxSnoozeWake } from "@multica/core/inbox/use-snooze-wake";
import {
  issueViewContainerKey,
  useActiveIssueViewStore,
} from "@multica/core/issue-views/active-view-store";
import { issueViewEverywhereOptions } from "@multica/core/issue-views/queries";
import {
  BUILTIN_VIEW_KEYS,
  useSidebarViews,
  type BuiltinViewKey,
  type SidebarViewItem,
} from "@multica/core/issue-views/sidebar-views";
import { issueViewTarget } from "@multica/core/issue-views/view-target";
import { isIssueUuid } from "@multica/core/issues/canonical-id";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { subscribedIssueIdsOptions } from "@multica/core/issues/subscribed";
import { useModalStore } from "@multica/core/modals";
import { issueRouteRef, useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { projectListOptions } from "@multica/core/projects/queries";
import { squadListOptions } from "@multica/core/workspace/queries";
import { resolvePublicFileUrl } from "@multica/core/workspace/avatar-url";
import type { IssueView } from "@multica/core/api/schemas";
import type { ChatSession, PinnedItem, Project, Squad } from "@multica/core/types";
import { ActorAvatar } from "@multica/ui/components/common/actor-avatar";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
} from "@multica/ui/components/ui/dropdown-menu";
import { Popover, PopoverContent } from "@multica/ui/components/ui/popover";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@multica/ui/components/ui/sheet";
import { SidebarTrigger, useSidebar } from "@multica/ui/components/ui/sidebar";
import { Switch } from "@multica/ui/components/ui/switch";
import { cn } from "@multica/ui/lib/utils";
import { useRowMenu } from "../common/point-menu";
import { ActionShortcutKeycaps } from "../common/shortcut-keycaps";
import { DocTree } from "../docs/components/doc-tree";
import { countV1InboxWorking, countV1NeedsMeUnread } from "../inbox/components/v1-inbox-sections";
import { deriveIssueSurfaceActivity } from "../issues/surface/activity";
import { useT } from "../i18n";
import { useBuiltinViewLabel, useBuiltinViewNavigation } from "../issue-views/builtin-views";
import { AppLink, useNavigation } from "../navigation";
import { ProjectIcon } from "../projects/components/project-icon";
import { WorkspaceAvatar } from "../workspace/workspace-avatar";
import { AccountMenu } from "./account-menu";
import { useAppShell } from "./app-shell-context";
import { NewIssueButton, SearchButton } from "./global-actions";
import { TrialStatus } from "../billing/trial-status";
import { IssueContextMenuProvider } from "../issues/actions";
import { PanelDisclosure, isPathWithin } from "./panel-nav";
import { PanelResizeHandle } from "./panel-resize-handle";
import { PinnedSection, usePanelPins } from "./panels/pinned-section";
import {
  V1_SECTION_ACTION_BUTTON_CLASS,
  V1_SECTION_ACTIONS_REVEAL_CLASS,
} from "./panels/sidebar-settings";
import { useTeamAgentStatus } from "./panels/team-status";
import { useDragClickGuard } from "./use-drag-click-guard";
import { RailWorkspaces } from "./rail-workspaces";
import { RealtimeConnectionStatus } from "./realtime-status";
import { RuntimeQuotaStatus } from "../runtimes/components/runtime-quota-popover";
import { V1SettingsSidebar } from "./v1-settings-sidebar";
import {
  agentEntryKey,
  isV1IssuesPath,
  isV1SettingsPath,
  isV1SidebarLayoutDefault,
  resolveLatestV1ChatSession,
  resolveV1SidebarAgents,
  resolveV1SidebarProjects,
  squadEntryKey,
  useV1SidebarActions,
  useV1SidebarPrefs,
  useV1SidebarStore,
  type V1AgentEntryKey,
  type V1SidebarAgentEntry,
  type V1SidebarProjectEntry,
  type V1SidebarSectionKey,
  type V1TopGlobalItemKey,
  type V1WorkspaceSidebarPrefs,
} from "@multica/core/navigation";

const EMPTY_PROJECTS: Project[] = [];
const EMPTY_SQUADS: Squad[] = [];
const EMPTY_SESSIONS: ChatSession[] = [];
const EMPTY_VIEWS: IssueView[] = [];
const EMPTY_WORKING_IDS: string[] = [];
const WORKSPACE_SCOPE = { scope_type: "workspace" } as const;

/** Core built-in issue views pinned in order inside the independent Issues section. */
const V1_CORE_ISSUE_VIEWS: readonly BuiltinViewKey[] = ["working", "my_work", "all_issues"];

function extractWorkingIssueIds(agents: readonly { issue_ids: readonly string[] }[]): string[] {
  return [...new Set(agents.flatMap((agent) => agent.issue_ids))];
}

function chatHrefForAgent(
  chatBase: string,
  sessions: readonly ChatSession[],
  agentId: string,
): string {
  const existing = resolveLatestV1ChatSession(sessions, agentId);
  return existing
    ? `${chatBase}?session=${encodeURIComponent(existing.id)}`
    : `${chatBase}?agent=${encodeURIComponent(agentId)}`;
}

function routeSegmentAfter(pathname: string, base: string): string | null {
  if (!pathname.startsWith(base + "/")) return null;
  const seg = pathname.slice(base.length + 1).split("/")[0];
  return seg ? decodeURIComponent(seg) : null;
}

function AgentSidebarRow({
  entry,
  primaryHref,
  profileHref,
  draggable = false,
  onTogglePin,
  onDismiss,
}: {
  entry: V1SidebarAgentEntry;
  primaryHref: string;
  profileHref: string;
  draggable?: boolean;
  onTogglePin: () => void;
  onDismiss: () => void;
}) {
  const { t } = useT("layout");
  const { push } = useNavigation();
  const rowMenu = useRowMenu();
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({
    id: entry.key,
    disabled: !draggable,
  });

  const name = entry.kind === "squad" ? entry.squad.name : entry.agent.name;
  const avatarUrl = entry.kind === "squad" ? entry.squad.avatar_url : entry.agent.avatar_url;

  return (
    <li
      ref={setNodeRef}
      style={draggable ? { transform: CSS.Translate.toString(transform), transition } : undefined}
      className={cn(
        "group/row relative transition-opacity duration-150 ease-ui-out motion-reduce:transition-none",
        isDragging && "z-10 opacity-40",
      )}
      {...(draggable ? attributes : undefined)}
      {...(draggable ? listeners : undefined)}
    >
      <AppLink
        href={primaryHref}
        data-mc="nav-item"
        draggable={false}
        aria-current={entry.active ? "page" : undefined}
        onContextMenu={(event) => {
          event.stopPropagation();
          rowMenu.openAtPointer(event);
        }}
        className={cn(
          "flex h-7 items-center gap-2 rounded-nav-item px-2 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
          entry.active
            ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
            : "text-sidebar-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
          isDragging && "pointer-events-none",
        )}
      >
        <ActorAvatar
          name={name}
          initials={name.slice(0, entry.kind === "squad" ? 2 : 1).toUpperCase()}
          avatarUrl={resolvePublicFileUrl(avatarUrl)}
          isAgent={entry.kind === "agent"}
          isSquad={entry.kind === "squad"}
          size="xs"
        />
        <span className="min-w-0 flex-1 truncate">{name}</span>
        {entry.kind === "squad" ? (
          <span className="shrink-0 rounded-sm bg-muted px-1.5 py-[1px] text-micro font-medium text-muted-foreground transition-opacity group-hover/row:opacity-0 group-focus-within/row:opacity-0">
            {t(($) => $.v1.squad_badge)}
          </span>
        ) : null}
        {entry.pinned ? (
          <Pin
            aria-hidden="true"
            className="size-3 shrink-0 text-faint-foreground transition-opacity group-hover/row:opacity-0 group-focus-within/row:opacity-0"
          />
        ) : null}
      </AppLink>
      <TooltipHint label={t(($) => $.v1.remove_from_list)} side="right">
        <button
          type="button"
          aria-label={t(($) => $.v1.remove_from_list)}
          onPointerDown={(event) => event.stopPropagation()}
          onClick={(event) => {
            event.preventDefault();
            event.stopPropagation();
            onDismiss();
          }}
          className="pointer-events-none absolute top-1/2 right-1 flex size-5 -translate-y-1/2 cursor-pointer items-center justify-center rounded-sm text-muted-foreground opacity-0 transition-[opacity,background-color,color] duration-150 motion-reduce:transition-none group-hover/row:pointer-events-auto group-hover/row:opacity-100 group-focus-within/row:pointer-events-auto group-focus-within/row:opacity-100 focus-visible:pointer-events-auto focus-visible:opacity-100 hover:bg-sidebar-accent hover:text-foreground"
        >
          <X aria-hidden="true" className="size-3" />
        </button>
      </TooltipHint>
      {rowMenu.menu.point ? (
        <DropdownMenu open={rowMenu.menu.open} onOpenChange={rowMenu.onOpenChange}>
          <DropdownMenuContent align="start" anchor={rowMenu.anchor} className="w-48">
            <DropdownMenuItem onClick={onTogglePin}>
              {entry.pinned ? <PinOff /> : <Pin />}
              {entry.pinned
                ? t(($) => $.v1.unpin_from_sidebar)
                : t(($) => $.v1.pin_to_top)}
            </DropdownMenuItem>
            {entry.kind === "squad" ? (
              <DropdownMenuItem onClick={() => push(profileHref)}>
                <Users />
                {t(($) => $.v1.open_squad)}
              </DropdownMenuItem>
            ) : (
              <>
                <DropdownMenuItem onClick={() => push(primaryHref)}>
                  <MessageSquare />
                  {t(($) => $.v1.open_chat)}
                </DropdownMenuItem>
                <DropdownMenuItem onClick={() => push(profileHref)}>
                  <User />
                  {t(($) => $.v1.open_profile)}
                </DropdownMenuItem>
              </>
            )}
            <DropdownMenuSeparator />
            <DropdownMenuItem onClick={onDismiss}>
              <EyeOff />
              {t(($) => $.v1.remove_from_list)}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      ) : null}
    </li>
  );
}

function ProjectSidebarRow({
  entry,
  href,
  onRemove,
}: {
  entry: V1SidebarProjectEntry;
  href: string;
  onRemove?: () => void;
}) {
  const { t } = useT("layout");
  const { push } = useNavigation();
  const rowMenu = useRowMenu();
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({
    id: entry.project.id,
  });

  return (
    <li
      ref={setNodeRef}
      style={{ transform: CSS.Translate.toString(transform), transition }}
      className={cn(
        "group/row relative transition-opacity duration-150 ease-ui-out motion-reduce:transition-none",
        isDragging && "z-10 opacity-40",
      )}
      {...attributes}
      {...listeners}
    >
      <AppLink
        href={href}
        data-mc="nav-item"
        draggable={false}
        aria-current={entry.active ? "page" : undefined}
        onContextMenu={(event) => {
          event.stopPropagation();
          rowMenu.openAtPointer(event);
        }}
        className={cn(
          "flex h-7 items-center gap-2 rounded-nav-item px-2 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
          entry.active
            ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
            : "text-sidebar-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
          isDragging && "pointer-events-none",
        )}
      >
        <span className="flex size-4 shrink-0 items-center justify-center">
          <ProjectIcon
            project={entry.project}
            size="sm"
            className={cn(
              entry.active ? "text-foreground" : "text-muted-foreground",
            )}
          />
        </span>
        <span className="min-w-0 flex-1 truncate">{entry.project.title}</span>
      </AppLink>
      {rowMenu.menu.point ? (
        <DropdownMenu open={rowMenu.menu.open} onOpenChange={rowMenu.onOpenChange}>
          <DropdownMenuContent align="start" anchor={rowMenu.anchor} className="w-48">
            <DropdownMenuItem onClick={() => push(href)}>
              <Folder />
              {t(($) => $.v1.open_project)}
            </DropdownMenuItem>
            {onRemove ? (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuItem onClick={onRemove}>
                  <EyeOff />
                  {t(($) => $.v1.remove_from_sidebar)}
                </DropdownMenuItem>
              </>
            ) : null}
          </DropdownMenuContent>
        </DropdownMenu>
      ) : null}
    </li>
  );
}

function CustomIssueViewRow({
  item,
  href,
  active,
  onNavigate,
  onRemove,
  onCopyLink,
}: {
  item: Extract<SidebarViewItem, { kind: "view" }>;
  href: string;
  active: boolean;
  onNavigate: () => void;
  onRemove: () => void;
  onCopyLink: () => void;
}) {
  const { t } = useT("layout");
  const rowMenu = useRowMenu();
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({
    id: item.id,
  });

  return (
    <li
      ref={setNodeRef}
      style={{ transform: CSS.Translate.toString(transform), transition }}
      className={cn(
        "group/row relative transition-opacity duration-150 ease-ui-out motion-reduce:transition-none",
        isDragging && "z-10 opacity-40",
      )}
      {...attributes}
      {...listeners}
    >
      <AppLink
        href={href}
        data-mc="nav-item"
        draggable={false}
        aria-current={active ? "page" : undefined}
        onClick={onNavigate}
        onContextMenu={(event) => {
          event.stopPropagation();
          rowMenu.openAtPointer(event);
        }}
        className={cn(
          "flex h-7 items-center gap-2 rounded-nav-item px-2 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
          active
            ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
            : "text-sidebar-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
          isDragging && "pointer-events-none",
        )}
      >
        <span className="flex size-4 shrink-0 items-center justify-center">
          <Layers
            aria-hidden="true"
            className={cn(
              "size-[14px] shrink-0",
              active ? "text-foreground" : "text-faint-foreground",
            )}
          />
        </span>
        <span className="min-w-0 flex-1 truncate">{item.view.name}</span>
      </AppLink>
      {rowMenu.menu.point ? (
        <DropdownMenu open={rowMenu.menu.open} onOpenChange={rowMenu.onOpenChange}>
          <DropdownMenuContent align="start" anchor={rowMenu.anchor} className="w-48">
            <DropdownMenuItem onClick={onCopyLink}>
              <Link2 />
              {t(($) => $.panels.work.view_copy_link)}
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem onClick={onRemove}>
              <EyeOff />
              {t(($) => $.v1.remove_from_sidebar)}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      ) : null}
    </li>
  );
}

function BuiltinIssueViewIcon({
  viewKey,
  active,
  sizeClass = "size-[15px]",
}: {
  viewKey: BuiltinViewKey;
  active: boolean;
  sizeClass?: string;
}) {
  const color = active ? "text-foreground" : "text-muted-foreground";
  if (viewKey === "working") {
    return <Bot aria-hidden="true" className={cn(sizeClass, "shrink-0", color)} />;
  }
  if (viewKey === "my_work") {
    return <CircleUser aria-hidden="true" className={cn(sizeClass, "shrink-0", color)} />;
  }
  return <ListTodo aria-hidden="true" className={cn(sizeClass, "shrink-0", color)} />;
}

/**
 * Dismissible on-demand runtime anomaly pill in the V1 sidebar footer. Renders
 * nothing while all runtimes are healthy; surfaces a single calm warning row
 * linking straight to Settings -> Runtimes when queued tasks wait on an offline
 * runtime, and lets the user dismiss it for the current incident count.
 */
function V1RuntimeAnomalyPill({
  wsId,
  waitingTasks,
}: {
  wsId: string;
  waitingTasks: number;
}) {
  const { t } = useT("layout");
  const p = useWorkspacePaths();
  const [dismissedCount, setDismissedCount] = useState<number | null>(null);

  useEffect(() => {
    if (waitingTasks <= 0 && dismissedCount !== null) {
      setDismissedCount(null);
    }
  }, [waitingTasks, dismissedCount]);

  useEffect(() => {
    setDismissedCount(null);
  }, [wsId]);

  if (waitingTasks <= 0 || (dismissedCount !== null && waitingTasks <= dismissedCount)) {
    return null;
  }

  return (
    <div
      data-slot="v1-runtime-anomaly"
      className="flex h-8 items-center gap-1 rounded-lg bg-warning-soft pr-0.5 pl-2 text-caption font-medium text-warning"
    >
      <AppLink
        href={p.runtimes()}
        className="flex min-w-0 flex-1 items-center gap-2 rounded-md py-1 transition-opacity outline-none hover:opacity-85 focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
      >
        <span className="flex size-4 shrink-0 items-center justify-center">
          <TriangleAlert aria-hidden="true" className="size-3.5 shrink-0" />
        </span>
        <span className="min-w-0 flex-1 truncate">
          {t(($) => $.panels.team.stuck, { count: waitingTasks })}
        </span>
      </AppLink>
      <button
        type="button"
        data-slot="v1-runtime-anomaly-dismiss"
        aria-label={t(($) => $.star_prompt.close)}
        onClick={() => setDismissedCount(waitingTasks)}
        className="inline-flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-md text-warning/80 transition-colors outline-none hover:bg-warning/15 hover:text-warning focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
      >
        <X aria-hidden="true" className="size-3.5" />
      </button>
    </div>
  );
}

function SortableCustomizeSectionRow({
  sectionKey,
  label,
  subtitle,
  visible,
  onToggle,
}: {
  sectionKey: V1SidebarSectionKey;
  label: string;
  subtitle: string;
  visible: boolean;
  onToggle: (next: boolean) => void;
}) {
  const { t } = useT("layout");
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({
    id: sectionKey,
  });

  return (
    <div
      ref={setNodeRef}
      data-slot="v1-customize-section-row"
      data-section-key={sectionKey}
      style={{ transform: CSS.Translate.toString(transform), transition }}
      className={cn(
        "flex h-8 items-center gap-1.5 rounded-md px-1 text-label transition-colors hover:bg-sidebar-accent/50",
        isDragging && "z-10 bg-surface-raised shadow-surface ring-1 ring-border opacity-90",
      )}
    >
      <button
        type="button"
        aria-label={t(($) => $.v1.drag_section_handle, { section: label })}
        className="inline-flex size-5 shrink-0 cursor-grab items-center justify-center rounded-sm text-faint-foreground outline-none hover:text-muted-foreground active:cursor-grabbing focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
        {...attributes}
        {...listeners}
      >
        <GripVertical aria-hidden="true" className="size-3.5" />
      </button>
      <span className="shrink-0 font-medium text-foreground">{label}</span>
      <span className="min-w-0 flex-1 truncate text-caption text-faint-foreground">{subtitle}</span>
      <Switch
        size="sm"
        checked={visible}
        aria-label={t(($) => $.v1.toggle_item_visibility, { name: label })}
        onCheckedChange={onToggle}
      />
    </div>
  );
}

function V1CustomizeSidebarPopover({
  open,
  onOpenChange,
  anchorRef,
  prefs,
  docsEnabled,
  onSetTopItemVisible,
  onSetSectionVisible,
  onReorderSections,
  onResetLayout,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  anchorRef: RefObject<HTMLDivElement | null>;
  prefs: V1WorkspaceSidebarPrefs;
  docsEnabled: boolean;
  onSetTopItemVisible: (item: V1TopGlobalItemKey, visible: boolean) => void;
  onSetSectionVisible: (section: V1SidebarSectionKey, visible: boolean) => void;
  onReorderSections: (ordered: V1SidebarSectionKey[]) => void;
  onResetLayout: () => void;
}) {
  const { t } = useT("layout");
  const sensors = useSensors(useSensor(PointerSensor, { activationConstraint: { distance: 4 } }));
  const hiddenSet = useMemo(() => new Set(prefs.hiddenSections), [prefs.hiddenSections]);
  const isDefault = isV1SidebarLayoutDefault(prefs);

  const sectionMeta = useMemo<Record<V1SidebarSectionKey, { label: string; subtitle: string }>>(
    () => ({
      pinned: {
        label: t(($) => $.sidebar.pinned_label),
        subtitle: t(($) => $.v1.section_sub_pinned),
      },
      agents: {
        label: t(($) => $.nav.agents),
        subtitle: t(($) => $.v1.section_sub_agents),
      },
      projects: {
        label: t(($) => $.nav.projects),
        subtitle: t(($) => $.v1.section_sub_projects),
      },
      issues: {
        label: t(($) => $.nav.issues),
        subtitle: t(($) => $.v1.section_sub_issues),
      },
    }),
    [t],
  );

  const handleDragEnd = useCallback(
    (event: DragEndEvent) => {
      const { active, over } = event;
      if (!over || active.id === over.id) return;
      const oldIndex = prefs.sectionOrder.indexOf(active.id as V1SidebarSectionKey);
      const newIndex = prefs.sectionOrder.indexOf(over.id as V1SidebarSectionKey);
      if (oldIndex === -1 || newIndex === -1) return;
      onReorderSections(arrayMove(prefs.sectionOrder, oldIndex, newIndex));
    },
    [onReorderSections, prefs.sectionOrder],
  );

  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      <PopoverContent
        data-slot="v1-customize-sidebar-popover"
        anchor={anchorRef}
        side="right"
        align="start"
        sideOffset={6}
        alignOffset={6}
        collisionPadding={12}
        className="w-[292px] gap-0 p-3"
      >
        <div className="mb-2.5 flex items-center justify-between">
          <span className="text-label font-semibold text-foreground">
            {t(($) => $.v1.customize_sidebar_title)}
          </span>
          <button
            type="button"
            disabled={isDefault}
            onClick={onResetLayout}
            className={cn(
              "inline-flex items-center gap-1 rounded-sm px-1.5 py-0.5 text-micro transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
              isDefault
                ? "cursor-default text-faint-foreground"
                : "cursor-pointer text-muted-foreground hover:bg-sidebar-accent hover:text-foreground",
            )}
          >
            <RotateCcw aria-hidden="true" className="size-3" />
            {t(($) => $.v1.reset_sidebar_layout)}
          </button>
        </div>

        {/* Group 1: Top global entries */}
        <div className="space-y-0.5">
          <div className="px-1 pb-1 text-micro font-medium text-faint-foreground">
            {t(($) => $.v1.top_entries_label)}
          </div>
          <div className="flex h-8 items-center justify-between rounded-md px-1.5 text-label">
            <div className="flex items-center gap-2 text-foreground">
              <Inbox aria-hidden="true" className="size-3.5 text-muted-foreground" />
              <span>{t(($) => $.nav.inbox)}</span>
            </div>
            <span className="inline-flex items-center gap-1 text-micro text-faint-foreground">
              <Lock aria-hidden="true" className="size-2.5" />
              {t(($) => $.v1.always_shown)}
            </span>
          </div>
          {docsEnabled ? (
            <div className="flex h-8 items-center justify-between rounded-md px-1.5 text-label">
              <div className="flex items-center gap-2 text-foreground">
                <FileText aria-hidden="true" className="size-3.5 text-muted-foreground" />
                <span>{t(($) => $.nav.docs)}</span>
              </div>
              <Switch
                size="sm"
                checked={prefs.showDocs}
                aria-label={t(($) => $.v1.toggle_item_visibility, { name: t(($) => $.nav.docs) })}
                onCheckedChange={(checked) => onSetTopItemVisible("docs", checked)}
              />
            </div>
          ) : null}
          <div className="flex h-8 items-center justify-between rounded-md px-1.5 text-label">
            <div className="flex items-center gap-2 text-foreground">
              <Zap aria-hidden="true" className="size-3.5 text-muted-foreground" />
              <span>{t(($) => $.v1.automation)}</span>
            </div>
            <Switch
              size="sm"
              checked={prefs.showAutomation}
              aria-label={t(($) => $.v1.toggle_item_visibility, {
                name: t(($) => $.v1.automation),
              })}
              onCheckedChange={(checked) => onSetTopItemVisible("automation", checked)}
            />
          </div>
        </div>

        {/* Group 2: Reorderable & toggleable sidebar sections */}
        <div className="mt-2.5 border-t border-border pt-2.5">
          <div className="flex items-center justify-between px-1 pb-1 text-micro font-medium text-faint-foreground">
            <span>{t(($) => $.v1.sidebar_sections_label)}</span>
            <span>{t(($) => $.v1.drag_to_reorder)}</span>
          </div>
          <DndContext
            sensors={sensors}
            collisionDetection={closestCenter}
            onDragEnd={handleDragEnd}
          >
            <SortableContext items={prefs.sectionOrder} strategy={verticalListSortingStrategy}>
              <div className="space-y-0.5">
                {prefs.sectionOrder.map((sectionKey) => {
                  const meta = sectionMeta[sectionKey];
                  return (
                    <SortableCustomizeSectionRow
                      key={sectionKey}
                      sectionKey={sectionKey}
                      label={meta.label}
                      subtitle={meta.subtitle}
                      visible={!hiddenSet.has(sectionKey)}
                      onToggle={(checked) => onSetSectionVisible(sectionKey, checked)}
                    />
                  );
                })}
              </div>
            </SortableContext>
          </DndContext>
        </div>

        {/* Footer sync hint */}
        <div className="mt-2.5 flex items-center gap-1.5 border-t border-border px-1 pt-2 text-micro text-faint-foreground">
          <Cloud aria-hidden="true" className="size-3 shrink-0" />
          <span>{t(($) => $.v1.customize_sync_hint)}</span>
        </div>
      </PopoverContent>
    </Popover>
  );
}

type SidebarContextTarget =
  | { kind: "blank" }
  | { kind: "top"; item: "inbox" | V1TopGlobalItemKey }
  | { kind: "section"; section: V1SidebarSectionKey };

function V1WorkspaceSidebarContent({
  showCollapseButton,
  footerSlot,
}: {
  showCollapseButton: boolean;
  footerSlot?: ReactNode;
}) {
  const { t } = useT("layout");
  const p = useWorkspacePaths();
  const { pathname, searchParams, push, getShareableUrl } = useNavigation();
  const shell = useAppShell();
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const docsEnabled = deriveDocsEnabled(workspace);
  const userId = useAuthStore((s) => s.user?.id);
  const guest = useIsGuest(wsId || undefined);
  const memberWsId = !guest && wsId ? wsId : undefined;
  const openModal = useModalStore((s) => s.open);

  const inboxUnreadRaw = useInboxUnreadCount(wsId || undefined);
  useInboxSnoozeWake(wsId || undefined);
  const { data: taskSnapshot } = useQuery({
    ...agentTaskSnapshotOptions(memberWsId ?? ""),
    enabled: !!memberWsId,
  });
  const { data: rawInboxItems } = useQuery({
    ...inboxListOptions(wsId),
    enabled: !!wsId,
  });
  const { data: subscribedIssueList = [] } = useQuery({
    ...subscribedIssueIdsOptions(memberWsId ?? ""),
    enabled: !!memberWsId,
  });
  const { data: snoozedRows = [] } = useQuery({
    ...snoozedInboxOptions(memberWsId ?? ""),
    enabled: !!memberWsId,
  });
  const activeWorkingIssueIds = useMemo(
    () =>
      taskSnapshot
        ? new Set(deriveIssueSurfaceActivity(taskSnapshot).activityByIssueId.keys())
        : new Set<string>(),
    [taskSnapshot],
  );
  const subscribedIssueIds = useMemo(
    () => new Set(subscribedIssueList),
    [subscribedIssueList],
  );
  const snoozedIssueIds = useMemo(
    () => new Set(snoozedRows.map((row) => row.issue_id)),
    [snoozedRows],
  );
  const inboxWorkingCount = useMemo(() => {
    if (!memberWsId || activeWorkingIssueIds.size === 0) return 0;
    return countV1InboxWorking({
      inboxItems: rawInboxItems ? deduplicateInboxItems(rawInboxItems) : [],
      activeIssueIds: activeWorkingIssueIds,
      subscribedIssueIds,
      snoozedIssueIds,
    });
  }, [memberWsId, rawInboxItems, activeWorkingIssueIds, subscribedIssueIds, snoozedIssueIds]);
  const inboxUnread = useMemo(() => {
    if (!rawInboxItems) return inboxUnreadRaw;
    return countV1NeedsMeUnread(deduplicateInboxItems(rawInboxItems), activeWorkingIssueIds);
  }, [rawInboxItems, inboxUnreadRaw, activeWorkingIssueIds]);

  const prefs = useV1SidebarPrefs(wsId);
  const v1Actions = useV1SidebarActions(wsId);

  const headerAnchorRef = useRef<HTMLDivElement>(null);
  const [customizeOpen, setCustomizeOpen] = useState(false);
  const sidebarMenu = useRowMenu();
  const [sidebarMenuTarget, setSidebarMenuTarget] = useState<SidebarContextTarget | null>(null);
  const openSidebarMenu = useCallback(
    (event: ReactMouseEvent<HTMLElement>, target: SidebarContextTarget) => {
      if (guest || !wsId) return;
      event.stopPropagation();
      setSidebarMenuTarget(target);
      sidebarMenu.openAtPointer(event);
    },
    [guest, wsId, sidebarMenu],
  );

  const hiddenSectionSet = useMemo(
    () => new Set<V1SidebarSectionKey>(guest ? [] : prefs.hiddenSections),
    [guest, prefs.hiddenSections],
  );
  const orderedSections = useMemo<readonly V1SidebarSectionKey[]>(
    () => (guest ? ["projects", "issues"] : prefs.sectionOrder),
    [guest, prefs.sectionOrder],
  );

  const sidebarViews = useSidebarViews(wsId, userId ?? undefined);
  const builtinNav = useBuiltinViewNavigation();
  const builtinLabel = useBuiltinViewLabel();
  const activeViewsByContainer = useActiveIssueViewStore((s) => s.active);
  const setActiveView = useActiveIssueViewStore((s) => s.setActive);
  const workspaceViewKey = issueViewContainerKey(wsId, WORKSPACE_SCOPE);
  const activeWorkspaceView = activeViewsByContainer[workspaceViewKey] ?? null;

  const dndSensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 5 } }),
  );
  const { arm: armClickGuard, release: releaseClickGuard } = useDragClickGuard();

  const issueSegment = routeSegmentAfter(pathname, p.issues());
  const { data: currentIssue } = useQuery({
    ...issueDetailOptions(wsId, issueSegment ?? ""),
    enabled: false,
  });
  const currentIssueId = issueSegment
    ? (currentIssue?.id ?? (isIssueUuid(issueSegment) ? issueSegment : null))
    : null;
  const pins = usePanelPins(wsId || undefined, userId ?? undefined, pathname, currentIssueId);

  const { agents, byAgent, stuck } = useTeamAgentStatus(memberWsId);
  const waitingTasks = stuck.reduce(
    (total, agent) => total + (byAgent.get(agent.id)?.queuedCount ?? 0),
    0,
  );
  const { data: squads = EMPTY_SQUADS } = useQuery({
    ...squadListOptions(memberWsId ?? ""),
    enabled: !!memberWsId,
  });
  const { data: sessions = EMPTY_SESSIONS } = useQuery({
    ...chatSessionsOptions(memberWsId ?? ""),
    enabled: !!memberWsId,
  });
  const { data: projects = EMPTY_PROJECTS } = useQuery({
    ...projectListOptions(wsId),
    enabled: !!wsId,
  });
  const { data: allViews = EMPTY_VIEWS } = useQuery({
    ...issueViewEverywhereOptions(wsId),
    enabled: !!wsId && !guest,
  });
  const { data: workingIssueIds = EMPTY_WORKING_IDS } = useQuery({
    ...workspaceWorkingAgentsOptions(wsId, "issue"),
    enabled: !!wsId,
    select: extractWorkingIssueIds,
  });
  const workingCount = workingIssueIds.length;

  // Determine active agent/squad key strictly by target entity so a squad
  // never steals its leader agent's chat highlight (and two squads with the
  // same leader remain completely distinct).
  const activeAgentKey = useMemo<V1AgentEntryKey | null>(() => {
    const squadId = routeSegmentAfter(pathname, p.squads());
    if (squadId) return squadEntryKey(squadId);
    const agentId = routeSegmentAfter(pathname, p.agents());
    if (agentId && agentId !== "new") return agentEntryKey(agentId);
    if (pathname === p.chat()) {
      const sessionId = searchParams.get("session");
      const queryAgentId = searchParams.get("agent");
      const resolvedAgentId =
        (sessionId ? sessions.find((s) => s.id === sessionId)?.agent_id : null) ?? queryAgentId;
      if (resolvedAgentId) return agentEntryKey(resolvedAgentId);
    }
    return null;
  }, [pathname, searchParams, p, sessions]);

  const activeProjectId = routeSegmentAfter(pathname, p.projects());

  const { visible: visibleAgents, totalCount: totalAgentCount } = useMemo(
    () =>
      resolveV1SidebarAgents({
        agents,
        squads,
        sessions,
        byAgent,
        activeKey: activeAgentKey,
        userId,
        prefs,
      }),
    [agents, squads, sessions, byAgent, activeAgentKey, userId, prefs],
  );

  const effectiveActivePinnedRoute = !hiddenSectionSet.has("pinned") && pins.isActivePinnedRoute;

  const { visible: visibleProjects, totalCount: totalProjectCount } = useMemo(
    () =>
      resolveV1SidebarProjects({
        projects,
        activeProjectId: effectiveActivePinnedRoute ? null : activeProjectId,
        userId,
        guest,
        prefs,
      }),
    [projects, activeProjectId, effectiveActivePinnedRoute, userId, guest, prefs],
  );

  const pinnedAgentEntries = useMemo(
    () => visibleAgents.filter((entry) => entry.pinned),
    [visibleAgents],
  );
  const pinnedAgentKeys = useMemo(
    () => pinnedAgentEntries.map((entry) => entry.key),
    [pinnedAgentEntries],
  );
  const recentAgentEntries = useMemo(
    () => visibleAgents.filter((entry) => !entry.pinned),
    [visibleAgents],
  );
  const visibleProjectIds = useMemo(
    () => visibleProjects.map((entry) => entry.project.id),
    [visibleProjects],
  );
  const customIssueViews = useMemo(
    () =>
      guest
        ? []
        : sidebarViews.items.filter(
            (item): item is Extract<SidebarViewItem, { kind: "view" }> => item.kind === "view",
          ),
    [guest, sidebarViews.items],
  );
  const customIssueViewIds = useMemo(
    () => customIssueViews.map((item) => item.id),
    [customIssueViews],
  );
  const totalViewsCount = allViews.length + BUILTIN_VIEW_KEYS.length;

  const handleSortDragStart = useCallback(() => {
    armClickGuard();
    document.documentElement.setAttribute("data-dnd-dragging", "true");
  }, [armClickGuard]);

  const handleSortDragCancel = useCallback(() => {
    releaseClickGuard();
    document.documentElement.removeAttribute("data-dnd-dragging");
  }, [releaseClickGuard]);

  const handlePinnedAgentDragEnd = useCallback(
    (event: DragEndEvent) => {
      releaseClickGuard();
      document.documentElement.removeAttribute("data-dnd-dragging");
      if (!wsId) return;
      const { active, over } = event;
      if (!over || active.id === over.id) return;
      const oldIndex = pinnedAgentKeys.indexOf(active.id as V1AgentEntryKey);
      const newIndex = pinnedAgentKeys.indexOf(over.id as V1AgentEntryKey);
      if (oldIndex === -1 || newIndex === -1) return;
      v1Actions.reorderPinnedAgents(arrayMove(pinnedAgentKeys, oldIndex, newIndex));
    },
    [releaseClickGuard, v1Actions, pinnedAgentKeys, wsId],
  );

  const handleProjectDragEnd = useCallback(
    (event: DragEndEvent) => {
      releaseClickGuard();
      document.documentElement.removeAttribute("data-dnd-dragging");
      if (!wsId) return;
      const { active, over } = event;
      if (!over || active.id === over.id) return;
      const oldIndex = visibleProjectIds.indexOf(String(active.id));
      const newIndex = visibleProjectIds.indexOf(String(over.id));
      if (oldIndex === -1 || newIndex === -1) return;
      v1Actions.reorderProjects(arrayMove(visibleProjectIds, oldIndex, newIndex));
    },
    [releaseClickGuard, v1Actions, visibleProjectIds, wsId],
  );

  const handleCustomViewDragEnd = useCallback(
    (event: DragEndEvent) => {
      releaseClickGuard();
      document.documentElement.removeAttribute("data-dnd-dragging");
      const { active, over } = event;
      if (!over || active.id === over.id) return;
      const oldIndex = customIssueViewIds.indexOf(String(active.id));
      const newIndex = customIssueViewIds.indexOf(String(over.id));
      if (oldIndex === -1 || newIndex === -1) return;
      sidebarViews.reorder(arrayMove(customIssueViewIds, oldIndex, newIndex));
    },
    [releaseClickGuard, sidebarViews, customIssueViewIds],
  );

  const onInbox = isPathWithin(pathname, p.inbox());
  const onDocs = isPathWithin(pathname, p.docs());
  const onAutomation = isPathWithin(pathname, p.autopilots());
  const onRuntimes = isPathWithin(pathname, p.runtimes());
  const onUsage = isPathWithin(pathname, p.usage());
  const onSettings = isPathWithin(pathname, p.settings());
  const onAllAgents = pathname === p.agents() || pathname === p.squads();
  const onAllProjects = pathname === p.projects();
  const onAllViews = pathname === p.views();

  const isBuiltinViewActive = (key: BuiltinViewKey): boolean => {
    if (effectiveActivePinnedRoute) return false;
    if (key === "working") {
      return pathname === p.issues() && activeWorkspaceView === "working";
    }
    if (key === "my_work") {
      return (
        pathname === p.myIssues() ||
        (pathname === p.issues() && activeWorkspaceView === "my_work")
      );
    }
    return (
      (pathname === p.issues() && activeWorkspaceView === null) ||
      (isPathWithin(pathname, p.issues()) && pathname !== p.issues())
    );
  };

  const sectionLabelFor = (section: V1SidebarSectionKey): string => {
    if (section === "pinned") return t(($) => $.sidebar.pinned_label);
    if (section === "agents") return t(($) => $.nav.agents);
    if (section === "projects") return t(($) => $.nav.projects);
    return t(($) => $.nav.issues);
  };

  const renderAgentRow = (entry: V1SidebarAgentEntry, draggable: boolean) => {
    const primaryHref =
      entry.kind === "squad"
        ? p.squadDetail(entry.squad.id)
        : chatHrefForAgent(p.chat(), sessions, entry.agent.id);
    const profileHref =
      entry.kind === "squad"
        ? p.squadDetail(entry.squad.id)
        : p.agentDetail(entry.agent.id);
    return (
      <AgentSidebarRow
        key={entry.key}
        entry={entry}
        primaryHref={primaryHref}
        profileHref={profileHref}
        draggable={draggable}
        onTogglePin={() => v1Actions.setAgentPinned(entry.key, !entry.pinned)}
        onDismiss={() => v1Actions.dismissAgent(entry.key, Math.max(Date.now(), entry.recentAt))}
      />
    );
  };

  const headerActionBtnClass =
    "inline-flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors outline-none hover:bg-sidebar-accent/70 hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring [&_svg]:size-3.5";
  const dockIconClass = (active: boolean) =>
    cn(
      "relative inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-md transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
      active
        ? "bg-sidebar-accent text-sidebar-accent-foreground"
        : "text-muted-foreground hover:bg-sidebar-accent/70 hover:text-foreground",
    );

  const renderSection = (sectionKey: V1SidebarSectionKey): ReactNode => {
    if (hiddenSectionSet.has(sectionKey)) return null;

    if (sectionKey === "pinned") {
      if (!wsId || pins.visible.length === 0) return null;
      return (
        <IssueContextMenuProvider key="pinned">
          <div
            className="shrink-0 [&_[data-pinned-section]]:mt-4"
            onContextMenu={(event) => {
              const target = event.target as HTMLElement | null;
              if (target?.closest("[data-pinned-section] > div:first-child")) {
                openSidebarMenu(event, { kind: "section", section: "pinned" });
              }
            }}
          >
            <PinnedSection pins={pins} wsId={wsId} variant="v1" />
          </div>
        </IssueContextMenuProvider>
      );
    }

    if (sectionKey === "agents") {
      if (guest || !wsId) return null;
      return (
        <section
          key="agents"
          className="group/section mt-4 shrink-0"
          aria-label={t(($) => $.nav.agents)}
        >
          <div
            onContextMenu={(event) => openSidebarMenu(event, { kind: "section", section: "agents" })}
            className="mb-0.5 flex items-center justify-between pr-0.5 pl-2"
          >
            <button
              type="button"
              aria-expanded={!prefs.agentsCollapsed}
              onClick={() => v1Actions.setSectionCollapsed("agents", !prefs.agentsCollapsed)}
              className="inline-flex items-center gap-1 text-micro font-medium text-faint-foreground transition-colors hover:text-muted-foreground"
            >
              <span>{t(($) => $.nav.agents)}</span>
              <ChevronRight
                className={cn(
                  "size-3 transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                  !prefs.agentsCollapsed && "rotate-90",
                )}
                aria-hidden="true"
              />
            </button>
            <div className={V1_SECTION_ACTIONS_REVEAL_CLASS}>
              <TooltipHint label={t(($) => $.panels.team.new_agent)} side="top">
                <button
                  type="button"
                  aria-label={t(($) => $.panels.team.new_agent)}
                  onClick={() => push(p.newAgent())}
                  className={V1_SECTION_ACTION_BUTTON_CLASS}
                >
                  <Plus className="size-3.5" aria-hidden="true" />
                </button>
              </TooltipHint>
            </div>
          </div>
          <PanelDisclosure open={!prefs.agentsCollapsed}>
            {totalAgentCount === 0 ? (
              <div className="space-y-0.5 pt-0.5">
                <p className="px-2 py-1 text-caption text-faint-foreground">
                  {t(($) => $.v1.no_agents)}
                </p>
                <button
                  type="button"
                  onClick={() => push(p.newAgent())}
                  className="flex h-7 w-full cursor-pointer items-center gap-2 rounded-nav-item px-2 text-label text-muted-foreground transition-colors outline-none hover:bg-sidebar-accent/60 hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
                >
                  <span className="flex size-4 shrink-0 items-center justify-center">
                    <Plus className="size-3.5" aria-hidden="true" />
                  </span>
                  <span className="min-w-0 truncate">{t(($) => $.v1.create_first_agent)}</span>
                </button>
              </div>
            ) : visibleAgents.length === 0 ? (
              <div className="space-y-0.5 pt-0.5">
                <p className="px-2 py-1 text-caption text-muted-foreground">
                  {t(($) => $.v1.no_recent_agents)}
                </p>
                <AppLink
                  href={p.agents()}
                  data-mc="nav-item"
                  aria-current={onAllAgents ? "page" : undefined}
                  className={cn(
                    "flex h-7 items-center gap-2 rounded-nav-item px-2 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                    onAllAgents
                      ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                      : "bg-sidebar-accent/45 font-medium text-sidebar-foreground hover:bg-sidebar-accent/70 hover:text-foreground",
                  )}
                >
                  <span className="flex size-4 shrink-0 items-center justify-center">
                    <ArrowRight className="size-3.5 text-muted-foreground" aria-hidden="true" />
                  </span>
                  <span className="min-w-0 flex-1 truncate">
                    {t(($) => $.v1.browse_agents_to_chat, { count: totalAgentCount })}
                  </span>
                </AppLink>
                <button
                  type="button"
                  onClick={() => push(p.newAgent())}
                  className="flex h-[26px] w-full cursor-pointer items-center gap-2 rounded-nav-item px-2 text-caption text-faint-foreground transition-colors outline-none hover:bg-sidebar-accent/60 hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
                >
                  <span className="flex size-4 shrink-0 items-center justify-center">
                    <Plus className="size-3" aria-hidden="true" />
                  </span>
                  <span className="min-w-0 truncate">{t(($) => $.panels.team.new_agent)}</span>
                </button>
              </div>
            ) : (
              <ul className="space-y-px">
                {pinnedAgentEntries.length > 0 ? (
                  <DndContext
                    sensors={dndSensors}
                    collisionDetection={closestCenter}
                    onDragStart={handleSortDragStart}
                    onDragEnd={handlePinnedAgentDragEnd}
                    onDragCancel={handleSortDragCancel}
                  >
                    <SortableContext
                      items={pinnedAgentKeys}
                      strategy={verticalListSortingStrategy}
                    >
                      {pinnedAgentEntries.map((entry) => renderAgentRow(entry, true))}
                    </SortableContext>
                  </DndContext>
                ) : null}
                {recentAgentEntries.map((entry) => renderAgentRow(entry, false))}
                <li>
                  <AppLink
                    href={p.agents()}
                    data-mc="nav-item"
                    aria-current={onAllAgents ? "page" : undefined}
                    className={cn(
                      "flex h-[26px] items-center justify-between rounded-nav-item px-2 text-caption transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                      onAllAgents
                        ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                        : "text-faint-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
                    )}
                  >
                    <span className="flex min-w-0 items-center gap-2">
                      <span className="flex size-4 shrink-0 items-center justify-center">
                        <MoreHorizontal className="size-3.5 shrink-0" aria-hidden="true" />
                      </span>
                      <span className="truncate">{t(($) => $.v1.all_agents)}</span>
                    </span>
                    <span className="shrink-0 tabular-nums">{totalAgentCount}</span>
                  </AppLink>
                </li>
              </ul>
            )}
          </PanelDisclosure>
        </section>
      );
    }

    if (sectionKey === "projects") {
      if (!wsId) return null;
      return (
        <section
          key="projects"
          className="group/section mt-4 shrink-0"
          aria-label={t(($) => $.nav.projects)}
        >
          <div
            onContextMenu={(event) =>
              openSidebarMenu(event, { kind: "section", section: "projects" })
            }
            className="mb-0.5 flex items-center justify-between pr-0.5 pl-2"
          >
            <button
              type="button"
              aria-expanded={!prefs.projectsCollapsed}
              onClick={() => v1Actions.setSectionCollapsed("projects", !prefs.projectsCollapsed)}
              className="inline-flex items-center gap-1 text-micro font-medium text-faint-foreground transition-colors hover:text-muted-foreground"
            >
              <span>
                {guest ? t(($) => $.panels.work.shared_projects) : t(($) => $.nav.projects)}
              </span>
              <ChevronRight
                className={cn(
                  "size-3 transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                  !prefs.projectsCollapsed && "rotate-90",
                )}
                aria-hidden="true"
              />
            </button>
            {!guest ? (
              <div className={V1_SECTION_ACTIONS_REVEAL_CLASS}>
                <TooltipHint label={t(($) => $.panels.work.new_project)} side="top">
                  <button
                    type="button"
                    aria-label={t(($) => $.panels.work.new_project)}
                    onClick={() => openModal("create-project")}
                    className={V1_SECTION_ACTION_BUTTON_CLASS}
                  >
                    <Plus className="size-3.5" aria-hidden="true" />
                  </button>
                </TooltipHint>
              </div>
            ) : null}
          </div>
          <PanelDisclosure open={!prefs.projectsCollapsed}>
            {totalProjectCount === 0 ? (
              <div className="space-y-0.5 pt-0.5">
                <p className="px-2 py-1 text-caption text-faint-foreground">
                  {t(($) => $.v1.no_projects)}
                </p>
                {!guest ? (
                  <button
                    type="button"
                    onClick={() => openModal("create-project")}
                    className="flex h-7 w-full cursor-pointer items-center gap-2 rounded-nav-item px-2 text-label text-muted-foreground transition-colors outline-none hover:bg-sidebar-accent/60 hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
                  >
                    <span className="flex size-4 shrink-0 items-center justify-center">
                      <Plus className="size-3.5" aria-hidden="true" />
                    </span>
                    <span className="min-w-0 truncate">{t(($) => $.v1.create_first_project)}</span>
                  </button>
                ) : null}
              </div>
            ) : visibleProjects.length === 0 ? (
              <div className="space-y-0.5 pt-0.5">
                <p className="px-2 py-1 text-caption text-muted-foreground">
                  {t(($) => $.v1.no_sidebar_projects)}
                </p>
                {!guest ? (
                  <>
                    <AppLink
                      href={p.projects()}
                      data-mc="nav-item"
                      aria-current={onAllProjects ? "page" : undefined}
                      className={cn(
                        "flex h-7 items-center gap-2 rounded-nav-item px-2 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                        onAllProjects
                          ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                          : "bg-sidebar-accent/45 font-medium text-sidebar-foreground hover:bg-sidebar-accent/70 hover:text-foreground",
                      )}
                    >
                      <span className="flex size-4 shrink-0 items-center justify-center">
                        <ArrowRight className="size-3.5 text-muted-foreground" aria-hidden="true" />
                      </span>
                      <span className="min-w-0 flex-1 truncate">
                        {t(($) => $.v1.browse_projects, { count: totalProjectCount })}
                      </span>
                    </AppLink>
                    <button
                      type="button"
                      onClick={() => openModal("create-project")}
                      className="flex h-[26px] w-full cursor-pointer items-center gap-2 rounded-nav-item px-2 text-caption text-faint-foreground transition-colors outline-none hover:bg-sidebar-accent/60 hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
                    >
                      <span className="flex size-4 shrink-0 items-center justify-center">
                        <Plus className="size-3" aria-hidden="true" />
                      </span>
                      <span className="min-w-0 truncate">{t(($) => $.panels.work.new_project)}</span>
                    </button>
                  </>
                ) : null}
              </div>
            ) : (
              <DndContext
                sensors={dndSensors}
                collisionDetection={closestCenter}
                onDragStart={handleSortDragStart}
                onDragEnd={handleProjectDragEnd}
                onDragCancel={handleSortDragCancel}
              >
                <SortableContext
                  items={visibleProjectIds}
                  strategy={verticalListSortingStrategy}
                >
                  <ul className="space-y-px">
                    {visibleProjects.map((entry) => (
                      <ProjectSidebarRow
                        key={entry.project.id}
                        entry={entry}
                        href={p.projectDetail(entry.project.id)}
                        onRemove={guest ? undefined : () => v1Actions.removeProject(entry.project.id)}
                      />
                    ))}
                    {!guest ? (
                      <li>
                        <AppLink
                          href={p.projects()}
                          data-mc="nav-item"
                          aria-current={onAllProjects ? "page" : undefined}
                          className={cn(
                            "flex h-[26px] items-center justify-between rounded-nav-item px-2 text-caption transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                            onAllProjects
                              ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                              : "text-faint-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
                          )}
                        >
                          <span className="flex min-w-0 items-center gap-2">
                            <span className="flex size-4 shrink-0 items-center justify-center">
                              <MoreHorizontal className="size-3.5 shrink-0" aria-hidden="true" />
                            </span>
                            <span className="truncate">{t(($) => $.v1.all_projects)}</span>
                          </span>
                          <span className="shrink-0 tabular-nums">{totalProjectCount}</span>
                        </AppLink>
                      </li>
                    ) : null}
                  </ul>
                </SortableContext>
              </DndContext>
            )}
          </PanelDisclosure>
        </section>
      );
    }

    if (!wsId) return null;
    return (
      <section
        key="issues"
        className="group/section mt-4 shrink-0"
        aria-label={t(($) => $.nav.issues)}
      >
        <div
          onContextMenu={(event) => openSidebarMenu(event, { kind: "section", section: "issues" })}
          className="mb-0.5 flex items-center justify-between pr-0.5 pl-2"
        >
          <button
            type="button"
            aria-expanded={!prefs.issuesCollapsed}
            onClick={() => v1Actions.setSectionCollapsed("issues", !prefs.issuesCollapsed)}
            className="inline-flex items-center gap-1 text-micro font-medium text-faint-foreground transition-colors hover:text-muted-foreground"
          >
            <span>{t(($) => $.nav.issues)}</span>
            <ChevronRight
              className={cn(
                "size-3 transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                !prefs.issuesCollapsed && "rotate-90",
              )}
              aria-hidden="true"
            />
          </button>
          <div className="flex items-center gap-1">
            {prefs.issuesCollapsed && workingCount > 0 ? (
              <span
                data-slot="v1-issues-collapsed-working-count"
                className="inline-flex items-center gap-1 pr-0.5 text-micro font-medium tabular-nums text-muted-foreground"
              >
                <span aria-hidden="true" className="size-1.5 rounded-full bg-warning" />
                {workingCount}
              </span>
            ) : null}
            {!guest ? (
              <div className={V1_SECTION_ACTIONS_REVEAL_CLASS}>
                <TooltipHint label={t(($) => $.sidebar.new_issue)} side="top">
                  <button
                    type="button"
                    aria-label={t(($) => $.sidebar.new_issue)}
                    onClick={() => openModal("create-issue")}
                    className={V1_SECTION_ACTION_BUTTON_CLASS}
                  >
                    <Plus className="size-3.5" aria-hidden="true" />
                  </button>
                </TooltipHint>
              </div>
            ) : null}
          </div>
        </div>
        <PanelDisclosure open={!prefs.issuesCollapsed}>
          <ul className="space-y-px">
            {V1_CORE_ISSUE_VIEWS.map((viewKey) => {
              const active = isBuiltinViewActive(viewKey);
              return (
                <li key={viewKey}>
                  <AppLink
                    href={builtinNav.hrefFor(viewKey)}
                    data-mc="nav-item"
                    aria-current={active ? "page" : undefined}
                    onClick={() => builtinNav.prepare(viewKey)}
                    className={cn(
                      "flex h-7 items-center gap-2 rounded-nav-item px-2 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                      active
                        ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                        : "text-sidebar-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
                    )}
                  >
                    <span className="flex size-4 shrink-0 items-center justify-center">
                      <BuiltinIssueViewIcon viewKey={viewKey} active={active} />
                    </span>
                    <span className="min-w-0 flex-1 truncate">{builtinLabel(viewKey)}</span>
                    {viewKey === "working" && workingCount > 0 ? (
                      <span
                        data-slot="v1-working-count"
                        className="inline-flex shrink-0 items-center gap-1 text-micro font-medium tabular-nums text-muted-foreground"
                      >
                        <span aria-hidden="true" className="size-1.5 rounded-full bg-warning" />
                        {workingCount}
                      </span>
                    ) : null}
                  </AppLink>
                </li>
              );
            })}
            {customIssueViews.length > 0 ? (
              <DndContext
                sensors={dndSensors}
                collisionDetection={closestCenter}
                onDragStart={handleSortDragStart}
                onDragEnd={handleCustomViewDragEnd}
                onDragCancel={handleSortDragCancel}
              >
                <SortableContext
                  items={customIssueViewIds}
                  strategy={verticalListSortingStrategy}
                >
                  {customIssueViews.map((item) => {
                    const target = issueViewTarget(wsId, item.view, p);
                    const active =
                      !effectiveActivePinnedRoute &&
                      pathname === target.path &&
                      activeViewsByContainer[target.containerKey] === item.view.id;
                    return (
                      <CustomIssueViewRow
                        key={item.id}
                        item={item}
                        href={target.href}
                        active={active}
                        onNavigate={() => setActiveView(target.containerKey, item.view.id)}
                        onRemove={() => sidebarViews.unstar(item.id)}
                        onCopyLink={() => {
                          void copyText(getShareableUrl(target.href)).then((ok) => {
                            if (ok) toast.success(t(($) => $.rail.link_copied));
                          });
                        }}
                      />
                    );
                  })}
                </SortableContext>
              </DndContext>
            ) : null}
            {!guest ? (
              <li>
                <AppLink
                  href={p.views()}
                  data-mc="nav-item"
                  aria-current={onAllViews ? "page" : undefined}
                  className={cn(
                    "flex h-[26px] items-center justify-between rounded-nav-item px-2 text-caption transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                    onAllViews
                      ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                      : "text-faint-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
                  )}
                >
                  <span className="flex min-w-0 items-center gap-2">
                    <span className="flex size-4 shrink-0 items-center justify-center">
                      <MoreHorizontal className="size-3.5 shrink-0" aria-hidden="true" />
                    </span>
                    <span className="truncate">{t(($) => $.panels.work.all_views)}</span>
                  </span>
                  {totalViewsCount > 0 ? (
                    <span className="shrink-0 tabular-nums">{totalViewsCount}</span>
                  ) : null}
                </AppLink>
              </li>
            ) : null}
          </ul>
        </PanelDisclosure>
      </section>
    );
  };

  return (
    <div data-slot="v1-workspace-sidebar" className="flex min-h-0 flex-1 flex-col">
      {/* Workspace switcher + inline quick actions */}
      <div ref={headerAnchorRef} className="px-2.5 pt-1 pb-2">
        <div className="flex h-8 min-w-0 items-center gap-0.5">
          {/* Wrap DropdownMenu host so Base UI's focus-guard span never alters flex spacing */}
          <div className="flex min-w-0 flex-1 overflow-hidden">
            <RailWorkspaces
              variant="row"
              onCustomizeSidebar={!guest && wsId ? () => setCustomizeOpen(true) : undefined}
            />
          </div>
          <SearchButton className={headerActionBtnClass} tooltipSide="bottom" />
          {!guest ? (
            <NewIssueButton className={headerActionBtnClass} tooltipSide="bottom" />
          ) : null}
          {showCollapseButton ? (
            <SidebarTrigger
              className="size-6 shrink-0 text-muted-foreground hover:bg-sidebar-accent/70 hover:text-foreground"
              shortcut={<ActionShortcutKeycaps action="toggleSidebar" />}
              onClick={
                shell
                  ? (event) => {
                      event.preventDefault();
                      shell.toggleNav();
                    }
                  : undefined
              }
            />
          ) : null}
        </div>
      </div>

      {!guest && wsId ? (
        <V1CustomizeSidebarPopover
          open={customizeOpen}
          onOpenChange={setCustomizeOpen}
          anchorRef={headerAnchorRef}
          prefs={prefs}
          docsEnabled={docsEnabled}
          onSetTopItemVisible={v1Actions.setTopItemVisible}
          onSetSectionVisible={v1Actions.setSectionVisible}
          onReorderSections={v1Actions.reorderSections}
          onResetLayout={v1Actions.resetSidebarLayout}
        />
      ) : null}

      {sidebarMenu.menu.point && sidebarMenuTarget ? (
        <DropdownMenu open={sidebarMenu.menu.open} onOpenChange={sidebarMenu.onOpenChange}>
          <DropdownMenuContent align="start" anchor={sidebarMenu.anchor} className="w-52">
            {sidebarMenuTarget.kind === "top" && sidebarMenuTarget.item !== "inbox" ? (
              <>
                <DropdownMenuItem
                  onClick={() => v1Actions.setTopItemVisible(sidebarMenuTarget.item as V1TopGlobalItemKey, false)}
                >
                  <EyeOff />
                  {t(($) => $.v1.hide_entry, {
                    name:
                      sidebarMenuTarget.item === "docs"
                        ? t(($) => $.nav.docs)
                        : t(($) => $.v1.automation),
                  })}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
              </>
            ) : null}
            {sidebarMenuTarget.kind === "section" ? (
              <>
                <DropdownMenuItem
                  onClick={() => v1Actions.setSectionVisible(sidebarMenuTarget.section, false)}
                >
                  <EyeOff />
                  {t(($) => $.v1.hide_section, {
                    section: sectionLabelFor(sidebarMenuTarget.section),
                  })}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
              </>
            ) : null}
            <DropdownMenuItem onClick={() => setCustomizeOpen(true)}>
              <SlidersHorizontal />
              {t(($) => $.v1.customize_sidebar)}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      ) : null}

      {/* Main scrollable navigation: Top Global Block (Inbox, Docs, Automation) + Configurable & Reorderable Sections */}
      <nav
        aria-label={t(($) => $.rail.label)}
        onContextMenu={(event) => openSidebarMenu(event, { kind: "blank" })}
        className="no-scrollbar flex min-h-0 flex-1 flex-col overflow-x-hidden overflow-y-auto px-2.5 pt-0.5 pb-1"
      >
        <ul data-slot="v1-top-global-nav" className="shrink-0 space-y-px">
          <li>
            <AppLink
              href={p.inbox()}
              data-mc="nav-item"
              aria-current={onInbox ? "page" : undefined}
              onContextMenu={(event) =>
                openSidebarMenu(event, { kind: "top", item: "inbox" })
              }
              className={cn(
                "flex h-7 shrink-0 items-center gap-2 rounded-nav-item px-2 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                onInbox
                  ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                  : "text-sidebar-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
              )}
            >
              <span className="flex size-4 shrink-0 items-center justify-center">
                <Inbox
                  aria-hidden="true"
                  className={cn(
                    "size-[15px] shrink-0",
                    onInbox ? "text-foreground" : "text-muted-foreground",
                  )}
                />
              </span>
              <span className="min-w-0 flex-1 truncate">{t(($) => $.nav.inbox)}</span>
              {!guest && inboxWorkingCount > 0 ? (
                <TooltipHint
                  label={t(($) => $.panels.team.running_tasks, { count: inboxWorkingCount })}
                  side="right"
                >
                  <span
                    data-slot="v1-inbox-working-badge"
                    className="inline-flex shrink-0 items-center gap-1 rounded-full px-1 text-micro tabular-nums text-info"
                  >
                    <span aria-hidden="true" className="size-1.5 rounded-full bg-info" />
                    {inboxWorkingCount}
                  </span>
                </TooltipHint>
              ) : null}
              {inboxUnread > 0 ? (
                <span className="inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-full bg-brand/12 px-1.5 text-micro font-medium tabular-nums text-brand">
                  {inboxUnread > 99 ? "99+" : inboxUnread}
                </span>
              ) : null}
            </AppLink>
          </li>
          {wsId && !guest && docsEnabled && prefs.showDocs ? (
            <li>
              <AppLink
                href={p.docs()}
                data-mc="nav-item"
                aria-current={onDocs ? "page" : undefined}
                onContextMenu={(event) =>
                  openSidebarMenu(event, { kind: "top", item: "docs" })
                }
                className={cn(
                  "flex h-7 items-center gap-2 rounded-nav-item px-2 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                  onDocs
                    ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                    : "text-sidebar-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
                )}
              >
                <span className="flex size-4 shrink-0 items-center justify-center">
                  <FileText
                    aria-hidden="true"
                    className={cn(
                      "size-[15px] shrink-0",
                      onDocs ? "text-foreground" : "text-muted-foreground",
                    )}
                  />
                </span>
                <span className="min-w-0 flex-1 truncate">{t(($) => $.nav.docs)}</span>
              </AppLink>
            </li>
          ) : null}
          {wsId && !guest && prefs.showAutomation ? (
            <li>
              <AppLink
                href={p.autopilots()}
                data-mc="nav-item"
                aria-current={onAutomation ? "page" : undefined}
                onContextMenu={(event) =>
                  openSidebarMenu(event, { kind: "top", item: "automation" })
                }
                className={cn(
                  "flex h-7 items-center gap-2 rounded-nav-item px-2 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                  onAutomation
                    ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                    : "text-sidebar-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
                )}
              >
                <span className="flex size-4 shrink-0 items-center justify-center">
                  <Zap
                    aria-hidden="true"
                    className={cn(
                      "size-[15px] shrink-0",
                      onAutomation ? "text-foreground" : "text-muted-foreground",
                    )}
                  />
                </span>
                <span className="min-w-0 flex-1 truncate">{t(($) => $.v1.automation)}</span>
              </AppLink>
            </li>
          ) : null}
        </ul>

        {orderedSections.map(renderSection)}
      </nav>

      {/* Bottom utility anchor: dismissible anomaly pill + single-row user & quick utility dock. */}
      <div className="mt-auto shrink-0 px-2.5 pt-3 pb-2.5">
        <div className="flex flex-col gap-1.5">
          {!guest && wsId ? (
            <div className="flex flex-col gap-1 empty:hidden">
              <V1RuntimeAnomalyPill wsId={wsId} waitingTasks={waitingTasks} />
              <RealtimeConnectionStatus />
              <TrialStatus wsId={wsId} />
            </div>
          ) : null}

          {footerSlot}

          <div
            data-slot="v1-bottom-dock"
            className="flex items-center justify-between gap-1 -mr-0.5 pl-0.5"
          >
            {userId ? (
              <div className="shrink-0">
                <AccountMenu variant="dock" />
              </div>
            ) : (
              <span aria-hidden="true" />
            )}

            <div className="flex items-center gap-0.5">
              {!guest && wsId ? (
                <>
                  <TooltipHint label={t(($) => $.nav.runtimes)} side="top">
                    <AppLink
                      href={p.runtimes()}
                      aria-label={t(($) => $.nav.runtimes)}
                      aria-current={onRuntimes ? "page" : undefined}
                      data-slot="v1-runtimes-entry"
                      className={dockIconClass(onRuntimes)}
                    >
                      <Monitor aria-hidden="true" className="size-[15px]" />
                      {waitingTasks > 0 ? (
                        <span
                          aria-hidden="true"
                          className="absolute top-1 right-1 size-1.5 rounded-full bg-warning ring-2 ring-app-shell"
                        />
                      ) : null}
                    </AppLink>
                  </TooltipHint>
                  <TooltipHint label={t(($) => $.nav.usage)} side="top">
                    <AppLink
                      href={p.usage()}
                      aria-label={t(($) => $.nav.usage)}
                      aria-current={onUsage ? "page" : undefined}
                      data-slot="v1-usage-entry"
                      className={dockIconClass(onUsage)}
                    >
                      <BarChart3 aria-hidden="true" className="size-[15px]" />
                    </AppLink>
                  </TooltipHint>
                  <div className="shrink-0">
                    <RuntimeQuotaStatus wsId={wsId} variant="v1-inline" />
                  </div>
                </>
              ) : null}

              <TooltipHint label={t(($) => $.nav.settings)} side="top">
                <AppLink
                  href={p.settings()}
                  aria-label={t(($) => $.nav.settings)}
                  aria-current={onSettings ? "page" : undefined}
                  data-slot="v1-settings-entry"
                  className={dockIconClass(onSettings)}
                >
                  <Settings aria-hidden="true" className="size-[15px]" />
                </AppLink>
              </TooltipHint>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

function V1CollapsedPinItem({
  pin,
  wsId,
  projects,
  active,
  className,
}: {
  pin: PinnedItem;
  wsId: string;
  projects: readonly Project[];
  active: boolean;
  className: string;
}) {
  const { t } = useT("layout");
  const p = useWorkspacePaths();
  const isIssue = pin.item_type === "issue";
  const { data: issue } = useQuery({
    ...issueDetailOptions(wsId, pin.item_id),
    enabled: isIssue && !!wsId,
  });

  if (isIssue) {
    const label = issue?.title ?? t(($) => $.sidebar.pinned_label);
    const href = p.issueDetail(
      issue ? issueRouteRef(issue) : issueRouteRef({ id: pin.item_id, identifier: null }),
    );
    return (
      <TooltipHint label={label} side="right">
        <AppLink
          href={href}
          aria-label={label}
          aria-current={active ? "page" : undefined}
          className={className}
        >
          <Pin aria-hidden="true" className="size-[15px]" />
        </AppLink>
      </TooltipHint>
    );
  }

  const project = projects.find((entry) => entry.id === pin.item_id);
  const label = project?.title ?? t(($) => $.nav.projects);
  return (
    <TooltipHint label={label} side="right">
      <AppLink
        href={p.projectDetail(pin.item_id)}
        aria-label={label}
        aria-current={active ? "page" : undefined}
        className={className}
      >
        {project ? (
          <ProjectIcon
            project={project}
            size="sm"
            className={cn(active ? "text-foreground" : "text-muted-foreground")}
          />
        ) : (
          <Folder aria-hidden="true" className="size-[16px]" />
        )}
      </AppLink>
    </TooltipHint>
  );
}

/**
 * Compact 52px icon-only state rendered inside `V1Sidebar` when collapsed (`>= 901px`),
 * shared identically by Web and Desktop. Mirrors the dynamic Agents list, static
 * Projects list, and independent Issues section (3 core view icons when expanded,
 * collapsing to 1 summary icon with running indicator when the Issues section is collapsed).
 */
function V1CollapsedRailContent({
  flushTop = false,
  showCollapseButton = true,
  footerSlot,
}: {
  flushTop?: boolean;
  showCollapseButton?: boolean;
  footerSlot?: ReactNode;
}) {
  const { t } = useT("layout");
  const p = useWorkspacePaths();
  const { pathname, searchParams } = useNavigation();
  const shell = useAppShell();
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const docsEnabled = deriveDocsEnabled(workspace);
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const guest = useIsGuest(wsId || undefined);
  const inSettingsMode = isV1SettingsPath(pathname, p);

  const prefs = useV1SidebarPrefs(wsId);
  const builtinNav = useBuiltinViewNavigation();
  const builtinLabel = useBuiltinViewLabel();
  const workspaceViewKey = issueViewContainerKey(wsId, WORKSPACE_SCOPE);
  const activeWorkspaceView = useActiveIssueViewStore((s) => s.active[workspaceViewKey] ?? null);

  const inboxUnread = useInboxUnreadCount(wsId || undefined);
  const { agents, byAgent, stuck } = useTeamAgentStatus(!guest && wsId ? wsId : undefined);
  const { data: squads = EMPTY_SQUADS } = useQuery({
    ...squadListOptions(wsId),
    enabled: !guest && !!wsId,
  });
  const { data: projects = EMPTY_PROJECTS } = useQuery({
    ...projectListOptions(wsId),
    enabled: !!wsId,
  });
  const { data: sessions = EMPTY_SESSIONS } = useQuery({
    ...chatSessionsOptions(wsId),
    enabled: !guest && !!wsId,
  });
  const { data: workingIssueIds = EMPTY_WORKING_IDS } = useQuery({
    ...workspaceWorkingAgentsOptions(wsId, "issue"),
    enabled: !!wsId,
    select: extractWorkingIssueIds,
  });
  const workingCount = workingIssueIds.length;

  const activeSessionId = searchParams?.get("session") ?? null;
  const activeAgentParam = searchParams?.get("agent") ?? null;
  const activeAgentKey: V1AgentEntryKey | null = useMemo(() => {
    const squadSeg = routeSegmentAfter(pathname, p.squads());
    if (squadSeg) return squadEntryKey(squadSeg);
    const agentSeg = routeSegmentAfter(pathname, p.agents());
    if (agentSeg && agentSeg !== "new") return agentEntryKey(agentSeg);
    if (isPathWithin(pathname, p.chat())) {
      if (activeSessionId) {
        const session = sessions.find((s) => s.id === activeSessionId);
        if (session) return agentEntryKey(session.agent_id);
      }
      if (activeAgentParam) return agentEntryKey(activeAgentParam);
    }
    return null;
  }, [pathname, p, activeSessionId, activeAgentParam, sessions]);

  const activeProjectId = routeSegmentAfter(pathname, p.projects());
  const issueSegment = routeSegmentAfter(pathname, p.issues());
  const { data: currentIssue } = useQuery({
    ...issueDetailOptions(wsId, issueSegment ?? ""),
    enabled: false,
  });
  const currentIssueId = issueSegment
    ? (currentIssue?.id ?? (isIssueUuid(issueSegment) ? issueSegment : null))
    : null;
  const pins = usePanelPins(wsId || undefined, userId ?? undefined, pathname, currentIssueId);

  const hiddenSectionSet = useMemo(
    () => new Set<V1SidebarSectionKey>(guest ? [] : prefs.hiddenSections),
    [guest, prefs.hiddenSections],
  );
  const orderedRailSections = useMemo<readonly V1SidebarSectionKey[]>(
    () => (guest ? ["projects", "issues"] : prefs.sectionOrder),
    [guest, prefs.sectionOrder],
  );
  const effectiveActivePinnedRoute = !hiddenSectionSet.has("pinned") && pins.isActivePinnedRoute;

  const { visible: visibleAgents, totalCount: totalAgentCount } = useMemo(
    () =>
      resolveV1SidebarAgents({
        agents,
        squads,
        sessions,
        byAgent,
        activeKey: activeAgentKey,
        userId,
        prefs,
      }),
    [agents, squads, sessions, byAgent, activeAgentKey, userId, prefs],
  );
  const { visible: visibleProjects, totalCount: totalProjectCount } = useMemo(
    () =>
      resolveV1SidebarProjects({
        projects,
        activeProjectId: effectiveActivePinnedRoute ? null : activeProjectId,
        userId,
        guest,
        prefs,
      }),
    [projects, activeProjectId, effectiveActivePinnedRoute, userId, guest, prefs],
  );

  const onInbox = isPathWithin(pathname, p.inbox());
  const onAllAgents = pathname === p.agents() || pathname === p.squads();
  const onAllProjects = pathname === p.projects();
  const onIssues = isV1IssuesPath(pathname, p);
  const onDocs = isPathWithin(pathname, p.docs());
  const onAutomation = isPathWithin(pathname, p.autopilots());

  const isBuiltinActive = (key: BuiltinViewKey) => {
    if (effectiveActivePinnedRoute) return false;
    if (key === "working") return pathname === p.issues() && activeWorkspaceView === "working";
    if (key === "my_work") {
      return (
        pathname === p.myIssues() ||
        (pathname === p.issues() && activeWorkspaceView === "my_work")
      );
    }
    return (
      (pathname === p.issues() && activeWorkspaceView === null) ||
      (isPathWithin(pathname, p.issues()) && pathname !== p.issues())
    );
  };

  const railItemClass = (active: boolean) =>
    cn(
      "relative flex size-8 shrink-0 items-center justify-center rounded-nav-item transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
      active
        ? "bg-sidebar-accent text-sidebar-accent-foreground"
        : "text-muted-foreground hover:bg-sidebar-accent/70 hover:text-foreground",
    );

  const collapsedIssuesLabel =
    workingCount > 0
      ? t(($) => $.v1.issues_working_summary, { count: workingCount })
      : t(($) => $.nav.issues);

  const renderRailSection = (sectionKey: V1SidebarSectionKey): ReactNode => {
    if (hiddenSectionSet.has(sectionKey)) return null;

    if (sectionKey === "pinned") {
      if (!wsId || pins.visible.length === 0) return null;
      return (
        <div
          key="pinned"
          data-slot="v1-rail-section-pinned"
          className="flex flex-col items-center gap-0.5"
        >
          <span aria-hidden="true" className="my-1.5 h-px w-6 shrink-0 bg-sidebar-border" />
          {pins.displayed.map((pin) => (
            <V1CollapsedPinItem
              key={pin.id}
              pin={pin}
              wsId={wsId}
              projects={projects}
              active={pins.isPinActive(pin)}
              className={railItemClass(pins.isPinActive(pin))}
            />
          ))}
        </div>
      );
    }

    if (sectionKey === "agents") {
      if (guest || !wsId) return null;
      return (
        <div
          key="agents"
          data-slot="v1-rail-section-agents"
          className="flex flex-col items-center gap-0.5"
        >
          <span aria-hidden="true" className="my-1.5 h-px w-6 shrink-0 bg-sidebar-border" />
          {visibleAgents.length > 0 ? (
            visibleAgents.map((entry) => {
              const name = entry.kind === "squad" ? entry.squad.name : entry.agent.name;
              const avatarUrl =
                entry.kind === "squad" ? entry.squad.avatar_url : entry.agent.avatar_url;
              const href =
                entry.kind === "squad"
                  ? p.squadDetail(entry.squad.id)
                  : chatHrefForAgent(p.chat(), sessions, entry.agent.id);
              return (
                <TooltipHint key={entry.key} label={name} side="right">
                  <AppLink
                    href={href}
                    aria-label={name}
                    aria-current={entry.active ? "page" : undefined}
                    className={railItemClass(entry.active)}
                  >
                    <ActorAvatar
                      name={name}
                      initials={name.slice(0, entry.kind === "squad" ? 2 : 1).toUpperCase()}
                      avatarUrl={resolvePublicFileUrl(avatarUrl)}
                      isAgent={entry.kind === "agent"}
                      isSquad={entry.kind === "squad"}
                      size="xs"
                    />
                  </AppLink>
                </TooltipHint>
              );
            })
          ) : (
            <TooltipHint
              label={
                totalAgentCount > 0
                  ? `${t(($) => $.v1.all_agents)} (${totalAgentCount})`
                  : t(($) => $.panels.team.new_agent)
              }
              side="right"
            >
              <AppLink
                href={totalAgentCount > 0 ? p.agents() : p.newAgent()}
                aria-label={t(($) => $.v1.all_agents)}
                aria-current={onAllAgents ? "page" : undefined}
                className={railItemClass(onAllAgents)}
              >
                <MessageSquare aria-hidden="true" className="size-[16px]" />
              </AppLink>
            </TooltipHint>
          )}
        </div>
      );
    }

    if (sectionKey === "projects") {
      if (!wsId || (guest && visibleProjects.length === 0)) return null;
      return (
        <div
          key="projects"
          data-slot="v1-rail-section-projects"
          className="flex flex-col items-center gap-0.5"
        >
          <span aria-hidden="true" className="my-1.5 h-px w-6 shrink-0 bg-sidebar-border" />
          {visibleProjects.length > 0 ? (
            visibleProjects.map((entry) => (
              <TooltipHint key={entry.project.id} label={entry.project.title} side="right">
                <AppLink
                  href={p.projectDetail(entry.project.id)}
                  aria-label={entry.project.title}
                  aria-current={entry.active ? "page" : undefined}
                  className={railItemClass(entry.active)}
                >
                  <ProjectIcon
                    project={entry.project}
                    size="sm"
                    className={cn(entry.active ? "text-foreground" : "text-muted-foreground")}
                  />
                </AppLink>
              </TooltipHint>
            ))
          ) : (
            <TooltipHint
              label={
                totalProjectCount > 0
                  ? `${t(($) => $.v1.all_projects)} (${totalProjectCount})`
                  : t(($) => $.v1.all_projects)
              }
              side="right"
            >
              <AppLink
                href={p.projects()}
                aria-label={t(($) => $.v1.all_projects)}
                aria-current={onAllProjects ? "page" : undefined}
                className={railItemClass(onAllProjects)}
              >
                <Folder aria-hidden="true" className="size-[16px]" />
              </AppLink>
            </TooltipHint>
          )}
        </div>
      );
    }

    if (!wsId) return null;
    return (
      <div
        key="issues"
        data-slot="v1-rail-section-issues"
        className="flex flex-col items-center gap-0.5"
      >
        <span aria-hidden="true" className="my-1.5 h-px w-6 shrink-0 bg-sidebar-border" />
        {prefs.issuesCollapsed ? (
          <TooltipHint label={collapsedIssuesLabel} side="right">
            <AppLink
              href={p.issues()}
              aria-label={collapsedIssuesLabel}
              aria-current={onIssues ? "page" : undefined}
              className={railItemClass(onIssues)}
            >
              <ListTodo aria-hidden="true" className="size-[16px]" />
              {workingCount > 0 ? (
                <span
                  aria-hidden="true"
                  className="absolute top-1.5 right-1.5 size-1.5 rounded-full bg-warning ring-2 ring-app-shell"
                />
              ) : null}
            </AppLink>
          </TooltipHint>
        ) : (
          V1_CORE_ISSUE_VIEWS.map((viewKey) => {
            const active = isBuiltinActive(viewKey);
            const label =
              viewKey === "working" && workingCount > 0
                ? `${builtinLabel(viewKey)} (${workingCount})`
                : builtinLabel(viewKey);
            return (
              <TooltipHint key={viewKey} label={label} side="right">
                <AppLink
                  href={builtinNav.hrefFor(viewKey)}
                  aria-label={label}
                  aria-current={active ? "page" : undefined}
                  onClick={() => builtinNav.prepare(viewKey)}
                  className={railItemClass(active)}
                >
                  <BuiltinIssueViewIcon
                    viewKey={viewKey}
                    active={active}
                    sizeClass="size-[16px]"
                  />
                  {viewKey === "working" && workingCount > 0 ? (
                    <span
                      aria-hidden="true"
                      className="absolute top-1.5 right-1.5 size-1.5 rounded-full bg-warning ring-2 ring-app-shell"
                    />
                  ) : null}
                </AppLink>
              </TooltipHint>
            );
          })
        )}
      </div>
    );
  };

  return (
    <div
      className={cn(
        "group/rail flex h-full w-full flex-col items-center overflow-hidden bg-app-shell select-none",
        flushTop ? "pt-0.5" : "pt-2",
      )}
    >
      {/* Top header */}
      <div className="flex flex-col items-center pt-1 pb-1.5">
        {showCollapseButton ? (
          <div className="group/rail-head relative flex size-8 items-center justify-center">
            {workspace && !inSettingsMode ? (
              <span
                aria-hidden="true"
                className="pointer-events-none flex items-center justify-center transition-opacity duration-150 motion-reduce:transition-none group-hover/rail:opacity-0 group-focus-within/rail-head:opacity-0"
              >
                <WorkspaceAvatar
                  name={workspace.name}
                  avatarUrl={workspace.avatar_url}
                  size="sm"
                  radius="md"
                  className="border-surface-border bg-surface-raised text-foreground"
                />
              </span>
            ) : null}
            <SidebarTrigger
              className={cn(
                "absolute inset-0 size-8 text-muted-foreground transition-opacity duration-150 hover:bg-sidebar-accent/70 hover:text-foreground motion-reduce:transition-none",
                workspace && !inSettingsMode
                  ? "opacity-0 group-hover/rail:opacity-100 group-focus-within/rail-head:opacity-100"
                  : "opacity-100",
              )}
              shortcut={<ActionShortcutKeycaps action="toggleSidebar" />}
              onClick={
                shell
                  ? (event) => {
                      event.preventDefault();
                      shell.toggleNav();
                    }
                  : undefined
              }
            />
          </div>
        ) : workspace ? (
          <div className="flex size-8 items-center justify-center">
            <RailWorkspaces variant="tile" />
          </div>
        ) : null}
      </div>

      {/* Scrollable primary icons: Top Global Block (Inbox, Docs, Automation) + Ordered Visible Sections */}
      <nav
        aria-label={t(($) => $.rail.label)}
        className="no-scrollbar flex min-h-0 flex-1 flex-col items-center gap-0.5 overflow-x-hidden overflow-y-auto px-1.5 pt-0.5 pb-1"
      >
        <TooltipHint label={t(($) => $.nav.inbox)} side="right">
          <AppLink
            href={p.inbox()}
            aria-label={t(($) => $.nav.inbox)}
            aria-current={onInbox ? "page" : undefined}
            className={railItemClass(onInbox)}
          >
            <Inbox aria-hidden="true" className="size-[16px]" />
            {inboxUnread > 0 ? (
              <span
                aria-hidden="true"
                className="absolute top-1.5 right-1.5 size-1.5 rounded-full bg-brand ring-2 ring-app-shell"
              />
            ) : null}
          </AppLink>
        </TooltipHint>
        {wsId && !guest && docsEnabled && prefs.showDocs ? (
          <TooltipHint label={t(($) => $.nav.docs)} side="right">
            <AppLink
              href={p.docs()}
              aria-label={t(($) => $.nav.docs)}
              aria-current={onDocs ? "page" : undefined}
              className={railItemClass(onDocs)}
            >
              <FileText aria-hidden="true" className="size-[16px]" />
            </AppLink>
          </TooltipHint>
        ) : null}
        {wsId && !guest && prefs.showAutomation ? (
          <TooltipHint label={t(($) => $.v1.automation)} side="right">
            <AppLink
              href={p.autopilots()}
              aria-label={t(($) => $.v1.automation)}
              aria-current={onAutomation ? "page" : undefined}
              className={railItemClass(onAutomation)}
            >
              <Zap aria-hidden="true" className="size-[16px]" />
            </AppLink>
          </TooltipHint>
        ) : null}

        {orderedRailSections.map(renderRailSection)}
      </nav>

      {/* Bottom utility icons */}
      <div className="mt-auto flex shrink-0 flex-col items-center gap-1 pt-2 pb-2.5">
        {(() => {
          const waitingTasks = stuck.reduce(
            (total, agent) => total + (byAgent.get(agent.id)?.queuedCount ?? 0),
            0,
          );
          const onRuntimes = isPathWithin(pathname, p.runtimes());
          const onUsage = isPathWithin(pathname, p.usage());
          return (
            <>
              {footerSlot}

              {!guest && wsId ? (
                <>
                  <TooltipHint label={t(($) => $.nav.runtimes)} side="right">
                    <AppLink
                      href={p.runtimes()}
                      aria-label={t(($) => $.nav.runtimes)}
                      aria-current={onRuntimes ? "page" : undefined}
                      className={railItemClass(onRuntimes)}
                    >
                      <Monitor aria-hidden="true" className="size-[16px]" />
                      {waitingTasks > 0 ? (
                        <span
                          aria-hidden="true"
                          className="absolute top-1.5 right-1.5 size-1.5 rounded-full bg-warning ring-2 ring-app-shell"
                        />
                      ) : null}
                    </AppLink>
                  </TooltipHint>
                  <TooltipHint label={t(($) => $.nav.usage)} side="right">
                    <AppLink
                      href={p.usage()}
                      aria-label={t(($) => $.nav.usage)}
                      aria-current={onUsage ? "page" : undefined}
                      className={railItemClass(onUsage)}
                    >
                      <BarChart3 aria-hidden="true" className="size-[16px]" />
                    </AppLink>
                  </TooltipHint>
                  <div>
                    <RuntimeQuotaStatus wsId={wsId} variant="rail" />
                  </div>
                </>
              ) : null}

              <TooltipHint label={t(($) => $.nav.settings)} side="right">
                <AppLink
                  href={p.settings()}
                  aria-label={t(($) => $.nav.settings)}
                  aria-current={inSettingsMode ? "page" : undefined}
                  className={railItemClass(inSettingsMode)}
                >
                  <Settings aria-hidden="true" className="size-[16px]" />
                </AppLink>
              </TooltipHint>

              {userId ? (
                <div>
                  <AccountMenu variant="icon" />
                </div>
              ) : null}
            </>
          );
        })()}
      </div>
    </div>
  );
}

function V1SidebarBody({
  flushTop = false,
  footerSlot,
  showCollapseButton,
}: {
  flushTop?: boolean;
  footerSlot?: ReactNode;
  showCollapseButton: boolean;
}) {
  const p = useWorkspacePaths();
  const { pathname, searchParams } = useNavigation();
  const wsId = useCurrentWorkspace()?.id ?? "";
  const rememberWorkspacePath = useV1SidebarStore((s) => s.rememberWorkspacePath);
  const inSettingsMode = isV1SettingsPath(pathname, p);
  const reduceMotion = useReducedMotion();

  // Remember the latest non-settings route so "Back to workspace" lands right back where the user was.
  useEffect(() => {
    if (!wsId || inSettingsMode) return;
    const search = searchParams?.toString() ?? "";
    rememberWorkspacePath(wsId, search ? `${pathname}?${search}` : pathname);
  }, [wsId, inSettingsMode, pathname, searchParams, rememberWorkspacePath]);

  const panel = inSettingsMode ? (
    <V1SettingsSidebar showCollapseButton={showCollapseButton} />
  ) : (
    <V1WorkspaceSidebarContent
      showCollapseButton={showCollapseButton}
      footerSlot={footerSlot}
    />
  );

  return (
    <div
      className={cn(
        "flex h-full w-full flex-col overflow-hidden bg-app-shell select-none",
        flushTop ? "pt-0.5" : "pt-2",
      )}
    >
      {reduceMotion ? (
        panel
      ) : (
        <motion.div
          key={inSettingsMode ? "settings" : "workspace"}
          initial={{ opacity: 0, x: inSettingsMode ? 6 : -6 }}
          animate={{ opacity: 1, x: 0 }}
          transition={{ duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT }}
          className="flex min-h-0 flex-1 flex-col"
        >
          {panel}
        </motion.div>
      )}
    </div>
  );
}

/**
 * Single collapsible Multica 1.0 sidebar (replaces AppRail + SpacePanel).
 * Sits directly on the outer `bg-app-shell` beside the rounded inset canvas,
 * resizes smoothly via `PanelResizeHandle`, collapses into a 52px compact icon
 * rail identically on Web and Desktop, and transforms in place into the
 * Settings sidebar when viewing Settings, Runtimes, Skills, Apps, or Usage.
 */
export function V1Sidebar({
  flushTop = false,
  showCollapseButton = true,
  footerSlot,
  className,
}: {
  /** Omit extra top inset when sitting beneath Desktop's 40px tab bar. */
  flushTop?: boolean;
  /** Hide the in-sidebar SidebarTrigger when Desktop's top bar hosts it. */
  showCollapseButton?: boolean;
  footerSlot?: ReactNode;
  className?: string;
}) {
  const { open, isCompact, toggleSidebar } = useSidebar();
  const sidebarRef = useRef<HTMLElement>(null);

  useEffect(() => {
    const root = document.documentElement;
    root.classList.toggle("is-sidebar-collapsed", !open);
    return () => root.classList.remove("is-sidebar-collapsed");
  }, [open]);

  if (isCompact) return null;

  return (
    <>
      <aside
        ref={sidebarRef}
        data-slot="v1-sidebar"
        data-mc="sidebar"
        data-state={open ? "expanded" : "collapsed"}
        className={cn(
          "relative hidden h-full shrink-0 justify-start overflow-hidden bg-app-shell transition-[width] duration-(--v1-sidebar-duration) ease-(--v1-sidebar-easing) motion-reduce:transition-none min-[901px]:flex",
          open ? "w-(--sidebar-width)" : "w-[52px]",
          className,
        )}
      >
        <div
          data-slot="v1-sidebar-content"
          inert={!open}
          className={cn(
            "flex h-full w-(--sidebar-width) shrink-0 flex-col overflow-hidden transition-[opacity,translate] duration-200 ease-(--v1-sidebar-easing) motion-reduce:transition-none",
            open ? "translate-x-0 opacity-100" : "pointer-events-none -translate-x-2 opacity-0",
          )}
        >
          <V1SidebarBody
            flushTop={flushTop}
            footerSlot={footerSlot}
            showCollapseButton={showCollapseButton}
          />
        </div>
        <div
          data-slot="v1-sidebar-rail"
          inert={open}
          className={cn(
            "absolute inset-0 flex h-full w-full flex-col overflow-hidden transition-[opacity,translate] duration-200 ease-(--v1-sidebar-easing) motion-reduce:transition-none",
            !open ? "translate-x-0 opacity-100" : "pointer-events-none translate-x-2 opacity-0",
          )}
        >
          <V1CollapsedRailContent
            flushTop={flushTop}
            showCollapseButton={showCollapseButton}
            footerSlot={footerSlot}
          />
        </div>
      </aside>
      {open ? (
        <div className="relative hidden w-0 shrink-0 min-[901px]:block">
          <PanelResizeHandle panelRef={sidebarRef} onToggle={toggleSidebar} />
        </div>
      ) : null}
    </>
  );
}

/** Single-column drawer version of V1Sidebar for narrow/mobile viewports (<= 900px). */
export function V1CompactNavSheet({
  footerSlot,
}: {
  footerSlot?: ReactNode;
} = {}) {
  const { t } = useT("layout");
  const p = useWorkspacePaths();
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const guest = useIsGuest(wsId || undefined);
  const docsEnabled = deriveDocsEnabled(workspace);
  const { isCompact, openMobile, setOpenMobile } = useSidebar();
  const { pathname, searchParams } = useNavigation();
  const searchKey = searchParams?.toString() ?? "";
  const onDocs = !guest && docsEnabled && isPathWithin(pathname, p.docs());
  const [compactDocsMode, setCompactDocsMode] = useState<"docs" | "workspace">("docs");

  useEffect(() => {
    setOpenMobile(false);
  }, [pathname, searchKey, setOpenMobile]);

  useEffect(() => {
    if (openMobile && onDocs) setCompactDocsMode("docs");
  }, [openMobile, onDocs]);

  if (!isCompact) return null;

  return (
    <Sheet open={openMobile} onOpenChange={setOpenMobile}>
      <SheetContent
        side="left"
        showCloseButton={false}
        data-slot="v1-compact-nav-sheet"
        className="w-[272px] max-w-[calc(100vw-3rem)] gap-0 overflow-hidden bg-app-shell p-0 pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)] pl-[env(safe-area-inset-left)]"
      >
        <SheetHeader className="sr-only">
          <SheetTitle>{t(($) => $.rail.label)}</SheetTitle>
          <SheetDescription>{t(($) => $.rail.sheet_description)}</SheetDescription>
        </SheetHeader>
        {onDocs ? (
          <div className="flex h-full min-h-0 flex-1 flex-col">
            <div className="shrink-0 px-2.5 pt-2 pb-1.5">
              <div
                role="tablist"
                aria-label={t(($) => $.rail.label)}
                data-slot="v1-compact-docs-switcher"
                className="grid grid-cols-2 gap-0.5 rounded-lg bg-muted p-0.5"
              >
                <button
                  type="button"
                  role="tab"
                  aria-selected={compactDocsMode === "docs"}
                  onClick={() => setCompactDocsMode("docs")}
                  className={cn(
                    "h-6 rounded-md text-caption font-medium transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                    compactDocsMode === "docs"
                      ? "bg-background text-foreground shadow-surface"
                      : "text-muted-foreground hover:text-foreground",
                  )}
                >
                  {t(($) => $.nav.docs)}
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={compactDocsMode === "workspace"}
                  onClick={() => setCompactDocsMode("workspace")}
                  className={cn(
                    "h-6 rounded-md text-caption font-medium transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                    compactDocsMode === "workspace"
                      ? "bg-background text-foreground shadow-surface"
                      : "text-muted-foreground hover:text-foreground",
                  )}
                >
                  {t(($) => $.v1.back_to_workspace)}
                </button>
              </div>
            </div>
            {compactDocsMode === "docs" ? (
              <div data-slot="v1-compact-doc-tree" className="flex min-h-0 flex-1 flex-col bg-sidebar">
                <DocTree />
              </div>
            ) : (
              <V1SidebarBody showCollapseButton footerSlot={footerSlot} />
            )}
          </div>
        ) : (
          <V1SidebarBody
            showCollapseButton
            footerSlot={footerSlot}
          />
        )}
      </SheetContent>
    </Sheet>
  );
}

"use client";

import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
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
  BarChart3,
  ChevronRight,
  EyeOff,
  FileText,
  Inbox,
  Layers,
  MessageSquare,
  Monitor,
  MoreHorizontal,
  Plus,
  RotateCcw,
  Search,
  Settings,
  SlidersHorizontal,
  TriangleAlert,
  User,
  Users,
  X,
  Zap,
} from "@multica/ui/icons";
import { agentTaskSnapshotOptions } from "@multica/core/agents";
import { useReducedMotion } from "@multica/core/appearance";
import { useAuthStore } from "@multica/core/auth";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { chatSessionsOptions } from "@multica/core/chat/queries";
import {
  deduplicateInboxItems,
  inboxListOptions,
  snoozedInboxOptions,
  useInboxUnreadCount,
} from "@multica/core/inbox/queries";
import { useInboxSnoozeWake } from "@multica/core/inbox/use-snooze-wake";
import { isIssueUuid } from "@multica/core/issues/canonical-id";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { subscribedIssueIdsOptions } from "@multica/core/issues/subscribed";
import { useModalStore } from "@multica/core/modals";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { projectListOptions } from "@multica/core/projects/queries";
import { squadListOptions } from "@multica/core/workspace/queries";
import { resolvePublicFileUrl } from "@multica/core/workspace/avatar-url";
import type { Agent, ChatSession, Project, Squad } from "@multica/core/types";
import { ActorAvatar } from "@multica/ui/components/common/actor-avatar";
import { VisibilityToggleIcon } from "@multica/ui/components/common/toggle-icons";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
} from "@multica/ui/components/ui/dropdown-menu";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@multica/ui/components/ui/sheet";
import { SidebarTrigger, useSidebar } from "@multica/ui/components/ui/sidebar";
import { cn } from "@multica/ui/lib/utils";
import { useRowMenu } from "../common/point-menu";
import { ActionShortcutKeycaps } from "../common/shortcut-keycaps";
import { DocTree } from "../docs/components/doc-tree";
import { countV1InboxWorking, countV1NeedsMeUnread } from "../inbox/components/v1-inbox-sections";
import { deriveIssueSurfaceActivity } from "../issues/surface/activity";
import { useT } from "../i18n";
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
import { useTeamAgentStatus } from "./panels/team-status";
import { useDragClickGuard } from "./use-drag-click-guard";
import { RailWorkspaces } from "./rail-workspaces";
import { RealtimeConnectionStatus } from "./realtime-status";
import { RuntimeQuotaStatus } from "../runtimes/components/runtime-quota-popover";
import { V1SettingsSidebar } from "./v1-settings-sidebar";
import {
  DEFAULT_V1_SIDEBAR_PREFS,
  V1_AGENT_LIMIT_OPTIONS,
  V1_PROJECT_LIMIT_OPTIONS,
  agentEntryKey,
  isV1IssuesPath,
  isV1SettingsPath,
  resolveV1SidebarAgents,
  resolveV1SidebarProjects,
  squadEntryKey,
  useV1SidebarStore,
  type V1AgentEntryKey,
  type V1SidebarAgentEntry,
  type V1SidebarProjectEntry,
} from "@multica/core/navigation";

const EMPTY_PROJECTS: Project[] = [];
const EMPTY_SQUADS: Squad[] = [];
const EMPTY_SESSIONS: ChatSession[] = [];

function latestSessionForAgent(
  sessions: readonly ChatSession[],
  agentId: string,
): ChatSession | null {
  let latest: ChatSession | null = null;
  let latestTs = -1;
  for (const session of sessions) {
    if (session.status === "archived" || session.agent_id !== agentId) continue;
    const ts = Date.parse(session.updated_at || session.created_at) || 0;
    if (ts >= latestTs) {
      latest = session;
      latestTs = ts;
    }
  }
  return latest;
}

function chatHrefForAgent(
  chatBase: string,
  sessions: readonly ChatSession[],
  agentId: string,
): string {
  const existing = latestSessionForAgent(sessions, agentId);
  return existing
    ? `${chatBase}?session=${encodeURIComponent(existing.id)}`
    : `${chatBase}?agent=${encodeURIComponent(agentId)}`;
}

function routeSegmentAfter(pathname: string, base: string): string | null {
  if (!pathname.startsWith(base + "/")) return null;
  const seg = pathname.slice(base.length + 1).split("/")[0];
  return seg ? decodeURIComponent(seg) : null;
}

function AgentCustomizePopover({
  wsId,
  agents,
  squads,
  hiddenKeys,
  limit,
}: {
  wsId: string;
  agents: readonly Agent[];
  squads: readonly Squad[];
  hiddenKeys: readonly V1AgentEntryKey[];
  limit: number;
}) {
  const { t } = useT("layout");
  const toggleHideAgent = useV1SidebarStore((s) => s.toggleHideAgent);
  const setAgentLimit = useV1SidebarStore((s) => s.setAgentLimit);
  const resetAgents = useV1SidebarStore((s) => s.resetAgents);
  const [query, setQuery] = useState("");
  const hiddenSet = new Set(hiddenKeys);
  const q = query.trim().toLowerCase();

  const rows = useMemo(() => {
    const list: Array<{
      key: V1AgentEntryKey;
      name: string;
      isSquad: boolean;
      avatarUrl: string | null;
    }> = [
      ...squads
        .filter((s) => !s.archived_at)
        .map((s) => ({
          key: squadEntryKey(s.id),
          name: s.name,
          isSquad: true,
          avatarUrl: s.avatar_url,
        })),
      ...agents
        .filter((a) => !a.archived_at)
        .map((a) => ({
          key: agentEntryKey(a.id),
          name: a.name,
          isSquad: false,
          avatarUrl: a.avatar_url,
        })),
    ];
    return q ? list.filter((row) => row.name.toLowerCase().includes(q)) : list;
  }, [agents, squads, q]);

  return (
    <Popover>
      <TooltipHint label={t(($) => $.v1.customize_agents)} side="top">
        <PopoverTrigger
          aria-label={t(($) => $.v1.customize_agents)}
          className="inline-flex size-5 items-center justify-center rounded-sm text-faint-foreground transition-colors hover:bg-sidebar-accent hover:text-foreground"
        >
          <SlidersHorizontal className="size-3" />
        </PopoverTrigger>
      </TooltipHint>
      <PopoverContent side="right" align="start" sideOffset={8} className="w-72 p-3">
        <div className="mb-2 flex items-center justify-between">
          <span className="text-label font-medium text-foreground">
            {t(($) => $.v1.customize_agents)}
          </span>
          <button
            type="button"
            onClick={() => resetAgents(wsId)}
            className="inline-flex items-center gap-1 rounded-sm px-1.5 py-0.5 text-micro text-muted-foreground hover:bg-surface-hover hover:text-foreground"
          >
            <RotateCcw className="size-3" />
            {t(($) => $.panels.work.reset)}
          </button>
        </div>
        <div className="mb-2.5 flex items-center justify-between gap-2 text-caption text-muted-foreground">
          <span>{t(($) => $.v1.visible_count)}</span>
          <div className="flex items-center gap-1">
            {V1_AGENT_LIMIT_OPTIONS.map((opt) => (
              <button
                key={opt}
                type="button"
                onClick={() => setAgentLimit(wsId, opt)}
                className={cn(
                  "h-6 min-w-6 rounded-sm px-1.5 text-micro font-medium tabular-nums transition-colors",
                  limit === opt
                    ? "bg-surface-selected text-surface-selected-foreground"
                    : "text-muted-foreground hover:bg-surface-hover hover:text-foreground",
                )}
              >
                {opt}
              </button>
            ))}
          </div>
        </div>
        <div className="relative mb-2">
          <Search
            aria-hidden="true"
            className="pointer-events-none absolute top-1/2 left-2 size-3.5 -translate-y-1/2 text-faint-foreground"
          />
          <input
            type="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={t(($) => $.v1.search_placeholder)}
            className="h-7 w-full rounded-md border border-input bg-transparent pr-2 pl-7 text-caption outline-none placeholder:text-muted-foreground focus-visible:border-ring"
          />
        </div>
        <div className="max-h-56 space-y-0.5 overflow-y-auto pr-0.5">
          {rows.map((row) => {
            const hidden = hiddenSet.has(row.key);
            return (
              <div
                key={row.key}
                className="flex h-7 items-center gap-2 rounded-md px-1.5 text-caption hover:bg-surface-hover"
              >
                <ActorAvatar
                  name={row.name}
                  initials={row.name.slice(0, row.isSquad ? 2 : 1).toUpperCase()}
                  avatarUrl={resolvePublicFileUrl(row.avatarUrl)}
                  isAgent={!row.isSquad}
                  isSquad={row.isSquad}
                  size="xs"
                />
                <span className={cn("min-w-0 flex-1 truncate", hidden && "text-muted-foreground line-through")}>
                  {row.name}
                </span>
                <button
                  type="button"
                  aria-label={hidden ? t(($) => $.v1.show_in_sidebar) : t(($) => $.v1.hide_from_sidebar)}
                  onClick={() => toggleHideAgent(wsId, row.key)}
                  className={cn(
                    "inline-flex size-6 items-center justify-center rounded-sm transition-colors hover:bg-surface-selected",
                    hidden ? "text-foreground" : "text-faint-foreground hover:text-foreground",
                  )}
                >
                  <VisibilityToggleIcon visible={!hidden} className="size-3" />
                </button>
              </div>
            );
          })}
        </div>
      </PopoverContent>
    </Popover>
  );
}

function ProjectCustomizePopover({
  wsId,
  projects,
  hiddenIds,
  limit,
}: {
  wsId: string;
  projects: readonly Project[];
  hiddenIds: readonly string[];
  limit: number;
}) {
  const { t } = useT("layout");
  const toggleHideProject = useV1SidebarStore((s) => s.toggleHideProject);
  const setProjectLimit = useV1SidebarStore((s) => s.setProjectLimit);
  const resetProjects = useV1SidebarStore((s) => s.resetProjects);
  const hiddenSet = new Set(hiddenIds);
  const live = projects.filter((p) => !p.archived_at);

  return (
    <Popover>
      <TooltipHint label={t(($) => $.v1.customize_projects)} side="top">
        <PopoverTrigger
          aria-label={t(($) => $.v1.customize_projects)}
          className="inline-flex size-5 items-center justify-center rounded-sm text-faint-foreground transition-colors hover:bg-sidebar-accent hover:text-foreground"
        >
          <SlidersHorizontal className="size-3" />
        </PopoverTrigger>
      </TooltipHint>
      <PopoverContent side="right" align="start" sideOffset={8} className="w-72 p-3">
        <div className="mb-2 flex items-center justify-between">
          <span className="text-label font-medium text-foreground">
            {t(($) => $.v1.customize_projects)}
          </span>
          <button
            type="button"
            onClick={() => resetProjects(wsId)}
            className="inline-flex items-center gap-1 rounded-sm px-1.5 py-0.5 text-micro text-muted-foreground hover:bg-surface-hover hover:text-foreground"
          >
            <RotateCcw className="size-3" />
            {t(($) => $.panels.work.reset)}
          </button>
        </div>
        <div className="mb-2.5 flex items-center justify-between gap-2 text-caption text-muted-foreground">
          <span>{t(($) => $.v1.visible_count)}</span>
          <div className="flex items-center gap-1">
            {V1_PROJECT_LIMIT_OPTIONS.map((opt) => (
              <button
                key={opt}
                type="button"
                onClick={() => setProjectLimit(wsId, opt)}
                className={cn(
                  "h-6 min-w-6 rounded-sm px-1.5 text-micro font-medium tabular-nums transition-colors",
                  limit === opt
                    ? "bg-surface-selected text-surface-selected-foreground"
                    : "text-muted-foreground hover:bg-surface-hover hover:text-foreground",
                )}
              >
                {opt}
              </button>
            ))}
          </div>
        </div>
        <div className="max-h-56 space-y-0.5 overflow-y-auto pr-0.5">
          {live.map((project) => {
            const hidden = hiddenSet.has(project.id);
            return (
              <div
                key={project.id}
                className="flex h-7 items-center gap-2 rounded-md px-1.5 text-caption hover:bg-surface-hover"
              >
                <ProjectIcon project={project} size="sm" className="text-muted-foreground" />
                <span className={cn("min-w-0 flex-1 truncate", hidden && "text-muted-foreground line-through")}>
                  {project.title}
                </span>
                <button
                  type="button"
                  aria-label={hidden ? t(($) => $.v1.show_in_sidebar) : t(($) => $.v1.hide_from_sidebar)}
                  onClick={() => toggleHideProject(wsId, project.id)}
                  className={cn(
                    "inline-flex size-6 items-center justify-center rounded-sm transition-colors hover:bg-surface-selected",
                    hidden ? "text-foreground" : "text-faint-foreground hover:text-foreground",
                  )}
                >
                  <VisibilityToggleIcon visible={!hidden} className="size-3" />
                </button>
              </div>
            );
          })}
        </div>
      </PopoverContent>
    </Popover>
  );
}

function AgentSidebarRow({
  wsId,
  entry,
  primaryHref,
  profileHref,
}: {
  wsId: string;
  entry: V1SidebarAgentEntry;
  primaryHref: string;
  profileHref: string;
}) {
  const { t } = useT("layout");
  const { push } = useNavigation();
  const toggleHideAgent = useV1SidebarStore((s) => s.toggleHideAgent);
  const rowMenu = useRowMenu();
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({
    id: entry.key,
  });

  const name = entry.kind === "squad" ? entry.squad.name : entry.agent.name;
  const avatarUrl = entry.kind === "squad" ? entry.squad.avatar_url : entry.agent.avatar_url;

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
        href={primaryHref}
        data-mc="nav-item"
        draggable={false}
        aria-current={entry.active ? "page" : undefined}
        onContextMenu={rowMenu.openAtPointer}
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
          <span className="shrink-0 rounded-sm bg-muted px-1.5 py-[1px] text-micro font-medium text-muted-foreground">
            {t(($) => $.v1.squad_badge)}
          </span>
        ) : null}
      </AppLink>
      {rowMenu.menu.point ? (
        <DropdownMenu open={rowMenu.menu.open} onOpenChange={rowMenu.onOpenChange}>
          <DropdownMenuContent align="start" anchor={rowMenu.anchor} className="w-48">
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
            <DropdownMenuItem onClick={() => toggleHideAgent(wsId, entry.key)}>
              <EyeOff />
              {t(($) => $.v1.hide_from_sidebar)}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      ) : null}
    </li>
  );
}

function ProjectSidebarRow({
  wsId,
  entry,
  href,
}: {
  wsId: string;
  entry: V1SidebarProjectEntry;
  href: string;
}) {
  const { t } = useT("layout");
  const toggleHideProject = useV1SidebarStore((s) => s.toggleHideProject);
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
        onContextMenu={rowMenu.openAtPointer}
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
            <DropdownMenuItem onClick={() => toggleHideProject(wsId, entry.project.id)}>
              <EyeOff />
              {t(($) => $.v1.hide_from_sidebar)}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      ) : null}
    </li>
  );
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

function V1WorkspaceSidebarContent({
  showCollapseButton,
  footerSlot,
}: {
  showCollapseButton: boolean;
  footerSlot?: ReactNode;
}) {
  const { t } = useT("layout");
  const p = useWorkspacePaths();
  const { pathname, searchParams, push } = useNavigation();
  const shell = useAppShell();
  const wsId = useCurrentWorkspace()?.id ?? "";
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

  const prefs = useV1SidebarStore((s) =>
    wsId ? (s.byWorkspace[wsId] ?? DEFAULT_V1_SIDEBAR_PREFS) : DEFAULT_V1_SIDEBAR_PREFS,
  );
  const setSectionCollapsed = useV1SidebarStore((s) => s.setSectionCollapsed);
  const reorderAgents = useV1SidebarStore((s) => s.reorderAgents);
  const reorderProjects = useV1SidebarStore((s) => s.reorderProjects);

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
        prefs,
      }),
    [agents, squads, sessions, byAgent, activeAgentKey, prefs],
  );

  const { visible: visibleProjects, totalCount: totalProjectCount } = useMemo(
    () =>
      resolveV1SidebarProjects({
        projects,
        activeProjectId: pins.isActivePinnedRoute ? null : activeProjectId,
        prefs,
      }),
    [projects, activeProjectId, pins.isActivePinnedRoute, prefs],
  );

  const visibleAgentKeys = useMemo(() => visibleAgents.map((entry) => entry.key), [visibleAgents]);
  const visibleProjectIds = useMemo(
    () => visibleProjects.map((entry) => entry.project.id),
    [visibleProjects],
  );

  const handleSortDragStart = useCallback(() => {
    armClickGuard();
    document.documentElement.setAttribute("data-dnd-dragging", "true");
  }, [armClickGuard]);

  const handleSortDragCancel = useCallback(() => {
    releaseClickGuard();
    document.documentElement.removeAttribute("data-dnd-dragging");
  }, [releaseClickGuard]);

  const handleAgentDragEnd = useCallback(
    (event: DragEndEvent) => {
      releaseClickGuard();
      document.documentElement.removeAttribute("data-dnd-dragging");
      if (!wsId) return;
      const { active, over } = event;
      if (!over || active.id === over.id) return;
      const oldIndex = visibleAgentKeys.indexOf(active.id as V1AgentEntryKey);
      const newIndex = visibleAgentKeys.indexOf(over.id as V1AgentEntryKey);
      if (oldIndex === -1 || newIndex === -1) return;
      reorderAgents(wsId, arrayMove(visibleAgentKeys, oldIndex, newIndex));
    },
    [releaseClickGuard, reorderAgents, visibleAgentKeys, wsId],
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
      reorderProjects(wsId, arrayMove(visibleProjectIds, oldIndex, newIndex));
    },
    [releaseClickGuard, reorderProjects, visibleProjectIds, wsId],
  );

  const onInbox = isPathWithin(pathname, p.inbox());
  const onIssues = !pins.isActivePinnedRoute && isV1IssuesPath(pathname, p);
  const onDocs = isPathWithin(pathname, p.docs());
  const onAutomation = isPathWithin(pathname, p.autopilots());
  const onRuntimes = isPathWithin(pathname, p.runtimes());
  const onUsage = isPathWithin(pathname, p.usage());
  const onSettings = isPathWithin(pathname, p.settings());
  const onAllAgents = pathname === p.agents() || pathname === p.squads();
  const onAllProjects = pathname === p.projects();

  const headerActionBtnClass =
    "inline-flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors outline-none hover:bg-sidebar-accent/70 hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring [&_svg]:size-3.5";
  const dockIconClass = (active: boolean) =>
    cn(
      "relative inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-md transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
      active
        ? "bg-sidebar-accent text-sidebar-accent-foreground"
        : "text-muted-foreground hover:bg-sidebar-accent/70 hover:text-foreground",
    );

  return (
    <div data-slot="v1-workspace-sidebar" className="flex min-h-0 flex-1 flex-col">
      {/* Workspace switcher + inline quick actions (Search & New issue share the header row) */}
      <div className="px-2.5 pt-1 pb-2">
        <div className="flex h-8 min-w-0 items-center gap-0.5">
          {/* Wrap DropdownMenu host so Base UI's focus-guard span never alters flex spacing */}
          <div className="flex min-w-0 flex-1 overflow-hidden">
            <RailWorkspaces variant="row" />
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

      {/* Main scrollable navigation: Inbox -> Agents (with Squads) -> Projects.
          Uses flex-initial so Workbench flows cleanly underneath when items fit,
          while scrolling internally if many pinned items overflow the viewport. */}
      <nav
        aria-label={t(($) => $.rail.label)}
        className="no-scrollbar flex min-h-0 flex-initial flex-col overflow-x-hidden overflow-y-auto px-2.5 pt-0.5 pb-1"
      >
        {/* Quiet top Inbox */}
        <AppLink
          href={p.inbox()}
          data-mc="nav-item"
          aria-current={onInbox ? "page" : undefined}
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
              className={cn("size-[15px] shrink-0", onInbox ? "text-foreground" : "text-muted-foreground")}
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

        {/* Global Pinned section (issues & projects) — quiet & zero-footprint when empty.
            Aligns PanelSection's heading, icon slot, and trailing action onto V1's
            18px/26px/42px/right-22px pixel grid without altering legacy WorkPanel. */}
        {wsId && pins.visible.length > 0 ? (
          <IssueContextMenuProvider>
            <div className="shrink-0 [&_[data-pinned-section]>.group\/section]:mb-0.5 [&_[data-pinned-section]>.group\/section]:h-auto [&_[data-pinned-section]>.group\/section]:pr-0.5 [&_[data-pinned-section]>.group\/section]:pl-2 [&_[data-pinned-section]_h3]:text-micro [&_[data-pinned-section]_h3]:text-faint-foreground [&_[data-pinned-section]_[data-mc=nav-item]]:min-h-7 [&_[data-pinned-section]_[data-mc=nav-item]]:py-0 [&_[data-pinned-section]_[data-mc=nav-item]]:pl-2 [&_[data-pinned-section]_.group\/pin>button]:right-0.5">
              <PinnedSection pins={pins} wsId={wsId} />
            </div>
          </IssueContextMenuProvider>
        ) : null}

        {/* Primary Stage 1: Agents (Squads merged in) — members only */}
        {!guest && wsId ? (
          <section className="group/section mt-5 shrink-0" aria-label={t(($) => $.nav.agents)}>
            <div className="mb-0.5 flex items-center justify-between pr-0.5 pl-2">
              <button
                type="button"
                aria-expanded={!prefs.agentsCollapsed}
                onClick={() => setSectionCollapsed(wsId, "agents", !prefs.agentsCollapsed)}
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
              <div className="flex items-center gap-0.5 opacity-0 transition-opacity duration-150 ease-ui-out motion-reduce:transition-none group-hover/section:opacity-100 group-focus-within/section:opacity-100 has-[[data-popup-open]]:opacity-100">
                <AgentCustomizePopover
                  wsId={wsId}
                  agents={agents}
                  squads={squads}
                  hiddenKeys={prefs.hiddenAgentKeys}
                  limit={prefs.agentLimit}
                />
                <TooltipHint label={t(($) => $.panels.team.new_agent)} side="top">
                  <button
                    type="button"
                    aria-label={t(($) => $.panels.team.new_agent)}
                    onClick={() => push(p.newAgent())}
                    className="inline-flex size-5 items-center justify-center rounded-sm text-faint-foreground transition-colors hover:bg-sidebar-accent hover:text-foreground"
                  >
                    <Plus className="size-3.5" aria-hidden="true" />
                  </button>
                </TooltipHint>
              </div>
            </div>
            <PanelDisclosure open={!prefs.agentsCollapsed}>
              <DndContext
                sensors={dndSensors}
                collisionDetection={closestCenter}
                onDragStart={handleSortDragStart}
                onDragEnd={handleAgentDragEnd}
                onDragCancel={handleSortDragCancel}
              >
                <SortableContext
                  items={visibleAgentKeys}
                  strategy={verticalListSortingStrategy}
                >
                  <ul className="space-y-px">
                    {visibleAgents.length === 0 ? (
                      <li className="px-2 py-1 text-caption text-faint-foreground">
                        {t(($) => $.v1.no_agents)}
                      </li>
                    ) : (
                      visibleAgents.map((entry) => {
                        // ChatSession currently keys strictly on agent_id (no squad_id),
                        // so Squads route to their own squad page instead of colliding
                        // with their leader agent's 1-on-1 chat history.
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
                            wsId={wsId}
                            entry={entry}
                            primaryHref={primaryHref}
                            profileHref={profileHref}
                          />
                        );
                      })
                    )}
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
                        {totalAgentCount > 0 ? (
                          <span className="shrink-0 tabular-nums">{totalAgentCount}</span>
                        ) : null}
                      </AppLink>
                    </li>
                  </ul>
                </SortableContext>
              </DndContext>
            </PanelDisclosure>
          </section>
        ) : null}

        {/* Primary Stage 2: Projects */}
        {wsId ? (
          <section className="group/section mt-5 shrink-0" aria-label={t(($) => $.nav.projects)}>
            <div className="mb-0.5 flex items-center justify-between pr-0.5 pl-2">
              <button
                type="button"
                aria-expanded={!prefs.projectsCollapsed}
                onClick={() => setSectionCollapsed(wsId, "projects", !prefs.projectsCollapsed)}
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
              <div className="flex items-center gap-0.5 opacity-0 transition-opacity duration-150 ease-ui-out motion-reduce:transition-none group-hover/section:opacity-100 group-focus-within/section:opacity-100 has-[[data-popup-open]]:opacity-100">
                {totalProjectCount > 0 ? (
                  <ProjectCustomizePopover
                    wsId={wsId}
                    projects={projects}
                    hiddenIds={prefs.hiddenProjectIds}
                    limit={prefs.projectLimit}
                  />
                ) : null}
                {!guest ? (
                  <TooltipHint label={t(($) => $.panels.work.new_project)} side="top">
                    <button
                      type="button"
                      aria-label={t(($) => $.panels.work.new_project)}
                      onClick={() => openModal("create-project")}
                      className="inline-flex size-5 items-center justify-center rounded-sm text-faint-foreground transition-colors hover:bg-sidebar-accent hover:text-foreground"
                    >
                      <Plus className="size-3.5" aria-hidden="true" />
                    </button>
                  </TooltipHint>
                ) : null}
              </div>
            </div>
            <PanelDisclosure open={!prefs.projectsCollapsed}>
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
                    {visibleProjects.length === 0 ? (
                      <li className="px-2 py-1 text-caption text-faint-foreground">
                        {t(($) => $.v1.no_projects)}
                      </li>
                    ) : (
                      visibleProjects.map((entry) => (
                        <ProjectSidebarRow
                          key={entry.project.id}
                          wsId={wsId}
                          entry={entry}
                          href={p.projectDetail(entry.project.id)}
                        />
                      ))
                    )}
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
                          {totalProjectCount > 0 ? (
                            <span className="shrink-0 tabular-nums">{totalProjectCount}</span>
                          ) : null}
                        </AppLink>
                      </li>
                    ) : null}
                  </ul>
                </SortableContext>
              </DndContext>
            </PanelDisclosure>
          </section>
        ) : null}
      </nav>

      {/* Workbench base (2B): sits naturally below Projects without a divider
          line and stays shrink-0 outside the scroll nav so heavy pinning never
          pushes Issues / Docs / Automation off-screen. */}
      {wsId ? (
        <section className="mt-5 shrink-0 px-2.5" aria-label={t(($) => $.v1.workbench)}>
          <div className="mb-0.5 flex items-center justify-between pr-0.5 pl-2">
            <button
              type="button"
              aria-expanded={!prefs.workbenchCollapsed}
              onClick={() => setSectionCollapsed(wsId, "workbench", !prefs.workbenchCollapsed)}
              className="inline-flex items-center gap-1 text-micro font-medium text-faint-foreground transition-colors hover:text-muted-foreground"
            >
              <span>{t(($) => $.v1.workbench)}</span>
              <ChevronRight
                className={cn(
                  "size-3 transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                  !prefs.workbenchCollapsed && "rotate-90",
                )}
                aria-hidden="true"
              />
            </button>
          </div>
          <PanelDisclosure open={!prefs.workbenchCollapsed}>
            <ul className="space-y-px">
              <li>
                <AppLink
                  href={p.issues()}
                  data-mc="nav-item"
                  aria-current={onIssues ? "page" : undefined}
                  className={cn(
                    "flex h-7 items-center gap-2 rounded-nav-item px-2 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                    onIssues
                      ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                      : "text-muted-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
                  )}
                >
                  <span className="flex size-4 shrink-0 items-center justify-center">
                    <Layers aria-hidden="true" className="size-[15px] shrink-0" />
                  </span>
                  <span className="min-w-0 flex-1 truncate">{t(($) => $.nav.issues)}</span>
                </AppLink>
              </li>
              {!guest ? (
                <>
                  <li>
                    <AppLink
                      href={p.docs()}
                      data-mc="nav-item"
                      aria-current={onDocs ? "page" : undefined}
                      className={cn(
                        "flex h-7 items-center gap-2 rounded-nav-item px-2 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                        onDocs
                          ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                          : "text-muted-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
                      )}
                    >
                      <span className="flex size-4 shrink-0 items-center justify-center">
                        <FileText aria-hidden="true" className="size-[15px] shrink-0" />
                      </span>
                      <span className="min-w-0 flex-1 truncate">{t(($) => $.nav.docs)}</span>
                    </AppLink>
                  </li>
                  <li>
                    <AppLink
                      href={p.autopilots()}
                      data-mc="nav-item"
                      aria-current={onAutomation ? "page" : undefined}
                      className={cn(
                        "flex h-7 items-center gap-2 rounded-nav-item px-2 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                        onAutomation
                          ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                          : "text-muted-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
                      )}
                    >
                      <span className="flex size-4 shrink-0 items-center justify-center">
                        <Zap aria-hidden="true" className="size-[15px] shrink-0" />
                      </span>
                      <span className="min-w-0 flex-1 truncate">{t(($) => $.v1.automation)}</span>
                    </AppLink>
                  </li>
                </>
              ) : null}
            </ul>
          </PanelDisclosure>
        </section>
      ) : null}

      {/* Bottom utility anchor: dismissible anomaly pill + single-row user & quick utility dock.
          DropdownMenu / Popover triggers sit inside dedicated wrapper divs so
          Base UI focus-guard spans never trigger sibling spacing jumps on open. */}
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

/**
 * Compact icon-only state rendered inside `V1Sidebar` when collapsed (`>= 901px`),
 * shared identically by Web and Desktop. Hovering the rail cross-fades the top
 * workspace mark into the same `SidebarTrigger` (`PanelLeftIcon`) to expand back.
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
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const guest = useIsGuest(wsId || undefined);
  const inSettingsMode = isV1SettingsPath(pathname, p);

  const prefs = useV1SidebarStore((s) => (wsId ? s.byWorkspace[wsId] : undefined) ?? DEFAULT_V1_SIDEBAR_PREFS);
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

  const activeSessionId = searchParams?.get("session") ?? null;
  const activeAgentParam = searchParams?.get("agent") ?? null;
  const activeAgentKey: V1AgentEntryKey | null = useMemo(() => {
    const squadSeg = routeSegmentAfter(pathname, p.squads());
    if (squadSeg) return squadEntryKey(squadSeg);
    const agentSeg = routeSegmentAfter(pathname, p.agents());
    if (agentSeg) return agentEntryKey(agentSeg);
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
  const { visible: visibleAgents } = useMemo(
    () =>
      resolveV1SidebarAgents({
        agents,
        squads,
        sessions,
        byAgent,
        activeKey: activeAgentKey,
        prefs,
      }),
    [agents, squads, sessions, byAgent, activeAgentKey, prefs],
  );
  const { visible: visibleProjects } = useMemo(
    () =>
      resolveV1SidebarProjects({
        projects,
        activeProjectId,
        prefs,
      }),
    [projects, activeProjectId, prefs],
  );

  const onInbox = isPathWithin(pathname, p.inbox());
  const onIssues = isV1IssuesPath(pathname, p);
  const onDocs = isPathWithin(pathname, p.docs());
  const onAutomation = isPathWithin(pathname, p.autopilots());
  const railItemClass = (active: boolean) =>
    cn(
      "relative flex size-8 shrink-0 items-center justify-center rounded-nav-item transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
      active
        ? "bg-sidebar-accent text-sidebar-accent-foreground"
        : "text-muted-foreground hover:bg-sidebar-accent/70 hover:text-foreground",
    );

  return (
    <div
      className={cn(
        "group/rail flex h-full w-full flex-col items-center overflow-hidden bg-app-shell select-none",
        flushTop ? "pt-0.5" : "pt-2",
      )}
    >
      {/* Top header: on Web, workspace mark cross-fades to SidebarTrigger on hover;
          on Desktop (where the top bar already hosts SidebarTrigger), keep the
          workspace switcher tile directly interactive without duplicating the toggle. */}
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

      {/* Scrollable primary icons: Inbox, Agents/Squads, Projects */}
      <nav
        aria-label={t(($) => $.rail.label)}
        className="no-scrollbar flex min-h-0 flex-initial flex-col items-center gap-0.5 overflow-x-hidden overflow-y-auto px-1.5 pt-0.5 pb-1"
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

        {!guest && wsId && visibleAgents.length > 0 ? (
          <>
            <span aria-hidden="true" className="my-1.5 h-px w-6 shrink-0 bg-sidebar-border" />
            {visibleAgents.map((entry) => {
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
            })}
          </>
        ) : null}

        {wsId && visibleProjects.length > 0 ? (
          <>
            <span aria-hidden="true" className="my-1.5 h-px w-6 shrink-0 bg-sidebar-border" />
            {visibleProjects.map((entry) => (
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
            ))}
          </>
        ) : null}
      </nav>

      {/* Workbench icons pinned outside scroll nav */}
      {wsId ? (
        <div className="flex shrink-0 flex-col items-center gap-0.5 px-1.5">
          <span aria-hidden="true" className="my-1.5 h-px w-6 shrink-0 bg-sidebar-border" />
          <TooltipHint label={t(($) => $.nav.issues)} side="right">
            <AppLink
              href={p.issues()}
              aria-label={t(($) => $.nav.issues)}
              aria-current={onIssues ? "page" : undefined}
              className={railItemClass(onIssues)}
            >
              <Layers aria-hidden="true" className="size-[16px]" />
            </AppLink>
          </TooltipHint>
          {!guest ? (
            <>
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
            </>
          ) : null}
        </div>
      ) : null}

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
  const wsId = useCurrentWorkspace()?.id ?? "";
  const guest = useIsGuest(wsId || undefined);
  const { isCompact, openMobile, setOpenMobile } = useSidebar();
  const { pathname, searchParams } = useNavigation();
  const searchKey = searchParams?.toString() ?? "";
  const onDocs = !guest && isPathWithin(pathname, p.docs());
  const [compactDocsMode, setCompactDocsMode] = useState<"docs" | "workspace">("docs");

  useEffect(() => {
    setOpenMobile(false);
  }, [pathname, searchKey, setOpenMobile]);

  // Default to the Docs tree whenever the compact drawer opens on a Docs route
  // so narrow-screen users can manage folders and reorder docs without losing
  // access to workspace navigation.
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

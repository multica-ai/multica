"use client";

import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlarmClock,
  Archive,
  ArchiveRestore,
  ChevronLeft,
  ChevronRight,
  Clock,
  Folder,
  FolderOpen,
  FolderKanban,
  Link2,
  Loader2,
  Pencil,
  Pin,
  PinOff,
  Plus,
  Square,
  Trash2,
} from "@multica/ui/icons";
import {
  DropdownMenuItem,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { cn } from "@multica/ui/lib/utils";
import { copyText } from "@multica/ui/lib/clipboard";
import { toast } from "sonner";
import { useWorkspaceId } from "@multica/core/hooks";
import { useSidebarProjectPrefs, useUpdateSidebarProjectPrefs } from "@multica/core/issues/sidebar-project-prefs";
import { useSidebarTreeStore } from "@multica/core/issues/stores/sidebar-tree-store";
import { paths, useWorkspaceSlug } from "@multica/core/paths";
import { useWorkspacePresenceMap } from "@multica/core/agents";
import { useAuthStore } from "@multica/core/auth";
import { api } from "@multica/core/api";
import { pinListOptions } from "@multica/core/pins";
import {
  pendingChatTasksOptions,
  chatKeys,
  myChatWakeupsOptions,
  sortChatSessions,
} from "@multica/core/chat/queries";
import {
  useDeleteChatSession,
  useSetChatSessionArchived,
  useSetChatSessionPinned,
  useSetChatSessionProject,
  useUpdateChatSession,
} from "@multica/core/chat/mutations";
import { useChatStore } from "@multica/core/chat";
import { useChatOrderStore } from "@multica/core/chat/order-store";
import type { Agent, ChatSession, PendingChatTasksResponse, Project } from "@multica/core/types";
import { ActorAvatar } from "../../common/actor-avatar";
import { DeferredTooltip } from "../../common/deferred-tooltip";
import {
  RowActionsMenu,
  RowActionsPointMenu,
  handleRowActivationKey,
  type RowActionItem,
} from "../../common/row-actions-menu";
import { CLOSED_ROW_MENU, shouldOpenRowMenu, type RowMenuState } from "../../common/point-menu";
import { resolveClickIntent, useOptionalNavigation } from "../../navigation";
import { createLogger } from "@multica/core/logger";
import { removeChatMessageFromCaches } from "@multica/core/realtime";
import { useLocale, useT } from "../../i18n";
import { ProjectMenu } from "../../projects/components/project-row-actions";
import { getProjectFoldersExtension, useProjectFolders } from "../../extensions";
import { SESSION_LIST_VIRTUALIZE_AFTER, SessionHistoryList } from "./session-history-list";
import { SessionRenameInput } from "./session-rename-input";
import { AgentPicker } from "./new-chat-button";

const apiLogger = createLogger("chat.api");

const chatExpansionKey = (
  kind: "project" | "folder",
  id: string,
  expanded: boolean,
) => `chat:${kind}:${expanded ? "open" : "closed"}:${id}`;

// IM-style timestamp: today → clock, this year → M/D, else full date.
function formatChatTime(dateStr: string, locale: string): string {
  const d = new Date(dateStr);
  const now = new Date();
  if (d.toDateString() === now.toDateString()) {
    return d.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" });
  }
  if (d.getFullYear() === now.getFullYear()) {
    return d.toLocaleDateString(locale, { month: "numeric", day: "numeric" });
  }
  return d.toLocaleDateString(locale);
}

// Collapse a (possibly markdown / multi-line) message into a one-line preview.
function toPreview(content: string): string {
  return content
    .replace(/```[\s\S]*?```/g, " ")
    .replace(/[#*`>~]/g, "")
    .replace(/\s+/g, " ")
    .trim();
}

/**
 * Pinned chats stay above everything else; within each group the user's drag
 * order wins, and ids they have never dragged keep the server's activity order.
 */
function orderChatSessions(sessions: ChatSession[], manualOrder: readonly string[]): ChatSession[] {
  const ranked = sortChatSessions(sessions);
  if (manualOrder.length === 0) return ranked;
  const rank = new Map(manualOrder.map((id, index) => [id, index]));
  return ranked
    .map((session, index) => ({ session, index }))
    .sort((a, b) => {
      const pinned = Number(!!b.session.pinned) - Number(!!a.session.pinned);
      if (pinned !== 0) return pinned;
      const aRank = rank.get(a.session.id);
      const bRank = rank.get(b.session.id);
      if (aRank !== undefined || bRank !== undefined) {
        if (aRank === undefined) return 1;
        if (bRank === undefined) return -1;
        if (aRank !== bRank) return aRank - bRank;
      }
      return a.index - b.index;
    })
    .map(({ session }) => session);
}

/**
 * IM-style conversation list: each row is agent avatar + session title + agent
 * name + last-message preview + time, with a red unread *count* badge. An
 * in-flight agent shows a "typing…" indicator; a failed last reply shows a
 * destructive hint. Rows are rendered in the server's order (most-recent
 * activity first). Renaming lives in the conversation header's ⋯ menu, not
 * here.
 *
 * Two views, toggled locally: the default "history" view lists active chats and
 * hovering a row reveals pin + archive (or stop, while running) — archiving is
 * the reversible, one-click default so nothing is destroyed by accident. A
 * footer entry ("Archived · N") switches to the "archived" view, which lists
 * archived chats and is the ONLY place a chat can be hard-deleted (hover →
 * unarchive + delete). Both views read the same flat sessions cache and split
 * on `status` locally.
 */
export function ChatThreadList({
  sessions,
  agents,
  activeSessionId,
  onSelectSession,
  onArchive,
  onPrefetchSession,
  projects = [],
  onNewProjectChat,
}: {
  sessions: ChatSession[];
  agents: Agent[];
  activeSessionId: string | null;
  onSelectSession: (session: ChatSession) => void;
  // Archiving is owned by the parent so the selection advance stays layout-
  // aware (desktop advances to the next chat; mobile drops back to the list)
  // and routes through the shared controller — see ChatPage.handleArchive.
  onArchive: (session: ChatSession) => void;
  /** Warm a session's messages and context on pointer hover or keyboard focus. */
  onPrefetchSession?: (sessionId: string) => void;
  projects?: Project[];
  onNewProjectChat?: (projectId: string, agent: Agent) => void;
}) {
  const { t } = useT("chat");
  const { t: tLayout } = useT("layout");
  const locale = useLocale();
  const wsId = useWorkspaceId();
  const projectPickerUserId = useAuthStore((s) => s.user?.id);
  const [projectPickerId, setProjectPickerId] = useState<string | null>(null);
  // Null-safe slug (not useWorkspacePaths, which throws): the list renders in
  // tests outside a workspace route; without a slug the web modifier-click
  // affordance simply stays off.
  const slug = useWorkspaceSlug();
  const sessionHref = (sessionId: string) =>
    slug ? `${paths.workspace(slug).chat()}?session=${sessionId}` : null;
  // Optional: the list renders bare in tests; without an adapter the web
  // modifier-click affordance stays off (desktop keeps selection anyway).
  const navigation = useOptionalNavigation();
  const openInNewTab = navigation?.openInNewTab;
  const getShareableUrl = navigation?.getShareableUrl;
  const agentById = useMemo(() => new Map(agents.map((a) => [a.id, a])), [agents]);
  const { order: chatOrder, setOrder: setChatOrder } = useChatOrderStore();

  // Split the flat cache locally: active chats fill the default history view,
  // archived chats fill the "Archived" view. Both sorted pinned-first (then by
  // activity) so the list stays ordered even after an optimistic pin/archive or
  // a WS patch mutates the flat cache in place.
  const historySessions = useMemo(
    () => orderChatSessions(sessions.filter((s) => s.status !== "archived"), chatOrder),
    [sessions, chatOrder],
  );
  const archivedSessions = useMemo(
    () => sortChatSessions(sessions.filter((s) => s.status === "archived")),
    [sessions],
  );

  // Which view is showing. Falls back to history when the archived list drains
  // (last chat unarchived / deleted) so we never strand the user on an empty
  // archive.
  const [view, setView] = useState<"history" | "archived">("history");
  const expandedTreeKeys = useSidebarTreeStore((s) => s.expanded);
  const setExpandedTreeKey = useSidebarTreeStore((s) => s.setExpanded);
  const [historyCollapsed, setHistoryCollapsed] = useState(false);
  useEffect(() => {
    if (view === "archived" && archivedSessions.length === 0) setView("history");
  }, [view, archivedSessions.length]);

  const [confirmingDeleteId, setConfirmingDeleteId] = useState<string | null>(null);
  const [confirmingStopId, setConfirmingStopId] = useState<string | null>(null);
  const [stoppingTaskId, setStoppingTaskId] = useState<string | null>(null);
  const [renamingId, setRenamingId] = useState<string | null>(null);
  const updateSession = useUpdateChatSession();
  // One right-click menu for every row; it keeps the session it opened on
  // through its close animation.
  const [contextMenu, setContextMenu] = useState<RowMenuState & { sessionId: string | null }>({
    ...CLOSED_ROW_MENU,
    sessionId: null,
  });
  const deleteSession = useDeleteChatSession();
  const setPinned = useSetChatSessionPinned();
  const setProject = useSetChatSessionProject();
  const setArchived = useSetChatSessionArchived();
  const setActiveSession = useChatStore((s) => s.setActiveSession);
  const queryClient = useQueryClient();
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const { projectOrder } = useSidebarProjectPrefs(wsId);
  const updateProjectPrefs = useUpdateSidebarProjectPrefs(wsId);
  const folders = useProjectFolders(wsId);
  const foldersExtension = getProjectFoldersExtension();
  const { data: pins = [] } = useQuery({
    ...pinListOptions(wsId, userId ?? ""),
    enabled: !!wsId && !!userId,
  });
  const pinnedProjectSet = useMemo(
    () =>
      new Set(
        pins
          .filter((pin) => pin.item_type === "project")
          .map((pin) => pin.item_id),
      ),
    [pins],
  );
  const [draggingSessionId, setDraggingSessionId] = useState<string | null>(null);
  const [draggingProjectId, setDraggingProjectId] = useState<string | null>(null);
  const [draggingFolderId, setDraggingFolderId] = useState<string | null>(null);
  const [dropProjectId, setDropProjectId] = useState<string | null>(null);
  const [dropSessionId, setDropSessionId] = useState<string | null>(null);
  const [dropFolderId, setDropFolderId] = useState<string | null>(null);

  const { data: pending } = useQuery(pendingChatTasksOptions(wsId));
  const { data: myWakeups } = useQuery(myChatWakeupsOptions(wsId));
  const waitingSessionIds = useMemo(
    () => new Set((myWakeups ?? []).filter((w) => w.status === "active").map((w) => w.chat_session_id)),
    [myWakeups],
  );
  const pendingTaskBySessionId = useMemo(
    () => new Map((pending?.tasks ?? []).map((task) => [task.chat_session_id, task])),
    [pending],
  );

  // Per-agent presence, so a pending task on an OFFLINE agent shows "waiting"
  // rather than a misleading "typing…" (the task is queued until the agent is
  // back). Same availability source the conversation pane's status pill uses,
  // keeping the two surfaces consistent.
  const presence = useWorkspacePresenceMap(wsId);

  useEffect(() => {
    if (!confirmingStopId || pendingTaskBySessionId.has(confirmingStopId)) return;
    setConfirmingStopId(null);
  }, [confirmingStopId, pendingTaskBySessionId]);

  const handleConfirmDelete = (session: ChatSession) => {
    const sessionId = session.id;
    if (activeSessionId === sessionId) setActiveSession(null);
    deleteSession.mutate(sessionId, {
      onSettled: () => setConfirmingDeleteId(null),
    });
  };

  const handleConfirmStop = (
    session: ChatSession,
    task: PendingChatTasksResponse["tasks"][number],
  ) => {
    setStoppingTaskId(task.task_id);
    queryClient.setQueryData<PendingChatTasksResponse>(chatKeys.pendingTasks(wsId), (current) => {
      if (!current) return current;
      return {
        ...current,
        tasks: current.tasks.filter((item) => item.task_id !== task.task_id),
      };
    });
    queryClient.setQueryData(chatKeys.pendingTask(session.id), {});
    queryClient.invalidateQueries({ queryKey: chatKeys.messages(session.id) });
    queryClient.invalidateQueries({ queryKey: chatKeys.messagesPage(session.id) });

    api.cancelTaskById(task.task_id).then(
      (result) => {
        const restored = result.cancelled_chat_message;
        if (restored?.restore_to_input) {
          removeChatMessageFromCaches(queryClient, restored.chat_session_id, restored.message_id);
        }
        apiLogger.info("cancelTask.success (list row)", { taskId: task.task_id, sessionId: session.id });
      },
      (err) =>
        apiLogger.warn("cancelTask.error (list row; task may have already finished)", {
          taskId: task.task_id,
          sessionId: session.id,
          err,
        }),
    ).finally(() => {
      queryClient.invalidateQueries({ queryKey: chatKeys.pendingTasks(wsId) });
      queryClient.invalidateQueries({ queryKey: chatKeys.pendingTask(session.id) });
      setStoppingTaskId(null);
      setConfirmingStopId(null);
    });
  };

  // One list drives every action surface — the compact menu without hover,
  // the hover strip with it, and the right-click menu — so they cannot drift.
  // The archived view is the only place hard-delete lives; the history view
  // offers the reversible archive instead.
  const rowActionsFor = (session: ChatSession): RowActionItem[] =>
    view === "archived"
      ? [
          {
            key: "unarchive",
            icon: <ArchiveRestore className="size-3.5" />,
            label: t(($) => $.list.unarchive),
            onSelect: () =>
              setArchived.mutate({ sessionId: session.id, archived: false }),
          },
          {
            key: "delete",
            icon: <Trash2 className="size-3.5" />,
            label: t(($) => $.session_history.row_delete_aria),
            danger: true,
            onSelect: () => setConfirmingDeleteId(session.id),
          },
        ]
      : [
          {
            key: "pin",
            icon: session.pinned ? (
              <PinOff className="size-3.5" />
            ) : (
              <Pin className="size-3.5 -rotate-45" />
            ),
            label: session.pinned
              ? t(($) => $.list.unpin)
              : t(($) => $.list.pin),
            onSelect: () =>
              setPinned.mutate({ sessionId: session.id, pinned: !session.pinned }),
          },
          pendingTaskBySessionId.has(session.id)
            ? {
                key: "stop",
                icon: <Square className="size-3 fill-current" />,
                label: t(($) => $.session_history.row_stop_aria),
                danger: true,
                onSelect: () => setConfirmingStopId(session.id),
              }
            : {
                key: "archive",
                icon: <Archive className="size-3.5" />,
                label: t(($) => $.list.archive),
                onSelect: () => onArchive(session),
              },
        ];

  // Menu-only entries: the touch and right-click menus have room for them,
  // the hover strip keeps its two quick actions.
  const menuActionsFor = (session: ChatSession): RowActionItem[] => {
    if (view === "archived") return [];
    const href = sessionHref(session.id);
    return [
      ...(projects.length > 0
        ? [{
            key: "project",
            icon: <FolderKanban className="size-3.5" />,
            label: t(($) => $.input.change_project_context),
            onSelect: () => undefined,
            render: (
              <DropdownMenuSub key="project">
                <DropdownMenuSubTrigger>
                  <FolderKanban className="size-3.5" />
                  {t(($) => $.input.change_project_context)}
                </DropdownMenuSubTrigger>
                <DropdownMenuSubContent className="max-h-72 w-auto min-w-48 overflow-y-auto">
                  {session.project_id && (
                    <DropdownMenuItem onClick={() => setProject.mutate({ sessionId: session.id, projectId: null })}>
                      {t(($) => $.input.remove_project_context)}
                    </DropdownMenuItem>
                  )}
                  {projects.filter((project) => project.id !== session.project_id && !project.archived_at).map((project) => (
                    <DropdownMenuItem key={project.id} onClick={() => setProject.mutate({ sessionId: session.id, projectId: project.id })}>
                      {project.icon ?? "📁"} {project.title}
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuSubContent>
              </DropdownMenuSub>
            ),
          }]
        : []),
      {
        key: "rename",
        icon: <Pencil className="size-3.5" />,
        label: t(($) => $.header.rename),
        onSelect: () => setRenamingId(session.id),
      },
      ...(href && getShareableUrl
        ? [
            {
              key: "copy-link",
              icon: <Link2 className="size-3.5" />,
              label: tLayout(($) => $.rail.copy_link),
              onSelect: () => {
                void copyText(getShareableUrl(href)).then((ok) => {
                  if (ok) toast.success(tLayout(($) => $.rail.link_copied));
                });
              },
            },
          ]
        : []),
    ];
  };

  const commitRename = (session: ChatSession, value: string) => {
    setRenamingId(null);
    const title = value.trim();
    if (!title || title === (session.title ?? "")) return;
    updateSession.mutate({ sessionId: session.id, title });
  };

  const renderRow = (session: ChatSession) => {
    const isCurrent = session.id === activeSessionId;
    const agent = agentById.get(session.agent_id) ?? null;
    const agentName = agent?.name.trim() || null;
    const pendingTask = pendingTaskBySessionId.get(session.id);
    const isRunning = !!pendingTask;
    // Only "offline" (definitively long-offline) downgrades typing → waiting.
    // Unknown/loading presence keeps the optimistic "typing…" so we never
    // suppress it just because presence data hasn't landed yet.
    const agentOffline = agent
      ? presence.byAgent.get(agent.id)?.availability === "offline"
      : false;
    const unread = isCurrent ? 0 : (session.unread_count ?? 0);
    const isConfirmingDelete = confirmingDeleteId === session.id;
    const isConfirmingStop = confirmingStopId === session.id && !!pendingTask;
    const isConfirmingAction = isConfirmingDelete || isConfirmingStop;
    const isRenaming = renamingId === session.id;
    const titleText = session.title?.trim() || t(($) => $.window.untitled);
    const last = session.last_message ?? null;
    const timeText = last
      ? formatChatTime(last.created_at, locale)
      : formatChatTime(session.updated_at, locale);

    // The second line: typing/waiting → failed → preview.
    let previewNode: React.ReactNode;
    if (isRunning && agentOffline) {
      // Task is queued but the agent is offline — it will run once the agent
      // is back. Show a static "waiting", not an animated "typing".
      previewNode = (
        <span className="flex min-w-0 items-center gap-1.5 text-muted-foreground">
          <Clock className="size-3 shrink-0" />
          <span className="truncate">{t(($) => $.list.waiting)}</span>
        </span>
      );
    } else if (isRunning) {
      previewNode = (
        <span className="flex min-w-0 items-center gap-1.5 text-emerald-500">
          <Loader2 className="size-3 shrink-0 animate-spin" />
          <span className="truncate">{t(($) => $.list.typing)}</span>
        </span>
      );
    } else if (last?.failure_reason) {
      previewNode = <span className="block truncate text-destructive">{t(($) => $.list.failed)}</span>;
    } else if (last?.message_kind === "wakeup") {
      previewNode = (
        <span className="block truncate italic text-muted-foreground">
          {t(($) => $.list.wakeup_preview)}
        </span>
      );
    } else if (last?.message_kind === "no_response") {
      // A no_response turn stores a non-empty English fallback as its content,
      // so the preview is never blank even on older clients; new clients show a
      // localized, italic hint instead of that fallback text (MUL-4351).
      previewNode = (
        <span className="block truncate italic text-muted-foreground">
          {t(($) => $.list.no_response_preview)}
        </span>
      );
    } else if (last) {
      previewNode = (
        <span className={cn("block truncate", unread > 0 ? "text-foreground" : "text-muted-foreground")}>
          {last.role === "user" ? t(($) => $.list.you_prefix) : ""}
          {toPreview(last.content)}
        </span>
      );
    } else {
      previewNode = <span className="block truncate text-muted-foreground">{t(($) => $.list.no_messages)}</span>;
    }

    const rowActions = rowActionsFor(session);
    const menuActions = menuActionsFor(session);

    return (
      <div
        key={session.id}
        data-chat-thread-row={session.id}
        aria-current={isCurrent ? "true" : undefined}
        tabIndex={0}
        draggable={!isConfirmingAction && !isRenaming}
        onDragStart={(e) => {
          if (isConfirmingAction || isRenaming) return;
          e.dataTransfer.setData("application/x-multica-chat-session", session.id);
          e.dataTransfer.effectAllowed = "move";
          setDraggingSessionId(session.id);
        }}
        onDragEnd={() => {
          setDraggingSessionId(null);
          setDropProjectId(null);
          setDropSessionId(null);
          setDropFolderId(null);
        }}
        onDragOver={(e) => {
          if (
            !e.dataTransfer.types.includes("application/x-multica-chat-session") ||
            draggingSessionId === session.id
          ) {
            return;
          }
          e.preventDefault();
          e.stopPropagation();
          e.dataTransfer.dropEffect = "move";
          setDropSessionId(session.id);
        }}
        onDragLeave={() =>
          setDropSessionId((current) =>
            current === session.id ? null : current,
          )
        }
        onDrop={(e) => {
          const sourceId = e.dataTransfer.getData(
            "application/x-multica-chat-session",
          );
          if (!sourceId || sourceId === session.id) return;
          e.preventDefault();
          e.stopPropagation();
          const source = historySessions.find((item) => item.id === sourceId);
          if (!source) return;
          if ((source.project_id ?? null) !== (session.project_id ?? null)) {
            setProject.mutate({
              sessionId: sourceId,
              projectId: session.project_id ?? null,
            });
          }
          reorderSession(sourceId, session.id);
        }}
        onPointerEnter={() => {
          if (!isConfirmingAction) onPrefetchSession?.(session.id);
        }}
        onFocus={() => {
          if (!isConfirmingAction) onPrefetchSession?.(session.id);
        }}
        onClick={(e) => {
          if (isConfirmingAction || isRenaming || e.defaultPrevented) return;
          // Plain click keeps the master-detail selection. On web, a modifier
          // click opens the session as its own browser tab. Desktop tabs
          // dedupe chat by pathname (a session is view state, not a subject —
          // see tab-store resourceKey), so a second chat tab cannot exist
          // there; modifier clicks keep the selection behavior instead.
          const href = sessionHref(session.id);
          if (
            href &&
            getShareableUrl &&
            !openInNewTab &&
            resolveClickIntent(e) !== "push"
          ) {
            window.open(
              getShareableUrl(href),
              "_blank",
              "noopener,noreferrer",
            );
            return;
          }
          onSelectSession(session);
        }}
        onAuxClick={(e) => {
          if (isConfirmingAction || e.defaultPrevented || e.button !== 1) return;
          if (openInNewTab) return; // desktop: no second chat tab exists
          const href = sessionHref(session.id);
          if (!href || !getShareableUrl) return;
          e.preventDefault();
          window.open(getShareableUrl(href), "_blank", "noopener,noreferrer");
        }}
        onKeyDown={(e) => {
          if (isConfirmingAction || isRenaming) return;
          handleRowActivationKey(e, () => onSelectSession(session));
        }}
        onContextMenu={(e) => {
          if (isConfirmingAction || isRenaming || !shouldOpenRowMenu(e)) return;
          e.preventDefault();
          setContextMenu({ open: true, point: { x: e.clientX, y: e.clientY }, sessionId: session.id });
        }}
        className={cn(
          // Fixed height so nothing (hover actions, confirm prompts) can change
          // the row size and make the list jump. Content is vertically centered.
          "group/row relative flex h-14 min-w-0 cursor-default items-center gap-3 rounded-md px-2 outline-none transition-colors focus-visible:ring-1 focus-visible:ring-ring",
          isCurrent ? "bg-accent" : "hover:bg-accent/50",
          isConfirmingAction && "bg-destructive/5 hover:bg-destructive/5",
          draggingSessionId === session.id && "opacity-60",
          dropSessionId === session.id &&
            draggingSessionId !== session.id &&
            "bg-brand/10 ring-1 ring-brand/40",
        )}
        data-chat-session-drop-target={dropSessionId === session.id ? "true" : undefined}
      >
        {/* Thin ring keeps photo + fallback avatars reading as the same circle
            (the fallback's faint bg otherwise looks smaller). */}
        {agent ? (
          <ActorAvatar actorType="agent" actorId={agent.id} size="lg" enableHoverCard className="ring-1 ring-inset ring-border" />
        ) : (
          <span className="size-8 shrink-0" />
        )}

        <div className="min-w-0 flex-1">
          {/* Line 1: name + time (time stays put; hover actions overlay below) */}
          <div className="flex items-center gap-1.5">
            {session.pinned && (
              <Pin
                aria-label={t(($) => $.list.pinned)}
                className="size-3 shrink-0 -rotate-45 fill-current text-muted-foreground"
              />
            )}
            {waitingSessionIds.has(session.id) && (
              <AlarmClock
                aria-label={t(($) => $.list.wakeup_active)}
                className="size-3 shrink-0 text-brand"
              />
            )}
            {isRenaming ? (
              <div className="min-w-0 flex-1">
                <SessionRenameInput
                  initialValue={session.title ?? ""}
                  onSubmit={(value) => commitRename(session, value)}
                  onCancel={() => setRenamingId(null)}
                />
              </div>
            ) : (
              <span className={cn("min-w-0 flex-1 truncate text-body", unread > 0 ? "font-semibold text-foreground" : "font-medium")}>
                {titleText}
              </span>
            )}
            <span className="ml-auto shrink-0 text-micro text-muted-foreground">{timeText}</span>
          </div>

          {/* Line 2: preview + unread badge, or an inline confirm prompt */}
          <div className="mt-0.5 flex items-center gap-2">
            {isConfirmingDelete ? (
                <ConfirmRow
                  label={t(($) => $.session_history.delete_dialog.title)}
                  cancelText={t(($) => $.session_history.delete_dialog.cancel)}
                  confirmText={
                    deleteSession.isPending
                      ? t(($) => $.session_history.delete_dialog.confirming)
                      : t(($) => $.session_history.delete_dialog.confirm)
                  }
                  pending={deleteSession.isPending}
                  onCancel={() => setConfirmingDeleteId(null)}
                  onConfirm={() => handleConfirmDelete(session)}
                />
              ) : isConfirmingStop && pendingTask ? (
                <ConfirmRow
                  label={t(($) => $.session_history.stop_dialog.title)}
                  cancelText={t(($) => $.session_history.stop_dialog.cancel)}
                  confirmText={
                    stoppingTaskId === pendingTask.task_id
                      ? t(($) => $.session_history.stop_dialog.confirming)
                      : t(($) => $.session_history.stop_dialog.confirm)
                  }
                  pending={stoppingTaskId === pendingTask.task_id}
                  onCancel={() => setConfirmingStopId(null)}
                  onConfirm={() => handleConfirmStop(session, pendingTask)}
                />
              ) : (
                <>
                  <div className="flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden text-caption">
                    {agentName && (
                      <>
                        <span className="max-w-[40%] shrink-0 truncate font-medium text-muted-foreground">
                          {agentName}
                        </span>
                        <span aria-hidden="true" className="shrink-0 text-faint-foreground">
                          ·
                        </span>
                      </>
                    )}
                    <div className="min-w-0 flex-1 overflow-hidden">{previewNode}</div>
                  </div>
                  {unread > 0 && (
                    <span
                      aria-label={t(($) => $.session_history.row_subtitle.new_reply)}
                      // Softer, warmer red than the vivid `destructive` token —
                      // an IM unread badge, not an error.
                      className="inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-full bg-[oklch(0.62_0.14_18)] px-1 text-micro font-semibold text-white"
                    >
                      {unread > 99 ? "99+" : unread}
                    </span>
                  )}
                </>
              )}
            </div>
        </div>

        {/* Compact action menu — the touch equivalent of the hover strip
            below, which a pointer without hover can never reach. It takes real
            layout space (rather than overlaying the preview) and gives way to
            the hover strip on a hover-capable pointer. */}
        {!isConfirmingAction && !isRenaming && (
          <RowActionsMenu
            label={t(($) => $.list.row_actions_aria)}
            groups={[rowActions, menuActions]}
          />
        )}

        {/* Hover actions — absolutely positioned so showing/hiding them never
            changes the row height (which was making the list jump). Keyboard
            focus reveals them too, so they are reachable without a mouse. */}
        {!isConfirmingAction && !isRenaming && (
          <div className="absolute inset-y-0 right-1 hidden items-center gap-0.5 rounded-md bg-gradient-to-l from-accent from-40% to-transparent pl-10 pr-1 [@media(hover:hover)]:group-hover/row:flex [@media(hover:hover)]:group-focus-within/row:flex">
            {rowActions.map((action) => (
              <RowAction
                key={action.key}
                icon={action.icon}
                label={action.label}
                danger={action.danger}
                onClick={action.onSelect}
              />
            ))}
          </div>
        )}
      </div>
    );
  };

  const contextMenuSession = contextMenu.sessionId
    ? sessions.find((s) => s.id === contextMenu.sessionId)
    : undefined;
  const rowContextMenu = (
    <RowActionsPointMenu
      menu={contextMenuSession ? contextMenu : CLOSED_ROW_MENU}
      onOpenChange={(open) => {
        if (!open) setContextMenu((current) => ({ ...current, open: false }));
      }}
      groups={
        contextMenuSession
          ? [rowActionsFor(contextMenuSession), menuActionsFor(contextMenuSession)]
          : []
      }
    />
  );

  // Archived view: a back header, then the archived rows. Delete lives only
  // here (via each row's hover actions).
  if (view === "archived") {
    return (
      <div className="flex h-full min-h-0 flex-col">
        <button
          type="button"
          onClick={() => setView("history")}
          className="flex w-full shrink-0 items-center gap-1.5 rounded-md px-2 py-2 text-left text-caption font-medium text-muted-foreground outline-none transition-colors hover:bg-accent/50 hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring"
        >
          <ChevronLeft className="size-4 shrink-0" />
          <span className="truncate">{t(($) => $.list.archived_title)}</span>
          <span className="ml-auto shrink-0 tabular-nums text-muted-foreground">
            {archivedSessions.length}
          </span>
        </button>
        <div className="min-h-0 flex-1">
          <SessionHistoryList
            key="archived"
            sessions={archivedSessions}
            renderRow={renderRow}
            animateExit
          />
        </div>
        {rowContextMenu}
      </div>
    );
  }

  // History (default) view: active rows + a footer entry into the archive.
  const archivedEntry = archivedSessions.length > 0 && (
    <button
      type="button"
      onClick={() => setView("archived")}
      className="mt-1 flex h-10 w-full items-center gap-2 rounded-md px-2 text-left text-caption text-muted-foreground outline-none transition-colors hover:bg-accent/50 hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring"
    >
      <span className="flex size-9 shrink-0 items-center justify-center">
        <Archive className="size-4" />
      </span>
      <span className="min-w-0 flex-1 truncate font-medium">{t(($) => $.list.archived_title)}</span>
      <span className="shrink-0 tabular-nums text-muted-foreground">{archivedSessions.length}</span>
      <ChevronRight className="size-4 shrink-0 text-faint-foreground" />
    </button>
  );

  const activeProjects = (() => {
    const active = projects.filter((project) => !project.archived_at);
    const rank = new Map(projectOrder.map((id, index) => [id, index]));
    return [...active].sort((a, b) => {
      const pinned = Number(pinnedProjectSet.has(b.id)) - Number(pinnedProjectSet.has(a.id));
      if (pinned !== 0) return pinned;
      return (
        (rank.get(a.id) ?? Number.MAX_SAFE_INTEGER) -
        (rank.get(b.id) ?? Number.MAX_SAFE_INTEGER)
      );
    });
  })();
  const activeProjectIds = new Set(activeProjects.map((project) => project.id));
  const ungroupedSessions = historySessions.filter(
    (session) =>
      !session.project_id || !activeProjectIds.has(session.project_id),
  );
  const folderSections = folders.folders
    .map((folder) => ({
      folder,
      projects: activeProjects.filter((project) => folders.folderOf.get(project.id) === folder.id),
    }));
  const looseProjects = activeProjects.filter((project) => !folders.folderOf.has(project.id));
  // Project groups are the workspace-level index; keep them above the long
  // tail of ad-hoc chats so a deployment's new grouping is visible on open.
  const hasProjectGroups =
    activeProjects.length > 0 || folders.folders.length > 0;

  // Dropping a chat on a project header files it into that project. The
  // project list order is the same user preference the sidebar writes, so a
  // drag here and a drag there agree.
  const moveSessionToProject = (sessionId: string, projectId: string | null) => {
    setProject.mutate({ sessionId, projectId });
    if (projectId) {
      setExpandedTreeKey(chatExpansionKey("project", projectId, true), true);
      setExpandedTreeKey(chatExpansionKey("project", projectId, false), false);
    }
    setDraggingSessionId(null);
    setDropProjectId(null);
    setDropSessionId(null);
    setDropFolderId(null);
  };

  const reorderSession = (sourceId: string, targetId: string) => {
    if (sourceId === targetId) return;
    const ids = historySessions.map((session) => session.id);
    const from = ids.indexOf(sourceId);
    const to = ids.indexOf(targetId);
    if (from < 0 || to < 0) return;
    const [moved] = ids.splice(from, 1);
    if (!moved) return;
    const nextTarget = ids.indexOf(targetId);
    ids.splice(nextTarget < 0 ? ids.length : nextTarget, 0, moved);
    setChatOrder([...ids, ...chatOrder.filter((id) => !ids.includes(id))]);
    setDraggingSessionId(null);
    setDropSessionId(null);
  };

  // Replace only the project slots in the shared manual order. Folder rows
  // keep their existing place, so reordering projects here cannot scramble a
  // folder arrangement the user made in the Work sidebar.
  const mergeProjectOrder = (nextProjectIds: string[]) => {
    const next: string[] = [];
    const seen = new Set<string>();
    let cursor = 0;
    for (const id of projectOrder) {
      if (!activeProjectIds.has(id)) {
        if (!seen.has(id)) {
          next.push(id);
          seen.add(id);
        }
        continue;
      }
      const replacement = nextProjectIds[cursor++];
      if (!replacement || seen.has(replacement)) continue;
      next.push(replacement);
      seen.add(replacement);
    }
    while (cursor < nextProjectIds.length) {
      const id = nextProjectIds[cursor++];
      if (id && !seen.has(id)) {
        next.push(id);
        seen.add(id);
      }
    }
    return next;
  };

  const reorderProject = (sourceId: string, targetId: string) => {
    if (sourceId === targetId) return;
    const ids = activeProjects.map((project) => project.id);
    const from = ids.indexOf(sourceId);
    const to = ids.indexOf(targetId);
    if (from < 0 || to < 0) return;
    const [moved] = ids.splice(from, 1);
    if (!moved) return;
    const nextTarget = ids.indexOf(targetId);
    ids.splice(nextTarget < 0 ? ids.length : nextTarget, 0, moved);
    updateProjectPrefs({
      projectOrder: mergeProjectOrder(ids),
      projectSettings: { ordering: "manual" },
    });
    setDraggingProjectId(null);
    setDropProjectId(null);
    setDropFolderId(null);
  };

  const moveProjectToFolder = (
    projectId: string,
    folderId: string | null,
    beforeProjectId?: string,
  ) => {
    if ((folders.folderOf.get(projectId) ?? null) !== folderId) {
      folders.moveProject(projectId, folderId);
    }
    if (folderId) {
      setExpandedTreeKey(chatExpansionKey("folder", folderId, true), true);
      setExpandedTreeKey(chatExpansionKey("folder", folderId, false), false);
    }
    if (beforeProjectId && beforeProjectId !== projectId) {
      reorderProject(projectId, beforeProjectId);
    } else {
      setDraggingProjectId(null);
      setDropProjectId(null);
      setDropFolderId(null);
    }
  };

  const reorderFolder = (sourceId: string, targetId: string) => {
    if (sourceId === targetId) return;
    const ids = folders.folders.map((folder) => folder.id);
    const from = ids.indexOf(sourceId);
    const to = ids.indexOf(targetId);
    if (from < 0 || to < 0) return;
    const [moved] = ids.splice(from, 1);
    if (!moved) return;
    const nextTarget = ids.indexOf(targetId);
    ids.splice(nextTarget < 0 ? ids.length : nextTarget, 0, moved);
    const folderSet = new Set(ids);
    const hasFolderOrder = projectOrder.some((id) => folderSet.has(id));
    if (!hasFolderOrder) {
      updateProjectPrefs({
        projectOrder: [
          ...ids,
          ...projectOrder.filter((id) => !folderSet.has(id)),
        ],
        projectSettings: { ordering: "manual" },
      });
      setDraggingFolderId(null);
      setDropFolderId(null);
      return;
    }
    const next: string[] = [];
    let cursor = 0;
    for (const id of projectOrder) {
      if (folderSet.has(id)) {
        const replacement = ids[cursor++];
        if (replacement && !next.includes(replacement)) next.push(replacement);
      } else if (!next.includes(id)) {
        next.push(id);
      }
    }
    while (cursor < ids.length) {
      const id = ids[cursor++];
      if (id && !next.includes(id)) next.push(id);
    }
    updateProjectPrefs({
      projectOrder: next,
      projectSettings: { ordering: "manual" },
    });
    setDraggingFolderId(null);
    setDropFolderId(null);
  };

  const renderProjectGroup = (project: Project) => {
    const projectSessions = historySessions.filter(
      (session) => session.project_id === project.id,
    );
    const storedExpanded = expandedTreeKeys.includes(
      chatExpansionKey("project", project.id, true),
    )
      ? true
      : expandedTreeKeys.includes(chatExpansionKey("project", project.id, false))
        ? false
        : undefined;
    const collapsed = storedExpanded === undefined
      ? projectSessions.length > 0
      : !storedExpanded;
    const pinned = pinnedProjectSet.has(project.id);

    return (
      <section
        key={project.id}
        className="mt-1"
        data-chat-project-group={project.id}
      >
        <div
          className={cn(
            "group/row flex items-center gap-1 rounded-md px-2",
            dropProjectId === project.id && "bg-brand/10 ring-1 ring-brand/40",
          )}
          onDragOver={(e) => {
            const types = e.dataTransfer.types;
            const isSession = types.includes(
              "application/x-multica-chat-session",
            );
            const isProject = types.includes("application/x-multica-project");
            if (!isSession && !isProject) return;
            if (isProject && draggingProjectId === project.id) return;
            e.preventDefault();
            e.dataTransfer.dropEffect = "move";
            setDropProjectId(project.id);
          }}
          onDragLeave={() =>
            setDropProjectId((current) =>
              current === project.id ? null : current,
            )
          }
          onDrop={(e) => {
            const sessionId = e.dataTransfer.getData(
              "application/x-multica-chat-session",
            );
            if (sessionId) {
              e.preventDefault();
              moveSessionToProject(sessionId, project.id);
              return;
            }
            const sourceProjectId = e.dataTransfer.getData(
              "application/x-multica-project",
            );
            if (sourceProjectId && sourceProjectId !== project.id) {
              e.preventDefault();
              moveProjectToFolder(
                sourceProjectId,
                folders.folderOf.get(project.id) ?? null,
                project.id,
              );
            }
          }}
          data-chat-project-row={project.id}
          data-chat-project-drop-target={
            dropProjectId === project.id ? "true" : undefined
          }
        >
          <button
            type="button"
            aria-expanded={!collapsed}
            onClick={() => {
              setExpandedTreeKey(
                chatExpansionKey("project", project.id, collapsed),
                true,
              );
              setExpandedTreeKey(
                chatExpansionKey("project", project.id, !collapsed),
                false,
              );
            }}
            draggable
            onDragStart={(e) => {
              e.stopPropagation();
              e.dataTransfer.setData(
                "application/x-multica-project",
                project.id,
              );
              e.dataTransfer.effectAllowed = "move";
              setDraggingProjectId(project.id);
            }}
            onDragEnd={() => {
              setDraggingProjectId(null);
              setDropProjectId(null);
              setDropFolderId(null);
            }}
            className={cn(
              "flex min-w-0 flex-1 cursor-grab items-center gap-1 rounded-md px-1 py-1 text-left text-caption font-semibold text-muted-foreground hover:bg-accent/50 hover:text-foreground active:cursor-grabbing",
              dropProjectId === project.id &&
                draggingProjectId !== project.id &&
                "bg-brand/10 ring-1 ring-brand/40",
            )}
          >
            <ChevronRight
              aria-hidden="true"
              className={cn(
                "size-3.5 shrink-0 transition-transform",
                !collapsed && "rotate-90",
              )}
            />
            {pinned && (
              <Pin
                aria-label={t(($) => $.list.pinned)}
                className="size-3 shrink-0 -rotate-45 fill-current"
              />
            )}
            <span className="min-w-0 truncate">
              {project.icon ?? "📁"} {project.title}{" "}
              <span className="font-normal">({projectSessions.length})</span>
            </span>
          </button>
          <div className="relative shrink-0">
            <ProjectMenu
              project={project}
              triggerClassName="opacity-100"
              pinLabel={t(($) => $.list.pin_project)}
              unpinLabel={t(($) => $.list.unpin_project)}
              leading={
                onNewProjectChat ? (
                  <DropdownMenuItem
                    onClick={() => setProjectPickerId(project.id)}
                  >
                    <Plus className="size-3.5" />
                    {t(($) => $.window.new_chat_tooltip)}
                  </DropdownMenuItem>
                ) : undefined
              }
            />
            {onNewProjectChat && (
              <AgentPicker
                agents={agents}
                userId={projectPickerUserId}
                open={projectPickerId === project.id}
                onOpenChange={(open) => {
                  if (!open) setProjectPickerId(null);
                }}
                onSelect={(agent) => {
                  setProjectPickerId(null);
                  onNewProjectChat(project.id, agent);
                }}
                nativeButton={false}
                triggerRender={
                  <span
                    className="pointer-events-none absolute inset-0"
                    aria-hidden="true"
                  />
                }
                trigger={null}
                side="bottom"
                align="end"
              />
            )}
          </div>
        </div>
        {!collapsed && (
          <SessionHistoryList
            sessions={projectSessions}
            renderRow={renderRow}
            animateExit
            scrollable={
              projectSessions.length > SESSION_LIST_VIRTUALIZE_AFTER
            }
          />
        )}
      </section>
    );
  };

  if (
    historySessions.length === 0 &&
    activeProjects.length === 0 &&
    folders.folders.length === 0
  ) {
    return (
      <>
        <div className="px-3 py-1.5 text-caption text-muted-foreground">
          {t(($) => $.window.no_previous)}
        </div>
        {archivedEntry}
      </>
    );
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div
        data-testid="chat-groups-scroll"
        className="scrollbar-slim min-h-0 flex-1 overflow-y-auto pt-1"
      >
        {hasProjectGroups && (
          <section data-testid="chat-section-projects" data-chat-section="projects">
            <div className="flex items-center px-3 pb-1">
              <span className="text-micro font-semibold uppercase tracking-wide text-faint-foreground">
                {tLayout(($) => $.nav.projects)}
              </span>
            </div>
            {folderSections.map(({ folder, projects: folderProjects }) => {
              const storedExpanded = expandedTreeKeys.includes(
                chatExpansionKey("folder", folder.id, true),
              )
                ? true
                : expandedTreeKeys.includes(chatExpansionKey("folder", folder.id, false))
                  ? false
                  : undefined;
              const collapsed = storedExpanded === undefined ? false : !storedExpanded;
              return (
                <section
                  key={folder.id}
                  className="mt-1"
                  data-chat-folder={folder.id}
                >
                  <div
                    className={cn(
                      "group/row flex items-center gap-1 rounded-md px-2",
                      dropFolderId === folder.id &&
                        "bg-brand/10 ring-1 ring-brand/40",
                    )}
                    onDragOver={(e) => {
                      const types = e.dataTransfer.types;
                      if (
                        !types.includes("application/x-multica-project") &&
                        !types.includes("application/x-multica-folder")
                      ) {
                        return;
                      }
                      e.preventDefault();
                      e.dataTransfer.dropEffect = "move";
                      setDropFolderId(folder.id);
                    }}
                    onDragLeave={() =>
                      setDropFolderId((current) =>
                        current === folder.id ? null : current,
                      )
                    }
                    onDrop={(e) => {
                      const sourceFolderId = e.dataTransfer.getData(
                        "application/x-multica-folder",
                      );
                      if (
                        sourceFolderId &&
                        sourceFolderId !== folder.id
                      ) {
                        e.preventDefault();
                        reorderFolder(sourceFolderId, folder.id);
                        return;
                      }
                      const sourceProjectId = e.dataTransfer.getData(
                        "application/x-multica-project",
                      );
                      if (sourceProjectId) {
                        e.preventDefault();
                        moveProjectToFolder(
                          sourceProjectId,
                          folder.id,
                          folderProjects[0]?.id,
                        );
                      }
                    }}
                    data-chat-folder-drop-target={
                      dropFolderId === folder.id ? "true" : undefined
                    }
                  >
                    <button
                      type="button"
                      aria-expanded={!collapsed}
                      onClick={() => {
                        setExpandedTreeKey(
                          chatExpansionKey("folder", folder.id, collapsed),
                          true,
                        );
                        setExpandedTreeKey(
                          chatExpansionKey("folder", folder.id, !collapsed),
                          false,
                        );
                      }}
                      draggable
                      onDragStart={(e) => {
                        e.stopPropagation();
                        e.dataTransfer.setData(
                          "application/x-multica-folder",
                          folder.id,
                        );
                        e.dataTransfer.effectAllowed = "move";
                        setDraggingFolderId(folder.id);
                      }}
                      onDragEnd={() => {
                        setDraggingFolderId(null);
                        setDropFolderId(null);
                        setDropProjectId(null);
                      }}
                      className={cn(
                        "flex min-w-0 flex-1 cursor-grab items-center gap-1 rounded-md px-1 py-1 text-left text-caption font-semibold text-muted-foreground hover:bg-accent/50 hover:text-foreground active:cursor-grabbing",
                        draggingFolderId === folder.id && "text-faint-foreground",
                      )}
                    >
                      <ChevronRight
                        aria-hidden="true"
                        className={cn(
                          "size-3.5 shrink-0 transition-transform",
                          !collapsed && "rotate-90",
                        )}
                      />
                      {collapsed ? (
                        <Folder className="size-3.5 shrink-0" />
                      ) : (
                        <FolderOpen className="size-3.5 shrink-0" />
                      )}
                      <span className="min-w-0 flex-1 truncate">
                        {folder.name}{" "}
                        <span className="font-normal">
                          ({folderProjects.length})
                        </span>
                      </span>
                    </button>
                    {foldersExtension && (
                      <foldersExtension.FolderMenu
                        folder={folder}
                        showTrigger
                      />
                    )}
                  </div>
                  {!collapsed &&
                    (folderProjects.length > 0 ? (
                      <div className="ml-2">
                        {folderProjects.map(renderProjectGroup)}
                      </div>
                    ) : (
                      <div className="px-5 py-1 text-caption text-faint-foreground">
                        {folders.labels.empty}
                      </div>
                    ))}
                </section>
              );
            })}
            {looseProjects.map(renderProjectGroup)}
          </section>
        )}
        {(ungroupedSessions.length > 0 || hasProjectGroups) && (
        <section
          data-testid="chat-section-history"
          data-chat-section="history"
          className={cn("mt-3", !hasProjectGroups && "mt-0")}
          onDragOver={(e) => {
            if (!e.dataTransfer.types.includes("application/x-multica-chat-session")) return;
            e.preventDefault();
            e.dataTransfer.dropEffect = "move";
          }}
          onDrop={(e) => {
            const sessionId = e.dataTransfer.getData("application/x-multica-chat-session");
            if (!sessionId) return;
            e.preventDefault();
            moveSessionToProject(sessionId, null);
          }}
        >
          {hasProjectGroups && (
            <button
              type="button"
              aria-expanded={!historyCollapsed}
              onClick={() => setHistoryCollapsed((current) => !current)}
              className="flex shrink-0 items-center gap-1 rounded-md px-2 py-1 text-left text-micro font-semibold uppercase tracking-wide text-faint-foreground hover:bg-accent/50 hover:text-foreground"
            >
              <ChevronRight
                aria-hidden="true"
                className={cn("size-3.5 transition-transform", !historyCollapsed && "rotate-90")}
              />
              {t(($) => $.window.history_group)}
            </button>
          )}
          {!historyCollapsed && (
            <SessionHistoryList
              key="history"
              sessions={ungroupedSessions}
              renderRow={renderRow}
              animateExit
              scrollable={ungroupedSessions.length > SESSION_LIST_VIRTUALIZE_AFTER}
            />
          )}
        </section>
        )}
      </div>
      {archivedEntry && <div className="shrink-0">{archivedEntry}</div>}
      {rowContextMenu}
    </div>
  );
}

function RowAction({
  icon,
  label,
  onClick,
  danger,
}: {
  icon: React.ReactNode;
  label: string;
  onClick: () => void;
  danger?: boolean;
}) {
  return (
    <DeferredTooltip
      content={label}
      trigger={
        <button
          type="button"
          aria-label={label}
          onPointerDown={(e) => {
            e.preventDefault();
            e.stopPropagation();
          }}
          onClick={(e) => {
            e.stopPropagation();
            e.preventDefault();
            onClick();
          }}
          className={cn(
            "inline-flex size-7 items-center justify-center rounded-xs text-muted-foreground transition-colors focus-visible:outline-none",
            danger
              ? "hover:bg-destructive/10 hover:text-destructive focus-visible:bg-destructive/10 focus-visible:text-destructive"
              : "hover:bg-accent hover:text-foreground focus-visible:bg-accent focus-visible:text-foreground",
          )}
        >
          {icon}
        </button>
      }
    />
  );
}

function ConfirmRow({
  label,
  cancelText,
  confirmText,
  pending,
  onCancel,
  onConfirm,
}: {
  label: string;
  cancelText: string;
  confirmText: string;
  pending: boolean;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  return (
    <div className="flex min-w-0 flex-1 items-center gap-2">
      <span className="min-w-0 flex-1 truncate text-caption font-medium text-destructive">{label}</span>
      <div className="flex shrink-0 items-center gap-1">
        <button
          type="button"
          onPointerDown={(e) => {
            e.preventDefault();
            e.stopPropagation();
          }}
          onClick={(e) => {
            e.stopPropagation();
            e.preventDefault();
            onCancel();
          }}
          disabled={pending}
          className="inline-flex h-6 items-center rounded-xs px-2 text-micro font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground disabled:opacity-50"
        >
          {cancelText}
        </button>
        <button
          type="button"
          onPointerDown={(e) => {
            e.preventDefault();
            e.stopPropagation();
          }}
          onClick={(e) => {
            e.stopPropagation();
            e.preventDefault();
            onConfirm();
          }}
          disabled={pending}
          className="inline-flex h-6 items-center rounded-xs px-2 text-micro font-medium text-destructive transition-colors hover:bg-destructive/10 disabled:opacity-50"
        >
          {confirmText}
        </button>
      </div>
    </div>
  );
}

"use client";

import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlarmClock,
  Archive,
  ArchiveRestore,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Clock,
  Ellipsis,
  Folder,
  FolderInput,
  FolderOpen,
  Plus,
  Link2,
  Loader2,
  Pencil,
  Pin,
  PinOff,
  Square,
  Trash2,
} from "@multica/ui/icons";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { cn } from "@multica/ui/lib/utils";
import { copyText } from "@multica/ui/lib/clipboard";
import { toast } from "sonner";
import { useWorkspaceId } from "@multica/core/hooks";
import { paths, useWorkspaceSlug } from "@multica/core/paths";
import { useWorkspacePresenceMap } from "@multica/core/agents";
import { api } from "@multica/core/api";
import {
  pendingChatTasksOptions,
  chatKeys,
  myChatWakeupsOptions,
  sessionActivityTime,
  sortChatSessions,
} from "@multica/core/chat/queries";
import {
  useDeleteChatSession,
  useSetChatSessionArchived,
  useSetChatSessionPinned,
  useUpdateChatSession,
} from "@multica/core/chat/mutations";
import { useChatStore } from "@multica/core/chat";
import type { Agent, ChatFolder, ChatSession, PendingChatTasksResponse } from "@multica/core/types";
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
import { SessionHistoryList } from "./session-history-list";
import { SessionRenameInput } from "./session-rename-input";
import type { ChatFolderAction } from "./chat-folder-dialog";
import { NewChatMenu } from "./new-chat-button";

const CHAT_SESSION_DRAG_TYPE = "application/x-multica-chat-session";

const apiLogger = createLogger("chat.api");

// IM-style timestamp: today → clock, this year → M/D, else full date.
function formatChatTime(date: Date, locale: string): string {
  const now = new Date();
  if (date.toDateString() === now.toDateString()) {
    return date.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" });
  }
  if (date.getFullYear() === now.getFullYear()) {
    return date.toLocaleDateString(locale, { month: "numeric", day: "numeric" });
  }
  return date.toLocaleDateString(locale);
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
  folderControls,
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
  folderControls?: {
    folders: ChatFolder[];
    error: boolean;
    chatAgents: Agent[];
    userId: string | undefined;
    creatingChat: boolean;
    onCreateChat: (agent: Agent, folderId: string) => void;
    onRetry: () => void;
    onAction: (action: ChatFolderAction) => void;
    onDrop: (session: ChatSession, folderId: string) => void;
  };
}) {
  const { t } = useT("chat");
  const { t: tLayout } = useT("layout");
  const locale = useLocale();
  const wsId = useWorkspaceId();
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

  // Split the flat cache locally: active chats fill the default history view,
  // archived chats fill the "Archived" view. Both sorted pinned-first (then by
  // activity) so the list stays ordered even after an optimistic pin/archive or
  // a WS patch mutates the flat cache in place.
  const historySessions = useMemo(
    () => sortChatSessions(sessions.filter((s) => s.status !== "archived")),
    [sessions],
  );
  const archivedSessions = useMemo(
    () => sortChatSessions(sessions.filter((s) => s.status === "archived")),
    [sessions],
  );

  // Which view is showing. Falls back to history when the archived list drains
  // (last chat unarchived / deleted) so we never strand the user on an empty
  // archive.
  const [view, setView] = useState<"history" | "archived">("history");
  useEffect(() => {
    if (view === "archived" && archivedSessions.length === 0) setView("history");
  }, [view, archivedSessions.length]);

  const [confirmingDeleteId, setConfirmingDeleteId] = useState<string | null>(null);
  const [confirmingStopId, setConfirmingStopId] = useState<string | null>(null);
  const [stoppingTaskId, setStoppingTaskId] = useState<string | null>(null);
  const [renamingRow, setRenamingRow] = useState<string | null>(null);
  const [expandedFolders, setExpandedFolders] = useState<Set<string>>(() => new Set());
  const [dropTarget, setDropTarget] = useState<string | null>(null);
  const groupedSessions = useMemo(() => {
    const grouped = new Map<string, ChatSession[]>();
    for (const session of historySessions) {
      if (!session.folder_id) continue;
      const group = grouped.get(session.folder_id);
      if (group) group.push(session);
      else grouped.set(session.folder_id, [session]);
    }
    return grouped;
  }, [historySessions]);
  const updateSession = useUpdateChatSession();
  // One right-click menu for every row; it keeps the session it opened on
  // through its close animation.
  const [contextMenu, setContextMenu] = useState<RowMenuState & { sessionId: string | null; rowKey?: string }>({
    ...CLOSED_ROW_MENU,
    sessionId: null,
  });
  const deleteSession = useDeleteChatSession();
  const setPinned = useSetChatSessionPinned();
  const setArchived = useSetChatSessionArchived();
  const setActiveSession = useChatStore((s) => s.setActiveSession);
  const queryClient = useQueryClient();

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
  const menuActionsFor = (session: ChatSession, rowKey: string): RowActionItem[] => {
    if (view === "archived") return [];
    const href = sessionHref(session.id);
    return [
      {
        key: "rename",
        icon: <Pencil className="size-3.5" />,
        label: t(($) => $.header.rename),
        onSelect: () => setRenamingRow(rowKey),
      },
      ...(folderControls && (folderControls.folders.length > 0 || session.folder_id)
        ? [{
            key: "move-folder",
            icon: <FolderInput className="size-3.5" />,
            label: t(($) => $.folders.move),
            onSelect: () => folderControls.onAction({ kind: "move", session }),
          }]
        : []),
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
    setRenamingRow(null);
    const title = value.trim();
    if (!title || title === (session.title ?? "")) return;
    updateSession.mutate({ sessionId: session.id, title });
  };

  const renderRow = (session: ChatSession, folderId?: string) => {
    const rowKey = `${folderId ?? "recent"}:${session.id}`;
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
    const isRenaming = renamingRow === rowKey;
    const titleText = session.title?.trim() || t(($) => $.window.untitled);
    const last = session.last_message ?? null;
    const activityTime = sessionActivityTime(session);
    const activityDate = activityTime === undefined ? undefined : new Date(activityTime);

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
    const menuActions = menuActionsFor(session, rowKey);

    return (
      <div
        key={session.id}
        data-chat-thread-row={session.id}
        draggable={Boolean(folderControls && view === "history" && !isRenaming && !isConfirmingAction)}
        onDragStart={(event) => {
          event.dataTransfer.setData(CHAT_SESSION_DRAG_TYPE, session.id);
          event.dataTransfer.effectAllowed = "move";
        }}
        onDragEnd={() => setDropTarget(null)}
        aria-current={isCurrent ? "true" : undefined}
        tabIndex={0}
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
          setContextMenu({ open: true, point: { x: e.clientX, y: e.clientY }, sessionId: session.id, rowKey });
        }}
        className={cn(
          // Fixed height so nothing (hover actions, confirm prompts) can change
          // the row size and make the list jump. Content is vertically centered.
          "group/row relative flex h-14 min-w-0 cursor-default items-center gap-3 rounded-md px-2 outline-none transition-colors focus-visible:ring-1 focus-visible:ring-ring",
          isCurrent ? "bg-accent" : "hover:bg-accent/50",
          isConfirmingAction && "bg-destructive/5 hover:bg-destructive/5",
        )}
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
                  onCancel={() => setRenamingRow(null)}
                />
              </div>
            ) : (
              <span className={cn("min-w-0 flex-1 truncate text-body", unread > 0 ? "font-semibold text-foreground" : "font-medium")}>
                {titleText}
              </span>
            )}
            {activityDate && (
              <time
                dateTime={activityDate.toISOString()}
                className="ml-auto shrink-0 text-micro text-muted-foreground"
              >
                {formatChatTime(activityDate, locale)}
              </time>
            )}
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
          ? [rowActionsFor(contextMenuSession), menuActionsFor(contextMenuSession, contextMenu.rowKey ?? `recent:${contextMenuSession.id}`)]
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

  const foldersHeader = folderControls && (
    <>
      {folderControls.error && (
        <button type="button" onClick={folderControls.onRetry} className="px-2 py-1 text-caption text-destructive">
          {t(($) => $.folders.load_error)}
        </button>
      )}
      {folderControls.folders.map((folder) => {
        const children = groupedSessions.get(folder.id) ?? [];
        const expanded = expandedFolders.has(folder.id);
        const Icon = expanded ? FolderOpen : Folder;
        return (
          <section key={folder.id} data-chat-folder={folder.id} className="mb-1">
            <div
              className={cn("flex items-center rounded-md", dropTarget === folder.id && "bg-accent ring-1 ring-ring")}
              onDragOver={(event) => {
                if (!event.dataTransfer.types.includes(CHAT_SESSION_DRAG_TYPE)) return;
                event.preventDefault();
                event.dataTransfer.dropEffect = "move";
                setDropTarget(folder.id);
              }}
              onDragLeave={(event) => {
                if (event.relatedTarget instanceof Node && event.currentTarget.contains(event.relatedTarget)) return;
                setDropTarget(null);
              }}
              onDrop={(event) => {
                event.preventDefault();
                setDropTarget(null);
                const id = event.dataTransfer.getData(CHAT_SESSION_DRAG_TYPE);
                const session = historySessions.find((item) => item.id === id);
                if (session && session.folder_id !== folder.id) folderControls.onDrop(session, folder.id);
              }}
            >
              <button
                type="button"
                aria-expanded={expanded}
                className="flex min-w-0 flex-1 items-center gap-2 rounded-md px-2 py-2 text-left text-body hover:bg-accent/50 focus-visible:ring-1 focus-visible:ring-ring"
                onClick={() => setExpandedFolders((previous) => {
                  const next = new Set(previous);
                  if (next.has(folder.id)) next.delete(folder.id);
                  else next.add(folder.id);
                  return next;
                })}
              >
                {expanded ? <ChevronDown className="size-4 shrink-0" /> : <ChevronRight className="size-4 shrink-0" />}
                <Icon className="size-4 shrink-0 text-muted-foreground" />
                <span className="min-w-0 flex-1 truncate">{folder.name}</span>
                <span className="text-caption tabular-nums text-muted-foreground">{children.length}</span>
              </button>
              <DropdownMenu>
                <DropdownMenuTrigger render={<IconButton variant="ghost" size="icon-sm" label={t(($) => $.folders.actions, { name: folder.name })} />}>
                  <Ellipsis />
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end">
                  <NewChatMenu
                    agents={folderControls.chatAgents}
                    userId={folderControls.userId}
                    label={t(($) => $.folders.new_chat_here)}
                    icon={<Plus />}
                    disabled={folderControls.creatingChat}
                    onSelect={(agent) => folderControls.onCreateChat(agent, folder.id)}
                  />
                  <DropdownMenuItem onClick={() => folderControls.onAction({ kind: "rename", folder })}>
                    <Pencil />{t(($) => $.folders.rename)}
                  </DropdownMenuItem>
                  <DropdownMenuItem variant="destructive" onClick={() => folderControls.onAction({ kind: "delete", folder })}>
                    <Trash2 />{t(($) => $.folders.delete)}
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
            {expanded && (
              <div className="ml-4 border-l border-border pl-1">
                {children.length > 0
                  ? children.map((session) => renderRow(session, folder.id))
                  : <p className="px-2 py-1 text-caption text-muted-foreground">{t(($) => $.folders.empty)}</p>}
              </div>
            )}
          </section>
        );
      })}
      <h2 className="px-2 pb-1 pt-2 text-caption font-medium text-muted-foreground">
        {t(($) => $.folders.recent)}
      </h2>
    </>
  );

  return (
    <>
      <SessionHistoryList
        key="history"
        sessions={historySessions}
        renderRow={renderRow}
        header={foldersHeader}
        footer={
          <>
            {historySessions.length === 0 && (
              <div className="px-3 py-1.5 text-caption text-muted-foreground">{t(($) => $.window.no_previous)}</div>
            )}
            {archivedEntry}
          </>
        }
        animateExit
      />
      {rowContextMenu}
    </>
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

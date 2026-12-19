"use client";

import { useEffect, useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  getBulkArchiveCandidates,
  type ChatTab,
} from "@multica/core/chat/filters";
import {
  undoArchiveChatBatch,
  useArchiveAllChatSessions,
  useArchiveAllReadChatSessions,
  useMarkAllChatSessionsRead,
} from "@multica/core/chat/mutations";
import { isChatSessionUnread } from "@multica/core/chat/unread";
import { useWorkspaceId } from "@multica/core/hooks";
import type { ChatSession, ChatSessionsBatchResponse } from "@multica/core/types";
import { IconButton } from "@multica/ui/components/common/icon-button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { Archive, MailOpen, MoreHorizontal, RefreshCw } from "@multica/ui/icons";
import { useT } from "../../i18n";
import { ChatArchiveAllDialog } from "./chat-archive-all-dialog";

const UNDO_TOAST_DURATION_MS = 10_000;
const UNDO_TOAST_SECONDS = UNDO_TOAST_DURATION_MS / 1000;

export type ChatArchiveGuardStatus = "ready" | "loading" | "error";

export function ChatListActions({
  tab,
  sessions,
  runningSessionIds,
  waitingSessionIds,
  archiveGuardStatus = "ready",
  onRetryArchiveGuard,
  onBatchArchived,
}: {
  tab: ChatTab;
  sessions: readonly ChatSession[];
  runningSessionIds: ReadonlySet<string>;
  waitingSessionIds?: ReadonlySet<string>;
  archiveGuardStatus?: ChatArchiveGuardStatus;
  onRetryArchiveGuard?: () => void;
  onBatchArchived?: (archivedIds: string[]) => void;
}) {
  const { t } = useT("chat");
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const [confirmMode, setConfirmMode] = useState<"all" | "read" | null>(null);

  const markAllRead = useMarkAllChatSessionsRead();
  const archiveAllRead = useArchiveAllReadChatSessions();
  const archiveAll = useArchiveAllChatSessions();

  const activeSessions = useMemo(
    () => sessions.filter((s) => s.status !== "archived"),
    [sessions],
  );
  const unreadIds = useMemo(
    () => activeSessions.filter(isChatSessionUnread).map((s) => s.id),
    [activeSessions],
  );
  const candidates = useMemo(
    () =>
      getBulkArchiveCandidates(
        activeSessions,
        runningSessionIds,
        waitingSessionIds,
      ),
    [activeSessions, runningSessionIds, waitingSessionIds],
  );

  const activeArchivableCount =
    confirmMode === "read"
      ? candidates.eligibleRead.length
      : confirmMode === "all"
        ? candidates.eligibleAll.length
        : 0;

  useEffect(() => {
    if (confirmMode !== null && (tab !== "chats" || activeArchivableCount === 0)) {
      setConfirmMode(null);
    }
  }, [tab, confirmMode, activeArchivableCount]);

  if (tab !== "chats") return null;

  const isArchiving = archiveAll.isPending || archiveAllRead.isPending;
  const guardReady = archiveGuardStatus === "ready";

  const showArchiveSuccessToast = (res: ChatSessionsBatchResponse) => {
    const archivedIds = res.ids;
    if (archivedIds.length === 0) {
      toast.info(t(($) => $.bulk.nothing_to_archive));
      return;
    }
    const actualProtected = res.protected_count ?? candidates.protectedCount;
    const cancelledWakeups = res.cancelled_wakeup_count ?? 0;
    const descriptionParts: string[] = [];
    if (actualProtected > 0) {
      descriptionParts.push(
        t(($) => $.bulk.archived_protected_hint, { count: actualProtected }),
      );
    }
    if (cancelledWakeups > 0) {
      descriptionParts.push(
        t(($) => $.bulk.archived_wakeups_cancelled_hint, {
          count: cancelledWakeups,
        }),
      );
      descriptionParts.push(
        t(($) => $.bulk.archived_undo_wakeups_hint, {
          seconds: UNDO_TOAST_SECONDS,
        }),
      );
    } else {
      descriptionParts.push(
        t(($) => $.bulk.archived_undo_hint, { seconds: UNDO_TOAST_SECONDS }),
      );
    }

    toast.success(t(($) => $.bulk.archived_many, { count: archivedIds.length }), {
      duration: UNDO_TOAST_DURATION_MS,
      description: descriptionParts.join(" "),
      action: {
        label: t(($) => $.bulk.undo),
        onClick: () => {
          void undoArchiveChatBatch(qc, wsId, archivedIds)
            .then((restored) => {
              if (restored.count > 0) {
                toast.success(
                  cancelledWakeups > 0
                    ? t(($) => $.bulk.restored_many_without_wakeups, {
                        count: restored.count,
                      })
                    : t(($) => $.bulk.restored_many, { count: restored.count }),
                );
              }
            })
            .catch(() => {
              toast.error(t(($) => $.bulk.undo_failed));
            });
        },
      },
    });
  };

  const handleMarkAllRead = async () => {
    if (unreadIds.length === 0 || markAllRead.isPending) return;
    try {
      const res = await markAllRead.mutateAsync(unreadIds);
      if (res.count > 0) {
        toast.success(t(($) => $.bulk.marked_all_read, { count: res.count }));
      }
    } catch {
      toast.error(t(($) => $.bulk.mark_all_read_failed));
    }
  };

  const executeArchiveAllRead = async () => {
    if (!guardReady || candidates.eligibleRead.length === 0 || isArchiving) return;
    try {
      const res = await archiveAllRead.mutateAsync({ runningSessionIds });
      if (res.ids.length > 0) onBatchArchived?.(res.ids);
      showArchiveSuccessToast(res);
    } catch {
      toast.error(t(($) => $.bulk.archive_failed));
    }
  };

  const executeArchiveAll = async () => {
    if (!guardReady || candidates.eligibleAll.length === 0 || isArchiving) return;
    try {
      const res = await archiveAll.mutateAsync({ runningSessionIds });
      if (res.ids.length > 0) onBatchArchived?.(res.ids);
      showArchiveSuccessToast(res);
    } catch {
      toast.error(t(($) => $.bulk.archive_failed));
    }
  };

  const handleArchiveAllReadClick = () => {
    if (!guardReady || candidates.eligibleRead.length === 0 || isArchiving) return;
    if (candidates.eligibleReadWakeupCount > 0) {
      setConfirmMode("read");
      return;
    }
    void executeArchiveAllRead();
  };

  const handleConfirmDialog = async () => {
    const mode = confirmMode;
    setConfirmMode(null);
    if (!mode || !guardReady || isArchiving) return;
    if (mode === "read") {
      await executeArchiveAllRead();
      return;
    }
    await executeArchiveAll();
  };

  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger
          render={
            <IconButton
              variant="ghost"
              size="icon-sm"
              label={t(($) => $.bulk.menu_aria)}
              tooltipSide="bottom"
              className="text-muted-foreground"
            />
          }
        >
          <MoreHorizontal className="size-4" />
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-60">
          <DropdownMenuItem
            disabled={unreadIds.length === 0 || markAllRead.isPending}
            onClick={() => void handleMarkAllRead()}
          >
            <MailOpen className="size-4 text-muted-foreground" />
            <span className="min-w-0 flex-1 truncate">
              {t(($) => $.bulk.mark_all_read)}
            </span>
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem
            disabled={!guardReady || candidates.eligibleRead.length === 0 || isArchiving}
            onClick={handleArchiveAllReadClick}
          >
            <Archive className="size-4 text-muted-foreground" />
            <span className="min-w-0 flex-1 truncate">
              {t(($) => $.bulk.archive_all_read)}
            </span>
          </DropdownMenuItem>
          <DropdownMenuItem
            disabled={!guardReady || candidates.eligibleAll.length === 0 || isArchiving}
            onClick={() => {
              if (guardReady) setConfirmMode("all");
            }}
          >
            <Archive className="size-4 text-muted-foreground" />
            <span className="min-w-0 flex-1 truncate">
              {t(($) => $.bulk.archive_all)}
            </span>
          </DropdownMenuItem>
          {archiveGuardStatus === "loading" && (
            <>
              <DropdownMenuSeparator />
              <div className="px-2 py-1.5 text-caption text-muted-foreground">
                {t(($) => $.bulk.guard_loading)}
              </div>
            </>
          )}
          {archiveGuardStatus === "error" && (
            <>
              <DropdownMenuSeparator />
              <div className="px-2 py-1.5 text-caption text-destructive">
                {t(($) => $.bulk.guard_error)}
              </div>
              {onRetryArchiveGuard && (
                <DropdownMenuItem onClick={onRetryArchiveGuard}>
                  <RefreshCw className="size-4 text-muted-foreground" />
                  <span className="min-w-0 flex-1 truncate">
                    {t(($) => $.bulk.guard_retry)}
                  </span>
                </DropdownMenuItem>
              )}
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>

      <ChatArchiveAllDialog
        mode={confirmMode}
        onOpenChange={(open) => {
          if (!open) setConfirmMode(null);
        }}
        archivableCount={
          confirmMode === "read"
            ? candidates.eligibleRead.length
            : candidates.eligibleAll.length
        }
        protectedCount={candidates.protectedCount}
        wakeupSessionCount={
          confirmMode === "read"
            ? candidates.eligibleReadWakeupCount
            : candidates.eligibleAllWakeupCount
        }
        isPending={isArchiving || !guardReady}
        onConfirm={() => void handleConfirmDialog()}
      />
    </>
  );
}

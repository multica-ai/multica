"use client";

import { useCallback } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api, ApiError, errorCode } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { recordChatSteerReceipt } from "@multica/core/chat/message-cache";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import { chatKeys } from "@multica/core/chat/queries";
import {
  prioritizePendingChatTask,
  removePendingChatTask,
  reorderPendingChatTasks,
  updatePendingChatTaskContent,
} from "@multica/core/chat/pending";
import { removeChatMessageFromCaches } from "@multica/core/realtime";
import { createLogger } from "@multica/core/logger";
import type {
  Attachment,
  CancelTaskResponse,
  ChatPendingTask,
  ChatQuotedMessage,
} from "@multica/core/types";
import { useT } from "../../i18n";

const apiLogger = createLogger("chat.api");

type EnqueueLocalRestore = (restore: {
  id: string;
  content: string;
  attachments?: Attachment[];
  quotedMessage?: ChatQuotedMessage;
  sessionId: string;
}) => void;

type CancelOptions = {
  restoreDraftToInput: boolean;
  source: string;
  queuedAction?: "edit" | "remove";
};

export function useChatTaskActions(
  activeSessionId: string | null,
  visiblePending: ChatPendingTask | undefined,
  sessionRuntimeId: string | undefined,
  enqueueLocalRestore: EnqueueLocalRestore,
) {
  const { t } = useT("chat");
  const wsId = useWorkspaceId();
  const qc = useQueryClient();

  const { data: runtimes } = useQuery({ ...runtimeListOptions(wsId), enabled: !!wsId && !!sessionRuntimeId });
  const nativeSteer = typeof visiblePending?.steer_turn_id === "string" ||
    (visiblePending?.steer_turn_id === undefined &&
      runtimes?.some((runtime) => runtime.id === sessionRuntimeId && runtime.provider === "agents_api"));
  const waitingForTurn = nativeSteer && !visiblePending?.steer_turn_id &&
    (visiblePending?.status === "queued" || visiblePending?.status === "dispatched" || visiblePending?.status === "running");
  const displayPendingTask = waitingForTurn ? { ...visiblePending, status: "waiting_remote_turn" } : visiblePending;

  const cancelChatTask = useCallback(
    async (
      taskId: string,
      sessionId: string,
      options: CancelOptions,
    ): Promise<CancelTaskResponse | null> => {
      apiLogger.info("cancelTask.start", {
        taskId,
        sessionId,
        source: options.source,
      });
      const workspace = { workspaceId: wsId };
      const pendingKey = chatKeys.pendingTask(sessionId);
      await qc.cancelQueries({ queryKey: pendingKey });
      const pendingSnapshot = qc.getQueryData<ChatPendingTask>(pendingKey);
      const derivedQueuedAction = !options.queuedAction &&
        (options.restoreDraftToInput &&
            pendingSnapshot?.task_id === taskId &&
            pendingSnapshot.status === "queued" &&
            pendingSnapshot.supports_queue === true);
      let queuedAction = options.queuedAction ??
        (derivedQueuedAction ? "edit" : undefined);
      qc.setQueryData<ChatPendingTask>(
        pendingKey,
        (old) => removePendingChatTask(old, taskId),
      );

      try {
        let result: CancelTaskResponse;
        try {
          // Scoped to this controller's workspace so a cancel that resolves
          // after a workspace switch still reaches the task's workspace.
          result = await api.cancelTaskById(
            taskId,
            queuedAction ? { queuedAction, sessionId, workspace } : { workspace },
          );
        } catch (err) {
          if (!(derivedQueuedAction && err instanceof ApiError && err.status === 409)) {
            throw err;
          }
          // The daemon claimed the task after our cached queued snapshot.
          // Preserve Stop semantics by cancelling its new active state.
          queuedAction = undefined;
          result = await api.cancelTaskById(taskId, { workspace });
        }
        const restored = result.cancelled_chat_message;
        if (restored) {
          removeChatMessageFromCaches(qc, restored.chat_session_id, restored.message_id);
          if (
            restored.restore_to_input &&
            !queuedAction &&
            options.restoreDraftToInput &&
            restored.chat_session_id === sessionId
          ) {
            enqueueLocalRestore({
              id: restored.message_id,
              content: restored.content,
              attachments: restored.attachments,
              quotedMessage: restored.quoted_message,
              sessionId: restored.chat_session_id,
            });
          }
        }
        qc.invalidateQueries({ queryKey: chatKeys.messages(sessionId) });
        qc.invalidateQueries({ queryKey: chatKeys.messagesPage(sessionId) });
        apiLogger.info("cancelTask.success", {
          taskId,
          sessionId,
          restoredToInput: !!restored?.restore_to_input && options.restoreDraftToInput,
        });
        return result;
      } catch (err) {
        qc.setQueryData(pendingKey, pendingSnapshot);
        apiLogger.warn("cancelTask.error (task may have already finished)", {
          taskId,
          sessionId,
          err,
        });
        qc.invalidateQueries({ queryKey: chatKeys.messages(sessionId) });
        qc.invalidateQueries({ queryKey: chatKeys.messagesPage(sessionId) });
        return null;
      } finally {
        qc.invalidateQueries({ queryKey: pendingKey });
        if (queuedAction === "edit") {
          qc.invalidateQueries({ queryKey: chatKeys.draftRestores(sessionId) });
        }
        if (wsId) qc.invalidateQueries({ queryKey: chatKeys.pendingTasks(wsId) });
      }
    },
    [qc, enqueueLocalRestore, wsId],
  );

  const handleEditQueuedTask = useCallback(
    async (taskId: string) => {
      if (!activeSessionId) return;
      const result = await cancelChatTask(taskId, activeSessionId, {
        restoreDraftToInput: true,
        source: "queued-message-edit",
        queuedAction: "edit",
      });
      if (!result) toast.error(t(($) => $.queue.action_failed_toast));
    },
    [activeSessionId, cancelChatTask, t],
  );

  const handleRemoveQueuedTask = useCallback(
    async (taskId: string) => {
      if (!activeSessionId) return;
      const result = await cancelChatTask(taskId, activeSessionId, {
        restoreDraftToInput: false,
        source: "queued-message-remove",
        queuedAction: "remove",
      });
      if (!result) toast.error(t(($) => $.queue.action_failed_toast));
    },
    [activeSessionId, cancelChatTask, t],
  );

  const handleClearQueuedTasks = useCallback(async () => {
    if (!activeSessionId) return;
    const pendingKey = chatKeys.pendingTask(activeSessionId);
    await qc.cancelQueries({ queryKey: pendingKey });
    try {
      await api.clearQueuedChatTasks(activeSessionId);
      const pending = qc.getQueryData<ChatPendingTask>(pendingKey);
      for (const task of pending?.queued_tasks ?? []) {
        if (task.message_id) {
          removeChatMessageFromCaches(qc, activeSessionId, task.message_id);
        }
      }
      qc.setQueryData<ChatPendingTask>(pendingKey, (old) =>
        (old?.queued_tasks ?? []).reduce<ChatPendingTask | undefined>(
          (current, task) => removePendingChatTask(current, task.task_id),
          old,
        )
      );
    } catch (err) {
      apiLogger.warn("clearQueuedTasks.error", {
        sessionId: activeSessionId,
        err,
      });
      toast.error(t(($) => $.queue.action_failed_toast));
    } finally {
      qc.invalidateQueries({ queryKey: pendingKey });
      qc.invalidateQueries({ queryKey: chatKeys.messages(activeSessionId) });
      qc.invalidateQueries({ queryKey: chatKeys.messagesPage(activeSessionId) });
      if (wsId) qc.invalidateQueries({ queryKey: chatKeys.pendingTasks(wsId) });
    }
  }, [activeSessionId, qc, t, wsId]);

  const handleSendQueuedTaskNow = useCallback(
    async (taskId: string) => {
      const visibleHeadId = visiblePending?.task_id;
      if (!activeSessionId || !visibleHeadId) return;
      const pendingKey = chatKeys.pendingTask(activeSessionId);
      try {
        const turnId = visiblePending.steer_turn_id;
        const result = turnId
          ? await api.prioritizeQueuedChatTask(activeSessionId, taskId, visibleHeadId, turnId)
          : await api.prioritizeQueuedChatTask(activeSessionId, taskId, visibleHeadId);
        if (result.task_id !== taskId) throw new Error("invalid prioritize response");
        if (result.steer_status !== undefined) {
          const status = result.steer_status;
          const queued = visiblePending.queued_tasks?.find((task) => task.task_id === taskId);
          recordChatSteerReceipt(qc, activeSessionId, taskId, queued?.message_id, status);
          qc.setQueryData<ChatPendingTask>(pendingKey, (old) => old?.queued_tasks
            ? { ...old, queued_tasks: old.queued_tasks.filter((task) => task.task_id !== taskId) }
            : old);
          // The original bubble may be outside the loaded page of history.
          const label = t(($) => $.message_list.steer_receipt[status]);
          if (status === "rejected") toast.error(label);
          else if (status === "unknown") toast.warning(label);
          else toast.message(label);
          return;
        }
        // A legacy response can request cancellation even for a native runtime.
        // After a reload, wait for the session's runtime before acting on that instruction.
        if (typeof turnId === "string" || (result.active_task_id && result.active_task_id !== visibleHeadId)) {
          toast.error(t(($) => $.queue.steer_unconfirmed));
          return;
        }
        if (sessionRuntimeId) {
          const runtimes = wsId ? await qc.ensureQueryData(runtimeListOptions(wsId)) : undefined;
          const runtime = runtimes?.find((row) => row.id === sessionRuntimeId);
          if (runtime?.provider === "agents_api" || (!runtime && result.active_task_id)) {
            toast.error(t(($) => $.queue.steer_unconfirmed));
            return;
          }
        }
        qc.setQueryData<ChatPendingTask>(pendingKey, (old) => prioritizePendingChatTask(old, taskId));
        if (result.active_task_id) {
          const cancelled = await cancelChatTask(result.active_task_id, activeSessionId, {
            restoreDraftToInput: true,
            source: "queued-message-send-now",
          });
          // If the active task already completed in the millisecond between
          // prioritize and cancel, the prioritized task is already next to run.
          if (!cancelled) {
            apiLogger.info("sendQueuedTaskNow: active task already settled", {
              taskId,
              activeTaskId: result.active_task_id,
              sessionId: activeSessionId,
            });
          }
        }
      } catch (err) {
        apiLogger.warn("sendQueuedTaskNow.error", {
          taskId,
          sessionId: activeSessionId,
          err,
        });
        const httpStatus = err instanceof ApiError ? err.status : undefined;
        if (httpStatus === 403) toast.error(t(($) => $.queue.steer_no_permission));
        else if (errorCode(err) === "steer_still_queued") toast.message(t(($) => $.queue.steer_still_queued));
        else if (httpStatus === 409) toast.error(t(($) => $.queue.steer_unavailable_toast));
        else toast.error(t(($) => $.queue.steer_unconfirmed));
      } finally {
        // Also reconcile a lost response: the server may have promoted the message.
        await Promise.all([
          qc.invalidateQueries({ queryKey: pendingKey }),
          qc.invalidateQueries({ queryKey: chatKeys.messages(activeSessionId) }),
          qc.invalidateQueries({ queryKey: chatKeys.messagesPage(activeSessionId) }),
        ]);
      }
    },
    [activeSessionId, cancelChatTask, qc, sessionRuntimeId, t, visiblePending, wsId],
  );

  const handleReorderQueuedTasks = useCallback(
    async (taskIds: string[]): Promise<boolean> => {
      if (!activeSessionId || taskIds.length < 2) return false;
      const pendingKey = chatKeys.pendingTask(activeSessionId);
      await qc.cancelQueries({ queryKey: pendingKey });
      const pendingSnapshot = qc.getQueryData<ChatPendingTask>(pendingKey);
      qc.setQueryData<ChatPendingTask>(
        pendingKey,
        (old) => reorderPendingChatTasks(old, taskIds),
      );
      try {
        const result = await api.reorderQueuedChatTasks(activeSessionId, taskIds);
        if (result.queued_tasks.length > 0) {
          qc.setQueryData<ChatPendingTask>(pendingKey, (old) =>
            old ? { ...old, queued_tasks: result.queued_tasks } : old,
          );
        }
        return true;
      } catch (err) {
        qc.setQueryData(pendingKey, pendingSnapshot);
        apiLogger.warn("reorderQueuedTasks.error", {
          taskIds,
          sessionId: activeSessionId,
          err,
        });
        toast.error(t(($) => $.queue.action_failed_toast));
        return false;
      } finally {
        qc.invalidateQueries({ queryKey: pendingKey });
      }
    },
    [activeSessionId, qc, t],
  );

  const handleUpdateQueuedTask = useCallback(
    async (taskId: string, content: string): Promise<boolean> => {
      if (!activeSessionId || !content.trim()) return false;
      const pendingKey = chatKeys.pendingTask(activeSessionId);
      await qc.cancelQueries({ queryKey: pendingKey });
      const pendingSnapshot = qc.getQueryData<ChatPendingTask>(pendingKey);
      qc.setQueryData<ChatPendingTask>(
        pendingKey,
        (old) => updatePendingChatTaskContent(old, taskId, content),
      );
      try {
        const updated = await api.updateQueuedChatTask(activeSessionId, taskId, content);
        if (updated.task_id !== taskId) {
          throw new Error("invalid update queued task response");
        }
        qc.setQueryData<ChatPendingTask>(pendingKey, (old) =>
          old
            ? {
                ...old,
                queued_tasks: (old.queued_tasks ?? []).map((task) =>
                  task.task_id === taskId ? { ...task, ...updated } : task,
                ),
              }
            : old,
        );
        return true;
      } catch (err) {
        qc.setQueryData(pendingKey, pendingSnapshot);
        apiLogger.warn("updateQueuedTask.error", {
          taskId,
          sessionId: activeSessionId,
          err,
        });
        toast.error(t(($) => $.queue.action_failed_toast));
        return false;
      } finally {
        qc.invalidateQueries({ queryKey: pendingKey });
      }
    },
    [activeSessionId, qc, t],
  );

  return {
    nativeSteer,
    displayPendingTask,
    cancelChatTask,
    handleEditQueuedTask,
    handleUpdateQueuedTask,
    handleReorderQueuedTasks,
    handleRemoveQueuedTask,
    handleClearQueuedTasks,
    handleSendQueuedTaskNow,
  };
}

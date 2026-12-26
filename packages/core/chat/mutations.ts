import { useMutation, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api, ApiError } from "../api";
import { useWorkspaceId } from "../hooks";
import { chatKeys, sortChatSessions, QUICK_ACTIONS_PENDING_TIMEOUT_MS } from "./queries";
import { getBulkArchiveCandidates } from "./filters";
import { isChatSessionUnread } from "./unread";
import { createLogger } from "../logger";
import type {
  ChatSession,
  ChatSessionsBatchResponse,
  ChatPinnedAgent,
  ChatWakeup,
  ChatWakeupTiming,
  ChatDraftRestoresResponse,
  ChatQuickActionsPendingState,
} from "../types";

const logger = createLogger("chat.mut");

/**
 * Consume a deferred-cancellation draft restore (#5219) after the composer has
 * applied it. The endpoint is idempotent, so consuming twice — or consuming a
 * row a previous attempt already deleted — is safe, which is what lets this
 * retry at all (mutations are `retry: false` app-wide).
 *
 * A lost consume must never re-restore a prompt the user has since sent, so the
 * "applied" decision is not carried by this request: the caller records it in
 * the persisted ledger (`markDraftRestoreApplied`) before firing, and reconciles
 * any row that outlives its ledger entry by consuming it again. This mutation
 * only has to make that reconciliation converge quickly.
 */
export function useConsumeChatDraftRestore() {
  const qc = useQueryClient();

  return useMutation({
    mutationFn: ({ sessionId, restoreId }: { sessionId: string; restoreId: string }) =>
      api.consumeChatDraftRestore(sessionId, restoreId),
    // Not past a rate limit: retrying would only spend more of it.
    retry: (failureCount, error) => failureCount < 3 && (error as { status?: unknown }).status !== 429,
    retryDelay: (attempt) => Math.min(1000 * 2 ** attempt, 8000),
    onMutate: async ({ sessionId, restoreId }) => {
      const key = chatKeys.draftRestores(sessionId);
      qc.setQueryData<ChatDraftRestoresResponse>(key, (old) =>
        old
          ? { ...old, restores: old.restores.filter((r) => r.id !== restoreId) }
          : old,
      );
      await qc.cancelQueries({ queryKey: key });
    },
    onSuccess: (_data, { sessionId, restoreId }) => {
      // Re-prune before caller onSuccess forgets appliedRestoreIds so a racing
      // GET /draft-restores that landed mid-consume can never re-offer the row.
      qc.setQueryData<ChatDraftRestoresResponse>(
        chatKeys.draftRestores(sessionId),
        (old) =>
          old
            ? { ...old, restores: old.restores.filter((r) => r.id !== restoreId) }
            : old,
      );
    },
    onError: (err, { sessionId, restoreId }) => {
      // Exhausted the retries. The draft is safe (it is in the composer) and the
      // ledger keeps the row from being re-offered; the next mount reconciles it.
      logger.warn("consumeChatDraftRestore.error", { sessionId, restoreId, err });
    },
  });
}

/**
 * Cancel a wakeup an agent created in this conversation. Optimistically drops
 * it from the active set; chat:wakeup_changed then brings back the ended row.
 */
export function useCancelChatWakeup() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: ({ sessionId, wakeupId }: { sessionId: string; wakeupId: string }) =>
      api.cancelChatWakeup(sessionId, wakeupId),
    onMutate: async ({ sessionId, wakeupId }) => {
      // The conversation's own list and the list across conversations both
      // show the wakeup.
      const keys = [chatKeys.wakeups(sessionId), chatKeys.myWakeups(wsId)];
      await Promise.all(keys.map((queryKey) => qc.cancelQueries({ queryKey })));
      const prev = keys.map((key) => [key, qc.getQueryData<ChatWakeup[]>(key)] as const);
      const ended_at = new Date().toISOString();
      for (const key of keys) {
        qc.setQueryData<ChatWakeup[]>(key, (old) =>
          old?.map((w) =>
            w.id === wakeupId ? { ...w, status: "cancelled", end_reason: "cancelled_by_user", ended_at } : w,
          ),
        );
      }
      return { prev };
    },
    onError: (err, { sessionId }, ctx) => {
      logger.warn("cancelChatWakeup.error", { sessionId, err });
      for (const [key, rows] of ctx?.prev ?? []) {
        if (rows) qc.setQueryData(key, rows);
      }
    },
    onSettled: (_data, _err, { sessionId }) => {
      qc.invalidateQueries({ queryKey: chatKeys.wakeups(sessionId) });
      qc.invalidateQueries({ queryKey: chatKeys.myWakeups(wsId) });
    },
  });
}

/** Undo `useCancelChatWakeup`. The server decides whether it still can. */
export function useRestoreChatWakeup() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: ({ sessionId, wakeupId }: { sessionId: string; wakeupId: string }) =>
      api.restoreChatWakeup(sessionId, wakeupId),
    onError: (err, { sessionId }) => {
      logger.warn("restoreChatWakeup.error", { sessionId, err });
    },
    onSettled: (_data, _err, { sessionId }) => {
      qc.invalidateQueries({ queryKey: chatKeys.wakeups(sessionId) });
      qc.invalidateQueries({ queryKey: chatKeys.myWakeups(wsId) });
    },
  });
}

/**
 * Change when an active wakeup runs. Not optimistic: the server applies the
 * limits, and chat:wakeup_changed plus the refetch bring the new timing.
 */
export function useRescheduleChatWakeup() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: ({ sessionId, wakeupId, timing }: { sessionId: string; wakeupId: string; timing: ChatWakeupTiming }) =>
      api.rescheduleChatWakeup(sessionId, wakeupId, timing),
    onError: (err, { sessionId }) => {
      logger.warn("rescheduleChatWakeup.error", { sessionId, err });
    },
    onSettled: (_data, _err, { sessionId }) => {
      qc.invalidateQueries({ queryKey: chatKeys.wakeups(sessionId) });
      qc.invalidateQueries({ queryKey: chatKeys.myWakeups(wsId) });
    },
  });
}

/**
 * Re-run a wakeup whose report turn failed. The new turn arrives through
 * chat:wakeup_changed like any other wakeup turn.
 */
export function useRetryChatWakeup() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: ({ sessionId, wakeupId }: { sessionId: string; wakeupId: string }) =>
      api.retryChatWakeup(sessionId, wakeupId),
    onError: (err, { sessionId }) => {
      logger.warn("retryChatWakeup.error", { sessionId, err });
    },
    onSettled: (_data, _err, { sessionId }) => {
      qc.invalidateQueries({ queryKey: chatKeys.wakeups(sessionId) });
      qc.invalidateQueries({ queryKey: chatKeys.myWakeups(wsId) });
    },
  });
}

/**
 * Trigger an active wakeup immediately ("Wake now") at the user's request.
 */
export function useFireChatWakeup() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: ({ sessionId, wakeupId }: { sessionId: string; wakeupId: string }) =>
      api.fireChatWakeup(sessionId, wakeupId),
    onError: (err, { sessionId }) => {
      logger.warn("fireChatWakeup.error", { sessionId, err });
    },
    onSettled: (_data, _err, { sessionId }) => {
      qc.invalidateQueries({ queryKey: chatKeys.wakeups(sessionId) });
      qc.invalidateQueries({ queryKey: chatKeys.myWakeups(wsId) });
      qc.invalidateQueries({ queryKey: chatKeys.pendingTask(sessionId) });
    },
  });
}

/** Pin an agent to the quick-agent bar (optimistic append). */
export function usePinChatAgent() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (agentId: string) => api.pinChatAgent(agentId),
    onMutate: async (agentId) => {
      await qc.cancelQueries({ queryKey: chatKeys.pinnedAgents(wsId) });
      const prev = qc.getQueryData<ChatPinnedAgent[]>(chatKeys.pinnedAgents(wsId));
      qc.setQueryData<ChatPinnedAgent[]>(chatKeys.pinnedAgents(wsId), (old) => {
        if (old?.some((p) => p.agent_id === agentId)) return old;
        const maxPos = old?.reduce((m, p) => Math.max(m, p.position), 0) ?? 0;
        return [...(old ?? []), { agent_id: agentId, position: maxPos + 1 }];
      });
      return { prev };
    },
    onError: (err, agentId, ctx) => {
      logger.error("pinChatAgent.error.rollback", { agentId, err });
      if (ctx?.prev) qc.setQueryData(chatKeys.pinnedAgents(wsId), ctx.prev);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.pinnedAgents(wsId) });
    },
  });
}

/** Unpin an agent from the quick-agent bar (optimistic removal). */
export function useUnpinChatAgent() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (agentId: string) => api.unpinChatAgent(agentId),
    onMutate: async (agentId) => {
      await qc.cancelQueries({ queryKey: chatKeys.pinnedAgents(wsId) });
      const prev = qc.getQueryData<ChatPinnedAgent[]>(chatKeys.pinnedAgents(wsId));
      qc.setQueryData<ChatPinnedAgent[]>(chatKeys.pinnedAgents(wsId), (old) =>
        old?.filter((p) => p.agent_id !== agentId),
      );
      return { prev };
    },
    onError: (err, agentId, ctx) => {
      logger.error("unpinChatAgent.error.rollback", { agentId, err });
      if (ctx?.prev) qc.setQueryData(chatKeys.pinnedAgents(wsId), ctx.prev);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.pinnedAgents(wsId) });
    },
  });
}

export function useCreateChatSession() {
  const qc = useQueryClient();

  return useMutation({
    // The workspace comes in with each call, not from this hook's render: a
    // pending mutation picks up the options of later renders, so a controller
    // that survives a workspace switch (Desktop's floating chat) would
    // otherwise create — or refresh the list of — the newly active workspace.
    mutationFn: ({
      workspaceId,
      ...data
    }: {
      workspaceId: string;
      agent_id: string;
      title?: string;
      project_id?: string | null;
    }) => {
      logger.info("createChatSession.start", {
        agent_id: data.agent_id,
        project_id: data.project_id,
        titleLength: data.title?.length ?? 0,
      });
      return api.createChatSession(data, { workspaceId });
    },
    onSuccess: (session) => {
      logger.info("createChatSession.success", { sessionId: session.id, agentId: session.agent_id });
    },
    onError: (err) => {
      logger.error("createChatSession.error", err);
    },
    onSettled: (_session, _err, { workspaceId }) => {
      qc.invalidateQueries({ queryKey: chatKeys.sessions(workspaceId) });
    },
  });
}

/**
 * Clears the session's unread state server-side. Optimistically flips
 * has_unread to false in the cached list so the FAB badge drops
 * immediately. The server broadcasts chat:session_read so other devices
 * also sync.
 */
export function useMarkChatSessionRead() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (sessionId: string) => {
      logger.info("markChatSessionRead.start", { sessionId });
      return api.markChatSessionRead(sessionId);
    },
    onMutate: async (sessionId) => {
      await qc.cancelQueries({ queryKey: chatKeys.sessions(wsId) });

      const prevSessions = qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId));

      const clear = (old?: ChatSession[]) =>
        old?.map((s) => (s.id === sessionId ? { ...s, has_unread: false, unread_count: 0 } : s));
      qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), clear);

      return { prevSessions };
    },
    onError: (err, sessionId, ctx) => {
      logger.error("markChatSessionRead.error.rollback", { sessionId, err });
      if (ctx?.prevSessions) qc.setQueryData(chatKeys.sessions(wsId), ctx.prevSessions);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });
}

class MarkChatSessionsReadError extends Error {
  constructor(readonly failedIds: string[], total: number) {
    super(`failed to mark ${failedIds.length} of ${total} chats read`);
  }
}

/**
 * Clears unread on all active unread sessions in the workspace via the atomic
 * `POST /api/chat/sessions/mark-all-read` endpoint. Falls back to per-session
 * `markChatSessionRead` calls on 404/405 during a rolling deploy where an older
 * API server does not expose the batch route yet.
 */
export function useMarkAllChatSessionsRead() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: async (sessionIds?: string[]): Promise<ChatSessionsBatchResponse> => {
      const requested = sessionIds ?? [];
      logger.info("markAllChatSessionsRead.start", { count: requested.length });
      try {
        return await api.markAllChatSessionsRead();
      } catch (err) {
        if (
          requested.length > 0 &&
          err instanceof ApiError &&
          (err.status === 404 || err.status === 405)
        ) {
          const results = await Promise.allSettled(
            requested.map((id) => api.markChatSessionRead(id)),
          );
          const failedIds = requested.filter(
            (_, i) => results[i]!.status === "rejected",
          );
          if (failedIds.length > 0) {
            throw new MarkChatSessionsReadError(failedIds, requested.length);
          }
          return { count: requested.length, ids: requested };
        }
        throw err;
      }
    },
    onMutate: async (sessionIds) => {
      await qc.cancelQueries({ queryKey: chatKeys.sessions(wsId) });
      const ids = sessionIds ? new Set(sessionIds) : null;
      const prevUnread = new Map<string, Pick<ChatSession, "has_unread" | "unread_count">>();
      qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), (old) =>
        old?.map((s) => {
          if (s.status === "archived") return s;
          if (ids ? !ids.has(s.id) : !isChatSessionUnread(s)) return s;
          prevUnread.set(s.id, { has_unread: s.has_unread, unread_count: s.unread_count });
          return { ...s, has_unread: false, unread_count: 0 };
        }),
      );
      return { prevUnread };
    },
    onError: (err, sessionIds, ctx) => {
      logger.error("markAllChatSessionsRead.error.rollback", { err });
      if (!ctx) return;
      const failed =
        err instanceof MarkChatSessionsReadError
          ? new Set(err.failedIds)
          : sessionIds
            ? new Set(sessionIds)
            : new Set(ctx.prevUnread.keys());
      qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), (old) =>
        old?.map((s) => {
          const prev = failed.has(s.id) ? ctx.prevUnread.get(s.id) : undefined;
          return prev ? { ...s, ...prev } : s;
        }),
      );
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });
}

export interface ArchiveChatBatchVars {
  runningSessionIds?: ReadonlySet<string>;
}

function archiveChatSessionInCache(s: ChatSession, updatedAt?: string): ChatSession {
  const archivedUnread =
    s.status === "archived"
      ? (s.archived_unread_count ?? 0)
      : (s.unread_count ?? (s.has_unread ? 1 : 0));
  return {
    ...s,
    status: "archived",
    ...(updatedAt ? { updated_at: updatedAt } : {}),
    unread_count: 0,
    has_unread: false,
    ...(archivedUnread > 0 ? { archived_unread_count: archivedUnread } : {}),
  };
}

function useBulkArchiveChatSessions(mode: "all" | "read") {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: async (_vars?: ArchiveChatBatchVars): Promise<ChatSessionsBatchResponse> => {
      logger.info(
        mode === "all" ? "archiveAllChatSessions.start" : "archiveAllReadChatSessions.start",
      );
      return mode === "all"
        ? api.archiveAllChatSessions()
        : api.archiveAllReadChatSessions();
    },
    onMutate: async (vars) => {
      await qc.cancelQueries({ queryKey: chatKeys.sessions(wsId) });
      const prevSessions = qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId));
      if (prevSessions) {
        const { eligibleAll, eligibleRead } = getBulkArchiveCandidates(
          prevSessions,
          vars?.runningSessionIds ?? new Set<string>(),
        );
        const targetIds = new Set(
          (mode === "all" ? eligibleAll : eligibleRead).map((s) => s.id),
        );
        if (targetIds.size > 0) {
          qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), (old) =>
            old
              ? sortChatSessions(
                  old.map((s) =>
                    targetIds.has(s.id) ? archiveChatSessionInCache(s) : s,
                  ),
                )
              : old,
          );
        }
      }
      return { prevSessions };
    },
    onSuccess: (res, _vars, ctx) => {
      const committedIds = new Set(res.ids);
      if (ctx?.prevSessions) {
        const prevById = new Map(ctx.prevSessions.map((s) => [s.id, s]));
        qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), (old) =>
          old
            ? sortChatSessions(
                old.map((s) => {
                  if (committedIds.has(s.id)) {
                    return archiveChatSessionInCache(prevById.get(s.id) ?? s);
                  }
                  const prev = prevById.get(s.id);
                  return prev && prev.status === "active" && s.status === "archived"
                    ? prev
                    : s;
                }),
              )
            : old,
        );
      }
    },
    onError: (err, _vars, ctx) => {
      logger.error("bulkArchiveChatSessions.error.rollback", { mode, err });
      if (ctx?.prevSessions) {
        qc.setQueryData(chatKeys.sessions(wsId), ctx.prevSessions);
      }
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
      qc.invalidateQueries({ queryKey: chatKeys.myWakeups(wsId) });
    },
  });
}

export function useArchiveAllChatSessions() {
  return useBulkArchiveChatSessions("all");
}

export function useArchiveAllReadChatSessions() {
  return useBulkArchiveChatSessions("read");
}

/**
 * Restores a specific batch of archived chat sessions back to `active` without
 * mutating server-side read cursors; the follow-up invalidation refreshes true
 * unread counts. Designed for Undo toasts so restoring works even after the
 * triggering menu unmounts.
 */
export async function undoArchiveChatBatch(
  qc: QueryClient,
  wsId: string,
  sessionIds: string[],
): Promise<ChatSessionsBatchResponse> {
  if (sessionIds.length === 0) return { count: 0, ids: [] };
  await qc.cancelQueries({ queryKey: chatKeys.sessions(wsId) });
  const idSet = new Set(sessionIds);
  const prevSessions = qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId));
  qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), (old) =>
    old
      ? sortChatSessions(
          old.map((s) =>
            idSet.has(s.id)
              ? { ...s, status: "active", archived_unread_count: 0 }
              : s,
          ),
        )
      : old,
  );
  try {
    return await api.batchUnarchiveChatSessions(sessionIds);
  } catch (err) {
    if (prevSessions) {
      qc.setQueryData(chatKeys.sessions(wsId), prevSessions);
    }
    throw err;
  } finally {
    qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
  }
}

export function useBatchUnarchiveChatSessions() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (sessionIds: string[]) =>
      undoArchiveChatBatch(qc, wsId, sessionIds),
  });
}

/**
 * Renames a chat session. Optimistically swaps the title in the cached
 * list so the dropdown reflects the new label immediately; rolls back on
 * error. The matching `chat:session_updated` WS event keeps other
 * tabs/devices in sync — see use-realtime-sync.ts.
 */
export function useUpdateChatSession() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (data: { sessionId: string; title: string }) => {
      logger.info("updateChatSession.start", {
        sessionId: data.sessionId,
        titleLength: data.title.length,
      });
      return api.updateChatSession(data.sessionId, { title: data.title });
    },
    onMutate: async ({ sessionId, title }) => {
      await qc.cancelQueries({ queryKey: chatKeys.sessions(wsId) });

      const prevSessions = qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId));

      const patch = (old?: ChatSession[]) =>
        old?.map((s) => (s.id === sessionId ? { ...s, title } : s));
      qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), patch);

      return { prevSessions };
    },
    onError: (err, vars, ctx) => {
      logger.error("updateChatSession.error.rollback", { sessionId: vars.sessionId, err });
      if (ctx?.prevSessions) qc.setQueryData(chatKeys.sessions(wsId), ctx.prevSessions);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });
}

/**
 * Changes the project context of an existing chat without replacing the
 * session. The optimistic patch keeps the context chip in place while the
 * server validates the soft project reference; failures restore the old row.
 */
export function useSetChatSessionProject() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (data: { sessionId: string; projectId: string | null }) => {
      logger.info("setChatSessionProject.start", data);
      return api.updateChatSession(data.sessionId, { project_id: data.projectId });
    },
    onMutate: async ({ sessionId, projectId }) => {
      await qc.cancelQueries({ queryKey: chatKeys.sessions(wsId) });

      const prevSessions = qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId));
      const patch = (old?: ChatSession[]) =>
        old?.map((session) =>
          session.id === sessionId ? { ...session, project_id: projectId } : session,
        );
      qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), patch);

      return { prevSessions };
    },
    onError: (err, vars, ctx) => {
      logger.error("setChatSessionProject.error.rollback", {
        sessionId: vars.sessionId,
        err,
      });
      if (ctx?.prevSessions) qc.setQueryData(chatKeys.sessions(wsId), ctx.prevSessions);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });
}

/**
 * Pins or unpins a chat. Optimistically flips `pinned` and re-sorts the cached
 * list (pinned first, then by activity) so the row jumps to / from the top
 * instantly; rolls back on error. The matching `chat:session_updated` WS event
 * carries the new pin state to other tabs/devices — see use-realtime-sync.ts.
 */
export function useSetChatSessionPinned() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (data: { sessionId: string; pinned: boolean }) => {
      logger.info("setChatSessionPinned.start", data);
      return api.setChatSessionPinned(data.sessionId, data.pinned);
    },
    onMutate: async ({ sessionId, pinned }) => {
      await qc.cancelQueries({ queryKey: chatKeys.sessions(wsId) });

      const prevSessions = qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId));

      const patch = (old?: ChatSession[]) =>
        old &&
        sortChatSessions(old.map((s) => (s.id === sessionId ? { ...s, pinned } : s)));
      qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), patch);

      return { prevSessions };
    },
    onError: (err, vars, ctx) => {
      logger.error("setChatSessionPinned.error.rollback", { sessionId: vars.sessionId, err });
      if (ctx?.prevSessions) qc.setQueryData(chatKeys.sessions(wsId), ctx.prevSessions);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });
}

/**
 * Archives or unarchives a chat session. Optimistically flips `status` in the
 * cached list so the row moves between the active list and the "Archived" view
 * instantly (both filter on status locally); rolls back on error. Bumps
 * `updated_at` so the row re-sorts by activity in whichever view it lands.
 * The matching `chat:session_updated` WS event carries the new status to other
 * tabs/devices — see use-realtime-sync.ts.
 *
 * Archiving also zeroes the row's unread locally so every badge (FAB, sidebar
 * Chat tab, chat-window header) drops it in the same frame the row moves to the
 * Archived view. The backend already forces unread to 0 for archived rows (see
 * ListAllChatSessionsByCreator / MUL-4360); this is the optimistic half so there
 * is no window where the header/sidebar still count a just-archived session
 * before the refetch lands. Unarchive does NOT restore a count here — the true
 * unread state comes back from the server refetch (last_read_at is untouched).
 */
export function useSetChatSessionArchived() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (data: { sessionId: string; archived: boolean }) => {
      logger.info("setChatSessionArchived.start", data);
      return api.setChatSessionArchived(data.sessionId, data.archived);
    },
    onMutate: async ({ sessionId, archived }) => {
      await qc.cancelQueries({ queryKey: chatKeys.sessions(wsId) });

      const prevSessions = qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId));

      const nowIso = new Date().toISOString();
      const patch = (old?: ChatSession[]) =>
        old &&
        sortChatSessions(
          old.map((s) => {
            if (s.id !== sessionId) return s;
            if (archived) {
              return archiveChatSessionInCache(s, nowIso);
            }
            return {
              ...s,
              status: "active",
              updated_at: nowIso,
              archived_unread_count: 0,
            };
          }),
        );
      qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), patch);

      return { prevSessions };
    },
    onError: (err, vars, ctx) => {
      logger.error("setChatSessionArchived.error.rollback", { sessionId: vars.sessionId, err });
      if (ctx?.prevSessions) qc.setQueryData(chatKeys.sessions(wsId), ctx.prevSessions);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });
}

/**
 * Hard-deletes a chat session. Optimistically removes the row from the
 * sessions list so the dropdown updates instantly; rolls back on error.
 * The matching `chat:session_deleted` WS event keeps other tabs/devices
 * in sync — see use-realtime-sync.ts.
 */
export function useDeleteChatSession() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (sessionId: string) => {
      logger.info("deleteChatSession.start", { sessionId });
      return api.deleteChatSession(sessionId);
    },
    onMutate: async (sessionId) => {
      await qc.cancelQueries({ queryKey: chatKeys.sessions(wsId) });

      const prevSessions = qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId));

      const drop = (old?: ChatSession[]) => old?.filter((s) => s.id !== sessionId);
      qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), drop);

      logger.debug("deleteChatSession.optimistic", { sessionId });
      return { prevSessions };
    },
    onError: (err, sessionId, ctx) => {
      logger.error("deleteChatSession.error.rollback", { sessionId, err });
      if (ctx?.prevSessions) qc.setQueryData(chatKeys.sessions(wsId), ctx.prevSessions);
    },
    onSettled: (_data, _err, sessionId) => {
      logger.debug("deleteChatSession.settled", { sessionId });
      qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });
}

/**
 * Refresh the quick-action suggestions for a session's latest assistant turn
 * (MUL-5149). Optimistically raises the pending marker for that turn — its pills
 * go inert and the refresh icon spins — and rolls it back on failure. The
 * refreshed pills arrive over the chat:quick_actions realtime event, which
 * clears the marker (applyChatQuickActionsToCache). Never retried: a refresh is
 * an explicit, quota-spending user action.
 */
export function useRegenerateChatQuickActions() {
  const qc = useQueryClient();

  return useMutation({
    mutationFn: ({ sessionId, messageId }: { sessionId: string; messageId: string }) =>
      api.regenerateChatQuickActions(sessionId, messageId),
    onMutate: ({ sessionId, messageId }) => {
      const previous = qc.getQueryData<ChatQuickActionsPendingState | null>(
        chatKeys.quickActionsPending(sessionId),
      );
      // The server confirms messageId IS the latest turn (else 409 → onError
      // rollback), so the marker's message_id is guaranteed to match the
      // chat:quick_actions that resolves it — no ack reconciliation needed.
      // task_id is unknown here and unused for resolution (applyChatQuickActionsToCache
      // matches on message_id).
      qc.setQueryData<ChatQuickActionsPendingState | null>(
        chatKeys.quickActionsPending(sessionId),
        {
          message_id: messageId,
          task_id: "",
          expires_at: Date.now() + QUICK_ACTIONS_PENDING_TIMEOUT_MS,
        },
      );
      return { previous, sessionId };
    },
    onError: (error, _vars, ctx) => {
      logger.error("regenerateChatQuickActions.error", { error });
      if (ctx) {
        qc.setQueryData<ChatQuickActionsPendingState | null>(
          chatKeys.quickActionsPending(ctx.sessionId),
          ctx.previous ?? null,
        );
      }
    },
  });
}

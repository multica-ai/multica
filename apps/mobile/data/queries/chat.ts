/**
 * Chat query keys + queryOptions factories.
 *
 * Keys:
 *   - sessions(wsId)        → ChatSession[] for the workspace dropdown / sheet
 *   - messages(sessionId)   → ChatMessage[] for the active session
 *   - pendingTask(sessionId)→ ChatPendingTask, populated when an agent task is
 *                             in flight; refreshed on terminal task events
 *
 * Same shape as web's `chatKeys` in packages/core/chat/queries.ts (mobile-owned copy).
 *
 * Base caches use `staleTime: Infinity` and WS updates. The run detail
 * overrides freshness to backfill whenever its selected task becomes active.
 * Reconnect invalidates are scoped to each owning realtime hook.
 */
import { queryOptions, type QueryClient } from "@tanstack/react-query";
import type { ChatPendingTask, TaskMessagePayload } from "@multica/core/types";
import { api } from "@/data/api";

export const chatKeys = {
  all: (wsId: string | null) => ["chat", wsId] as const,
  sessions: (wsId: string | null) =>
    [...chatKeys.all(wsId), "sessions"] as const,
  messages: (sessionId: string) => ["chat", "messages", sessionId] as const,
  pendingTask: (sessionId: string) =>
    ["chat", "pending-task", sessionId] as const,
  /** Per-task live execution timeline (thinking / tool_use / tool_result /
   *  text / error rows). Cache is workspace-agnostic — keyed only on
   *  `taskId` — matching web's `chatKeys.taskMessages` shape so future
   *  cross-feature consumers (issue agent cards) can share the cache.
   *  `task:message` WS events append rows in place; once the task
   *  completes the cache stays warm so the persisted assistant message
   *  can render the same trace without refetching. */
  taskMessages: (taskId: string) =>
    [...chatKeys.taskMessagesAll(), taskId] as const,
  taskMessagesAll: () => ["task-messages"] as const,
};

// UUID gate mirrors `packages/core/chat/queries.ts`: optimistic task ids
// (`optimistic-…`) are not real backend rows, so the query must be
// disabled until we have a server-issued UUID. Returning the cache for
// an optimistic id would 404 the API.
const UUID_PATTERN =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export function isTaskMessageTaskId(
  taskId: string | null | undefined,
): taskId is string {
  return typeof taskId === "string" && UUID_PATTERN.test(taskId);
}

export const chatSessionsOptions = (wsId: string | null) =>
  queryOptions({
    queryKey: chatKeys.sessions(wsId),
    queryFn: ({ signal }) => api.listChatSessions({ signal }),
    enabled: !!wsId,
    staleTime: Infinity,
  });

export const chatMessagesOptions = (sessionId: string | null) =>
  queryOptions({
    queryKey: chatKeys.messages(sessionId ?? ""),
    queryFn: ({ signal }) => api.listChatMessages(sessionId!, { signal }),
    enabled: !!sessionId,
    staleTime: Infinity,
  });

const PENDING_TASK_POLL_MS = 10_000;

export const pendingChatTaskOptions = (sessionId: string | null) =>
  queryOptions({
    queryKey: chatKeys.pendingTask(sessionId ?? ""),
    queryFn: async ({ client, queryKey, signal }) => {
      const previous = client.getQueryData<ChatPendingTask>(queryKey)?.task_id;
      const next = await api.getPendingChatTask(sessionId!, { signal });
      if (isTaskMessageTaskId(previous) && previous !== next.task_id) {
        void client.invalidateQueries({
          queryKey: chatKeys.messages(sessionId!),
        });
      }
      return next;
    },
    enabled: !!sessionId,
    staleTime: Infinity,
    refetchInterval: (query) =>
      isTaskMessageTaskId(query.state.data?.task_id)
        ? PENDING_TASK_POLL_MS
        : false,
  });

export const taskMessagesOptions = (taskId: string | null | undefined) =>
  queryOptions({
    queryKey: chatKeys.taskMessages(taskId ?? ""),
    queryFn: ({ signal }) => api.listTaskMessages(taskId!, { signal }),
    enabled: isTaskMessageTaskId(taskId),
    // `appendTaskMessage` leaves 0 while steps may be missing, so the next open
    // fetches the run.
    staleTime: ({ state }) => (state.dataUpdatedAt ? Infinity : 0),
    // A backfill can snapshot before a live frame is persisted. Keep both
    // sets of seqs so its later response cannot erase the realtime tail.
    structuralSharing: (previous, incoming) => {
      const existing = previous as TaskMessagePayload[] | undefined;
      const bySeq = new Map(
        (existing ?? []).map((m) => [m.seq, m]),
      );
      let changed = !existing;
      for (const message of incoming as TaskMessagePayload[]) {
        if (bySeq.get(message.seq) !== message) changed = true;
        bySeq.set(message.seq, message);
      }
      if (!changed) return existing!;
      return [...bySeq.values()].sort((a, b) => a.seq - b.seq);
    },
  });

/**
 * Whether this client has opened the run's timeline and still caches it.
 *
 * A `task:message` frame for any other run is dropped: the server stores a
 * step before sending it, so the first open fetches it. This checks for the
 * entry, not for data or observers, so frames that land during the first fetch
 * or while another session is on screen are kept.
 *
 * Mirrors `isTaskMessageTimelineHeld` in `packages/core/chat/queries.ts`.
 */
export function isTaskMessageTimelineHeld(qc: QueryClient, taskId: string): boolean {
  return qc.getQueryCache().find({ queryKey: chatKeys.taskMessages(taskId) }) !== undefined;
}

export const runTranscriptMessagesOptions = (taskId: string | null | undefined) =>
  queryOptions({
    ...taskMessagesOptions(taskId),
    // A cached cancelled run may predate the final flush. Also backfill when
    // the initial issue/task lookup resolves after this observer mounted.
    staleTime: 0,
  });

/**
 * Force a server resync of a chat session's messages and pending task despite
 * `staleTime: Infinity`. Used when re-entering a Project Chat screen or
 * switching back from Details after WS subscriptions may have been inactive.
 */
export function syncChatSessionQueries(
  qc: QueryClient,
  sessionId: string | null | undefined,
): Promise<void> {
  if (!sessionId) return Promise.resolve();
  const pending = qc.getQueryData<ChatPendingTask>(
    chatKeys.pendingTask(sessionId),
  )?.task_id;
  if (pending?.startsWith("optimistic-")) return Promise.resolve();
  return Promise.all([
    qc.invalidateQueries({ queryKey: chatKeys.messages(sessionId) }),
    qc.invalidateQueries({ queryKey: chatKeys.pendingTask(sessionId) }),
  ]).then(() => undefined);
}

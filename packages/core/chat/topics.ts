import {
  queryOptions,
  useMutation,
  useQueryClient,
  type QueryClient,
} from "@tanstack/react-query";
import { api } from "../api";
import { ApiError } from "../api/errors";
import { ChatTopicNoteSchema, emptyChatTopicNote } from "../api/schemas";
import { createLogger } from "../logger";
import type {
  ChatMessage,
  ChatTopic,
  ChatTopicNote,
  ChatTopicNoteBody,
} from "../types";
import type {
  ChatMessageTopicChangedPayload,
  ChatTopicChangedPayload,
  ChatTopicNoteChangedPayload,
} from "../types/events";
import { chatKeys } from "./queries";
import {
  restoreChatMessageCaches,
  retagChatTopicInCaches,
  setChatMessageTopicInCaches,
  snapshotChatMessageCaches,
} from "./message-cache";

const logger = createLogger("chat.topics");

/** The filter and send target for messages without a topic. */
export const GENERAL_TOPIC = "general";

// Topic ids are global, like chat session ids, so these keys need no
// workspace segment (the same convention as `chatKeys.messages`).
export const chatTopicKeys = {
  listsAll: () => ["chat", "topics"] as const,
  list: (sessionId: string) => [...chatTopicKeys.listsAll(), sessionId] as const,
  notesAll: () => ["chat", "topic-note"] as const,
  note: (topicId: string) => [...chatTopicKeys.notesAll(), topicId] as const,
  lookupsAll: () => ["chat", "topic-lookup"] as const,
  lookup: (topicId: string) => [...chatTopicKeys.lookupsAll(), topicId] as const,
  /** Mutation key of topic creation, so a rail can show pending titles. */
  create: () => ["chat", "topic-create"] as const,
  /** Mutation key of a merge, so a rail can mark the source row busy. */
  merge: () => ["chat", "topic-merge"] as const,
  /**
   * Client-only record of merges seen in this chat (source id to target id),
   * so a view still pointing at a merged topic can follow it.
   */
  merges: (sessionId: string) => ["chat", "topic-merges", sessionId] as const,
};

/** Source topic id to the topic it was merged into. */
export type ChatTopicMerges = Readonly<Record<string, string>>;

const NO_MERGES: ChatTopicMerges = {};

/** Merges seen in this chat; never fetched, filled by merges and events. */
export function chatTopicMergesOptions(sessionId: string) {
  return queryOptions({
    queryKey: chatTopicKeys.merges(sessionId),
    queryFn: () => NO_MERGES,
    initialData: NO_MERGES,
    staleTime: Infinity,
    gcTime: Infinity,
  });
}

function activityTime(topic: ChatTopic): number {
  const time = Date.parse(topic.last_activity_at);
  return Number.isNaN(time) ? 0 : time;
}

/**
 * The rail's order, the same as the server's: open topics with open
 * questions first, then by latest activity. Merged topics never show.
 */
export function sortChatTopics(topics: readonly ChatTopic[]): ChatTopic[] {
  const rank = (t: ChatTopic) => (t.status === "open" && t.open_question_count > 0 ? 0 : 1);
  return topics
    .filter((t) => t.status !== "merged")
    .map((topic) => ({ topic, rank: rank(topic), activity: activityTime(topic) }))
    .sort((a, b) => a.rank - b.rank || b.activity - a.activity)
    .map(({ topic }) => topic);
}

/** Topics of a chat: open and closed, never merged ones. */
export function chatTopicsOptions(sessionId: string, enabled = true) {
  return queryOptions({
    queryKey: chatTopicKeys.list(sessionId),
    queryFn: () => api.listChatTopics(sessionId),
    enabled: enabled && !!sessionId,
    staleTime: Infinity,
  });
}

/** A topic's note; an empty note is revision 0, never an error. */
export function chatTopicNoteOptions(sessionId: string, topicId: string | null) {
  return queryOptions({
    queryKey: chatTopicKeys.note(topicId ?? ""),
    queryFn: () => api.getChatTopicNote(sessionId, topicId ?? ""),
    enabled: !!sessionId && !!topicId,
    staleTime: Infinity,
  });
}

/**
 * A topic looked up from outside its chat, for mention chips. Null when the
 * viewer can't see the chat (the server answers 404), which the chip shows
 * as a plain label.
 */
export function chatTopicLookupOptions(topicId: string, enabled = true) {
  return queryOptions({
    queryKey: chatTopicKeys.lookup(topicId),
    queryFn: async () => {
      try {
        return await api.getChatTopic(topicId);
      } catch (err) {
        if (err instanceof ApiError && (err.status === 404 || err.status === 403)) return null;
        throw err;
      }
    },
    enabled: enabled && !!topicId,
    staleTime: 5 * 60_000,
    retry: false,
  });
}

function upsertTopic(list: ChatTopic[] | undefined, topic: ChatTopic): ChatTopic[] | undefined {
  if (!list) return list;
  const rest = list.filter((t) => t.id !== topic.id);
  return sortChatTopics([...rest, topic]);
}

/**
 * Create a topic. Not optimistic: the server allocates its number, so the
 * row lands from the response (the rail shows the pending title meanwhile).
 */
export function useCreateChatTopic() {
  const qc = useQueryClient();
  return useMutation({
    mutationKey: chatTopicKeys.create(),
    mutationFn: ({ sessionId, title }: { sessionId: string; title: string }) =>
      api.createChatTopic(sessionId, title),
    onSuccess: (topic, { sessionId }) => {
      qc.setQueryData<ChatTopic[]>(chatTopicKeys.list(sessionId), (old) =>
        upsertTopic(old ?? [], topic),
      );
    },
    onError: (err, { sessionId }) => {
      logger.warn("createChatTopic.error", { sessionId, err });
    },
    onSettled: (_topic, _err, { sessionId }) => {
      void qc.invalidateQueries({ queryKey: chatTopicKeys.list(sessionId) });
    },
  });
}

/** Rename, close or reopen a topic, patched into the rail at once. */
export function useUpdateChatTopic() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({
      sessionId,
      topicId,
      ...data
    }: {
      sessionId: string;
      topicId: string;
      title?: string;
      status?: "open" | "closed";
    }) => api.updateChatTopic(sessionId, topicId, data),
    onMutate: async ({ sessionId, topicId, title, status }) => {
      const key = chatTopicKeys.list(sessionId);
      await qc.cancelQueries({ queryKey: key });
      const prev = qc.getQueryData<ChatTopic[]>(key);
      qc.setQueryData<ChatTopic[]>(key, (old) =>
        old &&
        sortChatTopics(
          old.map((t) =>
            t.id === topicId
              ? { ...t, ...(title !== undefined ? { title } : {}), ...(status ? { status } : {}) }
              : t,
          ),
        ),
      );
      return { prev };
    },
    onError: (err, { sessionId, topicId }, ctx) => {
      logger.warn("updateChatTopic.error", { sessionId, topicId, err });
      if (ctx?.prev) qc.setQueryData(chatTopicKeys.list(sessionId), ctx.prev);
    },
    onSuccess: (topic, { sessionId }) => {
      qc.setQueryData<ChatTopic[]>(chatTopicKeys.list(sessionId), (old) => upsertTopic(old, topic));
    },
    onSettled: (_topic, _err, { sessionId, topicId }) => {
      void qc.invalidateQueries({ queryKey: chatTopicKeys.list(sessionId) });
      void qc.invalidateQueries({ queryKey: chatTopicKeys.lookup(topicId) });
    },
  });
}

/**
 * A topic was merged into another: drop it from the list, record where it
 * went, and move its cached messages to the target.
 */
function applyChatTopicMerge(
  qc: QueryClient,
  sessionId: string,
  sourceId: string,
  target: ChatTopic | string,
) {
  const targetId = typeof target === "string" ? target : target.id;
  qc.setQueryData<ChatTopic[]>(chatTopicKeys.list(sessionId), (old) => {
    const rest = old?.filter((t) => t.id !== sourceId);
    return typeof target === "string" ? rest : upsertTopic(rest, target);
  });
  qc.setQueryData<ChatTopicMerges>(chatTopicKeys.merges(sessionId), (old) =>
    old?.[sourceId] === targetId ? old : { ...old, [sourceId]: targetId },
  );
  retagChatTopicInCaches(qc, sessionId, sourceId, targetId);
  void qc.invalidateQueries({ queryKey: chatTopicKeys.list(sessionId) });
  void qc.invalidateQueries({ queryKey: chatTopicKeys.note(targetId) });
  void qc.invalidateQueries({ queryKey: chatTopicKeys.lookup(sourceId) });
  void qc.invalidateQueries({ queryKey: chatKeys.messagesPage(sessionId) });
}

/**
 * Merge a topic into another open topic. Not optimistic: the server moves
 * the messages, so the list changes when it answers (the rail marks the
 * source row busy meanwhile).
 */
export function useMergeChatTopic() {
  const qc = useQueryClient();
  return useMutation({
    mutationKey: chatTopicKeys.merge(),
    mutationFn: ({
      sessionId,
      topicId,
      intoTopicId,
    }: {
      sessionId: string;
      topicId: string;
      intoTopicId: string;
    }) => api.mergeChatTopic(sessionId, topicId, intoTopicId),
    onError: (err, { sessionId, topicId }) => {
      logger.warn("mergeChatTopic.error", { sessionId, topicId, err });
    },
    onSuccess: (target, { sessionId, topicId }) => {
      applyChatTopicMerge(qc, sessionId, topicId, target);
    },
  });
}

/**
 * File a message under another topic (null: the general stream). The chip
 * and filtered views change at once; a failure puts every cache back.
 */
export function useMoveChatMessageTopic() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({
      sessionId,
      messageId,
      topicId,
    }: {
      sessionId: string;
      messageId: string;
      topicId: string | null;
    }) => api.moveChatMessageTopic(sessionId, messageId, topicId),
    onMutate: async ({ sessionId, messageId, topicId }) => {
      await qc.cancelQueries({ queryKey: chatKeys.messagesPage(sessionId) });
      const snapshot = snapshotChatMessageCaches(qc, sessionId);
      setChatMessageTopicInCaches(qc, sessionId, messageId, topicId, topicId ? "move" : null);
      return { snapshot };
    },
    onError: (err, { sessionId, messageId }, ctx) => {
      logger.warn("moveChatMessageTopic.error", { sessionId, messageId, err });
      if (ctx) restoreChatMessageCaches(qc, ctx.snapshot);
    },
    onSuccess: (message, { sessionId, messageId }) => {
      if (!message) return;
      setChatMessageTopicInCaches(
        qc,
        sessionId,
        messageId,
        message.topic_id ?? null,
        message.topic_filed_by ?? null,
      );
    },
    onSettled: (_message, _err, { sessionId }) => {
      void qc.invalidateQueries({ queryKey: chatTopicKeys.list(sessionId) });
    },
  });
}

// ─── Note editing ─────────────────────────────────────────────────────────
//
// Note writes are compare-and-swap on the revision. The cached note carries
// the last revision the server confirmed together with the person's newest
// (optimistic) fields; edits only ever change the fields. Saves for one topic
// run one after another, each sending whatever the cache holds when it runs,
// so quick successive edits never conflict with each other.

export type ChatTopicNoteSaveResult = "saved" | "conflict" | "failed" | "superseded";

const noteSaveQueues = new Map<string, Promise<ChatTopicNoteSaveResult>>();
/** The last note the server confirmed, to roll back to after a failure. */
const confirmedNotes = new Map<string, ChatTopicNote>();

export function chatTopicNoteBody(note: ChatTopicNote): ChatTopicNoteBody {
  return {
    summary: note.summary,
    status: note.status,
    decisions: note.decisions,
    open_questions: note.open_questions,
    links: note.links,
  };
}

function sameBody(a: ChatTopicNoteBody, b: ChatTopicNoteBody): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

/** The current note out of a 409 body (the note itself, or wrapped). */
function conflictNote(err: unknown): ChatTopicNote | null {
  if (!(err instanceof ApiError) || err.status !== 409) return null;
  const body = err.body as Record<string, unknown> | undefined;
  for (const candidate of [body, body?.note, body?.current]) {
    const parsed = ChatTopicNoteSchema.safeParse(candidate);
    if (parsed.success) return parsed.data;
  }
  return null;
}

async function runNoteSave(
  qc: QueryClient,
  sessionId: string,
  topicId: string,
): Promise<ChatTopicNoteSaveResult> {
  const key = chatTopicKeys.note(topicId);
  const current = qc.getQueryData<ChatTopicNote>(key);
  if (!current) return "superseded";
  const confirmed = confirmedNotes.get(topicId);
  const body = chatTopicNoteBody(current);
  if (confirmed && confirmed.revision === current.revision && sameBody(chatTopicNoteBody(confirmed), body)) {
    return "superseded";
  }
  try {
    const saved = await api.putChatTopicNote(sessionId, topicId, current.revision, body);
    confirmedNotes.set(topicId, saved);
    qc.setQueryData<ChatTopicNote>(key, (latest) =>
      !latest || sameBody(chatTopicNoteBody(latest), body)
        ? saved
        : // Newer edits are waiting for the next save: keep them, on top of
          // the revision this save produced.
          { ...latest, revision: saved.revision },
    );
    void qc.invalidateQueries({ queryKey: chatTopicKeys.list(sessionId) });
    return "saved";
  } catch (err) {
    if (err instanceof ApiError && err.status === 409) {
      const server = conflictNote(err);
      if (server) {
        confirmedNotes.set(topicId, server);
        qc.setQueryData(key, server);
      } else {
        confirmedNotes.delete(topicId);
        await qc.invalidateQueries({ queryKey: key });
      }
      return "conflict";
    }
    logger.warn("saveChatTopicNote.error", { sessionId, topicId, err });
    const rollback = confirmedNotes.get(topicId);
    if (rollback) qc.setQueryData(key, rollback);
    else void qc.invalidateQueries({ queryKey: key });
    return "failed";
  }
}

/**
 * Apply an edit to a topic's note at once and save it. Resolves once this
 * edit is on the server ("saved"), was folded into a later save
 * ("superseded"), lost a race with another writer ("conflict": the note now
 * shows the server's copy), or failed ("failed": the note is back to the last
 * saved copy).
 */
export function editChatTopicNote(
  qc: QueryClient,
  sessionId: string,
  topicId: string,
  edit: (body: ChatTopicNoteBody) => ChatTopicNoteBody,
): Promise<ChatTopicNoteSaveResult> {
  const key = chatTopicKeys.note(topicId);
  const before = qc.getQueryData<ChatTopicNote>(key) ?? emptyChatTopicNote(topicId);
  if (!confirmedNotes.has(topicId) && !noteSaveQueues.has(topicId)) {
    confirmedNotes.set(topicId, before);
  }
  void qc.cancelQueries({ queryKey: key });
  qc.setQueryData<ChatTopicNote>(key, { ...before, ...edit(chatTopicNoteBody(before)) });

  const previous = noteSaveQueues.get(topicId) ?? Promise.resolve<ChatTopicNoteSaveResult>("saved");
  const next = previous.then((result) =>
    // A conflict or failure already replaced the cache with the server's
    // copy; edits queued behind it are dropped with it.
    result === "conflict" || result === "failed" ? result : runNoteSave(qc, sessionId, topicId),
  );
  noteSaveQueues.set(topicId, next);
  void next.finally(() => {
    if (noteSaveQueues.get(topicId) === next) {
      noteSaveQueues.delete(topicId);
      confirmedNotes.delete(topicId);
    }
  });
  return next;
}

// ─── Realtime ─────────────────────────────────────────────────────────────

/** chat:topic_changed: create, rename, close, reopen or merge. */
export function applyChatTopicChangedToCache(qc: QueryClient, payload: ChatTopicChangedPayload) {
  const { topic } = payload;
  if (!topic?.id) return;
  if (topic.status === "merged" && topic.merged_into_id) {
    applyChatTopicMerge(qc, payload.chat_session_id, topic.id, topic.merged_into_id);
    return;
  }
  qc.setQueryData<ChatTopic[]>(chatTopicKeys.list(payload.chat_session_id), (old) => {
    if (!old) return old;
    if (topic.status === "merged") return old.filter((t) => t.id !== topic.id);
    return upsertTopic(old, topic);
  });
  void qc.invalidateQueries({ queryKey: chatTopicKeys.lookup(topic.id) });
  if (topic.status === "merged") {
    // Its messages moved to the target topic on the server.
    void qc.invalidateQueries({ queryKey: chatKeys.messagesPage(payload.chat_session_id) });
  }
}

/** chat:topic_note_changed: refetch unless this client already has it. */
export function applyChatTopicNoteChangedToCache(
  qc: QueryClient,
  payload: ChatTopicNoteChangedPayload,
) {
  const key = chatTopicKeys.note(payload.topic_id);
  const cached = qc.getQueryData<ChatTopicNote>(key);
  // The list carries the note's status line and open question count.
  void qc.invalidateQueries({ queryKey: chatTopicKeys.list(payload.chat_session_id) });
  if (cached && cached.revision >= payload.revision) return;
  // A save in flight learns about the newer revision from its own 409.
  if (noteSaveQueues.has(payload.topic_id)) return;
  void qc.invalidateQueries({ queryKey: key });
}

/** chat:message_topic_changed: a message moved between topics. */
export function applyChatMessageTopicChangedToCache(
  qc: QueryClient,
  payload: ChatMessageTopicChangedPayload,
) {
  setChatMessageTopicInCaches(
    qc,
    payload.chat_session_id,
    payload.message_id,
    payload.topic_id ?? null,
    (payload.topic_filed_by ?? null) as ChatMessage["topic_filed_by"],
  );
  void qc.invalidateQueries({ queryKey: chatTopicKeys.list(payload.chat_session_id) });
}

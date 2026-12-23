import type { InfiniteData, Query, QueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { chatKeys } from "./queries";
import type { ChatMessagesPage } from "../types";

/**
 * Refresh of a conversation's paged messages after a realtime event or a send
 * (MUL-11985).
 *
 * Invalidating the infinite query refetches every loaded page at the full
 * page size, and one chat turn asks for that several times: the send, its
 * echo, the task being claimed and started, the reply, its quick actions. Yet
 * what those can change is only the end of the conversation: a new row, or the
 * position, task, attachments or quick actions of one of the newest rows.
 *
 * So an open conversation requests just its newest rows and merges them into
 * the pages it already holds. Everything else falls back to the invalidate: a
 * conversation that is not open (it is only marked stale, as before), one
 * still loading, one whose last request failed, and a response that does not
 * connect to the cached rows.
 */

/** Rows requested by a tail refresh: a turn's own rows plus queued follow-ups. */
export const CHAT_TAIL_REFRESH_LIMIT = 10;

/** Consecutive superseded tail requests after which the full refetch takes over. */
const MAX_TAIL_ATTEMPTS = 3;

type MessagePages = InfiniteData<ChatMessagesPage>;

/**
 * Merge the newest rows of a conversation (`tail`, oldest first, as the page
 * endpoint returns them) into its cached pages. Page 0 is the newest window
 * and later pages are older, each oldest first.
 *
 * The server's rows replace the cached ones from the tail's oldest row
 * onwards, so a row deleted or moved on the server leaves its old place.
 * Rows before that stay as cached. Returns null when the tail's oldest row is
 * not cached at the same position in time: rows may be missing in between,
 * and only a full refetch can tell.
 */
export function mergeChatMessagesTail(
  data: MessagePages,
  tail: ChatMessagesPage,
): MessagePages | null {
  const newest = data.pages[0];
  if (!newest) return null;
  if (!tail.has_more) {
    // The tail is the whole conversation.
    return {
      pages: [{ ...newest, messages: tail.messages, has_more: false, next_cursor: null }],
      pageParams: data.pageParams.slice(0, 1),
    };
  }
  const boundary = tail.messages[0];
  if (!boundary) return null;
  let boundaryPage = -1;
  let boundaryIndex = -1;
  data.pages.forEach((page, pageIndex) => {
    const index = page.messages.findIndex((m) => m.id === boundary.id);
    if (index >= 0) {
      boundaryPage = pageIndex;
      boundaryIndex = index;
    }
  });
  // A cached boundary that has since moved proves nothing about the rows
  // between its old place and its new one.
  if (data.pages[boundaryPage]?.messages[boundaryIndex]?.created_at !== boundary.created_at) {
    return null;
  }
  const inTail = new Set(tail.messages.map((m) => m.id));
  const pages = data.pages.map((page, pageIndex) => {
    // Pages newer than the boundary's hold only rows the tail replaces.
    const older =
      pageIndex < boundaryPage
        ? []
        : pageIndex === boundaryPage
          ? page.messages.slice(0, boundaryIndex)
          : page.messages;
    const kept = older.filter((m) => !inTail.has(m.id));
    return { ...page, messages: pageIndex === 0 ? [...kept, ...tail.messages] : kept };
  });
  return { ...data, pages };
}

/** Session id -> whether the tail request in flight was asked for again. */
const inFlight = new WeakMap<QueryClient, Map<string, { again: boolean }>>();

function inFlightOf(qc: QueryClient) {
  let sessions = inFlight.get(qc);
  if (!sessions) {
    sessions = new Map();
    inFlight.set(qc, sessions);
  }
  return sessions;
}

function findPagesQuery(qc: QueryClient, sessionId: string) {
  return qc.getQueryCache().find<MessagePages>({ queryKey: chatKeys.messagesPage(sessionId) });
}

/** An open conversation showing loaded rows, with no request of its own in flight. */
function canRefreshTail(query: Query<MessagePages> | undefined): query is Query<MessagePages> {
  return (
    !!query &&
    query.isActive() &&
    query.state.status === "success" &&
    query.state.fetchStatus === "idle" &&
    !query.state.isInvalidated &&
    (query.state.data?.pages.length ?? 0) > 0
  );
}

async function refreshTail(qc: QueryClient, sessionId: string, attempt: number): Promise<void> {
  const queryKey = chatKeys.messagesPage(sessionId);
  const invalidate = () => qc.invalidateQueries({ queryKey });
  const query = findPagesQuery(qc, sessionId);
  if (attempt > MAX_TAIL_ATTEMPTS || !canRefreshTail(query)) return invalidate();

  const sessions = inFlightOf(qc);
  const request = { again: false };
  sessions.set(sessionId, request);
  const before = query.state.data;
  let tail: ChatMessagesPage | null = null;
  try {
    tail = await api.listChatMessagesPage(sessionId, { limit: CHAT_TAIL_REFRESH_LIMIT });
  } catch {
    // The full refetch below retries and surfaces the error.
  } finally {
    sessions.delete(sessionId);
  }

  // Removed meanwhile (the session was deleted): nothing left to refresh.
  if (findPagesQuery(qc, sessionId) !== query) return;
  // A full refetch started meanwhile reads newer rows than this response,
  // unless something asked again after it started.
  if (query.state.fetchStatus !== "idle") return request.again ? invalidate() : undefined;
  if (!tail) return invalidate();
  // Asked again, or the cache was written, while this request was in flight:
  // the response may predate that change, and merging it would undo it.
  if (request.again || query.state.data !== before || !before) {
    return refreshTail(qc, sessionId, attempt + 1);
  }
  const merged = mergeChatMessagesTail(before, tail);
  if (!merged) return invalidate();
  qc.setQueryData<MessagePages>(queryKey, merged);
}

/**
 * Bring a conversation's paged messages up to date with the server after a
 * change to its newest rows. Resolves once the refresh has settled.
 */
export function refreshChatMessagePages(qc: QueryClient, sessionId: string): Promise<void> {
  const request = inFlightOf(qc).get(sessionId);
  if (request) {
    request.again = true;
    return Promise.resolve();
  }
  return refreshTail(qc, sessionId, 1);
}

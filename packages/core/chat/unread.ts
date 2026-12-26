import type { ChatSession } from "../types/chat";

export function isChatSessionUnread(
  session: Pick<ChatSession, "has_unread" | "unread_count">,
): boolean {
  return (session.unread_count ?? 0) > 0 || session.has_unread === true;
}

/**
 * List-filter unread predicate: on the Archived tab, the backend zeroes
 * `unread_count` so live badges stay clean (MUL-4360), while exposing
 * `archived_unread_count` from the untouched read cursor. Archived filtering
 * evaluates that preserved state without ever affecting `countUnreadChatMessages`.
 */
export function isChatSessionUnreadForFilter(
  session: Pick<
    ChatSession,
    "status" | "has_unread" | "unread_count" | "archived_unread_count"
  >,
): boolean {
  if (session.status === "archived") {
    return (session.archived_unread_count ?? 0) > 0 || isChatSessionUnread(session);
  }
  return isChatSessionUnread(session);
}

/**
 * The chat unread badge number: total unread assistant *messages* across
 * active sessions (IM-style), NOT the number of sessions with unread.
 *
 * Archived sessions are always excluded (defense in depth alongside the
 * server zeroing `unread_count` on archived rows).
 *
 * `excludeSessionId` drops one session from the sum: the session the user is
 * currently reading. The chat thread list renders that session's own badge
 * as 0 (its unread is about to be cleared by the viewer's auto mark-read),
 * so an aggregate that still counted it would show a number the list can't
 * account for. Callers pass it only while a chat surface is actually showing
 * that session; a background pointer (e.g. a remembered selection while the
 * chat page is closed) must NOT be excluded, or new replies would never
 * badge.
 */
export function countUnreadChatMessages(
  sessions: readonly ChatSession[] | undefined,
  excludeSessionId?: string | null,
): number {
  if (!sessions) return 0;
  return sessions.reduce(
    (sum, s) =>
      s.status === "archived" || s.id === excludeSessionId
        ? sum
        : sum + (s.unread_count ?? 0),
    0,
  );
}

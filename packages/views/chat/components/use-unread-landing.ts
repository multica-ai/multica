import { useEffect, useRef, useState } from "react";
import type { ChatMessage } from "@multica/core/types";
import { onReaderTakeover } from "../../common/previous-agent-message";
import { distanceFromBottom } from "./stick-to-bottom";

/** How long an opened chat keeps its first unread reply in place while late content lands. */
export const UNREAD_HOLD_MS = 2000;

/**
 * Unread replies a conversation had when it was opened. Opening marks it read
 * at once, so the live count is gone before the messages have even loaded.
 * `null` until the session list says; a reply that arrives while the
 * conversation is open never counts.
 */
export function useUnreadOnOpen(openSessionId: string | null, unreadCount: number | null): number | null {
  const [opened, setOpened] = useState({ sessionId: openSessionId, count: unreadCount });
  if (opened.sessionId !== openSessionId || (opened.count === null && unreadCount !== null)) {
    const next = { sessionId: openSessionId, count: unreadCount };
    setOpened(next);
    return next.count;
  }
  return opened.count;
}

/**
 * Whether to keep the skeleton up because the first unread reply cannot be
 * located yet: the unread count is unknown, the cached messages are being
 * refreshed, or the reply is on an older page (which this loads). Only before
 * the conversation first shows; a later refetch never hides it again.
 */
export function useHoldForUnread({
  sessionId, unreadOnOpen, messages, isFetching, hasOlder, olderFailed, fetchOlder,
}: {
  sessionId: string | null;
  unreadOnOpen: number | null;
  messages: readonly ChatMessage[];
  isFetching: boolean;
  hasOlder: boolean;
  olderFailed: boolean;
  fetchOlder: () => unknown;
}): boolean {
  const shownRef = useRef<string | null>(null);
  const opening = sessionId !== null && shownRef.current !== sessionId;
  const needsOlder = opening && !isFetching && hasOlder && !olderFailed && !!unreadOnOpen &&
    messages.filter((message) => message.role === "assistant").length < unreadOnOpen;
  const hold = opening && (unreadOnOpen === null || needsOlder || (unreadOnOpen > 0 && isFetching));

  const fetchOlderRef = useRef(fetchOlder);
  fetchOlderRef.current = fetchOlder;
  useEffect(() => {
    if (needsOlder) void fetchOlderRef.current();
  }, [needsOlder]);
  useEffect(() => {
    // A held chat replaces the one shown before it, which opens afresh on return.
    shownRef.current = hold ? null : sessionId;
  }, [hold, sessionId]);
  return hold;
}

/**
 * Keeps an opened chat at its first unread reply until its content has
 * settled or the reader takes over. A reply too short to reach the top rests
 * at the live end, where following resumes afterwards.
 *
 * Runs once per list: new messages change the callbacks, and must neither
 * extend the hold nor bring it back after the reader has moved on.
 */
export function useUnreadLanding(
  scroller: HTMLElement | null,
  { enabled, align, isLatched, engage }: {
    enabled: boolean;
    align: () => void;
    isLatched: () => boolean;
    engage: () => void;
  },
) {
  const doneRef = useRef(false);
  const callbacksRef = useRef({ align, isLatched, engage });
  callbacksRef.current = { align, isLatched, engage };
  useEffect(() => {
    if (!enabled || !scroller || doneRef.current) return;
    let frame = 0;
    const stop = () => {
      cancelAnimationFrame(frame);
      detach();
    };
    const finish = () => {
      doneRef.current = true;
      stop();
    };
    const detach = onReaderTakeover(scroller.ownerDocument, finish);
    const tick = () => {
      // Sending a message re-engages the live end.
      if (callbacksRef.current.isLatched()) return finish();
      callbacksRef.current.align();
      frame = requestAnimationFrame(tick);
    };
    tick();
    // Outlives a takeover: a reader who only clicked still rests at the live end.
    const timer = setTimeout(() => {
      finish();
      if (!callbacksRef.current.isLatched() && distanceFromBottom(scroller) <= 2) callbacksRef.current.engage();
    }, UNREAD_HOLD_MS);
    return () => {
      stop();
      clearTimeout(timer);
    };
  }, [enabled, scroller]);
}

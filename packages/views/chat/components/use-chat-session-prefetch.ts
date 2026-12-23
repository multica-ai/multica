"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { prefetchChatSession, sortChatSessions } from "@multica/core/chat/queries";
import { ChatSessionWarmer } from "@multica/core/chat/warm-sessions";
import { chatAppRequestsOptions } from "@multica/core/connected-apps";
import { useFeatureEnabled } from "@multica/core/config";
import { COMPOSIO_MCP_APPS_FLAG } from "@multica/core/feature-flags";
import { useOptionalWS } from "@multica/core/realtime";
import type { ChatSession } from "@multica/core/types";

/** Sessions warmed when idle and nothing is selected yet. */
export const CHAT_IDLE_PREFETCH_LIMIT = 2;

/** Chats kept warm from the top of the list. */
export const CHAT_WARM_LIMIT = 10;

/**
 * Pick the adjacent sessions to warm around `activeSessionId` in priority order:
 *
 *  - When an active session is open: `next` first (the primary target of
 *    `advanceSelectionAfterArchive`), then `prev` (the fallback when archiving
 *    the last session, and an immediately adjacent click target), then `next+1`
 *    for consecutive archiving.
 *  - Works across both the active history list and the archived view (whichever
 *    list contains `activeSessionId`).
 *  - When no session is open: the top rows in history order.
 */
export function pickAdjacentChatSessions(
  sessions: readonly ChatSession[],
  activeSessionId: string | null,
): ChatSession[] {
  const history = sortChatSessions(sessions.filter((s) => s.status !== "archived"));
  const picked: ChatSession[] = [];
  const seen = new Set<string>();
  const add = (session: ChatSession | null | undefined) => {
    if (!session?.id || session.id === activeSessionId || seen.has(session.id)) return;
    seen.add(session.id);
    picked.push(session);
  };

  if (activeSessionId) {
    const historyIdx = history.findIndex((s) => s.id === activeSessionId);
    if (historyIdx >= 0) {
      add(history[historyIdx + 1]);
      add(history[historyIdx - 1]);
      add(history[historyIdx + 2]);
      return picked;
    }

    const archived = sortChatSessions(sessions.filter((s) => s.status === "archived"));
    const archivedIdx = archived.findIndex((s) => s.id === activeSessionId);
    if (archivedIdx >= 0) {
      add(archived[archivedIdx + 1]);
      add(archived[archivedIdx - 1]);
      add(archived[archivedIdx + 2]);
      return picked;
    }
  }

  for (const session of history) {
    if (picked.length >= CHAT_IDLE_PREFETCH_LIMIT) break;
    add(session);
  }
  return picked;
}

/**
 * The chats to keep warm, most likely next first: the neighbors of the open
 * chat, then the top of the list. Data-saver connections get the neighbors only.
 */
export function pickWarmChatSessions(
  sessions: readonly ChatSession[],
  activeSessionId: string | null,
  saveData = false,
): string[] {
  const picked = new Set(pickAdjacentChatSessions(sessions, activeSessionId).map((s) => s.id));
  if (!saveData) {
    const history = sortChatSessions(sessions.filter((s) => s.status !== "archived"));
    for (const session of history.slice(0, CHAT_WARM_LIMIT)) {
      if (session.id && session.id !== activeSessionId) picked.add(session.id);
    }
  }
  return [...picked];
}

function prefersReducedData(): boolean {
  if (typeof navigator === "undefined") return false;
  return (navigator as { connection?: { saveData?: boolean } }).connection?.saveData === true;
}

/**
 * Keeps the chats a reader is most likely to open next loaded and live while a
 * chat surface is active, so switching to one hits a warm cache without
 * flashing the skeleton or asynchronously popping in bottom strips. Returns an
 * on-demand `prefetchSession` callback for row hover and focus, which covers
 * the chats outside that set.
 */
export function useChatSessionPrefetch({
  wsId,
  sessions,
  activeSessionId,
  isActive = true,
}: {
  wsId: string;
  sessions: readonly ChatSession[];
  activeSessionId: string | null;
  isActive?: boolean;
}) {
  const qc = useQueryClient();
  const appRequestsEnabled = useFeatureEnabled(COMPOSIO_MCP_APPS_FLAG, false);
  const onReconnect = useOptionalWS()?.onReconnect;

  const prefetchSession = useCallback(
    (sessionId: string) => {
      if (!wsId || !sessionId) return Promise.resolve();
      return Promise.all([
        prefetchChatSession(qc, sessionId),
        appRequestsEnabled
          ? qc.prefetchQuery(chatAppRequestsOptions(wsId, sessionId))
          : undefined,
      ])
        .then(() => undefined)
        .catch(() => {
          // A failed warm-up falls back cleanly to the session's own query on open.
        });
    },
    [qc, wsId, appRequestsEnabled],
  );

  // Session requests follow the current workspace, so a warmer never outlives it.
  const [warmer, setWarmer] = useState<ChatSessionWarmer | null>(null);
  useEffect(() => {
    if (!isActive || !wsId) return;
    const next = new ChatSessionWarmer(qc, {
      extraQueries: appRequestsEnabled
        ? (sessionId) => [chatAppRequestsOptions(wsId, sessionId)]
        : undefined,
    });
    setWarmer(next);
    return () => {
      next.destroy();
      setWarmer(null);
    };
  }, [qc, wsId, isActive, appRequestsEnabled]);

  // Keyed by the picked IDs, not the session objects that realtime patches
  // replace on every chat event.
  const warmKey = useMemo(
    () =>
      isActive
        ? pickWarmChatSessions(sessions, activeSessionId, prefersReducedData()).join(",")
        : "",
    [isActive, sessions, activeSessionId],
  );
  useEffect(() => {
    warmer?.setSessions(warmKey ? warmKey.split(",") : [], activeSessionId);
  }, [warmer, warmKey, activeSessionId]);

  useEffect(() => {
    if (!warmer || !onReconnect) return;
    return onReconnect(() => warmer.refreshStale());
  }, [warmer, onReconnect]);

  return prefetchSession;
}

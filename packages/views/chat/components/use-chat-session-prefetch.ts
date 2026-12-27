"use client";

import { useCallback, useEffect, useMemo } from "react";
import { QueryObserver, useQueryClient } from "@tanstack/react-query";
import {
  chatKeys,
  holdChatSession,
  prefetchChatSession,
  sortChatSessions,
} from "@multica/core/chat/queries";
import { chatAppRequestsOptions } from "@multica/core/connected-apps";
import { useFeatureEnabled } from "@multica/core/config";
import { COMPOSIO_MCP_APPS_FLAG } from "@multica/core/feature-flags";
import type { ChatSession } from "@multica/core/types";

/** Chats kept loaded from the top of the list. */
export const CHAT_WARM_LIMIT = 10;

/**
 * The sessions to keep loaded, most likely next first:
 *
 *  - Around the open session: `next` (the primary target of
 *    `advanceSelectionAfterArchive`), then `prev` (the fallback when archiving
 *    the last session, and an immediately adjacent click target), then `next+1`
 *    for consecutive archiving. Works across both the active history list and
 *    the archived view (whichever list contains `activeSessionId`).
 *  - Then the top rows in history order.
 */
export function pickWarmChatSessions(
  sessions: readonly ChatSession[],
  activeSessionId: string | null,
): ChatSession[] {
  const history = sortChatSessions(sessions.filter((s) => s.status !== "archived"));
  const archived = sortChatSessions(sessions.filter((s) => s.status === "archived"));
  const picked = new Set<ChatSession>();
  const add = (session: ChatSession | undefined) => {
    if (session?.id && session.id !== activeSessionId) picked.add(session);
  };

  for (const list of [history, archived]) {
    const idx = list.findIndex((s) => s.id === activeSessionId);
    if (idx < 0) continue;
    add(list[idx + 1]);
    add(list[idx - 1]);
    add(list[idx + 2]);
  }
  history.slice(0, CHAT_WARM_LIMIT).forEach(add);
  return [...picked];
}

/**
 * Loads the chats a reader is most likely to open next, once each, and keeps
 * them cached while a chat surface is active, so switching to one renders right
 * away without flashing the skeleton or asynchronously popping in bottom
 * strips. A chat that goes stale meanwhile is refetched when it is opened, not
 * before. Returns an on-demand `prefetchSession` callback for row hover and
 * focus.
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

  const warmTargets = useMemo(
    () => (isActive ? pickWarmChatSessions(sessions, activeSessionId) : []),
    [isActive, sessions, activeSessionId],
  );
  // Effect identity follows the target session IDs, not the session object
  // references that realtime patches replace on every chat event.
  const warmKey = warmTargets.map((s) => s.id).join(",");

  useEffect(() => {
    if (!isActive || !wsId || !warmKey) return;
    let cancelled = false;
    const releases: Array<() => void> = [];
    const run = async () => {
      // Sequential: each session fans out across messages, pending task, and wakeups.
      for (const { id } of warmTargets) {
        // One that is already loaded stays as it is, stale or not.
        if (!qc.getQueryData(chatKeys.messagesPage(id))) await prefetchSession(id);
        if (cancelled) return;
        releases.push(holdChatSession(qc, id));
        if (appRequestsEnabled) {
          releases.push(
            new QueryObserver(qc, { ...chatAppRequestsOptions(wsId, id), enabled: false })
              .subscribe(() => {}),
          );
        }
      }
    };
    const stop = () => {
      cancelled = true;
      for (const release of releases) release();
    };
    const timeout = activeSessionId ? 150 : 400;
    if (typeof window.requestIdleCallback === "function") {
      const id = window.requestIdleCallback(() => void run(), { timeout });
      return () => {
        stop();
        window.cancelIdleCallback(id);
      };
    }
    const timer = window.setTimeout(() => void run(), activeSessionId ? 100 : 300);
    return () => {
      stop();
      window.clearTimeout(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- keyed by target session IDs
  }, [warmKey, wsId, isActive, appRequestsEnabled]);

  return prefetchSession;
}

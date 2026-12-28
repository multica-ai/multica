"use client";

import { useEffect, useMemo, useRef } from "react";
import type { ChatMessage } from "@multica/core/types";
import { useIssuePeekActions } from "../../issues/surface/peek-context";
import { mentionedIssueIds } from "../lib/mentioned-issues";

/**
 * Ties the Chat page's issue peek to the open conversation: the peek steps
 * (J / K, the panel's arrows) through the issues the conversation mentions,
 * in the order they come up, and a switch to another conversation closes it.
 */
export function ChatPeekScope({
  sessionId,
  messages,
}: {
  sessionId: string | null;
  messages: readonly ChatMessage[];
}) {
  const peek = useIssuePeekActions();
  const ids = useMemo(() => mentionedIssueIds(messages), [messages]);
  const idsKey = ids.join(",");

  useEffect(() => {
    peek?.publishColumns(ids.length > 0 ? [ids] : null);
    // Keyed by content: a new messages array with the same mentions is no change.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [peek, idsKey]);

  const firstSession = useRef(true);
  useEffect(() => {
    if (firstSession.current) {
      firstSession.current = false;
      return;
    }
    peek?.close();
  }, [peek, sessionId]);

  return null;
}

"use client";

import { useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import { useChatStore } from "@multica/core/chat";
import { useSetChatSessionArchived } from "@multica/core/chat/mutations";
import { chatSessionsOptions, sortChatSessions } from "@multica/core/chat/queries";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import type { Agent, ChatSession } from "@multica/core/types";
import { agentListOptions } from "@multica/core/workspace/queries";
import { ChatThreadList } from "../../chat/components/chat-thread-list";
import { stepChat, useChatSwitchShortcuts } from "../../chat/components/use-chat-switch-shortcuts";
import { useT } from "../../i18n";
import { useNavigation } from "../../navigation";
import { PanelHeader } from "../panel-nav";

const EMPTY_SESSIONS: ChatSession[] = [];
const EMPTY_AGENTS: Agent[] = [];

/** Chat previewed from another space. Opening a thread lands on it in Chat. */
export function ChatPeek() {
  const { t } = useT("chat");
  const wsId = useWorkspaceId();
  const p = useWorkspacePaths();
  const { push } = useNavigation();
  const { data: sessions = EMPTY_SESSIONS } = useQuery(chatSessionsOptions(wsId));
  const { data: agents = EMPTY_AGENTS } = useQuery(agentListOptions(wsId));
  const activeSessionId = useChatStore((s) => s.activeSessionId);
  const requestComposerFocus = useChatStore((s) => s.requestComposerFocus);
  const setArchived = useSetChatSessionArchived();
  const rootRef = useRef<HTMLDivElement>(null);

  // Previous / Next chat while focus is in the peek: the chat above or below
  // the open one in this list, opened in Chat like a pick.
  useChatSwitchShortcuts({
    scope: "peek",
    enabled: true,
    rootRef,
    onStep: (step) => {
      const ordered = sortChatSessions(sessions.filter((s) => s.status !== "archived"));
      const targetId = stepChat(ordered.map((s) => s.id), activeSessionId, step);
      if (!targetId) return;
      requestComposerFocus(targetId, "page", { fromKeyboard: true });
      push(`${p.chat()}?session=${targetId}`);
    },
  });

  return (
    <>
      <PanelHeader title={t(($) => $.page.title)} />
      <div ref={rootRef} data-chat-switch-scope="peek" className="min-h-0 flex-1 overflow-hidden px-2 py-1">
        <ChatThreadList
          sessions={sessions}
          agents={agents}
          activeSessionId={activeSessionId}
          onSelectSession={(session) => {
            // An in-app pick: Chat puts the cursor in its compose box once it
            // shows this chat.
            requestComposerFocus(session.id, "page");
            push(`${p.chat()}?session=${session.id}`);
          }}
          onArchive={(session) => setArchived.mutate({ sessionId: session.id, archived: true })}
        />
      </div>
    </>
  );
}

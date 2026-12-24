"use client";

import { useCallback, useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { DRAFT_NEW_SESSION, useChatStore } from "@multica/core/chat";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import { canAssignAgent } from "../issues/components/pickers/assignee-picker";
import { useNavigation } from "../navigation";

type StartChatWithDraft = (draft: string, preferredAgentIds?: readonly (string | null)[]) => void;

/**
 * Opens a new chat with `draft` already in the composer. It is addressed to
 * the first of `preferredAgentIds` the user may chat with, otherwise to the
 * agent the user last chatted with (or the first one they may use). Returns
 * null while no agent is available, so callers can hide the entry point.
 */
export function useStartChatWithDraft(): StartChatWithDraft | null {
  const wsId = useWorkspaceId();
  const userId = useAuthStore((s) => s.user?.id);
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const selectedAgentId = useChatStore((s) => s.selectedAgentId);
  // `paths` is rebuilt on every render; depending on the path string keeps
  // `start` stable for memoized callers such as comment cards.
  const chatPath = useWorkspacePaths().chat();
  const { push } = useNavigation();

  const role = members.find((m) => m.user_id === userId)?.role;
  const availableIds = useMemo(
    () => new Set(agents.filter((a) => !a.archived_at && canAssignAgent(a, userId, role)).map((a) => a.id)),
    [agents, userId, role],
  );
  const fallbackAgentId = availableIds.has(selectedAgentId ?? "")
    ? selectedAgentId
    : availableIds.values().next().value;

  const start = useCallback(
    (draft: string, preferredAgentIds: readonly (string | null)[] = []) => {
      const agentId = preferredAgentIds.find((id) => id && availableIds.has(id)) ?? fallbackAgentId;
      if (!agentId) return;
      // The `?agent=` deep link starts a fresh compose, which keeps the
      // new-chat draft slot, so the text lands in the composer it opens.
      useChatStore.getState().setInputDraft(DRAFT_NEW_SESSION, draft);
      push(`${chatPath}?agent=${encodeURIComponent(agentId)}`);
    },
    [availableIds, fallbackAgentId, chatPath, push],
  );

  return fallbackAgentId ? start : null;
}

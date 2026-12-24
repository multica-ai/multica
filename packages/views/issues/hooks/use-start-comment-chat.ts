"use client";

import { useCallback } from "react";
import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import type { Issue, Squad, TimelineEntry } from "@multica/core/types";
import { squadListOptions } from "@multica/core/workspace/queries";
import { useStartChatWithDraft } from "../../chat/use-start-chat-with-draft";
import { useNavigation } from "../../navigation";
import { commentChatDraft, issueAgentId } from "../utils/chat-draft";

const NO_SQUADS: Squad[] = [];

/**
 * Starts a new chat about one comment of `issue`, with the agent that wrote
 * it, else the agent that answers for the issue, else the user's usual chat
 * agent. Undefined while the user has no agent to chat with.
 */
export function useStartCommentChat(issue: Issue | null): ((comment: TimelineEntry) => void) | undefined {
  const wsId = useWorkspaceId();
  const startChat = useStartChatWithDraft();
  const { data: squads = NO_SQUADS } = useQuery({ ...squadListOptions(wsId), enabled: issue?.assignee_type === "squad" });
  const navigation = useNavigation();
  // A string, so the handler handed to memoized comment cards stays stable.
  const detailPath = useWorkspacePaths().issueDetail(issueRouteRef({ id: issue?.id ?? "", identifier: issue?.identifier }));
  const issueShareUrl = navigation.getShareableUrl(detailPath);

  const start = useCallback((comment: TimelineEntry) => {
    if (!issue || !startChat) return;
    const authorAgentId = comment.actor_type === "agent" ? comment.actor_id : null;
    // The `#comment-…` fragment is the deep link `copyCommentLink` shares too.
    startChat(
      commentChatDraft(issue, `${issueShareUrl}#comment-${comment.id}`, comment.content ?? ""),
      [authorAgentId, issueAgentId(issue, squads)],
    );
  }, [issue, startChat, squads, issueShareUrl]);

  return issue && startChat ? start : undefined;
}

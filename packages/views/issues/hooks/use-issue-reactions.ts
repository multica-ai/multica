"use client";

import { useCallback } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { Issue, IssueReaction } from "@multica/core/types";
import { issueDetailOptions, issueKeys } from "@multica/core/issues/queries";
import { useToggleIssueReaction } from "@multica/core/issues/mutations";
import { useWorkspaceId } from "@multica/core/hooks";

const NO_REACTIONS: IssueReaction[] = [];

const selectReactions = (issue: Issue) => issue.reactions ?? NO_REACTIONS;

/**
 * Reactions are read off the issue detail query, so opening an issue costs a
 * single `GET /api/issues/:id`. `useToggleIssueReaction` applies synchronous
 * 0ms optimistic updates directly to that cache entry (and rolls back on
 * error), realtime events reconcile via `patchIssueReactions`, and reconnect
 * recovery refetches it with the rest of the workspace's issue caches.
 */
export function useIssueReactions(issueId: string, userId?: string) {
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const { data: reactions = NO_REACTIONS, isLoading: loading } = useQuery({
    ...issueDetailOptions(wsId, issueId),
    select: selectReactions,
  });

  const { mutate: toggleIssueReaction } = useToggleIssueReaction(issueId);

  const toggleReaction = useCallback(
    async (emoji: string) => {
      if (!userId) return;
      const currentReactions =
        qc.getQueryData<Issue>(issueKeys.detail(wsId, issueId))?.reactions ??
        reactions;
      const existing = currentReactions.find(
        (r) =>
          r.emoji === emoji &&
          r.actor_type === "member" &&
          r.actor_id === userId,
      );
      toggleIssueReaction({ emoji, existing, actorId: userId });
    },
    [userId, qc, wsId, issueId, reactions, toggleIssueReaction],
  );

  return { reactions, loading, toggleReaction };
}

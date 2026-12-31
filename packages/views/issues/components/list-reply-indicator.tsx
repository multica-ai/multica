"use client";

import { createContext, useContext, useMemo, type ReactNode } from "react";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { isDirectCommentMention, useIssueMentionInbox } from "@multica/core/inbox/queries";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { AtSign } from "@multica/ui/icons";
import { useT } from "../../i18n";
import { buildV1InboxPlacement } from "../../inbox/components/v1-inbox-sections";
import { useIssueSurfaceActivity } from "../surface/activity";

const ReplyIssueIds = createContext<ReadonlySet<string>>(new Set());

// One subscription per list. Only the small markers consume the set, so a
// notification or a task update need not rerender the rows or the virtualizer.
export function ListReplyProvider({ children }: { children: ReactNode }) {
  const wsId = useWorkspaceId();
  const viewer = useAuthStore((state) => state.user?.id);
  const items = useIssueMentionInbox(wsId, viewer);
  const { categoryOf } = useIssueStatuses(wsId);
  const { activityByIssueId } = useIssueSurfaceActivity();

  const ids = useMemo(() => {
    const result = new Set<string>();
    if (!viewer || !items) return result;
    // The shared active list is workspace-keyed. Check its recipient before
    // grouping, including while a previous session's data is still cached.
    const mine = items.filter(
      (item) => item.workspace_id === wsId && item.recipient_type === "member" && item.recipient_id === viewer,
    );
    // Check the actual ask, not just its issue: an unrelated question on
    // the same issue must not revive a settled mention.
    const { asks } = buildV1InboxPlacement({ items: mine, activityByIssueId, categoryOf });
    for (const item of mine) {
      if (item.issue_id && isDirectCommentMention(item) && asks.has(item.id)) {
        result.add(item.issue_id);
      }
    }
    return result;
  }, [items, wsId, viewer, categoryOf, activityByIssueId]);

  return <ReplyIssueIds.Provider value={ids}>{children}</ReplyIssueIds.Provider>;
}

export function ListReplyIndicator({ issueId }: { issueId: string }) {
  const ids = useContext(ReplyIssueIds);
  const { t } = useT("issues");
  if (!ids.has(issueId)) return null;
  return (
    <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-full bg-brand/10 px-1.5 py-0.5 text-micro font-medium text-brand">
      <AtSign aria-hidden="true" className="size-3" />
      {t(($) => $.agent_activity.needs_you)}
    </span>
  );
}

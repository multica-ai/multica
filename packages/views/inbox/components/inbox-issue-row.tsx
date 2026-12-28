"use client";

import { useQuery } from "@tanstack/react-query";
import type { AlarmClock } from "@multica/ui/icons";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { issueRouteRef, paths, useWorkspaceSlug } from "@multica/core/paths";
import type { InboxItem, IssueStatus } from "@multica/core/types";
import { StatusIcon } from "../../issues/components/status-icon";
import { useInboxContextMenu } from "./inbox-context-menu";
import { useIssueRowActivation } from "./inbox-row-navigation";
import { IssueChatSessionIcon } from "../../chat/components/issue-chat-session-icon";
import { useIssueChatSessionBindingsMap } from "../../chat/lib/issue-session";
import { InboxRowMenu } from "./inbox-row-menu";

/**
 * A row for an issue rather than a notification: the issue, and why the tab
 * lists it. One that still has a live notification (`item`) shows whether it is
 * unread and offers its actions.
 */
export function InboxIssueRow({
  wsId,
  issueId,
  item,
  icon: Icon,
  reason,
  selected,
  onSelect,
  ...listed
}: {
  wsId: string;
  issueId: string;
  title?: string | null;
  identifier?: string | null;
  status?: IssueStatus | null;
  item?: InboxItem | null;
  icon: typeof AlarmClock;
  reason: string;
  selected: boolean;
  onSelect: () => void;
}) {
  // The list carries the title and status; only an older server's leaves the row to fetch the issue.
  const { data: issue } = useQuery({ ...issueDetailOptions(wsId, issueId), enabled: !listed.title });
  const { categoryOf, colorOf, iconOf } = useIssueStatuses(wsId);
  const title = issue?.title ?? listed.title;
  const status = issue?.status ?? listed.status;
  const identifier = issue?.identifier ?? listed.identifier;
  const slug = useWorkspaceSlug();
  const sessionId = useIssueChatSessionBindingsMap(wsId).get(issueId);
  const issueHref = slug
    ? paths.workspace(slug).issueDetail(issueRouteRef({ id: issueId, identifier: identifier ?? null }))
    : null;
  const activation = useIssueRowActivation(issueHref, onSelect);
  const openContextMenu = useInboxContextMenu();
  const unread = !!item && item.read !== true;
  return (
    <div
      role="button"
      tabIndex={0}
      aria-current={selected ? "true" : undefined}
      {...activation}
      onContextMenu={item && openContextMenu ? (event) => openContextMenu(item, event) : undefined}
      className={cn(
        "group flex w-full cursor-default select-none items-center gap-2 rounded-md px-2 py-2 text-left outline-none transition-colors focus-visible:ring-1 focus-visible:ring-ring",
        selected ? "bg-accent" : "hover:bg-accent/50 data-[popup-open]:bg-accent/50",
      )}
    >
      <span className="flex size-7 shrink-0 items-center justify-center">
        {status ? (
          <StatusIcon
            status={status}
            category={categoryOf(status)}
            color={colorOf(status)}
            icon={iconOf(status)}
            className="size-4"
          />
        ) : (
          <Skeleton className="size-4 rounded-full" />
        )}
      </span>
      <span className="min-w-0 flex-1">
        {title ? (
          <span className="flex min-w-0 items-center gap-2">
            {unread && (
              <span data-mc="unread-dot" aria-hidden="true" className="-mr-0.5 size-1.5 shrink-0 rounded-full bg-brand" />
            )}
            <span className={cn("truncate text-body", unread && "font-medium")}>{title}</span>
            {identifier && <span className="shrink-0 text-caption tabular-nums text-muted-foreground">{identifier}</span>}
            <IssueChatSessionIcon issueId={issueId} sessionId={sessionId} />
          </span>
        ) : (
          <Skeleton className="h-4 w-3/4" />
        )}
        <span className="mt-0.5 flex min-w-0 items-center gap-1.5 text-caption text-muted-foreground">
          <Icon aria-hidden className="size-3 shrink-0" />
          <span title={reason} className="truncate">
            {reason}
          </span>
        </span>
      </span>
      {item && openContextMenu && <InboxRowMenu item={item} view="inbox" />}
    </div>
  );
}

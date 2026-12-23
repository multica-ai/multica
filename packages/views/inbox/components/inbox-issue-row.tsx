"use client";

import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import type { AlarmClock } from "@multica/ui/icons";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import type { IssueStatus } from "@multica/core/types";
import { StatusIcon } from "../../issues/components/status-icon";

/** A row for an issue rather than a notification: the issue, and why the tab lists it. */
export function InboxIssueRow({
  wsId,
  issueId,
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
  icon: typeof AlarmClock;
  reason: ReactNode;
  selected: boolean;
  onSelect: () => void;
}) {
  // The list carries the title and status; only an older server's leaves the row to fetch the issue.
  const { data: issue } = useQuery({ ...issueDetailOptions(wsId, issueId), enabled: !listed.title });
  const { categoryOf, colorOf, iconOf } = useIssueStatuses(wsId);
  const title = issue?.title ?? listed.title;
  const status = issue?.status ?? listed.status;
  const identifier = issue?.identifier ?? listed.identifier;
  return (
    <button
      type="button"
      aria-current={selected ? "true" : undefined}
      onClick={onSelect}
      className={cn(
        "flex w-full items-center gap-2 rounded-md px-2 py-2 text-left outline-none transition-colors focus-visible:ring-1 focus-visible:ring-ring",
        selected ? "bg-accent" : "hover:bg-accent/50",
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
            <span className="truncate text-body">{title}</span>
            {identifier && <span className="shrink-0 text-caption tabular-nums text-muted-foreground">{identifier}</span>}
          </span>
        ) : (
          <Skeleton className="h-4 w-3/4" />
        )}
        <span className="mt-0.5 flex min-w-0 items-center gap-1.5 text-caption text-muted-foreground">
          <Icon aria-hidden className="size-3 shrink-0" />
          <span className="truncate">{reason}</span>
        </span>
      </span>
    </button>
  );
}

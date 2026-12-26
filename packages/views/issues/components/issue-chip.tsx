"use client";

import { ApiError } from "@multica/core/api";
import { issueStatusCategory } from "@multica/core/issues";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { issueListOptions, issueDetailOptions } from "@multica/core/issues/queries";
import { useWorkspaceId } from "@multica/core/hooks";
import { StatusIcon } from "./status-icon";

/**
 * Compact, presentation-only representation of an issue —
 * `<StatusIcon> <identifier> <title>`, bordered, with the title truncating to
 * an ellipsis once the chip hits its width cap.
 *
 * The cap is `min(18rem, 100%)` — two limits doing two different jobs:
 *   - `18rem` bounds the chip against the *content*, so a long title can never
 *     grow the chip wide enough to dominate a line of prose. Without it a chip
 *     is an atomic inline box that wraps to the next line as a unit whenever it
 *     doesn't fit at the current position, leaving a ragged gap on the line
 *     above — the reference-dense-prose problem from #6732.
 *   - `100%` bounds it against the *container*, keeping the chip inside narrow
 *     parents such as a chat bubble.
 * `ProjectChip` carries the identical cap; the two must not drift.
 *
 * The cap lives here (single source of truth) — wrappers must NOT add their own
 * flex container around it, or a percentage cap gets dropped during the
 * wrapper's intrinsic sizing and the clickable box diverges from the truncated
 * chip.
 *
 * This is the single source of truth for the "issue-mention card" look.
 * It is intentionally **not** a link or button: callers wrap it in whatever
 * interactive shell they need (AppLink for markdown mentions, an <a> with
 * cmd-click support inside the editor's NodeView, a plain span next to a
 * dismiss button in chat's context anchor card, …).
 *
 * Size budget: must fit within a 14px line-box when used inline — hence
 * `py-0.5` + text-caption (see MentionView docstring for the math).
 */
export interface IssueChipProps {
  issueId: string;
  /** Shown when the issue can't be resolved (deleted, other workspace, …). */
  fallbackLabel?: string;
  /** Optional content override for callers that need the shared chip shell. */
  children?: ReactNode;
  /** Extra classes — callers layer interaction hints here
   *  (e.g. `hover:bg-accent cursor-pointer` for navigable variants). */
  className?: string;
  /** Emphasize the identifier when this chip anchors an open side detail. */
  selected?: boolean;
}

const BASE_CLASS =
  "issue-mention inline-flex min-w-0 max-w-[min(18rem,100%)] items-center gap-1 rounded-md border border-transparent bg-muted mx-0.5 px-1.5 py-0.5 text-caption";

/** The issue a chip shows, from the issue list cache or, when that is not
 *  loaded or lacks it, the issue's own query. Undefined until it loads, or
 *  when it is gone. */
export function useChipIssue(issueId: string) {
  return useChipIssueQuery(issueId).issue;
}

function useChipIssueQuery(issueId: string) {
  const wsId = useWorkspaceId();
  // Reused when something else loaded it, never requested for a chip: the
  // fallback below would start alongside it anyway.
  const { data: issues = [] } = useQuery({
    ...issueListOptions(wsId),
    enabled: (query) => query.state.data !== undefined,
  });
  const listIssue = issues.find((i) => i.id === issueId);

  // Fallback fetch for issues outside the list's first page (the first
  // ISSUE_PAGE_SIZE issues across all categories), or without a loaded list.
  const { data: detailIssue, isLoading } = useQuery({
    ...issueDetailOptions(wsId, issueId),
    enabled: !listIssue,
    // Recover transient failures on focus without repeatedly fetching missing
    // issues. Hydrated queries stay fresh until invalidated (staleTime: Infinity).
    refetchOnWindowFocus: (query) =>
      !(query.state.error instanceof ApiError && query.state.error.status === 404),
  });

  return { issue: listIssue ?? detailIssue, isLoading };
}

export function IssueChip({
  issueId,
  fallbackLabel,
  children,
  className,
  selected = false,
}: IssueChipProps) {
  const wsId = useWorkspaceId();
  const { colorOf: statusColorOf, iconOf: statusIconOf } = useIssueStatuses(wsId);
  const { issue, isLoading } = useChipIssueQuery(issueId);
  const cls = className ? `${BASE_CLASS} ${className}` : BASE_CLASS;
  const identifierClass = selected
    ? "font-semibold text-foreground"
    : "font-medium text-muted-foreground";

  if (children !== undefined) {
    return <span className={cls}>{children}</span>;
  }

  if (!issue) {
    return (
      <span className={cls} data-awaiting-size={isLoading || undefined}>
        <span className={`min-w-0 truncate ${identifierClass}`}>
          {fallbackLabel ?? issueId.slice(0, 8)}
        </span>
      </span>
    );
  }

  return (
    <span className={cls}>
      <StatusIcon
        status={issue.status}
        category={issueStatusCategory(issue) ?? undefined}
        color={statusColorOf(issue.status)}
        icon={statusIconOf(issue.status)}
        className="h-3.5 w-3.5 shrink-0"
      />
      <span className={`${identifierClass} shrink-0`}>
        {issue.identifier}
      </span>
      <span className="min-w-0 truncate text-foreground">{issue.title}</span>
    </span>
  );
}

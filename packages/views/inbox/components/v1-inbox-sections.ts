import type { InboxItem } from "@multica/core/types";

export interface V1InboxPartition {
  /** All user-configured notifications not currently backed by a running/queued issue. */
  needsMe: InboxItem[];
  /** Issue-backed notifications whose issue currently has an active agent run. */
  working: InboxItem[];
}

/**
 * Splits visible Multica 1.0 Inbox items into `Needs me` and `Working` shelves.
 *
 * Strictly scoped to issues: non-issue notifications stay in `Needs me` per the
 * user's notification settings, and any issue-backed item automatically moves
 * into `Working` while an agent run is active and returns to `Needs me` once
 * the run stops or waits on the user.
 */
export function partitionV1InboxItems(
  items: readonly InboxItem[],
  activeIssueIds: ReadonlySet<string>,
): V1InboxPartition {
  const needsMe: InboxItem[] = [];
  const working: InboxItem[] = [];
  for (const item of items) {
    if (item.issue_id && activeIssueIds.has(item.issue_id)) {
      working.push(item);
    } else {
      needsMe.push(item);
    }
  }
  return { needsMe, working };
}

/**
 * Counts unread items waiting in `Needs me` (excluding active `Working` issues)
 * so the Inbox badge reflects items awaiting the user's attention.
 */
export function countV1NeedsMeUnread(
  items: readonly InboxItem[],
  activeIssueIds: ReadonlySet<string>,
): number {
  let count = 0;
  for (const item of items) {
    if (item.read === true) continue;
    if (item.issue_id && activeIssueIds.has(item.issue_id)) continue;
    count += 1;
  }
  return count;
}

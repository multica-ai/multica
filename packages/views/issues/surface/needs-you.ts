import { inboxRowTime, isInboxItemSnoozed } from "@multica/core/inbox/snooze";
import { buildIssueStatusCatalog, type IssueStatusCatalog } from "@multica/core/issue-statuses/queries";
import type { InboxItem, InboxItemType } from "@multica/core/types";

const BUILT_IN_STATUSES = buildIssueStatusCatalog(undefined);

/**
 * Interactive requests where an agent or workflow is explicitly blocked on
 * the signed-in viewer's answer or approval.
 */
const NEEDS_YOU_REQUEST_TYPES: ReadonlySet<InboxItemType> = new Set([
  "agent_question",
  "app_action_requested",
  "app_action_reminder",
  "app_connect_requested",
  "run_verification_required",
  "instruction_change_requested",
]);

/**
 * Direct reply cues where a teammate or agent explicitly asked the signed-in
 * viewer to respond or review.
 */
const NEEDS_YOU_REPLY_TYPES: ReadonlySet<InboxItemType> = new Set([
  "mentioned",
  "question_follow_up",
  "review_requested",
]);

export interface IssueNeedsYouSummary {
  id: string;
  type: InboxItemType;
  isRequest: boolean;
  title: string;
  body: string | null;
  count: number;
}

function parseTimestampMs(iso: string | null | undefined): number {
  if (!iso) return 0;
  const ms = Date.parse(iso);
  return Number.isNaN(ms) ? 0 : ms;
}

function askedSince(
  item: Pick<InboxItem, "created_at" | "snoozed_until" | "result_at">,
  now: number,
): number {
  return Math.max(inboxRowTime(item, now), parseTimestampMs(item.result_at));
}

function isSettled(
  item: Pick<InboxItem, "created_at" | "snoozed_until" | "settled_at" | "result_at">,
  now: number,
): boolean {
  return !!item.settled_at && parseTimestampMs(item.settled_at) >= askedSince(item, now);
}

/**
 * Per-issue slice of the workspace-wide inbox list answering whether this
 * issue currently needs the signed-in viewer's reply or decision.
 *
 * Mirrors Multica 1.0 Inbox settlement semantics (`v1-inbox-sections.ts`):
 *   - Reading an issue does NOT clear the cue; replying, answering, archiving,
 *     or snoozing does (the server stamps `settled_at` on reply/answer).
 *   - Already-read non-request mentions on done/closed issues are suppressed.
 *   - Open questions and approval requests take priority over plain mentions.
 *
 * Returns a flat, plain summary object (or null) so React Query's structural
 * sharing keeps row renders referentially stable when other issues update.
 */
export function selectIssueNeedsYou(
  items: readonly InboxItem[],
  issueId: string,
  categoryOf: IssueStatusCatalog["categoryOf"] = BUILT_IN_STATUSES.categoryOf,
  now = Date.now(),
): IssueNeedsYouSummary | null {
  let hasUnreadOnIssue = false;
  for (const item of items) {
    if (
      item.issue_id === issueId &&
      !item.archived &&
      !isInboxItemSnoozed(item, now) &&
      item.read !== true
    ) {
      hasUnreadOnIssue = true;
      break;
    }
  }

  let best: InboxItem | null = null;
  let bestIsRequest = false;
  let bestTime = -1;
  let count = 0;

  for (const item of items) {
    if (item.issue_id !== issueId) continue;
    if (item.archived || isInboxItemSnoozed(item, now)) continue;
    if (item.details?.squad_handoff === "true") continue;

    const isRequest = NEEDS_YOU_REQUEST_TYPES.has(item.type);
    const isReply = !isRequest && NEEDS_YOU_REPLY_TYPES.has(item.type);
    if (!isRequest && !isReply) continue;
    if (isSettled(item, now)) continue;

    if (!isRequest && !hasUnreadOnIssue && item.issue_status) {
      const category = categoryOf(item.issue_status);
      if (category === "done" || category === "closed") continue;
    }

    count += 1;
    const itemTime = inboxRowTime(item, now);
    if (
      !best ||
      (isRequest && !bestIsRequest) ||
      (isRequest === bestIsRequest && itemTime > bestTime)
    ) {
      best = item;
      bestIsRequest = isRequest;
      bestTime = itemTime;
    }
  }

  if (!best) return null;
  return {
    id: best.id,
    type: best.type,
    isRequest: bestIsRequest,
    title: best.title,
    body: best.body,
    count,
  };
}

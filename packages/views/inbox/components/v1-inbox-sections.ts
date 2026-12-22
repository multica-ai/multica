import type { V1InboxWorkingScope } from "@multica/core/navigation";
import type { InboxItem } from "@multica/core/types";
import type { IssueActivityState } from "../../issues/surface/activity";

export interface V1InboxPartition {
  /** All user-configured notifications not currently backed by a running/queued issue. */
  needsMe: InboxItem[];
  /** Issue-backed notifications whose issue currently has an active agent run. */
  working: InboxItem[];
}

export type V1InboxWorkingEntry =
  | {
      kind: "inbox";
      key: string;
      issueId: string;
      item: InboxItem;
      agentId?: string | null;
      status?: "running" | "queued";
      taskCreatedAt?: string;
    }
  | {
      kind: "issue";
      key: string;
      issueId: string;
      agentId: string | null;
      issueTitle?: string;
      issueIdentifier?: string;
      status: "running" | "queued";
      createdAt: string;
      /** `"mine"` for subscribed issues; `"workspace"` for unsubscribed team issues when workspace scope is enabled. */
      scope?: V1InboxWorkingScope;
    };

/**
 * Splits visible Multica 1.0 Inbox items into `Needs me` and `Working` shelves.
 *
 * Strictly scoped to issues: non-issue notifications stay in `Needs me` per the
 * user's notification settings, and any issue-backed item automatically moves
 * into `Working` while an agent run is active (running or queued) and returns
 * to `Needs me` once the run stops or waits on the user.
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

function primaryTaskOf(activity: IssueActivityState | undefined) {
  if (!activity) return undefined;
  return activity.runningTasks[0] ?? activity.queuedTasks[0];
}

function taskTimestampOf(activity: IssueActivityState | undefined): string {
  const task = primaryTaskOf(activity);
  if (!task) return "";
  return task.started_at ?? task.created_at ?? "";
}

/**
 * Builds the complete `Working` shelf entries for Multica 1.0 Inbox.
 *
 * Combines, in priority order:
 * 1. Live unarchived inbox items whose issue currently has an active run/queued task.
 * 2. Subscribed issues with active runs/queued tasks that have no live inbox item
 *    (for example, after `auto_archive_on_agent_trigger` archives the notification
 *    when the user replies and queues an agent, or when an agent is newly assigned).
 * 3. When `scope === "workspace"`, remaining accessible active issues across the
 *    workspace (excluding snoozed issues), tagged `scope: "workspace"` so the UI
 *    keeps personal items first and lightly separates workspace-other runs.
 */
export function buildV1WorkingEntries(input: {
  workingInboxItems: readonly InboxItem[];
  activityByIssueId: ReadonlyMap<string, IssueActivityState>;
  subscribedIssueIds: ReadonlySet<string>;
  snoozedIssueIds: ReadonlySet<string>;
  includeSubscribedActive: boolean;
  scope?: V1InboxWorkingScope;
}): V1InboxWorkingEntry[] {
  const {
    workingInboxItems,
    activityByIssueId,
    subscribedIssueIds,
    snoozedIssueIds,
    includeSubscribedActive,
    scope = "mine",
  } = input;

  const entries: V1InboxWorkingEntry[] = [];
  const seenIssueIds = new Set<string>();

  for (const item of workingInboxItems) {
    if (!item.issue_id) continue;
    seenIssueIds.add(item.issue_id);
    const activity = activityByIssueId.get(item.issue_id);
    const primaryTask = primaryTaskOf(activity);
    entries.push({
      kind: "inbox",
      key: item.issue_id,
      issueId: item.issue_id,
      item,
      agentId: primaryTask?.agent_id ?? null,
      status: activity ? (activity.isWorking ? "running" : "queued") : undefined,
      taskCreatedAt: taskTimestampOf(activity) || undefined,
    });
  }

  if (!includeSubscribedActive) {
    return entries;
  }

  if (scope === "mine" && subscribedIssueIds.size === 0) {
    return entries;
  }

  const mineExtraIssues: Array<Extract<V1InboxWorkingEntry, { kind: "issue" }>> = [];
  const workspaceExtraIssues: Array<Extract<V1InboxWorkingEntry, { kind: "issue" }>> = [];

  for (const [issueId, activity] of activityByIssueId) {
    if (seenIssueIds.has(issueId)) continue;
    if (snoozedIssueIds.has(issueId)) continue;
    const isSubscribed = subscribedIssueIds.has(issueId);
    if (!isSubscribed && scope !== "workspace") continue;
    const primaryTask = primaryTaskOf(activity);
    const entry: Extract<V1InboxWorkingEntry, { kind: "issue" }> = {
      kind: "issue",
      key: issueId,
      issueId,
      agentId: primaryTask?.agent_id ?? null,
      issueTitle: primaryTask?.issue_title,
      issueIdentifier: primaryTask?.issue_identifier,
      status: activity.isWorking ? "running" : "queued",
      createdAt: taskTimestampOf(activity),
      scope: isSubscribed ? "mine" : "workspace",
    };
    if (isSubscribed) {
      mineExtraIssues.push(entry);
    } else {
      workspaceExtraIssues.push(entry);
    }
  }

  const byNewest = (
    a: Extract<V1InboxWorkingEntry, { kind: "issue" }>,
    b: Extract<V1InboxWorkingEntry, { kind: "issue" }>,
  ) => Date.parse(b.createdAt) - Date.parse(a.createdAt);

  mineExtraIssues.sort(byNewest);
  workspaceExtraIssues.sort(byNewest);
  return [...entries, ...mineExtraIssues, ...workspaceExtraIssues];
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

/**
 * Counts total active issues shown in the Multica 1.0 Inbox `Working` shelf
 * (live active inbox items + subscribed or workspace-wide active non-snoozed
 * issues matching the user's `inboxWorkingScope`), keeping the outer sidebar
 * badge in exact sync with the Inbox Working shelf.
 */
export function countV1InboxWorking(input: {
  inboxItems: readonly InboxItem[];
  activeIssueIds: ReadonlySet<string>;
  subscribedIssueIds: ReadonlySet<string>;
  snoozedIssueIds: ReadonlySet<string>;
  scope?: V1InboxWorkingScope;
}): number {
  const {
    inboxItems,
    activeIssueIds,
    subscribedIssueIds,
    snoozedIssueIds,
    scope = "mine",
  } = input;
  if (activeIssueIds.size === 0) return 0;
  const seen = new Set<string>();
  for (const item of inboxItems) {
    if (item.issue_id && activeIssueIds.has(item.issue_id)) {
      seen.add(item.issue_id);
    }
  }
  for (const issueId of activeIssueIds) {
    if (snoozedIssueIds.has(issueId)) continue;
    if (scope === "workspace" || subscribedIssueIds.has(issueId)) {
      seen.add(issueId);
    }
  }
  return seen.size;
}

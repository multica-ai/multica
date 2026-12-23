import { inboxRowKey, nextInboxRow } from "@multica/core/inbox/open-row";
import type { V1InboxWorkingScope } from "@multica/core/navigation";
import type { InboxItem, IssueStatus } from "@multica/core/types";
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
      issueTitle?: string;
      issueIdentifier?: string;
      issueStatus?: IssueStatus | null;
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

/**
 * Computes the next notification to advance to in Multica 1.0 Inbox after
 * leaving `key` (archive, snooze, mark done, unsubscribe, or moving on from a
 * settled row).
 *
 * Keeps triage strictly inside `Needs me` so finishing a `Needs me` row — or
 * moving on after triggering an agent on it — never jumps into the bottom
 * `Working` shelf or pops open a collapsed shelf.
 */
export function nextV1InboxRow(
  rows: readonly InboxItem[],
  key: string,
  activeIssueIds: ReadonlySet<string>,
  leaving: (item: InboxItem) => boolean = () => false,
): InboxItem | null {
  return nextInboxRow(
    rows,
    key,
    (item) =>
      Boolean(item.issue_id && activeIssueIds.has(item.issue_id)) ||
      leaving(item),
  );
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

function parseTimestampMs(raw: string): number {
  const parsed = Date.parse(raw);
  return Number.isNaN(parsed) ? 0 : parsed;
}

function entrySortTime(entry: V1InboxWorkingEntry): number {
  const raw =
    entry.kind === "inbox"
      ? (entry.taskCreatedAt ?? entry.item.created_at)
      : entry.createdAt;
  return parseTimestampMs(raw);
}

function compareWorkingEntriesNewestFirst(
  a: V1InboxWorkingEntry,
  b: V1InboxWorkingEntry,
): number {
  const diff = entrySortTime(b) - entrySortTime(a);
  if (diff !== 0) return diff;
  return a.issueId.localeCompare(b.issueId);
}

/**
 * Orders inbox-backed `Working` notifications in the exact active-task recency
 * order displayed by the `Working` shelf (`buildV1WorkingEntries`), so
 * advancing under `agent = running` follows on-screen order across both
 * `IssueInboxBar` and `InboxPage` list menus.
 */
export function orderV1WorkingInboxItems(
  items: readonly InboxItem[],
  activityByIssueId: ReadonlyMap<string, IssueActivityState>,
): InboxItem[] {
  const timestampOf = (item: InboxItem): number => {
    const raw =
      (item.issue_id ? taskTimestampOf(activityByIssueId.get(item.issue_id)) : "") ||
      item.created_at;
    return parseTimestampMs(raw);
  };
  return [...items].sort((a, b) => {
    const diff = timestampOf(b) - timestampOf(a);
    if (diff !== 0) return diff;
    return inboxRowKey(a).localeCompare(inboxRowKey(b));
  });
}

/**
 * Computes the next actionable notification to advance to in Multica 1.0 Inbox
 * while filtered to `agent = running`: follows the `Working` shelf's active-task
 * recency order and steps only across actionable inbox notifications (skipping
 * subscribed-only running issues that have no inbox notification).
 */
export function nextV1WorkingInboxRow(
  rows: readonly InboxItem[],
  key: string,
  activityByIssueId: ReadonlyMap<string, IssueActivityState>,
  leaving: (item: InboxItem) => boolean = () => false,
): InboxItem | null {
  const activeWorking = orderV1WorkingInboxItems(
    rows.filter((item) => Boolean(item.issue_id && activityByIssueId.has(item.issue_id))),
    activityByIssueId,
  );
  if (activeWorking.some((item) => inboxRowKey(item) === key)) {
    return nextInboxRow(activeWorking, key, leaving);
  }
  return activeWorking.find((item) => inboxRowKey(item) !== key && !leaving(item)) ?? null;
}

/**
 * Builds the complete `Working` shelf entries for Multica 1.0 Inbox.
 *
 * Combines:
 * 1. Personal active issues — both live unarchived inbox items and subscribed
 *    issues without a live inbox item (e.g. after `auto_archive_on_agent_trigger`),
 *    sorted uniformly by active task recency so auto-archive settings never
 *    split or reorder personal running tasks.
 * 2. When `scope === "workspace"`, remaining accessible active issues across the
 *    workspace (excluding snoozed issues), tagged `scope: "workspace"` and
 *    sorted newest-first below personal items.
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

  const mineEntries: V1InboxWorkingEntry[] = [];
  const seenIssueIds = new Set<string>();

  for (const item of workingInboxItems) {
    if (!item.issue_id || seenIssueIds.has(item.issue_id)) continue;
    seenIssueIds.add(item.issue_id);
    const activity = activityByIssueId.get(item.issue_id);
    const primaryTask = primaryTaskOf(activity);
    mineEntries.push({
      kind: "inbox",
      key: item.issue_id,
      issueId: item.issue_id,
      item,
      agentId: primaryTask?.agent_id ?? null,
      issueTitle: item.issue_title ?? primaryTask?.issue_title ?? item.title,
      issueIdentifier:
        item.issue_identifier ??
        item.details?.issue_identifier ??
        primaryTask?.issue_identifier,
      issueStatus: item.issue_status ?? null,
      status: activity ? (activity.isWorking ? "running" : "queued") : undefined,
      taskCreatedAt: taskTimestampOf(activity) || undefined,
    });
  }

  const workspaceExtraIssues: Array<Extract<V1InboxWorkingEntry, { kind: "issue" }>> = [];

  if (includeSubscribedActive && (scope === "workspace" || subscribedIssueIds.size > 0)) {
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
        mineEntries.push(entry);
      } else {
        workspaceExtraIssues.push(entry);
      }
    }
  }

  mineEntries.sort(compareWorkingEntriesNewestFirst);
  workspaceExtraIssues.sort(compareWorkingEntriesNewestFirst);
  return [...mineEntries, ...workspaceExtraIssues];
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

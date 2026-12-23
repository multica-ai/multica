import { inboxRowKey, nextInboxRow } from "@multica/core/inbox/open-row";
import { isInboxItemSnoozed } from "@multica/core/inbox/snooze";
import type { V1InboxWorkingScope } from "@multica/core/navigation";
import type {
  AppRequest,
  InboxItem,
  IssueStatus,
  IssueWaitingSummaryRow,
} from "@multica/core/types";
import type { IssueActivityState } from "../../issues/surface/activity";

export type V1InboxWorkingStatus = "running" | "queued" | "waiting";

export interface V1InboxPartition {
  /** All user-configured notifications not currently backed by an in-flight working/waiting issue. */
  needsMe: InboxItem[];
  /** Issue-backed notifications whose issue currently has an active agent run or continuation wait. */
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
      status?: V1InboxWorkingStatus;
      taskCreatedAt?: string;
      waitingWakeup?: IssueWaitingSummaryRow | null;
    }
  | {
      kind: "issue";
      key: string;
      issueId: string;
      agentId: string | null;
      issueTitle?: string;
      issueIdentifier?: string;
      issueStatus?: IssueStatus | null;
      status: V1InboxWorkingStatus;
      createdAt: string;
      waitingWakeup?: IssueWaitingSummaryRow | null;
      /** `"mine"` for subscribed issues; `"workspace"` for unsubscribed team issues when workspace scope is enabled. */
      scope?: V1InboxWorkingScope;
    };

/**
 * Notification types where an agent is explicitly waiting on human input or
 * confirmation. Even if an agent run is still finishing its turn or another
 * run/wakeup is active on the same issue, these belong in `Needs me` rather
 * than `Working` so the user never sees a "Waiting for your ..." item hidden
 * inside the `Working` shelf.
 */
export const V1_APP_ACTION_INBOX_TYPES: ReadonlySet<InboxItem["type"]> = new Set([
  "app_action_requested",
  "app_action_reminder",
  "app_connect_requested",
]);

export const V1_ACTION_REQUIRED_INBOX_TYPES: ReadonlySet<InboxItem["type"]> = new Set([
  "agent_question",
  ...V1_APP_ACTION_INBOX_TYPES,
]);

export function isV1AppActionInboxItem(
  item: Pick<InboxItem, "type">,
): boolean {
  return V1_APP_ACTION_INBOX_TYPES.has(item.type);
}

export function isV1ActionRequiredInboxItem(
  item: Pick<InboxItem, "type">,
): boolean {
  return V1_ACTION_REQUIRED_INBOX_TYPES.has(item.type);
}

/**
 * Direct human-attention notifications that must stay in `Needs me` when an
 * issue is only passively waiting on a continuation wakeup (no running/queued
 * task), so a teammate's comment or explicit `@mention` is never swallowed by
 * a background PR/timer wait. Independent of `read` state so clicking the row
 * to read it never teleports it into `Working`.
 */
export function isV1WaitingHeldInboxItem(
  item: Pick<InboxItem, "type" | "actor_type">,
): boolean {
  return (
    item.type === "mentioned" ||
    (item.actor_type === "member" && item.type === "new_comment")
  );
}

/**
 * Collects issue IDs that are waiting-only (in `waitingIssueIds` and NOT in
 * `activeIssueIds`) and currently hold a live (unarchived, non-snoozed)
 * mention or member comment, keeping them in `Needs me` instead of `Working`.
 */
export function collectV1WaitingHeldIssueIds(
  items: readonly Pick<
    InboxItem,
    "issue_id" | "type" | "actor_type" | "archived" | "snoozed_until"
  >[],
  activeIssueIds: ReadonlySet<string>,
  waitingIssueIds?: ReadonlySet<string>,
  now = Date.now(),
): Set<string> {
  const ids = new Set<string>();
  if (!waitingIssueIds || waitingIssueIds.size === 0) return ids;
  for (const item of items) {
    if (!item.issue_id || item.archived) continue;
    if (activeIssueIds.has(item.issue_id)) continue;
    if (!waitingIssueIds.has(item.issue_id)) continue;
    if (isInboxItemSnoozed(item, now)) continue;
    if (isV1WaitingHeldInboxItem(item)) {
      ids.add(item.issue_id);
    }
  }
  return ids;
}

/** Combines actively running/queued issue IDs with active continuation-waiting issue IDs. */
export function combineV1WorkingIssueIds(
  activeIssueIds: ReadonlySet<string>,
  waitingIssueIds?: ReadonlySet<string>,
): ReadonlySet<string> {
  if (!waitingIssueIds || waitingIssueIds.size === 0) return activeIssueIds;
  if (activeIssueIds.size === 0) return waitingIssueIds;
  const combined = new Set<string>(activeIssueIds);
  for (const issueId of waitingIssueIds) {
    combined.add(issueId);
  }
  return combined;
}

/** Combines action-required issue IDs with waiting-only human-held issue IDs. */
export function combineV1NeedsMeHeldIssueIds(
  actionRequiredIssueIds?: ReadonlySet<string>,
  waitingHeldIssueIds?: ReadonlySet<string>,
): ReadonlySet<string> | undefined {
  if (!waitingHeldIssueIds || waitingHeldIssueIds.size === 0) {
    return actionRequiredIssueIds;
  }
  if (!actionRequiredIssueIds || actionRequiredIssueIds.size === 0) {
    return waitingHeldIssueIds;
  }
  const combined = new Set<string>(actionRequiredIssueIds);
  for (const issueId of waitingHeldIssueIds) {
    combined.add(issueId);
  }
  return combined;
}

export interface CollectV1ActionRequiredOptions {
  /**
   * Caller's live pending Connected Apps requests from `myPendingAppRequestsOptions`.
   * - When provided (loaded array), app-request prompts are judged strictly by
   *   whether the issue still has a decidable `pending` request here — so
   *   approving/rejecting/expiring a request immediately allows the issue to
   *   return to `Working` even when the user keeps old inbox notifications
   *   unarchived.
   * - When omitted (`undefined`), falls back to checking live unarchived
   *   `V1_APP_ACTION_INBOX_TYPES` notifications (e.g. while loading).
   */
  pendingAppRequests?: readonly Pick<
    AppRequest,
    "issue_id" | "status" | "can_decide"
  >[];
  now?: number;
}

/**
 * Collects issue IDs that currently hold at least one live (unarchived,
 * non-snoozed) action-required prompt for the viewer:
 * - Any unarchived, non-snoozed `agent_question` notification;
 * - Any live issue that still has a decidable `pending` Connected Apps request
 *   (or, while `pendingAppRequests` is omitted/loading, an unarchived
 *   `V1_APP_ACTION_INBOX_TYPES` notification).
 *
 * Always a subset of issues that have at least one live (unarchived,
 * non-snoozed) inbox notification so `Needs me` and `Working` counts stay in
 * 1:1 sync across list, sidebar, and triage advancement.
 */
export function collectV1ActionRequiredIssueIds(
  items: readonly Pick<InboxItem, "issue_id" | "type" | "archived" | "snoozed_until">[],
  optionsOrNow?: CollectV1ActionRequiredOptions | number,
): Set<string> {
  const options: CollectV1ActionRequiredOptions =
    typeof optionsOrNow === "number" ? { now: optionsOrNow } : (optionsOrNow ?? {});
  const now = options.now ?? Date.now();
  const { pendingAppRequests } = options;
  const liveIssueIds = new Set<string>();
  const ids = new Set<string>();

  for (const item of items) {
    if (!item.issue_id || item.archived) continue;
    if (isInboxItemSnoozed(item, now)) continue;
    liveIssueIds.add(item.issue_id);
    if (item.type === "agent_question") {
      ids.add(item.issue_id);
    } else if (pendingAppRequests === undefined && isV1AppActionInboxItem(item)) {
      ids.add(item.issue_id);
    }
  }

  if (pendingAppRequests) {
    for (const req of pendingAppRequests) {
      if (!req.issue_id) continue;
      if (req.status !== "pending") continue;
      if (req.can_decide === false) continue;
      if (liveIssueIds.has(req.issue_id)) {
        ids.add(req.issue_id);
      }
    }
  }

  return ids;
}

export function isV1WorkingInboxItem(
  item: Pick<InboxItem, "issue_id" | "type">,
  activeIssueIds: ReadonlySet<string>,
  actionRequiredIssueIds?: ReadonlySet<string>,
): boolean {
  if (!item.issue_id || !activeIssueIds.has(item.issue_id)) return false;
  if (actionRequiredIssueIds !== undefined) {
    return !actionRequiredIssueIds.has(item.issue_id);
  }
  return !isV1ActionRequiredInboxItem(item);
}

/**
 * Splits visible Multica 1.0 Inbox items into `Needs me` and `Working` shelves.
 *
 * Strictly scoped to issues: non-issue notifications stay in `Needs me` per the
 * user's notification settings, and any issue-backed item automatically moves
 * into `Working` while an agent run is active (running or queued) — unless the
 * issue still holds a live human-input prompt (`V1_ACTION_REQUIRED_INBOX_TYPES`
 * or `actionRequiredIssueIds`), in which case `Needs me` takes precedence.
 */
export function partitionV1InboxItems(
  items: readonly InboxItem[],
  activeIssueIds: ReadonlySet<string>,
  actionRequiredIssueIds?: ReadonlySet<string>,
): V1InboxPartition {
  const needsMe: InboxItem[] = [];
  const working: InboxItem[] = [];
  for (const item of items) {
    if (isV1WorkingInboxItem(item, activeIssueIds, actionRequiredIssueIds)) {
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
  actionRequiredIssueIds?: ReadonlySet<string>,
): InboxItem | null {
  return nextInboxRow(
    rows,
    key,
    (item) =>
      isV1WorkingInboxItem(item, activeIssueIds, actionRequiredIssueIds) ||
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

function entryTier(entry: V1InboxWorkingEntry): number {
  return entry.status === "waiting" ? 1 : 0;
}

function compareWorkingEntriesNewestFirst(
  a: V1InboxWorkingEntry,
  b: V1InboxWorkingEntry,
): number {
  const tierDiff = entryTier(a) - entryTier(b);
  if (tierDiff !== 0) return tierDiff;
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
  actionRequiredIssueIds?: ReadonlySet<string>,
): InboxItem | null {
  const activeIssueIds = new Set(activityByIssueId.keys());
  const activeActionRequired = rows.filter(
    (item) =>
      Boolean(item.issue_id && activeIssueIds.has(item.issue_id)) &&
      !isV1WorkingInboxItem(item, activeIssueIds, actionRequiredIssueIds),
  );
  const activeWorking = orderV1WorkingInboxItems(
    rows.filter((item) =>
      isV1WorkingInboxItem(item, activeIssueIds, actionRequiredIssueIds),
    ),
    activityByIssueId,
  );
  const ordered = [...activeActionRequired, ...activeWorking];
  if (ordered.some((item) => inboxRowKey(item) === key)) {
    return nextInboxRow(ordered, key, leaving);
  }
  return ordered.find((item) => inboxRowKey(item) !== key && !leaving(item)) ?? null;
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
 *
 * Issues already surfaced in `Needs me` (`excludedIssueIds`) and action-required
 * notifications (`V1_ACTION_REQUIRED_INBOX_TYPES`) are excluded so an issue
 * awaiting human input never duplicates into `Working`.
 */
export function buildV1WorkingEntries(input: {
  workingInboxItems: readonly InboxItem[];
  activityByIssueId: ReadonlyMap<string, IssueActivityState>;
  waitingByIssueId?: ReadonlyMap<string, IssueWaitingSummaryRow>;
  subscribedIssueIds: ReadonlySet<string>;
  snoozedIssueIds: ReadonlySet<string>;
  excludedIssueIds?: ReadonlySet<string>;
  includeSubscribedActive: boolean;
  scope?: V1InboxWorkingScope;
}): V1InboxWorkingEntry[] {
  const {
    workingInboxItems,
    activityByIssueId,
    waitingByIssueId,
    subscribedIssueIds,
    snoozedIssueIds,
    excludedIssueIds,
    includeSubscribedActive,
    scope = "mine",
  } = input;

  const mineEntries: V1InboxWorkingEntry[] = [];
  const seenIssueIds = new Set<string>();
  const excluded = new Set(excludedIssueIds);

  for (const item of workingInboxItems) {
    if (!item.issue_id || seenIssueIds.has(item.issue_id)) continue;
    if (excludedIssueIds === undefined && isV1ActionRequiredInboxItem(item)) {
      excluded.add(item.issue_id);
      continue;
    }
    if (excluded.has(item.issue_id)) continue;
    seenIssueIds.add(item.issue_id);
    const activity = activityByIssueId.get(item.issue_id);
    const primaryTask = primaryTaskOf(activity);
    const waitingWakeup = activity ? null : (waitingByIssueId?.get(item.issue_id) ?? null);
    mineEntries.push({
      kind: "inbox",
      key: item.issue_id,
      issueId: item.issue_id,
      item,
      agentId: primaryTask?.agent_id ?? (waitingWakeup?.agent_id || null),
      issueTitle:
        item.issue_title ??
        primaryTask?.issue_title ??
        waitingWakeup?.issue_title ??
        item.title,
      issueIdentifier:
        item.issue_identifier ??
        item.details?.issue_identifier ??
        primaryTask?.issue_identifier ??
        waitingWakeup?.issue_identifier ??
        undefined,
      issueStatus: item.issue_status ?? waitingWakeup?.issue_status ?? null,
      status: activity
        ? activity.isWorking
          ? "running"
          : "queued"
        : waitingWakeup
          ? "waiting"
          : undefined,
      taskCreatedAt:
        taskTimestampOf(activity) || waitingWakeup?.created_at || undefined,
      waitingWakeup,
    });
  }

  const workspaceExtraIssues: Array<Extract<V1InboxWorkingEntry, { kind: "issue" }>> = [];

  if (includeSubscribedActive && (scope === "workspace" || subscribedIssueIds.size > 0)) {
    for (const [issueId, activity] of activityByIssueId) {
      if (seenIssueIds.has(issueId)) continue;
      if (excluded.has(issueId)) continue;
      if (snoozedIssueIds.has(issueId)) continue;
      const isSubscribed = subscribedIssueIds.has(issueId);
      if (!isSubscribed && scope !== "workspace") continue;
      seenIssueIds.add(issueId);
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

    if (waitingByIssueId && waitingByIssueId.size > 0) {
      for (const [issueId, waitingWakeup] of waitingByIssueId) {
        if (seenIssueIds.has(issueId)) continue;
        if (excluded.has(issueId)) continue;
        if (snoozedIssueIds.has(issueId)) continue;
        const isSubscribed = subscribedIssueIds.has(issueId);
        if (!isSubscribed && scope !== "workspace") continue;
        seenIssueIds.add(issueId);
        const entry: Extract<V1InboxWorkingEntry, { kind: "issue" }> = {
          kind: "issue",
          key: issueId,
          issueId,
          agentId: waitingWakeup.agent_id || null,
          issueTitle: waitingWakeup.issue_title ?? undefined,
          issueIdentifier: waitingWakeup.issue_identifier ?? undefined,
          issueStatus: waitingWakeup.issue_status ?? null,
          status: "waiting",
          createdAt: waitingWakeup.created_at ?? "",
          waitingWakeup,
          scope: isSubscribed ? "mine" : "workspace",
        };
        if (isSubscribed) {
          mineEntries.push(entry);
        } else {
          workspaceExtraIssues.push(entry);
        }
      }
    }
  }

  mineEntries.sort(compareWorkingEntriesNewestFirst);
  workspaceExtraIssues.sort(compareWorkingEntriesNewestFirst);
  return [...mineEntries, ...workspaceExtraIssues];
}

/**
 * Counts unread items waiting in `Needs me` (excluding active `Working` issues,
 * while retaining unread action-required prompts that stay in `Needs me`)
 * so the Inbox badge reflects items awaiting the user's attention.
 */
export function countV1NeedsMeUnread(
  items: readonly InboxItem[],
  activeIssueIds: ReadonlySet<string>,
  actionRequiredIssueIds?: ReadonlySet<string>,
): number {
  let count = 0;
  for (const item of items) {
    if (item.read === true) continue;
    if (isV1WorkingInboxItem(item, activeIssueIds, actionRequiredIssueIds)) continue;
    count += 1;
  }
  return count;
}

export interface V1InboxWorkingBreakdown {
  total: number;
  running: number;
  waiting: number;
}

/**
 * Counts active running/queued and waiting-only continuation issues shown in
 * the Multica 1.0 Inbox `Working` shelf, keeping the outer sidebar badge and
 * breakdown tooltip in exact sync with the Inbox Working shelf.
 */
export function countV1InboxWorkingBreakdown(input: {
  inboxItems: readonly InboxItem[];
  activeIssueIds: ReadonlySet<string>;
  waitingIssueIds?: ReadonlySet<string>;
  subscribedIssueIds: ReadonlySet<string>;
  snoozedIssueIds: ReadonlySet<string>;
  actionRequiredIssueIds?: ReadonlySet<string>;
  scope?: V1InboxWorkingScope;
}): V1InboxWorkingBreakdown {
  const {
    inboxItems,
    activeIssueIds,
    waitingIssueIds,
    subscribedIssueIds,
    snoozedIssueIds,
    actionRequiredIssueIds,
    scope = "mine",
  } = input;
  const hasWaiting = Boolean(waitingIssueIds && waitingIssueIds.size > 0);
  if (activeIssueIds.size === 0 && !hasWaiting) {
    return { total: 0, running: 0, waiting: 0 };
  }
  const heldInNeedsMe = new Set(actionRequiredIssueIds);
  const runningSeen = new Set<string>();
  const waitingSeen = new Set<string>();
  for (const item of inboxItems) {
    if (!item.issue_id) continue;
    const held =
      actionRequiredIssueIds !== undefined
        ? heldInNeedsMe.has(item.issue_id)
        : isV1ActionRequiredInboxItem(item) ||
          (!activeIssueIds.has(item.issue_id) &&
            Boolean(waitingIssueIds?.has(item.issue_id)) &&
            isV1WaitingHeldInboxItem(item));
    if (held) {
      heldInNeedsMe.add(item.issue_id);
      continue;
    }
    if (activeIssueIds.has(item.issue_id)) {
      runningSeen.add(item.issue_id);
    } else if (waitingIssueIds?.has(item.issue_id)) {
      waitingSeen.add(item.issue_id);
    }
  }
  for (const issueId of activeIssueIds) {
    if (heldInNeedsMe.has(issueId)) continue;
    if (snoozedIssueIds.has(issueId)) continue;
    if (scope === "workspace" || subscribedIssueIds.has(issueId)) {
      runningSeen.add(issueId);
      waitingSeen.delete(issueId);
    }
  }
  if (waitingIssueIds) {
    for (const issueId of waitingIssueIds) {
      if (runningSeen.has(issueId)) continue;
      if (heldInNeedsMe.has(issueId)) continue;
      if (snoozedIssueIds.has(issueId)) continue;
      if (scope === "workspace" || subscribedIssueIds.has(issueId)) {
        waitingSeen.add(issueId);
      }
    }
  }
  return {
    total: runningSeen.size + waitingSeen.size,
    running: runningSeen.size,
    waiting: waitingSeen.size,
  };
}

/**
 * Counts total active issues shown in the Multica 1.0 Inbox `Working` shelf
 * (live active/waiting non-held inbox items + subscribed or workspace-wide
 * active/waiting non-snoozed issues matching the user's `inboxWorkingScope`),
 * keeping the outer sidebar badge in exact sync with the Inbox Working shelf.
 */
export function countV1InboxWorking(input: {
  inboxItems: readonly InboxItem[];
  activeIssueIds: ReadonlySet<string>;
  waitingIssueIds?: ReadonlySet<string>;
  subscribedIssueIds: ReadonlySet<string>;
  snoozedIssueIds: ReadonlySet<string>;
  actionRequiredIssueIds?: ReadonlySet<string>;
  scope?: V1InboxWorkingScope;
}): number {
  return countV1InboxWorkingBreakdown(input).total;
}

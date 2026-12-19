import { inboxRowKey, nextInboxRow } from "@multica/core/inbox/open-row";
import type { OpenInboxRowSection } from "@multica/core/inbox/selection-store";
import { inboxRowTime, inboxSnoozeReturnedAt, isInboxItemSnoozed } from "@multica/core/inbox/snooze";
import { buildIssueStatusCatalog, type IssueStatusCatalog } from "@multica/core/issue-statuses/queries";
import type { V1InboxWorkingScope } from "@multica/core/navigation";
import type {
  AppRequest,
  InboxItem,
  InboxItemType,
  IssueStatus,
  IssueWaitingSummaryRow,
} from "@multica/core/types";
import type { IssueActivityState } from "../../issues/surface/activity";

export type V1InboxWorkingStatus = "running" | "queued";

const NO_ISSUE_IDS: ReadonlySet<string> = new Set();
const BUILT_IN_STATUSES = buildIssueStatusCatalog(undefined);

/**
 * Where a notification shows in the Multica 1.0 Inbox. An issue is in exactly
 * one place, the first of these that applies:
 *
 * 1. `needs_me`: it holds something only the viewer can settle. It stays until
 *    they do, whatever else runs or waits on the issue.
 * 2. `updates`: an unread result or a read follow-up on a finished issue.
 * 3. `working`: an agent runs or is queued on it.
 * 4. `waiting`: an agent stopped until something happens and starts again by
 *    itself. The Waiting tab lists it (`buildV1WaitingEntries`).
 * 5. `updates` again: everything else is news, read or not.
 */
export type V1InboxSection = "needs_me" | "updates" | "working" | "waiting";

/** A question or app request still to be answered, or anything else to act on. */
type V1InboxAsk = "request" | "follow_up";

export interface V1InboxPlacement {
  /** Issues with a running or queued agent. */
  activeIssueIds: ReadonlySet<string>;
  /** Issues whose agent waits for something. */
  waitingIssueIds: ReadonlySet<string>;
  /** Issues holding something only the viewer can settle. */
  needsMeIssueIds: ReadonlySet<string>;
  /** The notifications those issues are in Needs me for, by id. */
  asks: ReadonlyMap<string, V1InboxAsk>;
  /** Issues held in Needs me or Updates even while an agent runs or waits. */
  heldIssueIds: ReadonlySet<string>;
  /** Issues with a live (unarchived, non-snoozed) notification. */
  liveIssueIds: ReadonlySet<string>;
  /** How many live questions to the viewer each issue has, set aside or not. */
  questionCounts: ReadonlyMap<string, number>;
  openRow?: OpenInboxRowSection | null;
}

export interface V1InboxPartition {
  needsMe: InboxItem[];
  updates: InboxItem[];
  /** Notifications whose issue has an active agent run and nothing for the viewer. */
  working: InboxItem[];
}

/** An issue on the Waiting tab, with the wait its row names. */
export type V1InboxWaitingEntry = IssueWaitingSummaryRow & {
  /** The issue's live notification, whose actions the row offers. */
  item: InboxItem | null;
};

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
      /** `"mine"` for subscribed issues; `"workspace"` for unsubscribed team issues when workspace scope is enabled. */
      scope?: V1InboxWorkingScope;
    };

/**
 * What each notification type is to its recipient: something they have to do
 * (`ask`), or something to know (`news`). Every type has to be listed, so a new
 * one gets a decision instead of a default.
 */
const V1_INBOX_ITEM_KIND: Record<InboxItemType, "ask" | "news"> = {
  // An agent stopped until the viewer answers.
  agent_question: "ask",
  app_action_requested: "ask",
  app_action_reminder: "ask",
  app_connect_requested: "ask",
  // A running agent asks the viewer something. One that only informs them has
  // the severity "info" and is news (`isV1NeedsMeInboxItem`).
  telepathy: "ask",
  // Someone called the viewer by name.
  mentioned: "ask",
  doc_mentioned: "ask",
  // It stays broken until someone steps in.
  task_failed: "ask",
  quick_create_failed: "ask",
  quick_create_unconfirmed: "ask",
  autopilot_paused: "ask",
  autopilot_quota_exceeded: "ask",
  app_tool_calls_quota_exceeded: "ask",
  // The issue is the viewer's own, and it is their turn.
  question_follow_up: "ask",
  issue_assigned: "ask",
  children_done: "ask",
  blockers_done: "ask",
  issue_snoozed: "ask",
  review_requested: "ask",
  agent_blocked: "ask",

  new_comment: "news",
  doc_comment: "news",
  issue_subscribed: "news",
  issue_created: "news",
  unassigned: "news",
  assignee_changed: "news",
  status_changed: "news",
  priority_changed: "news",
  start_date_changed: "news",
  due_date_changed: "news",
  reaction_added: "news",
  task_completed: "news",
  agent_completed: "news",
  quick_create_done: "news",
  project_owner_joined: "news",
  app_action_result: "news",
};

const V1_APP_ACTION_INBOX_TYPES: ReadonlySet<InboxItemType> = new Set([
  "app_action_requested",
  "app_action_reminder",
  "app_connect_requested",
]);

type ClassifiedItem = Pick<
  InboxItem,
  "type" | "severity" | "details" | "created_at" | "snoozed_until"
>;

/**
 * Whether the viewer has to act on this notification. An agent handoff they
 * follow live (`squad_handoffs`) is progress whatever its type, and an issue
 * back from a snooze is one they asked to be reminded of.
 */
export function isV1NeedsMeInboxItem(item: ClassifiedItem, now = Date.now()): boolean {
  if (item.details?.squad_handoff === "true") return false;
  if (inboxSnoozeReturnedAt(item, now) !== null) return true;
  if (item.type === "telepathy") return isTelepathyAsk(item);
  // A newer server can send a type this client does not know.
  const kind: "ask" | "news" | undefined = V1_INBOX_ITEM_KIND[item.type];
  return kind ? kind === "ask" : item.severity === "action_required";
}

/** Whether a running agent asked the viewer something, instead of telling them. */
function isTelepathyAsk(item: Pick<InboxItem, "type" | "severity">): boolean {
  return item.type === "telepathy" && item.severity === "action_required";
}

/**
 * Whether this is a finished answer: an agent's report on what someone asked, or
 * a person's comment. Not a live handoff, and not a report whose request still
 * waits for something such as CI (`request_waiting`): that one is where the
 * work stands, and the issue belongs to Waiting.
 */
export function isV1ResultInboxItem(item: Pick<InboxItem, "type" | "details">): boolean {
  return (
    item.type === "new_comment" &&
    item.details?.squad_handoff !== "true" &&
    item.details?.request_waiting !== "true"
  );
}

export interface V1InboxPlacementInput {
  /** The viewer's notifications, not deduplicated: an older one can still need them. */
  items: readonly InboxItem[];
  /** Resolves custom statuses in the active workspace. */
  categoryOf?: IssueStatusCatalog["categoryOf"];
  activityByIssueId: ReadonlyMap<string, IssueActivityState>;
  waitingIssueIds?: ReadonlySet<string>;
  /**
   * The caller's pending Connected Apps requests (`myPendingAppRequestsOptions`).
   * Once loaded they decide alone whether an app request still needs the viewer:
   * a decided or expired one does not, even with its notification unarchived.
   * While `undefined`, the live notifications stand in for them.
   */
  pendingAppRequests?: readonly Pick<AppRequest, "id" | "issue_id" | "status" | "can_decide">[];
  /** The open row, which stays in the section it was opened in. */
  openRow?: OpenInboxRowSection | null;
  now?: number;
}

/** Works out what every issue's notifications hold for the viewer (`placeV1InboxItem`). */
export function buildV1InboxPlacement({
  items,
  categoryOf = BUILT_IN_STATUSES.categoryOf,
  activityByIssueId,
  waitingIssueIds = NO_ISSUE_IDS,
  pendingAppRequests,
  openRow = null,
  now = Date.now(),
}: V1InboxPlacementInput): V1InboxPlacement {
  const liveIssueIds = new Set<string>();
  const needsMeIssueIds = new Set<string>();
  const heldUpdates = new Set<string>();
  const asks = new Map<string, V1InboxAsk>();
  const questionCounts = new Map<string, number>();
  const openAppRequests = (pendingAppRequests ?? []).filter(
    (request) => request.status === "pending" && request.can_decide !== false,
  );
  const openAppRequestIds = new Set(openAppRequests.map((request) => request.id));

  // A row can show an older mention while its newest comment is still unread.
  // Decide whether it can leave Needs me across the whole live group.
  const unreadIssueIds = new Set<string>();
  const live = items.filter((item) => !item.archived && !isInboxItemSnoozed(item, now));
  for (const item of live) {
    if (item.issue_id && item.read !== true) unreadIssueIds.add(item.issue_id);
  }

  for (const item of live) {
    if (!item.issue_id) continue;
    liveIssueIds.add(item.issue_id);
    const isAppRequest = V1_APP_ACTION_INBOX_TYPES.has(item.type);
    if (isAppRequest && pendingAppRequests) {
      if (openAppRequestIds.has(item.details?.request_id ?? "")) asks.set(item.id, "request");
      continue;
    }
    // A request still to be answered survives a new run: answering one question
    // starts a run too, and says nothing about the others. The viewer sets a
    // question aside by commenting to put an agent to work, which only the server
    // can tell apart. A dismissed card is an ordinary personal follow-up.
    const isQuestion = item.type === "agent_question";
    // A Telepathy ask comes from a run that is still going and waiting for the
    // reply, so putting another agent to work leaves it where it is.
    const isRequest = isAppRequest || isQuestion || isTelepathyAsk(item);
    if (isQuestion) {
      if (item.details?.squad_handoff !== "true") {
        questionCounts.set(item.issue_id, (questionCounts.get(item.issue_id) ?? 0) + 1);
      }
      if (isSettled(item, now)) continue;
    } else if (!isRequest && askedAgain(item, activityByIssueId.get(item.issue_id), now)) {
      continue;
    }
    if (isV1NeedsMeInboxItem(item, now)) {
      // Opening a row marks it read. Keep it in place until the viewer leaves.
      const stillOpen = openRow?.section === "needs_me" && openRow.key === item.issue_id;
      if (!isRequest && !stillOpen && !unreadIssueIds.has(item.issue_id) && item.issue_status) {
        const category = categoryOf(item.issue_status);
        if (category === "done" || category === "closed") {
          heldUpdates.add(item.issue_id);
          continue;
        }
      }
      needsMeIssueIds.add(item.issue_id);
      asks.set(item.id, isRequest ? "request" : "follow_up");
    } else if (isV1ResultInboxItem(item) || item.type === "telepathy") {
      // Telepathy always comes from a run that is still going, so its news would
      // otherwise stay out of sight in Working.
      const stillOpen = openRow?.section === "updates" && openRow.key === item.issue_id;
      if (item.read !== true || stillOpen) heldUpdates.add(item.issue_id);
    }
  }
  for (const request of openAppRequests) {
    // Without a notification there is no row to show it on.
    if (request.issue_id && liveIssueIds.has(request.issue_id)) needsMeIssueIds.add(request.issue_id);
  }

  return {
    activeIssueIds: new Set(activityByIssueId.keys()),
    waitingIssueIds,
    needsMeIssueIds,
    asks,
    heldIssueIds: new Set([...needsMeIssueIds, ...heldUpdates]),
    liveIssueIds,
    questionCounts,
    openRow,
  };
}

/** From when a row asks what it asks: its arrival, its return from a snooze, or when it became a result. */
function askedSince(item: Pick<InboxItem, "created_at" | "snoozed_until" | "result_at">, now: number): number {
  return Math.max(inboxRowTime(item, now), parseTimestampMs(item.result_at ?? ""));
}

/** Whether the server recorded that the viewer has dealt with what the row asked, or set it aside. */
function isSettled(
  item: Pick<InboxItem, "created_at" | "snoozed_until" | "settled_at" | "result_at">,
  now: number,
): boolean {
  return !!item.settled_at && parseTimestampMs(item.settled_at) >= askedSince(item, now);
}

/**
 * Asking for more work on an issue settles what it held before, as
 * `auto_archive_on_agent_trigger` does by archiving it. The server records that
 * on the notification (`settled_at`), so it still holds once the run is over.
 * Active work the viewer asked for after the notification says the same, for
 * servers that do not record it. That includes the runs their own one hands over
 * to and its automatic retries, which count from when the viewer asked
 * (`requested_at`): a mention from an agent on the way still needs them. A snooze
 * that ends later brings the notification back.
 *
 * A handoff that became a result is news since then. Only a server that records
 * `settled_at` says when (`result_at`), so its word is final: a run is queued a
 * moment after the viewer asked for it, and a result that arrived in between
 * would look older than what they asked.
 */
function askedAgain(
  item: Pick<InboxItem, "recipient_id" | "created_at" | "snoozed_until" | "settled_at" | "result_at">,
  activity: IssueActivityState | undefined,
  now: number,
): boolean {
  if (isSettled(item, now)) return true;
  if (parseTimestampMs(item.result_at ?? "") > 0 || !activity) return false;
  const since = askedSince(item, now);
  return [...activity.runningTasks, ...activity.queuedTasks].some(({ attribution, created_at }) => {
    if (!attribution?.originator || attribution.originator.id !== item.recipient_id) return false;
    // An automatic retry copies `direct_human` from the run it repeats.
    const startedByViewer = attribution.source === "direct_human" && !attribution.retry_of_task_id;
    const askedAt = startedByViewer ? created_at : attribution.requested_at;
    return !!askedAt && parseTimestampMs(askedAt) > since;
  });
}

/** The one section a row belongs to. See `V1InboxSection` for the order. */
export function placeV1InboxItem(
  item: ClassifiedItem & Pick<InboxItem, "issue_id">,
  placement: V1InboxPlacement,
): V1InboxSection {
  const issueId = item.issue_id;
  if (!issueId) return isV1NeedsMeInboxItem(item) ? "needs_me" : "updates";
  if (placement.needsMeIssueIds.has(issueId)) return "needs_me";
  if (!placement.heldIssueIds.has(issueId)) {
    if (placement.activeIssueIds.has(issueId)) return "working";
    if (placement.waitingIssueIds.has(issueId)) return "waiting";
  }
  if (!placement.liveIssueIds.has(issueId)) {
    // The open row, kept although its notifications were just archived.
    if (placement.openRow?.key === issueId) return placement.openRow.section;
    return isV1NeedsMeInboxItem(item) ? "needs_me" : "updates";
  }
  return "updates";
}

/**
 * The notification an issue's row shows and opens, from those the filters
 * leave (newest first): in Needs me the newest request still to be answered,
 * then the newest other thing to act on; otherwise simply the newest.
 */
export function presentV1InboxItem(
  matches: readonly InboxItem[],
  { asks }: Pick<V1InboxPlacement, "asks">,
): InboxItem {
  return (
    matches.find((item) => asks.get(item.id) === "request") ??
    matches.find((item) => asks.has(item.id)) ??
    matches[0]!
  );
}

/**
 * The rows of Updates to mark with the questions still open on their issue, by
 * notification id. A row that shows its issue's only question says so already.
 */
export function v1OpenQuestionMarks(
  updates: readonly InboxItem[],
  { questionCounts }: Pick<V1InboxPlacement, "questionCounts">,
): ReadonlyMap<string, number> {
  const marks = new Map<string, number>();
  for (const item of updates) {
    const count = (item.issue_id && questionCounts.get(item.issue_id)) || 0;
    if (count > (item.type === "agent_question" ? 1 : 0)) marks.set(item.id, count);
  }
  return marks;
}

/** Splits the visible rows into the sections of the Inbox tab, leaving out the Waiting tab's. */
export function partitionV1InboxItems(
  items: readonly InboxItem[],
  placement: V1InboxPlacement,
): V1InboxPartition {
  const split: Record<V1InboxSection, InboxItem[]> = { needs_me: [], updates: [], working: [], waiting: [] };
  for (const item of items) split[placeV1InboxItem(item, placement)].push(item);
  return { needsMe: split.needs_me, updates: split.updates, working: split.working };
}

/**
 * The row to open after leaving `key` (archive, snooze, mark done, unsubscribe,
 * or moving on from a settled row): the next one in its section, then in the
 * other of Needs me and Updates. Never one from Working, whose shelf can be
 * collapsed and holds nothing to handle.
 */
export function nextV1InboxRow(
  rows: readonly InboxItem[],
  key: string,
  placement: V1InboxPlacement,
  leaving: (item: InboxItem) => boolean = () => false,
): InboxItem | null {
  const current = rows.find((row) => inboxRowKey(row) === key);
  if (!current) return null;
  const nextIn = (section: V1InboxSection) =>
    nextInboxRow(rows, key, (item) => placeV1InboxItem(item, placement) !== section || leaving(item));
  return placeV1InboxItem(current, placement) === "updates"
    ? (nextIn("updates") ?? nextIn("needs_me"))
    : (nextIn("needs_me") ?? nextIn("updates"));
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

export function workingEntryTime(entry: V1InboxWorkingEntry): string {
  return entry.kind === "inbox"
    ? (entry.taskCreatedAt ?? entry.item.created_at)
    : entry.createdAt;
}

function compareWorkingEntriesNewestFirst(
  a: V1InboxWorkingEntry,
  b: V1InboxWorkingEntry,
): number {
  const diff = parseTimestampMs(workingEntryTime(b)) - parseTimestampMs(workingEntryTime(a));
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
 * while filtered to `agent = running`: follows the on-screen order, with the
 * `Working` shelf by active-task recency, and steps only across actionable inbox
 * notifications (skipping subscribed-only running issues that have none).
 */
export function nextV1WorkingInboxRow(
  rows: readonly InboxItem[],
  key: string,
  activityByIssueId: ReadonlyMap<string, IssueActivityState>,
  placement: V1InboxPlacement,
  leaving: (item: InboxItem) => boolean = () => false,
): InboxItem | null {
  const { needsMe, updates, working } = partitionV1InboxItems(
    rows.filter((item) => item.issue_id && activityByIssueId.has(item.issue_id)),
    placement,
  );
  const ordered = [...needsMe, ...updates, ...orderV1WorkingInboxItems(working, activityByIssueId)];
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
 * Issues listed in `Needs me` or `Updates` (`excludedIssueIds`) are left out, so
 * no issue is listed twice.
 */
export function buildV1WorkingEntries(input: {
  workingInboxItems: readonly InboxItem[];
  activityByIssueId: ReadonlyMap<string, IssueActivityState>;
  subscribedIssueIds: ReadonlySet<string>;
  snoozedIssueIds: ReadonlySet<string>;
  excludedIssueIds?: ReadonlySet<string>;
  includeSubscribedActive: boolean;
  scope?: V1InboxWorkingScope;
}): V1InboxWorkingEntry[] {
  const {
    workingInboxItems,
    activityByIssueId,
    subscribedIssueIds,
    snoozedIssueIds,
    excludedIssueIds = NO_ISSUE_IDS,
    includeSubscribedActive,
    scope = "mine",
  } = input;

  const mineEntries: V1InboxWorkingEntry[] = [];
  const seenIssueIds = new Set<string>();

  for (const item of workingInboxItems) {
    if (!item.issue_id || seenIssueIds.has(item.issue_id)) continue;
    if (excludedIssueIds.has(item.issue_id)) continue;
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
        primaryTask?.issue_identifier ??
        undefined,
      issueStatus: item.issue_status ?? null,
      status: activity ? (activity.isWorking ? "running" : "queued") : undefined,
      taskCreatedAt: taskTimestampOf(activity) || undefined,
    });
  }

  const workspaceExtraIssues: Array<Extract<V1InboxWorkingEntry, { kind: "issue" }>> = [];

  if (includeSubscribedActive && (scope === "workspace" || subscribedIssueIds.size > 0)) {
    for (const [issueId, activity] of activityByIssueId) {
      if (seenIssueIds.has(issueId)) continue;
      if (excludedIssueIds.has(issueId)) continue;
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
  }

  mineEntries.sort(compareWorkingEntriesNewestFirst);
  workspaceExtraIssues.sort(compareWorkingEntriesNewestFirst);
  return [...mineEntries, ...workspaceExtraIssues];
}

/**
 * Builds the Waiting tab: the issues whose agent stopped until something
 * happens (CI finishing, a PR merging, a set time) and will pick them back up
 * on its own, latest wait first.
 *
 * Only issues the user holds a live notification on or subscribes to: the rest
 * of the team's waits need nothing from them, so `inboxWorkingScope` does not
 * apply here. A running issue belongs to `Working`, one still holding something
 * for the user (`heldIssueIds`) to `Needs me` or `Updates`, and a snoozed one to
 * the Snoozed tab, so no issue is listed twice.
 */
export function buildV1WaitingEntries(input: {
  waitingByIssueId: ReadonlyMap<string, IssueWaitingSummaryRow>;
  inboxItems: readonly InboxItem[];
  placement: Pick<V1InboxPlacement, "activeIssueIds" | "heldIssueIds">;
  subscribedIssueIds: ReadonlySet<string>;
  snoozedIssueIds: ReadonlySet<string>;
}): V1InboxWaitingEntry[] {
  const { waitingByIssueId, inboxItems, placement, subscribedIssueIds, snoozedIssueIds } = input;
  const itemByIssueId = new Map(inboxItems.map((item) => [item.issue_id, item]));
  const entries: V1InboxWaitingEntry[] = [];
  for (const [issueId, wait] of waitingByIssueId) {
    if (placement.activeIssueIds.has(issueId) || placement.heldIssueIds.has(issueId)) continue;
    const item = itemByIssueId.get(issueId) ?? null;
    if (!item && (snoozedIssueIds.has(issueId) || !subscribedIssueIds.has(issueId))) continue;
    entries.push({ ...wait, item });
  }
  return entries.sort(
    (a, b) =>
      parseTimestampMs(b.created_at ?? "") - parseTimestampMs(a.created_at ?? "") ||
      a.issue_id.localeCompare(b.issue_id),
  );
}

/**
 * Counts the unread rows of `Needs me`, the number the Inbox badge shows, and of
 * `Updates`, which only lights a dot.
 */
export function countV1InboxUnread(
  items: readonly InboxItem[],
  placement: V1InboxPlacement,
): { needsMe: number; updates: number } {
  const { needsMe, updates } = partitionV1InboxItems(
    items.filter((item) => item.read !== true),
    placement,
  );
  return { needsMe: needsMe.length, updates: updates.length };
}

/**
 * Counts the running and queued issues shown in the Multica 1.0 Inbox
 * `Working` shelf (live active non-held inbox items + subscribed or
 * workspace-wide active non-snoozed issues matching the user's
 * `inboxWorkingScope`), keeping the outer sidebar badge in exact sync with it.
 */
export function countV1InboxWorking(input: {
  inboxItems: readonly InboxItem[];
  placement: V1InboxPlacement;
  subscribedIssueIds: ReadonlySet<string>;
  snoozedIssueIds: ReadonlySet<string>;
  scope?: V1InboxWorkingScope;
}): number {
  const { inboxItems, placement, subscribedIssueIds, snoozedIssueIds, scope = "mine" } = input;
  const working = new Set<string>();
  for (const item of inboxItems) {
    if (item.issue_id && placeV1InboxItem(item, placement) === "working") working.add(item.issue_id);
  }
  for (const issueId of placement.activeIssueIds) {
    if (placement.heldIssueIds.has(issueId) || snoozedIssueIds.has(issueId)) continue;
    if (scope === "workspace" || subscribedIssueIds.has(issueId)) working.add(issueId);
  }
  return working.size;
}

// @vitest-environment node
import { describe, expect, it } from "vitest";
import { deduplicateInboxItems } from "@multica/core/inbox/queries";
import type { AgentTask, AppRequest, InboxItem, IssueWaitingSummaryRow } from "@multica/core/types";
import type { IssueActivityState } from "../../issues/surface/activity";
import {
  buildV1InboxPlacement,
  buildV1WaitingEntries,
  buildV1WorkingEntries,
  countV1InboxUnread,
  countV1InboxWorking,
  nextV1InboxRow,
  nextV1WorkingInboxRow,
  orderV1WorkingInboxItems,
  partitionV1InboxItems,
  type V1InboxPlacementInput,
} from "./v1-inbox-sections";

function makeItem(overrides: Partial<InboxItem>): InboxItem {
  return {
    id: "inbox-1",
    workspace_id: "ws-1",
    recipient_type: "member",
    recipient_id: "user-1",
    actor_type: null,
    actor_id: null,
    type: "status_changed",
    severity: "info",
    issue_id: "issue-1",
    title: "Test issue",
    body: null,
    issue_status: null,
    read: false,
    archived: false,
    created_at: "2026-12-22T00:00:00Z",
    details: null,
    ...overrides,
  };
}

function makeTask(overrides: Partial<AgentTask>): AgentTask {
  return {
    id: "task-1",
    agent_id: "agent-1",
    runtime_id: "rt-1",
    issue_id: "issue-1",
    status: "queued",
    priority: 0,
    dispatched_at: null,
    started_at: null,
    completed_at: null,
    result: null,
    error: null,
    created_at: "2026-12-22T01:00:00Z",
    ...overrides,
  };
}

const QUIET: IssueActivityState = { isWorking: true, isQueued: false, runningTasks: [], queuedTasks: [] };

function place(
  items: readonly InboxItem[],
  { active, ...input }: { active?: Iterable<string> } & Partial<Omit<V1InboxPlacementInput, "items">> = {},
) {
  return buildV1InboxPlacement({
    items,
    activityByIssueId: new Map([...(active ?? [])].map((id) => [id, QUIET])),
    ...input,
  });
}

const issuesOf = (items: readonly InboxItem[]) => items.map((item) => item.issue_id);

describe("v1-inbox-sections", () => {
  it("keeps a Telepathy message in sight while the run that sent it goes on", () => {
    const ask = makeItem({ id: "ask", issue_id: "asked", type: "telepathy", severity: "action_required" });
    const share = makeItem({ id: "share", issue_id: "told", type: "telepathy", severity: "info" });
    const readShare = makeItem({ id: "read", issue_id: "read", type: "telepathy", severity: "info", read: true });
    const items = [ask, share, readShare];
    const placement = place(items, { active: ["asked", "told", "read"] });
    const { needsMe, updates, working } = partitionV1InboxItems(items, placement);
    expect([issuesOf(needsMe), issuesOf(updates), issuesOf(working)]).toEqual([["asked"], ["told"], ["read"]]);
    expect(placement.asks.get("ask")).toBe("request");
  });

  it("moves issue-backed active items into working and keeps idle + non-issue news in updates", () => {
    const items = [
      makeItem({ id: "i1", issue_id: "issue-running", read: false }),
      makeItem({ id: "i2", issue_id: "issue-idle", read: false }),
      makeItem({ id: "i3", issue_id: null, type: "doc_comment", read: false }),
      makeItem({ id: "i4", issue_id: "issue-queued", read: true }),
    ];
    const result = partitionV1InboxItems(items, place(items, { active: ["issue-running", "issue-queued"] }));

    expect(result.needsMe).toEqual([]);
    expect(result.updates.map((i) => i.id)).toEqual(["i2", "i3"]);
    expect(result.working.map((i) => i.id)).toEqual(["i1", "i4"]);
  });

  it("includes subscribed queued/running issues even after auto-archive removes them from live inbox", () => {
    const liveWorkingItem = makeItem({ id: "i1", issue_id: "issue-running" });
    const activityByIssueId = new Map<string, IssueActivityState>([
      [
        "issue-running",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [makeTask({ id: "t1", issue_id: "issue-running", status: "running" })],
          queuedTasks: [],
        },
      ],
      [
        "issue-queued-auto-archived",
        {
          isWorking: false,
          isQueued: true,
          runningTasks: [],
          queuedTasks: [
            makeTask({
              id: "t2",
              issue_id: "issue-queued-auto-archived",
              agent_id: "agent-2",
              status: "queued",
              created_at: "2026-12-22T02:00:00Z",
            }),
          ],
        },
      ],
      [
        "issue-snoozed-queued",
        {
          isWorking: false,
          isQueued: true,
          runningTasks: [],
          queuedTasks: [makeTask({ id: "t3", issue_id: "issue-snoozed-queued", status: "queued" })],
        },
      ],
      [
        "issue-other-teammate",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [makeTask({ id: "t4", issue_id: "issue-other-teammate", status: "running" })],
          queuedTasks: [],
        },
      ],
    ]);

    const entries = buildV1WorkingEntries({
      workingInboxItems: [liveWorkingItem],
      activityByIssueId,
      subscribedIssueIds: new Set([
        "issue-running",
        "issue-queued-auto-archived",
        "issue-snoozed-queued",
      ]),
      snoozedIssueIds: new Set(["issue-snoozed-queued"]),
      includeSubscribedActive: true,
    });

    expect(entries).toHaveLength(2);
    // Personal working items (live inbox + subscribed) sort uniformly by active task recency.
    expect(entries[0]).toMatchObject({
      kind: "issue",
      issueId: "issue-queued-auto-archived",
      agentId: "agent-2",
      status: "queued",
      createdAt: "2026-12-22T02:00:00Z",
    });
    expect(entries[1]).toMatchObject({
      kind: "inbox",
      issueId: "issue-running",
      agentId: "agent-1",
      status: "running",
      taskCreatedAt: "2026-12-22T01:00:00Z",
    });

    // Sidebar working badge matches the exact Working shelf count
    expect(
      countV1InboxWorking({
        inboxItems: [liveWorkingItem],
        placement: place([liveWorkingItem], { activityByIssueId }),
        subscribedIssueIds: new Set([
          "issue-running",
          "issue-queued-auto-archived",
          "issue-snoozed-queued",
        ]),
        snoozedIssueIds: new Set(["issue-snoozed-queued"]),
      }),
    ).toBe(2);
  });

  it("counts unread needsMe and updates rows apart, excluding working issues", () => {
    const items = [
      makeItem({ id: "i1", issue_id: "issue-running", read: false }),
      makeItem({ id: "i2", issue_id: "issue-idle-unread", type: "mentioned", read: false }),
      makeItem({ id: "i3", issue_id: "issue-idle-read", type: "mentioned", read: true }),
      makeItem({ id: "i4", issue_id: null, type: "doc_comment", read: false }),
      makeItem({ id: "i5", issue_id: "issue-idle-news", read: false }),
    ];

    expect(countV1InboxUnread(items, place(items, { active: ["issue-running"] }))).toEqual({
      needsMe: 1,
      updates: 2,
    });
  });

  it("includes unsubscribed workspace active issues after personal items when scope is workspace and keeps count in sync", () => {
    const liveWorkingItem = makeItem({ id: "i1", issue_id: "issue-mine-inbox" });
    const activityByIssueId = new Map<string, IssueActivityState>([
      [
        "issue-mine-inbox",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [
            makeTask({
              id: "t1",
              issue_id: "issue-mine-inbox",
              agent_id: "agent-1",
              status: "running",
              started_at: "2026-12-22T01:30:00Z",
            }),
          ],
          queuedTasks: [],
        },
      ],
      [
        "issue-mine-sub",
        {
          isWorking: false,
          isQueued: true,
          runningTasks: [],
          queuedTasks: [
            makeTask({
              id: "t2",
              issue_id: "issue-mine-sub",
              agent_id: "agent-2",
              status: "queued",
              created_at: "2026-12-22T02:00:00Z",
            }),
          ],
        },
      ],
      [
        "issue-team-older",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [
            makeTask({
              id: "t3",
              issue_id: "issue-team-older",
              agent_id: "agent-3",
              status: "running",
              started_at: "2026-12-22T01:00:00Z",
            }),
          ],
          queuedTasks: [],
        },
      ],
      [
        "issue-team-newer",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [
            makeTask({
              id: "t4",
              issue_id: "issue-team-newer",
              agent_id: "agent-4",
              status: "running",
              started_at: "2026-12-22T03:00:00Z",
            }),
          ],
          queuedTasks: [],
        },
      ],
      [
        "issue-snoozed",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [makeTask({ id: "t5", issue_id: "issue-snoozed", status: "running" })],
          queuedTasks: [],
        },
      ],
    ]);

    const entries = buildV1WorkingEntries({
      workingInboxItems: [liveWorkingItem],
      activityByIssueId,
      subscribedIssueIds: new Set(["issue-mine-sub"]),
      snoozedIssueIds: new Set(["issue-snoozed"]),
      includeSubscribedActive: true,
      scope: "workspace",
    });

    // Personal items always come first (sorted uniformly newest-first by active task time),
    // then workspace others newest-first; snoozed stays excluded.
    expect(entries.map((e) => e.issueId)).toEqual([
      "issue-mine-sub",
      "issue-mine-inbox",
      "issue-team-newer",
      "issue-team-older",
    ]);
    expect(entries[0]).toMatchObject({ kind: "issue", scope: "mine", status: "queued" });
    expect(entries[1]).toMatchObject({
      kind: "inbox",
      agentId: "agent-1",
      status: "running",
    });
    expect(entries[2]).toMatchObject({ kind: "issue", scope: "workspace", status: "running" });
    expect(entries[3]).toMatchObject({ kind: "issue", scope: "workspace", status: "running" });

    // Workspace scope still returns active workspace issues even when user has 0 subscribed issues.
    const noSubEntries = buildV1WorkingEntries({
      workingInboxItems: [],
      activityByIssueId,
      subscribedIssueIds: new Set(),
      snoozedIssueIds: new Set(["issue-snoozed"]),
      includeSubscribedActive: true,
      scope: "workspace",
    });
    expect(noSubEntries.map((e) => e.issueId)).toEqual([
      "issue-team-newer",
      "issue-mine-sub",
      "issue-mine-inbox",
      "issue-team-older",
    ]);

    // Sidebar working badge count stays in exact sync for both scopes.
    const placement = place([liveWorkingItem], { activityByIssueId });
    expect(
      countV1InboxWorking({
        inboxItems: [liveWorkingItem],
        placement,
        subscribedIssueIds: new Set(["issue-mine-sub"]),
        snoozedIssueIds: new Set(["issue-snoozed"]),
        scope: "mine",
      }),
    ).toBe(2);
    expect(
      countV1InboxWorking({
        inboxItems: [liveWorkingItem],
        placement,
        subscribedIssueIds: new Set(["issue-mine-sub"]),
        snoozedIssueIds: new Set(["issue-snoozed"]),
        scope: "workspace",
      }),
    ).toBe(4);
  });

  it("advances within the section first, then into the other, and never into Working rows", () => {
    const rows = [
      makeItem({ id: "i1", issue_id: "needs-1", type: "mentioned" }),
      makeItem({ id: "i2", issue_id: "working-1" }),
      makeItem({ id: "i3", issue_id: "news-1" }),
      makeItem({ id: "i4", issue_id: "needs-2", type: "mentioned" }),
      makeItem({ id: "i5", issue_id: "news-2" }),
      makeItem({ id: "i6", issue_id: "working-2" }),
    ];
    const active = ["working-1", "working-2"];
    const next = (key: string, from = rows, leaving?: (item: InboxItem) => boolean) =>
      nextV1InboxRow(from, key, place(from, { active }), leaving)?.issue_id;

    // The next one below in Needs me, else the one above; the news between waits.
    expect(next("needs-1")).toBe("needs-2");
    expect(next("needs-2")).toBe("needs-1");
    expect(next("news-1")).toBe("news-2");
    expect(next("news-2")).toBe("news-1");

    // Needs me is done: on to the news, and the other way round.
    expect(next("needs-2", rows.slice(1))).toBe("news-2");
    expect(next("news-1", rows.slice(0, 3))).toBe("needs-1");

    // Only Working rows are left.
    expect(next("news-2", [rows[1]!, rows[4]!, rows[5]!])).toBeUndefined();

    // A batch takes other rows along.
    expect(next("needs-1", rows, (item) => item.issue_id !== "news-2")).toBe("news-2");

    // An agent started on needs-1, which archived its notification: the row is
    // kept as Working, and moving on still goes to Needs me.
    const kept = rows.map((row) => (row.issue_id === "needs-1" ? { ...row, archived: true } : row));
    expect(nextV1InboxRow(kept, "needs-1", place(kept, { active: ["needs-1", ...active] }))?.issue_id).toBe("needs-2");
  });

  it("sorts an older unarchived notification ahead of a subscribed issue when its active task is newer", () => {
    const olderNotifNewerTask = makeItem({
      id: "i-old-notif",
      issue_id: "issue-unarchived",
      issue_title: "Unarchived active issue",
      issue_identifier: "DEV-11",
      issue_status: "in_progress",
      created_at: "2026-12-20T00:00:00Z",
    });
    const activityByIssueId = new Map<string, IssueActivityState>([
      [
        "issue-unarchived",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [
            makeTask({
              id: "t-newer",
              issue_id: "issue-unarchived",
              agent_id: "agent-active",
              status: "running",
              started_at: "2026-12-22T05:00:00Z",
            }),
          ],
          queuedTasks: [],
        },
      ],
      [
        "issue-subscribed-older",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [
            makeTask({
              id: "t-older",
              issue_id: "issue-subscribed-older",
              agent_id: "agent-older",
              status: "running",
              started_at: "2026-12-22T03:00:00Z",
            }),
          ],
          queuedTasks: [],
        },
      ],
    ]);

    const entries = buildV1WorkingEntries({
      workingInboxItems: [olderNotifNewerTask],
      activityByIssueId,
      subscribedIssueIds: new Set(["issue-unarchived", "issue-subscribed-older"]),
      snoozedIssueIds: new Set(),
      includeSubscribedActive: true,
    });

    expect(entries.map((e) => e.issueId)).toEqual([
      "issue-unarchived",
      "issue-subscribed-older",
    ]);
    expect(entries[0]).toMatchObject({
      kind: "inbox",
      issueId: "issue-unarchived",
      agentId: "agent-active",
      issueTitle: "Unarchived active issue",
      issueIdentifier: "DEV-11",
      issueStatus: "in_progress",
      status: "running",
      taskCreatedAt: "2026-12-22T05:00:00Z",
    });
  });

  it("advances running-only triage in on-screen active-task order across actionable notifications", () => {
    // Notification order: A, B, C. Task start order (newest first): B, A, C.
    const itemA = makeItem({ id: "i-a", issue_id: "issue-a", created_at: "2026-12-22T09:00:00Z" });
    const itemB = makeItem({ id: "i-b", issue_id: "issue-b", created_at: "2026-12-22T08:00:00Z" });
    const itemC = makeItem({ id: "i-c", issue_id: "issue-c", created_at: "2026-12-22T07:00:00Z" });
    const activityByIssueId = new Map<string, IssueActivityState>([
      [
        "issue-b",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [makeTask({ id: "t-b", issue_id: "issue-b", status: "running", started_at: "2026-12-22T10:30:00Z" })],
          queuedTasks: [],
        },
      ],
      [
        "issue-a",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [makeTask({ id: "t-a", issue_id: "issue-a", status: "running", started_at: "2026-12-22T10:20:00Z" })],
          queuedTasks: [],
        },
      ],
      [
        "issue-c",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [makeTask({ id: "t-c", issue_id: "issue-c", status: "running", started_at: "2026-12-22T10:10:00Z" })],
          queuedTasks: [],
        },
      ],
    ]);

    expect(
      orderV1WorkingInboxItems([itemA, itemB, itemC], activityByIssueId).map((i) => i.issue_id),
    ).toEqual(["issue-b", "issue-a", "issue-c"]);

    // Leaving top on-screen row B advances to A (not C).
    const placement = place([itemA, itemB, itemC], { activityByIssueId });
    expect(nextV1WorkingInboxRow([itemA, itemB, itemC], "issue-b", activityByIssueId, placement)?.issue_id).toBe(
      "issue-a",
    );
    expect(nextV1WorkingInboxRow([itemA, itemB, itemC], "issue-a", activityByIssueId, placement)?.issue_id).toBe(
      "issue-c",
    );
    expect(nextV1WorkingInboxRow([itemA, itemB, itemC], "issue-c", activityByIssueId, placement)?.issue_id).toBe(
      "issue-a",
    );
  });

  it("keeps action-required notifications in Needs me even while an agent task is active, without duplicating into Working or desyncing counts", () => {
    const questionItem = makeItem({
      id: "i-question",
      issue_id: "issue-question",
      type: "agent_question",
      severity: "action_required",
      read: false,
      created_at: "2026-12-22T09:00:00Z",
    });
    const appActionItem = makeItem({
      id: "i-app-action",
      issue_id: "issue-app-action",
      type: "app_action_requested",
      severity: "action_required",
      read: false,
      created_at: "2026-12-22T08:55:00Z",
    });
    const appReminderItem = makeItem({
      id: "i-app-reminder",
      issue_id: "issue-app-reminder",
      type: "app_action_reminder",
      severity: "action_required",
      read: true,
      created_at: "2026-12-22T08:50:00Z",
    });
    const appConnectItem = makeItem({
      id: "i-app-connect",
      issue_id: "issue-app-connect",
      type: "app_connect_requested",
      severity: "action_required",
      read: false,
      created_at: "2026-12-22T08:45:00Z",
    });
    const ordinaryActiveItem = makeItem({
      id: "i-ordinary",
      issue_id: "issue-ordinary",
      type: "status_changed",
      read: false,
      created_at: "2026-12-22T08:40:00Z",
    });
    const idleItem = makeItem({
      id: "i-idle",
      issue_id: "issue-idle",
      type: "mentioned",
      read: false,
      created_at: "2026-12-22T08:30:00Z",
    });

    const items = [
      questionItem,
      appActionItem,
      appReminderItem,
      appConnectItem,
      ordinaryActiveItem,
      idleItem,
    ];
    const activityByIssueId = new Map<string, IssueActivityState>([
      [
        "issue-question",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [makeTask({ id: "t-q", issue_id: "issue-question", status: "running", started_at: "2026-12-22T10:00:00Z" })],
          queuedTasks: [],
        },
      ],
      [
        "issue-app-action",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [makeTask({ id: "t-a", issue_id: "issue-app-action", status: "running", started_at: "2026-12-22T09:50:00Z" })],
          queuedTasks: [],
        },
      ],
      [
        "issue-app-reminder",
        {
          isWorking: false,
          isQueued: true,
          runningTasks: [],
          queuedTasks: [makeTask({ id: "t-r", issue_id: "issue-app-reminder", status: "queued", created_at: "2026-12-22T09:40:00Z" })],
        },
      ],
      [
        "issue-app-connect",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [makeTask({ id: "t-c", issue_id: "issue-app-connect", status: "running", started_at: "2026-12-22T09:30:00Z" })],
          queuedTasks: [],
        },
      ],
      [
        "issue-ordinary",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [makeTask({ id: "t-o", issue_id: "issue-ordinary", status: "running", started_at: "2026-12-22T09:20:00Z" })],
          queuedTasks: [],
        },
      ],
      [
        "issue-sub-working",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [makeTask({ id: "t-s", issue_id: "issue-sub-working", status: "running", started_at: "2026-12-22T09:10:00Z" })],
          queuedTasks: [],
        },
      ],
    ]);
    const placement = place(items, { activityByIssueId });
    const subscribedIssueIds = new Set([
      "issue-question",
      "issue-app-action",
      "issue-app-reminder",
      "issue-app-connect",
      "issue-ordinary",
      "issue-sub-working",
    ]);

    // 1. All 4 action-required types stay in Needs me; only ordinary active item goes to Working.
    const partitioned = partitionV1InboxItems(items, placement);
    expect(partitioned.needsMe.map((i) => i.issue_id)).toEqual([
      "issue-question",
      "issue-app-action",
      "issue-app-reminder",
      "issue-app-connect",
      "issue-idle",
    ]);
    expect(partitioned.working.map((i) => i.issue_id)).toEqual(["issue-ordinary"]);

    // 2. buildV1WorkingEntries excludes issues already in Needs me so subscribed/workspace loops never duplicate them.
    const needsMeIssueIds = new Set(
      partitioned.needsMe.flatMap((item) => (item.issue_id ? [item.issue_id] : [])),
    );
    const mineEntries = buildV1WorkingEntries({
      workingInboxItems: partitioned.working,
      activityByIssueId,
      subscribedIssueIds,
      snoozedIssueIds: new Set(),
      excludedIssueIds: needsMeIssueIds,
      includeSubscribedActive: true,
      scope: "mine",
    });
    expect(mineEntries.map((e) => e.issueId)).toEqual(["issue-ordinary", "issue-sub-working"]);

    const workspaceEntries = buildV1WorkingEntries({
      workingInboxItems: partitioned.working,
      activityByIssueId,
      subscribedIssueIds,
      snoozedIssueIds: new Set(),
      excludedIssueIds: needsMeIssueIds,
      includeSubscribedActive: true,
      scope: "workspace",
    });
    expect(workspaceEntries.map((e) => e.issueId)).toEqual(["issue-ordinary", "issue-sub-working"]);

    // 3. Unread Needs me count includes unread action-required items (question, app-action, app-connect, idle = 4),
    //    and Working count excludes them in both scopes (ordinary + sub-working = 2).
    expect(countV1InboxUnread(items, placement)).toEqual({ needsMe: 4, updates: 0 });
    expect(
      countV1InboxWorking({
        inboxItems: items,
        placement,
        subscribedIssueIds,
        snoozedIssueIds: new Set(),
        scope: "mine",
      }),
    ).toBe(2);
    expect(
      countV1InboxWorking({
        inboxItems: items,
        placement,
        subscribedIssueIds,
        snoozedIssueIds: new Set(),
        scope: "workspace",
      }),
    ).toBe(2);

    // 4. Needs me triage advances into active action-required rows and skips ordinary Working rows.
    expect(
      nextV1InboxRow([idleItem, ordinaryActiveItem, questionItem], "issue-idle", placement)?.issue_id,
    ).toBe("issue-question");
    expect(
      nextV1InboxRow([idleItem, ordinaryActiveItem, questionItem], "issue-question", placement)?.issue_id,
    ).toBe("issue-idle");

    // 5. Running-only triage advances through active Needs me action-required rows before Working rows.
    expect(
      nextV1WorkingInboxRow(
        [ordinaryActiveItem, questionItem],
        "issue-question",
        activityByIssueId,
        placement,
      )?.issue_id,
    ).toBe("issue-ordinary");
  });

  it("moves an issue from Needs me to Updates to Working as its question is answered and its result read", () => {
    const idleItem = makeItem({
      id: "i-idle",
      issue_id: "issue-idle",
      type: "mentioned",
      read: true,
      created_at: "2026-12-22T10:05:00Z",
    });
    const questionItem = makeItem({
      id: "i-question",
      issue_id: "issue-q",
      type: "agent_question",
      severity: "action_required",
      created_at: "2026-12-22T10:00:00Z",
    });
    const newerCommentItem = makeItem({
      id: "i-comment",
      issue_id: "issue-q",
      type: "new_comment",
      created_at: "2026-12-22T10:02:00Z",
    });
    const activityByIssueId = new Map<string, IssueActivityState>([
      ["issue-q", { ...QUIET, runningTasks: [makeTask({ issue_id: "issue-q", status: "running" })] }],
    ]);
    const look = (raw: InboxItem[]) => {
      const rows = deduplicateInboxItems(raw);
      const placement = place(raw, { activityByIssueId });
      const split = partitionV1InboxItems(rows, placement);
      const upper = [...split.needsMe, ...split.updates];
      return {
        needsMe: issuesOf(split.needsMe),
        updates: issuesOf(split.updates),
        working: buildV1WorkingEntries({
          workingInboxItems: split.working,
          activityByIssueId,
          subscribedIssueIds: new Set(["issue-q"]),
          snoozedIssueIds: new Set(),
          excludedIssueIds: new Set(upper.map((item) => item.issue_id!)),
          includeSubscribedActive: true,
          scope: "workspace",
        }).map((entry) => entry.issueId),
        workingCount: countV1InboxWorking({
          inboxItems: rows,
          placement,
          subscribedIssueIds: new Set(["issue-q"]),
          snoozedIssueIds: new Set(),
          scope: "workspace",
        }),
        unread: countV1InboxUnread(rows, placement),
        next: nextV1InboxRow(rows, "issue-idle", placement)?.issue_id,
      };
    };

    // The row shows the newer comment, but the question behind it is still open.
    expect(deduplicateInboxItems([questionItem, newerCommentItem])[0]?.type).toBe("new_comment");
    expect(look([idleItem, questionItem, newerCommentItem])).toEqual({
      needsMe: ["issue-idle", "issue-q"],
      updates: [],
      working: [],
      workingCount: 0,
      unread: { needsMe: 1, updates: 0 },
      next: "issue-q",
    });

    // Answered: the comment is still unread, so it is not lost behind the run.
    const answered = { ...questionItem, archived: true };
    expect(look([idleItem, answered, newerCommentItem])).toEqual({
      needsMe: ["issue-idle"],
      updates: ["issue-q"],
      working: [],
      workingCount: 0,
      unread: { needsMe: 0, updates: 1 },
      next: "issue-q",
    });

    // Read: only the run is left.
    expect(look([idleItem, answered, { ...newerCommentItem, read: true }])).toEqual({
      needsMe: ["issue-idle"],
      updates: [],
      working: ["issue-q"],
      workingCount: 1,
      unread: { needsMe: 0, updates: 0 },
      next: undefined,
    });
  });

  it("checks pending app requests so multi-request issues return to Working only after the last request is decided even when old notifications stay unarchived", () => {
    const idleItem = makeItem({
      id: "i-idle",
      issue_id: "issue-idle",
      type: "mentioned",
      read: true,
      created_at: "2026-12-22T10:10:00Z",
    });
    const appReqNotif1 = makeItem({
      id: "i-app-1",
      issue_id: "issue-app",
      type: "app_action_requested",
      severity: "action_required",
      read: false,
      archived: false,
      created_at: "2026-12-22T10:00:00Z",
      details: { request_id: "req-1" },
    });
    const appReqNotif2 = makeItem({
      id: "i-app-2",
      issue_id: "issue-app",
      type: "app_connect_requested",
      severity: "action_required",
      read: false,
      archived: false,
      created_at: "2026-12-22T10:02:00Z",
      details: { request_id: "req-2" },
    });
    const activityByIssueId = new Map<string, IssueActivityState>([
      [
        "issue-app",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [
            makeTask({
              id: "t-app",
              issue_id: "issue-app",
              status: "running",
              started_at: "2026-12-22T10:03:00Z",
            }),
          ],
          queuedTasks: [],
        },
      ],
    ]);
    const subscribedIssueIds = new Set(["issue-app"]);
    const rawItems = [idleItem, appReqNotif1, appReqNotif2];
    const deduped = deduplicateInboxItems(rawItems);

    const makePending = (overrides: Partial<AppRequest>): Pick<AppRequest, "id" | "issue_id" | "status" | "can_decide"> => ({
      id: "request-1",
      issue_id: "issue-app",
      status: "pending",
      can_decide: true,
      ...overrides,
    });

    // Step 1: 2 pending requests -> stays in Needs me (unread=1, Working=0, Next lands on issue-app).
    const twoPending = place(rawItems, {
      activityByIssueId,
      pendingAppRequests: [makePending({}), makePending({})],
    });
    expect(twoPending.needsMeIssueIds.has("issue-app")).toBe(true);
    expect(partitionV1InboxItems(deduped, twoPending).needsMe.map((i) => i.issue_id)).toEqual([
      "issue-idle",
      "issue-app",
    ]);
    expect(countV1InboxUnread(deduped, twoPending).needsMe).toBe(1);
    expect(
      countV1InboxWorking({
        inboxItems: deduped,
        placement: twoPending,
        subscribedIssueIds,
        snoozedIssueIds: new Set(),
        scope: "workspace",
      }),
    ).toBe(0);

    // Step 2: First request decided, 1 still pending -> STILL in Needs me.
    const onePending = place(rawItems, {
      activityByIssueId,
      pendingAppRequests: [makePending({})],
    });
    expect(onePending.needsMeIssueIds.has("issue-app")).toBe(true);
    expect(partitionV1InboxItems(deduped, onePending).working).toEqual([]);
    expect(nextV1InboxRow(deduped, "issue-idle", onePending)?.issue_id).toBe(
      "issue-app",
    );

    // Step 3: Last request decided -> pending list is empty while BOTH old app notifications remain unarchived.
    // Issue must return to Working across partition, buildV1WorkingEntries, counts, and Next.
    const zeroPending = place(rawItems, {
      activityByIssueId,
      pendingAppRequests: [],
    });
    expect(zeroPending.needsMeIssueIds.has("issue-app")).toBe(false);
    const splitAfterAllDecided = partitionV1InboxItems(deduped, zeroPending);
    expect(splitAfterAllDecided.needsMe.map((i) => i.issue_id)).toEqual(["issue-idle"]);
    expect(splitAfterAllDecided.working.map((i) => i.issue_id)).toEqual(["issue-app"]);
    expect(
      buildV1WorkingEntries({
        workingInboxItems: splitAfterAllDecided.working,
        activityByIssueId,
        subscribedIssueIds,
        snoozedIssueIds: new Set(),
        excludedIssueIds: new Set(["issue-idle"]),
        includeSubscribedActive: true,
        scope: "workspace",
      }).map((e) => e.issueId),
    ).toEqual(["issue-app"]);
    expect(countV1InboxUnread(deduped, zeroPending).needsMe).toBe(0);
    expect(
      countV1InboxWorking({
        inboxItems: deduped,
        placement: zeroPending,
        subscribedIssueIds,
        snoozedIssueIds: new Set(),
        scope: "workspace",
      }),
    ).toBe(1);
    expect(nextV1InboxRow(deduped, "issue-idle", zeroPending)).toBeNull();

    // Non-decidable team connect request (can_decide: false) does not hold the issue in Needs me.
    const nonDecidable = place(rawItems, {
      activityByIssueId,
      pendingAppRequests: [makePending({ can_decide: false })],
    });
    expect(nonDecidable.needsMeIssueIds.has("issue-app")).toBe(false);

    // Mixed: an unarchived agent_question still holds the issue in Needs me after all app requests are decided,
    // and once the question is archived it returns to Working even with old app notifications still unarchived.
    const questionNotif = makeItem({
      id: "i-q",
      issue_id: "issue-app",
      type: "agent_question",
      severity: "action_required",
      read: false,
      archived: false,
      created_at: "2026-12-22T10:01:00Z",
    });
    const mixedOpen = place([...rawItems, questionNotif], {
      activityByIssueId,
      pendingAppRequests: [],
    });
    expect(mixedOpen.needsMeIssueIds.has("issue-app")).toBe(true);
    const mixedClosed = place(
      [...rawItems, { ...questionNotif, archived: true }],
      { activityByIssueId, pendingAppRequests: [] },
    );
    expect(mixedClosed.needsMeIssueIds.has("issue-app")).toBe(false);

    // Archived notifications are excluded from liveIssueIds so pendingAppRequests never desyncs sidebar counts.
    const archivedAll = place(
      rawItems.map((i) => ({ ...i, archived: true })),
      { activityByIssueId, pendingAppRequests: [makePending({})] },
    );
    expect(archivedAll.needsMeIssueIds.has("issue-app")).toBe(false);
  });

  it("lists waiting issues apart from Working while holding mentions and unread comments out of both", () => {
    const makeWaiting = (
      overrides: Partial<IssueWaitingSummaryRow> & { issue_id: string },
    ): IssueWaitingSummaryRow => ({
      id: `wk-${overrides.issue_id}`,
      waiting_source: "self",
      agent_id: "agent-xeon",
      agent_name: "Xeon",
      kind: "event",
      mode: "once",
      event_types: [],
      filter_task_id: null,
      filter_agent_name: null,
      filter_actor_type: null,
      filter_actor_id: null,
      filter_actor_name: null,
      interval_seconds: null,
      cron_expression: null,
      timezone: "UTC",
      next_fire_at: null,
      expires_at: null,
      condition: { type: "pull_request", event: "checks_finished" },
      created_by_agent: true,
      created_at: "2026-12-23T10:10:00Z",
      waiting_until: null,
      issue_title: `Waiting ${overrides.issue_id}`,
      issue_identifier: `MUL-${overrides.issue_id}`,
      issue_status: "in_review",
      ...overrides,
    });

    const activityByIssueId = new Map<string, IssueActivityState>([
      [
        "iss-running",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [
            {
              id: "t-run",
              issue_id: "iss-running",
              agent_id: "agent-lambda",
              status: "running",
              created_at: "2026-12-23T10:00:00Z",
              started_at: "2026-12-23T10:01:00Z",
              issue_title: "Running task",
              issue_identifier: "MUL-1",
            } as AgentTask,
          ],
          queuedTasks: [],
        },
      ],
      [
        "iss-other-running",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [
            {
              id: "t-other",
              issue_id: "iss-other-running",
              agent_id: "agent-emacs",
              status: "running",
              created_at: "2026-12-23T10:00:00Z",
              started_at: "2026-12-23T10:02:00Z",
              issue_title: "Teammate running",
              issue_identifier: "MUL-2",
            } as AgentTask,
          ],
          queuedTasks: [],
        },
      ],
    ]);

    const waitingByIssueId = new Map<string, IssueWaitingSummaryRow>([
      // Also has an active running task -> stays in Working.
      ["iss-running", makeWaiting({ issue_id: "iss-running", created_at: "2026-12-23T10:20:00Z" })],
      // Subscribed waiting-only PR checks issue with NO live inbox item (e.g. auto-archived on trigger).
      ["iss-pr-wait", makeWaiting({ issue_id: "iss-pr-wait", created_at: "2026-12-23T10:15:00Z" })],
      // Waiting-only issue with an ordinary unarchived notification -> moves into Waiting.
      ["iss-wait-inbox", makeWaiting({ issue_id: "iss-wait-inbox", created_at: "2026-12-23T10:12:00Z" })],
      // Waiting-only issue with a live @mention -> stays in Needs me, excluded from Waiting.
      ["iss-wait-mention", makeWaiting({ issue_id: "iss-wait-mention", created_at: "2026-12-23T10:18:00Z" })],
      // Waiting-only issue with a teammate's unread comment -> Updates, excluded from Waiting.
      ["iss-wait-member-comment", makeWaiting({ issue_id: "iss-wait-member-comment", created_at: "2026-12-23T10:17:00Z" })],
      // Waiting-only issue that the user explicitly snoozed -> stays on Snoozed.
      ["iss-wait-snoozed", makeWaiting({ issue_id: "iss-wait-snoozed", created_at: "2026-12-23T10:16:00Z" })],
      // Unsubscribed workspace teammate waiting on PR merge -> appears under Workspace others only when scope === "workspace".
      [
        "iss-other-wait",
        makeWaiting({
          issue_id: "iss-other-wait",
          condition: { type: "pull_request", event: "merged" },
          created_at: "2026-12-23T10:19:00Z",
        }),
      ],
    ]);

    const rawItems: InboxItem[] = [
      makeItem({
        id: "n-idle",
        issue_id: "iss-idle",
        type: "new_comment",
        actor_type: "agent",
        read: false,
      }),
      makeItem({
        id: "n-wait-inbox",
        issue_id: "iss-wait-inbox",
        type: "status_changed",
        actor_type: "agent",
        read: false,
      }),
      makeItem({
        id: "n-wait-mention",
        issue_id: "iss-wait-mention",
        type: "mentioned",
        actor_type: "agent",
        read: true, // Even after clicking to read, stays in Needs me until archived!
      }),
      makeItem({
        id: "n-wait-member",
        issue_id: "iss-wait-member-comment",
        type: "new_comment",
        actor_type: "member",
        read: false,
      }),
    ];

    const placement = place(rawItems, {
      activityByIssueId,
      waitingIssueIds: new Set(waitingByIssueId.keys()),
    });
    const split = partitionV1InboxItems(rawItems, placement);
    expect(issuesOf(split.needsMe)).toEqual(["iss-wait-mention"]);
    expect(issuesOf(split.updates)).toEqual(["iss-idle", "iss-wait-member-comment"]);
    expect(split.working).toEqual([]);

    // iss-wait-inbox is unread too, but it is on the Waiting tab.
    expect(countV1InboxUnread(rawItems, placement)).toEqual({ needsMe: 0, updates: 2 });
    expect(nextV1InboxRow(rawItems, "iss-idle", placement)?.issue_id).toBe("iss-wait-member-comment");

    const subscribedIssueIds = new Set([
      "iss-running",
      "iss-pr-wait",
      "iss-wait-inbox",
      "iss-wait-mention",
      "iss-wait-member-comment",
      "iss-wait-snoozed",
    ]);
    const snoozedIssueIds = new Set(["iss-wait-snoozed"]);
    const listedAbove = new Set([...split.needsMe, ...split.updates].map((i) => i.issue_id!));

    const lists = (scope: "mine" | "workspace") => ({
      working: buildV1WorkingEntries({
        workingInboxItems: split.working,
        activityByIssueId,
        subscribedIssueIds,
        snoozedIssueIds,
        excludedIssueIds: listedAbove,
        includeSubscribedActive: true,
        scope,
      }),
      waiting: buildV1WaitingEntries({
        waitingByIssueId,
        inboxItems: rawItems,
        placement,
        subscribedIssueIds,
        snoozedIssueIds,
      }),
      sidebarCount: countV1InboxWorking({
        inboxItems: rawItems,
        placement,
        subscribedIssueIds,
        snoozedIssueIds,
        scope,
      }),
    });

    // Mine scope: the user's own waits, latest first.
    const mine = lists("mine");
    expect(mine.working.map((e) => [e.issueId, e.status])).toEqual([["iss-running", "running"]]);
    expect(mine.waiting.map((e) => e.issue_id)).toEqual(["iss-pr-wait", "iss-wait-inbox"]);
    expect(mine.sidebarCount).toBe(1);

    // Workspace scope adds the rest of the team's runs, never their waits.
    const workspace = lists("workspace");
    expect(workspace.working.map((e) => e.issueId)).toEqual(["iss-running", "iss-other-running"]);
    expect(workspace.waiting).toEqual(mine.waiting);
    expect(workspace.sidebarCount).toBe(2);

    // No issue is in two lists.
    const listed = [
      ...listedAbove,
      ...workspace.working.map((e) => e.issueId),
      ...workspace.waiting.map((e) => e.issue_id),
    ];
    expect(new Set(listed).size).toBe(listed.length);
  });

  it("moves an issue back to Working the moment its wait ends in a queued run", () => {
    const wait = { issue_id: "iss-1", created_at: "2026-12-23T10:00:00Z" } as IssueWaitingSummaryRow;
    const item = makeItem({ id: "n-1", issue_id: "iss-1", type: "status_changed", actor_type: "agent" });
    const at = (active: string[]) => place([item], { active, waitingIssueIds: new Set(["iss-1"]) });
    const waiting = (active: string[]) =>
      buildV1WaitingEntries({
        waitingByIssueId: new Map([["iss-1", wait]]),
        inboxItems: [item],
        placement: at(active),
        subscribedIssueIds: new Set(),
        snoozedIssueIds: new Set(),
      }).map((e) => e.issue_id);

    expect(waiting([])).toEqual(["iss-1"]);
    expect(partitionV1InboxItems([item], at([]))).toEqual({ needsMe: [], updates: [], working: [] });

    // The wait can outlive the run it started; the run still wins.
    expect(waiting(["iss-1"])).toEqual([]);
    expect(partitionV1InboxItems([item], at(["iss-1"]))).toEqual({ needsMe: [], updates: [], working: [item] });
  });
});

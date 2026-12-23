// @vitest-environment node
import { describe, expect, it } from "vitest";
import { deduplicateInboxItems } from "@multica/core/inbox/queries";
import type { AgentTask, AppRequest, InboxItem, IssueWaitingSummaryRow } from "@multica/core/types";
import type { IssueActivityState } from "../../issues/surface/activity";
import {
  buildV1WaitingEntries,
  buildV1WorkingEntries,
  collectV1ActionRequiredIssueIds,
  collectV1ResultIssueIds,
  combineV1WorkingIssueIds,
  countV1InboxWorking,
  countV1NeedsMeUnread,
  nextV1InboxRow,
  nextV1WorkingInboxRow,
  orderV1WorkingInboxItems,
  partitionV1InboxItems,
} from "./v1-inbox-sections";

function makeItem(overrides: Partial<InboxItem>): InboxItem {
  return {
    id: "inbox-1",
    workspace_id: "ws-1",
    recipient_type: "member",
    recipient_id: "user-1",
    actor_type: null,
    actor_id: null,
    type: "issue_assigned",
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

describe("v1-inbox-sections", () => {
  it("moves issue-backed active items into working and keeps idle + non-issue items in needsMe", () => {
    const items = [
      makeItem({ id: "i1", issue_id: "issue-running", read: false }),
      makeItem({ id: "i2", issue_id: "issue-idle", read: false }),
      makeItem({ id: "i3", issue_id: null, type: "doc_comment", read: false }),
      makeItem({ id: "i4", issue_id: "issue-queued", read: true }),
    ];
    const activeIssueIds = new Set(["issue-running", "issue-queued"]);

    const result = partitionV1InboxItems(items, activeIssueIds);

    expect(result.needsMe.map((i) => i.id)).toEqual(["i2", "i3"]);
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
        activeIssueIds: new Set(activityByIssueId.keys()),
        subscribedIssueIds: new Set([
          "issue-running",
          "issue-queued-auto-archived",
          "issue-snoozed-queued",
        ]),
        snoozedIssueIds: new Set(["issue-snoozed-queued"]),
      }),
    ).toBe(2);
  });

  it("counts only unread needsMe items (excluding working issues)", () => {
    const items = [
      makeItem({ id: "i1", issue_id: "issue-running", read: false }),
      makeItem({ id: "i2", issue_id: "issue-idle-unread", read: false }),
      makeItem({ id: "i3", issue_id: "issue-idle-read", read: true }),
      makeItem({ id: "i4", issue_id: null, type: "doc_comment", read: false }),
    ];
    const activeIssueIds = new Set(["issue-running"]);

    expect(countV1NeedsMeUnread(items, activeIssueIds)).toBe(2);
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
    const activeIds = new Set(activityByIssueId.keys());
    expect(
      countV1InboxWorking({
        inboxItems: [liveWorkingItem],
        activeIssueIds: activeIds,
        subscribedIssueIds: new Set(["issue-mine-sub"]),
        snoozedIssueIds: new Set(["issue-snoozed"]),
        scope: "mine",
      }),
    ).toBe(2);
    expect(
      countV1InboxWorking({
        inboxItems: [liveWorkingItem],
        activeIssueIds: activeIds,
        subscribedIssueIds: new Set(["issue-mine-sub"]),
        snoozedIssueIds: new Set(["issue-snoozed"]),
        scope: "workspace",
      }),
    ).toBe(4);
  });

  it("advances strictly within Needs me and never jumps into Working rows", () => {
    const rows = [
      makeItem({ id: "i1", issue_id: "needs-1" }),
      makeItem({ id: "i2", issue_id: "working-1" }),
      makeItem({ id: "i3", issue_id: "needs-2" }),
      makeItem({ id: "i4", issue_id: "working-2" }),
    ];
    const active = new Set(["working-1", "working-2"]);

    // Leaving needs-1 skips working-1 and lands on needs-2.
    expect(nextV1InboxRow(rows, "needs-1", active)?.issue_id).toBe("needs-2");

    // Leaving needs-2 (last below) falls back to needs-1 above, never working-2.
    expect(nextV1InboxRow(rows, "needs-2", active)?.issue_id).toBe("needs-1");

    // Leaving the sole Needs me row returns null even when Working rows remain.
    expect(nextV1InboxRow([rows[1]!, rows[2]!, rows[3]!], "needs-2", active)).toBeNull();

    // After triggering an agent on needs-1 (now settled & active), Next still skips working-1 and lands on needs-2.
    expect(
      nextV1InboxRow(rows, "needs-1", new Set(["needs-1", "working-1", "working-2"]))?.issue_id,
    ).toBe("needs-2");

    // Batch leaving combines the caller's predicate with activeIssueIds.
    expect(
      nextV1InboxRow(rows, "needs-1", active, (item) => item.issue_id === "needs-2"),
    ).toBeNull();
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
    expect(nextV1WorkingInboxRow([itemA, itemB, itemC], "issue-b", activityByIssueId)?.issue_id).toBe(
      "issue-a",
    );
    expect(nextV1WorkingInboxRow([itemA, itemB, itemC], "issue-a", activityByIssueId)?.issue_id).toBe(
      "issue-c",
    );
    expect(nextV1WorkingInboxRow([itemA, itemB, itemC], "issue-c", activityByIssueId)?.issue_id).toBe(
      "issue-a",
    );
  });

  it("keeps a result in Needs me while other work runs or waits on the issue", () => {
    const active = (overrides: Partial<AgentTask> = {}) =>
      new Map<string, IssueActivityState>([
        [
          "issue-1",
          {
            isWorking: true,
            isQueued: false,
            runningTasks: [makeTask({ status: "running", ...overrides })],
            queuedTasks: [],
          },
        ],
      ]);
    const askedBy = (id: string): AgentTask["attribution"] => ({
      source: "direct_human",
      precise: true,
      originator: { id, name: "Someone" },
    });
    const shelf = (item: Partial<InboxItem>, activity: ReadonlyMap<string, IssueActivityState>) => {
      const row = makeItem(item);
      const held = collectV1ResultIssueIds([row], activity);
      return partitionV1InboxItems([row], new Set(["issue-1"]), held).needsMe.length === 1
        ? "Needs me"
        : "Working";
    };

    // Another request is running, or nothing runs and the agent only waits.
    for (const activity of [active(), new Map<string, IssueActivityState>()]) {
      expect(shelf({ type: "new_comment", actor_type: "agent" }, activity)).toBe("Needs me");
      expect(shelf({ type: "new_comment", actor_type: "member" }, activity)).toBe("Needs me");
      expect(shelf({ type: "mentioned", actor_type: "agent" }, activity)).toBe("Needs me");
      expect(shelf({ type: "task_failed", actor_type: "agent" }, activity)).toBe("Needs me");
      // Reading it does not move it; archiving, snoozing or a live handoff does.
      expect(shelf({ type: "new_comment", read: true }, activity)).toBe("Needs me");
      expect(shelf({ type: "new_comment", archived: true }, activity)).toBe("Working");
      expect(shelf({ type: "new_comment", snoozed_until: "2999-01-01T00:00:00Z" }, activity)).toBe("Working");
      expect(shelf({ type: "new_comment", details: { squad_handoff: "true" } }, activity)).toBe("Working");
      expect(shelf({ type: "status_changed" }, activity)).toBe("Working");
    }

    // Asking for more work after the result settles it, unless someone else asked.
    const result = { type: "new_comment", created_at: "2026-12-22T01:00:00Z" } as const;
    const later = "2026-12-22T02:00:00Z";
    const earlier = "2026-12-22T00:30:00Z";
    expect(shelf(result, active({ created_at: later, attribution: askedBy("user-1") }))).toBe("Working");
    expect(shelf(result, active({ created_at: earlier, attribution: askedBy("user-1") }))).toBe("Needs me");
    expect(shelf(result, active({ created_at: later, attribution: askedBy("user-2") }))).toBe("Needs me");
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
    const activeIssueIds = new Set(activityByIssueId.keys());
    const subscribedIssueIds = new Set([
      "issue-question",
      "issue-app-action",
      "issue-app-reminder",
      "issue-app-connect",
      "issue-ordinary",
      "issue-sub-working",
    ]);

    // 1. All 4 action-required types stay in Needs me; only ordinary active item goes to Working.
    const partitioned = partitionV1InboxItems(items, activeIssueIds);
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
    expect(countV1NeedsMeUnread(items, activeIssueIds)).toBe(4);
    expect(
      countV1InboxWorking({
        inboxItems: items,
        activeIssueIds,
        subscribedIssueIds,
        snoozedIssueIds: new Set(),
        scope: "mine",
      }),
    ).toBe(2);
    expect(
      countV1InboxWorking({
        inboxItems: items,
        activeIssueIds,
        subscribedIssueIds,
        snoozedIssueIds: new Set(),
        scope: "workspace",
      }),
    ).toBe(2);

    // 4. Needs me triage advances into active action-required rows and skips ordinary Working rows.
    expect(
      nextV1InboxRow([idleItem, ordinaryActiveItem, questionItem], "issue-idle", activeIssueIds)?.issue_id,
    ).toBe("issue-question");
    expect(
      nextV1InboxRow([idleItem, ordinaryActiveItem, questionItem], "issue-question", activeIssueIds)?.issue_id,
    ).toBe("issue-idle");

    // 5. Running-only triage advances through active Needs me action-required rows before Working rows.
    expect(
      nextV1WorkingInboxRow(
        [ordinaryActiveItem, questionItem],
        "issue-question",
        activityByIssueId,
      )?.issue_id,
    ).toBe("issue-ordinary");
  });

  it("preserves Needs me across question -> newer comment -> restores Working after question is archived", () => {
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
      read: false,
      archived: false,
      created_at: "2026-12-22T10:00:00Z",
    });
    const newerCommentItem = makeItem({
      id: "i-comment",
      issue_id: "issue-q",
      type: "new_comment",
      read: false,
      archived: false,
      created_at: "2026-12-22T10:02:00Z",
    });
    const activityByIssueId = new Map<string, IssueActivityState>([
      [
        "issue-q",
        {
          isWorking: true,
          isQueued: false,
          runningTasks: [
            makeTask({
              id: "t-q",
              issue_id: "issue-q",
              status: "running",
              started_at: "2026-12-22T09:59:00Z",
            }),
          ],
          queuedTasks: [],
        },
      ],
    ]);
    const activeIssueIds = new Set(activityByIssueId.keys());
    const subscribedIssueIds = new Set(["issue-q"]);

    // Step 1: Unanswered question + newer comment on the same active issue.
    // Real deduplication collapses the issue to `newerCommentItem` (type: "new_comment").
    const rawWithOpenQuestion = [idleItem, questionItem, newerCommentItem];
    const dedupedWithOpenQuestion = deduplicateInboxItems(rawWithOpenQuestion);
    expect(dedupedWithOpenQuestion.find((i) => i.issue_id === "issue-q")?.type).toBe("new_comment");

    const actionRequiredOpen = collectV1ActionRequiredIssueIds(rawWithOpenQuestion);
    expect(actionRequiredOpen.has("issue-q")).toBe(true);

    const splitOpen = partitionV1InboxItems(
      dedupedWithOpenQuestion,
      activeIssueIds,
      actionRequiredOpen,
    );
    expect(splitOpen.needsMe.map((i) => i.issue_id)).toEqual(["issue-idle", "issue-q"]);
    expect(splitOpen.working).toEqual([]);
    expect(
      buildV1WorkingEntries({
        workingInboxItems: splitOpen.working,
        activityByIssueId,
        subscribedIssueIds,
        snoozedIssueIds: new Set(),
        excludedIssueIds: new Set(splitOpen.needsMe.flatMap((i) => (i.issue_id ? [i.issue_id] : []))),
        includeSubscribedActive: true,
        scope: "workspace",
      }),
    ).toEqual([]);
    expect(
      countV1NeedsMeUnread(dedupedWithOpenQuestion, activeIssueIds, actionRequiredOpen),
    ).toBe(1);
    expect(
      countV1InboxWorking({
        inboxItems: dedupedWithOpenQuestion,
        activeIssueIds,
        subscribedIssueIds,
        snoozedIssueIds: new Set(),
        heldIssueIds: actionRequiredOpen,
        scope: "workspace",
      }),
    ).toBe(0);
    // "Next" from issue-idle lands on issue-q instead of skipping it.
    expect(
      nextV1InboxRow(
        dedupedWithOpenQuestion,
        "issue-idle",
        activeIssueIds,
        undefined,
        actionRequiredOpen,
      )?.issue_id,
    ).toBe("issue-q");

    // Step 2: Question is archived (answered/dismissed), newer comment remains unarchived while run is still active.
    const rawAfterQuestionArchived = [
      idleItem,
      { ...questionItem, archived: true },
      newerCommentItem,
    ];
    const dedupedAfterArchive = deduplicateInboxItems(rawAfterQuestionArchived);
    const actionRequiredAfterArchive = collectV1ActionRequiredIssueIds(rawAfterQuestionArchived);
    expect(actionRequiredAfterArchive.has("issue-q")).toBe(false);

    const splitAfterArchive = partitionV1InboxItems(
      dedupedAfterArchive,
      activeIssueIds,
      actionRequiredAfterArchive,
    );
    expect(splitAfterArchive.needsMe.map((i) => i.issue_id)).toEqual(["issue-idle"]);
    expect(splitAfterArchive.working.map((i) => i.issue_id)).toEqual(["issue-q"]);
    expect(
      buildV1WorkingEntries({
        workingInboxItems: splitAfterArchive.working,
        activityByIssueId,
        subscribedIssueIds,
        snoozedIssueIds: new Set(),
        excludedIssueIds: new Set(
          splitAfterArchive.needsMe.flatMap((i) => (i.issue_id ? [i.issue_id] : [])),
        ),
        includeSubscribedActive: true,
        scope: "workspace",
      }).map((e) => e.issueId),
    ).toEqual(["issue-q"]);
    expect(
      countV1NeedsMeUnread(dedupedAfterArchive, activeIssueIds, actionRequiredAfterArchive),
    ).toBe(0);
    expect(
      countV1InboxWorking({
        inboxItems: dedupedAfterArchive,
        activeIssueIds,
        subscribedIssueIds,
        snoozedIssueIds: new Set(),
        heldIssueIds: actionRequiredAfterArchive,
        scope: "workspace",
      }),
    ).toBe(1);
    // Now "Next" from issue-idle skips issue-q (which is back in Working).
    expect(
      nextV1InboxRow(
        dedupedAfterArchive,
        "issue-idle",
        activeIssueIds,
        undefined,
        actionRequiredAfterArchive,
      ),
    ).toBeNull();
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
    const activeIssueIds = new Set(activityByIssueId.keys());
    const subscribedIssueIds = new Set(["issue-app"]);
    const rawItems = [idleItem, appReqNotif1, appReqNotif2];
    const deduped = deduplicateInboxItems(rawItems);

    const makePending = (overrides: Partial<AppRequest>): Pick<AppRequest, "issue_id" | "status" | "can_decide"> => ({
      issue_id: "issue-app",
      status: "pending",
      can_decide: true,
      ...overrides,
    });

    // Step 1: 2 pending requests -> stays in Needs me (unread=1, Working=0, Next lands on issue-app).
    const twoPending = collectV1ActionRequiredIssueIds(rawItems, {
      pendingAppRequests: [makePending({}), makePending({})],
    });
    expect(twoPending.has("issue-app")).toBe(true);
    expect(partitionV1InboxItems(deduped, activeIssueIds, twoPending).needsMe.map((i) => i.issue_id)).toEqual([
      "issue-idle",
      "issue-app",
    ]);
    expect(countV1NeedsMeUnread(deduped, activeIssueIds, twoPending)).toBe(1);
    expect(
      countV1InboxWorking({
        inboxItems: deduped,
        activeIssueIds,
        subscribedIssueIds,
        snoozedIssueIds: new Set(),
        heldIssueIds: twoPending,
        scope: "workspace",
      }),
    ).toBe(0);

    // Step 2: First request decided, 1 still pending -> STILL in Needs me.
    const onePending = collectV1ActionRequiredIssueIds(rawItems, {
      pendingAppRequests: [makePending({})],
    });
    expect(onePending.has("issue-app")).toBe(true);
    expect(partitionV1InboxItems(deduped, activeIssueIds, onePending).working).toEqual([]);
    expect(nextV1InboxRow(deduped, "issue-idle", activeIssueIds, undefined, onePending)?.issue_id).toBe(
      "issue-app",
    );

    // Step 3: Last request decided -> pending list is empty while BOTH old app notifications remain unarchived.
    // Issue must return to Working across partition, buildV1WorkingEntries, counts, and Next.
    const zeroPending = collectV1ActionRequiredIssueIds(rawItems, {
      pendingAppRequests: [],
    });
    expect(zeroPending.has("issue-app")).toBe(false);
    const splitAfterAllDecided = partitionV1InboxItems(deduped, activeIssueIds, zeroPending);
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
    expect(countV1NeedsMeUnread(deduped, activeIssueIds, zeroPending)).toBe(0);
    expect(
      countV1InboxWorking({
        inboxItems: deduped,
        activeIssueIds,
        subscribedIssueIds,
        snoozedIssueIds: new Set(),
        heldIssueIds: zeroPending,
        scope: "workspace",
      }),
    ).toBe(1);
    expect(nextV1InboxRow(deduped, "issue-idle", activeIssueIds, undefined, zeroPending)).toBeNull();

    // Non-decidable team connect request (can_decide: false) does not hold the issue in Needs me.
    const nonDecidable = collectV1ActionRequiredIssueIds(rawItems, {
      pendingAppRequests: [makePending({ can_decide: false })],
    });
    expect(nonDecidable.has("issue-app")).toBe(false);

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
    const mixedOpen = collectV1ActionRequiredIssueIds([...rawItems, questionNotif], {
      pendingAppRequests: [],
    });
    expect(mixedOpen.has("issue-app")).toBe(true);
    const mixedClosed = collectV1ActionRequiredIssueIds(
      [...rawItems, { ...questionNotif, archived: true }],
      { pendingAppRequests: [] },
    );
    expect(mixedClosed.has("issue-app")).toBe(false);

    // Archived notifications are excluded from liveIssueIds so pendingAppRequests never desyncs sidebar counts.
    const archivedAll = collectV1ActionRequiredIssueIds(
      rawItems.map((i) => ({ ...i, archived: true })),
      { pendingAppRequests: [makePending({})] },
    );
    expect(archivedAll.has("issue-app")).toBe(false);
  });

  it("lists waiting issues apart from Working while holding mentions and member comments in Needs me", () => {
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
      // Waiting-only issue with a live @mention -> MUST stay in Needs me, excluded from Waiting.
      ["iss-wait-mention", makeWaiting({ issue_id: "iss-wait-mention", created_at: "2026-12-23T10:18:00Z" })],
      // Waiting-only issue with a teammate's new_comment -> MUST stay in Needs me, excluded from Waiting.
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

    const activeIssueIds = new Set(activityByIssueId.keys());
    const waitingIssueIds = new Set(waitingByIssueId.keys());
    const inFlightIssueIds = combineV1WorkingIssueIds(activeIssueIds, waitingIssueIds);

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

    const heldInNeedsMe = collectV1ResultIssueIds(rawItems, activityByIssueId);
    expect([...heldInNeedsMe].sort()).toEqual([
      "iss-idle",
      "iss-wait-member-comment",
      "iss-wait-mention",
    ]);

    const split = partitionV1InboxItems(rawItems, activeIssueIds, heldInNeedsMe, waitingIssueIds);
    expect(split.needsMe.map((i) => i.issue_id)).toEqual([
      "iss-idle",
      "iss-wait-mention",
      "iss-wait-member-comment",
    ]);
    expect(split.working).toEqual([]);

    // Unread count excludes iss-wait-inbox (in Waiting) and keeps iss-idle + iss-wait-member-comment.
    expect(countV1NeedsMeUnread(rawItems, inFlightIssueIds, heldInNeedsMe)).toBe(2);

    // Triage advancement inside Needs me skips iss-wait-inbox (in Waiting) and visits mention + member comment.
    expect(nextV1InboxRow(rawItems, "iss-idle", inFlightIssueIds, undefined, heldInNeedsMe)?.issue_id).toBe(
      "iss-wait-mention",
    );

    const subscribedIssueIds = new Set([
      "iss-running",
      "iss-pr-wait",
      "iss-wait-inbox",
      "iss-wait-mention",
      "iss-wait-member-comment",
      "iss-wait-snoozed",
    ]);
    const snoozedIssueIds = new Set(["iss-wait-snoozed"]);
    const needsMeIssueIds = new Set(split.needsMe.map((i) => i.issue_id!));

    const lists = (scope: "mine" | "workspace") => ({
      working: buildV1WorkingEntries({
        workingInboxItems: split.working,
        activityByIssueId,
        subscribedIssueIds,
        snoozedIssueIds,
        excludedIssueIds: needsMeIssueIds,
        includeSubscribedActive: true,
        scope,
      }),
      waiting: buildV1WaitingEntries({
        waitingByIssueId,
        inboxItems: rawItems,
        activeIssueIds,
        subscribedIssueIds,
        snoozedIssueIds,
        heldIssueIds: heldInNeedsMe,
        scope,
      }),
      sidebarCount: countV1InboxWorking({
        inboxItems: rawItems,
        activeIssueIds,
        subscribedIssueIds,
        snoozedIssueIds,
        heldIssueIds: heldInNeedsMe,
        scope,
      }),
    });

    // Mine scope: the user's own waits, latest first.
    const mine = lists("mine");
    expect(mine.working.map((e) => [e.issueId, e.status])).toEqual([["iss-running", "running"]]);
    expect(mine.waiting.map((e) => [e.issue_id, e.scope])).toEqual([
      ["iss-pr-wait", "mine"],
      ["iss-wait-inbox", "mine"],
    ]);
    expect(mine.sidebarCount).toBe(1);

    // Workspace scope: the rest of the team's waits come after, though newer.
    const workspace = lists("workspace");
    expect(workspace.working.map((e) => e.issueId)).toEqual(["iss-running", "iss-other-running"]);
    expect(workspace.waiting.map((e) => [e.issue_id, e.scope])).toEqual([
      ["iss-pr-wait", "mine"],
      ["iss-wait-inbox", "mine"],
      ["iss-other-wait", "workspace"],
    ]);
    expect(workspace.sidebarCount).toBe(2);

    // No issue is in two lists.
    const listed = [
      ...needsMeIssueIds,
      ...workspace.working.map((e) => e.issueId),
      ...workspace.waiting.map((e) => e.issue_id),
    ];
    expect(new Set(listed).size).toBe(listed.length);
  });

  it("moves an issue back to Working the moment its wait ends in a queued run", () => {
    const wait = { issue_id: "iss-1", created_at: "2026-12-23T10:00:00Z" } as IssueWaitingSummaryRow;
    const item = makeItem({ id: "n-1", issue_id: "iss-1", type: "status_changed", actor_type: "agent" });
    const waitingIssueIds = new Set(["iss-1"]);
    const waiting = (activeIssueIds: Set<string>) =>
      buildV1WaitingEntries({
        waitingByIssueId: new Map([["iss-1", wait]]),
        inboxItems: [item],
        activeIssueIds,
        subscribedIssueIds: new Set(),
        snoozedIssueIds: new Set(),
      }).map((e) => e.issue_id);

    expect(waiting(new Set())).toEqual(["iss-1"]);
    expect(partitionV1InboxItems([item], new Set(), undefined, waitingIssueIds)).toEqual({ needsMe: [], working: [] });

    // The wait can outlive the run it started; the run still wins.
    const active = new Set(["iss-1"]);
    expect(waiting(active)).toEqual([]);
    expect(partitionV1InboxItems([item], active, undefined, waitingIssueIds)).toEqual({ needsMe: [], working: [item] });
  });
});

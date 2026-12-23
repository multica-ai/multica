// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentTask, InboxItem } from "@multica/core/types";
import type { IssueActivityState } from "../../issues/surface/activity";
import {
  buildV1WorkingEntries,
  countV1InboxWorking,
  countV1NeedsMeUnread,
  nextV1InboxRow,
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
});

// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentTask, InboxItem } from "@multica/core/types";
import type { IssueActivityState } from "../../issues/surface/activity";
import {
  buildV1WorkingEntries,
  countV1InboxWorking,
  countV1NeedsMeUnread,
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
    expect(entries[0]).toMatchObject({ kind: "inbox", issueId: "issue-running" });
    expect(entries[1]).toMatchObject({
      kind: "issue",
      issueId: "issue-queued-auto-archived",
      agentId: "agent-2",
      status: "queued",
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
});

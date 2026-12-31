import { describe, expect, it } from "vitest";
import type { InboxItem } from "@multica/core/types";
import { selectIssueNeedsYou } from "./needs-you";

const NOW = Date.parse("2026-12-31T10:00:00Z");

function makeInboxItem(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: "inbox-1",
    workspace_id: "ws-1",
    recipient_type: "member",
    recipient_id: "user-1",
    actor_type: "agent",
    actor_id: "agent-1",
    type: "mentioned",
    severity: "action_required",
    issue_id: "issue-1",
    title: "Agent mentioned you in PROJ-101",
    body: "Should we ship option A or option B?",
    issue_status: "in_progress",
    read: false,
    archived: false,
    created_at: "2026-12-31T09:00:00Z",
    details: null,
    ...overrides,
  };
}

describe("selectIssueNeedsYou", () => {
  it("returns summary for an unsettled mention on the target issue", () => {
    const got = selectIssueNeedsYou([makeInboxItem()], "issue-1", undefined, NOW);
    expect(got).toEqual({
      id: "inbox-1",
      type: "mentioned",
      isRequest: false,
      title: "Agent mentioned you in PROJ-101",
      body: "Should we ship option A or option B?",
      count: 1,
    });
  });

  it("keeps the indicator after reading until the mention is settled", () => {
    const readUnsettled = makeInboxItem({ read: true, settled_at: null });
    expect(selectIssueNeedsYou([readUnsettled], "issue-1", undefined, NOW)?.id).toBe("inbox-1");

    const settled = makeInboxItem({ read: true, settled_at: "2026-12-31T09:10:00Z" });
    expect(selectIssueNeedsYou([settled], "issue-1", undefined, NOW)).toBeNull();
  });

  it("reappears when a newer mention arrives after an earlier settled one", () => {
    const items = [
      makeInboxItem({
        id: "old-settled",
        created_at: "2026-12-31T08:00:00Z",
        settled_at: "2026-12-31T08:30:00Z",
      }),
      makeInboxItem({
        id: "new-mention",
        created_at: "2026-12-31T09:30:00Z",
        body: "Need one more confirmation",
      }),
    ];
    const got = selectIssueNeedsYou(items, "issue-1", undefined, NOW);
    expect(got?.id).toBe("new-mention");
    expect(got?.count).toBe(1);
  });

  it("surfaces unanswered agent_question cards and prioritizes them over mentions", () => {
    const items = [
      makeInboxItem({
        id: "mention-newer",
        type: "mentioned",
        created_at: "2026-12-31T09:45:00Z",
      }),
      makeInboxItem({
        id: "open-question",
        type: "agent_question",
        title: "Squad leader asked a question",
        body: "Approve deployment to staging?",
        created_at: "2026-12-31T09:30:00Z",
      }),
    ];
    const got = selectIssueNeedsYou(items, "issue-1", undefined, NOW);
    expect(got).toEqual({
      id: "open-question",
      type: "agent_question",
      isRequest: true,
      title: "Squad leader asked a question",
      body: "Approve deployment to staging?",
      count: 2,
    });
  });

  it("ignores archived, snoozed, squad_handoff, passive news, and other issues", () => {
    const items = [
      makeInboxItem({ id: "other", issue_id: "issue-2" }),
      makeInboxItem({ id: "archived", archived: true }),
      makeInboxItem({ id: "snoozed", snoozed_until: "2026-12-31T12:00:00Z" }),
      makeInboxItem({ id: "handoff", details: { squad_handoff: "true" } }),
      makeInboxItem({ id: "news", type: "new_comment" }),
      makeInboxItem({ id: "assigned", type: "issue_assigned" }),
      makeInboxItem({ id: "completed", type: "task_completed" }),
    ];
    expect(selectIssueNeedsYou(items, "issue-1", undefined, NOW)).toBeNull();
  });

  it("suppresses already-read mentions on done or closed issues, while keeping open questions", () => {
    const readDoneMention = makeInboxItem({
      type: "mentioned",
      issue_status: "done",
      read: true,
    });
    expect(selectIssueNeedsYou([readDoneMention], "issue-1", undefined, NOW)).toBeNull();

    const openDoneQuestion = makeInboxItem({
      type: "agent_question",
      issue_status: "done",
      read: true,
    });
    expect(selectIssueNeedsYou([openDoneQuestion], "issue-1", undefined, NOW)?.id).toBe("inbox-1");
  });

  it("re-surfaces a mention that returned from a snooze after an earlier settlement", () => {
    const returned = makeInboxItem({
      created_at: "2026-12-31T08:00:00Z",
      settled_at: "2026-12-31T08:30:00Z",
      snoozed_until: "2026-12-31T09:30:00Z",
    });
    expect(selectIssueNeedsYou([returned], "issue-1", undefined, NOW)?.id).toBe("inbox-1");
  });
});

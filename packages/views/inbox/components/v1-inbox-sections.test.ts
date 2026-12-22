import { describe, expect, it } from "vitest";
import type { InboxItem } from "@multica/core/types";
import { countV1NeedsMeUnread, partitionV1InboxItems } from "./v1-inbox-sections";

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

  it("keeps everything in needsMe when no issues are actively running", () => {
    const items = [
      makeItem({ id: "i1", issue_id: "issue-1", read: false }),
      makeItem({ id: "i2", issue_id: "issue-2", read: true }),
    ];

    const result = partitionV1InboxItems(items, new Set());

    expect(result.needsMe.map((i) => i.id)).toEqual(["i1", "i2"]);
    expect(result.working).toEqual([]);
    expect(countV1NeedsMeUnread(items, new Set())).toBe(1);
  });
});

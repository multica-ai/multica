// @vitest-environment node
import { describe, expect, it } from "vitest";
import { paths } from "@multica/core/paths";
import type { InboxItem } from "@multica/core/types";
import {
  getInboxDisplayTitle,
  getQuickCreateFailureReason,
  getQuickCreateFailureTechnicalDetail,
  getQuickCreateOutcomeDetail,
  inboxItemIssueHref,
  inboxRowHref,
  isAutopilotQuotaNotice,
  isQuickCreateOutcome,
  isQuickCreateRetryableOutcome,
  isQuotaNotice,
  resolveDetailItem,
  QUICK_CREATE_REASON_MAX,
  QUICK_CREATE_TITLE_MAX,
  stripQuickCreatePrefix,
} from "./inbox-display";

function item(overrides: Partial<InboxItem>): InboxItem {
  return {
    id: "inbox-1",
    workspace_id: "workspace-1",
    recipient_type: "member",
    recipient_id: "member-1",
    actor_type: "agent",
    actor_id: "agent-1",
    type: "new_comment",
    severity: "info",
    issue_id: "issue-1",
    title: "Issue title",
    body: null,
    issue_status: null,
    read: false,
    archived: false,
    created_at: "2026-04-29T12:00:00Z",
    details: null,
    ...overrides,
  };
}

describe("inbox display helpers", () => {
  it("shows the issue's current title once it has been renamed", () => {
    // `title` is the snapshot written with the notification; `issue_title`
    // follows the issue, so a rename shows without a new notification.
    expect(
      getInboxDisplayTitle(item({ title: "Before rename", issue_title: "After rename" })),
    ).toBe("After rename");
    expect(getInboxDisplayTitle(item({ title: "Before rename" }))).toBe("Before rename");
    expect(
      getInboxDisplayTitle(item({ title: "Before rename", issue_title: null })),
    ).toBe("Before rename");
  });

  it("cleans a renamed quick-create issue title too", () => {
    expect(
      getInboxDisplayTitle(
        item({
          type: "quick_create_done",
          title: "Created MUL-1: Old",
          issue_title: "New name",
          details: { identifier: "MUL-1" },
        }),
      ),
    ).toBe("New name");
  });

  it("keeps a current issue title that itself looks like a created prefix", () => {
    expect(
      getInboxDisplayTitle(
        item({
          type: "quick_create_done",
          title: "Created MUL-1: Old",
          issue_title: "Created MUL-1: migration",
          details: { identifier: "MUL-1" },
        }),
      ),
    ).toBe("Created MUL-1: migration");
  });

  it("removes legacy quick-create created prefixes from list titles", () => {
    expect(
      stripQuickCreatePrefix(
        "Created MUL-1583: Fix agent list column widths",
        "MUL-1583",
      ),
    ).toBe("Fix agent list column widths");
  });

  it("cleans quick-create success titles before rendering the inbox row", () => {
    const quickCreateItem = item({
      type: "quick_create_done",
      title: "Created MUL-1583: Fix agent list column widths",
      details: { identifier: "MUL-1583" },
    });

    expect(getInboxDisplayTitle(quickCreateItem)).toBe(
      "Fix agent list column widths",
    );
  });

  it("uses the original prompt as the failed quick-create row title", () => {
    const failedItem = item({
      type: "quick_create_failed",
      title: "Quick create failed",
      body: "agent finished without creating an issue",
      issue_id: null,
      details: {
        original_prompt: "Optimize QuickCapture UI\nand attached screenshot",
      },
    });

    expect(getInboxDisplayTitle(failedItem)).toBe(
      "Optimize QuickCapture UI and attached screenshot",
    );
  });

  it("uses the redacted failure detail for failed quick-create subtitles", () => {
    const failedItem = item({
      type: "quick_create_failed",
      body: "fallback body",
      details: { error: "CLI failed\nwith exit status 1" },
    });

    expect(getQuickCreateOutcomeDetail(failedItem)).toBe(
      "CLI failed with exit status 1",
    );
  });

  it("treats non-success quick-create outcomes as recoverable rows", () => {
    // Drives the original-prompt box and the "Edit as advanced form" recovery
    // affordance in inbox-page.tsx — cancelled and unconfirmed rows must keep both.
    expect(isQuickCreateOutcome("quick_create_failed")).toBe(true);
    expect(isQuickCreateOutcome("quick_create_cancelled")).toBe(true);
    expect(isQuickCreateOutcome("quick_create_unconfirmed")).toBe(true);
    expect(isQuickCreateOutcome("quick_create_done")).toBe(false);
    expect(isQuickCreateOutcome("new_comment")).toBe(false);
  });

  it("uses the original prompt as the cancelled quick-create row title", () => {
    const cancelledItem = item({
      type: "quick_create_cancelled",
      title: "Quick create cancelled",
      body: "Issue creation was cancelled. Your original input is saved below.",
      issue_id: null,
      details: { original_prompt: "Restore cancelled\nprompt" },
    });

    expect(getInboxDisplayTitle(cancelledItem)).toBe("Restore cancelled prompt");
  });

  it("uses the original prompt as the unconfirmed quick-create row title", () => {
    const unconfirmedItem = item({
      type: "quick_create_unconfirmed",
      title: "Quick create needs a check",
      body: "Couldn't confirm whether the issue was created.",
      issue_id: null,
      details: { original_prompt: "File a bug about\nthe flaky test" },
    });

    expect(getInboxDisplayTitle(unconfirmedItem)).toBe(
      "File a bug about the flaky test",
    );
  });

  it("keeps paused autopilot title and body on the same server fallback path", () => {
    expect(isAutopilotQuotaNotice("autopilot_paused")).toBe(false);
    expect(isAutopilotQuotaNotice("autopilot_quota_exceeded")).toBe(true);
    expect(isAutopilotQuotaNotice("app_tool_calls_quota_exceeded")).toBe(false);
  });

  // Both limit notices are titled in the reader's locale, not by the stored
  // English fallback.
  it("titles both limit notices from their type", () => {
    expect(isQuotaNotice("autopilot_quota_exceeded")).toBe(true);
    expect(isQuotaNotice("app_tool_calls_quota_exceeded")).toBe(true);
    expect(isQuotaNotice("autopilot_paused")).toBe(false);
  });
});

describe("quick-create failure display", () => {
  it("formats attachment file cards and images cleanly in quick-create row/hover titles", () => {
    expect(
      getInboxDisplayTitle(
        item({
          type: "quick_create_cancelled",
          issue_id: null,
          details: {
            original_prompt:
              "Check cancelled attachment refill\n\n!file[release-notes.txt](https://files.example.test/api/attachments/019876ea-9a91-7f21-a5c8-5d95e79f4e11/download)",
          },
        }),
      ),
    ).toBe("Check cancelled attachment refill 📎 release-notes.txt");

    expect(
      getInboxDisplayTitle(
        item({
          type: "quick_create_failed",
          issue_id: null,
          details: {
            original_prompt:
              "!file[report \\[v2\\].pdf](/api/attachments/019876ea-9a91-7f21-a5c8-5d95e79f4e11/download)",
          },
        }),
      ),
    ).toBe("📎 report [v2].pdf");

    expect(
      getInboxDisplayTitle(
        item({
          type: "quick_create_unconfirmed",
          issue_id: null,
          details: {
            original_prompt: "Check screenshot ![error-shot.png](https://cdn.example.test/error-shot.png?sig=1)",
          },
        }),
      ),
    ).toBe("Check screenshot 📎 error-shot.png");

    expect(
      getInboxDisplayTitle(
        item({
          type: "quick_create_failed",
          issue_id: null,
          details: {
            original_prompt: "Add the export button ![](/api/attachments/att-1/download)",
          },
        }),
      ),
    ).toBe("Add the export button");
  });

  it("caps a long prompt used as a title", () => {
    const prompt = "字".repeat(QUICK_CREATE_TITLE_MAX + 40);
    const title = getInboxDisplayTitle(
      item({ type: "quick_create_failed", issue_id: null, details: { original_prompt: prompt } }),
    );
    expect(Array.from(title)).toHaveLength(QUICK_CREATE_TITLE_MAX + 1);
    expect(title.endsWith("…")).toBe(true);
  });

  it("leaves a short prompt title whole", () => {
    expect(
      getInboxDisplayTitle(
        item({ type: "quick_create_unconfirmed", issue_id: null, details: { original_prompt: "Fix login" } }),
      ),
    ).toBe("Fix login");
  });

  it("reads the technical detail from details.error, then the body", () => {
    expect(
      getQuickCreateFailureTechnicalDetail(
        item({ type: "quick_create_failed", body: "body", details: { error: " boom " } }),
      ),
    ).toBe("boom");
    expect(
      getQuickCreateFailureTechnicalDetail(item({ type: "quick_create_failed", body: "agent offline" })),
    ).toBe("agent offline");
  });

  it("treats only one short line as a readable reason", () => {
    const failed = (error: string) => item({ type: "quick_create_failed", details: { error } });
    expect(getQuickCreateFailureReason(failed("an active issue already exists: JKY-30"))).toBe(
      "an active issue already exists: JKY-30",
    );
    expect(getQuickCreateFailureReason(failed("timeout; stderr: line one\nline two"))).toBe("");
    // The daemon joins a one-line stderr tail onto the message; still raw output.
    expect(
      getQuickCreateFailureReason(failed("codex app-server no progress timeout after 1m0s; codex stderr: ERROR boom")),
    ).toBe("");
    expect(getQuickCreateFailureReason(failed("openclaw exited (stderr: config lock held)"))).toBe("");
    expect(getQuickCreateFailureReason(failed("x".repeat(QUICK_CREATE_REASON_MAX)))).toBe(
      "x".repeat(QUICK_CREATE_REASON_MAX),
    );
    expect(getQuickCreateFailureReason(failed("x".repeat(QUICK_CREATE_REASON_MAX + 1)))).toBe("");
    expect(getQuickCreateFailureReason(item({ type: "quick_create_failed", body: null }))).toBe("");
    // Cancelled notices keep a fallback sentence in body; never surface it as an error.
    expect(
      getQuickCreateFailureTechnicalDetail(
        item({
          type: "quick_create_cancelled",
          body: "Issue creation was cancelled. Your original input is saved below.",
          details: {},
        }),
      ),
    ).toBe("");
    expect(
      getQuickCreateFailureTechnicalDetail(
        item({
          type: "quick_create_cancelled",
          body: "fallback",
          details: { error: "runtime access was revoked" },
        }),
      ),
    ).toBe("runtime access was revoked");
  });

  it("distinguishes quick-create outcome vs retryable predicates", () => {
    expect(isQuickCreateOutcome("quick_create_failed")).toBe(true);
    expect(isQuickCreateOutcome("quick_create_cancelled")).toBe(true);
    expect(isQuickCreateOutcome("quick_create_unconfirmed")).toBe(true);
    expect(isQuickCreateOutcome("quick_create_done")).toBe(false);

    expect(isQuickCreateRetryableOutcome("quick_create_failed")).toBe(true);
    expect(isQuickCreateRetryableOutcome("quick_create_cancelled")).toBe(true);
    expect(isQuickCreateRetryableOutcome("quick_create_unconfirmed")).toBe(false);
    expect(isQuickCreateRetryableOutcome("quick_create_done")).toBe(false);
  });
});

describe("resolveDetailItem", () => {
  // Rows the inbox keys by issue_id, plus one plain notification that has none
  // and is therefore keyed by its own id.
  const a = item({ id: "inbox-a", issue_id: "issue-a" });
  const b = item({ id: "inbox-b", issue_id: "issue-b" });
  const plain = item({ id: "inbox-plain", issue_id: null });
  const list = [a, b, plain];

  it("holds the row the pane is still on while the list has moved on", () => {
    expect(resolveDetailItem(list, "issue-b", "issue-a")).toBe(a);
  });

  it("shows the live selection once the pane has caught up", () => {
    expect(resolveDetailItem(list, "issue-b", "issue-b")).toBe(b);
  });

  it("keys a notification without an issue by its own id", () => {
    expect(resolveDetailItem(list, "inbox-plain", "inbox-plain")).toBe(plain);
  });

  // Archive moves the selection to the neighbour and drops the actioned row in
  // the same commit, so the deferred key resolves to nothing. Holding that miss
  // would blink the empty state between the two issues.
  it("falls forward to the live selection when the held row is gone", () => {
    expect(resolveDetailItem([b, plain], "issue-b", "issue-a")).toBe(b);
  });

  it("stays empty while the first selection is still rendering", () => {
    expect(resolveDetailItem(list, "issue-a", "")).toBeNull();
  });

  it("stays empty when the selection is cleared and the pane agrees", () => {
    expect(resolveDetailItem(list, "", "")).toBeNull();
  });

  // Deep link to a notification that is not in this user's inbox: the page
  // redirects to the issue page, and the pane must not invent a row meanwhile.
  it("resolves nothing when neither key is in the list", () => {
    expect(resolveDetailItem(list, "issue-gone", "issue-also-gone")).toBeNull();
  });
});

describe("inboxItemIssueHref", () => {
  const p = paths.workspace("acme");
  const href = (over: Partial<InboxItem>) => inboxItemIssueHref(p, item({ issue_identifier: "MUL-7", ...over }), "issue-1");

  it("links to the comment, run or app request the notification is about", () => {
    expect(href({ type: "mentioned", details: { comment_id: "c-1" } })).toBe("/acme/issues/MUL-7#comment-c-1");
    expect(href({ type: "task_failed", details: { task_id: "t-1" } })).toBe("/acme/issues/MUL-7#comment-t-1");
    expect(href({ type: "app_action_requested", details: { request_id: "r-1" } })).toBe("/acme/issues/MUL-7#app-request-r-1");
  });

  it("links to the issue itself for a notification without a place of its own", () => {
    expect(href({ type: "status_changed", details: { from: "todo", to: "done" } })).toBe("/acme/issues/MUL-7");
    expect(href({ type: "status_changed", details: { comment_id: "c-2" }, comment_id_borrowed: true })).toBe("/acme/issues/MUL-7");
    expect(href({ type: "task_failed", details: { task_id: "t-1", comment_id: "c-2" }, comment_id_borrowed: true }))
      .toBe("/acme/issues/MUL-7#comment-t-1");
  });
});

describe("inboxRowHref", () => {
  const p = paths.workspace("acme");

  it("opens an issue's notification on the Inbox page, keyed by the issue", () => {
    expect(inboxRowHref(p, item({ issue_identifier: "MUL-7", details: { comment_id: "c-1" } })))
      .toBe("/acme/inbox?issue=issue-1");
  });

  it("opens an issue-less notification by its own id, on the tab it is listed in", () => {
    expect(inboxRowHref(p, item({ id: "n-1", issue_id: null }))).toBe("/acme/inbox?issue=n-1");
    expect(inboxRowHref(p, item({}), "archived")).toBe("/acme/inbox?view=archived&issue=issue-1");
  });
});

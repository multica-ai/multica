import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import type { TimelineEntry } from "@multica/core/types";
import { useCommentBodyFoldStore, useCommentDraftStore } from "@multica/core/issues/stores";
import { renderWithI18n } from "../../test/i18n";

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Lambda" }),
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => null,
}));

vi.mock("../../editor", () => ({
  ReadonlyContent: ({ content }: { content: string }) => (
    <div>
      {content.split("\n").map((line, i) => {
        if (line.startsWith("## ")) return <h2 key={i}>{line.slice(3)}</h2>;
        if (line.startsWith("### ")) return <h3 key={i}>{line.slice(4)}</h3>;
        return line ? <p key={i}>{line}</p> : null;
      })}
    </div>
  ),
}));

import { CommentReaderModal } from "./comment-reader-modal";

function makeEntry(overrides: Partial<TimelineEntry> = {}): TimelineEntry {
  return {
    type: "comment",
    id: "comment-reader-1",
    actor_type: "agent",
    actor_id: "agent-1",
    actor_name: "Lambda",
    content: "## Summary\nKey finding\n## Comparison\nTable details\n## Next steps\nAction plan",
    parent_id: null,
    comment_type: "comment",
    reactions: [],
    attachments: [],
    created_at: "2026-12-07T09:00:00Z",
    updated_at: "2026-12-07T09:00:00Z",
    revision: 1,
    ...overrides,
  };
}

afterEach(() => {
  vi.restoreAllMocks();
  useCommentBodyFoldStore.getState().reset();
  useCommentDraftStore.getState().clearDraft("reply:issue-1:comment-reader-1");
});

describe("CommentReaderModal", () => {
  it("renders outline for >=3 headings, tracks activeReaderCommentId, and closes on Escape", async () => {
    const onClose = vi.fn();
    const onLocate = vi.fn();

    const { rerender } = renderWithI18n(
      <CommentReaderModal
        open
        entry={makeEntry()}
        issueId="issue-1"
        draftKey="reply:issue-1:comment-reader-1"
        currentUserId="user-1"
        onClose={onClose}
        onLocate={onLocate}
      />,
    );

    expect(screen.getByRole("dialog")).toBeTruthy();
    expect(useCommentBodyFoldStore.getState().activeReaderCommentId).toBe("comment-reader-1");

    // Outline appears with all 3 headings
    await waitFor(() => {
      expect(screen.getByRole("navigation", { name: "Outline" })).toBeTruthy();
    });
    expect(screen.getByRole("button", { name: "Summary" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Comparison" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Next steps" })).toBeTruthy();

    // Locate triggers onLocate with comment id
    fireEvent.click(screen.getByRole("button", { name: "Jump to comment" }));
    expect(onLocate).toHaveBeenCalledWith("comment-reader-1");

    // Escape closes reader when no inner overlay is open
    fireEvent.keyDown(document, { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(1);

    rerender(
      <CommentReaderModal
        open={false}
        entry={null}
        issueId="issue-1"
        draftKey="reply:issue-1:comment-reader-1"
        currentUserId="user-1"
        onClose={onClose}
      />,
    );
    expect(useCommentBodyFoldStore.getState().activeReaderCommentId).toBeNull();
  });

  it("hides outline when fewer than 3 headings exist and displays draft annotations pill", () => {
    const draftKey = "reply:issue-1:comment-reader-1" as const;
    useCommentDraftStore.getState().addAnnotation(draftKey, {
      id: "ann-1",
      sourceCommentId: "comment-reader-1",
      sourceActorName: "Lambda",
      sourceRevision: 1,
      quote: "Key finding",
      start: 0,
      prefix: "",
      suffix: "",
      note: "Check edge case",
    });

    const onFocusReply = vi.fn();
    renderWithI18n(
      <CommentReaderModal
        open
        entry={makeEntry({ content: "## Summary\nKey finding only" })}
        issueId="issue-1"
        draftKey={draftKey}
        currentUserId="user-1"
        onClose={vi.fn()}
        onFocusReply={onFocusReply}
      />,
    );

    expect(screen.queryByRole("navigation", { name: "Outline" })).toBeNull();
    expect(screen.getByRole("button", { name: /1 annotation/i })).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Reply" }));
    expect(onFocusReply).toHaveBeenCalledTimes(1);
  });

  it("closes in-reader FindBar on first Escape before closing the reader modal", () => {
    const onClose = vi.fn();
    renderWithI18n(
      <CommentReaderModal
        open
        entry={makeEntry()}
        issueId="issue-1"
        draftKey="reply:issue-1:comment-reader-1"
        currentUserId="user-1"
        onClose={onClose}
      />,
    );

    // Open in-reader find bar
    fireEvent.click(screen.getByRole("button", { name: "Find in comment" }));
    expect(screen.getByRole("search")).toBeTruthy();

    // First Escape closes FindBar, not the reader
    fireEvent.keyDown(document, { key: "Escape" });
    expect(onClose).not.toHaveBeenCalled();
  });

  it("moves focus into the reader dialog on open and restores focus to the trigger on close", () => {
    const trigger = document.createElement("button");
    trigger.textContent = "Open reader";
    document.body.appendChild(trigger);
    trigger.focus();
    expect(document.activeElement).toBe(trigger);

    const { rerender } = renderWithI18n(
      <CommentReaderModal
        open
        entry={makeEntry()}
        issueId="issue-1"
        draftKey="reply:issue-1:comment-reader-1"
        currentUserId="user-1"
        onClose={vi.fn()}
      />,
    );

    const dialog = screen.getByRole("dialog");
    expect(dialog.contains(document.activeElement)).toBe(true);

    rerender(
      <CommentReaderModal
        open={false}
        entry={null}
        issueId="issue-1"
        draftKey="reply:issue-1:comment-reader-1"
        currentUserId="user-1"
        onClose={vi.fn()}
      />,
    );

    expect(document.activeElement).toBe(trigger);
    trigger.remove();
  });

  it("shows deleted placeholder when the comment is deleted while open", () => {
    renderWithI18n(
      <CommentReaderModal
        open
        entry={makeEntry({ content: "", deleted_at: "2026-12-07T09:05:00Z" })}
        issueId="issue-1"
        draftKey="reply:issue-1:comment-reader-1"
        currentUserId="user-1"
        onClose={vi.fn()}
      />,
    );

    expect(screen.getByText("This comment was deleted")).toBeTruthy();
  });
});

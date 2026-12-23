import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import { forwardRef, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { resetAllRegisteredDrafts } from "@multica/core/drafts";
import { useCommentDraftStore } from "@multica/core/issues/stores";
import type { TimelineEntry } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";

// Who holds a thread's annotations as its questions open and close (MUL-12053).

vi.mock("@multica/core/api", () => ({
  api: { uploadFile: vi.fn() },
  dispatchReasonCode: () => undefined,
  errorCode: () => undefined,
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ push: vi.fn(), pathname: "/acme/issues", getShareableUrl: (p: string) => p }),
}));
vi.mock("@multica/core/permissions", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/permissions")>()),
  useIsGuest: () => false,
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/workspace/hooks", () => ({ useActorName: () => ({ getActorName: () => "Ada" }) }));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("../hooks/use-comment-trigger-preview", () => ({
  useCommentTriggerPreview: () => ({ agents: [], blocked: [] }),
}));
vi.mock("../../editor", async () => ({
  ...(await vi.importActual<typeof import("../../editor/use-upload-gate")>("../../editor/use-upload-gate")),
  ...(await vi.importActual<typeof import("../../editor/use-lazy-editor")>("../../editor/use-lazy-editor")),
  ...(await vi.importActual<typeof import("../../editor/use-composer-submit")>("../../editor/use-composer-submit")),
  useEditorUpload: () => ({ uploadWithToast: vi.fn(), upload: vi.fn(), uploading: false }),
  useFileDropZone: () => ({ isDragOver: false, dropZoneProps: {} }),
  FileDropOverlay: () => null,
  ReadonlyContent: ({ content }: { content: string }) => <div>{content}</div>,
  Attachment: () => null,
  AttachmentDownloadProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
  ContentEditor: forwardRef(function MockContentEditor() { return <textarea data-testid="editor" />; }),
}));

import { CommentCard } from "./comment-card";

function comment(id: string, extra: Partial<TimelineEntry> = {}): TimelineEntry {
  return {
    type: "comment", id, actor_type: "agent", actor_id: "agent-1", content: id,
    parent_id: id === "root" ? null : "root", comment_type: "comment", reactions: [], attachments: [],
    created_at: "2026-12-24T07:00:00Z", updated_at: "2026-12-24T07:00:00Z", revision: 1, ...extra,
  };
}
const question = (id: string, extra: Partial<TimelineEntry> = {}) => comment(id, {
  question: { questions: [{ id: "scope", type: "single", title: id, allow_other: false, options: [{ id: "a", label: "A" }, { id: "b", label: "B" }] }] },
  ...extra,
});
const closed = { question_answered_at: "2026-12-24T07:01:00Z" };

function view(replies: TimelineEntry[], qc: QueryClient) {
  return (
    <QueryClientProvider client={qc}>
      <CommentCard issueId="issue-1" replyScrollParent={null} entry={comment("root")} replies={replies}
        currentUserId="user-1" onReply={vi.fn().mockResolvedValue(true)} onEdit={vi.fn().mockResolvedValue(undefined)}
        onDelete={vi.fn()} onToggleReaction={vi.fn()} onCopyLink={vi.fn()} onCreateSubIssue={vi.fn()} />
    </QueryClientProvider>
  );
}

/** The question whose card shows the annotations, or "reply" for the reply box. */
function holder() {
  const chips = screen.getAllByRole("button", { name: /1 annotation/i });
  expect(chips).toHaveLength(1);
  return chips[0]!.closest("[data-open-question-id]")?.getAttribute("data-open-question-id") ?? "reply";
}

beforeEach(() => resetAllRegisteredDrafts());
afterEach(() => resetAllRegisteredDrafts());

it("gives the annotations to the newest open question, and to the reply box when none is left", () => {
  useCommentDraftStore.getState().addAnnotation("reply:issue-1:root", {
    id: "a-1", sourceCommentId: "root", sourceActorName: "Ada", quote: "root", note: "Use the inbox", start: 0, prefix: "", suffix: "",
  });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const { rerender } = renderWithI18n(view([question("q-1"), question("q-2")], qc));
  expect(holder()).toBe("q-2");

  // Someone else answers the newest one, then the other is dismissed.
  rerender(view([question("q-1"), question("q-2", closed)], qc));
  expect(holder()).toBe("q-1");
  rerender(view([question("q-1", { ...closed, question_dismissed: true }), question("q-2", closed)], qc));
  expect(holder()).toBe("reply");
});

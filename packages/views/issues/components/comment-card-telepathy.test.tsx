import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen } from "@testing-library/react";
import { forwardRef, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { issueKeys } from "@multica/core/issues/queries";
import type { AgentTask, Telepathy, TimelineEntry } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";

// Telepathy in an issue thread: the agent's carrier comment draws the card in
// place of its body, liveness follows the run in the issue's task list, and a
// person's sensitive reply shows a lock line instead of its stored text.

const mutateAsync = vi.hoisted(() => vi.fn());
const toastError = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/permissions", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/permissions")>()),
  useIsGuest: () => false,
}));
vi.mock("@multica/core/api", () => ({
  api: { uploadFile: vi.fn(), listTasksByIssue: vi.fn().mockResolvedValue([]) },
  ApiError: class ApiError extends Error {
    constructor(message: string, public status: number) {
      super(message);
    }
  },
  dispatchReasonCode: () => undefined,
  errorCode: () => undefined,
}));
vi.mock("@multica/core/issues/mutations", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/issues/mutations")>()),
  useReplyToIssueTelepathy: () => ({ mutateAsync, isPending: false }),
}));
vi.mock("@multica/core/auth", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/auth")>()),
  useAuthStore: (select: (s: { user: { id: string } }) => unknown) => select({ user: { id: "user-1" } }),
}));
vi.mock("sonner", () => ({ toast: { error: toastError, warning: vi.fn(), success: vi.fn() } }));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({
    push: vi.fn(),
    pathname: "/acme/issues",
    getShareableUrl: (p: string) => `https://app.example${p}`,
  }),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (type: string) => (type === "agent" ? "Lambda" : "Ada"),
  }),
}));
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
  ContentEditor: forwardRef(function MockContentEditor() {
    return <textarea data-testid="editor" />;
  }),
}));

import { CommentCard } from "./comment-card";

const ISSUE = "issue-1";

const telepathy: Telepathy = {
  id: "tp-1",
  task_id: "task-1",
  agent_id: "agent-1",
  source: "tool",
  kind: "ask",
  sensitive_reply: false,
  run_live: true,
  waiting: false,
  status: "open",
};

function comment(id: string, parentId: string | null, extra: Partial<TimelineEntry> = {}): TimelineEntry {
  return {
    type: "comment",
    id,
    actor_type: "member",
    actor_id: "user-1",
    content: `body ${id}`,
    parent_id: parentId,
    comment_type: "comment",
    reactions: [],
    attachments: [],
    created_at: "2026-12-18T10:00:00Z",
    updated_at: "2026-12-18T10:00:00Z",
    revision: 1,
    ...extra,
  };
}

const carrier = (extra: Partial<Telepathy> = {}) =>
  comment("carrier", null, {
    actor_type: "agent",
    actor_id: "agent-1",
    content: "Which staging account should I use?",
    telepathy: { ...telepathy, ...extra },
  });

function task(status: AgentTask["status"]): AgentTask {
  return { id: "task-1", agent_id: "agent-1", issue_id: ISSUE, status } as AgentTask;
}

function renderThread(root: TimelineEntry, replies: TimelineEntry[] = [], tasks?: AgentTask[]) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  if (tasks) qc.setQueryData(issueKeys.tasks(ISSUE), tasks);
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <CommentCard
        issueId={ISSUE}
        entry={root}
        replies={replies}
        currentUserId="user-1"
        onReply={vi.fn().mockResolvedValue(true)}
        onEdit={vi.fn().mockResolvedValue(undefined)}
        onDelete={vi.fn()}
        onToggleReaction={vi.fn()}
      />
    </QueryClientProvider>,
  );
}

describe("CommentCard — Telepathy", () => {
  beforeEach(() => {
    mutateAsync.mockReset();
    mutateAsync.mockResolvedValue({ id: "reply-1" });
    toastError.mockReset();
  });

  it("draws the agent's carrier comment as a Telepathy card that replies under it", async () => {
    renderThread(carrier(), [], [task("running")]);
    const card = screen.getByTestId("telepathy-card");
    expect(card.getAttribute("data-telepathy-id")).toBe("tp-1");
    expect(card.textContent).toContain("Which staging account should I use?");
    expect(screen.getByTestId("telepathy-state").textContent).toContain("Goes into the live run");

    fireEvent.change(screen.getByTestId("telepathy-reply-input"), { target: { value: "staging-2" } });
    await act(async () => {
      fireEvent.click(screen.getByTestId("telepathy-send"));
    });
    expect(mutateAsync).toHaveBeenCalledWith({
      carrierCommentId: "carrier",
      telepathyId: "tp-1",
      content: "staging-2",
      sensitive: false,
    });
  });

  it("follows the run in the issue's task list over the payload", () => {
    renderThread(carrier({ run_live: true, waiting: true }), [], [task("completed")]);
    expect(screen.getByTestId("telepathy-state").textContent).toContain("The run has ended. Your reply starts a new run.");
  });

  it("falls back to the payload when the task list lacks the run", () => {
    renderThread(carrier({ run_live: true, waiting: true }), [], []);
    const state = screen.getByTestId("telepathy-state").textContent;
    expect(state).toContain("Goes into the live run");
    expect(state).toContain("The agent is waiting for your reply");
  });

  it("tells the person when they may not reply to the run", async () => {
    const { ApiError } = await import("@multica/core/api");
    mutateAsync.mockRejectedValue(new ApiError("forbidden", 403, "Forbidden"));
    renderThread(carrier(), [], [task("running")]);
    fireEvent.change(screen.getByTestId("telepathy-reply-input"), { target: { value: "ok" } });
    await act(async () => {
      fireEvent.click(screen.getByTestId("telepathy-send"));
    });
    expect(toastError).toHaveBeenCalledWith("You can't reply to Lambda's run.");
    expect((screen.getByTestId("telepathy-reply-input") as HTMLTextAreaElement).value).toBe("ok");
  });

  it("shows a sensitive reply as a lock line and offers no edit", async () => {
    const reply = comment("reply-1", "carrier", {
      content: "Sensitive reply. Read it once with `multica telepathy read tp-1`.",
      telepathy_reply: { telepathy_id: "tp-1", sensitive: true, delivery: "run" },
    });
    renderThread(
      carrier({ status: "answered", reply: { author_id: "user-1", comment_id: "reply-1", sensitive: true, delivery: "run", replied_at: "2026-12-18T10:01:00Z" } }),
      [reply],
      [task("running")],
    );
    expect(screen.getByTestId("telepathy-sensitive-reply").textContent).toBe("Sensitive reply sent to the run");
    expect(screen.queryByText(/Read it once/)).toBeNull();
    expect(screen.getByTestId("telepathy-state").textContent).toContain("Answered by Ada");
    expect(screen.getByTestId("telepathy-state").textContent).toContain("Delivered to the live run");

    const menus = screen.getAllByRole("button", { name: "Comment actions" });
    fireEvent.click(menus[menus.length - 1]!);
    expect(await screen.findByText("Delete")).toBeTruthy();
    expect(screen.queryByText("Edit")).toBeNull();
  });

  it("renders an ordinary comment unchanged", () => {
    renderThread(comment("plain", null));
    expect(screen.queryByTestId("telepathy-card")).toBeNull();
    expect(screen.getByText("body plain")).toBeTruthy();
  });
});

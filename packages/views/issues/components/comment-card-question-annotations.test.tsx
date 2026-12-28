import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterAll, afterEach, beforeEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Editor } from "@tiptap/core";
import { ApiError } from "@multica/core/api";
import { resetAllRegisteredDrafts } from "@multica/core/drafts";
import { useCommentDraftStore } from "@multica/core/issues/stores";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import type { TimelineEntry } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";

// Who holds a thread's annotations as its questions open, close and are being
// answered (MUL-12053). Runs the real card, editors and mutations.

const answerCommentQuestion = vi.hoisted(() => vi.fn());
const cancelTask = vi.hoisted(() => vi.fn());
const listTasksByIssue = vi.hoisted(() => vi.fn());
const preview = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", async (original) => ({
  ...(await original<typeof import("@multica/core/api")>()),
  api: {
    answerCommentQuestion, cancelTask, listTasksByIssue, previewCommentTriggers: preview, getBaseUrl: () => "https://api.example.test",
    listTimeline: vi.fn(async () => []),
    listWorkspaces: vi.fn(async () => [{ id: "ws-1", slug: "test", name: "Test" }]),
    listMembers: vi.fn(async () => []), listAgents: vi.fn(async () => []), listSquads: vi.fn(async () => []),
    listQuickActions: vi.fn(async () => ({ quick_actions: [] })),
  },
}));
vi.mock("../../navigation", async (original) => ({
  ...(await original<typeof import("../../navigation")>()),
  useNavigation: () => ({ push: vi.fn(), pathname: "/test/issues", getShareableUrl: (p: string) => p }),
}));
vi.mock("@multica/core/permissions", async (original) => ({
  ...(await original<typeof import("@multica/core/permissions")>()),
  useIsGuest: () => false,
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/workspace/hooks", async (original) => ({
  ...(await original<typeof import("@multica/core/workspace/hooks")>()),
  useActorName: () => ({ getActorName: () => "Ada" }),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null, AgentStatusDot: () => null }));
vi.mock("sonner", () => ({ toast: { error: vi.fn(), warning: vi.fn() } }));

import { CommentCard } from "./comment-card";

const KEY = "reply:issue-1:root" as const;
const A = { id: "a-1", sourceCommentId: "root", sourceActorName: "Ada", quote: "root text", note: "Use the inbox", start: 0, prefix: "", suffix: "" };

function comment(id: string, extra: Partial<TimelineEntry> = {}): TimelineEntry {
  return {
    type: "comment", id, actor_type: "agent", actor_id: "agent-1", content: `${id} text`,
    parent_id: id === "root" ? null : "root", comment_type: "comment", reactions: [], attachments: [],
    created_at: "2026-12-24T07:00:00Z", updated_at: "2026-12-24T07:00:00Z", revision: 1, ...extra,
  };
}
const question = (id: string, extra: Partial<TimelineEntry> = {}) => comment(id, {
  question: { questions: [{ id: "scope", type: "single", title: id, allow_other: false, options: [{ id: "a", label: "A" }, { id: "b", label: "B" }] }] },
  ...extra,
});
const closed = { question_answered_at: "2026-12-24T07:01:00Z" };

function mount(replies: TimelineEntry[]) {
  const onReply = vi.fn().mockResolvedValue("published");
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(["workspaces", "list"], [{ id: "ws-1", slug: "test", name: "Test" }]);
  const view = (rows: TimelineEntry[]) => (
    <QueryClientProvider client={qc}><WorkspaceSlugProvider slug="test">
      <CommentCard issueId="issue-1" replyScrollParent={null} entry={comment("root")} replies={rows}
        currentUserId="user-1" onReply={onReply} onEdit={vi.fn().mockResolvedValue(undefined)}
        onDelete={vi.fn()} onToggleReaction={vi.fn()} onCopyLink={vi.fn()} onCreateSubIssue={vi.fn()} />
    </WorkspaceSlugProvider></QueryClientProvider>
  );
  const result = renderWithI18n(view(replies));
  return { ...result, onReply, update: (rows: TimelineEntry[]) => result.rerender(view(rows)) };
}

const annotations = () => useCommentDraftStore.getState().getAnnotations(KEY);
const submit = () => screen.getByTestId("agent-question-submit") as HTMLButtonElement;
const marker = () => screen.queryByRole("button", { name: "Edit annotation 1" });

/** The question whose card shows the annotations, or "reply" for the reply box. */
function holder() {
  const chips = screen.getAllByRole("button", { name: "1 annotation" });
  expect(chips).toHaveLength(1);
  return chips[0]!.closest("[data-open-question-id]")?.getAttribute("data-open-question-id") ?? "reply";
}

/** An answer that stays in flight until the test settles it. */
function deferAnswer() {
  let resolve!: (value: unknown) => void;
  let reject!: (error: unknown) => void;
  answerCommentQuestion.mockImplementationOnce(() => new Promise((res, rej) => { resolve = res; reject = rej; }));
  return {
    accept: (id: string) => act(async () => resolve({
      question: { ...question(id, closed), author_type: "agent", author_id: "agent-1", issue_id: "issue-1" },
      answer: {
        ...comment("answer"), author_type: "member", author_id: "user-1", issue_id: "issue-1",
        question_answer: { question_comment_id: id, answers: [], annotations: answerCommentQuestion.mock.calls[0]![3] },
      },
    })),
    fail: () => act(async () => reject(new ApiError("boom", 500, "Internal Server Error"))),
  };
}

function selectText(container: HTMLElement, id: string) {
  const source = container.querySelector<HTMLElement>(`[data-comment-content="${id}"]`)!;
  fireEvent.pointerDown(source);
  const range = document.createRange(); range.selectNodeContents(source);
  act(() => { window.getSelection()!.removeAllRanges(); window.getSelection()!.addRange(range); });
  fireEvent.pointerUp(source);
}
const setText = (el: HTMLElement, text: string) => act(async () => {
  (el as HTMLElement & { editor: Editor }).editor.commands.setContent(text, { contentType: "markdown" });
});

beforeEach(() => {
  resetAllRegisteredDrafts();
  vi.clearAllMocks();
  preview.mockResolvedValue({ agents: [], blocked: [] });
  listTasksByIssue.mockResolvedValue([]);
  Object.defineProperty(document.documentElement, "clientWidth", { configurable: true, value: 1024 });
  Object.defineProperty(document.documentElement, "clientHeight", { configurable: true, value: 768 });
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(10, 10, 600, 400));
  Range.prototype.getBoundingClientRect = function () { return this.collapsed ? new DOMRect() : new DOMRect(10, 10, 120, 20); };
  Range.prototype.getClientRects = function () { return [this.getBoundingClientRect()] as unknown as DOMRectList; };
  useCommentDraftStore.getState().addAnnotation(KEY, A);
});
afterEach(() => { vi.restoreAllMocks(); resetAllRegisteredDrafts(); });
// Drain @tiptap/react's deferred editor.destroy() before jsdom goes away.
afterAll(() => new Promise<void>((resolve) => setTimeout(resolve, 50)));

it("gives the annotations to the newest open question, and to the reply box when none is left", () => {
  const { update } = mount([question("q-1"), question("q-2")]);
  expect(holder()).toBe("q-2");

  // Someone else answers the newest one, then the other is dismissed.
  update([question("q-1"), question("q-2", closed)]);
  expect(holder()).toBe("q-1");
  update([question("q-1", { ...closed, question_dismissed: true }), question("q-2", closed)]);
  expect(holder()).toBe("reply");
});

it("locks the annotations it is sending, and unlocks them for a retry when the answer fails", async () => {
  const first = deferAnswer();
  mount([question("q-1")]);
  await waitFor(() => expect(marker()).toBeTruthy());

  fireEvent.click(submit());
  await waitFor(() => expect(submit()).toBeDisabled());
  // The numbered marker in the source text would edit what is on its way.
  await waitFor(() => expect(marker()).toBeNull());

  await first.fail();
  await waitFor(() => expect(submit()).toBeEnabled());
  expect(annotations()).toEqual([A]);
  fireEvent.click(await screen.findByRole("button", { name: "Edit annotation 1" }));
  const note = await screen.findByRole("textbox", { name: "Comment" });
  await setText(note, "Use the inbox instead");

  // The retry takes the edited note, and only then is it gone.
  const retry = deferAnswer();
  fireEvent.click(submit());
  await waitFor(() => expect(answerCommentQuestion).toHaveBeenCalledTimes(2));
  expect(answerCommentQuestion.mock.calls[1]![3]).toEqual([{ quote: "root text", note: "Use the inbox instead" }]);
  answerCommentQuestion.mock.calls.shift();
  await retry.accept("q-1");
  await waitFor(() => expect(annotations()).toEqual([]));
});

it("sends a plain reply but no annotation while the answer carrying them is in flight", async () => {
  const request = deferAnswer();
  const { container, onReply, update } = mount([question("q-1")]);
  fireEvent.click(submit());
  await waitFor(() => expect(submit()).toBeDisabled());

  // A new selection has no popup to send the held annotations from.
  selectText(container, "q-1");
  await expect(screen.findByRole("button", { name: "Add to answer" }, { timeout: 300 })).rejects.toThrow();
  // Nor does a question asked meanwhile take them over.
  update([question("q-1"), question("q-2")]);
  expect(holder()).toBe("q-1");

  fireEvent.click(screen.getByTestId("reply-composer-shell"));
  const editor = await waitFor(() => {
    const el = container.querySelector<HTMLElement>(".group\\/editor [contenteditable=true]");
    expect(el).toBeTruthy();
    return el!;
  });
  await setText(editor, "One more thing");
  await waitFor(() => expect(screen.getByRole("button", { name: "Send" })).toBeEnabled());
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  await waitFor(() => expect(onReply).toHaveBeenCalledTimes(1));
  expect(onReply.mock.calls[0]!.slice(0, 2)).toEqual(["root", "One more thing"]);
  expect(annotations()).toEqual([A]);

  await request.accept("q-1");
  await waitFor(() => expect(annotations()).toEqual([]));
});

it("does not answer with annotations the popup is already sending as a reply", async () => {
  // Stopping the running turn first keeps the popup's send in flight.
  let stopped!: (task: unknown) => void;
  const turn = {
    id: "turn-1", agent_id: "agent-1", issue_id: "issue-1", status: "running", priority: 0,
    created_at: "2026-12-24T07:00:00Z", dispatched_at: null, started_at: "2026-12-24T07:00:01Z",
    completed_at: null, result: null, error: null, supplement_capability: "task-supplement-v1", can_supplement: true,
  };
  listTasksByIssue.mockResolvedValue([turn]);
  cancelTask.mockImplementation(() => new Promise((resolve) => { stopped = resolve; }));
  preview.mockResolvedValue({ agents: [{ id: "agent-1", name: "Ada", source: "thread_parent", reason: "" }], blocked: [] });
  const { onReply } = mount([question("q-1")]);

  fireEvent.click(await screen.findByRole("button", { name: "Edit annotation 1" }));
  const note = await screen.findByRole("textbox", { name: "Comment" });
  const popup = within(note.closest<HTMLElement>("[data-reply-annotation-overlay]")!);
  fireEvent.click(await popup.findByRole("button", { name: /^Ada trigger/ }));
  fireEvent.click(await screen.findByRole("menuitemradio", { name: /Stop and start over/ }));
  fireEvent.click(await popup.findByRole("button", { name: /Stop and send/ }));
  await waitFor(() => expect(cancelTask).toHaveBeenCalled());

  fireEvent.click(submit());
  await act(async () => stopped({ ...turn, status: "cancelled" }));
  await waitFor(() => expect(onReply).toHaveBeenCalledTimes(1));
  expect(onReply.mock.calls[0]![1]).toBe("> root text\n\nUse the inbox");
  expect(answerCommentQuestion).not.toHaveBeenCalled();
  await waitFor(() => expect(annotations()).toEqual([]));
});

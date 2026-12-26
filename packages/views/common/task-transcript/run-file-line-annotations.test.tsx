// @vitest-environment jsdom
import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { forwardRef, useImperativeHandle, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, ApiError } from "@multica/core/api";
import type { RunFileChange, RunFileChanges } from "@multica/core/agents/file-changes";
import { useCommentDraftStore } from "@multica/core/issues/stores";
import type { ReplyAnnotation } from "@multica/core/drafts/reply-annotation";
import { renderWithI18n } from "../../test/i18n";
import { RunFileDiffView } from "./run-file-diff-view";
import {
  RunAnnotationBar,
  RunAnnotationsScope,
  type RunAnnotationTarget,
  type RunAnnotationsValue,
} from "./run-diff-annotations";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    listRunFileChanges: vi.fn(),
    getRunFileChangeBody: vi.fn(),
    listRuntimes: vi.fn(),
    createComment: vi.fn(),
  },
}));
const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));
vi.mock("sonner", () => ({ toast }));
// Who receives the reply is the issues suite's concern; here it reaches the agent.
const triggerPreview = vi.hoisted(() => vi.fn((_: { content: string }) => ({ agents: [], blocked: [], hasAllMembersMention: false, isCurrent: true })));
vi.mock("../../issues/hooks/use-comment-trigger-preview", () => ({
  useCommentTriggerPreview: triggerPreview,
  commentTriggerPreviewSignature: (content: string) => content,
}));
// A plain textarea stands in for the rich note editor.
vi.mock("../../editor", async (importOriginal) => {
  const actual = await importOriginal<object>();
  const ContentEditor = forwardRef(function ContentEditor(
    props: { defaultValue?: string; ariaLabel?: string; onUpdate?: (v: string) => void; onEnter?: () => void; onSubmit?: () => void },
    ref,
  ) {
    const [value, setValue] = useState(props.defaultValue ?? "");
    useImperativeHandle(ref, () => ({
      getMarkdown: () => value,
      flushPendingUpdate: () => null,
      insertText: () => true,
      focus: () => {},
    }));
    return (
      <textarea
        aria-label={props.ariaLabel}
        value={value}
        onChange={(event) => {
          setValue(event.target.value);
          props.onUpdate?.(event.target.value);
        }}
        onKeyDown={(event) => {
          if (event.key !== "Enter" || event.shiftKey) return;
          event.preventDefault();
          if (event.metaKey || event.ctrlKey) props.onSubmit?.();
          else props.onEnter?.();
        }}
      />
    );
  });
  return { ...actual, ContentEditor };
});

const file: RunFileChange = {
  id: "f1",
  rootId: "r1",
  path: "src/client.ts",
  change: "modified",
  beforeBytes: 4,
  afterBytes: 9,
  beforeMode: "100644",
  afterMode: "100644",
  binary: false,
  bodyStatus: "available",
  reason: "",
  bodySha256: "digest-1",
};
const page: RunFileChanges = {
  collectionId: "col",
  status: "ready",
  reason: "",
  scope: "registered_workdir_roots",
  roots: [{ id: "r1", label: "repo", kind: "git", coverage: "complete", reason: "" }],
  files: [file],
  filesTotal: 1,
  totalsComplete: true,
  nextCursor: null,
};
const target: RunAnnotationTarget = {
  issueId: "issue-1",
  taskId: "3f2a9c10-0000-4000-8000-000000000000",
  draftKey: "reply:issue-1:root-1",
  replyCommentId: "result-1",
  agentName: "Fixture Worker",
  threadLabel: "Fix the client",
};
const draftKey = target.draftKey;

function savedNote(overrides: Partial<ReplyAnnotation> = {}, digest = "digest-1"): ReplyAnnotation {
  return {
    id: crypto.randomUUID(),
    sourceCommentId: "result-1",
    sourceActorName: "Fixture Worker",
    quote: "new",
    note: "Keep the old name.",
    start: 1,
    prefix: "",
    suffix: "",
    diff: {
      taskId: target.taskId, collectionId: "col", fileId: "f1", path: "src/client.ts",
      start: { side: "after", line: 1 }, end: { side: "after", line: 1 }, after: [1, 1], bodySha256: digest,
    },
    ...overrides,
  };
}

function renderPanel({
  withTarget = true,
  narrow = false,
  sourceChanged = () => false,
}: { withTarget?: boolean; narrow?: boolean; sourceChanged?: (annotation: ReplyAnnotation) => boolean } = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <RunAnnotationsScope target={withTarget ? target : null} multiRoot={false}>
        {(value: RunAnnotationsValue | null) => (
          <>
            <RunFileDiffView taskId={target.taskId} agentName="Fixture Worker" onBack={() => {}} />
            {value ? <RunAnnotationBar value={value} narrow={narrow} sourceChanged={sourceChanged} onGoToReply={() => {}} /> : null}
          </>
        )}
      </RunAnnotationsScope>
    </QueryClientProvider>,
  );
}

async function openFile() {
  const title = await screen.findByTitle("repo / src/client.ts");
  fireEvent.click(title.closest("button")!);
}

beforeEach(() => {
  useCommentDraftStore.setState({ drafts: {} });
  vi.mocked(api.listRunFileChanges).mockResolvedValue(page);
  vi.mocked(api.getRunFileChangeBody).mockResolvedValue({ ...file, before: "old\n", after: "new\n" });
  vi.mocked(api.listRuntimes).mockResolvedValue([]);
});
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("annotating a run's changed lines", () => {
  it("adds a note on a line: a Pending card under the line, the file count, and the stored anchor", async () => {
    renderPanel();
    await openFile();
    const line = await screen.findByRole("button", { name: "Annotate new line 1" });
    fireEvent.pointerDown(line, { button: 0 });
    fireEvent.pointerUp(document);

    const composer = await screen.findByTestId("run-diff-annotation-composer");
    // A GitHub-style form: the header names the line; the code is not quoted again.
    expect(composer).toHaveTextContent("Comment on line +1");
    expect(composer).not.toHaveTextContent("new");
    expect(within(composer).getByRole("button", { name: "Cancel" })).toBeInTheDocument();
    expect(within(composer).getByRole("button", { name: "Send" })).toBeDisabled();
    const add = within(composer).getByRole("button", { name: "Add annotation" });
    expect(add).toBeDisabled();
    // Split view: the form sits in the after side's column, the before column stays empty.
    const row = composer.closest("[data-diff-thread-row]")!;
    expect(row.firstElementChild).toHaveAttribute("aria-hidden");
    fireEvent.change(within(composer).getByLabelText("Comment"), { target: { value: "Use a constant." } });
    fireEvent.click(add);

    const [saved] = useCommentDraftStore.getState().getAnnotations(draftKey);
    expect(saved).toMatchObject({
      note: "Use a constant.",
      quote: "new",
      sourceCommentId: "result-1",
      diff: { fileId: "f1", collectionId: "col", after: [1, 1], bodySha256: "digest-1", taskId: target.taskId },
    });
    expect(useCommentDraftStore.getState().drafts[draftKey]?.replyTarget?.commentId).toBe("result-1");
    expect(screen.queryByTestId("run-diff-annotation-composer")).not.toBeInTheDocument();
    const card = screen.getByTestId("run-diff-annotation-card");
    expect(card).toHaveTextContent("You");
    expect(card).toHaveTextContent("Pending");
    expect(card).toHaveTextContent("#1");
    expect(card).toHaveTextContent("line +1");
    expect(card).toHaveTextContent("Use a constant.");
    expect(within(card).getByRole("button", { name: "Annotation 1 actions" })).toBeInTheDocument();
    expect(screen.getByTestId("run-file-diff-note-count")).toHaveTextContent("1 annotation");
    expect(screen.getByTestId("run-annotation-bar")).toHaveTextContent("Reply to Fixture Worker in “Fix the client”");
    // Focus goes back to the line after Add.
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Annotate new line 1" })));
  });

  it("previews the reply's recipients with the note being written, before it is added", async () => {
    renderPanel();
    await openFile();
    fireEvent.pointerDown(await screen.findByRole("button", { name: "Annotate new line 1" }), { button: 0 });
    fireEvent.pointerUp(document);
    const form = await screen.findByTestId("run-diff-annotation-composer");
    fireEvent.change(within(form).getByLabelText("Comment"), { target: { value: "Name it after the package." } });
    await waitFor(() =>
      expect(triggerPreview.mock.calls.some(([args]) => args.content.includes("Name it after the package."))).toBe(true),
    );
  });

  it("edits and deletes a saved note from its menu", async () => {
    useCommentDraftStore.getState().addAnnotation(draftKey, savedNote());
    renderPanel();
    await openFile();
    const card = await screen.findByTestId("run-diff-annotation-card");
    fireEvent.click(within(card).getByRole("button", { name: "Annotation 1 actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Edit" }));

    const form = await screen.findByTestId("run-diff-annotation-composer");
    expect(form).toHaveTextContent("Pending");
    expect(within(form).getByRole("button", { name: "Delete" })).toBeInTheDocument();
    fireEvent.change(within(form).getByLabelText("Comment"), { target: { value: "Keep the old name, please." } });
    fireEvent.click(within(form).getByRole("button", { name: "Save" }));
    expect(useCommentDraftStore.getState().getAnnotations(draftKey)[0]?.note).toBe("Keep the old name, please.");

    const saved = await screen.findByTestId("run-diff-annotation-card");
    fireEvent.click(within(saved).getByRole("button", { name: "Annotation 1 actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));
    expect(useCommentDraftStore.getState().getAnnotations(draftKey)).toHaveLength(0);
    expect(screen.queryByTestId("run-diff-annotation-card")).not.toBeInTheDocument();
  });

  it("counts every note it will send on the form's Send button", async () => {
    useCommentDraftStore.getState().addAnnotation(draftKey, savedNote({ quote: "q", diff: { ...savedNote().diff!, start: { side: "before", line: 1 }, end: { side: "before", line: 1 }, before: [1, 1], after: undefined } }));
    renderPanel();
    await openFile();
    fireEvent.pointerDown(await screen.findByRole("button", { name: "Annotate new line 1" }), { button: 0 });
    fireEvent.pointerUp(document);
    const form = await screen.findByTestId("run-diff-annotation-composer");
    fireEvent.change(within(form).getByLabelText("Comment"), { target: { value: "And this." } });
    expect(within(form).getByRole("button", { name: "Send all 2" })).toBeEnabled();
  });

  it("sends the edited note with ⌘/Ctrl+Enter while editing a saved one", async () => {
    vi.mocked(api.createComment).mockResolvedValue({ id: "posted" } as never);
    useCommentDraftStore.getState().addAnnotation(draftKey, savedNote());
    renderPanel();
    await openFile();
    const card = await screen.findByTestId("run-diff-annotation-card");
    fireEvent.click(within(card).getByRole("button", { name: "Annotation 1 actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Edit" }));
    const editor = within(await screen.findByTestId("run-diff-annotation-composer")).getByLabelText("Comment");
    fireEvent.change(editor, { target: { value: "Updated note" } });
    fireEvent.keyDown(editor, { key: "Enter", ctrlKey: true });

    await waitFor(() => expect(api.createComment).toHaveBeenCalled());
    expect(vi.mocked(api.createComment).mock.calls[0]![1]).toContain("Updated note");
    await waitFor(() => expect(screen.queryByTestId("run-diff-annotation-composer")).not.toBeInTheDocument());
    expect(screen.queryByText(/Pending/)).not.toBeInTheDocument();
  });

  it("closes the form once its inline Send succeeds, and keeps it when the send fails", async () => {
    vi.mocked(api.createComment).mockRejectedValueOnce(new ApiError("boom", 500, "Internal Server Error"));
    renderPanel();
    await openFile();
    fireEvent.pointerDown(await screen.findByRole("button", { name: "Annotate new line 1" }), { button: 0 });
    fireEvent.pointerUp(document);
    const form = await screen.findByTestId("run-diff-annotation-composer");
    fireEvent.change(within(form).getByLabelText("Comment"), { target: { value: "Send this note" } });
    fireEvent.click(within(form).getByRole("button", { name: "Send" }));

    // Failure: the note is kept in the draft and the form stays open to retry.
    await waitFor(() => expect(toast.error).toHaveBeenCalled());
    expect(screen.getByTestId("run-diff-annotation-composer")).toBeInTheDocument();
    expect(useCommentDraftStore.getState().getAnnotations(draftKey)).toHaveLength(1);

    // Retry from the toast succeeds: the open form goes with the sent note.
    vi.mocked(api.createComment).mockResolvedValueOnce({ id: "posted" } as never);
    act(() => (toast.error.mock.calls[0]![1] as { action: { onClick: () => void } }).action.onClick());
    await waitFor(() => expect(useCommentDraftStore.getState().getAnnotations(draftKey)).toHaveLength(0));
    await waitFor(() => expect(screen.queryByTestId("run-diff-annotation-composer")).not.toBeInTheDocument());
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Annotate new line 1" })));
  });

  it("cancels with Esc and keeps the draft untouched", async () => {
    renderPanel();
    await openFile();
    fireEvent.pointerDown(await screen.findByRole("button", { name: "Annotate old line 1" }), { button: 0 });
    fireEvent.pointerUp(document);
    const composer = await screen.findByTestId("run-diff-annotation-composer");
    // The dialog around the panel dismisses on a document Escape; it must not see this one.
    const dialogDismiss = vi.fn();
    document.addEventListener("keydown", dialogDismiss, true);
    fireEvent.keyDown(within(composer).getByLabelText("Comment"), { key: "Escape" });
    document.removeEventListener("keydown", dialogDismiss, true);
    expect(dialogDismiss).not.toHaveBeenCalled();
    expect(screen.queryByTestId("run-diff-annotation-composer")).not.toBeInTheDocument();
    expect(useCommentDraftStore.getState().getAnnotations(draftKey)).toHaveLength(0);
  });

  it("sends one comment with the location line under the run's reply, then clears the draft", async () => {
    useCommentDraftStore.getState().addAnnotation(draftKey, savedNote());
    vi.mocked(api.createComment).mockResolvedValue({ id: "posted-1" } as never);
    renderPanel();
    fireEvent.click(await screen.findByRole("button", { name: "Send all" }));

    await waitFor(() => expect(api.createComment).toHaveBeenCalled());
    const [issueId, content, , parentId] = vi.mocked(api.createComment).mock.calls[0]!;
    expect(issueId).toBe("issue-1");
    expect(parentId).toBe("result-1");
    expect(content).toBe("**src/client&#46;ts** · line 1 (after) · run 3f2a9c10\n\n> new\n\nKeep the old name.");
    await waitFor(() => expect(useCommentDraftStore.getState().getAnnotations(draftKey)).toHaveLength(0));
    expect(toast.success).toHaveBeenCalledWith("Reply sent · Fixture Worker picks it up in its next run", undefined);
  });

  it("keeps the draft and offers a retry when sending fails", async () => {
    useCommentDraftStore.getState().addAnnotation(draftKey, savedNote());
    vi.mocked(api.createComment).mockRejectedValue(new ApiError("boom", 500, "Internal Server Error"));
    renderPanel();
    fireEvent.click(await screen.findByRole("button", { name: "Send all" }));

    await waitFor(() => expect(toast.error).toHaveBeenCalled());
    expect(toast.error.mock.calls[0]![1]).toMatchObject({ action: { label: "Retry" } });
    expect(useCommentDraftStore.getState().getAnnotations(draftKey)).toHaveLength(1);
  });

  it("draws no marker for a note whose file changed since, and the list says so", async () => {
    useCommentDraftStore.getState().addAnnotation(draftKey, savedNote({}, "older-digest"));
    renderPanel({ sourceChanged: () => true });
    await openFile();
    await screen.findByRole("button", { name: "Annotate new line 1" });
    expect(screen.queryByRole("button", { name: "Edit annotation 1" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("run-diff-annotation-card")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "1 annotation" }));
    expect(await screen.findByText("The source changed or is unavailable. Your saved quote is kept.")).toBeInTheDocument();
  });

  it("keeps the affordance visible but disabled at the annotation limit", async () => {
    for (let line = 1; line <= 20; line += 1) {
      useCommentDraftStore.getState().addAnnotation(draftKey, savedNote({
        quote: `q${line}`,
        diff: { ...savedNote().diff!, start: { side: "after", line }, end: { side: "after", line }, after: [line, line] },
      }));
    }
    renderPanel();
    await openFile();
    const line = await screen.findByRole("button", { name: "Annotate old line 1" });
    expect(line).toHaveAttribute("aria-disabled", "true");
    expect(line).toHaveAttribute("title", "A comment can contain up to 20 annotations.");
  });

  it("offers nothing for a run that cannot take notes", async () => {
    renderPanel({ withTarget: false });
    await openFile();
    await screen.findByText("new");
    expect(screen.queryByRole("button", { name: /^Annotate/ })).not.toBeInTheDocument();
  });

  it("offers nothing when the body cannot be shown", async () => {
    vi.mocked(api.getRunFileChangeBody).mockRejectedValue(new ApiError("record_purged", 410, "410", { code: "record_purged" }));
    renderPanel();
    await openFile();
    await screen.findByTestId("run-file-diff-body-purged");
    expect(screen.queryByRole("button", { name: /^Annotate/ })).not.toBeInTheDocument();
  });

  it("wraps the narrow annotation bar without a spacer element", async () => {
    useCommentDraftStore.getState().addAnnotation(draftKey, savedNote());
    renderPanel({ narrow: true });
    const bar = await screen.findByTestId("run-annotation-bar");
    expect(bar.className).toContain("flex-wrap");
    expect(bar.querySelector("span.flex-1")).toBeNull();
    expect(within(bar).getByRole("button", { name: "1 annotation" })).toBeInTheDocument();
    expect(within(bar).getByRole("button", { name: "Go to reply" })).toBeInTheDocument();
    expect(within(bar).getByRole("button", { name: "Send all" })).toBeInTheDocument();
  });

  it("returns focus to the annotated line when dismissing the single-annotation list with Escape", async () => {
    const user = userEvent.setup();
    useCommentDraftStore.getState().addAnnotation(draftKey, savedNote());
    renderPanel();
    await openFile();
    await screen.findByRole("button", { name: "Annotate new line 1" });

    const countBtn = screen.getByRole("button", { name: "1 annotation" });
    await user.click(countBtn);
    expect(await screen.findByRole("dialog", { name: "1 annotation" })).toBeInTheDocument();

    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "1 annotation" })).not.toBeInTheDocument());
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Annotate new line 1" })));
  });

  it("returns focus to the focused item's line or keeps trigger focus when multiple annotations exist", async () => {
    const user = userEvent.setup();
    useCommentDraftStore.getState().addAnnotation(draftKey, savedNote({ quote: "old" , diff: { ...savedNote().diff!, start: { side: "before", line: 1 }, end: { side: "before", line: 1 }, before: [1, 1], after: undefined } }));
    useCommentDraftStore.getState().addAnnotation(draftKey, savedNote({ quote: "new", diff: { ...savedNote().diff!, start: { side: "after", line: 1 }, end: { side: "after", line: 1 }, after: [1, 1] } }));
    renderPanel();
    await openFile();
    await screen.findByRole("button", { name: "Annotate new line 1" });

    // With focus on item #2, Escape focuses item #2's line.
    const countBtn = screen.getByRole("button", { name: "2 annotations" });
    await user.click(countBtn);
    const editSecond = await screen.findByRole("button", { name: "Edit annotation 2" });
    editSecond.focus();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "2 annotations" })).not.toBeInTheDocument());
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Annotate new line 1" })));

    // Without focus on any item, Escape keeps Base UI's default trigger focus.
    await user.click(countBtn);
    expect(await screen.findByRole("dialog", { name: "2 annotations" })).toBeInTheDocument();
    countBtn.focus();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "2 annotations" })).not.toBeInTheDocument());
    await waitFor(() => expect(document.activeElement).toBe(countBtn));
  });

  it("expands a collapsed directory group and returns focus to the annotated line on Escape", async () => {
    const user = userEvent.setup();
    useCommentDraftStore.getState().addAnnotation(draftKey, savedNote());
    renderPanel();
    await openFile();
    await screen.findByRole("button", { name: "Annotate new line 1" });

    const groupBtn = screen.getByRole("button", { name: /repo/ });
    const groupPanel = document.getElementById(groupBtn.getAttribute("aria-controls")!)!;
    await user.click(groupBtn);
    expect(groupBtn).toHaveAttribute("aria-expanded", "false");
    expect(groupPanel).toHaveAttribute("hidden");

    await user.click(screen.getByRole("button", { name: "1 annotation" }));
    expect(await screen.findByRole("dialog", { name: "1 annotation" })).toBeInTheDocument();
    await user.keyboard("{Escape}");

    await waitFor(() => expect(screen.queryByRole("dialog", { name: "1 annotation" })).not.toBeInTheDocument());
    await waitFor(() => expect(groupBtn).toHaveAttribute("aria-expanded", "true"));
    expect(groupPanel).not.toHaveAttribute("hidden");
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Annotate new line 1" })));
  });

  it("expands both a collapsed directory group and collapsed file on Escape from the annotation list", async () => {
    const user = userEvent.setup();
    useCommentDraftStore.getState().addAnnotation(draftKey, savedNote());
    renderPanel();
    const title = await screen.findByTitle("repo / src/client.ts");
    const fileBtn = title.closest("button")!;
    expect(fileBtn).toHaveAttribute("aria-expanded", "false");

    const groupBtn = screen.getByRole("button", { name: /repo/ });
    await user.click(groupBtn);
    expect(groupBtn).toHaveAttribute("aria-expanded", "false");

    await user.click(screen.getByRole("button", { name: "1 annotation" }));
    expect(await screen.findByRole("dialog", { name: "1 annotation" })).toBeInTheDocument();
    await user.keyboard("{Escape}");

    await waitFor(() => expect(groupBtn).toHaveAttribute("aria-expanded", "true"));
    await waitFor(() => expect(fileBtn).toHaveAttribute("aria-expanded", "true"));
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Annotate new line 1" })));
  });

  it("expands a collapsed directory group when editing an annotation from the list", async () => {
    const user = userEvent.setup();
    useCommentDraftStore.getState().addAnnotation(draftKey, savedNote());
    renderPanel();
    await openFile();
    await screen.findByRole("button", { name: "Annotate new line 1" });

    const groupBtn = screen.getByRole("button", { name: /repo/ });
    await user.click(groupBtn);
    expect(groupBtn).toHaveAttribute("aria-expanded", "false");

    await user.click(screen.getByRole("button", { name: "1 annotation" }));
    await user.click(await screen.findByRole("button", { name: "Edit annotation 1" }));

    await waitFor(() => expect(groupBtn).toHaveAttribute("aria-expanded", "true"));
    const composer = await screen.findByTestId("run-diff-annotation-composer");
    expect(within(composer).getByRole("textbox")).toBeInTheDocument();
  });

  it("wraps the file card header on narrow containers when annotations are present", async () => {
    useCommentDraftStore.getState().addAnnotation(draftKey, savedNote());
    renderPanel({ narrow: true });
    const pill = await screen.findByTestId("run-file-diff-note-count");
    expect(pill).toHaveTextContent("1 annotation");
    expect(pill.className).toContain("ml-5");
    expect(pill.className).toContain("@[480px]/file-diff:ml-0");
    const header = pill.parentElement!;
    expect(header.className).toContain("flex-wrap");
    expect(header.className).toContain("@[480px]/file-diff:flex-nowrap");
    const title = within(header).getByTitle("repo / src/client.ts");
    const trigger = title.closest("button")!;
    expect(trigger.className).toContain("overflow-hidden");
    expect(trigger.parentElement!.className).toContain("basis-full");
    expect(trigger.parentElement!.className).toContain("@[480px]/file-diff:basis-auto");
  });
});

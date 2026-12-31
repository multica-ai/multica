import { forwardRef, useImperativeHandle, useState } from "react";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { ApiError } from "@multica/core/api";
import type { DocComment } from "@multica/core/types";
import { DocCommentsPanel, groupDocThreads } from "./doc-comments-panel";
import enDocs from "../../locales/en/docs.json";

const { createMock, resolveMock, removeMock, toastError, focusMock, motionPref } = vi.hoisted(() => ({
  createMock: vi.fn(),
  resolveMock: vi.fn(),
  removeMock: vi.fn(),
  toastError: vi.fn(),
  focusMock: vi.fn(),
  motionPref: { reduced: true },
}));

vi.mock("sonner", () => ({ toast: { error: toastError } }));

vi.mock("@multica/core/docs", () => ({
  docTaskRunsOptions: (_ws: string, docId: string) => ({ queryKey: ["doc-runs", docId], queryFn: async () => [] }),
  useCreateDocComment: () => ({ mutateAsync: createMock, isPending: false }),
  useSetDocCommentResolved: () => ({ mutateAsync: resolveMock, isPending: false }),
  useDeleteDocComment: () => ({ mutateAsync: removeMock, isPending: false }),
}));
vi.mock("@multica/core/hooks", async (original) => ({
  ...await original<object>(), useWorkspaceId: () => "ws-1",
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (select: (s: { user: { id: string } }) => unknown) => select({ user: { id: "me" } }),
}));
vi.mock("@multica/core/appearance", () => ({ useReducedMotion: () => motionPref.reduced }));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (_type: string, id: string) => (id === "me" ? "Jiayuan" : "Lambda") }),
}));
vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => <a href={`/members/${actorId}`}>avatar</a>,
}));
vi.mock("../../common/shortcut-keycaps", () => ({ ActionShortcutKeycaps: () => null }));
vi.mock("../../issues/components/composer-frame", () => ({ QUIET_SEND_CLASS: "" }));
vi.mock("./doc-thread-runs", () => ({ docThreadRuns: () => [], DocThreadRun: () => null }));
vi.mock("../../editor", () => ({
  ReadonlyContent: ({ content }: { content: string }) => <div>{content}</div>,
  ContentEditor: forwardRef<unknown, { defaultValue?: string; placeholder: string; onUpdate: (md: string) => void }>(
    function ContentEditor({ defaultValue = "", placeholder, onUpdate }, ref) {
      const [value, setValue] = useState(defaultValue);
      useImperativeHandle(ref, () => ({
        getMarkdown: () => value,
        clearContent: () => setValue(""),
        focus: () => focusMock(placeholder),
      }));
      return (
        <textarea
          aria-label={placeholder}
          value={value}
          onChange={(e) => {
            setValue(e.target.value);
            onUpdate(e.target.value);
          }}
        />
      );
    },
  ),
}));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  motionPref.reduced = true;
});

const QUOTE = "Migrations must rehearse";

function comment(id: string, extra: Partial<DocComment> = {}): DocComment {
  return {
    id, docId: "d1", parentId: null, authorType: "member", authorId: "me", content: `body of ${id}`,
    anchorQuote: QUOTE, anchorPrefix: "", anchorSuffix: "",
    resolvedAt: null, resolvedByType: null, resolvedById: null,
    createdAt: "2026-11-25T09:00:00Z", updatedAt: "2026-11-25T09:00:00Z", ...extra,
  };
}

const discussion = (rootExtra: Partial<DocComment> = {}) =>
  groupDocThreads([
    comment("c1", rootExtra),
    comment("c2", { parentId: "c1", authorType: "agent", authorId: "agent-1" }),
  ]);

function mount(props: Partial<Parameters<typeof DocCommentsPanel>[0]> = {}) {
  const handlers = {
    onActivate: vi.fn(),
    onDeactivate: vi.fn(),
    onDraftDone: vi.fn(),
    onClearDraft: vi.fn(),
    onClose: vi.fn(),
  };
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const view = render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
        <DocCommentsPanel
          docId="d1"
          threads={discussion()}
          missing={new Set()}
          activeId={null}
          draft={null}
          {...handlers}
          {...props}
        />
      </I18nProvider>
    </QueryClientProvider>,
  );
  return { ...handlers, ...view, qc };
}

it("folds a discussion that is not selected to its first message and a reply count", () => {
  const { onActivate } = mount();
  const thread = screen.getByRole("group", { name: QUOTE });
  expect(thread.textContent).toContain("body of c1");
  expect(thread.textContent).toContain("1 reply");
  expect(screen.queryByText("body of c2")).toBeNull();
  expect(screen.queryByRole("textbox", { name: "Reply, or @ someone..." })).toBeNull();

  const replyRing = thread.querySelector<HTMLElement>(".ring-card");
  expect(replyRing).not.toBeNull();
  expect(replyRing?.className).toContain("inline-flex");
  expect(replyRing?.className).toContain("rounded-full");
  expect(replyRing?.parentElement?.className).toContain("items-center");

  fireEvent.click(thread);
  expect(onActivate).toHaveBeenCalledWith("c1");
});

it("opens a folded discussion from the keyboard", () => {
  const { onActivate } = mount();
  const thread = screen.getByRole("group", { name: QUOTE });
  expect(thread.tabIndex).toBe(0);
  fireEvent.keyDown(thread, { key: "Enter" });
  expect(onActivate).toHaveBeenCalledWith("c1");
});

it("unfolds the selected discussion with its replies and a reply box that sends from inside it", async () => {
  createMock.mockResolvedValue(comment("c3"));
  mount({ activeId: "c1" });
  expect(screen.getByText("body of c2")).toBeTruthy();
  expect(screen.queryByText("1 reply")).toBeNull();

  const send = screen.getByRole("button", { name: "Reply" });
  expect((send as HTMLButtonElement).disabled).toBe(true);
  fireEvent.change(screen.getByRole("textbox", { name: "Reply, or @ someone..." }), { target: { value: "On it" } });
  expect((send as HTMLButtonElement).disabled).toBe(false);
  fireEvent.click(send);
  await waitFor(() => expect(createMock).toHaveBeenCalledWith({ content: "On it", parentId: "c1" }));
});

it.each(["Follow-up", "", "First"])("keeps the right draft after sending a reply (%j)", async (latest) => {
  let finish!: () => void;
  createMock.mockReturnValueOnce(new Promise<void>((resolve) => { finish = resolve; }));
  mount({ activeId: "c1" });
  const editor = screen.getByRole("textbox", { name: "Reply, or @ someone..." });
  const send = screen.getByRole("button", { name: "Reply" });
  fireEvent.change(editor, { target: { value: "First" } });
  fireEvent.click(send);
  fireEvent.change(editor, { target: { value: latest } });
  await act(async () => { finish(); });
  expect(createMock).toHaveBeenCalledTimes(1);
  expect(createMock).toHaveBeenCalledWith({ content: "First", parentId: "c1" });
  const expected = latest === "First" ? "" : latest;
  expect((editor as HTMLTextAreaElement).value).toBe(expected);
  expect((send as HTMLButtonElement).disabled).toBe(!expected);
});

it("resolves the selected discussion from its header and lets go of it", async () => {
  resolveMock.mockResolvedValue({});
  const { onDeactivate } = mount({ activeId: "c1" });
  fireEvent.click(screen.getByRole("button", { name: "Resolve" }));
  await waitFor(() => expect(resolveMock).toHaveBeenCalledWith({ commentId: "c1", resolved: true }));
  await waitFor(() => expect(onDeactivate).toHaveBeenCalled());
});

it("marks a discussion whose text was edited away on the quote line", () => {
  mount({ missing: new Set(["c1"]) });
  const tag = screen.getByText("Text changed");
  expect(tag.getAttribute("title")).toBe("The commented text was changed");
});

it("deletes only the viewer's own messages", async () => {
  removeMock.mockResolvedValue({});
  mount({ activeId: "c1" });
  const buttons = screen.getAllByRole("button", { name: "Delete comment" });
  expect(buttons).toHaveLength(1);
  fireEvent.click(buttons[0]!);
  await waitFor(() => expect(removeMock).toHaveBeenCalledWith("c1"));
});

it("reopens a resolved discussion from its header", async () => {
  resolveMock.mockResolvedValue({});
  const { onActivate } = mount({
    threads: discussion({ resolvedAt: "2026-11-25T10:00:00Z", resolvedByType: "member", resolvedById: "me" }),
  });
  fireEvent.click(screen.getByRole("tab", { name: "Resolved 1" }));
  expect(screen.getByText(/Resolved by Jiayuan/)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Reopen" }));
  await waitFor(() => expect(resolveMock).toHaveBeenCalledWith({ commentId: "c1", resolved: false }));
  await waitFor(() => expect(onActivate).toHaveBeenCalledWith("c1"));
});

it("does not clip thread card shadows or focus rings with overflow: hidden at rest", () => {
  mount({ activeId: "c1" });
  const thread = screen.getByRole("group", { name: QUOTE });
  const presenceSlot = thread.parentElement as HTMLElement;
  expect(presenceSlot.style.overflow).not.toBe("hidden");
});

it("keeps opening replies clipped when Reduce motion turns on midway, then stops clipping", async () => {
  motionPref.reduced = false;
  const { rerender, qc } = mount();
  const open = () =>
    rerender(
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
          <DocCommentsPanel
            docId="d1"
            threads={discussion()}
            missing={new Set()}
            activeId="c1"
            draft={null}
            onActivate={vi.fn()}
            onDeactivate={vi.fn()}
            onDraftDone={vi.fn()}
            onClearDraft={vi.fn()}
            onClose={vi.fn()}
          />
        </I18nProvider>
      </QueryClientProvider>,
    );
  open();
  const replies = screen
    .getByRole("textbox", { name: "Reply, or @ someone..." })
    .closest<HTMLElement>('[style*="overflow"]')!;
  expect(replies.style.overflow).toBe("hidden");

  motionPref.reduced = true;
  open();
  expect(replies.style.overflow).toBe("hidden");
  await waitFor(() => expect(replies.style.overflow).toBe("visible"));
});

it("says why a new discussion was refused, keeping what was typed", async () => {
  createMock.mockRejectedValue(
    new ApiError("anchor_quote must be 1 to 4000 characters", 400, "Bad Request"),
  );
  const { onDraftDone } = mount({ draft: { quote: QUOTE, prefix: "", suffix: "" } });
  const box = screen.getByRole("textbox", { name: "Add a comment, or @ someone..." });
  fireEvent.change(box, { target: { value: "Needs a dry run" } });
  fireEvent.click(screen.getByRole("button", { name: "Comment" }));

  await waitFor(() =>
    expect(toastError).toHaveBeenCalledWith("Could not post the comment", {
      description: "anchor_quote must be 1 to 4000 characters",
    }),
  );
  expect(onDraftDone).not.toHaveBeenCalled();
  expect((box as HTMLTextAreaElement).value).toBe("Needs a dry run");
});

it("keeps the general message when the server fails without a reason for the writer", async () => {
  createMock.mockRejectedValue(new ApiError("failed to create comment", 500, "Internal Server Error"));
  mount({ draft: { quote: QUOTE, prefix: "", suffix: "" } });
  fireEvent.change(screen.getByRole("textbox", { name: "Add a comment, or @ someone..." }), {
    target: { value: "Needs a dry run" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Comment" }));

  await waitFor(() => expect(toastError).toHaveBeenCalledWith("Could not post the comment", undefined));
});

it("renders document-level threads without a quote bar or Text changed tag and resolves from the author row", async () => {
  resolveMock.mockResolvedValue({});
  const docLevel = groupDocThreads([
    comment("doc-c1", { anchorQuote: "", content: "Overall roadmap looks solid" }),
    comment("doc-c2", { parentId: "doc-c1", authorType: "agent", authorId: "agent-1", anchorQuote: "" }),
  ]);
  const { onDeactivate } = mount({
    threads: docLevel,
    // Even if passed in missing defensively, a doc-level comment never renders Quote/Text changed.
    missing: new Set(["doc-c1"]),
    activeId: "doc-c1",
  });

  const group = screen.getByRole("group", { name: "Document comment" });
  expect(group.textContent).toContain("Overall roadmap looks solid");
  expect(screen.queryByText("Text changed")).toBeNull();
  expect(group.querySelector(".bg-warning")).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "Resolve" }));
  await waitFor(() => expect(resolveMock).toHaveBeenCalledWith({ commentId: "doc-c1", resolved: true }));
  await waitFor(() => expect(onDeactivate).toHaveBeenCalled());
});

it("posts a document-level comment directly from the docked bottom composer, including from an empty panel", async () => {
  createMock.mockResolvedValue(comment("new-doc-c1", { anchorQuote: "" }));
  const { onDraftDone } = mount({ threads: [], focusRequest: 1 });

  expect(screen.getByText(/Comment on this doc below/)).toBeTruthy();
  expect(focusMock).toHaveBeenCalledWith("Comment on this doc, or @ someone...");

  const box = screen.getByRole("textbox", { name: "Comment on this doc, or @ someone..." });
  fireEvent.change(box, { target: { value: "Add pricing tiers to section 3" } });
  fireEvent.click(screen.getByRole("button", { name: "Comment" }));

  await waitFor(() =>
    expect(createMock).toHaveBeenCalledWith({ content: "Add pricing tiers to section 3" }),
  );
  await waitFor(() => expect(onDraftDone).toHaveBeenCalledWith("new-doc-c1", null));
});

it("attaches a selection quote to the unified composer and preserves typed text when clearing the quote", () => {
  const draft = { quote: QUOTE, prefix: "before ", suffix: " after" };
  const { onClearDraft, rerender, qc } = mount({ threads: [], draft });

  expect(screen.getByText(QUOTE)).toBeTruthy();
  const box = screen.getByRole("textbox", { name: "Add a comment, or @ someone..." });
  fireEvent.change(box, { target: { value: "Actually this applies to the whole doc" } });

  fireEvent.click(screen.getByRole("button", { name: "Remove quote" }));
  expect(onClearDraft).toHaveBeenCalledTimes(1);

  rerender(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
        <DocCommentsPanel
          docId="d1"
          threads={[]}
          missing={new Set()}
          activeId={null}
          draft={null}
          onActivate={vi.fn()}
          onDeactivate={vi.fn()}
          onDraftDone={vi.fn()}
          onClearDraft={onClearDraft}
          onClose={vi.fn()}
        />
      </I18nProvider>
    </QueryClientProvider>,
  );

  // Typed text survives detaching the quote because it stays the same mounted composer.
  const docBox = screen.getByRole("textbox", { name: "Comment on this doc, or @ someone..." });
  expect((docBox as HTMLTextAreaElement).value).toBe("Actually this applies to the whole doc");
});

it("hides the docked composer on Resolved while keeping an in-progress draft and refocuses on focusRequest", () => {
  const { rerender, qc } = mount({ threads: [] });
  const box = screen.getByRole("textbox", { name: "Comment on this doc, or @ someone..." });
  fireEvent.change(box, { target: { value: "Draft kept across tab switch" } });

  fireEvent.click(screen.getByRole("tab", { name: "Resolved 0" }));
  expect(screen.queryByRole("textbox", { name: "Comment on this doc, or @ someone..." })).toBeNull();

  focusMock.mockClear();
  rerender(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
        <DocCommentsPanel
          docId="d1"
          threads={[]}
          missing={new Set()}
          activeId={null}
          draft={null}
          focusRequest={1}
          onActivate={vi.fn()}
          onDeactivate={vi.fn()}
          onDraftDone={vi.fn()}
          onClearDraft={vi.fn()}
          onClose={vi.fn()}
        />
      </I18nProvider>
    </QueryClientProvider>,
  );

  // focusRequest flips back to Open, restores the composer with its draft intact, and focuses once visible.
  const restored = screen.getByRole("textbox", { name: "Comment on this doc, or @ someone..." });
  expect((restored as HTMLTextAreaElement).value).toBe("Draft kept across tab switch");
  expect(focusMock).toHaveBeenCalledTimes(1);
});

it("preserves an unsent reply draft when the discussion folds and reopens", async () => {
  const { rerender, qc } = mount({ activeId: "c1" });
  const replyBox = screen.getByRole("textbox", { name: "Reply, or @ someone..." });
  fireEvent.change(replyBox, { target: { value: "Half-written reply" } });

  // Fold the discussion (e.g. pressing the comment shortcut or clicking elsewhere).
  rerender(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
        <DocCommentsPanel
          docId="d1"
          threads={discussion()}
          missing={new Set()}
          activeId={null}
          draft={null}
          onActivate={vi.fn()}
          onDeactivate={vi.fn()}
          onDraftDone={vi.fn()}
          onClearDraft={vi.fn()}
          onClose={vi.fn()}
        />
      </I18nProvider>
    </QueryClientProvider>,
  );
  await waitFor(() =>
    expect(screen.queryByRole("textbox", { name: "Reply, or @ someone..." })).toBeNull(),
  );

  // Reopen the same discussion: the half-written reply and enabled Reply button come back.
  rerender(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
        <DocCommentsPanel
          docId="d1"
          threads={discussion()}
          missing={new Set()}
          activeId="c1"
          draft={null}
          onActivate={vi.fn()}
          onDeactivate={vi.fn()}
          onDraftDone={vi.fn()}
          onClearDraft={vi.fn()}
          onClose={vi.fn()}
        />
      </I18nProvider>
    </QueryClientProvider>,
  );
  const restoredReply = screen.getByRole("textbox", { name: "Reply, or @ someone..." });
  expect((restoredReply as HTMLTextAreaElement).value).toBe("Half-written reply");
  expect((screen.getByRole("button", { name: "Reply" }) as HTMLButtonElement).disabled).toBe(false);
});

it("collapses an expanded document-level card when clicking its author row without misfiring on links, buttons, or the reply box", () => {
  const docLevel = groupDocThreads([
    comment("doc-c1", { anchorQuote: "", content: "Whole-doc note" }),
  ]);
  const { onDeactivate } = mount({ threads: docLevel, activeId: "doc-c1" });
  const card = screen.getByRole("group", { name: "Document comment" });

  // Clicking avatar link, reply box, or comment body must not collapse the card.
  fireEvent.click(card.querySelector('a[href="/members/me"]')!);
  fireEvent.click(screen.getByRole("textbox", { name: "Reply, or @ someone..." }));
  fireEvent.click(screen.getByText("Whole-doc note"));
  expect(onDeactivate).not.toHaveBeenCalled();

  // Clicking the author row header cleanly collapses the expanded card.
  fireEvent.click(card.querySelector("[data-thread-header]")!);
  expect(onDeactivate).toHaveBeenCalledTimes(1);
});

it("passes the originally submitted draft to onDraftDone even if a newer selection quote replaced it in flight", async () => {
  let resolveFirst!: (value: DocComment) => void;
  createMock.mockReturnValueOnce(new Promise<DocComment>((resolve) => { resolveFirst = resolve; }));
  const alpha = { quote: "Alpha", prefix: "", suffix: "" };
  const beta = { quote: "Beta", prefix: "", suffix: "" };
  const onDraftDone = vi.fn();
  const { rerender, qc } = mount({ threads: [], draft: alpha, onDraftDone });

  const box = screen.getByRole("textbox", { name: "Add a comment, or @ someone..." });
  fireEvent.change(box, { target: { value: "First on Alpha" } });
  fireEvent.click(screen.getByRole("button", { name: "Comment" }));

  // While the first request is in flight, user selects Beta and starts writing the second comment.
  fireEvent.change(box, { target: { value: "Second on Beta" } });
  rerender(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
        <DocCommentsPanel
          docId="d1"
          threads={[]}
          missing={new Set()}
          activeId={null}
          draft={beta}
          onActivate={vi.fn()}
          onDeactivate={vi.fn()}
          onDraftDone={onDraftDone}
          onClearDraft={vi.fn()}
          onClose={vi.fn()}
        />
      </I18nProvider>
    </QueryClientProvider>,
  );

  await act(async () => {
    resolveFirst(comment("c-first", { anchorQuote: "Alpha" }));
  });

  expect(onDraftDone).toHaveBeenCalledWith("c-first", alpha);
  expect((box as HTMLTextAreaElement).value).toBe("Second on Beta");
});

it("blocks duplicate reply sends across fold/reopen while in flight and clears the reopened input when the reply settles", async () => {
  let resolveReply!: (value: DocComment) => void;
  createMock.mockReturnValueOnce(new Promise<DocComment>((resolve) => { resolveReply = resolve; }));
  const threads = discussion();
  const { rerender, qc } = mount({ threads, activeId: "c1" });
  const renderWithActive = (activeId: string | null) =>
    rerender(
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
          <DocCommentsPanel
            docId="d1"
            threads={threads}
            missing={new Set()}
            activeId={activeId}
            draft={null}
            onActivate={vi.fn()}
            onDeactivate={vi.fn()}
            onDraftDone={vi.fn()}
            onClearDraft={vi.fn()}
            onClose={vi.fn()}
          />
        </I18nProvider>
      </QueryClientProvider>,
    );

  fireEvent.change(screen.getByRole("textbox", { name: "Reply, or @ someone..." }), {
    target: { value: "Reply A" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Reply" }));
  expect(createMock).toHaveBeenCalledTimes(1);

  // Fold and reopen the same card while Reply A is still in flight.
  renderWithActive(null);
  await waitFor(() =>
    expect(screen.queryByRole("textbox", { name: "Reply, or @ someone..." })).toBeNull(),
  );
  renderWithActive("c1");

  const reopenedBox = screen.getByRole("textbox", { name: "Reply, or @ someone..." }) as HTMLTextAreaElement;
  const reopenedBtn = screen.getByRole("button", { name: "Reply" }) as HTMLButtonElement;
  expect(reopenedBox.value).toBe("Reply A");
  expect(reopenedBtn.disabled).toBe(true);
  expect(reopenedBtn.getAttribute("aria-busy")).toBe("true");
  fireEvent.click(reopenedBtn);
  expect(createMock).toHaveBeenCalledTimes(1);

  // Once Reply A succeeds, the reopened composer clears instead of leaving Reply A behind.
  await act(async () => {
    resolveReply(comment("r-a", { parentId: "c1", content: "Reply A" }));
  });
  expect(reopenedBox.value).toBe("");
  expect(reopenedBtn.getAttribute("aria-busy")).toBeNull();
});

it("preserves a newer reply draft edited across fold/reopen when the earlier in-flight reply settles", async () => {
  let resolveFirst!: (value: DocComment) => void;
  createMock
    .mockReturnValueOnce(new Promise<DocComment>((resolve) => { resolveFirst = resolve; }))
    .mockResolvedValueOnce(comment("r-b", { parentId: "c1", content: "Reply B" }));
  const threads = discussion();
  const { rerender, qc } = mount({ threads, activeId: "c1" });
  const renderWithActive = (activeId: string | null) =>
    rerender(
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
          <DocCommentsPanel
            docId="d1"
            threads={threads}
            missing={new Set()}
            activeId={activeId}
            draft={null}
            onActivate={vi.fn()}
            onDeactivate={vi.fn()}
            onDraftDone={vi.fn()}
            onClearDraft={vi.fn()}
            onClose={vi.fn()}
          />
        </I18nProvider>
      </QueryClientProvider>,
    );

  // Send Reply A, fold, reopen, rewrite to Reply B, and fold again before A settles.
  fireEvent.change(screen.getByRole("textbox", { name: "Reply, or @ someone..." }), {
    target: { value: "Reply A" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Reply" }));
  renderWithActive(null);
  await waitFor(() =>
    expect(screen.queryByRole("textbox", { name: "Reply, or @ someone..." })).toBeNull(),
  );
  renderWithActive("c1");
  fireEvent.change(screen.getByRole("textbox", { name: "Reply, or @ someone..." }), {
    target: { value: "Reply B" },
  });
  renderWithActive(null);
  await waitFor(() =>
    expect(screen.queryByRole("textbox", { name: "Reply, or @ someone..." })).toBeNull(),
  );

  // Reopening before A settles shows Reply B (still waiting on A).
  renderWithActive("c1");
  expect((screen.getByRole("textbox", { name: "Reply, or @ someone..." }) as HTMLTextAreaElement).value).toBe("Reply B");
  expect((screen.getByRole("button", { name: "Reply" }) as HTMLButtonElement).disabled).toBe(true);
  renderWithActive(null);
  await waitFor(() =>
    expect(screen.queryByRole("textbox", { name: "Reply, or @ someone..." })).toBeNull(),
  );

  // Reply A settles while folded — Reply B must survive and be sendable on reopen.
  await act(async () => {
    resolveFirst(comment("r-a", { parentId: "c1", content: "Reply A" }));
  });
  renderWithActive("c1");
  const restored = screen.getByRole("textbox", { name: "Reply, or @ someone..." }) as HTMLTextAreaElement;
  const replyBtn = screen.getByRole("button", { name: "Reply" }) as HTMLButtonElement;
  expect(restored.value).toBe("Reply B");
  expect(replyBtn.disabled).toBe(false);

  fireEvent.click(replyBtn);
  await waitFor(() => expect(createMock).toHaveBeenCalledTimes(2));
  expect(createMock).toHaveBeenLastCalledWith({ content: "Reply B", parentId: "c1" });
});

it("keeps a reply draft and unlocks retry if the in-flight request fails while the card is folded", async () => {
  let rejectReply!: (err: unknown) => void;
  createMock.mockReturnValueOnce(new Promise<DocComment>((_resolve, reject) => { rejectReply = reject; }));
  const threads = discussion();
  const { rerender, qc } = mount({ threads, activeId: "c1" });
  const renderWithActive = (activeId: string | null) =>
    rerender(
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={{ en: { docs: enDocs } }}>
          <DocCommentsPanel
            docId="d1"
            threads={threads}
            missing={new Set()}
            activeId={activeId}
            draft={null}
            onActivate={vi.fn()}
            onDeactivate={vi.fn()}
            onDraftDone={vi.fn()}
            onClearDraft={vi.fn()}
            onClose={vi.fn()}
          />
        </I18nProvider>
      </QueryClientProvider>,
    );

  fireEvent.change(screen.getByRole("textbox", { name: "Reply, or @ someone..." }), {
    target: { value: "Retry me" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Reply" }));
  renderWithActive(null);
  await waitFor(() =>
    expect(screen.queryByRole("textbox", { name: "Reply, or @ someone..." })).toBeNull(),
  );

  await act(async () => {
    rejectReply(new ApiError("boom", 500, "Internal Server Error"));
  });
  expect(toastError).toHaveBeenCalledTimes(1);

  renderWithActive("c1");
  expect((screen.getByRole("textbox", { name: "Reply, or @ someone..." }) as HTMLTextAreaElement).value).toBe("Retry me");
  expect((screen.getByRole("button", { name: "Reply" }) as HTMLButtonElement).disabled).toBe(false);
});

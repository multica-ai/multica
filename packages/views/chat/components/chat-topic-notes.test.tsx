import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import type { ChatTopicNote, ChatTopicNoteBody } from "@multica/core/types";
import enChat from "../../locales/en/chat.json";

type SaveResult = "saved" | "conflict" | "failed" | "superseded";

const saveResult = vi.hoisted(() => ({ next: "saved" as SaveResult }));
const editNote = vi.hoisted(() => vi.fn());
const toastError = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/chat/topics", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/chat/topics")>();
  return {
    ...actual,
    // Applies the edit to the cache like the real one, then answers as told.
    editChatTopicNote: editNote.mockImplementation(
      (
        qc: QueryClient,
        _sessionId: string,
        topicId: string,
        edit: (body: ChatTopicNoteBody) => ChatTopicNoteBody,
      ) => {
        const key = actual.chatTopicKeys.note(topicId);
        const before = qc.getQueryData<ChatTopicNote>(key)!;
        qc.setQueryData(key, { ...before, ...edit(actual.chatTopicNoteBody(before)) });
        return Promise.resolve(saveResult.next);
      },
    ),
  };
});

vi.mock("sonner", () => ({ toast: { error: toastError } }));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (sel: (s: { user: { id: string } }) => unknown) => sel({ user: { id: "user-1" } }),
}));

vi.mock("../../rich-content", () => ({
  RichContent: ({ content }: { content: string }) => <span>{content}</span>,
}));

import { chatTopicKeys } from "@multica/core/chat/topics";
import { ChatTopicNotes, linkKindOf } from "./chat-topic-notes";

const TEST_RESOURCES = { en: { chat: enChat } };
const N = enChat.topics.notes;

function note(overrides: Partial<ChatTopicNote> = {}): ChatTopicNote {
  return {
    topic_id: "t1",
    revision: 1,
    summary: "",
    status: "",
    decisions: [],
    open_questions: [],
    links: [],
    updated_at: null,
    updated_by_type: null,
    updated_by_id: null,
    ...overrides,
  };
}

function renderNotes(initial: ChatTopicNote, readOnly = false, restartedAt: string | null = null) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(chatTopicKeys.note("t1"), initial);
  const utils = render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatTopicNotes sessionId="s1" topicId="t1" readOnly={readOnly} restartedAt={restartedAt} />
      </I18nProvider>
    </QueryClientProvider>,
  );
  return { ...utils, qc };
}

beforeEach(() => {
  saveResult.next = "saved";
  editNote.mockClear();
  toastError.mockClear();
});

describe("linkKindOf", () => {
  it("tells issues, docs, pull requests and plain URLs apart", () => {
    expect(linkKindOf("mention://issue/123")).toBe("issue");
    expect(linkKindOf("ABC-42")).toBe("issue");
    expect(linkKindOf("mention://doc/9")).toBe("doc");
    expect(linkKindOf("https://example.com/acme/app/pull/17")).toBe("pull_request");
    expect(linkKindOf("acme/app#17")).toBe("pull_request");
    expect(linkKindOf("https://example.com/docs")).toBe("url");
  });
});

describe("ChatTopicNotes", () => {
  it("shows when the topic last started fresh from its notes", () => {
    const restartedAt = new Date(Date.now() - 23 * 60_000).toISOString();
    const { container } = renderNotes(note(), false, restartedAt);
    const marker = container.querySelector('[data-slot="chat-topic-restart-marker"]');
    expect(marker).toHaveTextContent("Started fresh from notes · 23m ago");
  });

  it("shows no restart marker for a topic that never started fresh", () => {
    const { container } = renderNotes(note());
    expect(container.querySelector('[data-slot="chat-topic-restart-marker"]')).toBeNull();
    expect(screen.queryByText(/Started fresh from notes/)).not.toBeInTheDocument();
  });

  it("hides empty sections and adds a decision from the Add menu", async () => {
    renderNotes(note());
    expect(screen.queryByRole("heading", { name: N.decisions })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: N.open_questions })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: N.links })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: N.add }));
    fireEvent.click(screen.getByRole("menuitem", { name: N.add_decision }));
    expect(screen.getByRole("heading", { name: N.decisions })).toBeInTheDocument();

    const input = screen.getByRole("textbox", { name: N.decision_placeholder });
    fireEvent.change(input, { target: { value: "Ship weekly" } });
    await act(async () => {
      fireEvent.keyDown(input, { key: "Enter" });
    });
    expect(editNote).toHaveBeenCalledTimes(1);
    expect(await screen.findByText("Ship weekly")).toBeInTheDocument();
  });

  it("edits the status line in place and shows it at once", async () => {
    renderNotes(note({ status: "Waiting on review" }));
    fireEvent.click(screen.getByRole("button", { name: `${N.status_label}: Waiting on review` }));
    const input = screen.getByRole("textbox", { name: N.status_label });
    fireEvent.change(input, { target: { value: "Ready to ship" } });
    await act(async () => {
      fireEvent.keyDown(input, { key: "Enter" });
    });
    expect(await screen.findByRole("button", { name: `${N.status_label}: Ready to ship` })).toBeInTheDocument();
  });

  it("puts the old text back on Escape without saving", () => {
    renderNotes(note({ summary: "First pass" }));
    fireEvent.click(screen.getByRole("button", { name: `${N.summary_label}: First pass` }));
    const textarea = screen.getByRole("textbox", { name: N.summary_label });
    fireEvent.change(textarea, { target: { value: "Changed" } });
    fireEvent.keyDown(textarea, { key: "Escape" });
    expect(editNote).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: `${N.summary_label}: First pass` })).toBeInTheDocument();
  });

  it("marks a question answered and lists it under Answered", async () => {
    renderNotes(
      note({
        open_questions: [
          { id: "q1", text: "Which region?", asked_at: "2026-07-10T00:00:00Z", answered_at: null, answer: "", task_id: null },
        ],
      }),
    );
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: `${N.mark_answered}: Which region?` }));
    });
    expect(await screen.findByText(N.answered)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: `${N.mark_unanswered}: Which region?` })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
  });

  it("shows a short notice when someone else changed the note first", async () => {
    saveResult.next = "conflict";
    renderNotes(note({ status: "Old" }));
    fireEvent.click(screen.getByRole("button", { name: `${N.status_label}: Old` }));
    const input = screen.getByRole("textbox", { name: N.status_label });
    fireEvent.change(input, { target: { value: "New" } });
    await act(async () => {
      fireEvent.keyDown(input, { key: "Enter" });
    });
    expect(screen.getByRole("status")).toHaveTextContent(N.conflict);
    fireEvent.click(screen.getByRole("button", { name: N.dismiss }));
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("raises a toast when a save fails", async () => {
    saveResult.next = "failed";
    renderNotes(note());
    fireEvent.click(screen.getByRole("button", { name: N.status_label }));
    const input = screen.getByRole("textbox", { name: N.status_label });
    fireEvent.change(input, { target: { value: "Blocked" } });
    await act(async () => {
      fireEvent.keyDown(input, { key: "Enter" });
    });
    expect(toastError).toHaveBeenCalledWith(N.save_failed);
  });

  it("shows only what the note holds when read-only", () => {
    renderNotes(
      note({
        summary: "Plan agreed",
        links: [{ id: "l1", kind: "url", ref: "https://example.com/spec", title: "Spec" }],
      }),
      true,
    );
    expect(screen.getByText("Plan agreed")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: N.links })).toBeInTheDocument();
    const link = screen.getByRole("link", { name: "Spec" });
    expect(link).toHaveAttribute("href", "https://example.com/spec");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
    expect(screen.queryByRole("button", { name: N.add })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: N.status_label })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: N.remove })).not.toBeInTheDocument();
  });
});

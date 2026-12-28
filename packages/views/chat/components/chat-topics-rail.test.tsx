import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import type { ChatTopic } from "@multica/core/types";
import enChat from "../../locales/en/chat.json";
import enIssues from "../../locales/en/issues.json";

const createMutateAsync = vi.hoisted(() => vi.fn());
const updateMutateAsync = vi.hoisted(() => vi.fn());
const mergeMutateAsync = vi.hoisted(() => vi.fn());
const toastError = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/chat/topics", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/chat/topics")>()),
  useCreateChatTopic: () => ({ mutateAsync: createMutateAsync, isPending: false }),
  useUpdateChatTopic: () => ({ mutateAsync: updateMutateAsync }),
  useMergeChatTopic: () => ({ mutateAsync: mergeMutateAsync }),
}));

vi.mock("sonner", () => ({ toast: { error: toastError } }));

vi.mock("./chat-topic-notes", () => ({
  ChatTopicNotes: ({ topicId }: { topicId: string }) => <div data-testid="notes">{topicId}</div>,
}));

import { chatTopicKeys } from "@multica/core/chat/topics";
import { chatKeys } from "@multica/core/chat/queries";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { ChatTopicsRail } from "./chat-topics-rail";

const TEST_RESOURCES = { en: { chat: enChat, issues: enIssues } };

function topic(overrides: Partial<ChatTopic> & Pick<ChatTopic, "id" | "number">): ChatTopic {
  return {
    chat_session_id: "s1",
    ref: `T${overrides.number}`,
    title: `Topic ${overrides.number}`,
    status: "open",
    merged_into_id: null,
    open_question_count: 0,
    status_line: "",
    last_activity_at: new Date().toISOString(),
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString(),
    created_by_type: "member",
    created_by_id: "user-1",
    restarted_at: null,
    ...overrides,
  };
}

const TOPICS = [
  topic({ id: "t1", number: 1, title: "Billing export", open_question_count: 2 }),
  topic({ id: "t2", number: 2, title: "Login bug" }),
  topic({ id: "t3", number: 3, title: "Old idea", status: "closed" }),
];

function renderRail(props: Partial<React.ComponentProps<typeof ChatTopicsRail>> = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(chatTopicKeys.list("s1"), TOPICS);
  const onFilterChange = vi.fn();
  const onPick = vi.fn();
  const onClose = vi.fn();
  const element = (next: Partial<React.ComponentProps<typeof ChatTopicsRail>>) => (
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatTopicsRail
          sessionId="s1"
          filter={null}
          onFilterChange={onFilterChange}
          onPick={onPick}
          onClose={onClose}
          focusRequest={0}
          {...next}
        />
      </I18nProvider>
    </QueryClientProvider>
  );
  const utils = render(element(props));
  return {
    ...utils,
    qc,
    onFilterChange,
    onPick,
    onClose,
    /** Re-render with changed props, as the page does when the URL moves. */
    rerender: (next: Partial<React.ComponentProps<typeof ChatTopicsRail>>) =>
      utils.rerender(element({ ...props, ...next })),
  };
}

function mainList() {
  return screen.getByRole("listbox", { name: enChat.topics.list_label });
}

beforeEach(() => {
  createMutateAsync.mockReset();
  updateMutateAsync.mockReset();
  mergeMutateAsync.mockReset();
  toastError.mockReset();
});

describe("ChatTopicsRail", () => {
  it("lists all messages, general and open topics as options, with closed ones collapsed", () => {
    renderRail();
    const options = within(mainList()).getAllByRole("option");
    expect(options.map((o) => o.textContent)).toEqual([
      enChat.topics.all_messages,
      enChat.topics.general,
      expect.stringContaining("Billing export"),
      expect.stringContaining("Login bug"),
    ]);
    expect(options[0]).toHaveAttribute("aria-selected", "true");
    expect(screen.getByLabelText("2 open questions")).toBeInTheDocument();
    expect(screen.queryByText("Old idea")).not.toBeInTheDocument();

    const closedToggle = screen.getByRole("button", { name: /Closed/ });
    expect(closedToggle).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(closedToggle);
    expect(closedToggle).toHaveAttribute("aria-expanded", "true");
    expect(
      within(screen.getByRole("listbox", { name: enChat.topics.closed_group })).getByText("Old idea"),
    ).toBeInTheDocument();
  });

  it("moves with the arrow keys and selects with Enter", () => {
    const { onPick } = renderRail();
    const list = mainList();
    list.focus();
    fireEvent.keyDown(list, { key: "ArrowDown" });
    fireEvent.keyDown(list, { key: "ArrowDown" });
    const active = list.getAttribute("aria-activedescendant");
    expect(document.getElementById(active ?? "")).toHaveTextContent("Billing export");
    // Moving through the list picks nothing.
    expect(onPick).not.toHaveBeenCalled();
    fireEvent.keyDown(list, { key: "Enter" });
    expect(onPick).toHaveBeenLastCalledWith("t1");

    fireEvent.keyDown(list, { key: "Home" });
    fireEvent.keyDown(list, { key: "ArrowDown" });
    fireEvent.keyDown(list, { key: " " });
    expect(onPick).toHaveBeenLastCalledWith("general");
  });

  it("reports a click on a row, open or closed, as a pick", () => {
    const { onPick, onFilterChange } = renderRail();
    fireEvent.click(within(mainList()).getByRole("option", { name: /Login bug/ }));
    expect(onPick).toHaveBeenLastCalledWith("t2");
    fireEvent.click(within(mainList()).getByRole("option", { name: enChat.topics.all_messages }));
    expect(onPick).toHaveBeenLastCalledWith(null);
    fireEvent.click(screen.getByRole("button", { name: /Closed/ }));
    fireEvent.click(screen.getByRole("option", { name: /Old idea/ }));
    expect(onPick).toHaveBeenLastCalledWith("t3");
    expect(onFilterChange).not.toHaveBeenCalled();
  });

  it("selects a topic to open its actions without picking it, so focus stays in the menu", () => {
    const { onPick, onFilterChange } = renderRail();
    fireEvent.contextMenu(within(mainList()).getByRole("option", { name: /Login bug/ }));
    expect(onFilterChange).toHaveBeenLastCalledWith("t2");
    expect(onPick).not.toHaveBeenCalled();
  });

  it("renames the active topic with F2 and saves on Enter", () => {
    updateMutateAsync.mockResolvedValue(undefined);
    renderRail({ filter: "t2" });
    const list = mainList();
    list.focus();
    fireEvent.keyDown(list, { key: "F2" });
    const input = screen.getByRole("textbox", { name: enChat.topics.rename });
    expect(input).toHaveValue("Login bug");
    fireEvent.change(input, { target: { value: "Sign-in bug" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(updateMutateAsync).toHaveBeenCalledWith({ sessionId: "s1", topicId: "t2", title: "Sign-in bug" });
  });

  it("creates a topic from the input and selects it", async () => {
    createMutateAsync.mockResolvedValue(topic({ id: "t9", number: 9, title: "Pricing" }));
    const { onFilterChange, onPick } = renderRail();
    const input = screen.getByRole("textbox", { name: enChat.topics.new_topic });
    fireEvent.change(input, { target: { value: "  Pricing  " } });
    await act(async () => {
      fireEvent.keyDown(input, { key: "Enter" });
    });
    expect(createMutateAsync).toHaveBeenCalledWith({ sessionId: "s1", title: "Pricing" });
    expect(input).toHaveValue("");
    expect(onFilterChange).toHaveBeenCalledWith("t9");
    // It lands when the server answers, wherever the person is by then.
    expect(onPick).not.toHaveBeenCalled();
  });

  it("shows the selected topic's notes and closes on Escape", () => {
    const { onClose } = renderRail({ filter: "t1" });
    expect(screen.getByRole("region", { name: "T1 Billing export" })).toBeInTheDocument();
    expect(screen.getByTestId("notes")).toHaveTextContent("t1");
    fireEvent.keyDown(mainList(), { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("opens the closed group when a closed topic is selected", () => {
    renderRail({ filter: "t3" });
    expect(screen.getByRole("button", { name: /Closed/ })).toHaveAttribute("aria-expanded", "true");
  });

  it("hides creation and renaming when read-only", () => {
    renderRail({ readOnly: true, filter: "t1" });
    expect(screen.queryByRole("textbox", { name: enChat.topics.new_topic })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: enChat.topics.topic_actions })).not.toBeInTheDocument();
    fireEvent.keyDown(mainList(), { key: "F2" });
    expect(screen.queryByRole("textbox", { name: enChat.topics.rename })).not.toBeInTheDocument();
  });

  it("merges the selected topic into another open topic and follows it", async () => {
    mergeMutateAsync.mockResolvedValue(topic({ id: "t2", number: 2, title: "Login bug" }));
    const { onFilterChange, onPick } = renderRail({ filter: "t1" });
    fireEvent.click(screen.getByRole("button", { name: enChat.topics.topic_actions }));
    fireEvent.click(screen.getByRole("menuitem", { name: enChat.topics.merge_into }));
    expect(await screen.findByText("Merge T1 Billing export into")).toBeInTheDocument();
    // Only the other open topics are offered: no General, no closed topic.
    expect(screen.queryByRole("button", { name: enChat.topics.general })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "T3 Old idea" })).not.toBeInTheDocument();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "T2 Login bug" }));
    });
    expect(mergeMutateAsync).toHaveBeenCalledWith({ sessionId: "s1", topicId: "t1", intoTopicId: "t2" });
    expect(onFilterChange).toHaveBeenCalledWith("t2");
    expect(onPick).not.toHaveBeenCalled();
  });

  it("selects the merge target before the server answers, and goes back if the merge fails", async () => {
    let settle: { resolve: (topic: ChatTopic) => void; reject: (err: Error) => void } | undefined;
    mergeMutateAsync.mockImplementation(
      () =>
        new Promise<ChatTopic>((resolve, reject) => {
          settle = { resolve, reject };
        }),
    );
    const { onFilterChange, rerender } = renderRail({ filter: "t1" });
    fireEvent.click(screen.getByRole("button", { name: enChat.topics.topic_actions }));
    fireEvent.click(screen.getByRole("menuitem", { name: enChat.topics.merge_into }));
    await screen.findByText("Merge T1 Billing export into");
    fireEvent.click(screen.getByRole("button", { name: "T2 Login bug" }));

    // The target is selected in the same update as the merge starts.
    expect(onFilterChange).toHaveBeenCalledTimes(1);
    expect(onFilterChange).toHaveBeenLastCalledWith("t2");
    rerender({ filter: "t2" });
    expect(within(mainList()).getByRole("option", { name: /Login bug/ })).toHaveAttribute("aria-selected", "true");

    await act(async () => {
      settle!.reject(new Error("nope"));
    });
    expect(onFilterChange).toHaveBeenLastCalledWith("t1");
    expect(toastError).toHaveBeenCalledWith(enChat.topics.merge_failed);
  });

  it("opens a topic's actions from the keyboard and reports a failed merge", async () => {
    mergeMutateAsync.mockRejectedValue(new Error("nope"));
    renderRail({ filter: "t1" });
    const list = mainList();
    list.focus();
    fireEvent.keyDown(list, { key: "F10", shiftKey: true });
    fireEvent.click(await screen.findByRole("menuitem", { name: enChat.topics.merge_into }));
    await act(async () => {
      fireEvent.click(await screen.findByRole("button", { name: "T2 Login bug" }));
    });
    expect(toastError).toHaveBeenCalledWith(enChat.topics.merge_failed);
  });

  it("prefetches a filter's first page once when its row is hovered or reached by the keyboard", async () => {
    const listChatMessagesPage = vi.fn().mockResolvedValue({
      messages: [],
      limit: 50,
      has_more: false,
      next_cursor: null,
    });
    setApiInstance({ listChatMessagesPage } as unknown as ApiClient);
    const { qc } = renderRail();

    const login = within(mainList()).getByRole("option", { name: /Login bug/ });
    fireEvent.pointerEnter(login);
    fireEvent.pointerEnter(login);
    await waitFor(() =>
      expect(qc.getQueryData(chatKeys.messagesPageForTopic("s1", "t2"))).toBeDefined(),
    );
    fireEvent.pointerEnter(login);
    expect(listChatMessagesPage).toHaveBeenCalledTimes(1);
    expect(listChatMessagesPage).toHaveBeenCalledWith("s1", { before: null, limit: 50, topicId: "t2" });

    // The keyboard: All messages is active on focus, then General.
    const list = mainList();
    act(() => list.focus());
    fireEvent.keyDown(list, { key: "ArrowDown" });
    await waitFor(() =>
      expect(listChatMessagesPage).toHaveBeenCalledWith("s1", { before: null, limit: 50, topicId: "general" }),
    );
    expect(listChatMessagesPage).toHaveBeenCalledWith("s1", { before: null, limit: 50 });
  });

  it("marks a topic busy while its merge is in flight", async () => {
    const { qc } = renderRail();
    act(() => {
      void qc
        .getMutationCache()
        .build(qc, { mutationKey: chatTopicKeys.merge(), mutationFn: () => new Promise(() => {}) })
        .execute({ sessionId: "s1", topicId: "t2", intoTopicId: "t1" });
    });
    await waitFor(() =>
      expect(within(mainList()).getByRole("option", { name: /Login bug/ })).toHaveAttribute("aria-busy", "true"),
    );
    expect(screen.getByRole("img", { name: enChat.topics.merging })).toBeInTheDocument();
  });
});

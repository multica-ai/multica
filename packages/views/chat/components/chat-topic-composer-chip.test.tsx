import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import type { ChatTopic } from "@multica/core/types";
import enChat from "../../locales/en/chat.json";
import enIssues from "../../locales/en/issues.json";

const createMutateAsync = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/chat/topics", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/chat/topics")>()),
  useCreateChatTopic: () => ({ mutateAsync: createMutateAsync, isPending: false }),
}));

import { chatTopicKeys } from "@multica/core/chat/topics";
import { ChatTopicComposerChip } from "./chat-topic-composer-chip";

const TEST_RESOURCES = { en: { chat: enChat, issues: enIssues } };
const C = enChat.topics.composer;

function topic(overrides: Partial<ChatTopic> & Pick<ChatTopic, "id" | "number">): ChatTopic {
  return {
    chat_session_id: "s1",
    ref: `T${overrides.number}`,
    title: `Topic ${overrides.number}`,
    status: "open",
    merged_into_id: null,
    open_question_count: 0,
    status_line: "",
    last_activity_at: "2026-07-10T00:00:00Z",
    created_at: "2026-07-10T00:00:00Z",
    updated_at: "2026-07-10T00:00:00Z",
    created_by_type: "member",
    created_by_id: "user-1",
    restarted_at: null,
    ...overrides,
  };
}

const TOPICS = [
  topic({ id: "t1", number: 1, title: "Billing export" }),
  topic({ id: "t2", number: 2, title: "Login bug" }),
];

function renderChip(target: string, topics: ChatTopic[] = TOPICS) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(chatTopicKeys.list("s1"), topics);
  const onTargetChange = vi.fn();
  const utils = render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatTopicComposerChip sessionId="s1" target={target} onTargetChange={onTargetChange} />
      </I18nProvider>
    </QueryClientProvider>,
  );
  return { ...utils, onTargetChange };
}

const trigger = (target: string) => screen.getByRole("button", { name: `Next message goes to: ${target}` });

beforeEach(() => {
  createMutateAsync.mockReset();
});

describe("ChatTopicComposerChip", () => {
  it("stays out of the composer while the chat has no topics", () => {
    const { container } = renderChip("auto", []);
    expect(container).toBeEmptyDOMElement();
  });

  it("names where the next message goes", () => {
    renderChip("t2");
    expect(trigger("T2 Login bug")).toHaveTextContent("T2 Login bug");
  });

  it("falls back to Auto when the chosen topic is gone", () => {
    renderChip("t-missing");
    expect(trigger(C.auto)).toBeInTheDocument();
  });

  it("lists Auto, General and the topics, and picks one", () => {
    const { onTargetChange } = renderChip("auto");
    fireEvent.click(trigger(C.auto));
    expect(screen.getByRole("button", { name: enChat.topics.general })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /Billing export/ }));
    expect(onTargetChange).toHaveBeenCalledWith("t1");
  });

  it("filters the list as you type", () => {
    renderChip("auto");
    fireEvent.click(trigger(C.auto));
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "login" } });
    expect(screen.getByRole("button", { name: /Login bug/ })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Billing export/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: enChat.topics.general })).not.toBeInTheDocument();
  });

  it("starts a new topic and sends to it once it exists", async () => {
    createMutateAsync.mockResolvedValue(topic({ id: "t9", number: 9, title: "Pricing" }));
    const { onTargetChange } = renderChip("auto");
    fireEvent.click(trigger(C.auto));
    fireEvent.click(screen.getByRole("button", { name: C.new_topic }));
    const input = screen.getByRole("textbox", { name: C.new_topic_title });
    fireEvent.change(input, { target: { value: "Pricing" } });
    await act(async () => {
      fireEvent.keyDown(input, { key: "Enter" });
    });
    expect(createMutateAsync).toHaveBeenCalledWith({ sessionId: "s1", title: "Pricing" });
    expect(onTargetChange).toHaveBeenCalledWith("t9");
  });
});

import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import type { ChatMessage, ChatTopic } from "@multica/core/types";
import enChat from "../../locales/en/chat.json";
import enIssues from "../../locales/en/issues.json";

const flag = vi.hoisted(() => ({ on: true }));
const moveMutateAsync = vi.hoisted(() => vi.fn());
const toastError = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/config")>()),
  useFeatureEnabled: () => flag.on,
}));

vi.mock("@multica/core/chat/topics", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/chat/topics")>()),
  useMoveChatMessageTopic: () => ({ mutateAsync: moveMutateAsync }),
}));

vi.mock("sonner", () => ({ toast: { error: toastError } }));

import { chatTopicKeys } from "@multica/core/chat/topics";
import { ChatMessageTopicChip } from "./chat-message-topic-chip";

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
  topic({ id: "t7", number: 7, title: "Billing export" }),
  topic({ id: "t8", number: 8, title: "Login bug" }),
];

type ChipMessage = Pick<ChatMessage, "id" | "chat_session_id" | "topic_id" | "topic_filed_by">;

function renderChip(message: ChipMessage) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(chatTopicKeys.list("s1"), TOPICS);
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatMessageTopicChip message={message} />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

const filed: ChipMessage = { id: "m1", chat_session_id: "s1", topic_id: "t7", topic_filed_by: "router" };
const chipName = `Topic T7 Billing export. ${enChat.topics.filed_by.router}`;

beforeEach(() => {
  flag.on = true;
  moveMutateAsync.mockReset();
  toastError.mockReset();
});

describe("ChatMessageTopicChip", () => {
  it("renders nothing with the flag off or for a message without a topic", () => {
    flag.on = false;
    const off = renderChip(filed);
    expect(off.container).toBeEmptyDOMElement();
    off.unmount();

    flag.on = true;
    const general = renderChip({ ...filed, topic_id: null, topic_filed_by: null });
    expect(general.container).toBeEmptyDOMElement();
  });

  it("shows the topic and says how the message was filed", () => {
    renderChip(filed);
    const chip = screen.getByRole("button", { name: chipName });
    expect(chip).toHaveTextContent("T7");
    expect(chip).toHaveTextContent("Billing export");
  });

  it("names only the topic when the message has no filing reason, as an agent's reply", () => {
    renderChip({ ...filed, topic_filed_by: null });
    const chip = screen.getByRole("button", { name: "Topic T7 Billing export" });
    expect(chip.getAttribute("aria-label")).toBe("Topic T7 Billing export");
  });

  it("moves the message to another topic or back to General", async () => {
    moveMutateAsync.mockResolvedValue(null);
    renderChip(filed);
    fireEvent.click(screen.getByRole("button", { name: chipName }));
    expect(screen.getByText(enChat.topics.message_chip.move)).toBeInTheDocument();
    expect(screen.getByText(enChat.topics.filed_by.router)).toBeInTheDocument();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /Login bug/ }));
    });
    expect(moveMutateAsync).toHaveBeenCalledWith({ sessionId: "s1", messageId: "m1", topicId: "t8" });

    fireEvent.click(screen.getByRole("button", { name: chipName }));
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: enChat.topics.general }));
    });
    expect(moveMutateAsync).toHaveBeenLastCalledWith({ sessionId: "s1", messageId: "m1", topicId: null });
  });

  it("does nothing when the same topic is picked, and reports a failed move", async () => {
    moveMutateAsync.mockRejectedValue(new Error("nope"));
    renderChip(filed);
    fireEvent.click(screen.getByRole("button", { name: chipName }));
    fireEvent.click(screen.getByRole("button", { name: "T7 Billing export" }));
    expect(moveMutateAsync).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: chipName }));
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /Login bug/ }));
    });
    expect(toastError).toHaveBeenCalledWith(enChat.topics.message_chip.move_failed);
  });
});

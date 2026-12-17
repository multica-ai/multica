import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import type { ChatSession, ChatTopic } from "@multica/core/types";
import enChat from "../../locales/en/chat.json";

import { chatTopicKeys, GENERAL_TOPIC } from "@multica/core/chat/topics";
import { ChatTopicEmptyState, isEmptyTopicView } from "./chat-topic-empty-state";

const TEST_RESOURCES = { en: { chat: enChat } };
const E = enChat.topics.empty;

const topic: ChatTopic = {
  id: "t6",
  chat_session_id: "s1",
  number: 6,
  ref: "T6",
  title: "Billing export",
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
};

function session(lastMessage: boolean): ChatSession {
  return {
    id: "s1",
    workspace_id: "ws-1",
    agent_id: "agent-1",
    creator_id: "user-1",
    title: "Release work",
    status: "active",
    has_unread: false,
    last_message: lastMessage
      ? { role: "user", content: "hello", created_at: new Date().toISOString() }
      : null,
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString(),
  };
}

function renderEmpty(filter: string, topics: ChatTopic[] = [topic]) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(chatTopicKeys.list("s1"), topics);
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatTopicEmptyState sessionId="s1" filter={filter} />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

describe("isEmptyTopicView", () => {
  it("is a topic view only when a topic or General is selected in a chat that has messages", () => {
    expect(isEmptyTopicView({ topicsEnabled: true, topicFilter: "t6", session: session(true) })).toBe(true);
    expect(
      isEmptyTopicView({ topicsEnabled: true, topicFilter: GENERAL_TOPIC, session: session(true) }),
    ).toBe(true);
  });

  it("keeps the new-chat empty state for a chat with no messages, no selection or no topics", () => {
    expect(isEmptyTopicView({ topicsEnabled: true, topicFilter: "t6", session: session(false) })).toBe(false);
    expect(isEmptyTopicView({ topicsEnabled: true, topicFilter: null, session: session(true) })).toBe(false);
    expect(isEmptyTopicView({ topicsEnabled: false, topicFilter: "t6", session: session(true) })).toBe(false);
    expect(isEmptyTopicView({ topicsEnabled: true, topicFilter: "t6", session: null })).toBe(false);
  });
});

describe("ChatTopicEmptyState", () => {
  it("names the selected topic by its reference, with no starters or agent card", () => {
    const { container } = renderEmpty("t6");
    expect(screen.getByText("No messages in T6 yet")).toBeInTheDocument();
    expect(screen.getByText(E.description)).toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
    expect(container.querySelector("img")).toBeNull();
  });

  it("names General for the general stream", () => {
    renderEmpty(GENERAL_TOPIC);
    expect(screen.getByText("No messages in General yet")).toBeInTheDocument();
    expect(screen.getByText(E.general_description)).toBeInTheDocument();
  });

  it("falls back to a generic line while the topic is not known yet", () => {
    renderEmpty("t9", []);
    expect(screen.getByText(E.title_unknown)).toBeInTheDocument();
  });
});

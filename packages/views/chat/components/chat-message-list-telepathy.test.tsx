import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactElement } from "react";
import type { ChatMessage, ChatPendingTask, Telepathy } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";

// Telepathy in a chat: the running turn's message renders as a card in the
// transcript, its liveness follows the session's in-flight task, and a
// person's sensitive reply renders as a lock line instead of its stored text.

const mutateAsync = vi.hoisted(() => vi.fn());

// A zero-height jsdom viewport needs an eager list. Use the real row keys
// so the live-to-persisted handoff still exercises React reconciliation.
vi.mock("./chat-virtual-list", () => ({
  ChatVirtualList: ({
    data,
    itemContent,
    footer,
    following,
  }: {
    data: { key: string }[];
    itemContent: (i: number, item: unknown) => ReactElement;
    footer: ReactElement;
    following: boolean;
  }) => {
    return (
      <div data-follow-at-bottom={String(following)}>
        {data.map((item, i) => (
          <div key={item.key} data-row-key={item.key}>
            {itemContent(i, item)}
          </div>
        ))}
        {footer}
      </div>
    );
  },
}));
vi.mock("@multica/core/chat/mutations", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/chat/mutations")>()),
  useReplyToChatTelepathy: () => ({ mutateAsync, isPending: false }),
}));
vi.mock("@multica/core/auth", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/auth")>()),
  useAuthStore: (select: (s: { user: { id: string } }) => unknown) => select({ user: { id: "user-1" } }),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (type: string) => (type === "agent" ? "Lambda" : "Ada"),
  }),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));

import { ChatMessageList } from "./chat-message-list";

const telepathy: Telepathy = {
  id: "tp-1",
  task_id: "task-1",
  agent_id: "agent-1",
  source: "marker",
  kind: "ask",
  sensitive_reply: false,
  run_live: true,
  waiting: true,
  status: "open",
};

function carrier(extra: Partial<Telepathy> = {}): ChatMessage {
  return {
    id: "m-carrier",
    chat_session_id: "session-1",
    role: "assistant",
    content: "Paste the six-digit code from your phone.",
    task_id: null,
    created_at: "2026-12-18T10:00:00Z",
    message_kind: "telepathy",
    telepathy: { ...telepathy, ...extra },
  };
}

function renderList(messages: ChatMessage[], pendingTask: ChatPendingTask | null | undefined) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <ChatMessageList messages={messages} pendingTask={pendingTask} availability="online" />
    </QueryClientProvider>,
  );
}

const state = () => screen.getByTestId("telepathy-state").textContent ?? "";

describe("ChatMessageList — Telepathy", () => {
  beforeEach(() => {
    mutateAsync.mockReset();
    mutateAsync.mockResolvedValue({ message_id: "m-reply" });
  });

  it("draws the running turn's message as a live card while that turn is in flight", () => {
    renderList([carrier()], { task_id: "task-1", status: "running" });
    const card = screen.getByTestId("telepathy-card");
    expect(card.getAttribute("data-telepathy-id")).toBe("tp-1");
    expect(card.textContent).toContain("Paste the six-digit code from your phone.");
    expect(card.textContent).toContain("from Lambda");
    expect(state()).toContain("Goes into the live run");
    expect(state()).toContain("The agent is waiting for your reply");
  });

  it("says the run has ended once another task, or none, is in flight", () => {
    const { unmount } = renderList([carrier()], { task_id: "task-2", status: "running" });
    expect(state()).toContain("The run has ended. Your reply starts a new run.");
    unmount();
    renderList([carrier()], {});
    expect(state()).toContain("The run has ended. Your reply starts a new run.");
  });

  it("trusts the payload until the in-flight task is known", () => {
    renderList([carrier({ waiting: false })], undefined);
    expect(state()).toContain("Goes into the live run");
    expect(state()).not.toContain("waiting");
  });

  it("sends the reply into the conversation the message came from", async () => {
    renderList([carrier({ sensitive_reply: true })], { task_id: "task-1", status: "running" });
    const input = screen.getByTestId("telepathy-reply-input");
    expect(input.getAttribute("type")).toBe("password");
    fireEvent.change(input, { target: { value: "481516" } });
    await act(async () => {
      fireEvent.keyDown(input, { key: "Enter" });
    });
    expect(mutateAsync).toHaveBeenCalledWith({
      sessionId: "session-1",
      carrierMessageId: "m-carrier",
      telepathyId: "tp-1",
      content: "481516",
      sensitive: true,
    });
  });

  it("shows a sensitive reply as a lock line instead of its stored text", () => {
    const reply: ChatMessage = {
      id: "m-reply",
      chat_session_id: "session-1",
      role: "user",
      content: "Sensitive reply. Read it once with `multica telepathy read tp-1`.",
      task_id: null,
      created_at: "2026-12-18T10:01:00Z",
      telepathy_reply: { telepathy_id: "tp-1", sensitive: true, delivery: "wait" },
    };
    renderList(
      [carrier({ status: "answered", reply: { author_id: "user-1", chat_message_id: "m-reply", sensitive: true, delivery: "wait", replied_at: "2026-12-18T10:01:00Z" } }), reply],
      { task_id: "task-1", status: "running" },
    );
    expect(screen.getByTestId("telepathy-sensitive-reply").textContent).toBe("Sensitive reply sent to the run");
    expect(screen.queryByText(/Read it once/)).toBeNull();
    expect(state()).toContain("Answered by Ada");
    expect(state()).toContain("Received while the agent waited");
    expect(screen.queryByTestId("telepathy-reply-input")).toBeNull();
  });

  it("renders a telepathy-kind message without a readable payload as an ordinary reply", () => {
    renderList([{ ...carrier(), telepathy: undefined }], null);
    expect(screen.queryByTestId("telepathy-card")).toBeNull();
    expect(screen.getByText("Paste the six-digit code from your phone.")).toBeTruthy();
  });
});

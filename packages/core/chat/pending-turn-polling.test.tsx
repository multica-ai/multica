// @vitest-environment jsdom
import { act, cleanup, renderHook } from "@testing-library/react";
import {
  QueryClient,
  QueryClientProvider,
  useInfiniteQuery,
  useQuery,
  type InfiniteData,
} from "@tanstack/react-query";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "../api";
import { WSContext, type WSContextValue, type WSStatus } from "../realtime/context";
import type { ChatMessage, ChatMessagesPage } from "../types/chat";
import type { TaskMessagePayload } from "../types/events";
import {
  PENDING_TURN_POLL_MS,
  chatKeys,
  chatMessagesPageOptions,
  pendingChatTaskOptions,
  taskMessagesOptions,
  usePendingChatTurnPolling,
} from "./queries";

vi.mock("../api", () => ({
  api: {
    getPendingChatTask: vi.fn(),
    listChatMessagesPage: vi.fn(),
    listTaskMessages: vi.fn(),
  },
}));

const wsId = "workspace";
const sessionId = "chat-session";
const taskId = "4a2e8d1c-7f9b-4e2a-9c1d-123456789abc";
const otherTaskId = "9b1d2e3f-4a5b-4c6d-8e7f-0123456789ab";
const prompt: ChatMessage = {
  id: "prompt",
  chat_session_id: sessionId,
  role: "user",
  content: "Hello",
  task_id: taskId,
  created_at: "2026-11-26T00:00:00Z",
};
const reply: ChatMessage = { ...prompt, id: "reply", role: "assistant", content: "Saved reply" };
const page = (messages: ChatMessage[]): ChatMessagesPage => ({ messages, limit: 50, has_more: false });
const step = (seq: number): TaskMessagePayload => ({ task_id: taskId, issue_id: "", type: "text", content: `part${seq}`, seq });

function fakeSocket(initial: WSStatus) {
  let status = initial;
  const listeners = new Set<() => void>();
  const value = {
    subscribeStatus: (listener: () => void) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    getStatus: () => status,
    subscribeTask: () => () => {},
  } as unknown as WSContextValue;
  return {
    value,
    set(next: WSStatus) {
      status = next;
      listeners.forEach((listener) => listener());
    },
  };
}

// The conversation as the chat surface reads it: history, the running turn,
// and the turn's live transcript.
function openConversation(client: QueryClient, socket: WSContextValue) {
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>
      <WSContext value={socket}>{children}</WSContext>
    </QueryClientProvider>
  );
  return renderHook(() => {
    const history = useInfiniteQuery(chatMessagesPageOptions(sessionId));
    const pending = useQuery(pendingChatTaskOptions(sessionId));
    const transcript = useQuery(taskMessagesOptions(taskId));
    usePendingChatTurnPolling(wsId, sessionId, pending.data?.task_id);
    return {
      messages: history.data?.pages.flatMap((p) => p.messages) ?? [],
      pendingTaskId: pending.data?.task_id,
      pendingStatus: pending.data?.status,
      transcript: transcript.data ?? [],
    };
  }, { wrapper });
}

// A poll's requests settle over several ticks after its timer fires.
async function advance(ms: number) {
  await act(() => vi.advanceTimersByTimeAsync(ms));
  for (let i = 0; i < 3; i++) await act(() => vi.advanceTimersByTimeAsync(1));
}

describe("usePendingChatTurnPolling", () => {
  let client: QueryClient;

  beforeEach(() => {
    vi.useFakeTimers();
    client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    vi.mocked(api.getPendingChatTask).mockResolvedValue({ task_id: taskId, status: "queued" });
    vi.mocked(api.listChatMessagesPage).mockResolvedValue(page([prompt]));
    vi.mocked(api.listTaskMessages).mockResolvedValue([step(1)]);
  });

  afterEach(() => {
    cleanup();
    client.clear();
    vi.resetAllMocks();
    vi.useRealTimers();
  });

  it("shows the saved reply without Stop when the socket never connects", async () => {
    client.setQueryData(chatKeys.sessions(wsId), []);
    client.setQueryData(chatKeys.pendingTasksHasAny(wsId), { has_pending: true });
    const { result } = openConversation(client, fakeSocket("reconnecting").value);
    await advance(0);
    expect(result.current).toMatchObject({ messages: [prompt], pendingTaskId: taskId, pendingStatus: "queued" });

    // The run starts, streams and finishes on the server; no event reaches this client.
    vi.mocked(api.getPendingChatTask).mockResolvedValue({ task_id: taskId, status: "running" });
    vi.mocked(api.listTaskMessages).mockResolvedValue([step(1), step(2)]);
    await advance(PENDING_TURN_POLL_MS);
    expect(result.current.transcript).toEqual([step(1), step(2)]);
    expect(result.current).toMatchObject({ pendingTaskId: taskId, pendingStatus: "running" });

    // The running turn is dropped only after the reply is in the history.
    let historyHadReplyWhenTurnDropped = false;
    vi.mocked(api.getPendingChatTask).mockImplementation(async () => {
      const history = client.getQueryData<InfiniteData<ChatMessagesPage>>(chatKeys.messagesPage(sessionId));
      historyHadReplyWhenTurnDropped = !!history?.pages[0]?.messages.some((m) => m.id === reply.id);
      return {};
    });
    vi.mocked(api.listChatMessagesPage).mockResolvedValue(page([prompt, reply]));
    vi.mocked(api.listTaskMessages).mockResolvedValue([step(1), step(2), step(3)]);
    await advance(PENDING_TURN_POLL_MS);

    expect(result.current.messages).toEqual([prompt, reply]);
    expect(result.current.pendingTaskId).toBeUndefined();
    expect(historyHadReplyWhenTurnDropped).toBe(true);
    expect(result.current.transcript).toEqual([step(1), step(2), step(3)]);
    // The session list and the running indicators refresh as on task:completed.
    expect(client.getQueryState(chatKeys.sessions(wsId))?.isInvalidated).toBe(true);
    expect(client.getQueryState(chatKeys.pendingTasksHasAny(wsId))?.isInvalidated).toBe(true);

    // Nothing is running any more, so nothing polls.
    const calls = vi.mocked(api.getPendingChatTask).mock.calls.length;
    await advance(PENDING_TURN_POLL_MS * 3);
    expect(api.getPendingChatTask).toHaveBeenCalledTimes(calls);
  });

  it("does not poll while the socket is connected, and stops once it connects", async () => {
    const socket = fakeSocket("connected");
    openConversation(client, socket.value);
    await advance(PENDING_TURN_POLL_MS * 3);
    expect(api.getPendingChatTask).toHaveBeenCalledTimes(1);

    act(() => socket.set("reconnecting"));
    await advance(PENDING_TURN_POLL_MS);
    expect(api.getPendingChatTask).toHaveBeenCalledTimes(2);

    act(() => socket.set("connected"));
    await advance(PENDING_TURN_POLL_MS * 3);
    expect(api.getPendingChatTask).toHaveBeenCalledTimes(2);
  });

  it("follows the server's queue while the turn is still in flight", async () => {
    const { result } = openConversation(client, fakeSocket("reconnecting").value);
    await advance(0);
    // Another tab moved a follow-up ahead of this turn.
    vi.mocked(api.getPendingChatTask).mockResolvedValue({
      task_id: otherTaskId,
      status: "running",
      queued_tasks: [{ task_id: taskId, status: "queued", created_at: "2026-11-26T00:00:00Z" }],
    });
    await advance(PENDING_TURN_POLL_MS);

    expect(result.current).toMatchObject({ pendingTaskId: otherTaskId, pendingStatus: "running" });
    expect(api.listChatMessagesPage).toHaveBeenCalledTimes(1);
  });

  it("keeps the turn when the history cannot load, and recovers on the next poll", async () => {
    const { result } = openConversation(client, fakeSocket("reconnecting").value);
    await advance(0);
    vi.mocked(api.getPendingChatTask).mockResolvedValue({});
    vi.mocked(api.listChatMessagesPage)
      .mockRejectedValueOnce(new Error("history unavailable"))
      .mockResolvedValue(page([prompt, reply]));

    await advance(PENDING_TURN_POLL_MS);
    expect(result.current).toMatchObject({ messages: [prompt], pendingTaskId: taskId });

    await advance(PENDING_TURN_POLL_MS);
    expect(result.current.messages).toEqual([prompt, reply]);
    expect(result.current.pendingTaskId).toBeUndefined();
  });
});

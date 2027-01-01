// @vitest-environment jsdom
import { focusManager, InfiniteQueryObserver, QueryObserver } from "@tanstack/react-query";
import { expect, it, vi } from "vitest";
import { api } from "../api";
import { createQueryClient } from "../query-client";
import type { ChatMessage, ChatSteerStatus } from "../types";
import { chatMessagesOptions, chatMessagesPageOptions } from "./queries";

vi.mock("../api", () => ({
  api: { getPendingChatTask: vi.fn(), listChatMessages: vi.fn(), listChatMessagesPage: vi.fn() },
}));

it("polls waiting and accepted user receipts, checks unknown on refocus, and stops after application", async () => {
  vi.useFakeTimers();
  let status: ChatSteerStatus = "waiting";
  const messages = (): ChatMessage[] => [{
    id: "original", chat_session_id: "session", task_id: "queued", role: "user",
    content: "Keep my message", created_at: "", steer_status: status,
  }];
  vi.mocked(api.listChatMessages).mockImplementation(async () => messages());
  vi.mocked(api.listChatMessagesPage).mockImplementation(async () => ({
    messages: messages(), limit: 50, has_more: false,
  }));
  const client = createQueryClient();
  client.mount();
  focusManager.setFocused(true);
  const flat = new QueryObserver(client, chatMessagesOptions("session"));
  const paged = new InfiniteQueryObserver(client, chatMessagesPageOptions("session"));
  const unsubscribeFlat = flat.subscribe(() => {});
  const unsubscribePaged = paged.subscribe(() => {});
  const expectReads = (count: number) => {
    expect(api.listChatMessages).toHaveBeenCalledTimes(count);
    expect(api.listChatMessagesPage).toHaveBeenCalledTimes(count);
  };

  try {
    await vi.advanceTimersByTimeAsync(0);
    expectReads(1);
    expect(flat.getCurrentResult().data?.[0]?.steer_status).toBe("waiting");
    status = "accepted";
    await vi.advanceTimersByTimeAsync(3000);
    expectReads(2);
    expect(paged.getCurrentResult().data?.pages[0]?.messages[0]?.steer_status).toBe("accepted");
    status = "unknown";
    await vi.advanceTimersByTimeAsync(3000);
    expectReads(3);
    await vi.advanceTimersByTimeAsync(15_000);
    expectReads(3);

    status = "applied";
    focusManager.setFocused(false);
    focusManager.setFocused(true);
    await vi.advanceTimersByTimeAsync(0);
    expectReads(4);
    expect(flat.getCurrentResult().data).toEqual(messages());
    expect(paged.getCurrentResult().data?.pages[0]?.messages).toEqual(messages());
    await vi.advanceTimersByTimeAsync(15_000);
    expectReads(4);
  } finally {
    unsubscribeFlat();
    unsubscribePaged();
    client.unmount();
    client.clear();
    focusManager.setFocused(undefined);
    vi.useRealTimers();
  }
});

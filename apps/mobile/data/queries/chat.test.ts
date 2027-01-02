import { QueryClient } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  chatKeys,
  pendingChatTaskOptions,
  syncChatSessionQueries,
} from "./chat";

const { getPendingChatTask } = vi.hoisted(() => ({
  getPendingChatTask: vi.fn(),
}));

vi.mock("@/data/api", () => ({ api: { getPendingChatTask } }));

const TASK_ID = "11111111-1111-4111-8111-111111111111";

function clientWithPending(taskId: string) {
  const qc = new QueryClient();
  qc.setQueryData(chatKeys.pendingTask("session-1"), { task_id: taskId });
  qc.setQueryData(chatKeys.messages("session-1"), []);
  return qc;
}

function messagesAreStale(qc: QueryClient) {
  return qc.getQueryState(chatKeys.messages("session-1"))?.isInvalidated;
}

describe("pendingChatTaskOptions", () => {
  beforeEach(() => getPendingChatTask.mockReset());

  it("polls only while a server task is pending", () => {
    const interval = pendingChatTaskOptions("session-1").refetchInterval as (
      query: unknown,
    ) => number | false;
    const query = (task_id?: string) => ({ state: { data: { task_id } } });

    expect(interval(query(TASK_ID))).toBe(10_000);
    expect(interval(query("optimistic-1"))).toBe(false);
    expect(interval(query())).toBe(false);
  });

  it("refreshes the messages when the pending task finished unnoticed", async () => {
    const qc = clientWithPending(TASK_ID);
    getPendingChatTask.mockResolvedValue({});

    await qc.fetchQuery({ ...pendingChatTaskOptions("session-1"), staleTime: 0 });

    expect(messagesAreStale(qc)).toBe(true);
  });

  it("leaves the messages alone while the same task is pending", async () => {
    const qc = clientWithPending(TASK_ID);
    getPendingChatTask.mockResolvedValue({ task_id: TASK_ID });

    await qc.fetchQuery({ ...pendingChatTaskOptions("session-1"), staleTime: 0 });

    expect(messagesAreStale(qc)).toBe(false);
  });
});

describe("syncChatSessionQueries", () => {
  it("refreshes a session the user returns to", async () => {
    const qc = clientWithPending(TASK_ID);

    await syncChatSessionQueries(qc, "session-1");

    expect(messagesAreStale(qc)).toBe(true);
  });

  it("keeps the local bubble of a send still in flight", async () => {
    const qc = clientWithPending("optimistic-1");

    await syncChatSessionQueries(qc, "session-1");

    expect(messagesAreStale(qc)).toBe(false);
  });
});

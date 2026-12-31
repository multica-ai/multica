// @vitest-environment node
import { QueryClient, QueryObserver } from "@tanstack/react-query";
import type { TaskMessagePayload } from "@multica/core/types";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@/data/api";
import { chatKeys, taskMessagesOptions } from "@/data/queries/chat";
import type { WSSubscriptionSetup } from "@/lib/use-ws-subscriptions";
import type { WSClient } from "./ws-client";
import { useChatSessionRealtime } from "./use-chat-session-realtime";
import { useChatSessionsRealtime } from "./use-chat-sessions-realtime";

const state = vi.hoisted(() => ({
  qc: undefined as unknown as QueryClient,
  setups: [] as WSSubscriptionSetup[],
}));
vi.mock("@/data/api", () => ({ api: { listTaskMessages: vi.fn() } }));
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQueryClient: () => state.qc,
}));
vi.mock("@/lib/use-ws-subscriptions", () => ({
  useWSSubscriptions: (setup: WSSubscriptionSetup) => { state.setups.push(setup); },
}));

const TASK_A = "123e4567-e89b-12d3-a456-426614174000";
const TASK_B = "223e4567-e89b-12d3-a456-426614174000";
const cleanups: (() => void)[] = [];

/** A chat run's frame as the server sends it: it names the run, not the session. */
function frame(taskId: string, seq: number): TaskMessagePayload {
  return { task_id: taskId, issue_id: "", seq, type: "tool_use", tool: "Bash" };
}

/** Mount the workspace-wide hook and the chat screen's hook, as the app does. */
function connect(activeSessionId: string | null) {
  useChatSessionsRealtime();
  useChatSessionRealtime(activeSessionId);
  const handlers = new Map<string, ((payload: unknown) => void)[]>();
  const reconnects: (() => void)[] = [];
  const ws = {
    on: (event: string, handler: (payload: unknown) => void) => {
      handlers.set(event, [...(handlers.get(event) ?? []), handler]);
      return () => {};
    },
    onReconnect: (handler: () => void) => {
      reconnects.push(handler);
      return () => {};
    },
  };
  for (const setup of state.setups) setup(ws as unknown as WSClient, "workspace-1");
  return {
    emit: (event: string, payload: unknown) => {
      for (const handler of handlers.get(event) ?? []) handler(payload);
    },
    reconnect: () => { for (const handler of reconnects) handler(); },
  };
}

function open(taskId: string) {
  const close = new QueryObserver(state.qc, taskMessagesOptions(taskId)).subscribe(() => {});
  cleanups.push(close);
  return close;
}

async function expectSteps(taskId: string, seqs: number[]) {
  await vi.waitFor(() => {
    expect(state.qc.getQueryState(chatKeys.taskMessages(taskId))?.fetchStatus).toBe("idle");
    expect(
      state.qc.getQueryData<TaskMessagePayload[]>(chatKeys.taskMessages(taskId))?.map((m) => m.seq),
    ).toEqual(seqs);
  });
}

describe("chat run steps", () => {
  beforeEach(() => {
    state.qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    state.setups = [];
    vi.mocked(api.listTaskMessages).mockReset().mockResolvedValue([]);
  });
  afterEach(() => {
    for (const cleanup of cleanups.splice(0)) cleanup();
    state.qc.clear();
  });

  it("appends steps that arrive after the first fetch came back empty", async () => {
    const ws = connect("session-a");
    open(TASK_A);
    await expectSteps(TASK_A, []);

    ws.emit("task:message", frame(TASK_A, 1));
    ws.emit("task:message", frame(TASK_A, 2));

    await expectSteps(TASK_A, [1, 2]);
  });

  it("keeps a step that arrives while the first fetch is in flight", async () => {
    let respond: (rows: TaskMessagePayload[]) => void = () => {};
    vi.mocked(api.listTaskMessages).mockReturnValue(
      new Promise((resolve) => { respond = resolve; }),
    );
    const ws = connect("session-a");
    open(TASK_A);

    ws.emit("task:message", frame(TASK_A, 2));
    respond([frame(TASK_A, 1)]);

    await expectSteps(TASK_A, [1, 2]);
  });

  it.each([["another session", "session-b"], ["a new chat", null]])(
    "keeps collecting a run's steps while %s is on screen, without mixing runs",
    async (_, activeSessionId) => {
      const ws = connect(activeSessionId);
      const leaveA = open(TASK_A);
      await expectSteps(TASK_A, []);
      leaveA();
      open(TASK_B);
      await expectSteps(TASK_B, []);

      ws.emit("task:message", frame(TASK_A, 1));
      ws.emit("task:message", frame(TASK_B, 7));

      await expectSteps(TASK_A, [1]);
      await expectSteps(TASK_B, [7]);
    },
  );

  it("does not start a timeline for a run nobody opened", async () => {
    const ws = connect("session-a");
    ws.emit("task:message", frame(TASK_B, 5));
    expect(state.qc.getQueryState(chatKeys.taskMessages(TASK_B))).toBeUndefined();

    vi.mocked(api.listTaskMessages).mockResolvedValue([1, 2, 3, 4, 5].map((seq) => frame(TASK_B, seq)));
    open(TASK_B);
    await expectSteps(TASK_B, [1, 2, 3, 4, 5]);
  });
});

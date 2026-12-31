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

/** The server's stored steps, 1 through `last`, returned by every later fetch. */
function store(taskId: string, last: number) {
  const rows = Array.from({ length: last }, (_, i) => frame(taskId, i + 1));
  vi.mocked(api.listTaskMessages).mockResolvedValue(rows);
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

    store(TASK_B, 5);
    open(TASK_B);
    await expectSteps(TASK_B, [1, 2, 3, 4, 5]);
  });

  it("leaves an issue run's steps to the run detail screen", async () => {
    const ws = connect("session-a");
    open(TASK_A);
    await expectSteps(TASK_A, []);
    ws.emit("task:message", { ...frame(TASK_A, 1), issue_id: "issue-1" });
    await expectSteps(TASK_A, []);
  });

  describe("when the first fetch is cancelled by leaving the chat", () => {
    it.each([
      ["after leaving", ["leave", 3]],
      ["before leaving", [3, "leave"]],
      ["before and after leaving", [2, "leave", 3]],
    ] as const)("reads the whole run on reopen if a step arrived %s", async (_, events) => {
      vi.mocked(api.listTaskMessages).mockReturnValueOnce(new Promise(() => {}));
      const ws = connect("session-b");
      const leave = open(TASK_A);
      for (const event of events) {
        if (event === "leave") leave();
        else ws.emit("task:message", frame(TASK_A, event));
      }

      store(TASK_A, 3);
      open(TASK_A);
      await expectSteps(TASK_A, [1, 2, 3]);
    });
  });

  describe("when the first fetch fails", () => {
    async function openWithFailedFetch(ws: ReturnType<typeof connect>, during: number[]) {
      let fail: (error: Error) => void = () => {};
      vi.mocked(api.listTaskMessages).mockReturnValueOnce(
        new Promise((_, reject) => { fail = reject; }),
      );
      const leave = open(TASK_A);
      for (const seq of during) ws.emit("task:message", frame(TASK_A, seq));
      fail(new Error("offline"));
      await vi.waitFor(() => {
        expect(state.qc.getQueryState(chatKeys.taskMessages(TASK_A))?.status).toBe("error");
      });
      return leave;
    }

    it.each([["after", [], [3]], ["during and after", [2], [3]]])(
      "reads the whole run on reopen if steps arrived %s it",
      async (_, during, after) => {
        const ws = connect("session-a");
        const leave = await openWithFailedFetch(ws, during);
        leave();
        for (const seq of after) ws.emit("task:message", frame(TASK_A, seq));

        store(TASK_A, 3);
        open(TASK_A);
        await expectSteps(TASK_A, [1, 2, 3]);
      },
    );

    it.each(["task:completed", "task:failed", "task:cancelled"])(
      "reads the whole run on %s while it is still on screen",
      async (event) => {
        const ws = connect("session-a");
        await openWithFailedFetch(ws, []);
        ws.emit("task:message", frame(TASK_A, 3));
        await expectSteps(TASK_A, [3]);

        store(TASK_A, 4);
        ws.emit(event, { task_id: TASK_A, issue_id: "", chat_session_id: "session-a" });
        await expectSteps(TASK_A, [1, 2, 3, 4]);
      },
    );
  });

  it("does not read a run again when it finishes with nothing missing", async () => {
    const ws = connect("session-a");
    open(TASK_A);
    await expectSteps(TASK_A, []);
    ws.emit("task:message", frame(TASK_A, 1));
    ws.emit("task:completed", { task_id: TASK_A, issue_id: "", chat_session_id: "session-a" });
    await expectSteps(TASK_A, [1]);
    expect(api.listTaskMessages).toHaveBeenCalledTimes(1);
  });

  describe("after a reconnect", () => {
    it("reads the run on screen again and keeps steps the response does not have", async () => {
      const ws = connect("session-a");
      open(TASK_A);
      await expectSteps(TASK_A, []);
      ws.emit("task:message", frame(TASK_A, 1));

      store(TASK_A, 3);
      ws.reconnect();
      ws.emit("task:message", frame(TASK_A, 4));
      await expectSteps(TASK_A, [1, 2, 3, 4]);
    });

    it("replaces a first fetch that started before the disconnect", async () => {
      let respond: (rows: TaskMessagePayload[]) => void = () => {};
      vi.mocked(api.listTaskMessages).mockReturnValueOnce(
        new Promise((resolve) => { respond = resolve; }),
      );
      const ws = connect("session-a");
      open(TASK_A);

      store(TASK_A, 3);
      ws.reconnect();
      respond([frame(TASK_A, 1)]);
      await expectSteps(TASK_A, [1, 2, 3]);
    });

    it.each([["is still sending steps", [4]], ["ended while offline", []]])(
      "reads a run left for another chat on reopen if it %s",
      async (_, later) => {
        const ws = connect("session-b");
        const leave = open(TASK_A);
        await expectSteps(TASK_A, []);
        leave();
        ws.emit("task:message", frame(TASK_A, 1));

        ws.reconnect();
        for (const seq of later) ws.emit("task:message", frame(TASK_A, seq));
        expect(api.listTaskMessages).toHaveBeenCalledTimes(1);

        store(TASK_A, 4);
        open(TASK_A);
        await expectSteps(TASK_A, [1, 2, 3, 4]);
      },
    );
  });
});

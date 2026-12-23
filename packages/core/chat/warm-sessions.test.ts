import { focusManager, QueryClient, QueryObserver } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import type { ChatMessage, ChatPendingTask } from "../types/chat";
import type { TaskMessagePayload } from "../types/events";
import { chatKeys, chatMessagesPageOptions, taskMessagesOptions } from "./queries";
import { ChatSessionWarmer, WARM_CONCURRENCY, WARM_REFRESH_DELAY_MS } from "./warm-sessions";

const TASK = "11111111-1111-4111-8111-111111111111";
const NEXT_TASK = "22222222-2222-4222-8222-222222222222";
const GC_TIME = 60_000;

const reply = (sessionId: string, taskId: string | null = null, id = `m-${sessionId}`): ChatMessage => ({
  id,
  chat_session_id: sessionId,
  role: "assistant",
  content: "reply",
  task_id: taskId,
  created_at: "2026-01-01T00:00:00Z",
});

/** Every request is recorded. `hold` keeps message pages open until `letGo`. */
function fakeApi() {
  const calls: string[] = [];
  const messages = new Map<string, ChatMessage[]>();
  const pending = new Map<string, ChatPendingTask>();
  const waiting: Array<() => void> = [];
  const state = { hold: false, openPages: 0, mostOpenPages: 0 };
  const api = new Proxy(
    {
      listChatMessagesPage: async (id: string) => {
        calls.push(`messages:${id}`);
        state.mostOpenPages = Math.max(state.mostOpenPages, ++state.openPages);
        if (state.hold) await new Promise<void>((done) => waiting.push(done));
        state.openPages--;
        return { messages: messages.get(id) ?? [reply(id)], limit: 50, has_more: false, next_cursor: null };
      },
      getPendingChatTask: async (id: string) => {
        calls.push(`pending:${id}`);
        return pending.get(id) ?? {};
      },
      listChatSessionWakeups: async (id: string) => {
        calls.push(`wakeups:${id}`);
        return [];
      },
      listTaskMessages: async (id: string) => {
        calls.push(`timeline:${id}`);
        return [];
      },
    } as Record<string, unknown>,
    {
      // Anything else, a mark-as-read included, is a request warming must not make.
      get: (target, key) => target[String(key)] ?? (() => { throw new Error(`unexpected request: ${String(key)}`); }),
    },
  );
  setApiInstance(api as unknown as ApiClient);
  return {
    calls,
    messages,
    pending,
    state,
    count: (call: string) => calls.filter((c) => c === call).length,
    pages: () => calls.filter((c) => c.startsWith("messages:")).map((c) => c.slice("messages:".length)),
    letGo: () => waiting.splice(0).forEach((done) => done()),
  };
}

const tick = (ms = 50) => vi.advanceTimersByTimeAsync(ms);

describe("ChatSessionWarmer", () => {
  let qc: QueryClient;
  let api: ReturnType<typeof fakeApi>;
  let warmer: ChatSessionWarmer;

  beforeEach(() => {
    vi.useFakeTimers();
    focusManager.setFocused(true);
    api = fakeApi();
    qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity, gcTime: GC_TIME } },
    });
    warmer = new ChatSessionWarmer(qc);
  });

  afterEach(() => {
    warmer.destroy();
    qc.clear();
    focusManager.setFocused(undefined);
    vi.useRealTimers();
  });

  const messagesOf = (id: string) =>
    qc.getQueryData<{ pages: { messages: ChatMessage[] }[] }>(chatKeys.messagesPage(id))?.pages[0]?.messages;
  const invalidate = (id: string) => qc.invalidateQueries({ queryKey: chatKeys.messagesPage(id) });

  it("loads every chat once, in the order given", async () => {
    warmer.setSessions(["a", "b", "c"], null);
    await tick();

    expect(api.pages()).toEqual(["a", "b", "c"]);
    for (const id of ["a", "b", "c"]) {
      expect(api.count(`pending:${id}`)).toBe(1);
      expect(api.count(`wakeups:${id}`)).toBe(1);
      expect(messagesOf(id)).toHaveLength(1);
    }
  });

  it("never loads more than the limit at once", async () => {
    api.state.hold = true;
    const ids = ["a", "b", "c", "d", "e"];
    warmer.setSessions(ids, null);
    await tick();
    expect(api.pages()).toEqual(ids.slice(0, WARM_CONCURRENCY));

    for (let i = 0; i < ids.length; i++) {
      api.letGo();
      await tick();
    }
    expect(api.pages()).toEqual(ids);
    expect(api.state.mostOpenPages).toBe(WARM_CONCURRENCY);
  });

  it("waits for the open chat's own messages", async () => {
    api.state.hold = true;
    const open = new QueryObserver(qc, chatMessagesPageOptions("open") as never);
    const off = open.subscribe(() => {});
    warmer.setSessions(["a"], "open");
    await tick(5_000);
    expect(api.pages()).toEqual(["open"]);

    api.state.hold = false;
    api.letGo();
    await tick();
    expect(api.pages()).toEqual(["open", "a"]);
    off();
  });

  it("keeps the running turn's timeline and takes its streamed steps without a request", async () => {
    api.pending.set("a", { task_id: TASK, status: "running" } as ChatPendingTask);
    warmer.setSessions(["a"], null);
    await tick();
    expect(api.count(`timeline:${TASK}`)).toBe(1);
    const before = api.calls.length;

    const step = { task_id: TASK, issue_id: "", seq: 1, type: "text", content: "Working" } as TaskMessagePayload;
    qc.setQueryData(taskMessagesOptions(TASK).queryKey, [step]);
    await tick(5_000);

    expect(qc.getQueryData(taskMessagesOptions(TASK).queryKey)).toEqual([step]);
    expect(api.calls).toHaveLength(before);
  });

  it("follows a turn that starts while the chat is not open", async () => {
    warmer.setSessions(["a"], null);
    await tick();
    qc.setQueryData(chatKeys.pendingTask("a"), { task_id: NEXT_TASK, status: "running" });
    await tick();
    expect(api.count(`timeline:${NEXT_TASK}`)).toBe(1);
  });

  it("brings a new message into an unopened chat, once for a burst of events", async () => {
    warmer.setSessions(["a", "b"], null);
    await tick();
    api.messages.set("a", [reply("a"), reply("a", null, "new")]);

    for (let i = 0; i < 5; i++) {
      void invalidate("a");
      await tick(100);
    }
    expect(api.count("messages:a")).toBe(1);

    await tick(WARM_REFRESH_DELAY_MS);
    expect(api.count("messages:a")).toBe(2);
    expect(api.count("messages:b")).toBe(1);
    expect(messagesOf("a")?.map((m) => m.id)).toEqual(["m-a", "new"]);
  });

  it("refreshes again when an event arrives during a refresh", async () => {
    warmer.setSessions(["a"], null);
    await tick();
    api.state.hold = true;
    void invalidate("a");
    await tick(WARM_REFRESH_DELAY_MS);
    expect(api.count("messages:a")).toBe(2);

    api.messages.set("a", [reply("a", null, "latest")]);
    void invalidate("a");
    api.state.hold = false;
    api.letGo();
    await tick(WARM_REFRESH_DELAY_MS * 2);
    expect(messagesOf("a")?.map((m) => m.id)).toEqual(["latest"]);
    expect(qc.getQueryState(chatKeys.messagesPage("a"))?.isInvalidated).toBe(false);
  });

  it("refreshes the whole set after a reconnect, still within the limit", async () => {
    const ids = ["a", "b", "c", "d"];
    warmer.setSessions(ids, null);
    await tick();
    api.state.mostOpenPages = 0;
    void qc.invalidateQueries({ queryKey: ["chat"] });
    for (const id of ids) void invalidate(id);
    warmer.refreshStale();
    await tick(WARM_REFRESH_DELAY_MS * 2);

    for (const id of ids) expect(api.count(`messages:${id}`)).toBe(2);
    expect(api.state.mostOpenPages).toBeLessThanOrEqual(WARM_CONCURRENCY);
  });

  it("does nothing while the tab is hidden and catches up when it shows", async () => {
    warmer.setSessions(["a"], null);
    await tick();
    focusManager.setFocused(false);
    void invalidate("a");
    warmer.setSessions(["a", "b"], null);
    await tick(60_000);
    expect(api.pages()).toEqual(["a"]);

    focusManager.setFocused(true);
    await tick();
    expect(api.pages()).toEqual(["a", "a", "b"]);
  });

  it("does not retry a chat that failed until something asks for it again", async () => {
    const failing = vi.fn(async () => { throw new Error("offline"); });
    setApiInstance({
      listChatMessagesPage: failing,
      getPendingChatTask: async () => ({}),
      listChatSessionWakeups: async () => [],
    } as unknown as ApiClient);
    warmer.setSessions(["a"], null);
    await tick(60_000);
    expect(failing).toHaveBeenCalledTimes(1);

    warmer.refreshStale();
    await tick();
    expect(failing).toHaveBeenCalledTimes(2);
  });

  it("warms only what is new when the order changes, and lets the rest go", async () => {
    warmer.setSessions(["a", "b"], null);
    await tick();
    warmer.setSessions(["c", "a"], null);
    await tick();
    expect(api.pages()).toEqual(["a", "b", "c"]);

    // A let-go chat no longer refreshes, and its cache is collected.
    void invalidate("b");
    await tick(WARM_REFRESH_DELAY_MS * 2);
    expect(api.count("messages:b")).toBe(1);
    await tick(GC_TIME);
    expect(messagesOf("b")).toBeUndefined();
    expect(messagesOf("a")).toBeDefined();
    expect(messagesOf("c")).toBeDefined();
  });

  it("leaves nothing behind once destroyed", async () => {
    warmer.setSessions(["a"], null);
    await tick();
    warmer.destroy();
    void invalidate("a");
    await tick(GC_TIME);
    expect(api.count("messages:a")).toBe(1);
    expect(qc.getQueryCache().getAll()).toEqual([]);
  });
});

import { act, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import { chatKeys } from "@multica/core/chat/queries";
import type { ChatSession } from "@multica/core/types";
import {
  CHAT_WARM_LIMIT,
  pickWarmChatSessions,
  useChatSessionPrefetch,
} from "./use-chat-session-prefetch";

const featureState = vi.hoisted(() => ({ appRequests: false }));
vi.mock("@multica/core/config", () => ({
  useFeatureEnabled: () => featureState.appRequests,
}));

vi.mock("@multica/core/api", () => ({
  api: {
    listChatMessagesPage: vi.fn(async (sessionId: string) => ({
      messages: [
        {
          id: `msg-${sessionId}`,
          chat_session_id: sessionId,
          role: "assistant",
          content: `reply for ${sessionId}`,
          task_id: null,
          created_at: "2026-07-08T00:00:00Z",
        },
      ],
      limit: 50,
      has_more: false,
      next_cursor: null,
    })),
    getPendingChatTask: vi.fn(async () => ({})),
    listChatSessionWakeups: vi.fn(async () => []),
    listTaskMessages: vi.fn(async () => []),
    listAppRequests: vi.fn(async () => ({ requests: [] })),
  },
}));

function makeSession(
  overrides: Partial<ChatSession> & Pick<ChatSession, "id">,
): ChatSession {
  return {
    workspace_id: "ws-1",
    agent_id: "agent-1",
    creator_id: "user-1",
    title: `Chat ${overrides.id}`,
    status: "active",
    has_unread: false,
    unread_count: 0,
    last_message: null,
    pinned: false,
    created_at: "2026-07-08T00:00:00Z",
    updated_at: "2026-07-08T00:00:00Z",
    ...overrides,
  };
}

const sessions: ChatSession[] = [
  makeSession({ id: "s1", updated_at: "2026-07-08T05:00:00Z" }),
  makeSession({ id: "s2", updated_at: "2026-07-08T04:00:00Z" }),
  makeSession({ id: "s3", updated_at: "2026-07-08T03:00:00Z" }),
  makeSession({ id: "s4", updated_at: "2026-07-08T02:00:00Z" }),
  makeSession({ id: "s5", updated_at: "2026-07-08T01:00:00Z" }),
];

const ids = (picked: ChatSession[]) => picked.map((s) => s.id);

describe("pickWarmChatSessions", () => {
  it("prioritizes next, then prev, then next+1 around the active session, then the rest", () => {
    expect(ids(pickWarmChatSessions(sessions, "s2"))).toEqual(["s3", "s1", "s4", "s5"]);
    expect(ids(pickWarmChatSessions(sessions, "s5"))).toEqual(["s4", "s1", "s2", "s3"]);
  });

  it("respects pinned-first ordering", () => {
    const mixed = [
      makeSession({ id: "recent", updated_at: "2026-07-08T05:00:00Z" }),
      makeSession({ id: "pinned", pinned: true, updated_at: "2026-07-08T01:00:00Z" }),
      makeSession({ id: "older", updated_at: "2026-07-08T02:00:00Z" }),
    ];
    expect(ids(pickWarmChatSessions(mixed, "recent"))).toEqual(["older", "pinned"]);
    expect(ids(pickWarmChatSessions(mixed, null))).toEqual(["pinned", "recent", "older"]);
  });

  it("stops at the top of the list, except for the open chat's neighbors", () => {
    const many = Array.from({ length: 20 }, (_, i) =>
      makeSession({ id: `c${i}`, updated_at: new Date(Date.UTC(2026, 6, 8) - i * 60_000).toISOString() }),
    );
    const top = many.slice(0, CHAT_WARM_LIMIT).map((s) => s.id);
    expect(ids(pickWarmChatSessions(many, null))).toEqual(top);
    expect(ids(pickWarmChatSessions(many, "c15"))).toEqual(["c16", "c14", "c17", ...top]);
  });

  it("picks archived sessions only next to an open archived chat", () => {
    const archived = [
      makeSession({ id: "a1", status: "archived", updated_at: "2026-07-08T09:00:00Z" }),
      makeSession({ id: "a2", status: "archived", updated_at: "2026-07-08T08:00:00Z" }),
      makeSession({ id: "a3", status: "archived", updated_at: "2026-07-08T07:00:00Z" }),
    ];
    const top = ["s1", "s2", "s3", "s4", "s5"];
    expect(ids(pickWarmChatSessions([...sessions, ...archived], "a2"))).toEqual(["a3", "a1", ...top]);
    expect(ids(pickWarmChatSessions([...sessions, ...archived], null))).toEqual(top);
  });
});

function setup(
  list: ChatSession[],
  activeSessionId: string | null,
  isActive = true,
) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  );
  const hook = renderHook(
    ({ items, activeId, active }) =>
      useChatSessionPrefetch({
        wsId: "ws-1",
        sessions: items,
        activeSessionId: activeId,
        isActive: active,
      }),
    {
      wrapper,
      initialProps: { items: list, activeId: activeSessionId, active: isActive },
    },
  );
  return { qc, hook };
}

describe("useChatSessionPrefetch", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => {
    vi.useRealTimers();
    vi.clearAllMocks();
    featureState.appRequests = false;
  });

  const requested = () => vi.mocked(api.listChatMessagesPage).mock.calls.map(([id]) => id);
  const idle = () => act(() => vi.advanceTimersByTimeAsync(500));

  it("loads the neighbors, then the rest, one after another on idle", async () => {
    const { qc } = setup(sessions, "s2");
    expect(api.listChatMessagesPage).not.toHaveBeenCalled();

    await idle();

    const order = ["s3", "s1", "s4", "s5"];
    expect(requested()).toEqual(order);
    expect(vi.mocked(api.getPendingChatTask).mock.calls.map(([id]) => id)).toEqual(order);
    expect(vi.mocked(api.listChatSessionWakeups).mock.calls.map(([id]) => id)).toEqual(order);
    expect(api.listAppRequests).not.toHaveBeenCalled();
    expect(qc.getQueryData(chatKeys.messagesPage("s3"))).toBeDefined();
  });

  it("loads each chat once: neither an event nor a new order refetches it", async () => {
    const { qc, hook } = setup(sessions.slice(1), "s2");
    await idle();
    expect(requested()).toEqual(["s3", "s4", "s5"]);

    // Every warm chat goes stale, then s5 moves up and s1 joins the list.
    await act(() => qc.invalidateQueries());
    hook.rerender({
      items: [
        sessions[0]!,
        ...sessions.slice(1, 4),
        { ...sessions[4]!, updated_at: "2026-07-08T09:00:00Z" },
      ],
      activeId: "s2",
      active: true,
    });
    await idle();
    expect(requested()).toEqual(["s3", "s4", "s5", "s1"]);
  });

  it("keeps the chats cached while the surface is active and lets go of them after", async () => {
    const { qc, hook } = setup(sessions, "s1");
    const held = () =>
      qc.getQueryCache().find({ queryKey: chatKeys.messagesPage("s5") })?.getObserversCount() ?? 0;
    await idle();
    expect(held()).toBe(1);

    hook.rerender({ items: sessions, activeId: "s1", active: false });
    expect(held()).toBe(0);
  });

  it("warms chat app requests when the Composio feature flag is enabled", async () => {
    featureState.appRequests = true;
    setup(sessions.slice(0, 2), "s1");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(500);
    });

    expect(api.listAppRequests).toHaveBeenCalledWith({ chatSessionId: "s2" });
  });

  it("does not prefetch while the surface is inactive", async () => {
    setup(sessions, "s2", false);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1000);
    });

    expect(api.listChatMessagesPage).not.toHaveBeenCalled();
  });

  it("does not restart when realtime replaces identical session lists", async () => {
    const { hook } = setup(sessions.slice(0, 2), "s1");
    hook.rerender({
      items: sessions.slice(0, 2).map((s) => ({ ...s })),
      activeId: "s1",
      active: true,
    });

    await act(async () => {
      await vi.advanceTimersByTimeAsync(500);
    });

    expect(api.listChatMessagesPage).toHaveBeenCalledTimes(1);
    expect(api.listChatMessagesPage).toHaveBeenCalledWith("s2", {
      before: null,
      limit: 50,
    });
  });

  it("warms a pointed-at session on demand and skips already-warm caches", async () => {
    const { hook } = setup(sessions, "s1");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(500);
    });
    // s2 was warmed on idle, so hovering it is a cache hit. s6 is not in the list.
    await act(async () => {
      await hook.result.current("s6");
    });
    await act(async () => {
      await hook.result.current("s2");
    });

    expect(vi.mocked(api.listChatMessagesPage).mock.calls.map(([id]) => id)).toEqual([
      "s2",
      "s3",
      "s4",
      "s5",
      "s6",
    ]);
  });
});

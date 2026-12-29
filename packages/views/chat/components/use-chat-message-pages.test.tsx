import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import type { ChatMessage, ChatMessagesPage } from "@multica/core/types";
import { useChatMessagePages } from "./use-chat-message-pages";

function message(id: string): ChatMessage {
  return {
    id,
    chat_session_id: "s1",
    role: "user",
    content: id,
    task_id: null,
    created_at: "2026-08-12T00:00:00Z",
  };
}

function page(...ids: string[]): ChatMessagesPage {
  return { messages: ids.map(message), limit: 50, has_more: false, next_cursor: null };
}

type Deferred = { resolve: (page: ChatMessagesPage) => void };

let pending: Map<string, Deferred>;
let listChatMessagesPage: ReturnType<typeof vi.fn>;
let qc: QueryClient;

// Every response waits until the test releases it, keyed by session and filter.
function release(key: string, result: ChatMessagesPage) {
  const deferred = pending.get(key);
  if (!deferred) throw new Error(`no request for ${key}`);
  pending.delete(key);
  deferred.resolve(result);
}

beforeEach(() => {
  pending = new Map();
  listChatMessagesPage = vi.fn(
    (sessionId: string, params: { topicId?: string }) =>
      new Promise<ChatMessagesPage>((resolve) => {
        pending.set(`${sessionId}:${params.topicId ?? "all"}`, { resolve });
      }),
  );
  setApiInstance({ listChatMessagesPage } as unknown as ApiClient);
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
});

afterEach(() => qc.clear());

function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
}

type Snapshot = { ids: string[]; stale: boolean; shownFilter: string | null; isLoading: boolean };

function renderPages(initial: { sessionId: string; filter: string | null }) {
  const renders: Snapshot[] = [];
  const hook = renderHook(
    ({ sessionId, filter }) => {
      const result = useChatMessagePages(sessionId, filter, true);
      renders.push({
        ids: result.pages.flatMap((p) => p.messages.map((m) => m.id)),
        stale: result.stale,
        shownFilter: result.shownFilter,
        isLoading: result.isLoading,
      });
      return result;
    },
    { wrapper, initialProps: initial },
  );
  return { ...hook, renders };
}

describe("useChatMessagePages", () => {
  it("keeps the previous filter's messages until the next filter's first page arrives", async () => {
    const { result, rerender, renders } = renderPages({ sessionId: "s1", filter: null });
    await act(async () => release("s1:all", page("a1", "a2")));
    await waitFor(() => expect(result.current.pages).toHaveLength(1));

    const from = renders.length;
    rerender({ sessionId: "s1", filter: "t1" });
    await waitFor(() => expect(pending.has("s1:t1")).toBe(true));
    // Loading the topic: the whole chat's rows stay, marked as a placeholder.
    expect(result.current.stale).toBe(true);
    expect(result.current.shownFilter).toBeNull();
    expect(result.current.isLoading).toBe(false);

    await act(async () => release("s1:t1", page("t1-1")));
    await waitFor(() => expect(result.current.stale).toBe(false));
    expect(result.current.shownFilter).toBe("t1");
    expect(renders.at(-1)!.ids).toEqual(["t1-1"]);

    // No render during the switch had an empty list or a loading state.
    for (const snapshot of renders.slice(from)) {
      expect(snapshot.ids.length).toBeGreaterThan(0);
      expect(snapshot.isLoading).toBe(false);
      if (snapshot.stale) expect(snapshot.ids).toEqual(["a1", "a2"]);
    }
  });

  it("waits with older pages while the rows are a placeholder", async () => {
    const { result, rerender } = renderPages({ sessionId: "s1", filter: null });
    await act(async () => release("s1:all", page("a1")));
    await waitFor(() => expect(result.current.pages).toHaveLength(1));
    rerender({ sessionId: "s1", filter: "general" });
    await waitFor(() => expect(result.current.stale).toBe(true));
    const calls = listChatMessagesPage.mock.calls.length;
    await act(async () => void (await result.current.fetchOlder()));
    expect(listChatMessagesPage).toHaveBeenCalledTimes(calls);
  });

  it("never shows another chat's messages as a placeholder", async () => {
    const { result, rerender } = renderPages({ sessionId: "s1", filter: null });
    await act(async () => release("s1:all", page("a1")));
    await waitFor(() => expect(result.current.pages).toHaveLength(1));

    rerender({ sessionId: "s2", filter: null });
    expect(result.current.stale).toBe(false);
    expect(result.current.pages).toEqual([]);
    expect(result.current.isLoading).toBe(true);
  });
});

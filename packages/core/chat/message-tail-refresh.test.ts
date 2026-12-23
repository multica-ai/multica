// @vitest-environment node
import { InfiniteQueryObserver, QueryClient, type InfiniteData } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";

import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import type { ChatMessage, ChatMessagesPage } from "../types/chat";
import { upsertChatMessageToCaches } from "./message-cache";
import {
  CHAT_TAIL_REFRESH_LIMIT,
  mergeChatMessagesTail,
  refreshChatMessagePages,
} from "./message-tail-refresh";
import { chatKeys, chatMessagesPageOptions } from "./queries";

const sessionId = "s-1";
const pageKey = chatKeys.messagesPage(sessionId);

/** Row `n` of the conversation, one second after row `n - 1`. */
function row(n: number, overrides: Partial<ChatMessage> = {}): ChatMessage {
  return {
    id: `m-${n}`,
    chat_session_id: sessionId,
    role: n % 2 === 0 ? "assistant" : "user",
    content: `message ${n}`,
    task_id: null,
    created_at: new Date(Date.UTC(2026, 0, 1, 0, 0, n)).toISOString(),
    ...overrides,
  };
}

const rows = (from: number, to: number) =>
  Array.from({ length: to - from + 1 }, (_, i) => row(from + i));

function page(messages: ChatMessage[], hasMore = false): ChatMessagesPage {
  const oldest = messages[0];
  return {
    messages,
    limit: 50,
    has_more: hasMore,
    next_cursor: hasMore && oldest ? { created_at: oldest.created_at, id: oldest.id } : null,
  };
}

function pagesOf(...pages: ChatMessagesPage[]): InfiniteData<ChatMessagesPage> {
  return {
    pages,
    pageParams: pages.map((_, i) => (i === 0 ? null : pages[i - 1]!.next_cursor)),
  };
}

const ids = (data: InfiniteData<ChatMessagesPage> | null | undefined) =>
  data?.pages.map((p) => p.messages.map((m) => m.id));

describe("mergeChatMessagesTail", () => {
  it("appends new rows and replaces the cached rows the tail covers", () => {
    const cached = pagesOf(page(rows(1, 6), true));
    const reply = row(6, { content: "edited on the server" });
    const merged = mergeChatMessagesTail(cached, page([row(5), reply, row(7)], true));

    expect(ids(merged)).toEqual([["m-1", "m-2", "m-3", "m-4", "m-5", "m-6", "m-7"]]);
    expect(merged?.pages[0]?.messages[5]).toBe(reply);
    // The cursor to older rows is the cached one: those rows did not change.
    expect(merged?.pages[0]?.next_cursor).toEqual(cached.pages[0]?.next_cursor);
  });

  it("drops a cached row the server no longer returns", () => {
    const cached = pagesOf(page(rows(1, 6), true));
    const merged = mergeChatMessagesTail(cached, page([row(4), row(6)], true));

    expect(ids(merged)).toEqual([["m-1", "m-2", "m-3", "m-4", "m-6"]]);
  });

  it("moves a row the server placed later out of its old position", () => {
    // A queued follow-up is given a later position when its turn starts.
    const cached = pagesOf(page(rows(1, 6), true));
    const moved = row(3, { created_at: row(7).created_at });
    const merged = mergeChatMessagesTail(cached, page([row(5), row(6), moved], true));

    expect(ids(merged)).toEqual([["m-1", "m-2", "m-4", "m-5", "m-6", "m-3"]]);
  });

  it("leaves older pages as they are", () => {
    const older = page(rows(1, 3), false);
    const cached = pagesOf(page(rows(4, 8), true), older);
    const merged = mergeChatMessagesTail(cached, page([row(7), row(8), row(9)], true));

    expect(ids(merged)).toEqual([["m-4", "m-5", "m-6", "m-7", "m-8", "m-9"], ["m-1", "m-2", "m-3"]]);
    expect(merged?.pages[1]?.messages).toEqual(older.messages);
    expect(merged?.pageParams).toEqual(cached.pageParams);
  });

  it("reaches into an older page when the newest one holds fewer rows than the tail", () => {
    const cached = pagesOf(page([row(5)], true), page(rows(1, 4), false));
    const merged = mergeChatMessagesTail(cached, page([row(3), row(4), row(5), row(6)], true));

    expect(ids(merged)).toEqual([["m-3", "m-4", "m-5", "m-6"], ["m-1", "m-2"]]);
  });

  it("takes a tail with nothing older as the whole conversation", () => {
    const cached = pagesOf(page(rows(4, 6), true), page(rows(1, 3), false));
    const merged = mergeChatMessagesTail(cached, page([row(5), row(6)], false));

    expect(ids(merged)).toEqual([["m-5", "m-6"]]);
    expect(merged?.pages[0]).toMatchObject({ has_more: false, next_cursor: null });
    expect(merged?.pageParams).toEqual([null]);
  });

  it("does not merge a tail that does not connect to the cached rows", () => {
    const cached = pagesOf(page(rows(1, 6), true));

    expect(mergeChatMessagesTail(cached, page(rows(20, 29), true))).toBeNull();
  });

  it("does not merge when the tail's oldest row moved since it was cached", () => {
    const cached = pagesOf(page(rows(1, 6), true));
    const moved = row(3, { created_at: row(7).created_at });

    expect(mergeChatMessagesTail(cached, page([moved, row(8), row(9)], true))).toBeNull();
  });
});

describe("refreshChatMessagePages", () => {
  /** A conversation of `total` rows served newest window first, as the endpoint does. */
  function serve(total: () => ChatMessage[]) {
    return vi.fn(async (
      _sessionId: string,
      params: { before?: { created_at: string; id: string } | null; limit?: number } = {},
    ): Promise<ChatMessagesPage> => {
      const limit = params.limit ?? 50;
      const all = total();
      const end = params.before ? all.findIndex((m) => m.id === params.before!.id) : all.length;
      const start = Math.max(0, end - limit);
      const messages = all.slice(start, end);
      return {
        messages,
        limit,
        has_more: start > 0,
        next_cursor: start > 0 ? { created_at: messages[0]!.created_at, id: messages[0]!.id } : null,
      };
    });
  }

  async function open(server: { rows: ChatMessage[] }, pageSize = 50) {
    const list = serve(() => server.rows);
    setApiInstance({ listChatMessagesPage: list } as unknown as ApiClient);
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const observer = new InfiniteQueryObserver(qc, chatMessagesPageOptions(sessionId, pageSize));
    const close = observer.subscribe(() => {});
    await vi.waitFor(() => expect(qc.getQueryData(pageKey)).toBeDefined());
    list.mockClear();
    const cached = () => ids(qc.getQueryData<InfiniteData<ChatMessagesPage>>(pageKey));
    const limits = () => list.mock.calls.map(([, params]) => params?.limit);
    return { qc, list, observer, close, cached, limits };
  }

  it("requests only the newest rows of an open conversation", async () => {
    const server = { rows: rows(1, 120) };
    const { qc, observer, list, limits, close } = await open(server);
    await observer.fetchNextPage();
    list.mockClear();

    server.rows = [...server.rows, row(121)];
    await refreshChatMessagePages(qc, sessionId);

    // One short request, however many pages are loaded.
    expect(limits()).toEqual([CHAT_TAIL_REFRESH_LIMIT]);
    const data = qc.getQueryData<InfiniteData<ChatMessagesPage>>(pageKey);
    expect(data?.pages).toHaveLength(2);
    expect(data?.pages[0]?.messages.map((m) => m.id)).toEqual(rows(71, 121).map((m) => m.id));
    expect(data?.pages[1]?.messages.map((m) => m.id)).toEqual(rows(21, 70).map((m) => m.id));
    expect(qc.getQueryState(pageKey)?.isInvalidated).toBe(false);
    close();
  });

  it("only marks a conversation that is not open as stale", async () => {
    const server = { rows: rows(1, 60) };
    const { qc, list, close } = await open(server);
    close();

    await refreshChatMessagePages(qc, sessionId);

    expect(list).not.toHaveBeenCalled();
    expect(qc.getQueryState(pageKey)?.isInvalidated).toBe(true);
  });

  it("refetches in full when more rows arrived than the tail holds", async () => {
    const server = { rows: rows(1, 60) };
    const { qc, cached, limits, close } = await open(server);

    server.rows = rows(1, 60 + CHAT_TAIL_REFRESH_LIMIT);
    await refreshChatMessagePages(qc, sessionId);

    expect(limits()).toEqual([CHAT_TAIL_REFRESH_LIMIT, 50]);
    expect(cached()).toEqual([rows(21, 70).map((m) => m.id)]);
    close();
  });

  it("refetches in full when the tail request fails", async () => {
    const server = { rows: rows(1, 60) };
    const { qc, list, cached, limits, close } = await open(server);

    server.rows = rows(1, 61);
    list.mockRejectedValueOnce(new Error("offline"));
    await refreshChatMessagePages(qc, sessionId);

    expect(limits()).toEqual([CHAT_TAIL_REFRESH_LIMIT, 50]);
    expect(cached()).toEqual([rows(12, 61).map((m) => m.id)]);
    close();
  });

  it("asks again instead of merging a response that an event overtook", async () => {
    const server = { rows: rows(1, 60) };
    const { qc, list, cached, close } = await open(server);

    // The first response is read before the reply below is saved.
    let release!: () => void;
    const stale = { ...(await list(sessionId, { limit: CHAT_TAIL_REFRESH_LIMIT })) };
    list.mockClear();
    list.mockImplementationOnce(
      () => new Promise((resolve) => { release = () => resolve(stale); }),
    );

    server.rows = [...server.rows, row(61)];
    const first = refreshChatMessagePages(qc, sessionId);
    // chat:done lands meanwhile: it writes the reply and asks for a refresh.
    server.rows = [...server.rows, row(62)];
    upsertChatMessageToCaches(qc, sessionId, row(62));
    await refreshChatMessagePages(qc, sessionId);
    expect(list).toHaveBeenCalledTimes(1);

    release();
    await first;

    expect(list).toHaveBeenCalledTimes(2);
    expect(cached()).toEqual([rows(11, 62).map((m) => m.id)]);
    close();
  });

  it("asks again when the cache was written while the request was in flight", async () => {
    const server = { rows: rows(1, 60) };
    const { qc, list, cached, close } = await open(server);

    let release!: () => void;
    const stale = { ...(await list(sessionId, { limit: CHAT_TAIL_REFRESH_LIMIT })) };
    list.mockClear();
    list.mockImplementationOnce(
      () => new Promise((resolve) => { release = () => resolve(stale); }),
    );

    const first = refreshChatMessagePages(qc, sessionId);
    // A send's own response writes its row without asking for a refresh.
    server.rows = [...server.rows, row(61)];
    upsertChatMessageToCaches(qc, sessionId, row(61));
    release();
    await first;

    expect(list).toHaveBeenCalledTimes(2);
    expect(cached()).toEqual([rows(11, 61).map((m) => m.id)]);
    close();
  });

  it("leaves a full refetch that started meanwhile to answer", async () => {
    const server = { rows: rows(1, 60) };
    const { qc, list, cached, limits, close } = await open(server);

    let releaseTail!: () => void;
    let releaseFull!: () => void;
    const stale = { ...(await list(sessionId, { limit: CHAT_TAIL_REFRESH_LIMIT })) };
    const serveNow = list.getMockImplementation()!;
    list.mockClear();
    list.mockImplementationOnce(
      () => new Promise((resolve) => { releaseTail = () => resolve(stale); }),
    );
    list.mockImplementationOnce(
      (...args) => new Promise((resolve) => { releaseFull = () => resolve(serveNow(...args)); }),
    );

    const tail = refreshChatMessagePages(qc, sessionId);
    server.rows = [...server.rows, row(61)];
    const full = qc.invalidateQueries({ queryKey: pageKey });
    await vi.waitFor(() => expect(list).toHaveBeenCalledTimes(2));

    releaseTail();
    await tail;
    // The older tail response is dropped, and nothing is requested for it.
    expect(cached()).toEqual([rows(11, 60).map((m) => m.id)]);
    expect(limits()).toEqual([CHAT_TAIL_REFRESH_LIMIT, 50]);

    releaseFull();
    await full;
    expect(limits()).toEqual([CHAT_TAIL_REFRESH_LIMIT, 50]);
    expect(cached()).toEqual([rows(12, 61).map((m) => m.id)]);
    close();
  });
});

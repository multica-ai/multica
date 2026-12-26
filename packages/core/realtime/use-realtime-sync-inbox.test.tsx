/** @vitest-environment jsdom */
import { focusManager, QueryClientProvider, useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import type { WSClient } from "../api/ws-client";
import { EMPTY_INBOX_FILTERS } from "../inbox/filters";
import { useArchiveInbox, useMarkInboxRead, useSnoozeInbox, useUnsnoozeInbox } from "../inbox/mutations";
import {
  archivedInboxPagesOptions,
  deduplicateInboxItems,
  inboxKeys,
  inboxListOptions,
  isInboxRowKnownRead,
  isIssueInboxKnownRead,
  snoozedInboxOptions,
  useInboxUnreadCount,
} from "../inbox/queries";
import { INBOX_REFRESH_DEBOUNCE_MS } from "../inbox/ws-updaters";
import { createQueryClient } from "../query-client";
import type { InboxItem, SnoozedInboxIssue } from "../types";
import { COALESCED_REFRESH_WINDOW_MS } from "./coalesced-refresh";
import { useRealtimeSync, type RealtimeSyncStores } from "./use-realtime-sync";

vi.mock("../hooks", () => ({ useWorkspaceId: () => "ws-1" }));

vi.mock("../platform/workspace-storage", () => ({
  getCurrentWsId: () => "ws-1",
  getCurrentSlug: () => "test-ws",
  createWorkspaceAwareStorage: (adapter: unknown) => adapter,
  registerForWorkspaceRehydration: () => {},
}));
vi.mock("../paths", () => ({
  useHasOnboarded: () => true,
  resolvePostAuthDestination: () => "/",
}));

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

it("refreshes an inactive Inbox after inbox:new then issue:updated (MUL-7286)", async () => {
  const qc = createQueryClient();
  const oldItem: InboxItem = {
    id: "n1",
    workspace_id: "ws-1",
    recipient_type: "member",
    recipient_id: "u1",
    actor_type: "agent",
    actor_id: "agent-1",
    type: "new_comment",
    severity: "info",
    issue_id: "issue-1",
    title: "Issue 1",
    body: null,
    issue_status: "todo",
    read: true,
    archived: false,
    created_at: "2026-09-11T00:00:00Z",
    details: null,
  };
  let rows = [oldItem];
  const listInbox = vi.fn(async () => rows);
  setApiInstance({
    listInbox,
    getInboxUnreadSummary: async () => [
      {
        workspace_id: "ws-1",
        count: deduplicateInboxItems(rows).filter((item) => !item.read).length,
      },
    ],
  } as unknown as ApiClient);

  const handlers: Record<string, (payload: unknown) => void> = {};
  const ws = {
    on: (event: string, handler: (payload: unknown) => void) => {
      handlers[event] = handler;
      return () => {
        delete handlers[event];
      };
    },
    onAny: () => () => {},
    onReconnect: () => () => {},
  } as unknown as WSClient;
  const stores = {
    authStore: { getState: () => ({ user: { id: "u1" } }) },
  } as unknown as RealtimeSyncStores;
  function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  }
  vi.spyOn(document, "hasFocus").mockReturnValue(true);

  const shell = renderHook(
    () => {
      useRealtimeSync(ws, stores);
      return useInboxUnreadCount("ws-1");
    },
    { wrapper: Wrapper },
  );
  const mountInbox = () =>
    renderHook(() => useQuery(inboxListOptions("ws-1")), { wrapper: Wrapper });
  let page = mountInbox();
  try {
    await waitFor(() => expect(page.result.current.data).toEqual([oldItem]));
    // Switching tabs unmounts the page; its cache stays (tab titles hold
    // disabled observers on it), so the return reuses it.
    page.unmount();
    const newItem = {
      ...oldItem,
      id: "n2",
      read: false,
      created_at: "2026-09-11T00:01:00Z",
    };
    rows = [newItem, oldItem];
    await act(async () => {
      handlers["inbox:new"]!({ item: newItem });
    });
    await waitFor(() => expect(shell.result.current).toBe(1));
    expect(qc.getQueryState(inboxKeys.list("ws-1"))?.isInvalidated).toBe(true);
    expect(listInbox).toHaveBeenCalledTimes(1);

    // Any later issue update patches status, without re-reading notifications.
    rows = rows.map((item) => ({ ...item, issue_status: "in_progress" }));
    act(() => {
      handlers["issue:updated"]!({
        issue: { id: "issue-1", status: "in_progress", revision: 2 },
      });
    });
    page = mountInbox();
    await waitFor(() => expect(listInbox).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(page.result.current.data).toEqual(rows));
    expect(
      deduplicateInboxItems(page.result.current.data!).filter((item) => !item.read),
    ).toHaveLength(1);
    expect(shell.result.current).toBe(1);
  } finally {
    page.unmount();
    shell.unmount();
    qc.clear();
  }
});

it("re-reads the snoozed list only for the inbox events that can change it (MUL-11559)", async () => {
  const qc = createQueryClient();
  const snoozed: SnoozedInboxIssue[] = [{
    issue_id: "issue-snoozed",
    item_id: "n-snoozed",
    snoozed_until: "2099-01-01T00:00:00Z",
    snoozed_at: "2026-09-11T00:00:00Z",
    updates: 0,
  }];
  const listSnoozedInbox = vi.fn(async () => snoozed);
  const listInbox = vi.fn(async () => [] as InboxItem[]);
  setApiInstance({
    listInbox,
    listSnoozedInbox,
    getInboxUnreadSummary: async () => [],
  } as unknown as ApiClient);

  const handlers: Record<string, (payload: unknown) => void> = {};
  let onAny: (msg: { type: string; payload: unknown }) => void = () => {};
  let reconnect: () => void = () => {};
  const ws = {
    on: (event: string, handler: (payload: unknown) => void) => {
      handlers[event] = handler;
      return () => {
        delete handlers[event];
      };
    },
    onAny: (handler: typeof onAny) => {
      onAny = handler;
      return () => {};
    },
    onReconnect: (handler: () => void) => {
      reconnect = handler;
      return () => {};
    },
  } as unknown as WSClient;
  const stores = {
    authStore: { getState: () => ({ user: { id: "u1" } }) },
  } as unknown as RealtimeSyncStores;
  function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  }
  vi.spyOn(document, "hasFocus").mockReturnValue(true);

  const shell = renderHook(
    () => {
      useRealtimeSync(ws, stores);
      return [useQuery(snoozedInboxOptions("ws-1")), useQuery(inboxListOptions("ws-1"))] as const;
    },
    { wrapper: Wrapper },
  );
  // Past the 100ms debounce on the generic inbox refresh.
  const settle = () => act(() => new Promise((resolve) => setTimeout(resolve, 150)));
  const newItem = (issueId: string): InboxItem => ({
    id: `n-${issueId}`,
    workspace_id: "ws-1",
    recipient_type: "member",
    recipient_id: "u1",
    actor_type: "agent",
    actor_id: "agent-1",
    type: "new_comment",
    severity: "info",
    issue_id: issueId,
    title: "Issue",
    body: null,
    issue_status: "todo",
    read: false,
    archived: false,
    created_at: "2026-09-11T00:01:00Z",
    details: null,
  });
  try {
    await waitFor(() => expect(shell.result.current[0].data).toEqual(snoozed));
    await waitFor(() => expect(listInbox).toHaveBeenCalledTimes(1));
    expect(listSnoozedInbox).toHaveBeenCalledTimes(1);

    // Reads, and an archive of an issue that is not snoozed: the lists only.
    act(() => {
      onAny({ type: "inbox:read", payload: { item_id: "n1", recipient_id: "u1" } });
      onAny({ type: "inbox:batch-read", payload: { recipient_id: "u1", count: 3 } });
      onAny({ type: "inbox:archived", payload: { item_id: "n2", issue_id: "issue-other", recipient_id: "u1" } });
    });
    await settle();
    await waitFor(() => expect(listInbox).toHaveBeenCalledTimes(2));
    expect(listSnoozedInbox).toHaveBeenCalledTimes(1);

    // A new notification on an issue that is not snoozed: the lists only.
    await act(async () => {
      handlers["inbox:new"]!({ item: newItem("issue-other") });
    });
    await waitFor(() => expect(listInbox).toHaveBeenCalledTimes(3), {
      timeout: COALESCED_REFRESH_WINDOW_MS * 3,
    });
    expect(listSnoozedInbox).toHaveBeenCalledTimes(1);

    // One on a snoozed issue woke it: the snoozed list too.
    await act(async () => {
      handlers["inbox:new"]!({ item: newItem("issue-snoozed") });
    });
    await waitFor(() => expect(listSnoozedInbox).toHaveBeenCalledTimes(2));

    // A snooze from another tab or device.
    act(() => {
      onAny({ type: "inbox:snoozed", payload: { item_id: "n3", issue_id: "issue-3", recipient_id: "u1" } });
    });
    await settle();
    await waitFor(() => expect(listSnoozedInbox).toHaveBeenCalledTimes(3));

    // A reconnect may have missed any of them.
    await act(async () => {
      reconnect();
    });
    await waitFor(() => expect(listSnoozedInbox).toHaveBeenCalledTimes(4));
  } finally {
    shell.unmount();
    qc.clear();
  }
});

describe("inbox:new list refresh (MUL-12286)", () => {
  const LATENCY_MS = 40;
  let qc: ReturnType<typeof createQueryClient>;
  let latency: number;
  let rows: InboxItem[];
  let archived: InboxItem[];
  let emit: Record<string, (payload: unknown) => void>;
  /** Main-list requests per workspace. */
  let started: Record<string, number>;
  let completed: Record<string, number>;
  let inFlight: number;
  let maxInFlight: number;
  let activeWs: string;
  const listSnoozedInbox = vi.fn(async () => [] as SnoozedInboxIssue[]);

  const row = (id: string, overrides: Partial<InboxItem> = {}): InboxItem => ({
    id,
    workspace_id: "ws-1",
    recipient_type: "member",
    recipient_id: "u1",
    actor_type: "agent",
    actor_id: "agent-1",
    type: "new_comment",
    severity: "info",
    issue_id: `issue-${id}`,
    title: id,
    body: null,
    issue_status: "todo",
    read: false,
    archived: false,
    created_at: new Date(Date.UTC(2026, 8, 11) + rowClock++).toISOString(),
    details: null,
    ...overrides,
  });
  let rowClock = 0;

  /** Answers with the state at the time the request arrived. */
  function respond<T>(value: T, signal?: AbortSignal): Promise<T> {
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => resolve(value), latency);
      signal?.addEventListener("abort", () => {
        clearTimeout(timer);
        reject(signal.reason);
      });
    });
  }

  function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  }
  const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
  const show = (visible: boolean) => act(async () => { focusManager.setFocused(visible); });
  /** The server commits the row, then publishes it. */
  const notify = (item: InboxItem) => {
    rows = [item, ...rows];
    act(() => { emit["inbox:new"]!({ item }); });
    return item;
  };
  const cachedIds = (wsId = "ws-1") =>
    qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId))?.map((item) => item.id);

  function mountShell() {
    const ws = {
      on: (event: string, handler: (payload: unknown) => void) => {
        emit[event] = handler;
        return () => { delete emit[event]; };
      },
      onAny: () => () => {},
      onReconnect: () => () => {},
    } as unknown as WSClient;
    const stores = {
      authStore: { getState: () => ({ user: { id: "u1" } }) },
    } as unknown as RealtimeSyncStores;
    return renderHook(
      () => {
        useRealtimeSync(ws, stores);
        useQuery(snoozedInboxOptions("ws-1"));
        return { unread: useInboxUnreadCount("ws-1"), markRead: useMarkInboxRead() };
      },
      { wrapper: Wrapper },
    );
  }
  /** An observer of the main list, like the 1.0 sidebar. */
  const mountList = (wsId = "ws-1") => {
    activeWs = wsId;
    return renderHook(() => useQuery(inboxListOptions(wsId)).data, { wrapper: Wrapper });
  };
  const resetCounts = () => {
    started = {};
    completed = {};
    maxInFlight = 0;
    listSnoozedInbox.mockClear();
  };

  beforeEach(() => {
    vi.useFakeTimers();
    focusManager.setFocused(true);
    vi.spyOn(document, "hasFocus").mockReturnValue(true);
    qc = createQueryClient();
    latency = LATENCY_MS;
    rowClock = 0;
    rows = [row("seed", { read: true })];
    archived = [];
    emit = {};
    inFlight = 0;
    resetCounts();
    setApiInstance({
      listInbox: async (signal?: AbortSignal) => {
        const wsId = activeWs;
        started[wsId] = (started[wsId] ?? 0) + 1;
        maxInFlight = Math.max(maxInFlight, ++inFlight);
        try {
          const response = await respond(rows.filter((item) => item.workspace_id === wsId), signal);
          completed[wsId] = (completed[wsId] ?? 0) + 1;
          return response;
        } finally {
          inFlight -= 1;
        }
      },
      listArchivedInboxPage: async () => respond({ items: archived, hasMore: false, nextCursor: null }),
      listSnoozedInbox,
      getInboxUnreadSummary: async () => {
        const count = deduplicateInboxItems(rows.filter((item) => item.workspace_id === "ws-1"))
          .filter((item) => !item.read).length;
        return count > 0 ? [{ workspace_id: "ws-1", count }] : [];
      },
      markInboxRead: async (id: string) => {
        rows = rows.map((item) => (item.id === id ? { ...item, read: true } : item));
        return respond(rows.find((item) => item.id === id)!);
      },
    } as unknown as ApiClient);
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    focusManager.setFocused(undefined);
    vi.useRealTimers();
  });

  it.each([
    { name: "every 100 ms while shown", gap: 100, visible: true, during: 1, total: 2 },
    { name: "every 100 ms while hidden", gap: 100, visible: false, during: 0, total: 1 },
    { name: "every 1.5 s while shown", gap: 1_500, visible: true, during: 20, total: 20 },
  ])("replays 20 notifications $name", async ({ gap, visible, during, total }) => {
    const shell = mountShell();
    const list = mountList();
    await advance(LATENCY_MS * 2);
    expect(started).toEqual({ "ws-1": 1 });
    await show(visible);
    resetCounts();

    for (let i = 1; i <= 20; i++) {
      notify(row(`n${i}`));
      await advance(gap);
      // Spaced out, each one is on screen before the next arrives.
      if (gap > COALESCED_REFRESH_WINDOW_MS + LATENCY_MS) expect(cachedIds()).toContain(`n${i}`);
    }
    expect(started["ws-1"] ?? 0).toBe(during);

    await show(true);
    await advance(COALESCED_REFRESH_WINDOW_MS * 3);
    expect({ started, completed }).toEqual({ started: { "ws-1": total }, completed: { "ws-1": total } });
    expect(list.result.current?.[0]?.id).toBe("n20");
    expect(deduplicateInboxItems(list.result.current!).filter((item) => !item.read)).toHaveLength(20);
    expect(shell.result.current.unread).toBe(20);
    expect(listSnoozedInbox).not.toHaveBeenCalled();
  });

  it("does not trust the cached read state until the refresh lands", async () => {
    mountShell();
    mountList();
    await advance(LATENCY_MS * 2);
    const knownRead = () => {
      const row = isInboxRowKnownRead(qc, "ws-1", "seed");
      expect(isIssueInboxKnownRead(qc, "ws-1", "issue-seed")).toBe(row);
      return row;
    };
    expect(knownRead()).toBe(true);

    // A request already out when the notification arrives lands without it.
    act(() => void qc.invalidateQueries({ queryKey: inboxKeys.list("ws-1") }));
    await advance(LATENCY_MS / 2);
    const added = notify(row("new", { issue_id: "issue-seed" }));
    expect(knownRead()).toBe(false);
    await advance(LATENCY_MS);
    expect(cachedIds()).toEqual(["seed"]);
    expect(qc.getQueryState(inboxKeys.list("ws-1"))?.isInvalidated).toBe(false);
    expect(knownRead()).toBe(false);

    await advance(COALESCED_REFRESH_WINDOW_MS + LATENCY_MS);
    expect(cachedIds()).toEqual(["new", "seed"]);
    expect(knownRead()).toBe(false);
    rows = rows.map((item) => (item.id === added.id ? { ...item, read: true } : item));
    act(() => void qc.invalidateQueries({ queryKey: inboxKeys.list("ws-1") }));
    await advance(LATENCY_MS * 2);
    expect(knownRead()).toBe(true);
  });

  it("re-reads after a first load that the notification overtook", async () => {
    mountShell();
    const list = mountList();
    await advance(LATENCY_MS / 2);
    notify(row("new"));
    await advance(LATENCY_MS);
    // The first response still shows at once instead of being restarted.
    expect(list.result.current?.map((item) => item.id)).toEqual(["seed"]);
    await advance(COALESCED_REFRESH_WINDOW_MS + LATENCY_MS);
    expect(list.result.current?.map((item) => item.id)).toEqual(["new", "seed"]);
    expect(started).toEqual({ "ws-1": 2 });
  });

  it("does not restart a slow request for every notification", async () => {
    mountShell();
    const list = mountList();
    await advance(LATENCY_MS * 2);
    resetCounts();
    latency = 2_500;

    for (let i = 1; i <= 60; i++) {
      notify(row(`n${i}`));
      await advance(100);
    }
    // Sent at 1 s, landed at 3.5 s, and the next round at 4.5 s is still out.
    expect({ started, completed }).toEqual({ started: { "ws-1": 2 }, completed: { "ws-1": 1 } });
    await advance(10_000);
    expect({ started, completed, maxInFlight }).toEqual({
      started: { "ws-1": 3 },
      completed: { "ws-1": 3 },
      maxInFlight: 1,
    });
    expect(list.result.current?.[0]?.id).toBe("n60");
  });

  it("refreshes only the notification's workspace, once its list is opened again", async () => {
    mountShell();
    const other = mountList("ws-2");
    await advance(LATENCY_MS * 2);
    other.unmount();
    mountList("ws-1");
    await advance(LATENCY_MS * 2);
    resetCounts();

    notify(row("other", { workspace_id: "ws-2" }));
    await advance(COALESCED_REFRESH_WINDOW_MS * 2);
    expect(started).toEqual({});
    expect(qc.getQueryState(inboxKeys.list("ws-1"))?.isInvalidated).toBe(false);

    const reopened = mountList("ws-2");
    await advance(LATENCY_MS * 2);
    expect(reopened.result.current?.map((item) => item.id)).toEqual(["other"]);
    expect(started).toEqual({ "ws-2": 1 });
    expect(cachedIds("ws-1")).toEqual(["seed"]);
  });

  it("loads a list opened during the wait at once, and only once", async () => {
    mountShell();
    const list = mountList();
    await advance(LATENCY_MS * 2);
    list.unmount();
    resetCounts();

    notify(row("new"));
    await advance(100);
    const reopened = mountList();
    await advance(LATENCY_MS * 2);
    expect(reopened.result.current?.map((item) => item.id)).toEqual(["new", "seed"]);
    await advance(COALESCED_REFRESH_WINDOW_MS * 2);
    expect(started).toEqual({ "ws-1": 1 });
  });

  it("moves an archived issue back to the main list", async () => {
    archived = [row("old", { archived: true, read: true })];
    mountShell();
    const list = mountList();
    const archive = renderHook(
      () => useInfiniteQuery(archivedInboxPagesOptions("ws-1", EMPTY_INBOX_FILTERS)).data?.pages.flatMap((page) => page.items),
      { wrapper: Wrapper },
    );
    await advance(LATENCY_MS * 2);
    expect(archive.result.current).toHaveLength(1);

    archived = [];
    notify(row("revived", { issue_id: "issue-old" }));
    await advance(COALESCED_REFRESH_WINDOW_MS + LATENCY_MS * 2);
    expect(archive.result.current).toEqual([]);
    expect(list.result.current?.map((item) => item.id)).toEqual(["revived", "seed"]);
  });

  it("lets the viewer's own read refresh first and answer the wait", async () => {
    const shell = mountShell();
    const list = mountList();
    await advance(LATENCY_MS * 2);
    notify(row("first"));
    await advance(COALESCED_REFRESH_WINDOW_MS + LATENCY_MS * 2);
    resetCounts();

    notify(row("second"));
    await advance(100);
    act(() => shell.result.current.markRead.mutate("first"));
    // The write, then the refresh it owes.
    await advance(LATENCY_MS * 3 + INBOX_REFRESH_DEBOUNCE_MS);
    expect(list.result.current?.map((item) => [item.id, item.read])).toEqual([
      ["second", false],
      ["first", true],
      ["seed", true],
    ]);
    await advance(COALESCED_REFRESH_WINDOW_MS * 2);
    expect(started).toEqual({ "ws-1": 1 });
    expect(shell.result.current.unread).toBe(1);
  });
});

describe("a write and its own event (MUL-12320)", () => {
  const RESPONSE_MS = 40;
  const until = new Date("2099-01-01T00:00:00Z");
  const snoozedEntry: SnoozedInboxIssue = {
    issue_id: "issue-snoozed",
    item_id: "n-snoozed",
    snoozed_until: until.toISOString(),
    snoozed_at: "2026-09-11T00:00:00Z",
    updates: 0,
  };
  const row = {
    id: "n1",
    workspace_id: "ws-1",
    issue_id: "issue-1",
    type: "new_comment",
    title: "Issue 1",
    read: false,
    archived: false,
    created_at: "2026-09-11T00:00:00Z",
  } as InboxItem;
  let qc: ReturnType<typeof createQueryClient>;

  beforeEach(() => {
    vi.useFakeTimers();
    focusManager.setFocused(true);
    vi.spyOn(document, "hasFocus").mockReturnValue(true);
    qc = createQueryClient();
  });
  afterEach(() => {
    cleanup();
    qc.clear();
    focusManager.setFocused(undefined);
    vi.useRealTimers();
  });

  const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });

  async function mount() {
    const requests = { list: 0, summary: 0, snoozed: 0 };
    const server = { read: false, listMs: 0 };
    const write = async () => {
      await new Promise((resolve) => setTimeout(resolve, RESPONSE_MS));
      server.read = true;
      return { count: 1 };
    };
    setApiInstance({
      // Answers with the state at the time the request arrived.
      listInbox: async () => {
        requests.list += 1;
        const rows = [{ ...row, read: server.read }];
        if (server.listMs > 0) await new Promise((resolve) => setTimeout(resolve, server.listMs));
        return rows;
      },
      getInboxUnreadSummary: async () => { requests.summary += 1; return [{ workspace_id: "ws-1", count: 1 }]; },
      listSnoozedInbox: async () => { requests.snoozed += 1; return [snoozedEntry]; },
      markInboxRead: write,
      archiveInbox: write,
      snoozeInbox: write,
      unsnoozeInbox: write,
    } as unknown as ApiClient);
    let emit: (msg: { type: string; payload: unknown }) => void = () => {};
    const ws = {
      on: () => () => {},
      onAny: (handler: typeof emit) => { emit = handler; return () => {}; },
      onReconnect: () => () => {},
    } as unknown as WSClient;
    const stores = { authStore: { getState: () => ({ user: { id: "u1" } }) } } as unknown as RealtimeSyncStores;
    const { result } = renderHook(
      () => {
        useRealtimeSync(ws, stores);
        useQuery(inboxListOptions("ws-1"));
        useQuery(snoozedInboxOptions("ws-1"));
        useInboxUnreadCount("ws-1");
        return {
          read: useMarkInboxRead(),
          archive: useArchiveInbox(),
          snooze: useSnoozeInbox(),
          unsnooze: useUnsnoozeInbox(),
        };
      },
      { wrapper: ({ children }: { children: ReactNode }) => <QueryClientProvider client={qc}>{children}</QueryClientProvider> },
    );
    await advance(0);
    expect(requests).toEqual({ list: 1, summary: 1, snoozed: 1 });
    Object.assign(requests, { list: 0, summary: 0, snoozed: 0 });
    return { requests, server, writes: result.current, emit: (type: string, payload: unknown) => act(() => emit({ type, payload })) };
  }
  type Writes = Awaited<ReturnType<typeof mount>>["writes"];

  const cases: { name: string; write: (writes: Writes) => void; events: [string, unknown][]; snoozed: number }[] = [
    {
      name: "a read",
      write: (writes) => writes.read.mutate("n1"),
      events: [["inbox:read", { item_id: "n1" }]],
      snoozed: 0,
    },
    {
      // The event alone would skip the snoozed list; the write asked for it.
      name: "an archive",
      write: (writes) => writes.archive.mutate("n1"),
      events: [["inbox:archived", { item_id: "n1", issue_id: "issue-1" }]],
      snoozed: 1,
    },
    {
      name: "a snooze",
      write: (writes) => writes.snooze.mutate({ id: "n1", until }),
      events: [["inbox:snoozed", { item_id: "n1", issue_id: "issue-1" }], ["inbox:batch-read", { count: 0 }]],
      snoozed: 1,
    },
    {
      name: "an unsnooze",
      write: (writes) => writes.unsnooze.mutate({ id: "n-snoozed" }),
      events: [["inbox:unsnoozed", { item_id: "n-snoozed", issue_id: "issue-snoozed" }], ["inbox:batch-read", { count: 0 }]],
      snoozed: 1,
    },
  ];
  const timings = [
    { when: "just after the response", eventAt: RESPONSE_MS + 3 },
    { when: "just before the response", eventAt: RESPONSE_MS - 3 },
    { when: "never", eventAt: null },
  ];

  it.each(cases.flatMap((c) => timings.map((timing) => ({ ...c, ...timing }))))(
    "refetches once for $name whose event arrives $when",
    async ({ write, events, snoozed, eventAt }) => {
      const { requests, writes, emit } = await mount();
      act(() => write(writes));
      await advance(eventAt ?? RESPONSE_MS);
      if (eventAt !== null) for (const [type, payload] of events) emit(type, payload);
      await advance(INBOX_REFRESH_DEBOUNCE_MS * 3);
      expect(requests).toEqual({ list: 1, summary: 1, snoozed });
    },
  );

  it("does not show an older list response while the refetch waits", async () => {
    const { server, writes } = await mount();
    server.listMs = RESPONSE_MS;
    act(() => writes.read.mutate("n1"));
    await advance(RESPONSE_MS / 2);
    // Reads the row before the write commits, and lands after it settled.
    act(() => void qc.invalidateQueries({ queryKey: inboxKeys.list("ws-1") }));
    for (let elapsed = 0; elapsed < INBOX_REFRESH_DEBOUNCE_MS * 3; elapsed += 10) {
      expect(qc.getQueryData<InboxItem[]>(inboxKeys.list("ws-1"))?.[0]?.read).toBe(true);
      await advance(10);
    }
  });
});

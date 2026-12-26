/**
 * @vitest-environment jsdom
 */
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";

import { ApiError, setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import type { InboxItem, InboxWorkspaceUnread, Issue, IssueStatusEntry, SnoozedInboxIssue } from "../types";
import {
  MarkDoneUndoUnarchiveError,
  useArchiveAllInbox,
  useArchiveAllReadInbox,
  useArchiveCompletedInbox,
  useDeleteInbox,
  useMarkDoneArchiveInbox,
  useMarkInboxRead,
  useMarkInboxUnread,
  useMarkIssueInboxRead,
  useSnoozeInboxIssue,
  useUnarchiveInbox,
  useUnsnoozeInboxIssue,
  undoMarkDoneArchiveInbox,
  undoUnsubscribeArchiveInbox,
  useUnsubscribeArchiveInbox,
} from "./mutations";
import { inboxKeys, snoozedInboxOptions, useInboxUnreadCount } from "./queries";
import { onInboxSummaryInvalidate } from "./ws-updaters";
import { issueStatusKeys } from "../issue-statuses/queries";
import { issueKeys } from "../issues/queries";
import { createQueryClient } from "../query-client";

vi.mock("../hooks", () => ({
  useWorkspaceId: () => "workspace-1",
}));

const WORKSPACE_ID = "workspace-1";

function item(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: "inbox-1",
    workspace_id: WORKSPACE_ID,
    recipient_type: "member",
    recipient_id: "member-1",
    actor_type: "agent",
    actor_id: "agent-1",
    type: "new_comment",
    severity: "info",
    issue_id: "issue-1",
    title: "Issue title",
    body: null,
    issue_status: null,
    read: false,
    archived: true,
    created_at: "2026-06-15T08:00:00Z",
    details: null,
    ...overrides,
  };
}

function createWrapper(queryClient: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    );
  };
}

function archivedCache(qc: QueryClient) {
  return qc.getQueryData<InboxItem[]>(inboxKeys.archived(WORKSPACE_ID)) ?? [];
}

function listCache(qc: QueryClient) {
  return qc.getQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID)) ?? [];
}

function summaryCount(qc: QueryClient) {
  const summary = qc.getQueryData<InboxWorkspaceUnread[]>(
    inboxKeys.unreadSummary(),
  );
  return summary?.find((e) => e.workspace_id === WORKSPACE_ID)?.count;
}

describe("useDeleteInbox", () => {
  it("does not remove cached rows before confirmation and refreshes both views and unread summary on success", async () => {
    const qc = createQueryClient();
    let confirm!: () => void;
    setApiInstance({ deleteInbox: vi.fn(() => new Promise<{ count: number }>((resolve) => {
      confirm = () => resolve({ count: 1 });
    })) } as unknown as ApiClient);
    const keys = [inboxKeys.list(WORKSPACE_ID), inboxKeys.archived(WORKSPACE_ID), inboxKeys.unreadSummary()];
    for (const key of keys) qc.setQueryData(key, [item()]);
    const { result } = renderHook(() => useDeleteInbox(), { wrapper: createWrapper(qc) });
    act(() => result.current.mutate("inbox-1"));
    await waitFor(() => expect(result.current.isPending).toBe(true));
    expect(archivedCache(qc)).toHaveLength(1);
    expect(listCache(qc)).toHaveLength(1);
    await act(async () => confirm());
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    await waitFor(() => {
      for (const key of keys) expect(qc.getQueryState(key)?.isInvalidated).toBe(true);
    });
  });

  it("keeps caches untouched on failure", async () => {
    const qc = createQueryClient();
    setApiInstance({ deleteInbox: vi.fn().mockRejectedValue(new Error("offline")) } as unknown as ApiClient);
    qc.setQueryData(inboxKeys.list(WORKSPACE_ID), [item()]);
    const { result } = renderHook(() => useDeleteInbox(), { wrapper: createWrapper(qc) });
    act(() => result.current.mutate("inbox-1"));
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(listCache(qc)).toHaveLength(1);
    expect(qc.getQueryState(inboxKeys.list(WORKSPACE_ID))?.isInvalidated).toBe(false);
  });
});

describe("useMarkInboxRead", () => {
  let queryClient: QueryClient;

  beforeEach(() => {
    queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    setApiInstance({
      markInboxRead: vi.fn(async (id: string) => item({ id, read: true, archived: false })),
    } as unknown as ApiClient);
  });

  // MUL-8618: the server reads the issue's other unread active rows with the
  // one the row shows, so an assignment under a later comment does not stay
  // unread out of sight. The optimistic patch covers the same rows.
  it("reads the item and every other active item on its issue", async () => {
    queryClient.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
      item({ id: "comment", type: "new_comment", archived: false }),
      item({ id: "assigned", type: "issue_assigned", severity: "action_required", archived: false }),
      item({ id: "archived-sibling", archived: true }),
      item({ id: "other-issue", issue_id: "issue-2", archived: false }),
      item({ id: "no-issue", issue_id: null, archived: false }),
    ]);

    const { result } = renderHook(() => useMarkInboxRead(), {
      wrapper: createWrapper(queryClient),
    });
    result.current.mutate("comment");

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    const read = Object.fromEntries(listCache(queryClient).map((i) => [i.id, i.read]));
    expect(read).toEqual({
      comment: true,
      assigned: true,
      "archived-sibling": false,
      "other-issue": false,
      "no-issue": false,
    });
  });

  it("leaves an in-flight snoozed list request running (MUL-11559)", async () => {
    // A read refreshes every inbox list but the snoozed one, so cancelling its
    // request here would leave nothing to fetch it again.
    let resolveSnoozed!: (rows: SnoozedInboxIssue[]) => void;
    let snoozedSignal: AbortSignal | undefined;
    const listSnoozedInbox = vi.fn((signal?: AbortSignal) => {
      snoozedSignal = signal;
      return new Promise<SnoozedInboxIssue[]>((resolve) => {
        resolveSnoozed = resolve;
      });
    });
    setApiInstance({
      markInboxRead: vi.fn(async (id: string) => item({ id, read: true, archived: false })),
      listSnoozedInbox,
    } as unknown as ApiClient);
    queryClient.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [item({ id: "comment" })]);
    void queryClient.prefetchQuery(snoozedInboxOptions(WORKSPACE_ID));
    await waitFor(() => expect(listSnoozedInbox).toHaveBeenCalledTimes(1));

    const { result } = renderHook(() => useMarkInboxRead(), {
      wrapper: createWrapper(queryClient),
    });
    result.current.mutate("comment");

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(snoozedSignal?.aborted).toBe(false);
    resolveSnoozed([]);
    await waitFor(() =>
      expect(queryClient.getQueryData(inboxKeys.snoozed(WORKSPACE_ID))).toEqual([]),
    );
    expect(queryClient.getQueryState(inboxKeys.snoozed(WORKSPACE_ID))?.isInvalidated).toBe(false);
    expect(listSnoozedInbox).toHaveBeenCalledTimes(1);
  });

  it("reads the issue's active items when the row was opened from the archive", async () => {
    queryClient.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
      item({ id: "active", type: "issue_assigned", archived: false }),
    ]);
    queryClient.setQueryData<InboxItem[]>(inboxKeys.archived(WORKSPACE_ID), [
      item({ id: "archived-newest" }),
      item({ id: "archived-older" }),
    ]);

    const { result } = renderHook(() => useMarkInboxRead(), {
      wrapper: createWrapper(queryClient),
    });
    result.current.mutate("archived-newest");

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(listCache(queryClient)[0]?.read).toBe(true);
    expect(archivedCache(queryClient).map((i) => [i.id, i.read])).toEqual([
      ["archived-newest", true],
      ["archived-older", false],
    ]);
  });

  it("reads only the item when it has no issue", async () => {
    queryClient.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
      item({ id: "first", issue_id: null, archived: false }),
      item({ id: "second", issue_id: null, archived: false }),
    ]);

    const { result } = renderHook(() => useMarkInboxRead(), {
      wrapper: createWrapper(queryClient),
    });
    result.current.mutate("first");

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(listCache(queryClient).map((i) => i.read)).toEqual([true, false]);
  });

  describe("refetching after the write (MUL-12111)", () => {
    const refreshed = () => ({
      list: queryClient.getQueryState(inboxKeys.list(WORKSPACE_ID))?.isInvalidated,
      summary: queryClient.getQueryState(inboxKeys.unreadSummary())?.isInvalidated,
    });

    async function markRead(cachedRead: boolean, response: () => Promise<{ count: number | null }>) {
      setApiInstance({ markInboxRead: vi.fn(response) } as unknown as ApiClient);
      queryClient.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
        item({ read: cachedRead, archived: false }),
      ]);
      queryClient.setQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary(), []);
      const { result } = renderHook(() => useMarkInboxRead(), { wrapper: createWrapper(queryClient) });
      result.current.mutate("inbox-1");
      await waitFor(() => expect(result.current.isIdle || result.current.isPending).toBe(false));
      await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
    }

    it("skips the refetch when neither the caches nor the server changed", async () => {
      await markRead(true, async () => ({ count: 0 }));
      expect(refreshed()).toEqual({ list: false, summary: false });
    });

    it.each([
      ["the server read rows the caches show as read", true, async () => ({ count: 1 })],
      ["the response has no count", true, async () => ({ count: null })],
      ["the request failed", true, async () => Promise.reject(new Error("offline"))],
      ["the caches showed an unread row the server had already read", false, async () => ({ count: 0 })],
    ])("refetches when %s", async (_name, cachedRead, response) => {
      await markRead(cachedRead, response);
      expect(refreshed()).toEqual({ list: true, summary: true });
    });

    it("keeps a refresh that was already pending when it skips its own", async () => {
      // One request on the wire and one unmounted page marked for its next
      // visit. Nothing fetches either again after a zero count.
      const archivedKey = inboxKeys.archived(WORKSPACE_ID);
      queryClient.setQueryData<InboxItem[]>(archivedKey, [item({ id: "archived", read: true })]);
      await queryClient.invalidateQueries({ queryKey: archivedKey, refetchType: "none" });
      let respond!: (rows: InboxItem[]) => void;
      queryClient.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
        item({ read: true, archived: false }),
      ]);
      const listRequest = queryClient.fetchQuery({
        queryKey: inboxKeys.list(WORKSPACE_ID),
        queryFn: () => new Promise<InboxItem[]>((resolve) => { respond = resolve; }),
      });
      listRequest.catch(() => {});
      setApiInstance({ markInboxRead: vi.fn(async () => ({ count: 0 })) } as unknown as ApiClient);

      const { result } = renderHook(() => useMarkInboxRead(), { wrapper: createWrapper(queryClient) });
      await act(() => result.current.mutateAsync("inbox-1"));
      respond([item({ id: "new", issue_id: "issue-2", archived: false })]);

      await waitFor(() => expect(listCache(queryClient).map((i) => i.id)).toEqual(["new"]));
      expect(queryClient.getQueryState(archivedKey)?.isInvalidated).toBe(true);
    });
  });
});

describe("useMarkInboxUnread", () => {
  let queryClient: QueryClient;
  let markInboxUnread: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    markInboxUnread = vi.fn(async (id: string) => item({ id, read: false }));
    setApiInstance({ markInboxUnread } as unknown as ApiClient);
  });

  it("flips only the targeted item unread, in both lists", async () => {
    // Item-level, unlike mark-read: the list shows one row per issue carrying
    // that group's newest item, so flipping siblings would resurrect
    // notifications the user already dealt with without changing the row.
    queryClient.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
      item({ id: "inbox-1", read: true, archived: false }),
      item({ id: "sibling", issue_id: "issue-1", read: true, archived: false }),
    ]);
    queryClient.setQueryData<InboxItem[]>(inboxKeys.archived(WORKSPACE_ID), [
      item({ id: "inbox-1", read: true }),
    ]);

    const { result } = renderHook(() => useMarkInboxUnread(), {
      wrapper: createWrapper(queryClient),
    });
    result.current.mutate("inbox-1");

    await waitFor(() => {
      expect(
        listCache(queryClient).find((i) => i.id === "inbox-1")?.read,
      ).toBe(false);
    });
    expect(listCache(queryClient).find((i) => i.id === "sibling")?.read).toBe(true);
    // Actioned from either list, patched in both — otherwise a view switch
    // shows two different read states for one notification.
    expect(archivedCache(queryClient)[0]?.read).toBe(false);
  });

  it("refreshes the cross-workspace summary so the switcher dot lights again", async () => {
    queryClient.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
      item({ id: "inbox-1", read: true, archived: false }),
    ]);
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");

    const { result } = renderHook(() => useMarkInboxUnread(), {
      wrapper: createWrapper(queryClient),
    });
    result.current.mutate("inbox-1");

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    // Debounced, so the write's own event can share the refetch (MUL-12320).
    await waitFor(() =>
      expect(invalidate).toHaveBeenCalledWith({
        queryKey: inboxKeys.unreadSummary(),
      }),
    );
  });

  it("rolls both lists back when the request fails", async () => {
    markInboxUnread.mockRejectedValue(new Error("boom"));
    const active = [item({ id: "inbox-1", read: true, archived: false })];
    const archived = [item({ id: "inbox-1", read: true })];
    queryClient.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), active);
    queryClient.setQueryData<InboxItem[]>(inboxKeys.archived(WORKSPACE_ID), archived);

    const { result } = renderHook(() => useMarkInboxUnread(), {
      wrapper: createWrapper(queryClient),
    });
    result.current.mutate("inbox-1");

    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(listCache(queryClient)).toEqual(active);
    expect(archivedCache(queryClient)).toEqual(archived);
  });
});

describe("useMarkIssueInboxRead", () => {
  let queryClient: QueryClient;

  beforeEach(() => {
    queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
  });

  it("refreshes the inbox caches when the server read rows, all but the snoozed list", async () => {
    const markIssueInboxRead = vi.fn(async () => ({ count: 2 }));
    setApiInstance({ markIssueInboxRead } as unknown as ApiClient);
    queryClient.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [item()]);
    queryClient.setQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(WORKSPACE_ID), []);
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");

    const { result } = renderHook(() => useMarkIssueInboxRead(WORKSPACE_ID), {
      wrapper: createWrapper(queryClient),
    });
    result.current.mutate("issue-1");

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(markIssueInboxRead).toHaveBeenCalledWith("issue-1");
    await waitFor(() =>
      expect(invalidate).toHaveBeenCalledWith({ queryKey: inboxKeys.unreadSummary() }),
    );
    expect(queryClient.getQueryState(inboxKeys.list(WORKSPACE_ID))?.isInvalidated).toBe(true);
    // The snoozed list carries no read state (MUL-11559).
    expect(queryClient.getQueryState(inboxKeys.snoozed(WORKSPACE_ID))?.isInvalidated).toBe(false);
  });

  it("refreshes when the response did not say how many rows changed", async () => {
    setApiInstance({
      markIssueInboxRead: vi.fn(async () => ({ count: null })),
    } as unknown as ApiClient);
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");

    const { result } = renderHook(() => useMarkIssueInboxRead(WORKSPACE_ID), {
      wrapper: createWrapper(queryClient),
    });
    result.current.mutate("issue-1");

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    await waitFor(() =>
      expect(invalidate).toHaveBeenCalledWith({ queryKey: inboxKeys.unreadSummary() }),
    );
  });

  it("leaves the caches alone when the issue had nothing unread", async () => {
    setApiInstance({
      markIssueInboxRead: vi.fn(async () => ({ count: 0 })),
    } as unknown as ApiClient);
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");

    const { result } = renderHook(() => useMarkIssueInboxRead(WORKSPACE_ID), {
      wrapper: createWrapper(queryClient),
    });
    result.current.mutate("issue-1");

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
    expect(invalidate).not.toHaveBeenCalled();
  });
});

describe("useUnarchiveInbox", () => {
  let queryClient: QueryClient;
  let unarchiveInbox: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    unarchiveInbox = vi.fn(async () => ({ archived: false, count: 1 }));
    setApiInstance({ unarchiveInbox } as unknown as ApiClient);
  });

  it("drops the whole issue group out of the archived list once the server confirms", async () => {
    // Archiving is issue-level, so restoring has to bring every sibling back —
    // leaving one behind would keep the issue in the archived list.
    queryClient.setQueryData<InboxItem[]>(inboxKeys.archived(WORKSPACE_ID), [
      item({ id: "sibling-a", issue_id: "issue-1" }),
      item({ id: "sibling-b", issue_id: "issue-1" }),
      item({ id: "other-issue", issue_id: "issue-2" }),
    ]);

    const { result } = renderHook(() => useUnarchiveInbox(), {
      wrapper: createWrapper(queryClient),
    });
    result.current.mutate("sibling-a");

    await waitFor(() => {
      const stillArchived = archivedCache(queryClient).filter((i) => i.archived);
      expect(stillArchived.map((i) => i.id)).toEqual(["other-issue"]);
    });
  });

  it("preserves unread state and refreshes the badge sources, so the badge rises again", async () => {
    // Restoring an item that was archived while unread legitimately RAISES the
    // unread badge: the count only ever included non-archived items. Two halves
    // make that work, and this covers the client's half — never touch `read`,
    // and re-pull both the workspace list (the Inbox nav count) and the
    // cross-workspace summary (the switcher dot). The server's half — that
    // UnarchiveInboxItem leaves `read` alone — is pinned by
    // TestUnarchiveInboxPreservesUnread in the Go suite.
    queryClient.setQueryData<InboxItem[]>(inboxKeys.archived(WORKSPACE_ID), [
      item({ id: "inbox-1", read: false }),
    ]);
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");

    const { result } = renderHook(() => useUnarchiveInbox(), {
      wrapper: createWrapper(queryClient),
    });
    result.current.mutate("inbox-1");

    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    // No cache write may flip `read` — an unread item must come back unread.
    expect(archivedCache(queryClient).every((i) => i.read === false)).toBe(true);
    await waitFor(() =>
      expect(invalidate).toHaveBeenCalledWith({
        queryKey: inboxKeys.all(WORKSPACE_ID),
      }),
    );
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: inboxKeys.unreadSummary(),
    });
  });

  it("keeps the row in the archived list until the server confirms", async () => {
    let confirm!: (result: { archived: boolean; count: number }) => void;
    unarchiveInbox.mockImplementation(() => new Promise((resolve) => { confirm = resolve; }));
    const original = [item({ id: "inbox-1" })];
    queryClient.setQueryData<InboxItem[]>(inboxKeys.archived(WORKSPACE_ID), original);

    const { result } = renderHook(() => useUnarchiveInbox(), { wrapper: createWrapper(queryClient) });
    result.current.mutate("inbox-1");
    await waitFor(() => expect(unarchiveInbox).toHaveBeenCalled());
    expect(archivedCache(queryClient)).toEqual(original);

    // A closed question stays archived, and so does its row.
    confirm({ archived: true, count: 0 });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(archivedCache(queryClient)).toEqual(original);
  });

  it("leaves the archived list alone when the request fails", async () => {
    unarchiveInbox.mockRejectedValue(new Error("boom"));
    const original = [item({ id: "inbox-1" })];
    queryClient.setQueryData<InboxItem[]>(
      inboxKeys.archived(WORKSPACE_ID),
      original,
    );

    const { result } = renderHook(() => useUnarchiveInbox(), {
      wrapper: createWrapper(queryClient),
    });
    result.current.mutate("inbox-1");

    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(archivedCache(queryClient)).toEqual(original);
  });
});

/**
 * The badge reads the server's cross-workspace summary. Rows stay optimistic;
 * the badge deliberately does NOT, so there is exactly one writer for it
 * (MUL-6967). These pin the property that replaces the old local recompute:
 * whatever races, the badge converges on the server's value.
 */
describe("unread summary is server-owned", () => {
  let queryClient: QueryClient;

  beforeEach(() => {
    queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
  });

  it("patches the unread badge by exact delta from the cached list and rolls back on failure", async () => {
    // Delta-based (not list-length recompute): if the server summary reports 50
    // unread groups across pages and 1 cached group flips from unread -> read,
    // the badge moves to 49 immediately, rolls back to 50 on failure, and still
    // invalidates on settle so server truth converges.
    let rejectReq!: (err: Error) => void;
    setApiInstance({
      markInboxRead: vi.fn(
        () =>
          new Promise<InboxItem>((_res, rej) => {
            rejectReq = rej;
          }),
      ),
    } as unknown as ApiClient);
    queryClient.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
      item({ id: "inbox-1", read: false, archived: false }),
    ]);
    queryClient.setQueryData<InboxWorkspaceUnread[]>(
      inboxKeys.unreadSummary(),
      [{ workspace_id: WORKSPACE_ID, count: 50 }],
    );

    const { result } = renderHook(() => useMarkInboxRead(), {
      wrapper: createWrapper(queryClient),
    });
    act(() => result.current.mutate("inbox-1"));

    await waitFor(() => expect(listCache(queryClient)[0]?.read).toBe(true));
    expect(summaryCount(queryClient)).toBe(49);

    await act(async () => rejectReq(new Error("offline")));
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(listCache(queryClient)[0]?.read).toBe(false);
    expect(summaryCount(queryClient)).toBe(50);
    expect(
      queryClient
        .getQueryCache()
        .find({ queryKey: inboxKeys.unreadSummary() })?.state.isInvalidated,
    ).toBe(true);
  });

  // Ordering is controlled explicitly: the first summary response is held open
  // until after the write and the event have both landed. An earlier version
  // of this test waited for the badge to read 1 first, which meant the first
  // response had ALREADY resolved — it exercised an ordinary sequential update
  // and could not have caught the bug below.
  //
  // Both parameters matter. With the summary already cached, invalidation
  // cancels the in-flight request on its own. On a FIRST load it does not:
  // `Query.fetch` only takes the cancel branch when `state.data !== undefined`
  // and otherwise returns the request already on the wire, which then resolves
  // successfully and clears `isInvalidated`. With `staleTime: Infinity` and no
  // refetch on focus, nothing asks again — so only the uncached case regressed.
  it.each([
    ["already cached", true],
    ["first load", false],
  ])(
    "converges after a late summary response — %s",
    async (_label, cached) => {
      const qc = createQueryClient();
      qc.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
        item({ id: "inbox-1", read: false, archived: false }),
      ]);
      if (cached) {
        qc.setQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary(), [
          { workspace_id: WORKSPACE_ID, count: 1 },
        ]);
        await qc.invalidateQueries({
          queryKey: inboxKeys.unreadSummary(),
          refetchType: "none",
        });
      }

      let releaseFirst!: (rows: InboxWorkspaceUnread[]) => void;
      const firstResponse = new Promise<InboxWorkspaceUnread[]>((resolve) => {
        releaseFirst = resolve;
      });
      let serverCount = 1;
      const getInboxUnreadSummary = vi
        .fn()
        .mockImplementationOnce(() => firstResponse)
        .mockImplementation(async () =>
          serverCount > 0
            ? [{ workspace_id: WORKSPACE_ID, count: serverCount }]
            : [],
        );
      setApiInstance({
        getInboxUnreadSummary,
        markInboxRead: vi.fn(async (id: string) => {
          serverCount = 0;
          return item({ id, read: true });
        }),
      } as unknown as ApiClient);

      const { result, unmount } = renderHook(
        () => ({
          count: useInboxUnreadCount(WORKSPACE_ID),
          markRead: useMarkInboxRead(),
        }),
        { wrapper: createWrapper(qc) },
      );

      try {
        // The first summary read is on the wire and still open.
        await waitFor(() =>
          expect(getInboxUnreadSummary).toHaveBeenCalledTimes(1),
        );
        expect(qc.getQueryState(inboxKeys.unreadSummary())?.fetchStatus).toBe(
          "fetching",
        );

        await act(async () => {
          await result.current.markRead.mutateAsync("inbox-1");
        });
        // A self-event, or an event from another client, can arrive before the
        // first read answers — it must not be swallowed by that request.
        await act(async () => {
          await onInboxSummaryInvalidate(qc);
        });
        // Now the pre-change response finally lands.
        await act(async () => {
          releaseFirst([{ workspace_id: WORKSPACE_ID, count: 1 }]);
          await firstResponse;
        });

        expect(listCache(qc)[0]?.read).toBe(true);
        await waitFor(() => expect(result.current.count).toBe(0));
        // Convergence came from a fresh read, not from the stale one.
        expect(getInboxUnreadSummary.mock.calls.length).toBeGreaterThan(1);
      } finally {
        releaseFirst([]);
        unmount();
        qc.clear();
      }
    },
  );
});

describe("useUnsubscribeArchiveInbox", () => {
  function setup(api: Partial<ApiClient>) {
    const qc = createQueryClient();
    setApiInstance({ listInbox: vi.fn(() => new Promise(() => {})), ...api } as unknown as ApiClient);
    qc.setQueryData(inboxKeys.list(WORKSPACE_ID), [
      item({ id: "a", archived: false }),
      item({ id: "b", archived: false }),
      item({ id: "c", issue_id: "issue-2", archived: false }),
    ]);
    const { result } = renderHook(() => useUnsubscribeArchiveInbox(), { wrapper: createWrapper(qc) });
    return { qc, result };
  }

  it("leaves the issue before archiving and takes its rows out at once", async () => {
    const calls: string[] = [];
    const { qc, result } = setup({
      unsubscribeFromIssue: vi.fn(async (id: string) => { calls.push(`unsubscribe:${id}`); }),
      archiveInbox: vi.fn(async (id: string) => { calls.push(`archive:${id}`); return {} as never; }),
    });
    act(() => result.current.mutate({ id: "a", issueId: "issue-1", scope: "issue" }));
    await waitFor(() =>
      expect(listCache(qc).map((i) => [i.id, i.archived])).toEqual([["a", true], ["b", true], ["c", false]]),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(calls).toEqual(["unsubscribe:issue-1", "archive:a"]);
  });

  it("uses the subtree opt-out for scope subtree and refreshes subscriber lists", async () => {
    const unsubscribeFromIssueSubtree = vi.fn(async () => {});
    const { qc, result } = setup({ unsubscribeFromIssueSubtree, archiveInbox: vi.fn(async () => ({}) as never) });
    qc.setQueryData(issueKeys.subscribers("issue-1"), []);
    act(() => result.current.mutate({ id: "a", issueId: "issue-1", scope: "subtree" }));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(unsubscribeFromIssueSubtree).toHaveBeenCalledWith("issue-1");
    expect(qc.getQueryState(issueKeys.subscribers("issue-1"))?.isInvalidated).toBe(true);
  });

  it("reports the result through its own callbacks after the caller unmounts", async () => {
    for (const fail of [false, true]) {
      let settle!: () => void;
      let reject!: (e: Error) => void;
      const request = new Promise<void>((res, rej) => { settle = res; reject = rej; });
      const qc = createQueryClient();
      setApiInstance({
        listInbox: vi.fn(() => new Promise(() => {})),
        listSubscribedIssueIds: vi.fn(async () => []),
        unsubscribeFromIssue: vi.fn(() => request),
        archiveInbox: vi.fn(async () => ({}) as never),
      } as unknown as ApiClient);
      const onSuccess = vi.fn();
      const onError = vi.fn();
      const { result, unmount } = renderHook(
        () => useUnsubscribeArchiveInbox({ onSuccess, onError }),
        { wrapper: createWrapper(qc) },
      );
      act(() => result.current.mutate({ id: "a", issueId: "issue-1", scope: "issue" }));
      unmount();
      await act(async () => { if (fail) reject(new Error("nope")); else settle(); });
      await waitFor(() => expect((fail ? onError : onSuccess)).toHaveBeenCalledOnce());
      expect(fail ? onSuccess : onError).not.toHaveBeenCalled();
      qc.clear();
    }
  });

  it("does not archive when the unsubscribe fails, and puts the rows back", async () => {
    const archiveInbox = vi.fn(async () => ({}) as never);
    const { qc, result } = setup({
      unsubscribeFromIssue: vi.fn(async () => { throw new Error("nope"); }),
      archiveInbox,
    });
    act(() => result.current.mutate({ id: "a", issueId: "issue-1", scope: "issue" }));
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(archiveInbox).not.toHaveBeenCalled();
    expect(listCache(qc).every((i) => !i.archived)).toBe(true);
  });
});

describe("undoUnsubscribeArchiveInbox", () => {
  it("restores the subscription as it was, never by subscribing again, then the item", async () => {
    const calls: string[] = [];
    const qc = createQueryClient();
    const subscribeToIssue = vi.fn(async () => {});
    setApiInstance({
      subscribeToIssue,
      undoUnsubscribeFromIssue: vi.fn(async (id: string) => { calls.push(`undo:${id}`); }),
      unarchiveInbox: vi.fn(async (id: string) => { calls.push(`unarchive:${id}`); return {} as never; }),
      listInbox: vi.fn(() => new Promise(() => {})),
      listSubscribedIssueIds: vi.fn(async () => []),
    } as unknown as ApiClient);
    await undoUnsubscribeArchiveInbox(qc, WORKSPACE_ID, { id: "a", issueId: "issue-1" });
    expect(calls).toEqual(["undo:issue-1", "unarchive:a"]);
    expect(subscribeToIssue).not.toHaveBeenCalled();
  });
});

describe("batch inbox archive mutations — optimistic updates & rollback", () => {
  it("useArchiveAllReadInbox optimistically archives read groups only and rolls back on error", async () => {
    const qc = createQueryClient();
    let rejectReq!: (err: Error) => void;
    setApiInstance({
      archiveAllReadInbox: vi.fn(
        () =>
          new Promise<{ count: number }>((_res, rej) => {
            rejectReq = rej;
          }),
      ),
    } as unknown as ApiClient);

    qc.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
      item({ id: "read-new", issue_id: "i-read", read: true, archived: false, created_at: "2026-06-15T10:00:00Z" }),
      item({ id: "read-old", issue_id: "i-read", read: false, archived: false, created_at: "2026-06-15T09:00:00Z" }),
      item({ id: "unread-new", issue_id: "i-unread", read: false, archived: false, created_at: "2026-06-15T10:00:00Z" }),
      item({ id: "unread-old", issue_id: "i-unread", read: true, archived: false, created_at: "2026-06-15T09:00:00Z" }),
    ]);

    const { result } = renderHook(() => useArchiveAllReadInbox(), { wrapper: createWrapper(qc) });
    act(() => result.current.mutate());

    await waitFor(() =>
      expect(listCache(qc).find((i) => i.id === "read-new")?.archived).toBe(true),
    );
    // Entire read issue group archived; unread group wholly untouched
    expect(listCache(qc).find((i) => i.id === "read-old")?.archived).toBe(true);
    expect(listCache(qc).find((i) => i.id === "unread-new")?.archived).toBe(false);
    expect(listCache(qc).find((i) => i.id === "unread-old")?.archived).toBe(false);

    await act(async () => rejectReq(new Error("boom")));
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(listCache(qc).every((i) => !i.archived)).toBe(true);
  });

  it("useArchiveCompletedInbox archives built-in & custom terminal statuses, drops unread badge delta, and rolls back on error", async () => {
    const qc = createQueryClient();
    let rejectReq!: (err: Error) => void;
    setApiInstance({
      archiveCompletedInbox: vi.fn(
        () =>
          new Promise<{ count: number }>((_res, rej) => {
            rejectReq = rej;
          }),
      ),
    } as unknown as ApiClient);

    const statuses: IssueStatusEntry[] = [
      {
        id: "st-shipped",
        workspace_id: WORKSPACE_ID,
        key: "shipped",
        name: "Shipped",
        description: "",
        category: "done",
        color: "#00aa00",
        icon: null,
        position: 10,
        is_system: false,
        archived_at: null,
        created_at: "2026-01-01T00:00:00Z",
        updated_at: "2026-01-01T00:00:00Z",
      },
    ];
    qc.setQueryData(issueStatusKeys.list(WORKSPACE_ID), { statuses });
    qc.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
      item({ id: "done-unread", issue_id: "i-done", issue_status: "done", read: false, archived: false }),
      item({ id: "custom-done", issue_id: "i-shipped", issue_status: "shipped", read: false, archived: false }),
      item({ id: "open-unread", issue_id: "i-open", issue_status: "in_progress", read: false, archived: false }),
    ]);
    qc.setQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(WORKSPACE_ID), [
      {
        issue_id: "i-done",
        item_id: "done-unread",
        issue_status: "done",
        snoozed_until: "2099-01-01T00:00:00Z",
        snoozed_at: "2026-06-15T00:00:00Z",
        updates: 0,
      },
      {
        // Snoozed-only completed issue (absent from inboxKeys.list, mirroring ListInboxItems SQL)
        issue_id: "i-snoozed-done",
        item_id: "snoozed-done-item",
        issue_status: "shipped",
        snoozed_until: "2099-01-01T00:00:00Z",
        snoozed_at: "2026-06-15T00:00:00Z",
        updates: 0,
      },
      {
        issue_id: "i-snoozed-open",
        item_id: "snoozed-open-item",
        issue_status: "in_progress",
        snoozed_until: "2099-01-01T00:00:00Z",
        snoozed_at: "2026-06-15T00:00:00Z",
        updates: 0,
      },
    ]);
    qc.setQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary(), [
      { workspace_id: WORKSPACE_ID, count: 3 },
    ]);

    const { result } = renderHook(() => useArchiveCompletedInbox(), { wrapper: createWrapper(qc) });
    act(() => result.current.mutate());

    await waitFor(() =>
      expect(listCache(qc).find((i) => i.id === "done-unread")?.archived).toBe(true),
    );
    expect(listCache(qc).find((i) => i.id === "custom-done")?.archived).toBe(true);
    expect(listCache(qc).find((i) => i.id === "open-unread")?.archived).toBe(false);
    expect(
      qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(WORKSPACE_ID))?.map((e) => e.issue_id),
    ).toEqual(["i-snoozed-open"]);
    // 2 completed unread groups archived -> badge drops from 3 to 1 immediately
    expect(summaryCount(qc)).toBe(1);

    await act(async () => rejectReq(new Error("failed")));
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(listCache(qc).every((i) => !i.archived)).toBe(true);
    expect(qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(WORKSPACE_ID))).toHaveLength(3);
    expect(summaryCount(qc)).toBe(3);
  });

  it("useArchiveAllInbox optimistically clears active rows and zeroes unread badge with error rollback", async () => {
    const qc = createQueryClient();
    let rejectReq!: (err: Error) => void;
    setApiInstance({
      archiveAllInbox: vi.fn(
        () =>
          new Promise<{ count: number }>((_res, rej) => {
            rejectReq = rej;
          }),
      ),
    } as unknown as ApiClient);

    qc.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
      item({ id: "a1", issue_id: "i1", read: false, archived: false }),
      item({ id: "a2", issue_id: "i2", read: true, archived: false }),
    ]);
    qc.setQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary(), [
      { workspace_id: WORKSPACE_ID, count: 1 },
      { workspace_id: "other-ws", count: 4 },
    ]);

    const { result } = renderHook(() => useArchiveAllInbox(), { wrapper: createWrapper(qc) });
    act(() => result.current.mutate());

    await waitFor(() => expect(listCache(qc).every((i) => i.archived)).toBe(true));
    expect(summaryCount(qc)).toBeUndefined();
    expect(
      qc
        .getQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary())
        ?.find((w) => w.workspace_id === "other-ws")?.count,
    ).toBe(4);

    await act(async () => rejectReq(new Error("offline")));
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(listCache(qc).every((i) => !i.archived)).toBe(true);
    expect(summaryCount(qc)).toBe(1);
  });
});

describe("useSnoozeInboxIssue", () => {
  it("waits for server confirmation before adding a new snoozed entry with the real item_id", async () => {
    const qc = createQueryClient();
    let resolveReq!: (value: {
      issue_id: string;
      item_id: string;
      snoozed_until: string;
      count: number;
      created: boolean;
    }) => void;
    setApiInstance({
      snoozeInboxIssue: vi.fn(
        () =>
          new Promise((resolve) => {
            resolveReq = resolve;
          }),
      ),
    } as unknown as ApiClient);

    qc.setQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(WORKSPACE_ID), []);
    const until = new Date("2026-06-17T09:00:00Z");

    const { result } = renderHook(() => useSnoozeInboxIssue(), { wrapper: createWrapper(qc) });
    act(() =>
      result.current.mutate({
        issueId: "issue-99",
        until,
        issueIdentifier: "MUL-99",
        issueTitle: "Slow snooze",
      }),
    );

    // While the create request is still in flight, do not synthesize a fake
    // snoozed entry with `item_id: issueId` — header Cancel and sidebar Bring
    // back would hit 404 or discarded=0 against an uncreated row.
    await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
    expect(qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(WORKSPACE_ID))).toEqual([]);

    await act(async () =>
      resolveReq({
        issue_id: "issue-99",
        item_id: "real-inbox-item-42",
        snoozed_until: until.toISOString(),
        count: 1,
        created: true,
      }),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(WORKSPACE_ID))).toEqual([
      expect.objectContaining({
        issue_id: "issue-99",
        item_id: "real-inbox-item-42",
        snoozed_until: until.toISOString(),
        standalone: true,
      }),
    ]);
  });

  it("still updates snoozed_until optimistically when rescheduling an existing snoozed entry", async () => {
    const qc = createQueryClient();
    let resolveReq!: (value: {
      issue_id: string;
      item_id: string;
      snoozed_until: string;
      count: number;
      created: boolean;
    }) => void;
    setApiInstance({
      snoozeInboxIssue: vi.fn(
        () =>
          new Promise((resolve) => {
            resolveReq = resolve;
          }),
      ),
    } as unknown as ApiClient);

    qc.setQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(WORKSPACE_ID), [
      {
        issue_id: "issue-1",
        item_id: "real-inbox-item-1",
        snoozed_until: "2026-06-17T09:00:00Z",
        snoozed_at: "2026-06-15T08:00:00Z",
        updates: 0,
        standalone: true,
      },
    ]);
    const nextUntil = new Date("2026-06-18T09:00:00Z");

    const { result } = renderHook(() => useSnoozeInboxIssue(), { wrapper: createWrapper(qc) });
    act(() => result.current.mutate({ issueId: "issue-1", until: nextUntil }));

    await waitFor(() =>
      expect(qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(WORKSPACE_ID))?.[0]?.snoozed_until).toBe(
        nextUntil.toISOString(),
      ),
    );
    expect(qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(WORKSPACE_ID))?.[0]?.item_id).toBe(
      "real-inbox-item-1",
    );

    await act(async () =>
      resolveReq({
        issue_id: "issue-1",
        item_id: "real-inbox-item-1",
        snoozed_until: nextUntil.toISOString(),
        count: 1,
        created: false,
      }),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
  });

  it("waits for a slow cancel to finish before removing the reminder and serializes a subsequent snooze on the same issue", async () => {
    const qc = createQueryClient();
    const callOrder: string[] = [];
    let resolveCancel!: (value: { issue_id: string; count: number; discarded: number }) => void;
    let resolveResnooze!: (value: {
      issue_id: string;
      item_id: string;
      snoozed_until: string;
      count: number;
      created: boolean;
    }) => void;

    const unsnoozeInboxIssue = vi.fn(() => {
      callOrder.push("unsnooze");
      return new Promise<{ issue_id: string; count: number; discarded: number }>((resolve) => {
        resolveCancel = resolve;
      });
    });
    const snoozeInboxIssue = vi.fn(() => {
      callOrder.push("snooze");
      return new Promise<{
        issue_id: string;
        item_id: string;
        snoozed_until: string;
        count: number;
        created: boolean;
      }>((resolve) => {
        resolveResnooze = resolve;
      });
    });
    setApiInstance({ unsnoozeInboxIssue, snoozeInboxIssue } as unknown as ApiClient);

    qc.setQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(WORKSPACE_ID), [
      {
        issue_id: "issue-1",
        item_id: "old-item",
        snoozed_until: "2026-06-17T09:00:00Z",
        snoozed_at: "2026-06-15T08:00:00Z",
        updates: 0,
        standalone: true,
      },
    ]);

    const { result: cancelHook } = renderHook(() => useUnsnoozeInboxIssue(), {
      wrapper: createWrapper(qc),
    });
    const { result: snoozeHook } = renderHook(() => useSnoozeInboxIssue(), {
      wrapper: createWrapper(qc),
    });

    // 1. Trigger a slow Cancel snooze — entry stays in cache until confirmed.
    act(() => cancelHook.current.mutate({ issueId: "issue-1", discard: true }));
    await waitFor(() => expect(unsnoozeInboxIssue).toHaveBeenCalledTimes(1));
    expect(qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(WORKSPACE_ID))).toHaveLength(1);

    // 2. While Cancel is still in flight, re-snooze for 3 hours — it must wait for Cancel.
    const nextUntil = new Date("2026-06-15T11:00:00Z");
    act(() => snoozeHook.current.mutate({ issueId: "issue-1", until: nextUntil }));
    await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
    expect(snoozeInboxIssue).not.toHaveBeenCalled();

    // 3. Release the slow Cancel -> only now does the new snooze fire on the network.
    await act(async () => resolveCancel({ issue_id: "issue-1", count: 0, discarded: 1 }));
    await waitFor(() => expect(snoozeInboxIssue).toHaveBeenCalledTimes(1));
    expect(callOrder).toEqual(["unsnooze", "snooze"]);

    // 4. New snooze resolves -> final cache reflects the latest 3-hour reminder with its real item_id.
    await act(async () =>
      resolveResnooze({
        issue_id: "issue-1",
        item_id: "new-item-3h",
        snoozed_until: nextUntil.toISOString(),
        count: 1,
        created: true,
      }),
    );
    await waitFor(() => expect(snoozeHook.current.isSuccess).toBe(true));
    expect(qc.getQueryData<SnoozedInboxIssue[]>(inboxKeys.snoozed(WORKSPACE_ID))).toEqual([
      expect.objectContaining({
        issue_id: "issue-1",
        item_id: "new-item-3h",
        snoozed_until: nextUntil.toISOString(),
        standalone: true,
      }),
    ]);
  });
});

describe("useMarkDoneArchiveInbox & undoMarkDoneArchiveInbox", () => {
  const sampleIssue = (status: Issue["status"] = "in_review"): Issue =>
    ({
      id: "issue-1",
      workspace_id: WORKSPACE_ID,
      identifier: "MUL-1",
      number: 1,
      title: "Fix inbox badge",
      status,
      priority: "none",
      position: 0,
      revision: 3,
      created_at: "2026-06-15T08:00:00Z",
      updated_at: "2026-06-15T08:00:00Z",
    }) as Issue;

  it("updates issue status to done first, archives inbox optimistically, and calls onSuccess", async () => {
    const callOrder: string[] = [];
    const updateIssue = vi.fn(async () => {
      callOrder.push("updateIssue");
      return { ...sampleIssue("done"), revision: 4 };
    });
    const archiveInbox = vi.fn(async () => {
      callOrder.push("archiveInbox");
      return { item: item({ id: "inbox-1", issue_id: "issue-1", archived: true }), count: 1 };
    });
    setApiInstance({
      updateIssue,
      archiveInbox,
      listInbox: vi.fn(async () => []),
      getInboxUnreadSummary: vi.fn(async () => []),
    } as unknown as ApiClient);

    const qc = createQueryClient();
    qc.setQueryData(issueKeys.detail(WORKSPACE_ID, "issue-1"), sampleIssue("in_review"));
    qc.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
      item({ id: "inbox-1", issue_id: "issue-1", issue_status: "in_review", read: false, archived: false }),
      item({ id: "inbox-2", issue_id: "issue-2", issue_status: "todo", read: false, archived: false }),
    ]);
    qc.setQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary(), [
      { workspace_id: WORKSPACE_ID, count: 2 },
    ]);

    const onSuccess = vi.fn();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(() => useMarkDoneArchiveInbox({ onSuccess }), { wrapper });

    await act(async () => {
      result.current.mutate({
        id: "inbox-1",
        issueId: "issue-1",
        prevStatus: "in_review",
      });
    });

    await waitFor(() => expect(onSuccess).toHaveBeenCalledTimes(1));
    expect(callOrder).toEqual(["updateIssue", "archiveInbox"]);
    expect(updateIssue).toHaveBeenCalledWith("issue-1", { status: "done" });
    expect(archiveInbox).toHaveBeenCalledWith("inbox-1");
    expect(qc.getQueryData<Issue>(issueKeys.detail(WORKSPACE_ID, "issue-1"))?.status).toBe("done");
    expect(
      qc.getQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary())?.find(
        (e) => e.workspace_id === WORKSPACE_ID,
      )?.count,
    ).toBe(1);
  });

  it("never archives and rolls back both caches when updateIssue fails", async () => {
    const updateIssue = vi.fn(async () => {
      throw new Error("forbidden");
    });
    const archiveInbox = vi.fn();
    setApiInstance({
      updateIssue,
      archiveInbox,
      listInbox: vi.fn(async () => [
        item({ id: "inbox-1", issue_id: "issue-1", issue_status: "in_review", read: false, archived: false }),
      ]),
      getInboxUnreadSummary: vi.fn(async () => [{ workspace_id: WORKSPACE_ID, count: 1 }]),
    } as unknown as ApiClient);

    const qc = createQueryClient();
    qc.setQueryData(issueKeys.detail(WORKSPACE_ID, "issue-1"), sampleIssue("in_review"));
    qc.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
      item({ id: "inbox-1", issue_id: "issue-1", issue_status: "in_review", read: false, archived: false }),
    ]);
    qc.setQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary(), [
      { workspace_id: WORKSPACE_ID, count: 1 },
    ]);

    const onError = vi.fn();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(() => useMarkDoneArchiveInbox({ onError }), { wrapper });

    await act(async () => {
      result.current.mutate({
        id: "inbox-1",
        issueId: "issue-1",
        prevStatus: "in_review",
      });
    });

    await waitFor(() => expect(onError).toHaveBeenCalledTimes(1));
    expect(archiveInbox).not.toHaveBeenCalled();
    expect(qc.getQueryData<Issue>(issueKeys.detail(WORKSPACE_ID, "issue-1"))?.status).toBe("in_review");
    expect(qc.getQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID))?.[0]?.archived).toBe(false);
    expect(qc.getQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary())?.[0]?.count).toBe(1);
  });

  it("treats archiveInbox failure as success when server auto-archive already archived the row", async () => {
    const updateIssue = vi.fn(async () => ({ ...sampleIssue("done"), revision: 4 }));
    const archiveInbox = vi.fn(async () => {
      throw new Error("500 internal error");
    });
    const listInbox = vi.fn(async () => []);
    setApiInstance({
      updateIssue,
      archiveInbox,
      listInbox,
      getInboxUnreadSummary: vi.fn(async () => []),
    } as unknown as ApiClient);

    const qc = createQueryClient();
    qc.setQueryData(issueKeys.detail(WORKSPACE_ID, "issue-1"), sampleIssue("in_review"));
    qc.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
      item({ id: "inbox-1", issue_id: "issue-1", issue_status: "in_review", read: false, archived: false }),
    ]);

    const onSuccess = vi.fn();
    const onPartialFailure = vi.fn();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(
      () => useMarkDoneArchiveInbox({ onSuccess, onPartialFailure }),
      { wrapper },
    );

    await act(async () => {
      result.current.mutate({
        id: "inbox-1",
        issueId: "issue-1",
        prevStatus: "in_review",
      });
    });

    await waitFor(() => expect(onSuccess).toHaveBeenCalledTimes(1));
    expect(onPartialFailure).not.toHaveBeenCalled();
    expect(onSuccess.mock.calls[0]?.[1]?.revision).toBe(4);
    expect(qc.getQueryData<Issue>(issueKeys.detail(WORKSPACE_ID, "issue-1"))?.status).toBe("done");
  });

  it("calls onPartialFailure and keeps issue Done when updateIssue succeeds but row stays active after archiveInbox fails", async () => {
    const updateIssue = vi.fn(async () => ({ ...sampleIssue("done"), revision: 4 }));
    const archiveInbox = vi.fn(async () => {
      throw new Error("archive unavailable");
    });
    setApiInstance({
      updateIssue,
      archiveInbox,
      listInbox: vi.fn(async () => [
        item({ id: "inbox-1", issue_id: "issue-1", issue_status: "done", read: false, archived: false }),
      ]),
      getInboxUnreadSummary: vi.fn(async () => [{ workspace_id: WORKSPACE_ID, count: 1 }]),
    } as unknown as ApiClient);

    const qc = createQueryClient();
    qc.setQueryData(issueKeys.detail(WORKSPACE_ID, "issue-1"), sampleIssue("in_review"));
    qc.setQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID), [
      item({ id: "inbox-1", issue_id: "issue-1", issue_status: "in_review", read: false, archived: false }),
    ]);
    qc.setQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary(), [
      { workspace_id: WORKSPACE_ID, count: 1 },
    ]);

    const onPartialFailure = vi.fn();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(() => useMarkDoneArchiveInbox({ onPartialFailure }), { wrapper });

    await act(async () => {
      result.current.mutate({
        id: "inbox-1",
        issueId: "issue-1",
        prevStatus: "in_review",
      });
    });

    await waitFor(() => expect(onPartialFailure).toHaveBeenCalledTimes(1));
    expect(onPartialFailure.mock.calls[0]?.[2]?.revision).toBe(4);
    expect(qc.getQueryData<Issue>(issueKeys.detail(WORKSPACE_ID, "issue-1"))?.status).toBe("done");
    expect(qc.getQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID))?.[0]?.archived).toBe(false);
    expect(qc.getQueryData<InboxItem[]>(inboxKeys.list(WORKSPACE_ID))?.[0]?.issue_status).toBe("done");
  });

  it("undoMarkDoneArchiveInbox restores previous status with suppress_run and expected_revision, then unarchives", async () => {
    const updateIssue = vi.fn(async () => ({ ...sampleIssue("in_review"), revision: 5 }));
    const unarchiveInbox = vi.fn(async () => ({ item: item({ id: "inbox-1", archived: false }), count: 1 }));
    setApiInstance({
      updateIssue,
      unarchiveInbox,
      listInbox: vi.fn(async () => []),
      getInboxUnreadSummary: vi.fn(async () => []),
    } as unknown as ApiClient);

    const qc = createQueryClient();
    qc.setQueryData(issueKeys.detail(WORKSPACE_ID, "issue-1"), sampleIssue("done"));

    await undoMarkDoneArchiveInbox(qc, WORKSPACE_ID, {
      id: "inbox-1",
      issueId: "issue-1",
      prevStatus: "in_review",
      expectedRevision: 4,
    });

    expect(updateIssue).toHaveBeenCalledWith("issue-1", {
      status: "in_review",
      expected_revision: 4,
      suppress_run: true,
    });
    expect(unarchiveInbox).toHaveBeenCalledWith("inbox-1");
    expect(qc.getQueryData<Issue>(issueKeys.detail(WORKSPACE_ID, "issue-1"))?.status).toBe("in_review");
  });

  it("undoMarkDoneArchiveInbox aborts unarchive and refreshes issue on revision_conflict", async () => {
    const updateIssue = vi.fn(async () => {
      throw new ApiError("Conflict", 409, "Conflict", { code: "revision_conflict" });
    });
    const unarchiveInbox = vi.fn();
    setApiInstance({
      updateIssue,
      unarchiveInbox,
      listInbox: vi.fn(async () => []),
      getInboxUnreadSummary: vi.fn(async () => []),
    } as unknown as ApiClient);

    const qc = createQueryClient();
    qc.setQueryData(issueKeys.detail(WORKSPACE_ID, "issue-1"), sampleIssue("done"));
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    await expect(
      undoMarkDoneArchiveInbox(qc, WORKSPACE_ID, {
        id: "inbox-1",
        issueId: "issue-1",
        prevStatus: "in_review",
        expectedRevision: 4,
      }),
    ).rejects.toThrow();

    expect(unarchiveInbox).not.toHaveBeenCalled();
    expect(qc.getQueryData<Issue>(issueKeys.detail(WORKSPACE_ID, "issue-1"))?.status).toBe("done");
    expect(invalidate).toHaveBeenCalledWith({ queryKey: issueKeys.detail(WORKSPACE_ID, "issue-1") });
  });

  it("undoMarkDoneArchiveInbox throws MarkDoneUndoUnarchiveError when unarchive fails after status revert, and retry with revertStatus:false only calls unarchiveInbox", async () => {
    const updateIssue = vi.fn(async () => ({ ...sampleIssue("in_review"), revision: 20 }));
    const unarchiveInbox = vi
      .fn()
      .mockRejectedValueOnce(new Error("500 internal error"))
      .mockResolvedValueOnce({ item: item({ id: "inbox-1", archived: false }), count: 1 });
    setApiInstance({
      updateIssue,
      unarchiveInbox,
      listInbox: vi.fn(async () => []),
      getInboxUnreadSummary: vi.fn(async () => []),
    } as unknown as ApiClient);

    const qc = createQueryClient();
    qc.setQueryData(issueKeys.detail(WORKSPACE_ID, "issue-1"), { ...sampleIssue("done"), revision: 19 });

    await expect(
      undoMarkDoneArchiveInbox(qc, WORKSPACE_ID, {
        id: "inbox-1",
        issueId: "issue-1",
        prevStatus: "in_review",
        expectedRevision: 19,
      }),
    ).rejects.toBeInstanceOf(MarkDoneUndoUnarchiveError);

    expect(updateIssue).toHaveBeenCalledTimes(1);
    expect(updateIssue).toHaveBeenCalledWith("issue-1", {
      status: "in_review",
      expected_revision: 19,
      suppress_run: true,
    });
    expect(unarchiveInbox).toHaveBeenCalledTimes(1);

    // Retry skips status update (would otherwise 409 because revision is now 20)
    // and completes the unarchive.
    await undoMarkDoneArchiveInbox(qc, WORKSPACE_ID, {
      id: "inbox-1",
      issueId: "issue-1",
      prevStatus: "in_review",
      expectedRevision: 19,
      revertStatus: false,
    });

    expect(updateIssue).toHaveBeenCalledTimes(1);
    expect(unarchiveInbox).toHaveBeenCalledTimes(2);
  });
});

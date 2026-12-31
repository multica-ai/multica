// @vitest-environment node
import { afterEach, beforeEach, describe, it, expect, vi } from "vitest";
import { QueryClient, QueryObserver } from "@tanstack/react-query";
import {
  cancelInboxLists,
  INBOX_REFRESH_DEBOUNCE_MS,
  inboxEventChangesSnoozed,
  onInboxInvalidate,
  onInboxIssueDeleted,
  onInboxIssuesDeleted,
  onInboxNew,
  onInboxIssueStatusChanged,
  onInboxQuestionClosed,
  onInboxQuestionReopened,
  onInboxSummaryInvalidate,
  patchInboxIssueProjection,
  scheduleInboxRefresh,
} from "./ws-updaters";
import { isAnyInboxReadFresh, isInboxReadFresh } from "./freshness";
import { inboxKeys } from "./queries";
import { flushCoalescedRefresh } from "../realtime/coalesced-refresh";
import type { InboxItem, InboxWorkspaceUnread, SnoozedInboxIssue } from "../types";

const wsId = "ws-1";

function makeItem(
  id: string,
  issueId: string | null,
  overrides: Partial<InboxItem> = {},
): InboxItem {
  return {
    id,
    workspace_id: wsId,
    recipient_type: "member",
    recipient_id: "user-1",
    actor_type: null,
    actor_id: null,
    type: "mentioned",
    severity: "info",
    issue_id: issueId,
    title: `item ${id}`,
    body: null,
    issue_status: null,
    read: false,
    archived: false,
    created_at: "2025-01-01T00:00:00Z",
    details: null,
    ...overrides,
  };
}

describe("onInboxIssueDeleted", () => {
  it("removes all inbox items referencing the deleted issue", () => {
    const qc = new QueryClient();
    const items = [
      makeItem("i1", "issue-a"),
      makeItem("i2", "issue-a"),
      makeItem("i3", "issue-b"),
      makeItem("i4", null),
    ];
    qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), items);

    onInboxIssueDeleted(qc, wsId, "issue-a");

    const after = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
    expect(after?.map((i) => i.id)).toEqual(["i3", "i4"]);
  });

  it("also strips the issue from the archived list", () => {
    // Deleting an issue removes its rows whether they were archived or not, so
    // leaving them in the archived cache would render a row that 404s on tap.
    const qc = new QueryClient();
    qc.setQueryData<InboxItem[]>(inboxKeys.archived(wsId), [
      makeItem("a1", "issue-a", { archived: true }),
      makeItem("a2", "issue-b", { archived: true }),
    ]);

    onInboxIssueDeleted(qc, wsId, "issue-a");

    expect(
      qc.getQueryData<InboxItem[]>(inboxKeys.archived(wsId))?.map((i) => i.id),
    ).toEqual(["a2"]);
  });

  it("is a no-op when the inbox cache is empty", () => {
    const qc = new QueryClient();
    expect(() => onInboxIssueDeleted(qc, wsId, "issue-a")).not.toThrow();
    expect(qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId))).toBeUndefined();
  });

  it("refreshes the unread summary, which the dropped rows can change", async () => {
    // The badge reads the server summary, not these lists (MUL-6967). Deletion
    // arrives as an `issue:*` event, so no `inbox:*` handler runs to refresh
    // it, and the summary query is staleTime: Infinity with no refetch on
    // focus — without this the badge stays lit over an empty inbox.
    const qc = new QueryClient();
    const spy = vi.spyOn(qc, "invalidateQueries");
    qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), [
      makeItem("i1", "issue-a", { read: false }),
    ]);

    await onInboxIssueDeleted(qc, wsId, "issue-a");

    expect(qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId))).toEqual([]);
    expect(spy).toHaveBeenCalledWith({ queryKey: inboxKeys.unreadSummary() });
  });
});

describe("onInboxInvalidate", () => {
  it("invalidates the workspace prefix, covering both the main and archived lists", async () => {
    // Every inbox event can move an item across the two lists, so they are
    // always refreshed together (MUL-3736).
    const qc = new QueryClient();
    const spy = vi.spyOn(qc, "invalidateQueries");

    await onInboxInvalidate(qc, wsId);

    expect(spy).toHaveBeenCalledWith({ queryKey: inboxKeys.all(wsId) });
  });

  it("does not reach the account-level summary key", async () => {
    // The summary is keyed ["inbox", "unread-summary"], NOT under the
    // workspace prefix — its own updater owns it.
    const qc = new QueryClient();
    qc.setQueryData(inboxKeys.unreadSummary(), [{ workspace_id: wsId, count: 3 }]);
    const summaryQuery = qc
      .getQueryCache()
      .find({ queryKey: inboxKeys.unreadSummary() });

    await onInboxInvalidate(qc, wsId);

    expect(summaryQuery?.state.isInvalidated).toBe(false);
  });
});

describe("inboxEventChangesSnoozed", () => {
  const snoozedEntry: SnoozedInboxIssue = {
    issue_id: "issue-snoozed",
    item_id: "n-snoozed",
    snoozed_until: "2099-01-01T00:00:00Z",
    snoozed_at: "2026-09-11T00:00:00Z",
    updates: 0,
  };
  const withSnoozed = (entries: SnoozedInboxIssue[] | undefined) => {
    const qc = new QueryClient();
    if (entries) qc.setQueryData(inboxKeys.snoozed(wsId), entries);
    return qc;
  };

  it.each([
    ["inbox:read", { item_id: "n1" }, [snoozedEntry], false],
    ["inbox:batch-read", { count: 0 }, [snoozedEntry], false],
    ["inbox:archived", { issue_id: "issue-other" }, [snoozedEntry], false],
    ["inbox:archived", { issue_id: "issue-snoozed" }, [snoozedEntry], true],
    ["inbox:batch-archived", { issue_id: "issue-other" }, [snoozedEntry], false],
    // No issue named: any entry may be the one.
    ["inbox:deleted", { item_id: "n1" }, [snoozedEntry], true],
    ["inbox:batch-archived", { count: 4 }, [snoozedEntry], true],
    ["inbox:deleted", { item_id: "n1" }, [], false],
    // Not loaded yet: may hold anything.
    ["inbox:archived", { issue_id: "issue-other" }, undefined, true],
    ["inbox:snoozed", { issue_id: "issue-other" }, [], true],
    ["inbox:unsnoozed", { issue_id: "issue-other" }, [], true],
  ] as const)("%s %j with list %j → %s", (type, payload, entries, expected) => {
    const qc = withSnoozed(entries ? [...entries] : undefined);
    expect(inboxEventChangesSnoozed(qc, wsId, type, payload)).toBe(expected);
  });
});

describe("onInboxInvalidate ordering", () => {
  it("cancels the in-flight list request BEFORE invalidating", async () => {
    // Same reason as the summary: a change during the list's first load must
    // not be answered by the request already on the wire. See the MUL-6967
    // regression at the bottom of this file for the end-to-end sequence.
    const qc = new QueryClient();
    const calls: string[] = [];
    vi.spyOn(qc, "cancelQueries").mockImplementation(async () => {
      calls.push("cancel");
    });
    vi.spyOn(qc, "invalidateQueries").mockImplementation(async () => {
      calls.push("invalidate");
    });

    await onInboxInvalidate(qc, wsId);

    expect(calls).toEqual(["cancel", "invalidate"]);
  });
});

describe("onInboxSummaryInvalidate", () => {
  it("invalidates the account-level summary key regardless of active workspace", async () => {
    const qc = new QueryClient();
    const spy = vi.spyOn(qc, "invalidateQueries");

    await onInboxSummaryInvalidate(qc);

    expect(spy).toHaveBeenCalledWith({ queryKey: inboxKeys.unreadSummary() });
  });

  it("cancels an in-flight summary request BEFORE invalidating", async () => {
    // Order is the whole point. TanStack skips its own cancel on a first fetch
    // (`Query.fetch` guards it on `state.data !== undefined`) and hands back
    // the request already on the wire, whose success then clears
    // `isInvalidated` — so invalidating without cancelling first can be
    // answered by a pre-change response and never asked again (MUL-6967).
    const qc = new QueryClient();
    const calls: string[] = [];
    vi.spyOn(qc, "cancelQueries").mockImplementation(async () => {
      calls.push("cancel");
    });
    vi.spyOn(qc, "invalidateQueries").mockImplementation(async () => {
      calls.push("invalidate");
    });

    await onInboxSummaryInvalidate(qc);

    expect(calls).toEqual(["cancel", "invalidate"]);
  });

  it("cancels only the summary key, never a workspace inbox list", async () => {
    // A list request in flight for the active workspace must survive: the
    // cancel is aimed at the account-level summary alone.
    const qc = new QueryClient();
    const cancel = vi.spyOn(qc, "cancelQueries");
    qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), [makeItem("i1", "issue-a")]);

    await onInboxSummaryInvalidate(qc);

    expect(cancel).toHaveBeenCalledWith({ queryKey: inboxKeys.unreadSummary() });
    expect(cancel).not.toHaveBeenCalledWith({ queryKey: inboxKeys.list(wsId) });
    // The list cache entry is untouched (different key); only the summary
    // query is marked stale.
    expect(qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId))?.[0]?.id).toBe("i1");
  });
});

describe("scheduleInboxRefresh (MUL-12320)", () => {
  beforeEach(() => void vi.useFakeTimers());
  afterEach(() => void vi.useRealTimers());

  /** A client with every inbox query of both workspaces mounted. */
  function mountClient() {
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
    const requests: string[] = [];
    const keys = {
      list: inboxKeys.list(wsId),
      snoozed: inboxKeys.snoozed(wsId),
      otherList: inboxKeys.list("ws-2"),
      otherSnoozed: inboxKeys.snoozed("ws-2"),
      summary: inboxKeys.unreadSummary(),
    };
    for (const [name, queryKey] of Object.entries(keys)) {
      qc.setQueryData(queryKey, []);
      new QueryObserver(qc, {
        queryKey,
        queryFn: async () => {
          requests.push(name);
          return [];
        },
      }).subscribe(() => {});
    }
    return { qc, requests };
  }
  const elapse = () => vi.advanceTimersByTimeAsync(INBOX_REFRESH_DEBOUNCE_MS);

  it.each([
    ["after", [true, false]],
    ["before", [false, true]],
  ])("keeps the snoozed list when a request without it comes %s", async (_name, order) => {
    const { qc, requests } = mountClient();
    for (const snoozed of order) scheduleInboxRefresh(qc, wsId, { snoozed });
    await elapse();
    expect(requests.sort()).toEqual(["list", "snoozed", "summary"]);

    // The next round starts over: the snoozed list is not carried into it.
    requests.length = 0;
    scheduleInboxRefresh(qc, wsId);
    await elapse();
    expect(requests.sort()).toEqual(["list", "summary"]);
  });

  it("refreshes each workspace it was asked for, and the summary once", async () => {
    const { qc, requests } = mountClient();
    scheduleInboxRefresh(qc, wsId, { snoozed: true });
    scheduleInboxRefresh(qc, "ws-2");
    await elapse();
    expect(requests.sort()).toEqual(["list", "otherList", "snoozed", "summary"]);
  });

  it("refreshes only the summary without a workspace", async () => {
    const { qc, requests } = mountClient();
    scheduleInboxRefresh(qc, null);
    await elapse();
    expect(requests).toEqual(["summary"]);
  });

  it("keeps query clients apart", async () => {
    const a = mountClient();
    const b = mountClient();
    scheduleInboxRefresh(a.qc, wsId, { snoozed: true });
    scheduleInboxRefresh(b.qc, "ws-2");
    await elapse();
    expect(a.requests.sort()).toEqual(["list", "snoozed", "summary"]);
    expect(b.requests.sort()).toEqual(["otherList", "summary"]);
  });

  it("marks what is due as stale before it refetches", () => {
    const { qc, requests } = mountClient();
    scheduleInboxRefresh(qc, wsId);
    const stale = (key: readonly unknown[]) => qc.getQueryState(key)?.isInvalidated;
    expect(stale(inboxKeys.list(wsId))).toBe(true);
    expect(stale(inboxKeys.unreadSummary())).toBe(true);
    expect(stale(inboxKeys.snoozed(wsId))).toBe(false);
    expect(requests).toEqual([]);
  });
});

describe("onInboxIssueStatusChanged", () => {
  it("updates issue_status only for items referencing the issue", () => {
    const qc = new QueryClient();
    const items = [
      makeItem("i1", "issue-a", { issue_status: "todo" }),
      makeItem("i2", "issue-b", { issue_status: "todo" }),
    ];
    qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), items);

    onInboxIssueStatusChanged(qc, wsId, "issue-a", "done");

    const after = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId));
    expect(after?.find((i) => i.id === "i1")?.issue_status).toBe("done");
    expect(after?.find((i) => i.id === "i2")?.issue_status).toBe("todo");
  });

  it("patches archived rows too, which render the same status icon", () => {
    const qc = new QueryClient();
    qc.setQueryData<InboxItem[]>(inboxKeys.archived(wsId), [
      makeItem("a1", "issue-a", { archived: true, issue_status: "todo" }),
    ]);

    onInboxIssueStatusChanged(qc, wsId, "issue-a", "done");

    expect(
      qc.getQueryData<InboxItem[]>(inboxKeys.archived(wsId))?.[0]?.issue_status,
    ).toBe("done");
  });
});

describe("patchInboxIssueProjection", () => {
  it("patches priority in both active and archived issue rows", () => {
    const qc = new QueryClient();
    qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), [
      makeItem("i1", "issue-a", { issue_priority: "low" }),
      makeItem("i2", "issue-b", { issue_priority: "low" }),
    ]);
    qc.setQueryData<InboxItem[]>(inboxKeys.archived(wsId), [
      makeItem("a1", "issue-a", {
        archived: true,
        issue_priority: "low",
      }),
    ]);

    patchInboxIssueProjection(qc, wsId, "issue-a", { priority: "urgent" });

    expect(
      qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId))?.map((item) =>
        item.issue_priority,
      ),
    ).toEqual(["urgent", "low"]);
    expect(
      qc.getQueryData<InboxItem[]>(inboxKeys.archived(wsId))?.[0]
        ?.issue_priority,
    ).toBe("urgent");
  });

  it("does not manufacture priority capability for legacy Inbox rows", () => {
    const qc = new QueryClient();
    qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), [
      makeItem("legacy", "issue-a"),
    ]);

    patchInboxIssueProjection(qc, wsId, "issue-a", { priority: "urgent" });

    expect(
      qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId))?.[0],
    ).not.toHaveProperty("issue_priority");
  });
});

// The hook-level reproduction lives in use-realtime-sync-inbox.test.tsx.
// These cases cover the partial writers and both list keys, including an
// update to an issue absent from the cached list (setQueryData's no-op trap).
describe.each([
  ["main", inboxKeys.list(wsId)],
  ["archived", inboxKeys.archived(wsId)],
] as const)("partial updates to an invalidated %s inbox", (view, queryKey) => {
  it.each([
    ["status", (qc: QueryClient) => onInboxIssueStatusChanged(qc, wsId, "issue-a", "done")],
    ["priority", (qc: QueryClient) => patchInboxIssueProjection(qc, wsId, "issue-a", { priority: "high" })],
    ["unrelated issue", (qc: QueryClient) => onInboxIssueStatusChanged(qc, wsId, "other-issue", "done")],
    ["deletion", (qc: QueryClient) => onInboxIssueDeleted(qc, wsId, "issue-a")],
  ] as const)("preserves the pending refresh after %s", async (_label, update) => {
    const qc = new QueryClient();
    qc.setQueryData(queryKey, [
      makeItem("i1", "issue-a", {
        issue_priority: "low",
        archived: view === "archived",
      }),
    ]);
    try {
      await onInboxInvalidate(qc, wsId);
      await update(qc);
      expect(qc.getQueryState(queryKey)?.isInvalidated).toBe(true);
    } finally {
      qc.clear();
    }
  });
});

it("does not refetch fresh lists for issue projection changes", async () => {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
  const queryFn = vi.fn(async () => [makeItem("i1", "issue-a")]);
  const options = { queryKey: inboxKeys.list(wsId), queryFn };
  await qc.fetchQuery(options);
  const observer = new QueryObserver(qc, options);
  const unsubscribe = observer.subscribe(() => {});
  try {
    onInboxIssueStatusChanged(qc, wsId, "issue-a", "done");
    expect(observer.getCurrentResult().data?.[0]?.issue_status).toBe("done");
    expect(queryFn).toHaveBeenCalledTimes(1);
    expect(qc.getQueryState(options.queryKey)?.isInvalidated).toBe(false);
  } finally {
    unsubscribe();
    qc.clear();
  }
});

// The mutation-level regression (the write re-reads what it interrupted) lives
// in issues/mutations.test.tsx.
describe.each([
  ["main", inboxKeys.list(wsId)],
  ["archived", inboxKeys.archived(wsId)],
] as const)("cancelInboxLists on the %s inbox", (_view, queryKey) => {
  it("reports and cancels only a request that is in flight", async () => {
    const qc = new QueryClient();
    const loaded = [makeItem("i1", "issue-a")];
    let release!: (items: InboxItem[]) => void;
    const queryFn = vi
      .fn<() => Promise<InboxItem[]>>()
      .mockResolvedValueOnce(loaded)
      .mockImplementationOnce(
        () => new Promise((resolve) => (release = resolve)),
      );
    try {
      await qc.fetchQuery({ queryKey, queryFn });
      expect(cancelInboxLists(qc, wsId)).toBe(false);

      const refetch = qc.fetchQuery({ queryKey, queryFn });
      expect(cancelInboxLists(qc, wsId)).toBe(true);
      expect(qc.getQueryState(queryKey)?.fetchStatus).toBe("idle");
      release([makeItem("i2", "issue-b"), ...loaded]);
      await expect(refetch).resolves.toEqual(loaded);
      expect(qc.getQueryData(queryKey)).toEqual(loaded);
    } finally {
      qc.clear();
    }
  });
});

// MUL-6967 regression: the inbox list must pick up a change that happens while
// its FIRST load is still in flight. Plain invalidation cannot do that —
// TanStack only cancels an in-flight request on invalidation once the query
// holds data, and otherwise answers the refetch with the request already on
// the wire. That pre-change response then clears `isInvalidated`, and with
// `staleTime: Infinity` nothing asks again, so the list stays behind while the
// badge (whose refresh already cancels first) moves on — "2 unread" over a list
// with nothing unread. The first load is not rare: nothing outside the Inbox
// page observes the list, so on web every visit after the cache is collected
// is a first load again.
describe("inbox list refresh during the first load", () => {
  it.each([
    ["new notification", (qc: QueryClient) => onInboxNew(qc, wsId, makeItem("n2", "issue-b"))],
    ["read / archive event", (qc: QueryClient) => onInboxInvalidate(qc, wsId)],
  ])("re-reads the list after a %s arrives mid-load", async (_label, signal) => {
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    let releaseFirst!: (rows: InboxItem[]) => void;
    const firstResponse = new Promise<InboxItem[]>((resolve) => {
      releaseFirst = resolve;
    });
    let server: InboxItem[] = [makeItem("n1", "issue-a", { read: true })];
    const queryFn = vi
      .fn<() => Promise<InboxItem[]>>()
      .mockImplementationOnce(() => firstResponse)
      .mockImplementation(async () => server);
    const observer = new QueryObserver(qc, { queryKey: inboxKeys.list(wsId), queryFn });
    const unsubscribe = observer.subscribe(() => {});

    try {
      expect(queryFn).toHaveBeenCalledTimes(1);
      // The server changes while the first read is still on the wire...
      server = [makeItem("n2", "issue-b", { read: false }), ...server];
      await signal(qc);
      // ...and only then does the pre-change response land.
      releaseFirst([makeItem("n1", "issue-a", { read: true })]);
      // A new notification re-reads once its window closes.
      await flushCoalescedRefresh(qc, wsId);

      await vi.waitFor(() =>
        expect(qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId))?.map((i) => i.id)).toEqual([
          "n2",
          "n1",
        ]),
      );
      expect(queryFn.mock.calls.length).toBeGreaterThan(1);
    } finally {
      releaseFirst([]);
      unsubscribe();
      qc.clear();
    }
  });
});

// The delete mutations call onInboxIssuesDeleted directly — their WS echo is a
// backstop, not the plan — so it owes the same discipline as the update
// writes: cancel before pruning, and re-read a list whose request the cancel
// interrupted (MUL-7286).
describe("onInboxIssuesDeleted", () => {
  it("removes all inbox items referencing any deleted issue, from both lists", async () => {
    const qc = new QueryClient();
    qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), [
      makeItem("i1", "issue-a"),
      makeItem("i2", "issue-a"),
      makeItem("i3", "issue-b"),
      makeItem("i4", null),
    ]);
    qc.setQueryData<InboxItem[]>(inboxKeys.archived(wsId), [
      makeItem("a1", "issue-a", { archived: true }),
      makeItem("a2", "issue-b", { archived: true }),
    ]);

    await onInboxIssuesDeleted(qc, wsId, ["issue-a", "issue-b"]);

    expect(
      qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId))?.map((i) => i.id),
    ).toEqual(["i4"]);
    expect(
      qc.getQueryData<InboxItem[]>(inboxKeys.archived(wsId))?.map((i) => i.id),
    ).toEqual([]);
  });

  it("is a no-op without ids", async () => {
    const qc = new QueryClient();
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    await onInboxIssuesDeleted(qc, wsId, []);

    expect(invalidate).not.toHaveBeenCalled();
  });

  it("refreshes the unread summary, which the dropped rows can change", async () => {
    const qc = new QueryClient();
    const spy = vi.spyOn(qc, "invalidateQueries");
    qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), [
      makeItem("i1", "issue-a", { read: false }),
    ]);

    await onInboxIssuesDeleted(qc, wsId, ["issue-a"]);

    expect(spy).toHaveBeenCalledWith({ queryKey: inboxKeys.unreadSummary() });
  });

  it("re-reads a list whose request the prune interrupted", async () => {
    // A pre-delete response landing after the prune would resurrect the
    // deleted rows; the cancel drops it, and the interrupted list is owed a
    // re-read whose response no longer contains them.
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    let releaseFirst!: (rows: InboxItem[]) => void;
    const firstResponse = new Promise<InboxItem[]>((resolve) => {
      releaseFirst = resolve;
    });
    const server: InboxItem[] = [makeItem("n2", "issue-c", { read: false })];
    const queryFn = vi
      .fn<() => Promise<InboxItem[]>>()
      .mockImplementationOnce(() => firstResponse)
      .mockImplementation(async () => server);
    const observer = new QueryObserver(qc, { queryKey: inboxKeys.list(wsId), queryFn });
    const unsubscribe = observer.subscribe(() => {});

    try {
      expect(queryFn).toHaveBeenCalledTimes(1);
      expect(qc.getQueryState(inboxKeys.list(wsId))?.fetchStatus).toBe("fetching");

      await onInboxIssuesDeleted(qc, wsId, ["issue-a"]);
      releaseFirst([makeItem("n1", "issue-a", { read: false })]);

      await vi.waitFor(() =>
        expect(qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId))?.map((i) => i.id)).toEqual(["n2"]),
      );
      expect(queryFn.mock.calls.length).toBeGreaterThan(1);
    } finally {
      releaseFirst([]);
      unsubscribe();
      qc.clear();
    }
  });

  it("adds no list request when none was interrupted", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    const queryFn = vi.fn(async () => [makeItem("i1", "issue-a")]);
    const options = { queryKey: inboxKeys.list(wsId), queryFn };
    await qc.fetchQuery(options);
    const observer = new QueryObserver(qc, options);
    const unsubscribe = observer.subscribe(() => {});
    const invalidate = vi.spyOn(qc, "invalidateQueries");

    try {
      await onInboxIssuesDeleted(qc, wsId, ["issue-a"]);

      expect(qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId))?.map((i) => i.id)).toEqual([]);
      expect(queryFn).toHaveBeenCalledTimes(1);
      expect(invalidate).not.toHaveBeenCalledWith({ queryKey: inboxKeys.all(wsId) });
    } finally {
      unsubscribe();
      qc.clear();
    }
  });
});

describe("onInboxQuestionClosed", () => {
  it("keeps my dismissal read when its broadcast arrives before the inbox loads", async () => {
    const qc = new QueryClient();
    const key = inboxKeys.list(wsId);
    const card = makeItem("card", "issue-a", {
      type: "agent_question", read: false, details: { comment_id: "question" },
    });
    onInboxQuestionClosed(qc, wsId, "issue-a", "question", "dismissedByMe");
    onInboxQuestionClosed(qc, wsId, "issue-a", "question", "dismissed");
    await qc.fetchQuery({ queryKey: key, queryFn: async () => [card] });
    expect(qc.getQueryData(key)).toEqual([{ ...card, type: "question_follow_up", read: true }]);
    qc.clear();
  });

  it("keeps a fresh unread count for another issue when its list snapshot arrives later", async () => {
    const qc = new QueryClient();
    const question = makeItem("card", "issue-a", {
      type: "agent_question", details: { comment_id: "question" },
    });
    qc.setQueryData(inboxKeys.list(wsId), [question]);
    onInboxQuestionClosed(qc, wsId, "issue-a", "question");
    // The first post-write list already confirms the question is gone.
    await qc.fetchQuery({ queryKey: inboxKeys.list(wsId), queryFn: async () => [] });
    // A different issue gets an unread notification. Summary refreshes first.
    const summary = [{ workspace_id: wsId, count: 1 }];
    await qc.fetchQuery({ queryKey: inboxKeys.unreadSummary(), queryFn: async () => summary });
    await qc.fetchQuery({
      queryKey: inboxKeys.list(wsId),
      queryFn: async () => [makeItem("mention", "issue-b")],
    });
    expect(qc.getQueryData(inboxKeys.unreadSummary())).toEqual(summary);
    qc.clear();
  });

  it("archives only the matching agent_question row and updates the unread summary delta", () => {
    const qc = new QueryClient();
    qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), [
      makeItem("q1", "issue-a", {
        type: "agent_question",
        severity: "action_required",
        read: false,
        details: { comment_id: "c-q1" },
      }),
      makeItem("q2", "issue-a", {
        type: "agent_question",
        severity: "action_required",
        read: true,
        created_at: "2024-12-31T00:00:00Z",
        details: { comment_id: "c-q2" },
      }),
      makeItem("other", "issue-b", {
        type: "agent_question",
        severity: "action_required",
        read: false,
        details: { comment_id: "c-other" },
      }),
    ]);
    qc.setQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary(), [
      { workspace_id: wsId, count: 2 },
    ]);

    expect(onInboxQuestionClosed(qc, wsId, "issue-a", "c-q1")).toBe(true);

    const after = qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId))!;
    expect(after.find((i) => i.id === "q1")?.archived).toBe(true);
    expect(after.find((i) => i.id === "q2")?.archived).toBe(false);
    expect(after.find((i) => i.id === "other")?.archived).toBe(false);
    expect(qc.getQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary())).toEqual([
      { workspace_id: wsId, count: 1 },
    ]);
    // Re-running on an already archived question is a no-op.
    expect(onInboxQuestionClosed(qc, wsId, "issue-a", "c-q1")).toBe(false);
    expect(isInboxReadFresh(qc, wsId)).toBe(true);
    expect(isAnyInboxReadFresh(qc)).toBe(true);
    qc.clear();
  });

  it("keeps a closed question retired across subsequent stale list refetches", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    const staleList = [
      makeItem("q1", "issue-a", {
        type: "agent_question",
        severity: "action_required",
        read: false,
        details: { comment_id: "c-q1" },
      }),
      makeItem("other", "issue-b", {
        type: "new_comment",
        read: false,
      }),
    ];
    const staleSummary: InboxWorkspaceUnread[] = [{ workspace_id: wsId, count: 2 }];
    const fetchStaleList = vi.fn(async () => staleList);
    qc.setQueryData<InboxItem[]>(inboxKeys.list(wsId), staleList);
    qc.setQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary(), staleSummary);

    onInboxQuestionClosed(qc, wsId, "issue-a", "c-q1");

    await qc.fetchQuery({ queryKey: inboxKeys.list(wsId), queryFn: fetchStaleList, staleTime: 0 });

    expect(fetchStaleList).toHaveBeenCalledTimes(1);
    expect(qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId))?.find((i) => i.id === "q1")?.archived).toBe(true);
    expect(qc.getQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary())).toEqual([
      { workspace_id: wsId, count: 1 },
    ]);

    await qc.fetchQuery({ queryKey: inboxKeys.list(wsId), queryFn: fetchStaleList, staleTime: 0 });

    expect(fetchStaleList).toHaveBeenCalledTimes(2);
    expect(qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId))?.find((i) => i.id === "q1")?.archived).toBe(true);
    expect(qc.getQueryData<InboxWorkspaceUnread[]>(inboxKeys.unreadSummary())).toEqual([
      { workspace_id: wsId, count: 1 },
    ]);

    // Reopening lifts the guard so a subsequent refetch brings the reminder back active.
    onInboxQuestionReopened(qc, wsId, "issue-a", "c-q1");
    await qc.fetchQuery({ queryKey: inboxKeys.list(wsId), queryFn: fetchStaleList, staleTime: 0 });
    expect(fetchStaleList).toHaveBeenCalledTimes(3);
    expect(qc.getQueryData<InboxItem[]>(inboxKeys.list(wsId))?.find((i) => i.id === "q1")?.archived).toBe(false);
    qc.clear();
  });
});

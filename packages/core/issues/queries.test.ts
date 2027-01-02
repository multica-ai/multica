// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from "vitest";
import { QueryClient, QueryObserver } from "@tanstack/react-query";

import { setApiInstance } from "../api";
import { ApiError, type ApiClient } from "../api/client";
import { createQueryClient } from "../query-client";
import type {
  Issue,
  IssueEnvironment,
  IssueEnvironmentActionRecord,
  IssueEnvironmentsResponse,
  IssueTableRowsRequest,
  IssueTableRowsResponse,
  ListIssuesCache,
  ListIssuesParams,
  ListIssuesResponse,
} from "../types";
import { pruneDeletedIssueFromListCaches } from "./delete-cache";
import {
  CHILDREN_BY_PARENTS_CHUNK_SIZE,
  ISSUE_PAGE_SIZE,
  PROJECT_GANTT_MAX_ISSUES,
  PROJECT_GANTT_PAGE_LIMIT,
  childrenByParentsOptions,
  childIssuesOptions,
  refreshStageOrder,
  stageOrderOptions,
  issueDuplicatesOptions,
  fetchIssueByRef,
  flattenIssueBuckets,
  issueEnvironmentsOptions,
  issueIdentifierOptions,
  issueKeys,
  issueListOptions,
  issueTableRowPageOptions,
  issueTasksOptions,
  issueTimelineOptions,
  prefetchIssuePage,
  projectGanttIssuesOptions,
  sidebarIssuesOptions,
  sourceContextPreviewOptions,
} from "./queries";
import { onIssueUpdated } from "./ws-updaters";

const WS_ID = "ws-1";
const PROJECT_ID = "project-1";

describe("sourceContextPreviewOptions", () => {
  it("isolates preview cache entries by workspace", () => {
    expect(sourceContextPreviewOptions("ws-1", "comment-1").queryKey).toEqual([
      "source-context",
      "preview",
      "ws-1",
      "comment-1",
    ]);
    expect(sourceContextPreviewOptions("ws-2", "comment-1").queryKey).not.toEqual(
      sourceContextPreviewOptions("ws-1", "comment-1").queryKey,
    );
  });
});

function makeIssue(idx: number, overrides: Partial<Issue> = {}): Issue {
  return {
    id: `issue-${idx}`,
    workspace_id: WS_ID,
    number: idx,
    identifier: `MUL-${idx}`,
    title: `Issue ${idx}`,
    description: null,
    status: "todo",
    priority: "none",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "user-1",
    parent_issue_id: null,
    project_id: PROJECT_ID,
    position: idx,
    stage: null,
    start_date: "2026-05-01T00:00:00Z",
    due_date: null,
    labels: [],
    metadata: {},
  properties: {},
    created_at: "2025-01-01T00:00:00Z",
    updated_at: "2025-01-01T00:00:00Z",
    ...overrides,
  };
}

// Type-only shim — only the methods the queries.ts code path under test calls.
function installFakeApi(listIssues: (params?: ListIssuesParams) => Promise<ListIssuesResponse>) {
  setApiInstance({ listIssues } as unknown as ApiClient);
}

function installFakeChildrenApi(
  listChildrenByParents: (parentIds: string[]) => Promise<{ issues: Issue[] }>,
) {
  setApiInstance({ listChildrenByParents } as unknown as ApiClient);
}

function installFakeChildApi(
  listChildIssues: (parentId: string) => Promise<{ issues: Issue[] }>,
) {
  setApiInstance({ listChildIssues } as unknown as ApiClient);
}

function installFakeIssueApi(
  getIssue: (id: string, options?: { signal?: AbortSignal }) => Promise<Issue>,
) {
  setApiInstance({ getIssue } as unknown as ApiClient);
}

describe("childIssuesOptions", () => {
  it("reuses the list when the parent is opened again and refetches it once invalidated", async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    const parentId = "parent-1";
    const oldChild = makeIssue(1, { parent_issue_id: parentId });
    const newChild = makeIssue(2, { parent_issue_id: parentId });
    const listChildIssues = vi.fn().mockResolvedValue({ issues: [oldChild] });
    installFakeChildApi(listChildIssues);
    const open = () => {
      const observer = new QueryObserver(qc, childIssuesOptions(WS_ID, parentId));
      return { observer, close: observer.subscribe(() => {}) };
    };

    const first = open();
    await vi.waitFor(() => expect(first.observer.getCurrentResult().data).toEqual([oldChild]));
    first.close();

    const second = open();
    expect(second.observer.getCurrentResult()).toMatchObject({ data: [oldChild], isFetching: false, isStale: false });
    expect(listChildIssues).toHaveBeenCalledTimes(1);
    second.close();

    listChildIssues.mockResolvedValue({ issues: [oldChild, newChild] });
    await qc.invalidateQueries({ queryKey: issueKeys.all(WS_ID) });
    expect(listChildIssues).toHaveBeenCalledTimes(1);

    const third = open();
    await vi.waitFor(() => expect(third.observer.getCurrentResult().data).toEqual([oldChild, newChild]));
    expect(listChildIssues).toHaveBeenCalledTimes(2);

    third.close();
    qc.clear();
  });

  it("does not refetch or flip isFetching when a secondary observer mounts alongside a live observer (MUL-11438)", async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    const parentId = "parent-1";
    const listChildIssues = vi.fn().mockResolvedValue({ issues: [] });
    installFakeChildApi(listChildIssues);

    // First active observer (e.g. IssueDetail) fetches once on mount.
    const primary = new QueryObserver(qc, childIssuesOptions(WS_ID, parentId));
    const unsubPrimary = primary.subscribe(() => {});
    await vi.waitFor(() => {
      expect(listChildIssues).toHaveBeenCalledTimes(1);
      expect(primary.getCurrentResult().isFetching).toBe(false);
    });

    // Secondary observer (e.g. header ⋯ menu) mounts while primary is live:
    // must reuse the live result without firing a second request or flipping isFetching.
    const secondary = new QueryObserver(qc, childIssuesOptions(WS_ID, parentId));
    const unsubSecondary = secondary.subscribe(() => {});
    expect(listChildIssues).toHaveBeenCalledTimes(1);
    expect(primary.getCurrentResult().isFetching).toBe(false);
    expect(secondary.getCurrentResult().isFetching).toBe(false);

    unsubSecondary();
    unsubPrimary();
    qc.clear();
  });

  it("retries when a secondary observer mounts after a failed background refresh (MUL-11438)", async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    const parentId = "parent-1";
    const newChild = makeIssue(1, { parent_issue_id: parentId });
    const listChildIssues = vi
      .fn()
      .mockResolvedValueOnce({ issues: [] })
      .mockRejectedValueOnce(new Error("503 Service Unavailable"))
      .mockResolvedValueOnce({ issues: [newChild] });
    installFakeChildApi(listChildIssues);

    // Primary observer loads initial empty list.
    const primary = new QueryObserver(qc, childIssuesOptions(WS_ID, parentId));
    const unsubPrimary = primary.subscribe(() => {});
    await vi.waitFor(() => {
      expect(listChildIssues).toHaveBeenCalledTimes(1);
      expect(primary.getCurrentResult().data).toEqual([]);
    });

    // Background refresh fails with 503, leaving cached data invalidated/errored.
    await qc.invalidateQueries({ queryKey: issueKeys.children(WS_ID, parentId) });
    await vi.waitFor(() => {
      expect(listChildIssues).toHaveBeenCalledTimes(2);
      expect(primary.getCurrentResult().isError).toBe(true);
    });

    // Reopening a secondary observer (e.g. header ⋯ menu) retries and heals the list.
    const secondary = new QueryObserver(qc, childIssuesOptions(WS_ID, parentId));
    const unsubSecondary = secondary.subscribe(() => {});
    await vi.waitFor(() => {
      expect(listChildIssues).toHaveBeenCalledTimes(3);
      expect(primary.getCurrentResult().data).toEqual([newChild]);
      expect(secondary.getCurrentResult().data).toEqual([newChild]);
      expect(secondary.getCurrentResult().isError).toBe(false);
    });

    unsubSecondary();
    unsubPrimary();
    qc.clear();
  });
});

describe("issueDuplicatesOptions", () => {
  it("reuses the cached relation on remount and refetches only once invalidated", async () => {
    const qc = createQueryClient();
    const listIssueDuplicates = vi.fn().mockResolvedValue({ duplicate_of: null, duplicates: [] });
    setApiInstance({ listIssueDuplicates } as unknown as ApiClient);
    const open = () => new QueryObserver(qc, issueDuplicatesOptions(WS_ID, "issue-1")).subscribe(() => {});
    const settled = () =>
      vi.waitFor(() => expect(qc.isFetching({ queryKey: issueKeys.duplicates(WS_ID, "issue-1") })).toBe(0));

    const closeFirstVisit = open();
    await settled();
    closeFirstVisit();
    // Switching back to an issue, and the sidebar mounting beside the page.
    const closePage = open();
    const closeSidebar = open();
    await settled();
    expect(listIssueDuplicates).toHaveBeenCalledTimes(1);
    closeSidebar();
    closePage();

    // A workspace switch or reconnect invalidates while nothing is mounted.
    await qc.invalidateQueries({ queryKey: issueKeys.all(WS_ID) });
    expect(listIssueDuplicates).toHaveBeenCalledTimes(1);
    const close = open();
    await vi.waitFor(() => expect(listIssueDuplicates).toHaveBeenCalledTimes(2));

    close();
    qc.clear();
  });
});

describe("issueTableRowPageOptions", () => {
  // Reproduces the "count correct, issue missing until page refresh" bug: a row
  // page gets invalidated while its dynamic useQueries observer is detached, then
  // the observer reattaches. Under the global `staleTime: Infinity` default the
  // page is stale only because it is invalidated, so the reattaching observer
  // MUST refetch it. `refetchOnMount: false` used to suppress that refetch and
  // strand the row stale; `retryOnMount: false` does not.
  const request: IssueTableRowsRequest = {
    query: {
      scope: { kind: "workspace" },
      filters: {},
      sort: { field: "position", direction: "asc" },
    },
    group: { kind: "status" },
    group_key: "todo",
    hierarchy: { enabled: false },
    parent_id: null,
    page: { limit: 50, cursor: null },
  };

  function makeRowsResponse(issues: Issue[]): IssueTableRowsResponse {
    return {
      query_fingerprint: "fp",
      group_key: "todo",
      parent_id: null,
      total: issues.length,
      rows: issues.map((issue) => ({ issue, direct_child_count: 0 })),
      branch_total: issues.length,
      next_cursor: null,
    };
  }

  function rowIssueIds(response: IssueTableRowsResponse | undefined): string[] {
    return response?.rows.map((row) => row.issue.id) ?? [];
  }

  function installFakeTableRowsApi(
    listIssueTableRows: (
      params: IssueTableRowsRequest,
    ) => Promise<IssueTableRowsResponse>,
  ) {
    setApiInstance({ listIssueTableRows } as unknown as ApiClient);
  }

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("refetches an invalidated page when its observer reattaches", async () => {
    // Global default: server state stays fresh until explicitly invalidated.
    const qc = new QueryClient({
      defaultOptions: { queries: { staleTime: Infinity } },
    });
    const listIssueTableRows = vi
      .fn<
        (params: IssueTableRowsRequest) => Promise<IssueTableRowsResponse>
      >()
      // Head snapshot, then the post-move snapshot that includes the new issue.
      .mockResolvedValueOnce(makeRowsResponse([makeIssue(1)]))
      .mockResolvedValueOnce(makeRowsResponse([makeIssue(1), makeIssue(2)]));
    installFakeTableRowsApi(listIssueTableRows);

    const options = issueTableRowPageOptions(WS_ID, request);

    const observer1 = new QueryObserver(qc, options);
    const unsubscribe1 = observer1.subscribe(() => {});
    await vi.waitFor(() => {
      expect(listIssueTableRows).toHaveBeenCalledTimes(1);
      expect(rowIssueIds(observer1.getCurrentResult().data)).toEqual([
        "issue-1",
      ]);
    });

    // Observer detaches (sibling branch left the viewport), then the row page is
    // invalidated while no observer is active — it only gets marked stale.
    unsubscribe1();
    await qc.invalidateQueries({ queryKey: options.queryKey });
    const cached = qc.getQueryState(options.queryKey);
    expect(cached?.isInvalidated).toBe(true);
    expect(cached?.fetchStatus).toBe("idle");

    // Observer reattaches: the invalidated page must refetch and pick up issue-2.
    const observer2 = new QueryObserver(qc, options);
    const unsubscribe2 = observer2.subscribe(() => {});
    await vi.waitFor(() => {
      expect(listIssueTableRows).toHaveBeenCalledTimes(2);
      expect(rowIssueIds(observer2.getCurrentResult().data)).toEqual([
        "issue-1",
        "issue-2",
      ]);
    });

    unsubscribe2();
    qc.clear();
  });

  it("keeps an errored page errored on reattach (no auto-retry)", async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { staleTime: Infinity } },
    });
    const listIssueTableRows = vi
      .fn<
        (params: IssueTableRowsRequest) => Promise<IssueTableRowsResponse>
      >()
      .mockRejectedValue(new Error("boom"));
    installFakeTableRowsApi(listIssueTableRows);

    const options = issueTableRowPageOptions(WS_ID, request);

    const observer1 = new QueryObserver(qc, options);
    const unsubscribe1 = observer1.subscribe(() => {});
    await vi.waitFor(() => {
      expect(observer1.getCurrentResult().status).toBe("error");
    });
    expect(listIssueTableRows).toHaveBeenCalledTimes(1);
    unsubscribe1();

    // Reattaching an errored page stays idle — `retryOnMount: false` blocks the
    // automatic retry; only an explicit Retry re-runs it. The fetch decision is
    // synchronous, so the observer never enters `fetching`.
    const observer2 = new QueryObserver(qc, options);
    const unsubscribe2 = observer2.subscribe(() => {});
    expect(observer2.getCurrentResult().status).toBe("error");
    expect(observer2.getCurrentResult().fetchStatus).toBe("idle");
    expect(listIssueTableRows).toHaveBeenCalledTimes(1);

    unsubscribe2();
    qc.clear();
  });

  it("does not auto-retry a background-refetch error on a page that still has data", async () => {
    // The tricky case: a page loads OK, then an invalidation-triggered background
    // refetch fails. TanStack flags such a page `isInvalidated: true` (see its
    // "error" reducer), so it is stale AND errored while keeping the old data. A
    // plain `refetchOnMount: true` would re-fire the failing request on every
    // observer reattach; `retryOnMount: false` alone does NOT cover this path
    // because it only guards no-data first-load errors. The `refetchOnMount`
    // status guard is what keeps the errored page stable until an explicit Retry.
    const qc = new QueryClient({
      defaultOptions: { queries: { staleTime: Infinity } },
    });
    const listIssueTableRows = vi
      .fn<
        (params: IssueTableRowsRequest) => Promise<IssueTableRowsResponse>
      >()
      .mockResolvedValueOnce(makeRowsResponse([makeIssue(1)])) // initial load
      .mockRejectedValueOnce(new Error("refetch failed")) // background refetch
      .mockResolvedValueOnce(makeRowsResponse([makeIssue(1), makeIssue(2)])); // explicit Retry
    installFakeTableRowsApi(listIssueTableRows);

    const options = issueTableRowPageOptions(WS_ID, request);

    const observer1 = new QueryObserver(qc, options);
    const unsubscribe1 = observer1.subscribe(() => {});
    await vi.waitFor(() => {
      expect(observer1.getCurrentResult().status).toBe("success");
      expect(rowIssueIds(observer1.getCurrentResult().data)).toEqual([
        "issue-1",
      ]);
    });

    // Invalidate while the observer is active: the background refetch fires and
    // fails, leaving the page errored-with-data and flagged invalidated.
    void qc.invalidateQueries({ queryKey: options.queryKey }).catch(() => {});
    await vi.waitFor(() => {
      expect(observer1.getCurrentResult().status).toBe("error");
    });
    expect(listIssueTableRows).toHaveBeenCalledTimes(2);
    expect(rowIssueIds(observer1.getCurrentResult().data)).toEqual(["issue-1"]);
    expect(qc.getQueryState(options.queryKey)?.isInvalidated).toBe(true);

    // Detach + reattach must NOT re-fire the failing request.
    unsubscribe1();
    const observer2 = new QueryObserver(qc, options);
    const unsubscribe2 = observer2.subscribe(() => {});
    expect(observer2.getCurrentResult().status).toBe("error");
    expect(observer2.getCurrentResult().fetchStatus).toBe("idle");
    expect(listIssueTableRows).toHaveBeenCalledTimes(2);

    // Only an explicit Retry re-runs it — and then the fresh page renders.
    await observer2.refetch();
    expect(listIssueTableRows).toHaveBeenCalledTimes(3);
    expect(rowIssueIds(observer2.getCurrentResult().data)).toEqual([
      "issue-1",
      "issue-2",
    ]);

    unsubscribe2();
    qc.clear();
  });
});

describe("issueListOptions", () => {
  const todoIssue = makeIssue(1, { status: "todo", status_category: "unstarted" });
  const startedIssue = makeIssue(2, { status: "in_progress", status_category: "started" });
  const doneIssue = makeIssue(3, { status: "done", status_category: "done" });
  // A custom status the server did not resolve to a category.
  const customIssue = makeIssue(4, { status: "qa" });

  let qc: QueryClient;
  let listIssues: Mock<(params?: ListIssuesParams) => Promise<ListIssuesResponse>>;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    // Like the real client, the fake ignores `status_category`: every call
    // returns the same first page.
    listIssues = vi.fn<(params?: ListIssuesParams) => Promise<ListIssuesResponse>>().mockResolvedValue({
      issues: [todoIssue, startedIssue, doneIssue, customIssue],
      total: 120,
    });
    installFakeApi(listIssues);
  });

  afterEach(() => {
    qc.clear();
  });

  async function fetchList() {
    const options = issueListOptions(WS_ID);
    await qc.fetchQuery(options);
    return () => qc.getQueryData<ListIssuesCache>(options.queryKey)!;
  }

  it("sends one list request per fetch", async () => {
    await fetchList();

    expect(listIssues).toHaveBeenCalledTimes(1);
    expect(listIssues).toHaveBeenCalledWith({ limit: ISSUE_PAGE_SIZE, offset: 0 });
  });

  it("puts each issue in its own category's bucket only", async () => {
    const cache = (await fetchList())();

    expect(cache.byStatus).toEqual({
      unstarted: { issues: [todoIssue, customIssue], total: 2 },
      started: { issues: [startedIssue], total: 1 },
      done: { issues: [doneIssue], total: 1 },
      closed: { issues: [], total: 0 },
    });
    expect(flattenIssueBuckets(cache).map((issue) => issue.id)).toEqual([
      todoIssue.id,
      customIssue.id,
      startedIssue.id,
      doneIssue.id,
    ]);
  });

  it("drops a deleted issue from every bucket", async () => {
    const readCache = await fetchList();

    pruneDeletedIssueFromListCaches(qc, WS_ID, todoIssue.id);

    expect(flattenIssueBuckets(readCache()).map((issue) => issue.id)).not.toContain(todoIssue.id);
  });

  it("keeps only the updated copy of an issue moved to done", async () => {
    const readCache = await fetchList();

    onIssueUpdated(
      qc,
      WS_ID,
      { id: todoIssue.id, status: "done", status_category: "done" },
      { statusChanged: true },
    );

    const copies = flattenIssueBuckets(readCache()).filter((issue) => issue.id === todoIssue.id);
    expect(copies).toEqual([{ ...todoIssue, status: "done", status_category: "done" }]);
  });
});

describe("projectGanttIssuesOptions", () => {
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
  });

  afterEach(() => {
    qc.clear();
    vi.restoreAllMocks();
  });

  it("returns the first page directly when it fits under PROJECT_GANTT_PAGE_LIMIT", async () => {
    const listIssues = vi
      .fn<(params?: ListIssuesParams) => Promise<ListIssuesResponse>>()
      .mockResolvedValue({
        issues: [makeIssue(1), makeIssue(2)],
        total: 2,
      });
    installFakeApi(listIssues);

    const data = await qc.fetchQuery(projectGanttIssuesOptions(WS_ID, PROJECT_ID));

    expect(listIssues).toHaveBeenCalledTimes(1);
    expect(listIssues).toHaveBeenCalledWith({
      project_id: PROJECT_ID,
      scheduled: true,
      limit: PROJECT_GANTT_PAGE_LIMIT,
      offset: 0,
    });
    expect(data).toHaveLength(2);
  });

  it("loops through pages until total is satisfied (no silent truncation)", async () => {
    const total = PROJECT_GANTT_PAGE_LIMIT + 7;
    const firstPage = Array.from({ length: PROJECT_GANTT_PAGE_LIMIT }, (_, i) =>
      makeIssue(i),
    );
    const secondPage = Array.from({ length: 7 }, (_, i) =>
      makeIssue(PROJECT_GANTT_PAGE_LIMIT + i),
    );

    const listIssues = vi
      .fn<(params?: ListIssuesParams) => Promise<ListIssuesResponse>>()
      .mockImplementation(async (params) => {
        if (!params) throw new Error("expected params");
        const offset = params.offset ?? 0;
        if (offset === 0)
          return { issues: firstPage, total };
        if (offset === PROJECT_GANTT_PAGE_LIMIT)
          return { issues: secondPage, total };
        throw new Error(`unexpected offset ${offset}`);
      });
    installFakeApi(listIssues);

    const data = await qc.fetchQuery(projectGanttIssuesOptions(WS_ID, PROJECT_ID));

    expect(listIssues).toHaveBeenCalledTimes(2);
    expect(data).toHaveLength(total);
  });

  it("loads every page when the server caps the page size at 100 (#9572)", async () => {
    // The server clamps `limit` to 100 regardless of what the client asks for.
    const SERVER_PAGE_CAP = 100;
    const total = 334;
    const all = Array.from({ length: total }, (_, i) => makeIssue(i));
    const listIssues = vi
      .fn<(params?: ListIssuesParams) => Promise<ListIssuesResponse>>()
      .mockImplementation(async (params) => {
        const offset = params?.offset ?? 0;
        const limit = Math.min(params?.limit ?? SERVER_PAGE_CAP, SERVER_PAGE_CAP);
        return { issues: all.slice(offset, offset + limit), total };
      });
    installFakeApi(listIssues);

    const data = await qc.fetchQuery(projectGanttIssuesOptions(WS_ID, PROJECT_ID));

    expect(data).toHaveLength(total);
    expect(listIssues.mock.calls.map(([p]) => p?.offset)).toEqual([0, 100, 200, 300]);
  });

  it("stops looping when the server reports a smaller-than-limit page (safety net for total drift)", async () => {
    // Server says `total` is huge but only ever returns short pages — the
    // loop must terminate on the first short page to avoid an infinite fetch.
    const listIssues = vi
      .fn<(params?: ListIssuesParams) => Promise<ListIssuesResponse>>()
      .mockResolvedValue({
        issues: [makeIssue(1)],
        total: PROJECT_GANTT_MAX_ISSUES,
      });
    installFakeApi(listIssues);

    const data = await qc.fetchQuery(projectGanttIssuesOptions(WS_ID, PROJECT_ID));

    expect(listIssues).toHaveBeenCalledTimes(1);
    expect(data).toHaveLength(1);
  });

  it("uses the project-scoped Gantt cache key", () => {
    const options = projectGanttIssuesOptions(WS_ID, PROJECT_ID);
    expect(options.queryKey).toEqual(issueKeys.projectGantt(WS_ID, PROJECT_ID));
  });

  it("threads the assignee-type tab into the request and the cache key", async () => {
    const listIssues = vi
      .fn<(params?: ListIssuesParams) => Promise<ListIssuesResponse>>()
      .mockResolvedValue({ issues: [makeIssue(1)], total: 1 });
    installFakeApi(listIssues);

    const agentsTab = projectGanttIssuesOptions(WS_ID, PROJECT_ID, [
      "agent",
      "squad",
    ]);
    await qc.fetchQuery(agentsTab);

    expect(listIssues).toHaveBeenCalledWith(
      expect.objectContaining({
        project_id: PROJECT_ID,
        scheduled: true,
        assignee_types: ["agent", "squad"],
      }),
    );
    // Distinct tabs must not share a cache entry.
    expect(agentsTab.queryKey).not.toEqual(
      projectGanttIssuesOptions(WS_ID, PROJECT_ID).queryKey,
    );
    // The unrestricted tab never sends the param.
    const unrestricted = vi
      .fn<(params?: ListIssuesParams) => Promise<ListIssuesResponse>>()
      .mockResolvedValue({ issues: [], total: 0 });
    installFakeApi(unrestricted);
    await qc.fetchQuery(projectGanttIssuesOptions(WS_ID, PROJECT_ID));
    expect(unrestricted.mock.calls[0]![0]).not.toHaveProperty("assignee_types");
  });
});

describe("childrenByParentsOptions chunking", () => {
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  });

  afterEach(() => {
    qc.clear();
    vi.restoreAllMocks();
  });

  it("merges board order in chunks within the parent limit", async () => {
    const parents = Array.from({ length: CHILDREN_BY_PARENTS_CHUNK_SIZE + 1 }, (_, i) => String(i));
    const listStageOrder = vi.fn(async (ids: string[]) => ids.map((id) => `child-${id}`));
    setApiInstance({ listStageOrder } as unknown as ApiClient);
    const order = await qc.fetchQuery(stageOrderOptions(WS_ID, parents));
    expect(listStageOrder.mock.calls.map(([ids]) => ids.length)).toEqual([CHILDREN_BY_PARENTS_CHUNK_SIZE, 1]);
    expect(order).toEqual(parents.map((id) => `child-${id}`));
  });

  it("prevents a pre-move batch from hydrating a stale order after cancellation", async () => {
    let finish!: (data: { issues: Issue[] }) => void;
    installFakeChildrenApi(() => new Promise((resolve) => { finish = resolve; }));
    const pending = qc.fetchQuery(childrenByParentsOptions(WS_ID, ["p"], qc)).catch(() => {});
    await refreshStageOrder(qc, WS_ID, "p");
    finish({ issues: [{ id: "old", parent_issue_id: "p" } as Issue] });
    await pending;
    await Promise.resolve();
    expect(qc.getQueryData(issueKeys.children(WS_ID, "p"))).toBeUndefined();
  });

  it("issues a single request when parentIds fit under the chunk size", async () => {
    const parentIds = Array.from({ length: 50 }, (_, i) => `p-${i}`);
    const listChildrenByParents = vi
      .fn<(ids: string[]) => Promise<{ issues: Issue[] }>>()
      .mockResolvedValue({ issues: [] });
    installFakeChildrenApi(listChildrenByParents);

    await qc.fetchQuery(childrenByParentsOptions(WS_ID, parentIds, qc));

    expect(listChildrenByParents).toHaveBeenCalledTimes(1);
    expect(listChildrenByParents).toHaveBeenCalledWith(parentIds);
  });

  it("chunks parentIds into multiple requests when over the server cap", async () => {
    // 2.5 chunks worth of parents → 3 parallel requests.
    const count = CHILDREN_BY_PARENTS_CHUNK_SIZE * 2 + 17;
    const parentIds = Array.from({ length: count }, (_, i) => `p-${i}`);
    const calls: string[][] = [];
    const listChildrenByParents = vi
      .fn<(ids: string[]) => Promise<{ issues: Issue[] }>>()
      .mockImplementation(async (ids) => {
        calls.push(ids);
        return { issues: [] };
      });
    installFakeChildrenApi(listChildrenByParents);

    await qc.fetchQuery(childrenByParentsOptions(WS_ID, parentIds, qc));

    expect(listChildrenByParents).toHaveBeenCalledTimes(3);
    expect(calls[0]).toHaveLength(CHILDREN_BY_PARENTS_CHUNK_SIZE);
    expect(calls[1]).toHaveLength(CHILDREN_BY_PARENTS_CHUNK_SIZE);
    expect(calls[2]).toHaveLength(17);
    // Together the chunks must cover every input parent id.
    expect(calls.flat().sort()).toEqual(parentIds.slice().sort());
  });

  it("merges children from all chunks into one grouped map", async () => {
    const parentIds = Array.from(
      { length: CHILDREN_BY_PARENTS_CHUNK_SIZE + 1 },
      (_, i) => `p-${i}`,
    );
    // First chunk returns a child of p-0, second chunk returns a child of
    // the last parent id (which lives alone in chunk 2).
    const lastId = parentIds[parentIds.length - 1]!;
    const listChildrenByParents = vi
      .fn<(ids: string[]) => Promise<{ issues: Issue[] }>>()
      .mockImplementation(async (ids) => {
        if (ids.includes(lastId)) {
          return { issues: [{ ...makeIssue(99), parent_issue_id: lastId }] };
        }
        return { issues: [{ ...makeIssue(1), parent_issue_id: "p-0" }] };
      });
    installFakeChildrenApi(listChildrenByParents);

    const grouped = await qc.fetchQuery(
      childrenByParentsOptions(WS_ID, parentIds, qc),
    );

    expect(grouped.get("p-0")).toHaveLength(1);
    expect(grouped.get(lastId)).toHaveLength(1);
  });
});

describe("issueIdentifierOptions", () => {
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  });

  afterEach(() => {
    qc.clear();
    vi.restoreAllMocks();
  });

  it("resolves the identifier through the exact-lookup endpoint, not search", async () => {
    const getIssue = vi
      .fn<(id: string, options?: { signal?: AbortSignal }) => Promise<Issue>>()
      .mockResolvedValue(makeIssue(7));
    installFakeIssueApi(getIssue);

    const data = await qc.fetchQuery(issueIdentifierOptions(WS_ID, "MUL-7"));

    expect(data?.id).toBe("issue-7");
    expect(getIssue).toHaveBeenCalledTimes(1);
    expect(getIssue.mock.calls[0]?.[0]).toBe("MUL-7");
  });

  it("caches the issue under its UUID, where its chip reads it", async () => {
    installFakeIssueApi(vi.fn().mockResolvedValue(makeIssue(7)));
    await qc.fetchQuery(issueIdentifierOptions(WS_ID, "MUL-7"));
    expect(qc.getQueryData(issueKeys.detail(WS_ID, "issue-7"))).toMatchObject({ id: "issue-7" });
  });

  // A link refreshes the entry instead: see fetchIssueByRef.
  it("keeps detail invalidated when resolving a mention", async () => {
    const key = issueKeys.detail(WS_ID, "issue-7");
    qc.setQueryData(key, { ...makeIssue(7), title: "Old" });
    await qc.invalidateQueries({ queryKey: key });
    installFakeIssueApi(vi.fn().mockResolvedValue(makeIssue(7)));
    await qc.fetchQuery(issueIdentifierOptions(WS_ID, "MUL-7"));
    expect(qc.getQueryState(key)?.isInvalidated).toBe(true);
    const detail = await qc.fetchQuery({ queryKey: key, staleTime: Infinity, queryFn: async () => makeIssue(7) });
    expect(detail).toEqual(makeIssue(7));
  });

  it("keeps a newer issue already cached under its UUID", async () => {
    qc.setQueryData(issueKeys.detail(WS_ID, "issue-7"), { ...makeIssue(7), title: "Renamed" });
    installFakeIssueApi(vi.fn().mockResolvedValue(makeIssue(7)));
    await qc.fetchQuery(issueIdentifierOptions(WS_ID, "MUL-7"));
    expect(qc.getQueryData(issueKeys.detail(WS_ID, "issue-7"))).toMatchObject({ title: "Renamed" });
  });

  it("returns null on 404 (unknown number or wrong workspace prefix)", async () => {
    // The server enforces the prefix now: TES-7 in a MUL workspace 404s.
    const getIssue = vi
      .fn<(id: string) => Promise<Issue>>()
      .mockRejectedValue(new ApiError("issue not found", 404, "Not Found"));
    installFakeIssueApi(getIssue);

    const data = await qc.fetchQuery(issueIdentifierOptions(WS_ID, "TES-7"));

    expect(data).toBeNull();
  });

  it("propagates non-404 failures instead of caching them as 'no such issue'", async () => {
    const getIssue = vi
      .fn<(id: string) => Promise<Issue>>()
      .mockRejectedValue(new ApiError("boom", 500, "Internal Server Error"));
    installFakeIssueApi(getIssue);

    await expect(
      qc.fetchQuery(issueIdentifierOptions(WS_ID, "MUL-9")),
    ).rejects.toThrow("boom");
  });

  it.each(["found", "missing"] as const)(
    "shares a pending %s lookup across rapid observer remounts and caches its result",
    async (outcome) => {
      let resolveLookup!: (issue: Issue) => void;
      let rejectLookup!: (error: Error) => void;
      let abortedLookups = 0;
      const getIssue = vi
        .fn<(id: string, options?: { signal?: AbortSignal }) => Promise<Issue>>()
        .mockImplementation((_id, options) => new Promise((resolve, reject) => {
          resolveLookup = resolve;
          rejectLookup = reject;
          options?.signal?.addEventListener("abort", () => {
            abortedLookups++;
            reject(new DOMException("Unmounted", "AbortError"));
          }, { once: true });
        }));
      installFakeIssueApi(getIssue);

      const options = issueIdentifierOptions(WS_ID, "MUL-7");
      // Streaming rich content can remove the last mention observer before
      // its response arrives, then render that same identifier again.
      for (let i = 0; i < 20; i++) {
        const observer = new QueryObserver(qc, options);
        const unsubscribe = observer.subscribe(() => {});
        unsubscribe();
      }

      expect(getIssue).toHaveBeenCalledTimes(1);
      expect(abortedLookups).toBe(0);
      const completed = qc.fetchQuery(options);
      if (outcome === "found") {
        resolveLookup(makeIssue(7));
      } else {
        rejectLookup(new ApiError("issue not found", 404, "Not Found"));
      }
      const expected = outcome === "found" ? makeIssue(7) : null;
      await expect(completed).resolves.toEqual(expected);

      const observer = new QueryObserver(qc, options);
      const unsubscribe = observer.subscribe(() => {});
      expect(observer.getCurrentResult().data).toEqual(expected);
      expect(getIssue).toHaveBeenCalledTimes(1);
      unsubscribe();
    },
  );

  it("keys the query by workspace and identifier", () => {
    expect(issueKeys.identifier(WS_ID, "MUL-7")).toEqual([
      "issues",
      WS_ID,
      "identifier",
      "MUL-7",
    ]);
  });
});

describe("sidebarIssuesOptions", () => {
  const issues = Array.from({ length: 120 }, (_, i) => makeIssue(i));

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("walks table pages past the server's 100-row cap", async () => {
    const listIssueTableRows = vi.fn(async (params: IssueTableRowsRequest): Promise<IssueTableRowsResponse> => {
      const start = params.page?.cursor ? Number(params.page.cursor) : 0;
      const end = start + Math.min(params.page?.limit ?? 50, 100);
      return {
        query_fingerprint: "fp",
        group_key: null,
        parent_id: null,
        total: issues.length,
        rows: issues.slice(start, end).map((issue) => ({ issue, direct_child_count: 0 })),
        branch_total: issues.length,
        next_cursor: end < issues.length ? String(end) : null,
      };
    });
    setApiInstance({ listIssueTableRows } as unknown as ApiClient);
    const table = { scope: { kind: "workspace" }, filters: {}, sort: { field: "position", direction: "asc" } } as const;

    const result = await new QueryClient().fetchQuery(sidebarIssuesOptions(WS_ID, "view:a", { table }, 120));

    expect(result.issues).toHaveLength(120);
    expect(result.total).toBe(120);
    expect(listIssueTableRows.mock.calls.map(([params]) => params.page)).toEqual([
      { limit: 100, cursor: null },
      { limit: 20, cursor: "100" },
    ]);
  });
});

describe("fetchIssueByRef", () => {
  it("does not copy an identifier entry that outlived the UUID entry back under the UUID", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const issue = makeIssue(7);
    const getIssue = vi.fn().mockResolvedValue(issue);
    setApiInstance({ getIssue } as unknown as ApiClient);
    qc.setQueryData(issueKeys.detail(WS_ID, issue.identifier), { ...issue, title: "Outdated" });

    expect(await fetchIssueByRef(qc, WS_ID, issue.identifier)).toEqual(issue);
    expect(qc.getQueryData(issueKeys.detail(WS_ID, issue.id))).toEqual(issue);

    // Both entries are there now, so another call is answered from the cache.
    await fetchIssueByRef(qc, WS_ID, issue.identifier);
    expect(getIssue).toHaveBeenCalledTimes(1);
  });

  it("answers an identifier from the issue loaded by UUID", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const issue = makeIssue(7);
    const getIssue = vi.fn().mockResolvedValue(issue);
    setApiInstance({ getIssue } as unknown as ApiClient);
    qc.setQueryData(issueKeys.detail(WS_ID, issue.id), issue);

    expect(await fetchIssueByRef(qc, WS_ID, issue.identifier)).toEqual(issue);
    expect(getIssue).not.toHaveBeenCalled();
    // An identifier URL resolves through this entry.
    expect(qc.getQueryData(issueKeys.detail(WS_ID, issue.identifier))).toEqual(issue);
  });

  it("refreshes an invalidated UUID entry instead of keeping its outdated issue", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const issue = makeIssue(7);
    const getIssue = vi.fn().mockResolvedValue(issue);
    setApiInstance({ getIssue } as unknown as ApiClient);
    const outdated = { ...issue, title: "Outdated" };
    qc.setQueryData(issueKeys.detail(WS_ID, issue.id), outdated);
    qc.setQueryData(issueKeys.detail(WS_ID, issue.identifier), outdated);
    await qc.invalidateQueries({ queryKey: issueKeys.all(WS_ID) });

    expect(await fetchIssueByRef(qc, WS_ID, issue.identifier)).toEqual(issue);
    expect(qc.getQueryData(issueKeys.detail(WS_ID, issue.id))).toEqual(issue);
    expect(qc.getQueryData(issueKeys.detail(WS_ID, issue.identifier))).toEqual(issue);
    expect(getIssue).toHaveBeenCalledTimes(1);
  });
});

describe("prefetchIssuePage", () => {
  it("shares one issue request with a link warming the same issue by its identifier", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const issue = makeIssue(7);
    const getIssue = vi.fn().mockResolvedValue(issue);
    const listAttachments = vi.fn().mockResolvedValue([]);
    setApiInstance({
      getIssue,
      listTimeline: vi.fn().mockResolvedValue([]),
      listTasksByIssue: vi.fn().mockResolvedValue([]),
      listChildIssues: vi.fn().mockResolvedValue({ issues: [] }),
      listAttachments,
    } as unknown as ApiClient);

    await Promise.all([
      prefetchIssuePage(qc, WS_ID, issue.id, issue.identifier),
      fetchIssueByRef(qc, WS_ID, issue.identifier),
    ]);

    expect(getIssue).toHaveBeenCalledTimes(1);
    expect(getIssue.mock.calls[0]?.[0]).toBe("MUL-7");
    expect(qc.getQueryData(issueKeys.detail(WS_ID, "MUL-7"))).toBe(issue);
    expect(qc.getQueryData(issueKeys.detail(WS_ID, issue.id))).toBe(issue);
    expect(listAttachments).toHaveBeenCalledWith(issue.id);
    expect(qc.getQueryData(issueKeys.attachments(issue.id))).toEqual([]);
  });
});

describe("issueTimelineOptions", () => {
  it("matches issueTasksOptions focus freshness so timeline and run cards recover together", () => {
    const timelineOpts = issueTimelineOptions("issue-1");
    const tasksOpts = issueTasksOptions("issue-1");
    expect(timelineOpts.staleTime).toBe(30_000);
    expect(timelineOpts.refetchOnWindowFocus).toBe(true);
    expect(timelineOpts.staleTime).toBe(tasksOpts.staleTime);
    expect(timelineOpts.refetchOnWindowFocus).toBe(tasksOpts.refetchOnWindowFocus);
  });
});

describe("issueEnvironmentsOptions", () => {
  const action = (status: IssueEnvironmentActionRecord["status"]) =>
    ({ id: `cmd-${status}`, action: "start", status }) as IssueEnvironmentActionRecord;
  const environment = (overrides: Partial<IssueEnvironment>) =>
    ({ id: "env-1", ended_at: null, pending_action: null, ...overrides }) as IssueEnvironment;
  const response = (overrides: Partial<IssueEnvironmentsResponse>): IssueEnvironmentsResponse => ({
    environments: [],
    configs: [],
    pending_starts: [],
    failed_starts: [],
    ...overrides,
  });

  function intervalFor(data: IssueEnvironmentsResponse | undefined) {
    const qc = new QueryClient();
    const options = issueEnvironmentsOptions(WS_ID, "issue-1");
    if (data) qc.setQueryData(options.queryKey, data);
    // The observer only reads the cache; it is never subscribed, so nothing fetches.
    const query = new QueryObserver(qc, options).getCurrentQuery();
    if (typeof options.refetchInterval !== "function") throw new Error("missing refetch policy");
    return options.refetchInterval(query);
  }

  it("does not poll an issue with nothing the server derives from time", () => {
    expect(intervalFor(response({}))).toBe(false);
    expect(intervalFor(response({ environments: [environment({ ended_at: "2026-12-12T00:00:00Z" })] }))).toBe(false);
  });

  it("polls each minute while an environment is live or a failed start is listed", () => {
    expect(intervalFor(response({ environments: [environment({ state: "running" })] }))).toBe(60_000);
    expect(intervalFor(response({ environments: [environment({ state: "unreachable" })] }))).toBe(60_000);
    expect(intervalFor(response({ failed_starts: [action("expired")] }))).toBe(60_000);
  });

  it("polls quickly while a start or command is pending", () => {
    expect(intervalFor(response({ pending_starts: [action("pending")] }))).toBe(5_000);
    expect(intervalFor(response({ environments: [environment({ pending_action: action("pending") })] }))).toBe(5_000);
  });

  it("keeps retrying a first read that failed", () => {
    expect(intervalFor(undefined)).toBe(60_000);
  });
});

it("refreshes the staged parent, batch, board and tree across clients without invalidating other workspaces", async () => {
  const qc = new QueryClient();
  const keys = [
    issueKeys.children(WS_ID, "parent"), issueKeys.childrenByParents(WS_ID, ["parent"]),
    stageOrderOptions(WS_ID, ["parent"]).queryKey, issueKeys.tree(WS_ID, "ancestor"),
  ];
  const untouched = [issueKeys.children(WS_ID, "other"), issueKeys.children("other-ws", "parent")];
  for (const key of [...keys, ...untouched]) qc.setQueryData(key, []);
  await refreshStageOrder(qc, WS_ID, "parent");
  for (const key of keys) expect(qc.getQueryState(key)?.isInvalidated).toBe(true);
  for (const key of untouched) expect(qc.getQueryState(key)?.isInvalidated).toBe(false);
  qc.clear();
});

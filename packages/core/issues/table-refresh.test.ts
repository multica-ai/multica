// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryObserver, type QueryKey } from "@tanstack/react-query";
import { setApiInstance } from "../api";
import { issueKeys, issueTableRowPageOptions } from "./queries";
import {
  onIssueCreated,
  onIssueMetadataChanged,
  onIssuePropertiesChanged,
  onIssueUpdated,
} from "./ws-updaters";
import {
  ISSUE_TABLE_REFRESH_WINDOW_MS,
  refreshAllIssueQueries,
  refreshIssueTableQueries,
  withCoalescedIssueRefresh,
} from "./table-refresh";
import type {
  Issue,
  IssueTableFacetsRequest,
  IssueTableGroupSpec,
  IssueTableQuerySpec,
  IssueTableRowsRequest,
  IssueTableRowsResponse,
} from "../types";

const WS_ID = "ws-1";
const ISSUE_ID = "issue-1";

const QUERY = {
  filters: {},
  sort: { field: "position", direction: "asc" },
} as unknown as IssueTableQuerySpec;

const FACETS_REQUEST = {
  query: QUERY,
  facets: [{ kind: "priority" }],
} as unknown as IssueTableFacetsRequest;

const ROWS_KEY = issueKeys.tableRows(
  WS_ID,
  QUERY,
  { kind: "none" } as unknown as IssueTableGroupSpec,
  null,
  false,
  null,
);

function issue(id: string, revision: number, title = id): Issue {
  return {
    id,
    workspace_id: WS_ID,
    identifier: `MUL-${revision}`,
    title,
    status: "todo",
    status_category: "unstarted",
    priority: "none",
    revision,
  } as unknown as Issue;
}

function rowsPage(row: Issue): IssueTableRowsResponse {
  return {
    query_fingerprint: "fp",
    group_key: null,
    parent_id: null,
    total: 1,
    rows: [{ issue: row, direct_child_count: 0 }],
    branch_total: 1,
    next_cursor: null,
  };
}

/** Realtime event handlers run inside the coalescing scope. */
const remote = withCoalescedIssueRefresh;

/** Mount an observer like a rendered view, counting how often it fetches. */
function observe(qc: QueryClient, queryKey: QueryKey, result: () => unknown = () => ({})) {
  const queryFn = vi.fn(async () => result());
  const observer = new QueryObserver(qc, { queryKey, queryFn, staleTime: Infinity });
  const unsubscribe = observer.subscribe(() => {});
  return { queryFn, unsubscribe };
}

/** Like {@link observe}, but each fetch waits until the test resolves it. */
function observeManually<T>(qc: QueryClient, queryKey: QueryKey) {
  const responses: Array<(value: T) => void> = [];
  const queryFn = vi.fn(() => new Promise<T>((resolve) => responses.push(resolve)));
  const observer = new QueryObserver(qc, { queryKey, queryFn, staleTime: Infinity });
  const unsubscribe = observer.subscribe(() => {});
  return { queryFn, responses, unsubscribe };
}

async function flushTicks() {
  await vi.advanceTimersByTimeAsync(0);
}

describe("issue table refresh coalescing", () => {
  let qc: QueryClient;

  beforeEach(() => {
    vi.useFakeTimers();
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  });

  afterEach(() => {
    qc.clear();
    vi.useRealTimers();
  });

  it("refetches a mounted Table view about once a second during a burst of realtime issue writes", async () => {
    const facets = observe(qc, issueKeys.tableFacets(WS_ID, FACETS_REQUEST));
    await flushTicks();
    expect(facets.queryFn).toHaveBeenCalledTimes(1);

    // An API import: one create and five metadata writes per issue, 20 issues
    // in two seconds.
    for (let n = 1; n <= 20; n++) {
      const id = `issue-${n}`;
      remote(() => onIssueCreated(qc, WS_ID, issue(id, 1)));
      for (let revision = 2; revision <= 6; revision++) {
        remote(() => onIssueMetadataChanged(qc, WS_ID, id, { key: String(revision) }, revision));
      }
      await vi.advanceTimersByTimeAsync(100);
    }
    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS * 3);

    // Initial load + leading refresh + one per window that saw writes.
    expect(facets.queryFn.mock.calls.length).toBeLessThanOrEqual(5);
    facets.unsubscribe();
  });

  it("coalesces the row pages that hold the written issue as well as the facets", async () => {
    const rows = observe(qc, ROWS_KEY, () => rowsPage(issue(ISSUE_ID, 1)));
    const facets = observe(qc, issueKeys.tableFacets(WS_ID, FACETS_REQUEST));
    await flushTicks();

    // 200 metadata writes on an issue the mounted page shows, over two seconds.
    for (let revision = 2; revision <= 201; revision++) {
      remote(() => onIssueMetadataChanged(qc, WS_ID, ISSUE_ID, { key: String(revision) }, revision));
      await vi.advanceTimersByTimeAsync(10);
    }
    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS * 3);

    expect(rows.queryFn.mock.calls.length).toBeLessThanOrEqual(5);
    expect(facets.queryFn.mock.calls.length).toBeLessThanOrEqual(5);
    rows.unsubscribe();
    facets.unsubscribe();
  });

  it("refreshes a single write at once and once more for a write inside the window", async () => {
    const facets = observe(qc, issueKeys.tableFacets(WS_ID, FACETS_REQUEST));
    await flushTicks();

    remote(() => onIssueMetadataChanged(qc, WS_ID, ISSUE_ID, { a: "1" }, 2));
    await flushTicks();
    expect(facets.queryFn).toHaveBeenCalledTimes(2);

    await vi.advanceTimersByTimeAsync(200);
    remote(() => onIssueMetadataChanged(qc, WS_ID, ISSUE_ID, { a: "2" }, 3));
    await flushTicks();
    expect(facets.queryFn).toHaveBeenCalledTimes(2);

    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS);
    expect(facets.queryFn).toHaveBeenCalledTimes(3);

    // A quiet window closes; the next write refreshes at once again.
    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS * 2);
    remote(() => onIssueMetadataChanged(qc, WS_ID, ISSUE_ID, { a: "3" }, 4));
    await flushTicks();
    expect(facets.queryFn).toHaveBeenCalledTimes(4);
    facets.unsubscribe();
  });

  it("keeps a write's patch when an older response lands inside the window", async () => {
    const responses: Array<(page: IssueTableRowsResponse) => void> = [];
    const listIssueTableRows = vi.fn(
      () => new Promise<IssueTableRowsResponse>((resolve) => responses.push(resolve)),
    );
    setApiInstance({ listIssueTableRows } as unknown as Parameters<typeof setApiInstance>[0]);
    const request = {
      query: QUERY,
      group: { kind: "none" },
      group_key: null,
      hierarchy: { enabled: false },
      parent_id: null,
    } as unknown as IssueTableRowsRequest;
    const options = issueTableRowPageOptions(WS_ID, request);
    const unsubscribe = new QueryObserver(qc, { ...options, staleTime: Infinity }).subscribe(() => {});
    const title = () => qc.getQueryData<IssueTableRowsResponse>(options.queryKey)?.rows[0]?.issue.title;
    responses[0]!(rowsPage(issue(ISSUE_ID, 1, "v1")));
    await flushTicks();

    remote(() => onIssueUpdated(qc, WS_ID, issue(ISSUE_ID, 2, "v2")));
    await flushTicks();
    expect(listIssueTableRows).toHaveBeenCalledTimes(2); // leading refresh, in flight

    await vi.advanceTimersByTimeAsync(200);
    remote(() => onIssueUpdated(qc, WS_ID, issue(ISSUE_ID, 3, "v3")));
    remote(() => onIssueMetadataChanged(qc, WS_ID, ISSUE_ID, { step: "4" }, 4));
    expect(title()).toBe("v3");

    // The leading response was read before the later writes.
    responses[1]!(rowsPage(issue(ISSUE_ID, 2, "v2")));
    await flushTicks();
    expect(title()).toBe("v3");

    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS);
    expect(listIssueTableRows).toHaveBeenCalledTimes(3);
    // Read after the title write but before the metadata write.
    responses[2]!(rowsPage({ ...issue(ISSUE_ID, 3, "v3"), metadata: {} } as Issue));
    await flushTicks();
    const row = qc.getQueryData<IssueTableRowsResponse>(options.queryKey)?.rows[0]?.issue;
    expect(row).toMatchObject({ title: "v3", metadata: { step: "4" } });
    unsubscribe();
  });

  it("lets a first load finish during a sustained burst, then refreshes it", async () => {
    // Slow responses (400 ms) and a write every 110 ms.
    const facets = observeManually<object>(qc, issueKeys.tableFacets(WS_ID, FACETS_REQUEST));
    const respondAfter = (index: number, value: object) =>
      setTimeout(() => facets.responses[index]!(value), 400);
    respondAfter(0, { load: 0 });
    let answered = 1;
    for (let revision = 2; revision <= 40; revision++) {
      remote(() => onIssueMetadataChanged(qc, WS_ID, ISSUE_ID, { r: String(revision) }, revision));
      await vi.advanceTimersByTimeAsync(110);
      while (answered < facets.responses.length) respondAfter(answered, { load: answered++ });
    }
    expect(qc.getQueryData(issueKeys.tableFacets(WS_ID, FACETS_REQUEST))).toBeDefined();

    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS * 2);
    while (answered < facets.responses.length) respondAfter(answered, { load: answered++ });
    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS * 2);

    // Every request answered and none replaced; the last one was sent after
    // the last write.
    expect(facets.queryFn.mock.calls.length).toBeLessThanOrEqual(8);
    expect(qc.getQueryState(issueKeys.tableFacets(WS_ID, FACETS_REQUEST))).toMatchObject({
      status: "success",
      fetchStatus: "idle",
      data: { load: facets.responses.length - 1 },
    });
    facets.unsubscribe();
  });

  it("refetches a first load that was in flight during a write once it lands", async () => {
    const facets = observeManually<object>(qc, issueKeys.tableFacets(WS_ID, FACETS_REQUEST));
    await flushTicks();

    remote(() => onIssueMetadataChanged(qc, WS_ID, ISSUE_ID, { a: "1" }, 2));
    await flushTicks();
    expect(facets.queryFn).toHaveBeenCalledTimes(1);

    facets.responses[0]!({ fresh: false });
    await flushTicks();
    expect(qc.getQueryData(issueKeys.tableFacets(WS_ID, FACETS_REQUEST))).toEqual({ fresh: false });

    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS);
    expect(facets.queryFn).toHaveBeenCalledTimes(2);
    facets.responses[1]!({ fresh: true });
    await flushTicks();
    expect(qc.getQueryData(issueKeys.tableFacets(WS_ID, FACETS_REQUEST))).toEqual({ fresh: true });
    facets.unsubscribe();
  });

  it("leaves a query without observers idle and stale after its request lands", async () => {
    let release = (_value: object) => {};
    const key = issueKeys.tableFacets(WS_ID, FACETS_REQUEST);
    // A sidebar hover prefetch: no observer.
    void qc.prefetchQuery({
      queryKey: key,
      queryFn: () => new Promise<object>((resolve) => { release = resolve; }),
    });
    remote(() => refreshIssueTableQueries(qc, WS_ID));
    await flushTicks();
    remote(() => refreshIssueTableQueries(qc, WS_ID));

    release({ prefetched: true });
    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS * 3);

    expect(qc.getQueryState(key)).toMatchObject({ fetchStatus: "idle", isInvalidated: true });
  });

  it("refreshes this client's own write at once while a realtime window is open", async () => {
    const facets = observe(qc, issueKeys.tableFacets(WS_ID, FACETS_REQUEST));
    await flushTicks();

    remote(() => onIssueMetadataChanged(qc, WS_ID, "other-issue", { a: "1" }, 2));
    await flushTicks();
    expect(facets.queryFn).toHaveBeenCalledTimes(2);

    await vi.advanceTimersByTimeAsync(200);
    // A committed custom-property mutation runs the same updater outside the
    // realtime scope.
    onIssuePropertiesChanged(qc, WS_ID, ISSUE_ID, { prop: "x" }, 3);
    await flushTicks();
    expect(facets.queryFn).toHaveBeenCalledTimes(3);
    facets.unsubscribe();
  });

  it("sends one request for several refreshes asked for in the same task", async () => {
    const facets = observe(qc, issueKeys.tableFacets(WS_ID, FACETS_REQUEST));
    await flushTicks();

    remote(() => {
      refreshIssueTableQueries(qc, WS_ID, () => true);
      refreshIssueTableQueries(qc, WS_ID);
      refreshAllIssueQueries(qc, WS_ID);
    });
    await flushTicks();
    expect(facets.queryFn).toHaveBeenCalledTimes(2);

    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS * 2);
    expect(facets.queryFn).toHaveBeenCalledTimes(2);
    facets.unsubscribe();
  });

  it("refetches a query that was mid-request when a refresh was due once that request lands", async () => {
    const sorted = { ...FACETS_REQUEST, facets: [{ kind: "status" }] } as IssueTableFacetsRequest;
    const sortedFacets = observe(qc, issueKeys.tableFacets(WS_ID, sorted));
    const facets = observeManually<object>(qc, issueKeys.tableFacets(WS_ID, FACETS_REQUEST));
    facets.responses[0]!({ n: 0 });
    await flushTicks();
    void qc.refetchQueries({ queryKey: issueKeys.tableFacets(WS_ID, FACETS_REQUEST) });
    await flushTicks();
    expect(facets.queryFn).toHaveBeenCalledTimes(2); // started before the write

    remote(() => {
      refreshIssueTableQueries(qc, WS_ID, (query) => query.queryKey[4] === sorted);
      refreshIssueTableQueries(qc, WS_ID);
    });
    await flushTicks();
    expect(sortedFacets.queryFn).toHaveBeenCalledTimes(2);
    expect(facets.queryFn).toHaveBeenCalledTimes(2); // not replaced

    facets.responses[1]!({ n: 1 });
    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS);
    expect(facets.queryFn).toHaveBeenCalledTimes(3);
    expect(sortedFacets.queryFn).toHaveBeenCalledTimes(2);
    facets.unsubscribe();
    sortedFacets.unsubscribe();
  });

  it("refetches only the queries a deferred refresh asked for", async () => {
    const otherRequest = { ...FACETS_REQUEST, facets: [{ kind: "status" }] } as IssueTableFacetsRequest;
    const priority = observe(qc, issueKeys.tableFacets(WS_ID, FACETS_REQUEST));
    const status = observe(qc, issueKeys.tableFacets(WS_ID, otherRequest));
    await flushTicks();

    remote(() => refreshIssueTableQueries(qc, WS_ID, () => false));
    await flushTicks();
    remote(() => refreshIssueTableQueries(qc, WS_ID, (query) => query.queryKey[4] === otherRequest));
    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS);

    expect(priority.queryFn).toHaveBeenCalledTimes(1);
    expect(status.queryFn).toHaveBeenCalledTimes(2);
    priority.unsubscribe();
    status.unsubscribe();
  });

  it("keeps workspaces apart", async () => {
    const one = observe(qc, issueKeys.tableFacets(WS_ID, FACETS_REQUEST));
    const two = observe(qc, issueKeys.tableFacets("ws-2", FACETS_REQUEST));
    await flushTicks();

    remote(() => refreshIssueTableQueries(qc, WS_ID));
    await flushTicks();
    remote(() => refreshIssueTableQueries(qc, "ws-2"));
    await flushTicks();

    expect(one.queryFn).toHaveBeenCalledTimes(2);
    expect(two.queryFn).toHaveBeenCalledTimes(2);
    one.unsubscribe();
    two.unsubscribe();
  });
});

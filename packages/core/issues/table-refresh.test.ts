// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryObserver, type QueryKey } from "@tanstack/react-query";
import { issueKeys } from "./queries";
import { onIssueCreated, onIssueMetadataChanged } from "./ws-updaters";
import {
  ISSUE_TABLE_REFRESH_WINDOW_MS,
  refreshAllIssueQueries,
  refreshIssueTableQueries,
} from "./table-refresh";
import type { Issue, IssueTableFacetsRequest } from "../types";

const WS_ID = "ws-1";

const FACETS_REQUEST = {
  query: { filters: {}, sort: { field: "position", direction: "asc" } },
  facets: [{ kind: "priority" }],
} as unknown as IssueTableFacetsRequest;

function issue(id: string, revision: number): Issue {
  return {
    id,
    workspace_id: WS_ID,
    identifier: `MUL-${revision}`,
    title: id,
    status: "todo",
    status_category: "unstarted",
    priority: "none",
    revision,
  } as unknown as Issue;
}

/** Mount an observer like a rendered view, counting how often it fetches. */
function observe(qc: QueryClient, queryKey: QueryKey) {
  const queryFn = vi.fn(async () => ({}));
  const observer = new QueryObserver(qc, { queryKey, queryFn, staleTime: Infinity });
  const unsubscribe = observer.subscribe(() => {});
  return { queryFn, unsubscribe };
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
      onIssueCreated(qc, WS_ID, issue(id, 1));
      for (let revision = 2; revision <= 6; revision++) {
        onIssueMetadataChanged(qc, WS_ID, id, { key: String(revision) }, revision);
      }
      await vi.advanceTimersByTimeAsync(100);
    }
    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS * 3);

    // Initial load + leading refresh + one per window that saw writes.
    expect(facets.queryFn.mock.calls.length).toBeLessThanOrEqual(5);
    facets.unsubscribe();
  });

  it("refreshes a single write at once and once more for a write inside the window", async () => {
    const facets = observe(qc, issueKeys.tableFacets(WS_ID, FACETS_REQUEST));
    await flushTicks();

    onIssueMetadataChanged(qc, WS_ID, "issue-1", { a: "1" }, 2);
    await flushTicks();
    expect(facets.queryFn).toHaveBeenCalledTimes(2);

    await vi.advanceTimersByTimeAsync(200);
    onIssueMetadataChanged(qc, WS_ID, "issue-1", { a: "2" }, 3);
    await flushTicks();
    expect(facets.queryFn).toHaveBeenCalledTimes(2);

    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS);
    expect(facets.queryFn).toHaveBeenCalledTimes(3);

    // A quiet window closes; the next write refreshes at once again.
    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS * 2);
    onIssueMetadataChanged(qc, WS_ID, "issue-1", { a: "3" }, 4);
    await flushTicks();
    expect(facets.queryFn).toHaveBeenCalledTimes(4);
    facets.unsubscribe();
  });

  it("sends one request for several refreshes asked for in the same task", async () => {
    const facets = observe(qc, issueKeys.tableFacets(WS_ID, FACETS_REQUEST));
    await flushTicks();

    refreshIssueTableQueries(qc, WS_ID, () => true);
    refreshIssueTableQueries(qc, WS_ID);
    refreshAllIssueQueries(qc, WS_ID);
    await flushTicks();
    expect(facets.queryFn).toHaveBeenCalledTimes(2);

    await vi.advanceTimersByTimeAsync(ISSUE_TABLE_REFRESH_WINDOW_MS * 2);
    expect(facets.queryFn).toHaveBeenCalledTimes(2);
    facets.unsubscribe();
  });

  it("replaces a fetch that started before the write when the same task widens the refresh", async () => {
    const sorted = { ...FACETS_REQUEST, facets: [{ kind: "status" }] } as IssueTableFacetsRequest;
    const sortedFacets = observe(qc, issueKeys.tableFacets(WS_ID, sorted));
    let release = () => {};
    const queryFn = vi.fn(() => new Promise<object>((resolve) => { release = () => resolve({}); }));
    const observer = new QueryObserver(qc, {
      queryKey: issueKeys.tableFacets(WS_ID, FACETS_REQUEST),
      queryFn,
      staleTime: Infinity,
    });
    const unsubscribe = observer.subscribe(() => {});
    release();
    await flushTicks();
    void observer.refetch(); // started before the write, still in flight
    await flushTicks();
    expect(queryFn).toHaveBeenCalledTimes(2);

    refreshIssueTableQueries(qc, WS_ID, (query) => query.queryKey[4] === sorted);
    refreshIssueTableQueries(qc, WS_ID);
    await flushTicks();

    expect(sortedFacets.queryFn).toHaveBeenCalledTimes(2);
    expect(queryFn).toHaveBeenCalledTimes(3);
    release();
    unsubscribe();
    sortedFacets.unsubscribe();
  });

  it("refetches only the queries a deferred refresh asked for", async () => {
    const otherRequest = { ...FACETS_REQUEST, facets: [{ kind: "status" }] } as IssueTableFacetsRequest;
    const priority = observe(qc, issueKeys.tableFacets(WS_ID, FACETS_REQUEST));
    const status = observe(qc, issueKeys.tableFacets(WS_ID, otherRequest));
    await flushTicks();

    refreshIssueTableQueries(qc, WS_ID, () => false);
    await flushTicks();
    refreshIssueTableQueries(qc, WS_ID, (query) => query.queryKey[4] === otherRequest);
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

    refreshIssueTableQueries(qc, WS_ID);
    await flushTicks();
    refreshIssueTableQueries(qc, "ws-2");
    await flushTicks();

    expect(one.queryFn).toHaveBeenCalledTimes(2);
    expect(two.queryFn).toHaveBeenCalledTimes(2);
    one.unsubscribe();
    two.unsubscribe();
  });
});

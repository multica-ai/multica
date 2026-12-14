// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { focusManager, InfiniteQueryObserver, QueryClient, QueryObserver, type QueryKey } from "@tanstack/react-query";
import {
  COALESCED_REFRESH_WINDOW_MS,
  discardCoalescedRefreshes,
  onCoalescedRefreshFocusChange,
} from "../realtime/coalesced-refresh";
import { issueKeys } from "./queries";
import { projectKeys } from "../projects/queries";
import { flushIssueProjectionRefresh, refreshIssueTableQueries } from "./projection-refresh";
import { onIssueCreated, onIssueDeleted, onIssueMetadataChanged } from "./ws-updaters";
import type { Issue, IssueTableQuerySpec, IssueTableRowsResponse } from "../types";

const WS_ID = "ws-1";
const spec: IssueTableQuerySpec = {
  scope: { kind: "workspace" },
  filters: {},
  sort: { field: "position", direction: "asc" },
};
const facetsKey = issueKeys.tableFacets(WS_ID, { query: spec, facets: [{ kind: "status" }] });
const rowsKey = issueKeys.tableRows(WS_ID, spec, { kind: "none" }, null, false, null);

function issue(id: string, revision = 1): Issue {
  return { id, workspace_id: WS_ID, title: id, status: "todo", revision } as Issue;
}

function rowsPage(...issues: Issue[]): IssueTableRowsResponse {
  return {
    query_fingerprint: "sha256:rows",
    group_key: null,
    parent_id: null,
    total: issues.length,
    rows: issues.map((row) => ({ issue: row, direct_child_count: 0 })),
    branch_total: issues.length,
    next_cursor: null,
  } as IssueTableRowsResponse;
}

describe("coalesced refresh of issue projections", () => {
  let qc: QueryClient;
  const unsubscribes: (() => void)[] = [];

  beforeEach(() => {
    vi.useFakeTimers();
    qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  });

  afterEach(() => {
    unsubscribes.splice(0).forEach((unsubscribe) => unsubscribe());
    discardCoalescedRefreshes(qc);
    qc.clear();
    focusManager.setFocused(undefined);
    vi.useRealTimers();
  });

  /** Mount an observer on a key that already holds data, like an open view. */
  function observe<T>(queryKey: QueryKey, data: T, queryFn: () => Promise<T>) {
    qc.setQueryData(queryKey, data);
    const fn = vi.fn(queryFn);
    const observer = new QueryObserver(qc, { queryKey, queryFn: fn });
    unsubscribes.push(observer.subscribe(() => {}));
    return { fn, observer };
  }

  it("refetches mounted rows and facets at most once a second during a burst of writes (#12024)", async () => {
    const facets = observe(facetsKey, { facets: [] }, async () => ({ facets: [] }));
    const rows = observe(rowsKey, rowsPage(issue("i1")), async () => rowsPage(issue("i1")));
    // 200 metadata writes on a shown issue over two seconds. Before
    // coalescing, every write refetched both queries.
    for (let i = 0; i < 200; i++) {
      onIssueMetadataChanged(qc, WS_ID, "i1", { n: i }, i + 2);
      if (i === 0) {
        // The loaded row is still patched at once; only the refetch waits.
        expect(qc.getQueryData<IssueTableRowsResponse>(rowsKey)?.rows[0]?.issue.metadata).toEqual({ n: 0 });
        expect(rows.fn).not.toHaveBeenCalled();
      }
      await vi.advanceTimersByTimeAsync(10);
    }
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
    expect(facets.fn.mock.calls.length).toBeLessThanOrEqual(3);
    expect(rows.fn.mock.calls.length).toBeLessThanOrEqual(3);
  });

  it("refetches once per imported issue when each import writes in a quick burst", async () => {
    const facets = observe(facetsKey, { facets: [] }, async () => ({ facets: [] }));
    // The reported import: one create plus about five metadata writes per
    // issue, one issue every few seconds.
    for (let n = 0; n < 3; n++) {
      const id = `new-${n}`;
      onIssueCreated(qc, WS_ID, issue(id));
      for (let k = 0; k < 5; k++) {
        await vi.advanceTimersByTimeAsync(20);
        onIssueMetadataChanged(qc, WS_ID, id, { k }, k + 2);
      }
      await vi.advanceTimersByTimeAsync(3_000);
    }
    expect(facets.fn).toHaveBeenCalledTimes(3);
  });

  it("refetches the project counters once for a burst of created issues and leaves the rest alone", async () => {
    const projectId = "project-1";
    const list = observe(projectKeys.list(WS_ID), { projects: [] }, async () => ({ projects: [] }));
    const detail = observe(projectKeys.detail(WS_ID, projectId), {}, async () => ({}));
    const progress = observe(projectKeys.progress(WS_ID, projectId), {}, async () => ({}));
    const activity = observe([...projectKeys.activity(WS_ID, projectId), 30], {}, async () => ({}));
    // Not about the project's issues, or about another project.
    const members = observe(projectKeys.members(WS_ID, projectId), [], async () => []);
    const subscription = observe(projectKeys.subscription(WS_ID, projectId), {}, async () => ({}));
    const resources = observe([...projectKeys.detail(WS_ID, projectId), "resources"], [], async () => []);
    const overview = observe(projectKeys.privateOverview(WS_ID), { projects: [] }, async () => ({ projects: [] }));
    const otherDetail = observe(projectKeys.detail(WS_ID, "project-2"), {}, async () => ({}));
    const otherProgress = observe(projectKeys.progress(WS_ID, "project-2"), {}, async () => ({}));
    // An agent adds nine issues to the project, one every 100 ms. Before
    // coalescing, each issue refetched every project query.
    for (let i = 0; i < 9; i++) {
      onIssueCreated(qc, WS_ID, { ...issue(`new-${i}`), project_id: projectId });
      await vi.advanceTimersByTimeAsync(100);
    }
    expect(list.fn).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
    for (const refreshed of [list, detail, progress, activity]) expect(refreshed.fn).toHaveBeenCalledTimes(1);
    for (const untouched of [members, subscription, resources, overview, otherDetail, otherProgress]) {
      expect(untouched.fn).not.toHaveBeenCalled();
    }
  });

  it("refetches the project counters once when issues are deleted in a burst", async () => {
    const list = observe(projectKeys.list(WS_ID), { projects: [] }, async () => ({ projects: [] }));
    // A deletion does not name its project, so every project's counters go.
    const progress = observe(projectKeys.progress(WS_ID, "project-2"), {}, async () => ({}));
    const members = observe(projectKeys.members(WS_ID, "project-2"), [], async () => []);
    const overview = observe(projectKeys.privateOverview(WS_ID), { projects: [] }, async () => ({ projects: [] }));
    for (let i = 0; i < 5; i++) {
      onIssueDeleted(qc, WS_ID, `deleted-${i}`);
      await vi.advanceTimersByTimeAsync(100);
    }
    expect(list.fn).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
    expect(list.fn).toHaveBeenCalledTimes(1);
    expect(progress.fn).toHaveBeenCalledTimes(1);
    expect(members.fn).not.toHaveBeenCalled();
    expect(overview.fn).not.toHaveBeenCalled();
  });

  it("shows a burst of remote sub-issues under the parent at once and refetches its children once", async () => {
    const server: Issue[] = [];
    const children = observe(issueKeys.children(WS_ID, "parent"), [] as Issue[], async () => [...server]);
    for (let i = 0; i < 9; i++) {
      const child = { ...issue(`child-${i}`), parent_issue_id: "parent" };
      server.push(child);
      onIssueCreated(qc, WS_ID, child);
      // The parent has sub-issues as soon as the first one arrives: the
      // unsubscribe controls read a settled empty list as "none" (MUL-5714).
      expect(qc.getQueryData<Issue[]>(issueKeys.children(WS_ID, "parent"))).toHaveLength(i + 1);
      await vi.advanceTimersByTimeAsync(100);
    }
    expect(children.fn).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
    expect(children.fn).toHaveBeenCalledTimes(1);
    expect(qc.getQueryData<Issue[]>(issueKeys.children(WS_ID, "parent"))).toHaveLength(9);
  });

  describe("a children request in flight when a sub-issue is created", () => {
    const key = issueKeys.children(WS_ID, "parent");
    const child = { ...issue("child-1"), parent_issue_id: "parent" };
    const ids = () => qc.getQueryData<Issue[]>(key)?.map((c) => c.id);

    /** Mount the parent's empty children list with an older request in flight;
     *  every request answers only when the test says so. */
    async function inFlight() {
      const answers: ((issues: Issue[]) => void)[] = [];
      const children = observe(key, [] as Issue[], async () => [] as Issue[]);
      children.fn.mockImplementation(() => new Promise<Issue[]>((resolve) => answers.push(resolve)));
      void children.observer.refetch();
      await vi.advanceTimersByTimeAsync(0);
      expect(qc.getQueryState(key)?.fetchStatus).toBe("fetching");
      onIssueCreated(qc, WS_ID, child);
      expect(ids()).toEqual(["child-1"]);
      return { children, answers };
    }

    it("keeps the sub-issue when the older request lands with an empty list", async () => {
      const { children, answers } = await inFlight();
      answers[0]!([]);
      await vi.advanceTimersByTimeAsync(0);
      expect(qc.getQueryState(key)?.fetchStatus).toBe("idle");
      expect(ids()).toEqual(["child-1"]);
      // Joined, not repeated: no extra request before the window.
      expect(children.fn).toHaveBeenCalledTimes(1);
    });

    it("keeps the sub-issue when the older request is cancelled", async () => {
      await inFlight();
      await qc.cancelQueries({ queryKey: key });
      expect(ids()).toEqual(["child-1"]);
    });

    it("does not bring the sub-issue back once it is deleted", async () => {
      const { answers } = await inFlight();
      onIssueDeleted(qc, WS_ID, "child-1");
      expect(ids()).toEqual([]);
      // The older request lands (or was replaced); either way the deletion is
      // newer, and the list stays without it until a request from after it.
      answers[0]!([]);
      await vi.advanceTimersByTimeAsync(0);
      expect(ids()).toEqual([]);
      answers.slice(1).forEach((answer) => answer([]));
      await vi.advanceTimersByTimeAsync(0);
      expect(ids()).toEqual([]);
    });

    it("does not undo this client's detach of the sub-issue", async () => {
      const { answers } = await inFlight();
      // What the update mutation's onMutate does when it moves the issue away.
      qc.setQueryData<Issue[]>(key, (old) => old?.filter((c) => c.id !== "child-1"));
      answers[0]!([]);
      await vi.advanceTimersByTimeAsync(0);
      expect(qc.getQueryState(key)?.fetchStatus).toBe("idle");
      expect(ids()).toEqual([]);
    });

    it("leaves the answer of a request that replaced the older one alone", async () => {
      const { answers } = await inFlight();
      // A remote detach refetches the old parent's children, which replaces
      // the older request with one that began after the sub-issue moved.
      void qc.invalidateQueries({ queryKey: key });
      await vi.advanceTimersByTimeAsync(0);
      expect(answers).toHaveLength(2);
      answers[1]!([]);
      await vi.advanceTimersByTimeAsync(0);
      expect(qc.getQueryState(key)?.fetchStatus).toBe("idle");
      expect(ids()).toEqual([]);
    });
  });

  it("refreshes a single remote write one window later", async () => {
    const facets = observe(facetsKey, { facets: [] }, async () => ({ facets: [] }));
    onIssueCreated(qc, WS_ID, issue("i2"));
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS - 1);
    expect(facets.fn).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(facets.fn).toHaveBeenCalledTimes(1);
  });

  it("refetches nothing while the page is hidden and once when it is shown", async () => {
    const facets = observe(facetsKey, { facets: [] }, async () => ({ facets: [] }));
    focusManager.setFocused(false);
    onCoalescedRefreshFocusChange(qc, false);
    for (let i = 0; i < 20; i++) {
      onIssueCreated(qc, WS_ID, issue(`hidden-${i}`));
      await vi.advanceTimersByTimeAsync(500);
    }
    expect(facets.fn).not.toHaveBeenCalled();
    focusManager.setFocused(true);
    onCoalescedRefreshFocusChange(qc, true);
    await vi.advanceTimersByTimeAsync(0);
    expect(facets.fn).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);
    expect(facets.fn).toHaveBeenCalledTimes(1);
  });

  it("lets this client's own write refresh at once while a window is open", async () => {
    const facets = observe(facetsKey, { facets: [] }, async () => ({ facets: [] }));
    onIssueCreated(qc, WS_ID, issue("remote"));
    await vi.advanceTimersByTimeAsync(100);
    expect(facets.fn).not.toHaveBeenCalled();
    refreshIssueTableQueries(qc, WS_ID);
    flushIssueProjectionRefresh(qc, WS_ID);
    await vi.advanceTimersByTimeAsync(0);
    expect(facets.fn).toHaveBeenCalledTimes(1);
    // The flush answered the remote mark too; the window has nothing left.
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);
    expect(facets.fn).toHaveBeenCalledTimes(1);
  });

  it("restarts a first load that began before this client's own write", async () => {
    let count = 0;
    let finishFirst!: (value: number) => void;
    const fn = vi.fn(async () => count).mockImplementationOnce(
      () => new Promise<number>((resolve) => { finishFirst = resolve; }),
    );
    const observer = new QueryObserver(qc, { queryKey: facetsKey, queryFn: fn });
    unsubscribes.push(observer.subscribe(() => {}));
    expect(fn).toHaveBeenCalledTimes(1);
    // The write lands while the first request is still on the wire, so its
    // response cannot reflect it.
    count = 1;
    refreshIssueTableQueries(qc, WS_ID);
    flushIssueProjectionRefresh(qc, WS_ID);
    await vi.advanceTimersByTimeAsync(0);
    expect(fn).toHaveBeenCalledTimes(2);
    finishFirst(0);
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);
    expect(observer.getCurrentResult().data).toBe(1);
    expect(fn).toHaveBeenCalledTimes(2);
  });

  it("lets a first load that began after the write answer it", async () => {
    qc.setQueryData(facetsKey, { facets: [] });
    refreshIssueTableQueries(qc, WS_ID);
    // A view mounts (or this client refreshes on its own) after the write.
    void qc.invalidateQueries({ queryKey: facetsKey });
    const fn = vi.fn(async () => ({ facets: [] }));
    const observer = new QueryObserver(qc, { queryKey: facetsKey, queryFn: fn });
    unsubscribes.push(observer.subscribe(() => {}));
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);
    expect(fn).toHaveBeenCalledTimes(1);
  });

  it("waits for a slow refetch and refreshes once more for writes received meanwhile", async () => {
    let finishSlow!: (value: { facets: never[] }) => void;
    const facets = observe(facetsKey, { facets: [] }, async () => ({ facets: [] }));
    facets.fn.mockImplementationOnce(() => new Promise((resolve) => { finishSlow = resolve; }));
    onIssueCreated(qc, WS_ID, issue("a"));
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
    expect(facets.fn).toHaveBeenCalledTimes(1);
    for (let i = 0; i < 10; i++) {
      onIssueCreated(qc, WS_ID, issue(`b-${i}`));
      await vi.advanceTimersByTimeAsync(300);
    }
    expect(facets.fn).toHaveBeenCalledTimes(1);
    finishSlow({ facets: [] });
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
    expect(facets.fn).toHaveBeenCalledTimes(2);
  });

  it("marks a query that lost its observers stale instead of fetching it", async () => {
    const facets = observe(facetsKey, { facets: [] }, async () => ({ facets: [] }));
    onIssueCreated(qc, WS_ID, issue("c"));
    unsubscribes.splice(0).forEach((unsubscribe) => unsubscribe());
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
    expect(facets.fn).not.toHaveBeenCalled();
    expect(qc.getQueryState(facetsKey)?.isInvalidated).toBe(true);
  });

  it("keeps each workspace's refresh to its own queries", async () => {
    const otherKey = issueKeys.tableFacets("ws-2", { query: spec, facets: [{ kind: "status" }] });
    qc.setQueryData(facetsKey, { facets: [] });
    qc.setQueryData(otherKey, { facets: [] });
    onIssueCreated(qc, WS_ID, issue("d"));
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
    expect(qc.getQueryState(facetsKey)?.isInvalidated).toBe(true);
    expect(qc.getQueryState(otherKey)?.isInvalidated).toBe(false);
  });

  describe("a view with more groups than one page", () => {
    const groupsKey = issueKeys.tableGroups(WS_ID, spec, { kind: "status" });

    /** A loaded first page of groups whose count is `count` at request time. */
    async function observeGroups(next: { count: number; pageDelay?: number }) {
      const fn = vi.fn(async ({ pageParam }: { pageParam: number }) => {
        if (pageParam > 0 && next.pageDelay) await new Promise((resolve) => setTimeout(resolve, next.pageDelay));
        return { page: pageParam, count: next.count };
      });
      const observer = new InfiniteQueryObserver(qc, {
        queryKey: groupsKey,
        queryFn: fn,
        initialPageParam: 0,
        getNextPageParam: (last: { page: number }) => last.page + 1,
      });
      unsubscribes.push(observer.subscribe(() => {}));
      await vi.advanceTimersByTimeAsync(0);
      fn.mockClear();
      return { fn, observer };
    }

    it("still refreshes the shown pages when the next page loads after a write", async () => {
      const next = { count: 0 };
      const groups = await observeGroups(next);
      next.count = 1;
      onIssueCreated(qc, WS_ID, issue("g1"));
      await vi.advanceTimersByTimeAsync(100);
      await groups.observer.fetchNextPage();
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
      const pages = groups.observer.getCurrentResult().data?.pages;
      expect(pages).toEqual([{ page: 0, count: 1 }, { page: 1, count: 1 }]);
    });

    it("lets a next page in flight land, then refreshes every page", async () => {
      const next = { count: 0, pageDelay: 1_500 };
      const groups = await observeGroups(next);
      void groups.observer.fetchNextPage();
      await vi.advanceTimersByTimeAsync(100);
      next.count = 1;
      onIssueCreated(qc, WS_ID, issue("g2"));
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS);
      // The page load is not cancelled by the refresh that came due.
      expect(groups.fn).toHaveBeenCalledTimes(1);
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2 + next.pageDelay);
      const pages = groups.observer.getCurrentResult().data?.pages;
      expect(pages).toEqual([{ page: 0, count: 1 }, { page: 1, count: 1 }]);
    });
  });

  it("drops queued refreshes when discarded", async () => {
    const facets = observe(facetsKey, { facets: [] }, async () => ({ facets: [] }));
    onIssueCreated(qc, WS_ID, issue("e"));
    discardCoalescedRefreshes(qc);
    await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 2);
    expect(facets.fn).not.toHaveBeenCalled();
  });
});

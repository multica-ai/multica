// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryObserver } from "@tanstack/react-query";
import { createQueryClient } from "../query-client";
import { discardCoalescedRefreshes, flushCoalescedRefresh } from "../realtime/coalesced-refresh";
import { childIssuesOptions, issueDetailOptions, issueKeys } from "./queries";
import { refreshRelationsAfterIssueUpdated } from "./relation-refresh";
import { onIssueCreated, onIssueUpdated } from "./ws-updaters";
import type { Issue } from "../types";

const WS_ID = "ws-1";
const PARENT_ID = "parent";
const key = issueKeys.children(WS_ID, PARENT_ID);

function child(id: string, revision = 1): Issue {
  return { id, workspace_id: WS_ID, title: id, status: "todo", parent_issue_id: PARENT_ID, revision } as Issue;
}

describe("children list outdated by a remote sub-issue", () => {
  let qc: QueryClient;
  let server: Issue[];
  let unsubscribe: () => void;
  let observer: QueryObserver<Issue[], Error, Issue[], Issue[], typeof key>;

  /** The parent's page, with the children list loaded. */
  function openParent(loaded: Issue[]) {
    server = [...loaded];
    qc.setQueryData(key, loaded);
    observer = new QueryObserver(qc, {
      ...childIssuesOptions(WS_ID, PARENT_ID),
      queryFn: async () => {
        const snapshot = [...server];
        await new Promise((r) => setTimeout(r, 250));
        return snapshot;
      },
      refetchOnMount: false,
    });
    unsubscribe = observer.subscribe(() => {});
  }

  /** Another client creates a sub-issue; this tab also has its detail cached. */
  function createRemotely(issue: Issue) {
    server.push(issue);
    qc.setQueryData(issueKeys.detail(WS_ID, issue.id), issue);
    onIssueCreated(qc, WS_ID, issue);
  }

  const outdated = () => observer.getCurrentResult().isStale;

  beforeEach(() => {
    vi.useFakeTimers();
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  });

  afterEach(() => {
    unsubscribe();
    discardCoalescedRefreshes(qc);
    qc.clear();
    vi.useRealTimers();
  });

  it("stays outdated when an update to the new sub-issue rewrites the empty list", () => {
    openParent([]);
    createRemotely(child("c1"));
    expect(outdated()).toBe(true);
    // The update finds the parent through the cached detail and maps the
    // empty list, which writes it back unchanged.
    onIssueUpdated(qc, WS_ID, { id: "c1", title: "renamed", revision: 2 });
    expect(qc.getQueryData(key)).toEqual([]);
    expect(outdated()).toBe(true);
  });

  it("stays outdated when a sub-issue already listed is patched", () => {
    openParent([child("c1")]);
    qc.setQueryData(issueKeys.detail(WS_ID, "c1"), child("c1"));
    createRemotely(child("c2"));
    onIssueUpdated(qc, WS_ID, { id: "c1", title: "renamed", revision: 2 });
    expect(qc.getQueryData<Issue[]>(key)?.[0]?.title).toBe("renamed");
    expect(outdated()).toBe(true);
  });

  it("stays outdated when a request from before the sub-issue is cancelled", async () => {
    openParent([]);
    void observer.refetch();
    createRemotely(child("c1"));
    await qc.cancelQueries({ queryKey: key });
    expect(qc.getQueryState(key)?.fetchStatus).toBe("idle");
    expect(outdated()).toBe(true);
  });

  it("settles once a request that began after the sub-issue lands", async () => {
    openParent([]);
    createRemotely(child("c1"));
    void observer.refetch();
    await vi.advanceTimersByTimeAsync(250);
    expect(qc.getQueryData<Issue[]>(key)).toHaveLength(1);
    expect(outdated()).toBe(false);
    // Later writes leave a settled list alone.
    onIssueUpdated(qc, WS_ID, { id: "c1", title: "renamed", revision: 2 });
    expect(outdated()).toBe(false);
  });
});

// Opening the parent refetches the list only when it reads as outdated, so an
// invalidation has to survive the cache patches that land while it is closed.
describe("children list invalidated while the parent is closed", () => {
  const c1 = child("c1");
  const c2 = child("c2");
  let qc: QueryClient;
  let fetchChildren: ReturnType<typeof vi.fn<() => Promise<Issue[]>>>;

  function open() {
    const observer = new QueryObserver(qc, { ...childIssuesOptions(WS_ID, PARENT_ID), queryFn: fetchChildren });
    return { observer, close: observer.subscribe(() => {}) };
  }

  beforeEach(() => {
    qc = createQueryClient();
    fetchChildren = vi.fn(async () => [c1]);
  });

  afterEach(() => {
    discardCoalescedRefreshes(qc);
    qc.clear();
  });

  it.each<[string, () => void]>([
    ["a reconnect or workspace switch", () => void qc.invalidateQueries({ queryKey: issueKeys.all(WS_ID) })],
    [
      "a sub-issue moved under the parent",
      () => onIssueUpdated(qc, WS_ID, { ...c2, revision: 2 }, { parentChanged: true, prevParentIssueId: null }),
    ],
  ])("refetches once on open after %s, even when a listed sub-issue was patched since", async (_, invalidate) => {
    const first = open();
    await vi.waitFor(() => expect(first.observer.getCurrentResult().data).toEqual([c1]));
    first.close();

    fetchChildren.mockResolvedValue([c1, c2]);
    invalidate();
    onIssueUpdated(qc, WS_ID, { id: "c1", title: "renamed", revision: 2 }, { parentChanged: false, prevParentIssueId: PARENT_ID });
    expect(qc.getQueryData<Issue[]>(key)?.map((issue) => issue.title)).toEqual(["renamed"]);
    expect(fetchChildren).toHaveBeenCalledTimes(1);

    const second = open();
    expect(second.observer.getCurrentResult().isStale).toBe(true);
    await vi.waitFor(() => expect(second.observer.getCurrentResult().data).toEqual([c1, c2]));
    expect(second.observer.getCurrentResult().isStale).toBe(false);
    second.close();

    open().close();
    expect(fetchChildren).toHaveBeenCalledTimes(2);
  });

  it("settles a first load the invalidation joined", async () => {
    let land = (_: Issue[]) => {};
    fetchChildren.mockImplementation(() => new Promise((resolve) => { land = resolve; }));
    const { observer, close } = open();
    void qc.invalidateQueries({ queryKey: issueKeys.all(WS_ID) });
    land([]);
    await vi.waitFor(() => expect(observer.getCurrentResult().data).toEqual([]));
    expect(fetchChildren).toHaveBeenCalledTimes(1);
    expect(observer.getCurrentResult().isStale).toBe(false);
    close();
  });
});

// Opening an issue again reuses its cached detail unless it reads as outdated,
// so an invalidation has to survive the updates patched in while it is closed.
describe("issue detail invalidated while the issue is closed", () => {
  const blocker = { id: "blocker", workspace_id: WS_ID, title: "blocker", status: "in_progress", revision: 1 } as Issue;
  const blockedBy = (status: Issue["status"]) =>
    [{ id: blocker.id, identifier: "MUL-1", title: blocker.title, status }] as Issue["blocked_by"];
  const waiting = {
    id: "waiting",
    workspace_id: WS_ID,
    title: "waiting",
    status: "todo",
    blocked_by: blockedBy("in_progress"),
    revision: 1,
  } as Issue;
  const current = { ...waiting, status: "in_progress", blocked_by: blockedBy("done"), revision: 2 } as Issue;
  let qc: QueryClient;
  let fetchDetail: ReturnType<typeof vi.fn<() => Promise<Issue>>>;

  function open() {
    const observer = new QueryObserver(qc, { ...issueDetailOptions(WS_ID, waiting.id), queryFn: fetchDetail });
    return { observer, close: observer.subscribe(() => {}) };
  }

  async function openAndClose() {
    const { observer, close } = open();
    await vi.waitFor(() => expect(observer.getCurrentResult().data).toEqual(waiting));
    close();
  }

  // The broadcast's blockers are the writer's view and are not applied.
  const updateIssue = () => onIssueUpdated(qc, WS_ID, { ...current, blocked_by: [] }, { statusChanged: true });

  beforeEach(() => {
    qc = createQueryClient();
    fetchDetail = vi.fn(async () => waiting);
  });

  afterEach(() => {
    discardCoalescedRefreshes(qc);
    qc.clear();
  });

  it.each<[string, () => Promise<void>]>([
    ["a reconnect or workspace switch", () => qc.invalidateQueries({ queryKey: issueKeys.all(WS_ID) })],
    [
      "its blocker being done",
      () => {
        const issue = { ...blocker, status: "done", revision: 2 } as Issue;
        refreshRelationsAfterIssueUpdated(qc, WS_ID, { issue, status_changed: true });
        return flushCoalescedRefresh(qc, WS_ID);
      },
    ],
  ])("refetches once on open after %s, even when the issue was updated since", async (_, invalidate) => {
    await openAndClose();
    fetchDetail.mockResolvedValue(current);
    await invalidate();
    updateIssue();
    expect(fetchDetail).toHaveBeenCalledTimes(1);

    const again = open();
    await vi.waitFor(() => expect(again.observer.getCurrentResult().data).toEqual(current));
    again.close();

    open().close();
    expect(fetchDetail).toHaveBeenCalledTimes(2);
  });

  it("reuses the detail when the issue was only updated", async () => {
    await openAndClose();
    updateIssue();

    const again = open();
    expect(again.observer.getCurrentResult().data?.status).toBe("in_progress");
    again.close();
    expect(fetchDetail).toHaveBeenCalledTimes(1);
  });
});

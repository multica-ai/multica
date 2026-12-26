/**
 * @vitest-environment jsdom
 */
import { focusManager, QueryClient, QueryClientProvider, QueryObserver, type QueryKey } from "@tanstack/react-query";
import { act, cleanup, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import type { WSClient } from "../api/ws-client";
import { issueKeys, stageOrderOptions } from "../issues/queries";
import { projectKeys } from "../projects/queries";
import type { Issue, IssueBlocker, ListIssuesCache } from "../types";
import { COALESCED_REFRESH_WINDOW_MS } from "./coalesced-refresh";
import { useRealtimeSync, type RealtimeSyncStores } from "./use-realtime-sync";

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

const WS = "ws-1";

const stores = {
  authStore: Object.assign(() => ({}), {
    getState: () => ({ user: { id: "u1" } }),
    subscribe: () => () => {},
    setState: () => {},
    destroy: () => {},
  }),
} as unknown as RealtimeSyncStores;

function issue(id: string, patch: Partial<Issue> = {}): Issue {
  return {
    id,
    workspace_id: WS,
    number: 1,
    identifier: `MUL-${id}`,
    title: id,
    description: null,
    status: "todo",
    status_category: "unstarted",
    priority: "none",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "u1",
    parent_issue_id: null,
    project_id: null,
    position: 0,
    stage: null,
    start_date: null,
    due_date: null,
    metadata: {},
    properties: {},
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    revision: 1,
    blocked_by: [],
    blocked_count: 0,
    ...patch,
  } as Issue;
}

function ref(target: Issue, via = "manual"): IssueBlocker {
  return {
    id: target.id,
    identifier: target.identifier,
    title: target.title,
    status: target.status,
    via,
    closed: target.status === "done" || target.status === "cancelled",
  };
}

function done(target: Issue): Issue {
  return { ...target, status: "done", status_category: "done", revision: (target.revision ?? 1) + 1 };
}

function bucketed(...issues: Issue[]): ListIssuesCache {
  return { byStatus: { unstarted: { issues, total: issues.length } } };
}

describe("useRealtimeSync — issue relations refresh (MUL-11678)", () => {
  let qc: QueryClient;
  let handlers: Record<string, (payload: unknown) => void>;
  const unsubscribes: (() => void)[] = [];

  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  );

  beforeEach(() => {
    vi.useFakeTimers();
    qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity, refetchOnWindowFocus: false } },
    });
    setApiInstance(new Proxy({}, { get: () => vi.fn(async () => ({})) }) as unknown as ApiClient);
    handlers = {};
    const ws = {
      on: vi.fn((event: string, handler: (payload: unknown) => void) => {
        handlers[event] = handler;
        return () => {};
      }),
      onAny: vi.fn(() => () => {}),
      onReconnect: vi.fn(() => () => {}),
    } as unknown as WSClient;
    renderHook(() => useRealtimeSync(ws, stores), { wrapper });
  });

  afterEach(() => {
    unsubscribes.splice(0).forEach((unsubscribe) => unsubscribe());
    cleanup();
    qc.clear();
    focusManager.setFocused(undefined);
    vi.useRealTimers();
  });

  /** A loaded query a view keeps mounted; `server` is what a refetch returns. */
  function mount<T>(queryKey: QueryKey, cached: T, server: T = cached) {
    qc.setQueryData(queryKey, cached);
    const fetch = vi.fn(async () => server);
    unsubscribes.push(new QueryObserver(qc, { queryKey, queryFn: fetch }).subscribe(() => {}));
    return fetch;
  }

  function emit(event: string, payload: unknown) {
    act(() => handlers[event]!(payload));
  }

  async function advance(ms = COALESCED_REFRESH_WINDOW_MS) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ms);
    });
  }

  const detail = (id: string) => qc.getQueryData<Issue>(issueKeys.detail(WS, id));

  it("refetches a shared stage order without waiting for an issue revision", async () => {
    const children = issueKeys.children(WS, "parent");
    const order = stageOrderOptions(WS, ["parent"]).queryKey;
    mount(children, [issue("a"), issue("b")], [issue("b"), issue("a")]);
    mount(order, ["a", "b"], ["b", "a"]);
    const unrelated = mount(issueKeys.children(WS, "other"), [issue("c")]);
    emit("issue:stage_order_changed", { issue_id: "parent" });
    await advance();
    expect(qc.getQueryData<Issue[]>(children)?.map(({ id }) => id)).toEqual(["b", "a"]);
    expect(qc.getQueryData(order)).toEqual(["b", "a"]);
    expect(unrelated).not.toHaveBeenCalled();
  });

  it("refetches only the issues that list a changed issue, not every mounted issue query", async () => {
    const blocker = issue("blocker");
    const changed = issue("changed", { blocked_by: [ref(blocker)], blocked_count: 1 });
    const waiting = issue("waiting", { blocked_by: [ref(changed)], blocked_count: 1 });
    const blockerWithEdge = { ...blocker, blocking: [ref(changed)] };
    const unrelated = issue("unrelated");

    const fetchChanged = mount(issueKeys.detail(WS, changed.id), { ...changed, blocking: [ref(waiting)] });
    const fetchWaiting = mount(issueKeys.detail(WS, waiting.id), waiting);
    const fetchBlocker = mount(issueKeys.detail(WS, blocker.id), blockerWithEdge);
    const fetchListWithWaiting = mount(issueKeys.myListSorted(WS, "assigned", { assignee_id: "u1" }), bucketed(waiting));
    const fetchDuplicates = mount(issueKeys.duplicates(WS, "duplicate"), { duplicate_of: changed, duplicates: [] });
    // Everything an open issue page, a pinned issue or a mention chip keeps
    // mounted for an issue that has nothing to do with the change.
    const unrelatedFetches = [
      mount(issueKeys.detail(WS, unrelated.id), unrelated),
      mount(issueKeys.detail(WS, unrelated.identifier), unrelated),
      mount(issueKeys.identifier(WS, unrelated.identifier), unrelated),
      mount(issueKeys.duplicates(WS, unrelated.id), { duplicate_of: null, duplicates: [] }),
      mount(issueKeys.environments(WS, unrelated.id), { environments: [], pending_starts: [] }),
      mount(issueKeys.children(WS, unrelated.id), [] as Issue[]),
      mount(issueKeys.myListSorted(WS, "assigned", { assignee_id: "u2" }), bucketed(unrelated)),
    ];

    emit("issue:updated", { issue: done(changed), status_changed: true });
    // Nothing refetches outside the coalesced window.
    expect(fetchWaiting).not.toHaveBeenCalled();
    await advance();

    expect(fetchWaiting).toHaveBeenCalledTimes(1);
    expect(fetchBlocker).toHaveBeenCalledTimes(1);
    expect(fetchListWithWaiting).toHaveBeenCalledTimes(1);
    expect(fetchDuplicates).toHaveBeenCalledTimes(1);
    // The changed issue was patched from the event.
    expect(fetchChanged).not.toHaveBeenCalled();
    expect(detail(changed.id)?.status).toBe("done");
    for (const fetch of unrelatedFetches) expect(fetch).not.toHaveBeenCalled();
  });

  // The duplicate's page reads the original from `duplicate_of`; the original's
  // sidebar lists the duplicate from the duplicates query.
  it.each([
    ["changes status", { status: "done" as const }, { status_changed: true }],
    ["is renamed", { title: "Renamed" }, { title_changed: true }],
  ])("refreshes both ends of a duplicate mark when the other issue %s", async (_change, patch, flags) => {
    const mark = (target: Issue) => ({ id: target.id, identifier: target.identifier, title: target.title, status: target.status });
    const original = issue("original");
    const duplicate = issue("duplicate", { status: "cancelled", duplicate_of: mark(original) });
    const updated = { ...original, ...patch, revision: 2 };
    const fetchDuplicate = mount(issueKeys.detail(WS, duplicate.id), duplicate, { ...duplicate, duplicate_of: mark(updated) });
    // The changed issue is itself listed as a duplicate of another one.
    const root = issue("root");
    const fetchRootDuplicates = mount(
      issueKeys.duplicates(WS, root.id),
      { duplicate_of: null, duplicates: [original] },
      { duplicate_of: null, duplicates: [updated] },
    );
    const unrelated = issue("unrelated", { status: "cancelled", duplicate_of: mark(root) });
    const fetchUnrelated = mount(issueKeys.detail(WS, unrelated.id), unrelated);

    emit("issue:updated", { issue: updated, ...flags });
    await advance();

    expect(fetchDuplicate).toHaveBeenCalledTimes(1);
    expect(detail(duplicate.id)?.duplicate_of).toMatchObject(patch);
    expect(fetchRootDuplicates).toHaveBeenCalledTimes(1);
    expect(fetchUnrelated).not.toHaveBeenCalled();
  });

  it("drops the original from its duplicate once the original is deleted", async () => {
    const original = issue("original");
    const duplicate = issue("duplicate", {
      status: "cancelled",
      duplicate_of: { id: original.id, identifier: original.identifier, title: original.title, status: original.status },
    });
    mount(issueKeys.detail(WS, duplicate.id), duplicate, { ...duplicate, duplicate_of: null });

    emit("issue:deleted", { issue_id: original.id });
    await advance();

    expect(detail(duplicate.id)?.duplicate_of).toBeNull();
  });

  it("shows a blocked issue unblocked once its blocker is done", async () => {
    const blocker = issue("blocker");
    const waiting = issue("waiting", { blocked_by: [ref(blocker)], blocked_count: 1 });
    const unblocked = { ...waiting, blocked_by: [ref(done(blocker))], blocked_count: 0 };
    mount(issueKeys.detail(WS, waiting.id), waiting, unblocked);
    const listKey = issueKeys.myListSorted(WS, "assigned", { assignee_id: "u1" });
    mount(listKey, bucketed(waiting), bucketed(unblocked));

    emit("issue:updated", { issue: done(blocker), status_changed: true });
    await advance();

    expect(detail(waiting.id)).toMatchObject({ blocked_count: 0, blocked_by: [{ id: blocker.id, closed: true }] });
    expect(qc.getQueryData<ListIssuesCache>(listKey)?.byStatus.unstarted?.issues[0]?.blocked_count).toBe(0);
  });

  it("shows a renamed blocker's new title on the issues that list it", async () => {
    const blocker = issue("blocker");
    const renamed = { ...blocker, title: "Renamed", revision: 2 };
    const waiting = issue("waiting", { blocked_by: [ref(blocker)], blocked_count: 1 });
    mount(issueKeys.detail(WS, waiting.id), waiting, { ...waiting, blocked_by: [ref(renamed)] });
    const fetchUnrelated = mount(issueKeys.detail(WS, "unrelated"), issue("unrelated"));

    emit("issue:updated", { issue: renamed, title_changed: true });
    await advance();

    expect(detail(waiting.id)?.blocked_by).toMatchObject([{ id: blocker.id, title: "Renamed" }]);
    expect(fetchUnrelated).not.toHaveBeenCalled();
  });

  it("unblocks the next stage when the earlier stage is done", async () => {
    const parent = issue("parent");
    const first = issue("first", { parent_issue_id: parent.id, stage: 1 });
    const second = issue("second", {
      parent_issue_id: parent.id,
      stage: 2,
      blocked_by: [ref(first, "stage")],
      blocked_count: 1,
    });
    const secondUnblocked = { ...second, blocked_by: [ref(done(first), "stage")], blocked_count: 0 };
    mount(issueKeys.detail(WS, first.id), { ...first, blocking: [ref(second, "stage")] });
    const fetchSecond = mount(issueKeys.detail(WS, second.id), second, secondUnblocked);
    mount(issueKeys.children(WS, parent.id), [first, second], [done(first), secondUnblocked]);

    emit("issue:updated", { issue: done(first), status_changed: true });
    await advance();

    expect(fetchSecond).toHaveBeenCalledTimes(1);
    expect(detail(second.id)?.blocked_count).toBe(0);
    expect(qc.getQueryData<Issue[]>(issueKeys.children(WS, parent.id))?.map((child) => child.blocked_count)).toEqual([0, 0]);
  });

  it("updates the parent's sub-issue list and progress when a sub-issue is done", async () => {
    const parent = issue("parent");
    const child = issue("child", { parent_issue_id: parent.id });
    mount(issueKeys.children(WS, parent.id), [child], [done(child)]);
    const fetchProgress = mount(
      issueKeys.childProgress(WS),
      { progress: [{ parent_issue_id: parent.id, done: 0, total: 1 }] },
      { progress: [{ parent_issue_id: parent.id, done: 1, total: 1 }] },
    );
    const fetchParent = mount(issueKeys.detail(WS, parent.id), parent);

    emit("issue:updated", { issue: done(child), status_changed: true });
    await advance();

    expect(qc.getQueryData<Issue[]>(issueKeys.children(WS, parent.id))?.[0]?.status).toBe("done");
    expect(fetchProgress).toHaveBeenCalled();
    expect(qc.getQueryData(issueKeys.childProgress(WS))).toEqual({
      progress: [{ parent_issue_id: parent.id, done: 1, total: 1 }],
    });
    expect(fetchParent).not.toHaveBeenCalled();
  });

  it.each([
    { to: "new-parent", label: "to another parent" },
    { to: null, label: "out of its parent" },
  ])("refreshes both parents when a sub-issue the client never loaded moves $label", async ({ to }) => {
    const moved = issue("moved", { parent_issue_id: "old-parent" });
    const sibling = issue("sibling", { parent_issue_id: "old-parent" });
    const fetchOld = mount(issueKeys.children(WS, "old-parent"), [moved, sibling], [sibling]);
    const fetchNew = mount(issueKeys.children(WS, "new-parent"), [] as Issue[]);
    const fetchProgress = mount(issueKeys.childProgress(WS), { progress: [] });

    emit("issue:updated", {
      issue: { ...moved, parent_issue_id: to, revision: 2 },
      parent_changed: true,
      prev_parent_issue_id: "old-parent",
    });
    await advance();

    expect(fetchOld).toHaveBeenCalledTimes(1);
    expect(qc.getQueryData<Issue[]>(issueKeys.children(WS, "old-parent"))).toEqual([sibling]);
    expect(fetchNew).toHaveBeenCalledTimes(to ? 1 : 0);
    expect(fetchProgress).toHaveBeenCalledTimes(1);
  });

  it("refreshes the staged siblings under the new parent when a staged sub-issue moves in", async () => {
    const moved = issue("moved", { parent_issue_id: "old-parent", stage: 1 });
    const later = issue("later", { parent_issue_id: "new-parent", stage: 2 });
    const unstaged = issue("unstaged", { parent_issue_id: "new-parent" });
    const fetchMoved = mount(issueKeys.detail(WS, moved.id), moved);
    const fetchLater = mount(issueKeys.detail(WS, later.id), later);
    const fetchUnstaged = mount(issueKeys.detail(WS, unstaged.id), unstaged);

    emit("issue:updated", {
      issue: { ...moved, parent_issue_id: "new-parent", revision: 2 },
      parent_changed: true,
      prev_parent_issue_id: "old-parent",
    });
    await advance();

    expect(fetchMoved).toHaveBeenCalledTimes(1);
    expect(fetchLater).toHaveBeenCalledTimes(1);
    expect(fetchUnstaged).not.toHaveBeenCalled();
  });

  it("refreshes both ends of a blocker edit, and only the details of the blockers", async () => {
    const removed = issue("removed");
    const added = issue("added");
    const changed = issue("changed", { blocked_by: [ref(removed)], blocked_count: 1 });
    const fetchChanged = mount(issueKeys.detail(WS, changed.id), changed);
    const fetchRemoved = mount(issueKeys.detail(WS, removed.id), { ...removed, blocking: [ref(changed)] });
    const fetchAdded = mount(issueKeys.detail(WS, added.id), { ...added, blocking: [] });
    const fetchListWithAdded = mount(issueKeys.myListSorted(WS, "assigned", { assignee_id: "u1" }), bucketed(added));
    const fetchUnrelated = mount(issueKeys.detail(WS, "unrelated"), issue("unrelated"));

    emit("issue:updated", {
      issue: { ...changed, blocked_by: [ref(added)], blocked_count: 1, revision: 2 },
      blockers_changed: true,
    });
    await advance();

    expect(fetchChanged).toHaveBeenCalledTimes(1);
    expect(fetchRemoved).toHaveBeenCalledTimes(1);
    expect(fetchAdded).toHaveBeenCalledTimes(1);
    expect(fetchListWithAdded).not.toHaveBeenCalled();
    expect(fetchUnrelated).not.toHaveBeenCalled();
  });

  it.each([
    { projectsLoaded: true, refetchesPublicElsewhere: 0 },
    { projectsLoaded: false, refetchesPublicElsewhere: 1 },
  ])(
    "refreshes a private blocker in another project, which the broadcast leaves out (project list loaded: $projectsLoaded)",
    async ({ projectsLoaded, refetchesPublicElsewhere }) => {
      if (projectsLoaded) {
        qc.setQueryData(projectKeys.list(WS), {
          projects: [
            { id: "secret", visibility: "private" },
            { id: "public", visibility: "workspace" },
            { id: "public-2", visibility: "workspace" },
          ],
          total: 3,
        });
      }
      const changed = issue("changed", { project_id: "public" });
      const fetchHidden = mount(issueKeys.detail(WS, "hidden"), { ...issue("hidden", { project_id: "secret" }), blocking: [] });
      const fetchElsewhere = mount(issueKeys.detail(WS, "elsewhere"), issue("elsewhere", { project_id: "public-2" }));
      const fetchSameProject = mount(issueKeys.detail(WS, "same"), issue("same", { project_id: "public" }));
      const fetchNoProject = mount(issueKeys.detail(WS, "loose"), issue("loose"));

      // What the server sends when the added blocker sits in a private
      // project other than the issue's: its blocked_by leaves it out and no
      // other key names it.
      emit("issue:updated", {
        issue: { ...changed, blocked_by: [], blocked_count: 1, revision: 2 },
        blockers_changed: true,
      });
      await advance();

      expect(fetchHidden).toHaveBeenCalledTimes(1);
      expect(fetchElsewhere).toHaveBeenCalledTimes(refetchesPublicElsewhere);
      expect(fetchSameProject).not.toHaveBeenCalled();
      expect(fetchNoProject).not.toHaveBeenCalled();
    },
  );

  it("refreshes the staged siblings and the blockers of a new sub-issue", async () => {
    const blocker = issue("blocker");
    const earlier = issue("earlier", { parent_issue_id: "parent", stage: 1 });
    const fetchBlocker = mount(issueKeys.detail(WS, blocker.id), { ...blocker, blocking: [] });
    const fetchEarlier = mount(issueKeys.detail(WS, earlier.id), { ...earlier, blocking: [] });
    const fetchUnrelated = mount(issueKeys.detail(WS, "unrelated"), issue("unrelated"));

    emit("issue:created", {
      issue: issue("new", { parent_issue_id: "parent", stage: 2, blocked_by: [ref(blocker), ref(earlier, "stage")] }),
    });
    await advance();

    expect(fetchBlocker).toHaveBeenCalledTimes(1);
    expect(fetchEarlier).toHaveBeenCalledTimes(1);
    expect(fetchUnrelated).not.toHaveBeenCalled();
  });

  it("refreshes the issues that listed a deleted issue and its detached sub-issues", async () => {
    const deleted = issue("deleted");
    const waiting = issue("waiting", { blocked_by: [ref(deleted)], blocked_count: 1 });
    const staged = issue("staged", { parent_issue_id: deleted.id, stage: 2 });
    mount(issueKeys.detail(WS, deleted.id), deleted);
    const fetchWaiting = mount(issueKeys.detail(WS, waiting.id), waiting);
    const fetchStaged = mount(issueKeys.detail(WS, staged.id), staged);
    const fetchUnrelated = mount(issueKeys.detail(WS, "unrelated"), issue("unrelated"));

    emit("issue:deleted", { issue_id: deleted.id });
    await advance();

    expect(fetchWaiting).toHaveBeenCalledTimes(1);
    expect(fetchStaged).toHaveBeenCalledTimes(1);
    expect(fetchUnrelated).not.toHaveBeenCalled();
  });

  it("holds a hidden page's relation refetches until it is shown", async () => {
    const blocker = issue("blocker");
    const waiting = issue("waiting", { blocked_by: [ref(blocker)], blocked_count: 1 });
    const fetchWaiting = mount(issueKeys.detail(WS, waiting.id), waiting);
    await act(async () => focusManager.setFocused(false));

    emit("issue:updated", { issue: done(blocker), status_changed: true });
    await advance(10_000);
    expect(fetchWaiting).not.toHaveBeenCalled();

    await act(async () => focusManager.setFocused(true));
    await advance(0);
    expect(fetchWaiting).toHaveBeenCalledTimes(1);
  });
});

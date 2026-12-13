// @vitest-environment jsdom

import { QueryClient, QueryClientProvider, QueryObserver } from "@tanstack/react-query";
import { cleanup, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { WSClient } from "../api/ws-client";
import { issueKeys } from "../issues/queries";
import { TASK_USAGE_REFRESH_WINDOW_MS, useRealtimeSync, type RealtimeSyncStores } from "./use-realtime-sync";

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
vi.mock("../search-index/instance", () => ({ forgetLocalSearchIndex: vi.fn(async () => undefined) }));

function createMockWs(): WSClient {
  return {
    on: vi.fn(() => () => {}),
    onAny: vi.fn(() => () => {}),
    onReconnect: vi.fn(() => () => {}),
  } as unknown as WSClient;
}

function createStores(): RealtimeSyncStores {
  return {
    authStore: Object.assign(() => ({}), {
      getState: () => ({ user: { id: "u1" } }),
      subscribe: () => () => {},
      setState: () => {},
      destroy: () => {},
    }),
  } as unknown as RealtimeSyncStores;
}

describe("useRealtimeSync — chat-session task invalidation", () => {
  let qc: QueryClient;
  let ws: WSClient;
  let invalidate: ReturnType<typeof vi.spyOn>;

  beforeEach(() => {
    vi.useFakeTimers();
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    ws = createMockWs();
    invalidate = vi.spyOn(qc, "invalidateQueries");
    renderHook(() => useRealtimeSync(ws, createStores()), {
      wrapper: function Wrapper({ children }: { children: ReactNode }) {
        return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
      },
    });
    invalidate.mockClear();
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    vi.useRealTimers();
  });

  function emit(type: string, payload: unknown) {
    const onAny = vi.mocked(ws.onAny).mock.calls[0]?.[0];
    if (!onAny) throw new Error("onAny handler was not registered");
    onAny({ type, payload } as never);
  }

  function seedIssues(...issueIds: string[]) {
    for (const issueId of issueIds) {
      qc.setQueryData(issueKeys.tasks(issueId), []);
      qc.setQueryData(issueKeys.usage(issueId), {});
    }
  }

  it.each([undefined, ""])("does not invalidate issue caches for a chat-session task with %s issue_id", (issueId) => {
    seedIssues("issue-1", "issue-2");
    invalidate.mockClear();

    emit("task:completed", {
      task_id: "chat-task",
      chat_session_id: "chat-1",
      ...(issueId === undefined ? {} : { issue_id: issueId }),
    });
    vi.advanceTimersByTime(100);

    expect(invalidate).not.toHaveBeenCalledWith({ queryKey: issueKeys.tasksAll() });
    expect(invalidate).not.toHaveBeenCalledWith({ queryKey: issueKeys.usageAll() });
    expect(qc.getQueryState(issueKeys.tasks("issue-1"))?.isInvalidated).toBe(false);
    expect(qc.getQueryState(issueKeys.usage("issue-1"))?.isInvalidated).toBe(false);
    expect(qc.getQueryState(issueKeys.tasks("issue-2"))?.isInvalidated).toBe(false);
    expect(qc.getQueryState(issueKeys.usage("issue-2"))?.isInvalidated).toBe(false);
  });

  it("retains prefix invalidation for task events without issue_id, doc_id, or chat_session_id", () => {
    seedIssues("issue-1", "issue-2");
    invalidate.mockClear();

    emit("task:completed", { task_id: "legacy-task" });
    vi.advanceTimersByTime(100);

    expect(invalidate).toHaveBeenCalledWith({ queryKey: issueKeys.tasksAll() });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: issueKeys.usageAll() });
    expect(qc.getQueryState(issueKeys.tasks("issue-1"))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(issueKeys.usage("issue-2"))?.isInvalidated).toBe(true);
  });
});

describe("useRealtimeSync — issue run refresh scope and rate (MUL-11005)", () => {
  let qc: QueryClient;
  let ws: WSClient;
  let invalidate: ReturnType<typeof vi.spyOn>;

  beforeEach(() => {
    vi.useFakeTimers();
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    ws = createMockWs();
    invalidate = vi.spyOn(qc, "invalidateQueries");
    renderHook(() => useRealtimeSync(ws, createStores()), {
      wrapper: function Wrapper({ children }: { children: ReactNode }) {
        return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
      },
    });
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    vi.useRealTimers();
  });

  function emit(type: string, payload: unknown) {
    const onAny = vi.mocked(ws.onAny).mock.calls[0]?.[0];
    if (!onAny) throw new Error("onAny handler was not registered");
    onAny({ type, payload } as never);
  }

  function seedSubtrees() {
    // "parent" lists the child's run; "elsewhere" is another parent's log.
    qc.setQueryData(issueKeys.subtreeTasks("parent"), [{ id: "run-1", issue_id: "child" }]);
    qc.setQueryData([...issueKeys.subtreeTasks("parent"), "history"], [{ id: "run-1", issue_id: "child" }]);
    qc.setQueryData(issueKeys.subtreeTasks("elsewhere"), [{ id: "run-9", issue_id: "other" }]);
  }

  const invalidated = (key: readonly unknown[]) => qc.getQueryState(key)?.isInvalidated;

  it.each(["task:usage", "task:dispatch", "task:running", "task:coalesced", "task:completed", "task:failed", "task:cancelled"])(
    "%s refetches only subtree logs that already list the run",
    (type) => {
      seedSubtrees();
      emit(type, { task_id: "run-1", issue_id: "child" });
      vi.advanceTimersByTime(100);

      expect(invalidated(issueKeys.subtreeTasks("parent"))).toBe(true);
      expect(invalidated([...issueKeys.subtreeTasks("parent"), "history"])).toBe(true);
      expect(invalidated(issueKeys.subtreeTasks("elsewhere"))).toBe(false);
    },
  );

  it("task:queued still refetches every subtree log, since the run can be new to any of them", () => {
    seedSubtrees();
    emit("task:queued", { task_id: "run-2", issue_id: "child" });
    vi.advanceTimersByTime(100);

    expect(invalidated(issueKeys.subtreeTasks("parent"))).toBe(true);
    expect(invalidated(issueKeys.subtreeTasks("elsewhere"))).toBe(true);
  });

  it("merges an issue's runs from events coalesced into one refresh", () => {
    seedSubtrees();
    qc.setQueryData(issueKeys.subtreeTasks("elsewhere"), [{ id: "run-2", issue_id: "child" }]);
    emit("task:running", { task_id: "run-2", issue_id: "child" });
    emit("task:running", { task_id: "run-1", issue_id: "child" });
    vi.advanceTimersByTime(100);

    expect(invalidated(issueKeys.subtreeTasks("parent"))).toBe(true);
    expect(invalidated(issueKeys.subtreeTasks("elsewhere"))).toBe(true);
  });

  // The subtree request started by task:queued can still be in flight when the
  // run is claimed; it was answered before the claim, so it must be restarted.
  function observeSlowSubtree() {
    const server = { status: "queued" };
    const queryFn = vi.fn(async () => {
      const status = server.status;
      await new Promise((resolve) => setTimeout(resolve, 200));
      return [{ id: "run-1", issue_id: "child", status: "completed" }, { id: "run-2", issue_id: "child", status }];
    });
    qc.setQueryData(issueKeys.subtreeTasks("parent"), [{ id: "run-1", issue_id: "child", status: "completed" }]);
    const observer = new QueryObserver(qc, { queryKey: issueKeys.subtreeTasks("parent"), queryFn, staleTime: Infinity });
    const unsubscribe = observer.subscribe(() => {});
    return { server, queryFn, observer, unsubscribe };
  }

  it("restarts an in-flight subtree request for a lifecycle change of a run it does not list yet", async () => {
    const { server, queryFn, observer, unsubscribe } = observeSlowSubtree();
    emit("task:queued", { task_id: "run-2", issue_id: "child" });
    await vi.advanceTimersByTimeAsync(110);
    expect(queryFn).toHaveBeenCalledTimes(1);

    server.status = "failed";
    emit("task:failed", { task_id: "run-2", issue_id: "child" });
    await vi.advanceTimersByTimeAsync(1_000);

    expect(queryFn).toHaveBeenCalledTimes(2);
    expect(observer.getCurrentResult().data?.find((task) => task.id === "run-2")?.status).toBe("failed");
    unsubscribe();
  });

  it("does not restart an in-flight subtree request for a usage report of a run it does not list", async () => {
    const { queryFn, unsubscribe } = observeSlowSubtree();
    emit("task:queued", { task_id: "run-2", issue_id: "child" });
    await vi.advanceTimersByTimeAsync(110);

    emit("task:usage", { task_id: "run-3", issue_id: "child" });
    await vi.advanceTimersByTimeAsync(1_000);

    expect(queryFn).toHaveBeenCalledTimes(1);
    unsubscribe();
  });

  function issueRunRefreshes(issueId: string) {
    const key = JSON.stringify(issueKeys.tasks(issueId));
    return invalidate.mock.calls.filter((call: [{ queryKey?: unknown }, ...unknown[]]) =>
      JSON.stringify(call[0]?.queryKey) === key).length;
  }

  it("refreshes an issue's runs at most once per window for usage reports, first one at once", () => {
    qc.setQueryData(issueKeys.tasks("issue-1"), []);
    const usage = () => emit("task:usage", { task_id: "run-1", issue_id: "issue-1" });

    usage();
    vi.advanceTimersByTime(100);
    expect(issueRunRefreshes("issue-1")).toBe(1);

    // Reports inside the window wait for it to end, then refresh once.
    vi.advanceTimersByTime(29_900);
    usage();
    vi.advanceTimersByTime(29_000);
    usage();
    vi.advanceTimersByTime(900);
    expect(issueRunRefreshes("issue-1")).toBe(1);
    vi.advanceTimersByTime(200);
    expect(issueRunRefreshes("issue-1")).toBe(2);

    // A quiet window ends the throttle, so the next report refreshes at once.
    vi.advanceTimersByTime(TASK_USAGE_REFRESH_WINDOW_MS);
    expect(issueRunRefreshes("issue-1")).toBe(2);
    usage();
    vi.advanceTimersByTime(100);
    expect(issueRunRefreshes("issue-1")).toBe(3);
  });

  it("throttles each issue on its own", () => {
    emit("task:usage", { task_id: "run-1", issue_id: "issue-1" });
    emit("task:usage", { task_id: "run-2", issue_id: "issue-2" });
    vi.advanceTimersByTime(100);

    expect(issueRunRefreshes("issue-1")).toBe(1);
    expect(issueRunRefreshes("issue-2")).toBe(1);
  });

  it("a lifecycle event refreshes at once and resets the usage window", () => {
    emit("task:usage", { task_id: "run-1", issue_id: "issue-1" });
    vi.advanceTimersByTime(10_000);
    emit("task:usage", { task_id: "run-1", issue_id: "issue-1" });
    emit("task:cancelled", { task_id: "run-1", issue_id: "issue-1" });
    vi.advanceTimersByTime(100);
    expect(issueRunRefreshes("issue-1")).toBe(2);

    // The final usage report after the run ended shows at once.
    emit("task:usage", { task_id: "run-1", issue_id: "issue-1" });
    vi.advanceTimersByTime(100);
    expect(issueRunRefreshes("issue-1")).toBe(3);

    // The report held before the cancel does not refresh again later.
    vi.advanceTimersByTime(TASK_USAGE_REFRESH_WINDOW_MS);
    expect(issueRunRefreshes("issue-1")).toBe(3);
  });
});

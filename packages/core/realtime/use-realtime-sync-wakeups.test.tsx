/**
 * @vitest-environment jsdom
 */
import { focusManager, QueryClient, QueryClientProvider, QueryObserver, type QueryKey } from "@tanstack/react-query";
import { act, cleanup, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from "vitest";
import type { WSClient } from "../api/ws-client";
import {
  issueSystemWakeupsOptions,
  issueWakeupsOptions,
  pausedWakeupsOptions,
  workspaceSystemWakeupsOptions,
  workspaceWaitingSummariesOptions,
  workspaceWakeupsInfiniteOptions,
  workspaceWakeupsOptions,
  workspaceWakeupSummariesOptions,
} from "../issues/wakeups";
import type { WorkspaceWakeupFilters } from "../types";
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

const stores = {
  authStore: Object.assign(() => ({}), {
    getState: () => ({ user: { id: "u1" } }),
    subscribe: () => () => {},
    setState: () => {},
    destroy: () => {},
  }),
} as unknown as RealtimeSyncStores;

const filters: WorkspaceWakeupFilters = {
  scope: "all", kind: "all", source: "", search: "", agent_id: "", offset: 0, limit: 50,
};
const KEYS = {
  summaries: workspaceWakeupSummariesOptions("ws-1").queryKey,
  waiting: workspaceWaitingSummariesOptions("ws-1").queryKey,
  paused: pausedWakeupsOptions("ws-1").queryKey,
  automation: workspaceWakeupsOptions("ws-1", filters).queryKey,
  defaults: workspaceSystemWakeupsOptions("ws-1").queryKey,
  rules: issueWakeupsOptions("ws-1", "i-1").queryKey,
  system: issueSystemWakeupsOptions("ws-1", "i-1").queryKey,
  otherRules: issueWakeupsOptions("ws-1", "i-2").queryKey,
  otherSystem: issueSystemWakeupsOptions("ws-1", "i-2").queryKey,
} satisfies Record<string, QueryKey>;
type Name = keyof typeof KEYS;
const OVERVIEWS: Name[] = ["summaries", "waiting", "paused", "automation"];

describe("useRealtimeSync — wakeup rules without polling", () => {
  let qc: QueryClient;

  beforeEach(() => {
    vi.useFakeTimers();
    focusManager.setFocused(true);
    qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    focusManager.setFocused(undefined);
    vi.useRealTimers();
  });

  /** Mounts realtime sync with every wakeup query observed. */
  function mount() {
    const handlers: Record<string, (p: unknown) => void> = {};
    const anyHandlers: ((msg: { type: string; payload: unknown }) => void)[] = [];
    const ws = {
      on: vi.fn((event: string, handler: (p: unknown) => void) => {
        handlers[event] = handler;
        return () => {};
      }),
      onAny: vi.fn((handler: (msg: { type: string; payload: unknown }) => void) => {
        anyHandlers.push(handler);
        return () => {};
      }),
      onReconnect: vi.fn(() => () => {}),
    } as unknown as WSClient;
    renderHook(() => useRealtimeSync(ws, stores), {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={qc}>{children}</QueryClientProvider>
      ),
    });
    const requests = {} as Record<Name, Mock<() => Promise<unknown[]>>>;
    for (const name of Object.keys(KEYS) as Name[]) {
      requests[name] = vi.fn(async () => []);
      qc.setQueryData(KEYS[name], [] as never);
      new QueryObserver(qc, { queryKey: KEYS[name] as QueryKey, queryFn: requests[name] }).subscribe(() => {});
    }
    /** Delivers frames together, then reports how often each query refetched. */
    return async (...frames: [type: string, payload: unknown][]) => {
      act(() => {
        for (const [type, payload] of frames) {
          handlers[type]?.(payload);
          for (const handler of anyHandlers) handler({ type, payload });
        }
      });
      await vi.advanceTimersByTimeAsync(COALESCED_REFRESH_WINDOW_MS * 5);
      const counts: Partial<Record<Name, number>> = {};
      for (const name of Object.keys(KEYS) as Name[]) {
        if (requests[name].mock.calls.length > 0) counts[name] = requests[name].mock.calls.length;
        requests[name].mockClear();
      }
      return counts;
    };
  }
  const once = (...names: Name[]) => Object.fromEntries(names.map((name) => [name, 1]));

  it("refreshes the named issue's rules and the overviews on wakeup:changed", async () => {
    const deliver = mount();
    expect(await deliver(["wakeup:changed", { issue_id: "i-1" }])).toEqual(once(...OVERVIEWS, "rules", "system"));
  });

  it("refreshes every issue's rules when wakeup:changed names none", async () => {
    const deliver = mount();
    expect(await deliver(["wakeup:changed", {}])).toEqual(once(...(Object.keys(KEYS) as Name[])));
  });

  it("reaches the overviews on wakeup activity too", async () => {
    const deliver = mount();
    expect(await deliver(["activity:created", { issue_id: "i-1", entry: { action: "wakeup_paused" } }])).toEqual(
      once(...OVERVIEWS, "rules", "system"),
    );
  });

  it("requests each overview once when a run ends", async () => {
    const deliver = mount();
    const run = { task_id: "t-1", agent_id: "a-1", issue_id: "i-1" };
    expect(await deliver(["task:completed", run])).toEqual(
      once("summaries", "waiting", "automation", "rules", "system"),
    );
  });

  it("follows a run's state on the Automation page, but not its usage reports", async () => {
    const deliver = mount();
    const run = { task_id: "t-1", agent_id: "a-1", issue_id: "i-1" };
    expect(await deliver(["task:queued", run], ["task:dispatch", run], ["task:running", run])).toEqual(
      once("waiting", "automation"),
    );
    expect(await deliver(["task:usage", run])).toEqual({});
  });

  it("follows a sub-issue's run on a parent that waits for delivery", async () => {
    const deliver = mount();
    qc.setQueryData(KEYS.otherSystem, [{ rule: "child_done", timing: "delivered" }] as never);
    const run = { task_id: "t-1", agent_id: "a-1", issue_id: "i-1" };
    expect(await deliver(["task:completed", run])).toEqual(
      once("summaries", "waiting", "automation", "rules", "system", "otherSystem"),
    );
  });

  it("refreshes a closed issue's rules, and nothing on an unrelated edit", async () => {
    const deliver = mount();
    expect(
      await deliver(["issue:updated", { issue: { id: "i-1", status: "done" }, status_changed: true }]),
    ).toEqual(once("waiting", "paused", "automation", "rules", "system"));
    expect(await deliver(["issue:updated", { issue: { id: "i-1", priority: "high" }, priority_changed: true }])).toEqual({});
  });

  it("refreshes the mounted sub-issue rules and the overviews when an issue is deleted", async () => {
    const deliver = mount();
    expect(await deliver(["issue:deleted", { issue_id: "child" }])).toEqual(
      once(...OVERVIEWS, "system", "otherSystem"),
    );
  });

  it("refreshes what issues wait for when a runtime goes online or offline", async () => {
    const deliver = mount();
    expect(await deliver(["daemon:register", {}])).toEqual(once("waiting"));
  });

  it("refreshes every rule when another member leaves, whose rules end with them", async () => {
    const deliver = mount();
    const removed = { member_id: "m-2", user_id: "u2", workspace_id: "ws-1" };
    expect(await deliver(["member:removed", removed])).toEqual(once(...(Object.keys(KEYS) as Name[])));
    expect(await deliver(["member:removed", { ...removed, workspace_id: "ws-2" }])).toEqual({});
  });

  it("makes no request for a page that is not open", async () => {
    const deliver = mount();
    const closed = workspaceWakeupsInfiniteOptions("ws-1", { ...filters, search: "ci" }).queryKey;
    qc.setQueryData(closed, { pages: [], pageParams: [] });
    await deliver(["wakeup:changed", { issue_id: "i-1" }]);
    expect(qc.getQueryState(closed)).toMatchObject({ isInvalidated: true, fetchStatus: "idle", dataUpdateCount: 1 });
  });

  it("leaves refreshing to realtime: no interval, no short staleTime", () => {
    for (const options of [
      workspaceWakeupSummariesOptions("ws-1"),
      workspaceWaitingSummariesOptions("ws-1"),
      pausedWakeupsOptions("ws-1"),
      issueWakeupsOptions("ws-1", "i-1"),
      issueSystemWakeupsOptions("ws-1", "i-1"),
      workspaceWakeupsOptions("ws-1", filters),
      workspaceWakeupsInfiniteOptions("ws-1", filters),
    ]) {
      expect(options).not.toHaveProperty("refetchInterval");
      expect(options).not.toHaveProperty("staleTime");
    }
  });
});

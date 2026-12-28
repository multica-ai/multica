/**
 * @vitest-environment jsdom
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { WSClient } from "../api/ws-client";
import { issueKeys } from "../issues/queries";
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

describe("useRealtimeSync — environment:changed", () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });

  afterEach(() => {
    qc.clear();
  });

  // Delivers a frame the way WSClient does: to its typed handlers and to onAny.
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
    return (type: string, payload: unknown) => {
      handlers[type]?.(payload);
      for (const handler of anyHandlers) handler({ type, payload });
    };
  }

  it("refreshes only the named issue's environments", async () => {
    const deliver = mount();
    const changed = issueKeys.environments("ws-1", "issue-1");
    const other = issueKeys.environments("ws-1", "issue-2");
    const empty = { environments: [], configs: [], pending_starts: [], failed_starts: [] };
    qc.setQueryData(changed, empty);
    qc.setQueryData(other, empty);

    act(() => deliver("environment:changed", { issue_id: "issue-1" }));

    await waitFor(() => expect(qc.getQueryState(changed)?.isInvalidated).toBe(true));
    expect(qc.getQueryState(other)?.isInvalidated).toBe(false);
  });
});

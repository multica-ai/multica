/**
 * @vitest-environment jsdom
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { expect, it, vi } from "vitest";
import type { WSClient } from "../api/ws-client";
import { issueKeys } from "../issues/queries";
import { projectKeys } from "../projects/queries";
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

it("re-reads the project and everything that was visible through it when access is revoked", async () => {
  vi.useFakeTimers();
  try {
    const handlers = new Map<string, (payload: unknown) => void>();
    let onAny: (msg: { type: string; payload: unknown }) => void = () => {};
    const ws = {
      on: (event: string, handler: (payload: unknown) => void) => {
        handlers.set(event, handler);
        return () => handlers.delete(event);
      },
      onAny: (handler: typeof onAny) => {
        onAny = handler;
        return () => {};
      },
      onReconnect: () => () => {},
    } as unknown as WSClient;
    const stores = {
      authStore: Object.assign(() => ({}), { getState: () => ({ user: { id: "u1" } }), subscribe: () => () => {} }),
    } as unknown as RealtimeSyncStores;
    const qc = new QueryClient();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );
    const keys = [
      projectKeys.detail("ws-1", "p1"),
      projectKeys.list("ws-1"),
      issueKeys.detail("ws-1", "issue-in-p1"),
      [...issueKeys.all("ws-1"), "list"],
    ];
    keys.forEach((key) => qc.setQueryData(key, {}));
    const { unmount } = renderHook(() => useRealtimeSync(ws, stores), { wrapper });

    const payload = { project_id: "p1" };
    await act(async () => {
      handlers.get("project:access_revoked")?.(payload);
      onAny({ type: "project:access_revoked", payload });
      await vi.advanceTimersByTimeAsync(1_000);
    });
    expect(keys.filter((key) => !qc.getQueryState(key)?.isInvalidated)).toEqual([]);
    unmount();
    expect(handlers.has("project:access_revoked")).toBe(false);
    qc.clear();
  } finally {
    vi.useRealTimers();
  }
});

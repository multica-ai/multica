/**
 * @vitest-environment jsdom
 */
import { useEffect, type ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider, focusManager } from "@tanstack/react-query";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import type { WSClient } from "@multica/core/api/ws-client";
import { setCurrentWorkspace } from "@multica/core/platform";
import { useRealtimeSync, type RealtimeSyncStores } from "@multica/core/realtime";

vi.mock("../../i18n", () => ({ useLocale: () => "en", useT: () => ({ t: () => "" }) }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useHasOnboarded: () => true,
}));

// Everything that asks to hear about a reconnect of the one workspace socket:
// the global realtime sync and any hook on the issue page.
const reconnectCallbacks = new Set<() => void>();
vi.mock("@multica/core/realtime", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/realtime")>()),
  useWSEvent: () => {},
  useWSReconnect: (callback: () => void) => {
    useEffect(() => {
      reconnectCallbacks.add(callback);
      return () => void reconnectCallbacks.delete(callback);
    }, [callback]);
  },
}));

import { useIssueSubscribers } from "./use-issue-subscribers";
import { useIssueTimeline } from "./use-issue-timeline";

const socket = {
  on: () => () => {},
  onAny: () => () => {},
  onReconnect: (callback: () => void) => {
    reconnectCallbacks.add(callback);
    return () => void reconnectCallbacks.delete(callback);
  },
} as unknown as WSClient;

const stores = {
  authStore: { getState: () => ({ user: { id: "user-1" } }) },
} as unknown as RealtimeSyncStores;

describe("issue page after a WebSocket reconnect", () => {
  let queryClient: QueryClient;

  beforeEach(() => {
    vi.useFakeTimers();
    focusManager.setFocused(true);
    setCurrentWorkspace("test-ws", "ws-1");
    queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity, refetchOnWindowFocus: false } },
    });
  });

  afterEach(() => {
    cleanup();
    queryClient.clear();
    setCurrentWorkspace(null, null);
    focusManager.setFocused(undefined);
    vi.useRealTimers();
  });

  it.each([true, false])("requests the timeline and subscribers once (page shown: %s)", async (shown) => {
    const listTimeline = vi.fn(async () => []);
    const listIssueSubscribers = vi.fn(async () => []);
    setApiInstance({
      listTimeline,
      listIssueSubscribers,
      getInboxUnreadSummary: async () => [],
    } as unknown as ApiClient);
    renderHook(
      () => {
        useRealtimeSync(socket, stores);
        useIssueTimeline("issue-1", "user-1");
        useIssueSubscribers("issue-1", "user-1");
      },
      {
        wrapper: ({ children }: { children: ReactNode }) => (
          <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
        ),
      },
    );
    await act(() => vi.advanceTimersByTimeAsync(0));
    expect(listTimeline).toHaveBeenCalledTimes(1);
    expect(listIssueSubscribers).toHaveBeenCalledTimes(1);

    act(() => focusManager.setFocused(shown));
    await act(async () => {
      reconnectCallbacks.forEach((callback) => callback());
      await vi.advanceTimersByTimeAsync(0);
    });
    const afterReconnect = shown ? 2 : 1;
    expect(listTimeline).toHaveBeenCalledTimes(afterReconnect);
    expect(listIssueSubscribers).toHaveBeenCalledTimes(afterReconnect);

    // Long enough for the timeline's own window-focus refetch to be due too.
    await act(() => vi.advanceTimersByTimeAsync(60_000));
    expect(listTimeline).toHaveBeenCalledTimes(afterReconnect);
    expect(listIssueSubscribers).toHaveBeenCalledTimes(afterReconnect);
    if (shown) return;

    act(() => focusManager.setFocused(true));
    await act(() => vi.advanceTimersByTimeAsync(5_000));
    expect(listTimeline).toHaveBeenCalledTimes(2);
    expect(listIssueSubscribers).toHaveBeenCalledTimes(2);
  });
});

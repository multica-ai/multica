// @vitest-environment jsdom

import { act, cleanup, render } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { WSContext, type WSContextValue, type WSStatus } from "../realtime/context";
import {
  ISSUE_REALTIME_FALLBACK_POLL_MS,
  issueKeys,
  useIssueRealtimeFallbackPolling,
} from "./queries";
import { issueSystemWakeupsOptions, issueWakeupsOptions } from "./wakeups";

function fakeSocket(initial: WSStatus) {
  let status: WSStatus = initial;
  const listeners = new Set<() => void>();
  const value = {
    collabUrl: "",
    subscribe: () => () => {},
    onReconnect: () => () => {},
    subscribeStatus: (listener: () => void) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    getStatus: () => status,
    reconnect: vi.fn(),
    subscribeTask: () => () => {},
  } as unknown as WSContextValue;

  return {
    value,
    set(next: WSStatus) {
      status = next;
      for (const listener of listeners) listener();
    },
  };
}

const WS_ID = "ws-1";
const ISSUE_ID = "issue-1";

function IssueHarness({
  enabled = true,
  tasksFn,
  timelineFn,
  detailFn,
}: {
  enabled?: boolean;
  tasksFn: () => Promise<unknown>;
  timelineFn: () => Promise<unknown>;
  detailFn: () => Promise<unknown>;
}) {
  useQuery({ queryKey: issueKeys.tasks(ISSUE_ID), queryFn: tasksFn });
  useQuery({ queryKey: issueKeys.timeline(ISSUE_ID), queryFn: timelineFn });
  useQuery({ queryKey: issueKeys.detail(WS_ID, ISSUE_ID), queryFn: detailFn });
  useIssueRealtimeFallbackPolling(WS_ID, ISSUE_ID, enabled);
  return null;
}

describe("useIssueRealtimeFallbackPolling", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      value: "visible",
    });
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  it("polls active issue caches while disconnected and stops as soon as WS connects", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    const socket = fakeSocket("reconnecting");
    const tasksFn = vi.fn().mockResolvedValue([]);
    const timelineFn = vi.fn().mockResolvedValue([]);
    const detailFn = vi.fn().mockResolvedValue({ id: ISSUE_ID, status: "todo" });

    render(
      <QueryClientProvider client={qc}>
        <WSContext.Provider value={socket.value}>
          <IssueHarness tasksFn={tasksFn} timelineFn={timelineFn} detailFn={detailFn} />
        </WSContext.Provider>
      </QueryClientProvider>,
    );

    await act(async () => {
      await Promise.resolve();
    });
    expect(tasksFn).toHaveBeenCalledTimes(1);
    expect(timelineFn).toHaveBeenCalledTimes(1);
    expect(detailFn).toHaveBeenCalledTimes(1);

    // One fallback interval refreshes all three active issue caches.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ISSUE_REALTIME_FALLBACK_POLL_MS);
    });
    expect(tasksFn).toHaveBeenCalledTimes(2);
    expect(timelineFn).toHaveBeenCalledTimes(2);
    expect(detailFn).toHaveBeenCalledTimes(2);

    // Once realtime connects, polling stops completely.
    act(() => {
      socket.set("connected");
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ISSUE_REALTIME_FALLBACK_POLL_MS * 3);
    });
    expect(tasksFn).toHaveBeenCalledTimes(2);
    expect(timelineFn).toHaveBeenCalledTimes(2);
    expect(detailFn).toHaveBeenCalledTimes(2);
  });

  it("covers the issue's wakeup lists, which do not poll themselves", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    const socket = fakeSocket("reconnecting");
    const rules = vi.fn().mockResolvedValue([]);
    const systemRules = vi.fn().mockResolvedValue([]);
    function Wakeups() {
      useQuery({ ...issueWakeupsOptions(WS_ID, ISSUE_ID), queryFn: rules });
      useQuery({ ...issueSystemWakeupsOptions(WS_ID, ISSUE_ID), queryFn: systemRules });
      useIssueRealtimeFallbackPolling(WS_ID, ISSUE_ID);
      return null;
    }
    render(
      <QueryClientProvider client={qc}>
        <WSContext.Provider value={socket.value}>
          <Wakeups />
        </WSContext.Provider>
      </QueryClientProvider>,
    );
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ISSUE_REALTIME_FALLBACK_POLL_MS);
    });
    expect(rules).toHaveBeenCalledTimes(2);
    expect(systemRules).toHaveBeenCalledTimes(2);

    act(() => socket.set("connected"));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10 * 60_000);
    });
    expect(rules).toHaveBeenCalledTimes(2);
    expect(systemRules).toHaveBeenCalledTimes(2);
  });

  it("costs zero requests when WS is connected or offline", async () => {
    for (const initialStatus of ["connected", "offline"] as const) {
      const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
      const socket = fakeSocket(initialStatus);
      const tasksFn = vi.fn().mockResolvedValue([]);
      const timelineFn = vi.fn().mockResolvedValue([]);
      const detailFn = vi.fn().mockResolvedValue({ id: ISSUE_ID });

      const { unmount } = render(
        <QueryClientProvider client={qc}>
          <WSContext.Provider value={socket.value}>
            <IssueHarness tasksFn={tasksFn} timelineFn={timelineFn} detailFn={detailFn} />
          </WSContext.Provider>
        </QueryClientProvider>,
      );

      await act(async () => {
        await Promise.resolve();
        await vi.advanceTimersByTimeAsync(ISSUE_REALTIME_FALLBACK_POLL_MS * 3);
      });
      expect(tasksFn).toHaveBeenCalledTimes(1);
      expect(timelineFn).toHaveBeenCalledTimes(1);
      expect(detailFn).toHaveBeenCalledTimes(1);
      unmount();
    }
  });

  it("does not refetch queries in an error state", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    const socket = fakeSocket("reconnecting");
    const tasksFn = vi.fn().mockResolvedValue([]);
    const timelineFn = vi.fn().mockResolvedValue([]);
    const detailFn = vi.fn().mockRejectedValue(new Error("404"));

    render(
      <QueryClientProvider client={qc}>
        <WSContext.Provider value={socket.value}>
          <IssueHarness tasksFn={tasksFn} timelineFn={timelineFn} detailFn={detailFn} />
        </WSContext.Provider>
      </QueryClientProvider>,
    );

    await act(async () => {
      await Promise.resolve();
    });
    expect(detailFn).toHaveBeenCalledTimes(1);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(ISSUE_REALTIME_FALLBACK_POLL_MS * 2);
    });
    expect(detailFn).toHaveBeenCalledTimes(1);
    expect(tasksFn.mock.calls.length).toBeGreaterThanOrEqual(2);
  });

  it("pauses while hidden and catches up immediately when the tab becomes visible", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    const socket = fakeSocket("reconnecting");
    const tasksFn = vi.fn().mockResolvedValue([]);
    const timelineFn = vi.fn().mockResolvedValue([]);
    const detailFn = vi.fn().mockResolvedValue({ id: ISSUE_ID });

    render(
      <QueryClientProvider client={qc}>
        <WSContext.Provider value={socket.value}>
          <IssueHarness tasksFn={tasksFn} timelineFn={timelineFn} detailFn={detailFn} />
        </WSContext.Provider>
      </QueryClientProvider>,
    );

    await act(async () => {
      await Promise.resolve();
    });
    expect(tasksFn).toHaveBeenCalledTimes(1);

    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      value: "hidden",
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ISSUE_REALTIME_FALLBACK_POLL_MS * 2);
    });
    expect(tasksFn).toHaveBeenCalledTimes(1);

    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      value: "visible",
    });
    await act(async () => {
      document.dispatchEvent(new Event("visibilitychange"));
      await Promise.resolve();
    });
    expect(tasksFn).toHaveBeenCalledTimes(2);
  });
});

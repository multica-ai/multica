// @vitest-environment jsdom

import { act, cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { WSStatus } from "@multica/core/realtime";
import { renderWithI18n } from "../test/i18n";
import {
  REALTIME_CONNECTING_GRACE_MS,
  REALTIME_RECONNECTING_GRACE_MS,
  RealtimeConnectionStatus,
} from "./realtime-status";

const wsMock = vi.hoisted(() => {
  const listeners = new Set<() => void>();
  const state = {
    status: "connected" as WSStatus,
    reconnect: vi.fn(),
    present: true,
    set(next: WSStatus) {
      state.status = next;
      for (const listener of listeners) listener();
    },
    subscribeStatus(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    reset() {
      listeners.clear();
      state.status = "connected";
      state.present = true;
      state.reconnect = vi.fn();
    },
  };
  return state;
});

vi.mock("@multica/core/appearance", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/appearance")>()),
  useReducedMotion: () => true,
}));

vi.mock("@multica/core/realtime", () => ({
  useOptionalWS: () =>
    wsMock.present
      ? {
          subscribeStatus: wsMock.subscribeStatus,
          getStatus: () => wsMock.status,
          reconnect: wsMock.reconnect,
        }
      : null,
}));

function ActiveQueries({
  healthyFn,
  erroredFn,
}: {
  healthyFn: () => Promise<string>;
  erroredFn: () => Promise<string>;
}) {
  useQuery({ queryKey: ["healthy-view"], queryFn: healthyFn });
  useQuery({ queryKey: ["errored-view"], queryFn: erroredFn });
  return null;
}

describe("RealtimeConnectionStatus", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"], shouldAdvanceTime: true });
    wsMock.reset();
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  it("renders nothing while connected, offline, or outside WSContext", () => {
    for (const status of ["connected", "offline"] as const) {
      const qc = new QueryClient();
      wsMock.set(status);
      const { unmount } = renderWithI18n(
        <QueryClientProvider client={qc}>
          <RealtimeConnectionStatus />
        </QueryClientProvider>,
      );

      act(() => {
        vi.advanceTimersByTime(10_000);
      });
      expect(screen.queryByRole("button")).not.toBeInTheDocument();
      unmount();
    }

    const qc = new QueryClient();
    wsMock.present = false;
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <RealtimeConnectionStatus />
      </QueryClientProvider>,
    );
    act(() => {
      vi.advanceTimersByTime(10_000);
    });
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("waits out grace periods before appearing and hides immediately on reconnect", async () => {
    const qc = new QueryClient();
    wsMock.set("connecting");

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <RealtimeConnectionStatus />
      </QueryClientProvider>,
    );

    act(() => {
      vi.advanceTimersByTime(REALTIME_CONNECTING_GRACE_MS - 100);
    });
    expect(screen.queryByRole("button")).not.toBeInTheDocument();

    act(() => {
      vi.advanceTimersByTime(100);
    });
    expect(
      screen.getByRole("button", { name: "Live updates paused. Reconnect" }),
    ).toBeInTheDocument();

    await act(async () => {
      wsMock.set("connected");
    });
    await waitFor(() => {
      expect(screen.queryByRole("button")).not.toBeInTheDocument();
    });

    // Short reconnecting blip recovers silently before grace expires.
    await act(async () => {
      wsMock.set("reconnecting");
    });
    act(() => {
      vi.advanceTimersByTime(REALTIME_RECONNECTING_GRACE_MS - 100);
    });
    expect(screen.queryByRole("button")).not.toBeInTheDocument();

    act(() => {
      vi.advanceTimersByTime(100);
    });
    expect(
      screen.getByRole("button", { name: "Live updates paused. Reconnect" }),
    ).toBeInTheDocument();
  });

  it.each([false, true])("forces a socket reconnect and refreshes active non-errored queries on click (icon only: %s)", async (iconOnly) => {
    const qc = new QueryClient({
      defaultOptions: { queries: { staleTime: Infinity, retry: false } },
    });
    wsMock.set("reconnecting");
    const healthyFn = vi.fn().mockResolvedValue("ok");
    const erroredFn = vi.fn().mockRejectedValue(new Error("boom"));

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ActiveQueries healthyFn={healthyFn} erroredFn={erroredFn} />
        <RealtimeConnectionStatus iconOnly={iconOnly} />
      </QueryClientProvider>,
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(REALTIME_RECONNECTING_GRACE_MS);
    });
    expect(healthyFn).toHaveBeenCalledTimes(1);
    expect(erroredFn).toHaveBeenCalledTimes(1);

    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Live updates paused. Reconnect" }),
      );
      await vi.advanceTimersByTimeAsync(0);
    });

    expect(wsMock.reconnect).toHaveBeenCalledTimes(1);
    expect(healthyFn).toHaveBeenCalledTimes(2);
    expect(erroredFn).toHaveBeenCalledTimes(1);
  });
});

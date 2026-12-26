import { act, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useConnectionEnvironment } from "./use-connection-environment";

afterEach(() => vi.useRealTimers());

it("debounces credential changes, aborts stale reads and selects only the current catalog", () => {
  vi.useFakeTimers();
  const catalog = {
    reset: vi.fn(),
    mutate: vi.fn<(input: { signal?: AbortSignal }, options?: {
      onSuccess: (items: { id: string; name: string }[]) => void;
    }) => void>(),
  };
  const { result, rerender, unmount } = renderHook(
    ({ token }) => useConnectionEnvironment(catalog, { baseUrl: "https://example.test", token, canLoad: !!token }),
    { initialProps: { token: "first" } },
  );
  act(() => vi.advanceTimersByTime(599));
  expect(catalog.mutate).not.toHaveBeenCalled();
  act(() => vi.advanceTimersByTime(1));
  const [first, oldCallbacks] = catalog.mutate.mock.calls[0]!;
  rerender({ token: "second" });
  expect(first.signal?.aborted).toBe(true);
  act(() => vi.advanceTimersByTime(600));
  const [second, callbacks] = catalog.mutate.mock.calls[1]!;
  act(() => callbacks?.onSuccess([{ id: "current", name: "Current" }]));
  act(() => oldCallbacks?.onSuccess([{ id: "stale", name: "Stale" }]));
  expect(result.current.environmentId).toBe("current");
  rerender({ token: "" });
  expect(second.signal?.aborted).toBe(true);
  expect(result.current.environmentId).toBe("");
  expect(catalog.reset).toHaveBeenCalledTimes(3);
  unmount();
});

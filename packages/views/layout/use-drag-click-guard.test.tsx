import { renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useDragClickGuard } from "./use-drag-click-guard";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("useDragClickGuard", () => {
  it("clears a prior release timer when release is called repeatedly before unmount", () => {
    vi.useFakeTimers();
    const removeSpy = vi.spyOn(window, "removeEventListener");
    const { result, unmount } = renderHook(() => useDragClickGuard());

    result.current.release();
    result.current.release();
    unmount();

    const callsAtUnmount = removeSpy.mock.calls.length;
    vi.advanceTimersByTime(200);
    expect(removeSpy.mock.calls.length).toBe(callsAtUnmount);
  });
});

import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useAppForeground } from "./use-app-foreground";

/** Drive jsdom's visibility + focus, then fire the event the hook listens on. */
function setEnv(visible: boolean, focused: boolean) {
  Object.defineProperty(document, "visibilityState", {
    configurable: true,
    get: () => (visible ? "visible" : "hidden"),
  });
  vi.spyOn(document, "hasFocus").mockReturnValue(focused);
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  delete (window as unknown as Record<string, unknown>).desktopAPI;
  Object.defineProperty(document, "visibilityState", {
    configurable: true,
    get: () => "visible",
  });
});

describe("useAppForeground", () => {
  it("is true when the document is visible and focused", () => {
    setEnv(true, true);
    const { result } = renderHook(() => useAppForeground());
    expect(result.current).toBe(true);
  });

  it("is false when the window loses focus (another app / window on top)", () => {
    setEnv(true, false);
    const { result } = renderHook(() => useAppForeground());
    expect(result.current).toBe(false);
  });

  it("is false when the tab is hidden even if it still reports focus", () => {
    setEnv(false, true);
    const { result } = renderHook(() => useAppForeground());
    expect(result.current).toBe(false);
  });

  it("reacts to blur and focus events", () => {
    setEnv(true, true);
    const { result } = renderHook(() => useAppForeground());
    expect(result.current).toBe(true);

    act(() => {
      setEnv(true, false);
      window.dispatchEvent(new Event("blur"));
    });
    expect(result.current).toBe(false);

    act(() => {
      setEnv(true, true);
      window.dispatchEvent(new Event("focus"));
    });
    expect(result.current).toBe(true);
  });

  it("reacts to visibilitychange events", () => {
    setEnv(true, true);
    const { result } = renderHook(() => useAppForeground());
    expect(result.current).toBe(true);

    act(() => {
      setEnv(false, true);
      document.dispatchEvent(new Event("visibilitychange"));
    });
    expect(result.current).toBe(false);
  });

  it("uses native focus even when Electron's document still reports focus", async () => {
    setEnv(true, true);
    let report!: (foreground: boolean) => void;
    const unsubscribe = vi.fn();
    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: {
        getWindowForeground: async () => false,
        onWindowForegroundChanged: (callback: typeof report) => {
          report = callback;
          return unsubscribe;
        },
      },
    });
    const view = renderHook(useAppForeground);
    await waitFor(() => expect(report).toBeTypeOf("function"));
    expect(view.result.current).toBe(false);
    act(() => report(true));
    expect(view.result.current).toBe(true);
    act(() => report(false));
    expect(view.result.current).toBe(false);
    view.unmount();
    expect(unsubscribe).toHaveBeenCalledOnce();
  });

  it("does not let an initial native query overwrite a newer blur event", async () => {
    let resolve!: (foreground: boolean) => void;
    let report!: (foreground: boolean) => void;
    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: {
        getWindowForeground: () => new Promise<boolean>((r) => { resolve = r; }),
        onWindowForegroundChanged: (callback: typeof report) => {
          report = callback;
          return () => {};
        },
      },
    });
    const view = renderHook(useAppForeground);
    act(() => report(false));
    await act(async () => resolve(true));
    expect(view.result.current).toBe(false);
  });
});

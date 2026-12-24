import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  configureShortcutPlatform,
  useShortcutStore,
} from "@multica/core/shortcuts";

import {
  getAnimatedRightSidebarInitialOpen,
  useAnimatedRightSidebarState,
  useRightSidebarShortcut,
} from "./animated-right-sidebar";

afterEach(() => {
  configureShortcutPlatform(null);
  useShortcutStore.getState().resetAll();
});

describe("animated right sidebar state", () => {
  it("uses a restored collapsed layout before falling back to the default", () => {
    expect(
      getAnimatedRightSidebarInitialOpen(true, {
        content: 100,
        sidebar: 0,
      }),
    ).toBe(false);
  });

  it("uses a restored expanded layout before falling back to the default", () => {
    expect(
      getAnimatedRightSidebarInitialOpen(false, {
        content: 70,
        sidebar: 30,
      }),
    ).toBe(true);
  });

  it("falls back to the caller default when no sidebar layout was restored", () => {
    expect(getAnimatedRightSidebarInitialOpen(true, undefined)).toBe(true);
    expect(getAnimatedRightSidebarInitialOpen(false, { content: 100 })).toBe(false);
  });

  it("treats a non-zero layout percentage as open even before pixels are measured", () => {
    const { result } = renderHook(() => useAnimatedRightSidebarState(false));

    act(() => {
      result.current.handleResize({
        asPercentage: 30,
        inPixels: 0,
      });
    });

    expect(result.current.open).toBe(true);
  });

  it("toggles the panel immediately without resetting its initial size on reversal", () => {
    const { result, rerender } = renderHook((initial) => useAnimatedRightSidebarState(initial), {
      initialProps: true,
    });
    let collapsed = false;
    const panel = {
      collapse: vi.fn(() => { collapsed = true; }),
      expand: vi.fn(() => { collapsed = false; }),
      isCollapsed: () => collapsed,
      resize: vi.fn(),
      getSize: () => ({ inPixels: 380, asPercentage: 38 }),
    };
    result.current.panelRef.current = panel;
    const content = document.createElement("div");
    Object.defineProperty(content, "offsetWidth", { value: 380 });
    result.current.contentRef.current = content;

    act(() => result.current.toggle());
    expect(panel.collapse).toHaveBeenCalledOnce();
    expect(content.style.getPropertyValue("--exit-width")).toBe("380px");
    expect(result.current.open).toBe(false);
    rerender(false);
    expect(result.current.defaultOpen).toBe(true);

    act(() => result.current.toggle());
    expect(panel.expand).toHaveBeenCalledOnce();
    expect(result.current.open).toBe(true);

    // A drag immediately after a toggle must still win.
    act(() => result.current.handleResize({ inPixels: 0, asPercentage: 0 }));
    expect(result.current.open).toBe(false);
  });
});

describe("right sidebar shortcut", () => {
  it("toggles the visible detail sidebar on Mod+/", () => {
    configureShortcutPlatform("macos");
    const onToggle = vi.fn();
    const target = document.createElement("div");
    vi.spyOn(target, "getClientRects").mockReturnValue(
      [{}] as unknown as DOMRectList,
    );
    const targetRef = { current: target };
    const { unmount } = renderHook(() =>
      useRightSidebarShortcut(targetRef, onToggle),
    );
    const event = new KeyboardEvent("keydown", {
      key: "/",
      metaKey: true,
      cancelable: true,
    });

    document.dispatchEvent(event);

    expect(onToggle).toHaveBeenCalledTimes(1);
    expect(event.defaultPrevented).toBe(true);
    unmount();
  });

  it("leaves the shortcut unclaimed when its detail page is hidden", () => {
    configureShortcutPlatform("macos");
    const onToggle = vi.fn();
    const target = document.createElement("div");
    const targetRef = { current: target };
    const { unmount } = renderHook(() =>
      useRightSidebarShortcut(targetRef, onToggle),
    );
    const event = new KeyboardEvent("keydown", {
      key: "/",
      metaKey: true,
      cancelable: true,
    });

    document.dispatchEvent(event);

    expect(onToggle).not.toHaveBeenCalled();
    expect(event.defaultPrevented).toBe(false);
    unmount();
  });
});

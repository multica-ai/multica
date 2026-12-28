import { renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  canUseFloatingChatSurface,
  isFloatingChatRouteSuppressed,
  isFloatingChatSurfaceSuppressed,
  useIsChatFabSuppressed,
  useSuppressChatFab,
} from "./floating-chat-visibility";

const originalInnerWidth = window.innerWidth;
const originalDesktopAPI = (window as { desktopAPI?: unknown }).desktopAPI;

function setViewport(width: number, coarsePointer: boolean) {
  Object.defineProperty(window, "innerWidth", {
    configurable: true,
    writable: true,
    value: width,
  });
  vi.spyOn(window, "matchMedia").mockImplementation((query: string) => ({
    matches: query === "(pointer: coarse)" ? coarsePointer : width < 768,
    media: query,
    onchange: null,
    addListener: () => {},
    removeListener: () => {},
    addEventListener: () => {},
    removeEventListener: () => {},
    dispatchEvent: () => false,
  }) as MediaQueryList);
}

afterEach(() => {
  Object.defineProperty(window, "innerWidth", {
    configurable: true,
    writable: true,
    value: originalInnerWidth,
  });
  if (originalDesktopAPI === undefined) {
    delete (window as { desktopAPI?: unknown }).desktopAPI;
  } else {
    (window as { desktopAPI?: unknown }).desktopAPI = originalDesktopAPI;
  }
  vi.restoreAllMocks();
});

describe("floating chat route suppression", () => {
  it("suppresses the overlay on the Chat tab and its sub-routes", () => {
    expect(isFloatingChatRouteSuppressed("/acme/chat", "/acme/chat")).toBe(true);
    expect(isFloatingChatRouteSuppressed("/acme/chat/session-1", "/acme/chat")).toBe(true);
  });

  it("keeps the overlay on every other route, including prefix look-alikes", () => {
    expect(isFloatingChatRouteSuppressed("/acme/issues", "/acme/chat")).toBe(false);
    // A sibling route that merely starts with the same characters is not the
    // Chat tab — matching on the bare prefix would hide chat from it.
    expect(isFloatingChatRouteSuppressed("/acme/chatter", "/acme/chat")).toBe(false);
    // Another workspace's chat tab is a different route too.
    expect(isFloatingChatRouteSuppressed("/other/chat", "/acme/chat")).toBe(false);
  });
});

describe("floating chat surface suppression", () => {
  it("suppresses only wide touch viewports (>= md with coarse pointer)", () => {
    expect(isFloatingChatSurfaceSuppressed(false, true)).toBe(true);
    expect(isFloatingChatSurfaceSuppressed(true, true)).toBe(false);
    expect(isFloatingChatSurfaceSuppressed(false, false)).toBe(false);
    expect(isFloatingChatSurfaceSuppressed(true, false)).toBe(false);
  });

  it("gates imperative floating-chat entry points across viewport and pointer types", () => {
    // Desktop wide: allowed.
    setViewport(1280, false);
    expect(canUseFloatingChatSurface(true, "/acme/issues", "/acme/chat")).toBe(true);
    expect(canUseFloatingChatSurface(false, "/acme/issues", "/acme/chat")).toBe(false);
    expect(canUseFloatingChatSurface(true, "/acme/chat", "/acme/chat")).toBe(false);

    // Portrait phone (< 768px, coarse): allowed via corner FAB.
    setViewport(390, true);
    expect(canUseFloatingChatSurface(true, "/acme/issues", "/acme/chat")).toBe(true);

    // Narrow desktop (< 768px, fine): allowed via corner FAB.
    setViewport(600, false);
    expect(canUseFloatingChatSurface(true, "/acme/issues", "/acme/chat")).toBe(true);

    // Unfolded foldable / landscape phone / tablet on Web (>= 768px, coarse): suppressed.
    setViewport(951, true);
    expect(canUseFloatingChatSurface(true, "/acme/issues", "/acme/chat")).toBe(false);
    setViewport(844, true);
    expect(canUseFloatingChatSurface(true, "/acme/issues", "/acme/chat")).toBe(false);

    // Touch-primary Electron Desktop app (>= 768px, coarse): stays enabled.
    (window as { desktopAPI?: unknown }).desktopAPI = {};
    setViewport(1280, true);
    expect(canUseFloatingChatSurface(true, "/acme/issues", "/acme/chat")).toBe(true);
  });
});

describe("chat FAB suppression while embedded chat is active", () => {
  it("suppresses ChatFab while active and restores it on deactivate/unmount", () => {
    const status = renderHook(() => useIsChatFabSuppressed());
    expect(status.result.current).toBe(false);

    const holder = renderHook(({ active }) => useSuppressChatFab(active), {
      initialProps: { active: true },
    });
    expect(status.result.current).toBe(true);

    holder.rerender({ active: false });
    expect(status.result.current).toBe(false);

    holder.rerender({ active: true });
    expect(status.result.current).toBe(true);

    holder.unmount();
    expect(status.result.current).toBe(false);
    status.unmount();
  });
});

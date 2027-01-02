// @vitest-environment node

import { describe, expect, it, vi } from "vitest";
import {
  createStartupWindowStateTracker,
  type StartupWindowLike,
} from "./startup-window-state";

interface FakeWindow extends StartupWindowLike {
  minimized: boolean;
  visible: boolean;
  destroyed: boolean;
}

function createFakeWindow(
  tracker: ReturnType<typeof createStartupWindowStateTracker<FakeWindow>>,
  onRevealDock?: () => void,
): FakeWindow {
  const win: FakeWindow = {
    minimized: false,
    visible: false,
    destroyed: false,
    isDestroyed: () => win.destroyed,
    isMinimized: () => win.minimized,
    isVisible: () => win.visible,
    showInactive: vi.fn(() => {
      win.visible = true;
      // Electron emits "show" synchronously from showInactive().
      tracker.handleWindowShow(win, onRevealDock);
    }),
    minimize: vi.fn(() => {
      win.minimized = true;
    }),
    restore: vi.fn(() => {
      win.minimized = false;
      tracker.handleWindowRestore(win, onRevealDock);
    }),
    show: vi.fn(() => {
      win.visible = true;
      tracker.handleWindowShow(win, onRevealDock);
    }),
    focus: vi.fn(() => {
      tracker.handleWindowFocus(win, onRevealDock);
    }),
    maximize: vi.fn(),
    setFullScreen: vi.fn(),
  };
  return win;
}

const baseSnapshot = {
  width: 1200,
  height: 800,
  isMaximized: false,
  isFullScreen: false,
};

describe("createStartupWindowStateTracker", () => {
  it("suppresses synchronous show during minimized startup and clears pending on taskbar restore", () => {
    const tracker = createStartupWindowStateTracker<FakeWindow>();
    const revealDock = vi.fn();
    const win = createFakeWindow(tracker, revealDock);

    tracker.track(win, {
      behavior: "minimized",
      isMaximized: true,
      isFullScreen: false,
    });

    expect(tracker.handleReadyToShow(win)).toBe(true);
    expect(win.showInactive).toHaveBeenCalledTimes(1);
    expect(win.minimize).toHaveBeenCalledTimes(1);
    // Synchronous "show" fired during showInactive() must not consume pending state.
    expect(win.maximize).not.toHaveBeenCalled();
    expect(win.setFullScreen).not.toHaveBeenCalled();
    expect(tracker.mergeIntoSnapshot(win, baseSnapshot)).toMatchObject({
      isMaximized: true,
      isFullScreen: false,
    });

    // User restores from Windows/Linux taskbar, bypassing focusWindow().
    win.minimized = false;
    tracker.handleWindowRestore(win, revealDock);
    expect(revealDock).toHaveBeenCalledTimes(1);
    expect(win.maximize).toHaveBeenCalledTimes(1);
    expect(tracker.mergeIntoSnapshot(win, baseSnapshot)).toEqual(baseSnapshot);

    // Subsequent restore events must not re-apply geometry.
    tracker.handleWindowRestore(win, revealDock);
    expect(win.maximize).toHaveBeenCalledTimes(1);
  });

  it("clears pending state on external show event when not minimized", () => {
    const tracker = createStartupWindowStateTracker<FakeWindow>();
    const revealDock = vi.fn();
    const win = createFakeWindow(tracker, revealDock);

    tracker.track(win, {
      behavior: "hidden-to-tray",
      isFullScreen: true,
      isMaximized: false,
    });

    expect(tracker.handleReadyToShow(win)).toBe(true);
    expect(win.showInactive).not.toHaveBeenCalled();

    // Still minimized: show event must leave pending intact.
    win.minimized = true;
    tracker.handleWindowShow(win, revealDock);
    expect(win.setFullScreen).not.toHaveBeenCalled();

    // Revealed directly (not minimized): clears pending and restores fullscreen.
    win.minimized = false;
    win.visible = true;
    tracker.handleWindowShow(win, revealDock);
    expect(revealDock).toHaveBeenCalledTimes(1);
    expect(win.setFullScreen).toHaveBeenCalledWith(true);
    expect(tracker.mergeIntoSnapshot(win, baseSnapshot)).toEqual(baseSnapshot);
  });

  it("clears pending state on focus safety net without forcing maximize/fullscreen", () => {
    const tracker = createStartupWindowStateTracker<FakeWindow>();
    const revealDock = vi.fn();
    const win = createFakeWindow(tracker, revealDock);

    tracker.track(win, {
      behavior: "minimized",
      isMaximized: true,
      isFullScreen: false,
    });

    // Tiling WM ignored minimize(), so window is visible and not minimized.
    win.visible = true;
    win.minimized = false;
    tracker.handleWindowFocus(win, revealDock);
    expect(revealDock).toHaveBeenCalledTimes(1);
    expect(win.maximize).not.toHaveBeenCalled();
    expect(tracker.mergeIntoSnapshot(win, baseSnapshot)).toEqual(baseSnapshot);
  });

  it("consumes pending once in focusWindow() so restore/show listeners do not double-apply", () => {
    const tracker = createStartupWindowStateTracker<FakeWindow>();
    const revealDock = vi.fn();
    const win = createFakeWindow(tracker, revealDock);

    tracker.track(win, {
      behavior: "minimized",
      isMaximized: true,
      isFullScreen: false,
    });
    tracker.handleReadyToShow(win);

    tracker.focusWindow(win, revealDock);
    expect(revealDock).toHaveBeenCalledTimes(1);
    expect(win.maximize).toHaveBeenCalledTimes(1);
    expect(win.restore).toHaveBeenCalledTimes(1);
    expect(win.show).toHaveBeenCalledTimes(1);
    expect(win.focus).toHaveBeenCalledTimes(1);
    expect(tracker.mergeIntoSnapshot(win, baseSnapshot)).toEqual(baseSnapshot);
  });

  it("degrades hidden-to-tray windows to minimized when tray setup fails", () => {
    const tracker = createStartupWindowStateTracker<FakeWindow>();
    const revealDock = vi.fn();
    const loadedWin = createFakeWindow(tracker, revealDock);
    const loadingWin = createFakeWindow(tracker, revealDock);

    tracker.track(loadedWin, {
      behavior: "hidden-to-tray",
      isMaximized: true,
    });
    tracker.track(loadingWin, {
      behavior: "hidden-to-tray",
      isFullScreen: true,
    });

    tracker.degradeHiddenToMinimized(
      (win) => win === loadingWin,
      revealDock,
    );
    expect(revealDock).toHaveBeenCalledTimes(1);
    expect(loadedWin.showInactive).toHaveBeenCalledTimes(1);
    expect(loadedWin.minimize).toHaveBeenCalledTimes(1);
    expect(loadedWin.maximize).not.toHaveBeenCalled();
    expect(loadingWin.showInactive).not.toHaveBeenCalled();

    // Still-loading window minimizes when ready-to-show fires.
    expect(tracker.handleReadyToShow(loadingWin)).toBe(true);
    expect(loadingWin.showInactive).toHaveBeenCalledTimes(1);
    expect(loadingWin.minimize).toHaveBeenCalledTimes(1);

    // Restoring the degraded window clears pending and restores maximize.
    loadedWin.minimized = false;
    tracker.handleWindowRestore(loadedWin, revealDock);
    expect(loadedWin.maximize).toHaveBeenCalledTimes(1);
    expect(tracker.mergeIntoSnapshot(loadedWin, baseSnapshot)).toEqual(baseSnapshot);

    // Forget clears tracked state cleanly.
    tracker.forget(loadingWin);
    expect(tracker.mergeIntoSnapshot(loadingWin, baseSnapshot)).toEqual(baseSnapshot);
  });
});

import type { StartupWindowBehavior } from "../shared/login-item";
import type { WindowState } from "./window-state";

export interface StartupWindowLike {
  isDestroyed(): boolean;
  isMinimized(): boolean;
  isVisible(): boolean;
  showInactive(): void;
  minimize(): void;
  restore(): void;
  show(): void;
  focus(): void;
  maximize(): void;
  setFullScreen(flag: boolean): void;
}

interface PendingWindowShowState {
  isFullScreen?: boolean;
  isMaximized?: boolean;
  behavior: StartupWindowBehavior;
}

export interface StartupWindowStateTracker<TWindow extends StartupWindowLike> {
  track: (
    window: TWindow,
    options: {
      behavior: StartupWindowBehavior;
      isFullScreen?: boolean;
      isMaximized?: boolean;
    },
  ) => void;
  mergeIntoSnapshot: (window: TWindow, snapshot: WindowState) => WindowState;
  handleReadyToShow: (window: TWindow) => boolean;
  handleWindowRestore: (window: TWindow, onRevealDock?: () => void) => void;
  handleWindowShow: (window: TWindow, onRevealDock?: () => void) => void;
  handleWindowFocus: (window: TWindow, onRevealDock?: () => void) => void;
  focusWindow: (window: TWindow, onRevealDock?: () => void) => void;
  degradeHiddenToMinimized: (
    isLoading: (window: TWindow) => boolean,
    onRevealDock?: () => void,
  ) => void;
  forget: (window: TWindow) => void;
}

/**
 * Tracks windows started silently (hidden-to-tray or minimized) so their
 * saved maximized/fullscreen flags are preserved until the user actually
 * reveals the window — whether via `focusWindow()`, the taskbar (`restore`),
 * or an external `show` event.
 */
export function createStartupWindowStateTracker<
  TWindow extends StartupWindowLike,
>(): StartupWindowStateTracker<TWindow> {
  const pendingWindowShowStates = new WeakMap<TWindow, PendingWindowShowState>();
  const hiddenUntilFirstFocusWindows = new Set<TWindow>();
  const suppressingShowEvents = new WeakSet<TWindow>();

  const consumePending = (
    window: TWindow,
    onRevealDock?: () => void,
  ): PendingWindowShowState | undefined => {
    hiddenUntilFirstFocusWindows.delete(window);
    const pending = pendingWindowShowStates.get(window);
    if (!pending) return undefined;
    pendingWindowShowStates.delete(window);
    onRevealDock?.();
    return pending;
  };

  const applyPendingGeometry = (
    window: TWindow,
    pending: PendingWindowShowState,
  ): void => {
    if (pending.isFullScreen) {
      window.setFullScreen(true);
    } else if (pending.isMaximized) {
      window.maximize();
    }
  };

  const minimizeSilently = (window: TWindow): void => {
    // Guard around showInactive()/minimize() so the synchronous "show" event
    // fired by showInactive() does not prematurely consume pending state or
    // flash fullscreen/maximized before minimizing.
    suppressingShowEvents.add(window);
    try {
      window.showInactive();
      window.minimize();
    } finally {
      suppressingShowEvents.delete(window);
    }
  };

  return {
    track(window, options) {
      if (options.behavior === "normal") return;
      pendingWindowShowStates.set(window, {
        isFullScreen: options.isFullScreen,
        isMaximized: options.isMaximized,
        behavior: options.behavior,
      });
      if (options.behavior === "hidden-to-tray") {
        hiddenUntilFirstFocusWindows.add(window);
      }
    },

    mergeIntoSnapshot(window, snapshot) {
      const pending = pendingWindowShowStates.get(window);
      if (!pending) return snapshot;
      return {
        ...snapshot,
        ...(pending.isMaximized !== undefined
          ? { isMaximized: pending.isMaximized }
          : {}),
        ...(pending.isFullScreen !== undefined
          ? { isFullScreen: pending.isFullScreen }
          : {}),
      };
    },

    handleReadyToShow(window) {
      const pending = pendingWindowShowStates.get(window);
      if (!pending) return false;
      if (pending.behavior === "hidden-to-tray") {
        // Keep the renderer mounted for auth recovery, WS notifications, and
        // daemon auto-start while keeping the window hidden until opened.
        return true;
      }
      if (pending.behavior === "minimized") {
        minimizeSilently(window);
        return true;
      }
      return false;
    },

    handleWindowRestore(window, onRevealDock) {
      if (suppressingShowEvents.has(window)) return;
      const pending = consumePending(window, onRevealDock);
      if (pending) {
        applyPendingGeometry(window, pending);
      }
    },

    handleWindowShow(window, onRevealDock) {
      if (suppressingShowEvents.has(window) || window.isMinimized()) return;
      const pending = consumePending(window, onRevealDock);
      if (pending) {
        applyPendingGeometry(window, pending);
      }
    },

    handleWindowFocus(window, onRevealDock) {
      if (
        suppressingShowEvents.has(window) ||
        window.isMinimized() ||
        !window.isVisible()
      ) {
        return;
      }
      // Safety net for tiling window managers that ignore minimize().
      consumePending(window, onRevealDock);
    },

    focusWindow(window, onRevealDock) {
      const pending = consumePending(window, onRevealDock);
      if (!pending) {
        onRevealDock?.();
      }
      if (pending) {
        applyPendingGeometry(window, pending);
      }
      if (window.isMinimized()) window.restore();
      window.show();
      window.focus();
    },

    degradeHiddenToMinimized(isLoading, onRevealDock) {
      onRevealDock?.();
      for (const win of hiddenUntilFirstFocusWindows) {
        if (win.isDestroyed()) continue;
        const pending = pendingWindowShowStates.get(win);
        if (pending) pending.behavior = "minimized";
        if (!isLoading(win)) {
          minimizeSilently(win);
        }
      }
      hiddenUntilFirstFocusWindows.clear();
    },

    forget(window) {
      hiddenUntilFirstFocusWindows.delete(window);
      pendingWindowShowStates.delete(window);
      suppressingShowEvents.delete(window);
    },
  };
}

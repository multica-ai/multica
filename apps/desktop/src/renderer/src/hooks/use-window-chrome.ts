import { useEffect, useLayoutEffect, useState } from "react";

export type DesktopOS = "macos" | "windows" | "linux" | "unknown";

// Controls sit left-aligned just past the macOS traffic lights, which end
// around x=76 with trafficLightPosition { x: 16 }. The clearance covers that
// inset plus Back, Forward and the panel toggle (3 × 28px, 2 × 8px gaps) and
// a 12px trailing pad. It spans the rail and the start of the tab bar, which
// pads itself past it.
export const TRAFFIC_LIGHT_CLEARANCE = 88;
export const NO_TRAFFIC_LIGHT_CLEARANCE = 12;
export const WINDOW_TOOLBAR_CONTROLS_WIDTH = 112;
export const WINDOW_TOOLBAR_CLEARANCE =
  TRAFFIC_LIGHT_CLEARANCE + WINDOW_TOOLBAR_CONTROLS_WIDTH;

export interface WindowChromeGeometry {
  /** Leading padding before WindowToolbar controls (88px with macOS traffic lights, 12px otherwise). */
  toolbarLeadingInset: number;
  /** Total fixed width of WindowToolbar (200px with macOS traffic lights, 124px otherwise). */
  toolbarWidth: number;
  /** True when macOS traffic lights occupy the window's top-left corner. */
  hasTrafficLights: boolean;
  /** True when Windows titleBarOverlay caption buttons occupy the top-right corner. */
  hasTitleBarOverlay: boolean;
  /** True when the renderer paints into the window's title bar band. */
  rendererOwnsTitleBar: boolean;
  /**
   * Leading inset passed to `WindowTitleBarProvider` for a dedicated issue
   * window's `PageHeader` (macOS windowed only), or `null` when the header
   * renders as a normal page header (Windows uses a full-width top drag strip
   * so `titleBarOverlay` controls never cover the right sidebar's actions;
   * Linux and fullscreen have no inset).
   */
  issueTitleBarLeadingInset: number | null;
}

export function resolveWindowChromeGeometry(
  os: DesktopOS | undefined,
  isFullScreen: boolean,
): WindowChromeGeometry {
  // Unit tests often stub `window.desktopAPI` without `appInfo`; default to
  // macOS in that case while treating an explicit non-macOS OS accurately.
  const effectiveOS: DesktopOS = os ?? "macos";
  const hasTrafficLights = effectiveOS === "macos" && !isFullScreen;
  const hasTitleBarOverlay = effectiveOS === "windows" && !isFullScreen;
  const rendererOwnsTitleBar = hasTrafficLights || hasTitleBarOverlay;
  const toolbarLeadingInset = hasTrafficLights
    ? TRAFFIC_LIGHT_CLEARANCE
    : NO_TRAFFIC_LIGHT_CLEARANCE;
  const toolbarWidth = toolbarLeadingInset + WINDOW_TOOLBAR_CONTROLS_WIDTH;
  const issueTitleBarLeadingInset = hasTrafficLights
    ? TRAFFIC_LIGHT_CLEARANCE
    : null;

  return {
    toolbarLeadingInset,
    toolbarWidth,
    hasTrafficLights,
    hasTitleBarOverlay,
    rendererOwnsTitleBar,
    issueTitleBarLeadingInset,
  };
}

export function useWindowChrome(): WindowChromeGeometry {
  const os = window.desktopAPI?.appInfo?.os;
  const [isFullScreen, setIsFullScreen] = useState<boolean>(
    () => window.desktopAPI?.isFullScreen?.() ?? false,
  );

  useEffect(() => {
    const subscribe = window.desktopAPI?.onFullScreenChanged;
    const unsubscribe = subscribe?.((next) => setIsFullScreen(next));
    // Re-read after subscribing so a fullscreen transition between initial
    // render and effect mount (e.g. ready-to-show -> setFullScreen(true)) is
    // not missed.
    setIsFullScreen(window.desktopAPI?.isFullScreen?.() ?? false);
    return unsubscribe;
  }, []);

  return resolveWindowChromeGeometry(os, isFullScreen);
}

/**
 * Marks `<html data-titlebar-overlay="true">` while Windows caption buttons
 * overlay the window, so globals.css can publish their width as
 * `--window-controls-inset-end`. Full-window overlays from shared views (the
 * attachment viewer, the deliverables overview) portal to `<body>`, outside
 * the tab bar and issue frame that carry their own marker, and pad their
 * top-right controls by this inset. Mount once per window, at the App root.
 */
export function useWindowControlsRootMarker(): void {
  const { hasTitleBarOverlay } = useWindowChrome();
  useLayoutEffect(() => {
    if (!hasTitleBarOverlay) return;
    const root = document.documentElement;
    root.dataset.titlebarOverlay = "true";
    return () => {
      delete root.dataset.titlebarOverlay;
    };
  }, [hasTitleBarOverlay]);
}

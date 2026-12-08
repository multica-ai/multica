import type { BrowserWindowConstructorOptions } from "electron";

/**
 * Windows draws its own min/max/close buttons over the client area when a
 * window asks for the Window Controls Overlay, so the app owns the rest of the
 * chrome and the top row has to keep clear of the buttons at its end.
 */
export interface TitleBarOverlayColors {
  color: string;
  symbolColor: string;
}

/** `#rrggbb`, or `#rrggbbaa` for a transparent strip behind the symbols. */
const HEX_COLOR = /^#(?:[0-9a-f]{6}|[0-9a-f]{8})$/i;

/**
 * The caption buttons' background is transparent: an opaque strip behind them
 * paints over whatever the app draws under it, including a modal's shadow or a
 * page with its own backdrop. Only the symbols take a color, and they follow
 * the theme.
 */
export const INITIAL_TITLE_BAR_OVERLAY: TitleBarOverlayColors = {
  color: "#00000000",
  symbolColor: "#ffffff",
};

/**
 * Title-bar options for a window whose top chrome is `height` px tall.
 *
 * Windows gets the overlay; macOS keeps its inset traffic lights centred on
 * that row; Linux is unchanged, since `hiddenInset` and `trafficLightPosition`
 * are macOS-only and Electron ignores both there.
 */
export function windowTitleBarOptions(
  height: number,
  platform: NodeJS.Platform = process.platform,
): BrowserWindowConstructorOptions {
  if (platform === "win32") {
    return {
      titleBarStyle: "hidden",
      titleBarOverlay: { ...INITIAL_TITLE_BAR_OVERLAY, height },
    };
  }
  return {
    titleBarStyle: "hiddenInset",
    // A traffic light is 14px tall, so half of that below the row's centre
    // puts its middle on the row's middle.
    trafficLightPosition: { x: 16, y: height / 2 - 7 },
  };
}

/** The renderer payload, or null when it is not a pair of hex colors. */
export function parseTitleBarOverlayColors(value: unknown): TitleBarOverlayColors | null {
  if (!value || typeof value !== "object") return null;
  const { color, symbolColor } = value as Record<string, unknown>;
  if (typeof color !== "string" || typeof symbolColor !== "string") return null;
  if (!HEX_COLOR.test(color) || !HEX_COLOR.test(symbolColor)) return null;
  return { color, symbolColor };
}

/** Repaint the Windows caption buttons' strip; a no-op everywhere else. */
export function applyTitleBarOverlay(
  win: {
    isDestroyed: () => boolean;
    setTitleBarOverlay: (options: TitleBarOverlayColors) => void;
  } | null,
  overlay: TitleBarOverlayColors,
  platform: NodeJS.Platform = process.platform,
): void {
  if (platform !== "win32" || !win || win.isDestroyed()) return;
  win.setTitleBarOverlay(overlay);
}

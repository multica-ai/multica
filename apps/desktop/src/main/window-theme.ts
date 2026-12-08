import type { BrowserWindowConstructorOptions } from "electron";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import {
  parseThemeMode,
  WINDOW_FULLSCREEN_CHANGED_CHANNEL,
  type ThemeMode,
} from "../shared/window-chrome";

export type WindowKind = "main" | "issue";

export const THEME_PREFERENCES_FILENAME = "theme-preferences.json";

/**
 * sRGB equivalents of the default light/dark `--app-shell` (main window) and
 * `--page-canvas` (dedicated issue window) tokens in `packages/ui/styles/tokens.css`.
 * Passed to `BrowserWindow({ backgroundColor })` so Electron paints the right
 * surface before the renderer parses CSS or mounts React.
 */
export const WINDOW_BACKGROUND_COLORS = {
  main: {
    light: "#f3f3f4",
    dark: "#0c0c0e",
  },
  issue: {
    light: "#fbfbfb",
    dark: "#111114",
  },
} as const;

/** sRGB equivalents of `--foreground` for Windows titleBarOverlay glyphs. */
export const WINDOW_OVERLAY_SYMBOL_COLORS = {
  light: "#09090b",
  dark: "#fafafa",
} as const;

export const WINDOW_TITLE_BAR_HEIGHTS = {
  main: 40,
  issue: 48,
} as const;

export const MACOS_TRAFFIC_LIGHT_POSITIONS = {
  main: { x: 16, y: 13 },
  issue: { x: 16, y: 17 },
} as const;

export const MACOS_VIBRANCY_MATERIAL = "sidebar" as const;
export const MACOS_VIBRANCY_BACKGROUND_COLOR = "#00000000";

export interface WindowPreferences {
  mode: ThemeMode;
  vibrancy: boolean;
}

export function themePreferencesPath(userDataPath: string): string {
  return join(userDataPath, THEME_PREFERENCES_FILENAME);
}

export function loadWindowPreferences(filePath: string): WindowPreferences {
  try {
    const parsed = JSON.parse(readFileSync(filePath, "utf8")) as {
      mode?: unknown;
      vibrancy?: unknown;
    } | null;
    return {
      mode: parseThemeMode(parsed?.mode) ?? "system",
      vibrancy: typeof parsed?.vibrancy === "boolean" ? parsed.vibrancy : false,
    };
  } catch {
    return { mode: "system", vibrancy: false };
  }
}

export function saveWindowPreferences(
  filePath: string,
  prefs: WindowPreferences,
): void {
  try {
    mkdirSync(dirname(filePath), { recursive: true });
    writeFileSync(
      filePath,
      JSON.stringify({ mode: prefs.mode, vibrancy: prefs.vibrancy }, null, 2),
      "utf8",
    );
  } catch {
    // Disk full or permissions — drop silently; next launch falls back to OS defaults.
  }
}

export function loadThemeMode(filePath: string): ThemeMode {
  return loadWindowPreferences(filePath).mode;
}

export function saveThemeMode(filePath: string, mode: ThemeMode): void {
  const existing = loadWindowPreferences(filePath);
  saveWindowPreferences(filePath, { ...existing, mode });
}

export function resolveEffectiveWindowVibrancy(options: {
  kind: WindowKind;
  platform: NodeJS.Platform;
  enabled: boolean;
  blocked?: boolean;
  prefersReducedTransparency?: boolean;
}): boolean {
  return (
    options.platform === "darwin" &&
    options.kind === "main" &&
    options.enabled &&
    !options.blocked &&
    !options.prefersReducedTransparency
  );
}

export function resolveWindowIsDark(
  mode: ThemeMode,
  systemIsDark: boolean,
): boolean {
  if (mode === "dark") return true;
  if (mode === "light") return false;
  return systemIsDark;
}

export function resolveWindowBackgroundColor(
  kind: WindowKind,
  isDark: boolean,
): string {
  return WINDOW_BACKGROUND_COLORS[kind][isDark ? "dark" : "light"];
}

export function resolveWindowsTitleBarOverlay(
  kind: WindowKind,
  isDark: boolean,
): { color: string; symbolColor: string; height: number } {
  return {
    color: "#00000000",
    symbolColor: WINDOW_OVERLAY_SYMBOL_COLORS[isDark ? "dark" : "light"],
    height: WINDOW_TITLE_BAR_HEIGHTS[kind],
  };
}

/**
 * Platform-specific chrome options for `BrowserWindow`:
 * - macOS uses `hiddenInset` with traffic lights centered in the 40px tab bar
 *   (main) or 48px page header (issue).
 * - Windows uses `hidden` + `titleBarOverlay` so native caption buttons sit
 *   inside the same 40px / 48px band instead of stacking a native title bar
 *   above the tab strip.
 * - Linux keeps standard native WM decorations (no `titleBarStyle` override)
 *   so window managers render consistent borders and controls without a
 *   broken inset region.
 */
export function createWindowChromeOptions(options: {
  kind: WindowKind;
  platform: NodeJS.Platform;
  isDark: boolean;
  vibrancy?: boolean;
}): Pick<
  BrowserWindowConstructorOptions,
  | "backgroundColor"
  | "titleBarStyle"
  | "trafficLightPosition"
  | "titleBarOverlay"
  | "vibrancy"
  | "visualEffectState"
> {
  const { kind, platform, isDark, vibrancy = false } = options;
  const backgroundColor = resolveWindowBackgroundColor(kind, isDark);

  if (platform === "darwin") {
    const useVibrancy = kind === "main" && vibrancy;
    return {
      backgroundColor: useVibrancy
        ? MACOS_VIBRANCY_BACKGROUND_COLOR
        : backgroundColor,
      titleBarStyle: "hiddenInset",
      trafficLightPosition: MACOS_TRAFFIC_LIGHT_POSITIONS[kind],
      ...(useVibrancy
        ? {
            vibrancy: MACOS_VIBRANCY_MATERIAL,
            visualEffectState: "followWindow" as const,
          }
        : {}),
    };
  }

  if (platform === "win32") {
    return {
      backgroundColor,
      titleBarStyle: "hidden",
      titleBarOverlay: resolveWindowsTitleBarOverlay(kind, isDark),
    };
  }

  return { backgroundColor };
}

export interface FullScreenEventWindow {
  isDestroyed: () => boolean;
  isFullScreen: () => boolean;
  on(event: "enter-full-screen", listener: () => void): unknown;
  on(event: "leave-full-screen", listener: () => void): unknown;
  webContents: {
    send: (channel: string, fullScreen: boolean) => void;
  };
}

export function installWindowFullScreenEvents(
  window: FullScreenEventWindow,
): void {
  const report = () => {
    if (!window.isDestroyed()) {
      window.webContents.send(
        WINDOW_FULLSCREEN_CHANGED_CHANNEL,
        window.isFullScreen(),
      );
    }
  };
  window.on("enter-full-screen", report);
  window.on("leave-full-screen", report);
}

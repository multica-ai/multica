// @vitest-environment node
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  parseThemeMode,
  parseWindowVibrancyRequest,
  parseWindowVibrancyState,
  WINDOW_FULLSCREEN_CHANGED_CHANNEL,
} from "../shared/window-chrome";
import {
  createWindowChromeOptions,
  installWindowFullScreenEvents,
  loadThemeMode,
  loadWindowPreferences,
  MACOS_VIBRANCY_BACKGROUND_COLOR,
  MACOS_VIBRANCY_MATERIAL,
  resolveEffectiveWindowVibrancy,
  resolveWindowBackgroundColor,
  resolveWindowIsDark,
  saveThemeMode,
  saveWindowPreferences,
  themePreferencesPath,
  type FullScreenEventWindow,
} from "./window-theme";

const tempDirs: string[] = [];

function createTempDir(): string {
  const dir = mkdtempSync(join(tmpdir(), "multica-window-theme-"));
  tempDirs.push(dir);
  return dir;
}

afterEach(() => {
  while (tempDirs.length > 0) {
    rmSync(tempDirs.pop()!, { recursive: true, force: true });
  }
});

describe("parseThemeMode & persistence", () => {
  it("accepts only light, dark, and system", () => {
    expect(parseThemeMode("light")).toBe("light");
    expect(parseThemeMode("dark")).toBe("dark");
    expect(parseThemeMode("system")).toBe("system");
    expect(parseThemeMode("sepia")).toBeNull();
    expect(parseThemeMode(null)).toBeNull();
    expect(parseThemeMode(123)).toBeNull();
  });

  it("defaults to system when missing or corrupt and round-trips saved values", () => {
    const file = themePreferencesPath(createTempDir());
    expect(loadThemeMode(file)).toBe("system");

    saveThemeMode(file, "dark");
    expect(loadThemeMode(file)).toBe("dark");

    saveThemeMode(file, "light");
    expect(loadThemeMode(file)).toBe("light");

    writeFileSync(file, "{not valid json", "utf8");
    expect(loadThemeMode(file)).toBe("system");
  });

  it("resolves dark state from explicit mode or system preference", () => {
    expect(resolveWindowIsDark("dark", false)).toBe(true);
    expect(resolveWindowIsDark("dark", true)).toBe(true);
    expect(resolveWindowIsDark("light", true)).toBe(false);
    expect(resolveWindowIsDark("light", false)).toBe(false);
    expect(resolveWindowIsDark("system", true)).toBe(true);
    expect(resolveWindowIsDark("system", false)).toBe(false);
  });
});

describe("createWindowChromeOptions", () => {
  it("uses dark and light shell/canvas colors matching tokens.css", () => {
    expect(resolveWindowBackgroundColor("main", false)).toBe("#f3f3f4");
    expect(resolveWindowBackgroundColor("main", true)).toBe("#0c0c0e");
    expect(resolveWindowBackgroundColor("issue", false)).toBe("#fbfbfb");
    expect(resolveWindowBackgroundColor("issue", true)).toBe("#111114");
  });

  it("configures hiddenInset and centered traffic lights on macOS", () => {
    expect(
      createWindowChromeOptions({ kind: "main", platform: "darwin", isDark: true }),
    ).toEqual({
      backgroundColor: "#0c0c0e",
      titleBarStyle: "hiddenInset",
      trafficLightPosition: { x: 16, y: 13 },
    });

    expect(
      createWindowChromeOptions({ kind: "issue", platform: "darwin", isDark: false }),
    ).toEqual({
      backgroundColor: "#fbfbfb",
      titleBarStyle: "hiddenInset",
      trafficLightPosition: { x: 16, y: 17 },
    });
  });

  it("configures hidden titleBarStyle with themed titleBarOverlay on Windows", () => {
    expect(
      createWindowChromeOptions({ kind: "main", platform: "win32", isDark: true }),
    ).toEqual({
      backgroundColor: "#0c0c0e",
      titleBarStyle: "hidden",
      titleBarOverlay: {
        color: "#00000000",
        symbolColor: "#fafafa",
        height: 40,
      },
    });

    expect(
      createWindowChromeOptions({ kind: "issue", platform: "win32", isDark: false }),
    ).toEqual({
      backgroundColor: "#fbfbfb",
      titleBarStyle: "hidden",
      titleBarOverlay: {
        color: "#00000000",
        symbolColor: "#09090b",
        height: 48,
      },
    });
  });

  it("omits custom title bar overrides on Linux so native WM decorations stay intact", () => {
    const opts = createWindowChromeOptions({
      kind: "main",
      platform: "linux",
      isDark: true,
    });
    expect(opts).toEqual({ backgroundColor: "#0c0c0e" });
    expect(opts.titleBarStyle).toBeUndefined();
    expect(opts.trafficLightPosition).toBeUndefined();
    expect(opts.titleBarOverlay).toBeUndefined();
  });
});

describe("installWindowFullScreenEvents", () => {
  it("pushes fullscreen state transitions to webContents and ignores destroyed windows", () => {
    const listeners = new Map<string, () => void>();
    let fullScreen = false;
    let destroyed = false;
    const send = vi.fn();

    const win: FullScreenEventWindow = {
      isDestroyed: () => destroyed,
      isFullScreen: () => fullScreen,
      on: (event, listener) => {
        listeners.set(event, listener);
      },
      webContents: { send },
    };

    installWindowFullScreenEvents(win);

    fullScreen = true;
    listeners.get("enter-full-screen")?.();
    expect(send).toHaveBeenCalledWith(WINDOW_FULLSCREEN_CHANGED_CHANNEL, true);

    fullScreen = false;
    listeners.get("leave-full-screen")?.();
    expect(send).toHaveBeenCalledWith(WINDOW_FULLSCREEN_CHANGED_CHANNEL, false);

    send.mockClear();
    destroyed = true;
    listeners.get("enter-full-screen")?.();
    expect(send).not.toHaveBeenCalled();
  });
});

describe("window vibrancy preferences and degradation", () => {
  it("persists vibrancy alongside mode while staying backward-compatible with mode-only files", () => {
    const file = themePreferencesPath(createTempDir());
    expect(loadWindowPreferences(file)).toEqual({ mode: "system", vibrancy: false });

    writeFileSync(file, JSON.stringify({ mode: "dark" }), "utf8");
    expect(loadWindowPreferences(file)).toEqual({ mode: "dark", vibrancy: false });

    saveWindowPreferences(file, { mode: "dark", vibrancy: true });
    expect(loadWindowPreferences(file)).toEqual({ mode: "dark", vibrancy: true });

    // Legacy saveThemeMode preserves vibrancy.
    saveThemeMode(file, "light");
    expect(loadWindowPreferences(file)).toEqual({ mode: "light", vibrancy: true });
  });

  it("parses vibrancy IPC payloads defensively", () => {
    expect(parseWindowVibrancyRequest({ enabled: true, blocked: false })).toEqual({
      enabled: true,
      blocked: false,
    });
    expect(parseWindowVibrancyRequest({ enabled: true })).toEqual({
      enabled: true,
      blocked: false,
    });
    expect(parseWindowVibrancyRequest({ enabled: "yes" })).toBeNull();
    expect(parseWindowVibrancyState({ active: true, reducedTransparency: false })).toEqual({
      active: true,
      reducedTransparency: false,
    });
    expect(parseWindowVibrancyState({ active: true })).toBeNull();
  });

  it("enables vibrancy only on macOS main windows and degrades on blocked / reduced transparency / other platforms", () => {
    expect(
      resolveEffectiveWindowVibrancy({
        kind: "main",
        platform: "darwin",
        enabled: true,
      }),
    ).toBe(true);
    expect(
      resolveEffectiveWindowVibrancy({
        kind: "issue",
        platform: "darwin",
        enabled: true,
      }),
    ).toBe(false);
    expect(
      resolveEffectiveWindowVibrancy({
        kind: "main",
        platform: "darwin",
        enabled: true,
        blocked: true,
      }),
    ).toBe(false);
    expect(
      resolveEffectiveWindowVibrancy({
        kind: "main",
        platform: "darwin",
        enabled: true,
        prefersReducedTransparency: true,
      }),
    ).toBe(false);
    expect(
      resolveEffectiveWindowVibrancy({
        kind: "main",
        platform: "win32",
        enabled: true,
      }),
    ).toBe(false);
    expect(
      resolveEffectiveWindowVibrancy({
        kind: "main",
        platform: "linux",
        enabled: true,
      }),
    ).toBe(false);
  });

  it("configures sidebar vibrancy with transparent background on macOS main windows only", () => {
    expect(
      createWindowChromeOptions({
        kind: "main",
        platform: "darwin",
        isDark: true,
        vibrancy: true,
      }),
    ).toEqual({
      backgroundColor: MACOS_VIBRANCY_BACKGROUND_COLOR,
      titleBarStyle: "hiddenInset",
      trafficLightPosition: { x: 16, y: 13 },
      vibrancy: MACOS_VIBRANCY_MATERIAL,
      visualEffectState: "followWindow",
    });

    // Dedicated issue windows remain opaque even if vibrancy is passed.
    expect(
      createWindowChromeOptions({
        kind: "issue",
        platform: "darwin",
        isDark: true,
        vibrancy: true,
      }),
    ).toEqual({
      backgroundColor: "#111114",
      titleBarStyle: "hiddenInset",
      trafficLightPosition: { x: 16, y: 17 },
    });
  });
});

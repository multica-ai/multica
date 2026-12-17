// @vitest-environment node
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  parseThemeMode,
  WINDOW_FULLSCREEN_CHANGED_CHANNEL,
} from "../shared/window-chrome";
import {
  createWindowChromeOptions,
  installWindowFullScreenEvents,
  loadThemeMode,
  resolveWindowBackgroundColor,
  resolveWindowIsDark,
  resolveWindowsTitleBarOverlay,
  saveThemeMode,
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

  it("draws light caption glyphs over an immersive overlay in either theme", () => {
    // Full-window overlays (attachment viewer, deliverables overview) are
    // always dark, so dark glyphs from the light theme would vanish on them.
    expect(resolveWindowsTitleBarOverlay("main", false, { immersive: true })).toEqual({
      color: "#00000000",
      symbolColor: "#fafafa",
      height: 40,
    });
    expect(resolveWindowsTitleBarOverlay("issue", false).symbolColor).toBe("#09090b");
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

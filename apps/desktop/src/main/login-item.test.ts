// @vitest-environment node

import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { LOGIN_ITEM_HIDDEN_ARG, parseLoginItemUpdate } from "../shared/login-item";
import {
  createLoginItemController,
  DEFAULT_LOGIN_ITEM_IDENTITY,
  detectSilentLaunchSupport,
  escapeDesktopEntryExecArg,
  formatLinuxAutostartDesktopEntry,
  LINUX_AUTOSTART_MARKER,
  LoginItemError,
  parseLinuxAutostartEntry,
  resolveLinuxAutostartPath,
  type LoginItemAppAdapter,
} from "./login-item";

let tempDir: string;

beforeEach(() => {
  tempDir = mkdtempSync(join(tmpdir(), "multica-login-item-"));
});

afterEach(() => {
  rmSync(tempDir, { recursive: true, force: true });
});

function createMockApp(
  overrides: Partial<LoginItemAppAdapter> = {},
): LoginItemAppAdapter {
  return {
    isPackaged: true,
    getLoginItemSettings: vi.fn(() => ({
      openAtLogin: false,
      wasOpenedAtLogin: false,
      status: "not-registered" as const,
      executableWillLaunchAtLogin: false,
      launchItems: [],
    })),
    setLoginItemSettings: vi.fn(),
    ...overrides,
  };
}

describe("parseLoginItemUpdate", () => {
  it("accepts valid boolean updates and rejects malformed payloads", () => {
    expect(parseLoginItemUpdate({ openAtLogin: true })).toEqual({
      openAtLogin: true,
    });
    expect(
      parseLoginItemUpdate({ openAtLogin: false, openAsHidden: true }),
    ).toEqual({ openAtLogin: false, openAsHidden: true });
    expect(parseLoginItemUpdate({})).toBeNull();
    expect(parseLoginItemUpdate(null)).toBeNull();
    expect(parseLoginItemUpdate([])).toBeNull();
    expect(parseLoginItemUpdate({ openAtLogin: "yes" })).toBeNull();
    expect(parseLoginItemUpdate({ openAsHidden: 1 })).toBeNull();
  });
});

describe("dev / unpackaged protection", () => {
  it("disables login item reads and refuses writes when unpackaged", () => {
    const app = createMockApp({ isPackaged: false });
    const reportError = vi.fn();
    const controller = createLoginItemController({
      app,
      identity: DEFAULT_LOGIN_ITEM_IDENTITY,
      userDataPath: tempDir,
      platform: "darwin",
      reportError,
    });

    expect(controller.getState()).toEqual({
      openAtLogin: false,
      openAsHidden: false,
      status: "unavailable",
      supported: false,
      silentLaunchSupport: "tray",
    });
    expect(() => controller.setSettings({ openAtLogin: true })).toThrow(
      LoginItemError,
    );
    expect(app.setLoginItemSettings).not.toHaveBeenCalled();
    expect(reportError).toHaveBeenCalledWith(expect.any(LoginItemError), {
      component: "login-item",
      operation: "toggle_autostart",
      platform: "darwin",
      errorCode: "unsupported",
    });
    expect(controller.resolveStartupWindowBehavior([LOGIN_ITEM_HIDDEN_ARG])).toBe(
      "normal",
    );
  });
});

describe("macOS (darwin) login items", () => {
  it("maps SMAppService status including requires-approval and persists silent launch", () => {
    let osStatus: Electron.LoginItemSettings["status"] = "not-registered";
    let wasOpenedAtLogin = false;
    const app = createMockApp({
      getLoginItemSettings: vi.fn(() => ({
        openAtLogin: osStatus === "enabled",
        wasOpenedAtLogin,
        status: osStatus,
        executableWillLaunchAtLogin: false,
        launchItems: [],
      })),
      setLoginItemSettings: vi.fn((settings) => {
        osStatus = settings.openAtLogin ? "requires-approval" : "not-registered";
      }),
    });
    const controller = createLoginItemController({
      app,
      identity: DEFAULT_LOGIN_ITEM_IDENTITY,
      userDataPath: tempDir,
      platform: "darwin",
    });

    expect(controller.getState()).toMatchObject({
      openAtLogin: false,
      openAsHidden: false,
      status: "disabled",
      supported: true,
    });

    const enabled = controller.setSettings({ openAtLogin: true });
    expect(app.setLoginItemSettings).toHaveBeenCalledWith({
      openAtLogin: true,
      type: "mainAppService",
    });
    expect(enabled).toMatchObject({
      openAtLogin: true,
      status: "requires-approval",
    });

    osStatus = "enabled";
    const silent = controller.setSettings({ openAsHidden: true });
    expect(silent).toMatchObject({
      openAtLogin: true,
      openAsHidden: true,
      status: "enabled",
    });
    expect(app.setLoginItemSettings).toHaveBeenCalledTimes(1);

    wasOpenedAtLogin = true;
    expect(controller.resolveStartupWindowBehavior([])).toBe("hidden-to-tray");
    wasOpenedAtLogin = false;
    expect(controller.resolveStartupWindowBehavior([])).toBe("normal");
    expect(controller.resolveStartupWindowBehavior([LOGIN_ITEM_HIDDEN_ARG])).toBe(
      "hidden-to-tray",
    );
  });

  it("no-ops when values are unchanged and reports OS write failures", () => {
    const app = createMockApp();
    const reportError = vi.fn();
    const controller = createLoginItemController({
      app,
      identity: DEFAULT_LOGIN_ITEM_IDENTITY,
      userDataPath: tempDir,
      platform: "darwin",
      reportError,
    });

    expect(controller.setSettings({ openAtLogin: false })).toMatchObject({
      openAtLogin: false,
      status: "disabled",
    });
    expect(app.setLoginItemSettings).not.toHaveBeenCalled();
    expect(reportError).not.toHaveBeenCalled();

    const osError = Object.assign(new Error("permission denied"), {
      code: "EACCES",
    });
    vi.mocked(app.setLoginItemSettings).mockImplementationOnce(() => {
      throw osError;
    });
    expect(() => controller.setSettings({ openAtLogin: true })).toThrow(
      LoginItemError,
    );
    expect(reportError).toHaveBeenCalledWith(osError, {
      component: "login-item",
      operation: "toggle_autostart",
      platform: "darwin",
      errorCode: "forbidden",
    });
  });
});

describe("Windows (win32) login items", () => {
  const execPath = "C:\\Program Files\\Multica\\Multica.exe";

  it("uses appId as key name, keeps args consistent, and detects system-disabled state", () => {
    let entry: Electron.LaunchItems | null = null;
    const app = createMockApp({
      getLoginItemSettings: vi.fn((options) => {
        const expectedArgs = options?.args ?? [];
        const matchesArgs =
          entry !== null &&
          entry.args.length === expectedArgs.length &&
          entry.args.every((v, i) => v === expectedArgs[i]);
        return {
          openAtLogin: matchesArgs,
          wasOpenedAtLogin: false,
          status: "not-registered" as const,
          executableWillLaunchAtLogin: entry ? entry.enabled : false,
          launchItems: entry ? [entry] : [],
        };
      }),
      setLoginItemSettings: vi.fn((settings) => {
        if (settings.openAtLogin) {
          entry = {
            name: settings.name ?? "",
            path: settings.path ?? execPath,
            args: settings.args ?? [],
            scope: "user",
            enabled: settings.enabled ?? true,
          };
        } else if (
          entry &&
          entry.args.length === (settings.args ?? []).length &&
          entry.args.every((v, i) => v === (settings.args ?? [])[i])
        ) {
          entry = null;
        }
      }),
    });

    const controller = createLoginItemController({
      app,
      identity: DEFAULT_LOGIN_ITEM_IDENTITY,
      userDataPath: tempDir,
      platform: "win32",
      execPath,
    });

    controller.setSettings({ openAtLogin: true, openAsHidden: true });
    expect(entry).toEqual({
      name: "ai.multica.desktop",
      path: execPath,
      args: [LOGIN_ITEM_HIDDEN_ARG],
      scope: "user",
      enabled: true,
    });
    expect(controller.getState()).toMatchObject({
      openAtLogin: true,
      openAsHidden: true,
      status: "enabled",
    });
    expect(controller.resolveStartupWindowBehavior([LOGIN_ITEM_HIDDEN_ARG])).toBe(
      "hidden-to-tray",
    );
    expect(controller.resolveStartupWindowBehavior([])).toBe("normal");

    // Simulate user disabling the startup entry in Windows Task Manager.
    entry = { ...entry!, enabled: false };
    expect(controller.getState()).toMatchObject({
      openAtLogin: true,
      openAsHidden: true,
      status: "disabled-by-system",
    });

    // Re-enabling flips enabled back to true.
    controller.setSettings({ openAtLogin: true });
    expect(entry!.enabled).toBe(true);
    expect(controller.getState().status).toBe("enabled");

    // Disabling removes the exact args signature.
    controller.setSettings({ openAtLogin: false });
    expect(entry).toBeNull();
    expect(controller.getState()).toMatchObject({
      openAtLogin: false,
      status: "disabled",
    });
  });
});

describe("Linux XDG autostart", () => {
  it("escapes spaces and special chars in Exec and parses them back", () => {
    const rawPath = '/opt/Multica/$app "beta" 100%/multica-desktop';
    const escaped = escapeDesktopEntryExecArg(rawPath);
    expect(escaped).toBe('"/opt/Multica/\\$app \\"beta\\" 100%%/multica-desktop"');
    const content = formatLinuxAutostartDesktopEntry({
      productName: "Multica",
      executablePath: rawPath,
      openAsHidden: true,
    });
    expect(parseLinuxAutostartEntry(content)).toEqual({
      managed: true,
      disabledBySystem: false,
      openAsHidden: true,
      executablePath: rawPath,
    });
  });

  it("uses APPIMAGE path, reconciles moved AppImage, and protects unmanaged entries", () => {
    const xdgDir = join(tempDir, "xdg-config");
    const home = join(tempDir, "home");
    const oldAppImage = "/home/user/Downloads/Multica-1.0.0.AppImage";
    const newAppImage = "/home/user/Apps/Multica-1.1.0.AppImage";
    const app = createMockApp();
    const reportError = vi.fn();

    const controller = createLoginItemController({
      app,
      identity: DEFAULT_LOGIN_ITEM_IDENTITY,
      userDataPath: tempDir,
      platform: "linux",
      env: { XDG_CONFIG_HOME: xdgDir, APPIMAGE: oldAppImage, XDG_CURRENT_DESKTOP: "KDE" },
      execPath: "/tmp/.mount_multica123/multica-desktop",
      homeDir: home,
      reportError,
    });

    const desktopPath = resolveLinuxAutostartPath(
      DEFAULT_LOGIN_ITEM_IDENTITY.executableName,
      { XDG_CONFIG_HOME: xdgDir },
      home,
    );
    controller.setSettings({ openAtLogin: true, openAsHidden: true });
    const written = readFileSync(desktopPath, "utf8");
    expect(written.startsWith(LINUX_AUTOSTART_MARKER)).toBe(true);
    expect(written).toContain(`Exec="${oldAppImage}" --hidden`);

    // Simulate moved AppImage on next launch.
    const movedController = createLoginItemController({
      app,
      identity: DEFAULT_LOGIN_ITEM_IDENTITY,
      userDataPath: tempDir,
      platform: "linux",
      env: { XDG_CONFIG_HOME: xdgDir, APPIMAGE: newAppImage, XDG_CURRENT_DESKTOP: "KDE" },
      execPath: "/tmp/.mount_multica456/multica-desktop",
      homeDir: home,
      reportError,
    });
    expect(movedController.reconcileOnStartup()).toBe(true);
    expect(readFileSync(desktopPath, "utf8")).toContain(
      `Exec="${newAppImage}" --hidden`,
    );
    expect(movedController.reconcileOnStartup()).toBe(false);

    // Simulate user disabling the entry via desktop environment.
    writeFileSync(desktopPath, `${readFileSync(desktopPath, "utf8")}Hidden=true\n`, "utf8");
    expect(movedController.getState()).toMatchObject({
      openAtLogin: true,
      openAsHidden: true,
      status: "disabled-by-system",
    });

    // Replace with an unmanaged user-written file and verify zero overwrite/delete.
    mkdirSync(join(xdgDir, "autostart"), { recursive: true });
    const userContent = "[Desktop Entry]\nType=Application\nExec=/custom/bin/app\n";
    writeFileSync(desktopPath, userContent, "utf8");
    expect(movedController.getState().status).toBe("unmanaged-conflict");
    expect(() => movedController.setSettings({ openAtLogin: true })).toThrow(
      LoginItemError,
    );
    expect(reportError).toHaveBeenCalledWith(expect.any(LoginItemError), {
      component: "login-item",
      operation: "toggle_autostart",
      platform: "linux",
      errorCode: "conflict",
    });
    expect(readFileSync(desktopPath, "utf8")).toBe(userContent);
    expect(movedController.reconcileOnStartup()).toBe(false);
  });

  it("degrades silent launch to minimized on plain GNOME without AppIndicator or when tray is unavailable", () => {
    expect(
      detectSilentLaunchSupport({
        platform: "linux",
        trayAvailable: true,
        env: { XDG_CURRENT_DESKTOP: "GNOME" },
        homeDir: "/home/alice",
        fileExists: () => false,
      }),
    ).toBe("minimize");

    expect(
      detectSilentLaunchSupport({
        platform: "linux",
        trayAvailable: true,
        env: { XDG_CURRENT_DESKTOP: "GNOME" },
        homeDir: "/home/alice",
        fileExists: (p) => p.includes("appindicatorsupport"),
      }),
    ).toBe("tray");

    expect(
      detectSilentLaunchSupport({
        platform: "linux",
        trayAvailable: true,
        env: { XDG_CURRENT_DESKTOP: "ubuntu:GNOME" },
        homeDir: "/home/alice",
        fileExists: () => false,
      }),
    ).toBe("tray");

    const controller = createLoginItemController({
      app: createMockApp(),
      identity: DEFAULT_LOGIN_ITEM_IDENTITY,
      userDataPath: tempDir,
      platform: "linux",
      env: { XDG_CURRENT_DESKTOP: "GNOME" },
      homeDir: "/home/alice",
      fileExists: () => false,
      trayAvailable: true,
    });
    expect(controller.resolveStartupWindowBehavior([LOGIN_ITEM_HIDDEN_ARG])).toBe(
      "minimized",
    );

    const darwinNoTray = createLoginItemController({
      app: createMockApp(),
      identity: DEFAULT_LOGIN_ITEM_IDENTITY,
      userDataPath: tempDir,
      platform: "darwin",
      trayAvailable: false,
    });
    expect(darwinNoTray.getState().silentLaunchSupport).toBe("minimize");
    expect(darwinNoTray.resolveStartupWindowBehavior([LOGIN_ITEM_HIDDEN_ARG])).toBe(
      "minimized",
    );
  });
});

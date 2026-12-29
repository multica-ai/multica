// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { BrowserWindow, WebContents } from "electron";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

type Handler = (...args: unknown[]) => void;
type IpcHandler = (...args: unknown[]) => unknown;

const ctx = vi.hoisted(() => ({
  handlers: new Map<string, Handler[]>(),
  ipcHandlers: new Map<string, IpcHandler>(),
  ipcHandle: vi.fn(),
  checkForUpdates: vi.fn(async () => ({
    updateInfo: { version: "0.3.18" },
    isUpdateAvailable: false,
  })),
  downloadUpdate: vi.fn(),
  quitAndInstall: vi.fn(),
  getVersion: vi.fn(() => "0.3.17"),
  appHandlers: new Map<string, Handler[]>(),
  appQuit: vi.fn(),
  userDataPath: "",
  windowByWebContents: new Map<unknown, BrowserWindow>(),
}));

vi.mock("electron-updater", () => {
  let channel: string | undefined;
  const autoUpdater = {
    autoDownload: false,
    autoInstallOnAppQuit: false,
    autoRunAppAfterInstall: true,
    get channel() { return channel; },
    set channel(value: string | undefined) {
      channel = value;
      this.allowDowngrade = true;
    },
    allowDowngrade: false,
    on: vi.fn((event: string, handler: Handler) => {
      const handlers = ctx.handlers.get(event) ?? [];
      handlers.push(handler);
      ctx.handlers.set(event, handlers);
      return autoUpdater;
    }),
    checkForUpdates: ctx.checkForUpdates,
    downloadUpdate: ctx.downloadUpdate,
    quitAndInstall: ctx.quitAndInstall,
  };
  return { autoUpdater };
});

vi.mock("electron", () => ({
  app: {
    getVersion: ctx.getVersion,
    getPath: vi.fn(() => ctx.userDataPath),
    on: vi.fn((event: string, handler: Handler) => {
      const handlers = ctx.appHandlers.get(event) ?? [];
      handlers.push(handler);
      ctx.appHandlers.set(event, handlers);
    }),
    quit: ctx.appQuit,
  },
  BrowserWindow: class BrowserWindow {
    static fromWebContents(wc: unknown) {
      return ctx.windowByWebContents.get(wc) ?? null;
    }
  },
  ipcMain: {
    handle: ctx.ipcHandle,
  },
}));

import { autoUpdater } from "electron-updater";
import {
  configureMacX64UpdateChannel,
  createElectronBusyInstallPrompt,
  setupAutoUpdater,
  type UpdaterDaemonGate,
} from "./updater";
import { updaterPreferencesPath } from "./updater-preferences";

it("disables downgrades after selecting the Windows arm64 channel", async () => {
  vi.stubGlobal("process", { ...process, platform: "win32", arch: "arm64" });
  vi.resetModules();
  try {
    await import("./updater");
    expect(autoUpdater.channel).toBe("latest-arm64");
    expect(autoUpdater.allowDowngrade).toBe(false);
  } finally {
    vi.unstubAllGlobals();
    vi.resetModules();
  }
});

describe("macOS x64 update channel", () => {
  it("does not touch established architecture paths", () => {
    for (const [platform, arch] of [
      ["darwin", "arm64"],
      ["win32", "x64"],
      ["win32", "arm64"],
      ["linux", "arm64"],
    ] as const) {
      const updater = { channel: null, allowDowngrade: true };

      configureMacX64UpdateChannel(updater, platform, arch);

      expect(updater).toEqual({ channel: null, allowDowngrade: true });
    }
  });

  it("does not enable downgrades when selecting an architecture feed", () => {
    const updater = { channel: null, allowDowngrade: true };

    configureMacX64UpdateChannel(updater, "darwin", "x64");

    expect(updater).toEqual({
      channel: "latest-x64",
      allowDowngrade: false,
    });
  });
});

function emitUpdater(event: string, ...args: unknown[]) {
  for (const handler of ctx.handlers.get(event) ?? []) {
    handler(...args);
  }
}

async function invokeIpc(channel: string, ...args: unknown[]) {
  const handler = ctx.ipcHandlers.get(channel);
  if (!handler) throw new Error(`Missing IPC handler: ${channel}`);
  return handler({}, ...args);
}

async function invokeIpcFrom(
  sender: unknown,
  channel: string,
  ...args: unknown[]
) {
  const handler = ctx.ipcHandlers.get(channel);
  if (!handler) throw new Error(`Missing IPC handler: ${channel}`);
  return handler({ sender }, ...args);
}

function emitApp(event: string, ...args: unknown[]) {
  for (const handler of ctx.appHandlers.get(event) ?? []) {
    handler(...args);
  }
}

function makeWindow(options?: { focused?: boolean; minimized?: boolean }) {
  const send = vi.fn();
  const closedListeners: Array<() => void> = [];
  const listeners = new Map<string, Handler[]>();
  const hooks = new Map<number, Array<(wParam: Buffer, lParam: Buffer) => void>>();
  let destroyed = false;
  let minimized = Boolean(options?.minimized);
  const webContents = {
    isDestroyed: () => destroyed,
    send,
  };
  const win = {
    isDestroyed: () => destroyed,
    isFocused: () => Boolean(options?.focused),
    isMinimized: () => minimized,
    on: (event: string, listener: Handler) => {
      const list = listeners.get(event) ?? [];
      list.push(listener);
      listeners.set(event, list);
    },
    once: (event: string, listener: () => void) => {
      if (event === "closed") closedListeners.push(listener);
    },
    isWindowMessageHooked: (message: number) => hooks.has(message),
    hookWindowMessage: (message: number, cb: (wParam: Buffer, lParam: Buffer) => void) => {
      const list = hooks.get(message) ?? [];
      list.push(cb);
      hooks.set(message, list);
    },
    webContents,
  } as unknown as BrowserWindow;
  ctx.windowByWebContents.set(webContents, win);
  return {
    win,
    send,
    emit: (event: string) => {
      for (const listener of listeners.get(event) ?? []) {
        listener({ preventDefault: vi.fn() });
      }
    },
    sendWindowMessage: (message: number, wParam: Buffer, lParam: Buffer = Buffer.alloc(8)) => {
      for (const cb of hooks.get(message) ?? []) cb(wParam, lParam);
    },
    setMinimized: (next: boolean) => {
      minimized = next;
    },
    close: () => {
      destroyed = true;
      for (const listener of closedListeners.splice(0)) listener();
    },
  };
}

function makeDestroyedWindow() {
  return {
    isDestroyed: () => true,
    get webContents(): WebContents {
      throw new TypeError("Object has been destroyed");
    },
  } as unknown as BrowserWindow;
}

function makeWindowWithDestroyedWebContents() {
  const send = vi.fn(() => {
    throw new TypeError("Object has been destroyed");
  });
  return {
    win: {
      isDestroyed: () => false,
      webContents: {
        isDestroyed: () => true,
        send,
      },
    } as unknown as BrowserWindow,
    send,
  };
}

function makeWindowWithThrowingSend(error: Error) {
  const send = vi.fn(() => {
    throw error;
  });
  return {
    win: {
      isDestroyed: () => false,
      webContents: {
        isDestroyed: () => false,
        send,
      },
    } as unknown as BrowserWindow,
    send,
  };
}

describe("setupAutoUpdater", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    ctx.userDataPath = mkdtempSync(join(tmpdir(), "multica-updater-test-"));
    ctx.handlers.clear();
    ctx.ipcHandlers.clear();
    ctx.ipcHandle.mockClear();
    ctx.ipcHandle.mockImplementation((channel: string, handler: IpcHandler) => {
      ctx.ipcHandlers.set(channel, handler);
    });
    ctx.checkForUpdates.mockClear();
    ctx.downloadUpdate.mockClear();
    ctx.quitAndInstall.mockClear();
    ctx.getVersion.mockClear();
    ctx.windowByWebContents.clear();
  });

  afterEach(() => {
    vi.clearAllTimers();
    vi.useRealTimers();
    rmSync(ctx.userDataPath, { recursive: true, force: true });
  });

  it("enables automatic background updates by default", async () => {
    setupAutoUpdater(() => []);

    await expect(invokeIpc("updater:get-preferences")).resolves.toEqual({
      automaticUpdates: true,
    });

    await vi.advanceTimersByTimeAsync(5_000);
    expect(ctx.checkForUpdates).toHaveBeenCalledTimes(1);
  });

  it("skips startup and periodic checks when automatic updates are disabled", async () => {
    writeFileSync(
      updaterPreferencesPath(ctx.userDataPath),
      JSON.stringify({ automaticUpdates: false }),
    );
    setupAutoUpdater(() => []);

    // Let the async preference load settle before advancing timers; otherwise
    // the in-flight readFile can resolve after afterEach() removes the temp
    // dir, default back to enabled=true, and fire a background check into the
    // next test's freshly-cleared mock (flake on slow CI).
    await invokeIpc("updater:get-preferences");

    await vi.advanceTimersByTimeAsync(60 * 60 * 1000 + 5_000);

    expect(ctx.checkForUpdates).not.toHaveBeenCalled();
  });

  it("persists the automatic update preference and stops future background checks", async () => {
    setupAutoUpdater(() => []);

    await expect(
      invokeIpc("updater:set-automatic-updates", false),
    ).resolves.toEqual({ automaticUpdates: false });
    expect(
      JSON.parse(
        readFileSync(updaterPreferencesPath(ctx.userDataPath), "utf-8"),
      ),
    ).toEqual({ automaticUpdates: false });

    await vi.advanceTimersByTimeAsync(60 * 60 * 1000 + 5_000);
    expect(ctx.checkForUpdates).not.toHaveBeenCalled();
  });

  it("targets only the preferred window for auto-open and syncs dismissal across all windows", async () => {
    const secondary = makeWindow();
    const focused = makeWindow({ focused: true });
    setupAutoUpdater(() => [secondary.win, focused.win], {
      getPreferredPromptWindow: () => focused.win,
    });
    await invokeIpc("updater:get-preferences");

    emitUpdater("update-downloaded", { version: "0.14.3" });
    await vi.advanceTimersByTimeAsync(0);

    expect(focused.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.14.3",
      shouldAutoOpen: true,
      dismissed: false,
    });
    expect(secondary.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.14.3",
      shouldAutoOpen: false,
      dismissed: false,
    });

    await expect(
      invokeIpcFrom(focused.win.webContents, "updater:get-prompt-state"),
    ).resolves.toEqual({ version: "0.14.3", shouldAutoOpen: true, dismissed: false });
    await expect(
      invokeIpcFrom(secondary.win.webContents, "updater:get-prompt-state"),
    ).resolves.toEqual({ version: "0.14.3", shouldAutoOpen: false, dismissed: false });

    focused.send.mockClear();
    secondary.send.mockClear();
    await invokeIpc("updater:dismiss-prompt", "0.14.3");

    expect(focused.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.14.3",
      shouldAutoOpen: false,
      dismissed: true,
    });
    expect(secondary.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.14.3",
      shouldAutoOpen: false,
      dismissed: true,
    });
    expect(
      JSON.parse(
        readFileSync(updaterPreferencesPath(ctx.userDataPath), "utf-8"),
      ),
    ).toEqual({ automaticUpdates: true, dismissedVersion: "0.14.3" });

    // Toggling automatic updates preserves dismissedVersion on disk.
    await invokeIpc("updater:set-automatic-updates", false);
    expect(
      JSON.parse(
        readFileSync(updaterPreferencesPath(ctx.userDataPath), "utf-8"),
      ),
    ).toEqual({ automaticUpdates: false, dismissedVersion: "0.14.3" });

    // A newer version re-arms the proactive auto-open prompt once.
    focused.send.mockClear();
    emitUpdater("update-downloaded", { version: "0.14.4" });
    await vi.advanceTimersByTimeAsync(0);
    expect(focused.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.14.4",
      shouldAutoOpen: true,
      dismissed: false,
    });
  });

  it("suppresses auto-open when dismissedVersion already matches the downloaded release", async () => {
    writeFileSync(
      updaterPreferencesPath(ctx.userDataPath),
      JSON.stringify({ automaticUpdates: true, dismissedVersion: "0.14.3" }),
    );
    const win = makeWindow({ focused: true });
    setupAutoUpdater(() => [win.win]);
    await invokeIpc("updater:get-preferences");

    emitUpdater("update-downloaded", { version: "0.14.3" });
    await vi.advanceTimersByTimeAsync(0);

    expect(win.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.14.3",
      shouldAutoOpen: false,
      dismissed: true,
    });
    await expect(
      invokeIpcFrom(win.win.webContents, "updater:get-prompt-state"),
    ).resolves.toEqual({ version: "0.14.3", shouldAutoOpen: false, dismissed: true });
  });

  it("hands off the auto-open prompt to another open window if the target window closes undismissed", async () => {
    const first = makeWindow({ focused: true });
    const second = makeWindow();
    setupAutoUpdater(() => [first.win, second.win]);
    await invokeIpc("updater:get-preferences");

    emitUpdater("update-downloaded", { version: "0.14.3" });
    await vi.advanceTimersByTimeAsync(0);
    expect(second.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.14.3",
      shouldAutoOpen: false,
      dismissed: false,
    });

    second.send.mockClear();
    first.close();

    expect(second.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.14.3",
      shouldAutoOpen: true,
      dismissed: false,
    });
  });

  it("follows focus to another main window before the prompt is shown, then locks once shown", async () => {
    const first = makeWindow({ focused: true });
    const second = makeWindow();
    setupAutoUpdater(() => [first.win, second.win]);
    await invokeIpc("updater:get-preferences");

    emitUpdater("update-downloaded", { version: "0.18.2" });
    await vi.advanceTimersByTimeAsync(0);
    expect(first.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.18.2",
      shouldAutoOpen: true,
      dismissed: false,
    });
    expect(second.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.18.2",
      shouldAutoOpen: false,
      dismissed: false,
    });

    // User switches to window B before window A finishes its quiet settle.
    first.send.mockClear();
    second.send.mockClear();
    emitApp("browser-window-focus", {}, second.win);

    expect(first.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.18.2",
      shouldAutoOpen: false,
      dismissed: false,
    });
    expect(second.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.18.2",
      shouldAutoOpen: true,
      dismissed: false,
    });

    // Window B actually displays the prompt and reports mark-prompt-shown.
    await invokeIpcFrom(second.win.webContents, "updater:mark-prompt-shown", "0.18.2");

    // Switching focus back to window A must NOT prompt a second time for the same version.
    first.send.mockClear();
    second.send.mockClear();
    emitApp("browser-window-focus", {}, first.win);
    expect(first.send).not.toHaveBeenCalled();
    expect(second.send).not.toHaveBeenCalled();
  });

  it("prefers a non-minimized window when selecting the initial prompt target", async () => {
    const minimized = makeWindow({ focused: true, minimized: true });
    const visible = makeWindow();
    setupAutoUpdater(() => [minimized.win, visible.win], {
      getPreferredPromptWindow: () => minimized.win,
    });
    await invokeIpc("updater:get-preferences");

    emitUpdater("update-downloaded", { version: "0.18.2" });
    await vi.advanceTimersByTimeAsync(0);

    expect(minimized.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.18.2",
      shouldAutoOpen: false,
      dismissed: false,
    });
    expect(visible.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.18.2",
      shouldAutoOpen: true,
      dismissed: false,
    });
  });

  it("keeps ownership pinned to the shown window across minimization, new window queries, and duplicate download events", async () => {
    const first = makeWindow({ focused: true });
    const windows: BrowserWindow[] = [first.win];
    setupAutoUpdater(() => windows);
    await invokeIpc("updater:get-preferences");

    emitUpdater("update-downloaded", { version: "0.18.2" });
    await vi.advanceTimersByTimeAsync(0);
    await invokeIpcFrom(first.win.webContents, "updater:mark-prompt-shown", "0.18.2");

    // Minimize A after it showed 0.18.2, then open/reload B.
    first.setMinimized(true);
    const second = makeWindow({ focused: true });
    windows.push(second.win);

    await expect(
      invokeIpcFrom(second.win.webContents, "updater:get-prompt-state"),
    ).resolves.toEqual({ version: "0.18.2", shouldAutoOpen: false, dismissed: false });
    await expect(
      invokeIpcFrom(first.win.webContents, "updater:get-prompt-state"),
    ).resolves.toEqual({ version: "0.18.2", shouldAutoOpen: true, dismissed: false });

    // Focusing B and receiving a duplicate update-downloaded for the SAME version must not re-prompt in B.
    first.send.mockClear();
    second.send.mockClear();
    emitApp("browser-window-focus", {}, second.win);
    emitUpdater("update-downloaded", { version: "0.18.2" });
    await vi.advanceTimersByTimeAsync(0);

    expect(second.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.18.2",
      shouldAutoOpen: false,
      dismissed: false,
    });

    // A genuinely newer version re-arms in the active non-minimized window B.
    second.send.mockClear();
    emitUpdater("update-downloaded", { version: "0.18.3" });
    await vi.advanceTimersByTimeAsync(0);
    expect(second.send).toHaveBeenCalledWith("updater:prompt-state", {
      version: "0.18.3",
      shouldAutoOpen: true,
      dismissed: false,
    });
  });

  it("rejects empty version strings on updater:dismiss-prompt", async () => {
    setupAutoUpdater(() => []);
    await expect(invokeIpc("updater:dismiss-prompt", "   ")).rejects.toThrow(
      TypeError,
    );
  });

  it("recovers cleanly after a preference write failure without leaking an unhandled rejection", async () => {
    const unhandled: unknown[] = [];
    const onUnhandled = (reason: unknown) => {
      unhandled.push(reason);
    };
    process.on("unhandledRejection", onUnhandled);
    try {
      const prefsPath = updaterPreferencesPath(ctx.userDataPath);
      setupAutoUpdater(() => []);
      await invokeIpc("updater:get-preferences");

      // Block atomic rename onto updater-preferences.json with a directory.
      mkdirSync(prefsPath);
      await expect(
        invokeIpc("updater:set-automatic-updates", false),
      ).rejects.toThrow();

      // Flush microtasks/macrotasks to prove preferencesWriteChain did not leak.
      await vi.advanceTimersByTimeAsync(0);
      expect(unhandled).toEqual([]);
      // In-memory state stays rolled back when disk write failed.
      await expect(invokeIpc("updater:get-preferences")).resolves.toEqual({
        automaticUpdates: true,
      });

      // Removing the directory lets the next serialized write succeed cleanly.
      rmSync(prefsPath, { recursive: true, force: true });
      await expect(
        invokeIpc("updater:set-automatic-updates", false),
      ).resolves.toEqual({ automaticUpdates: false });
      expect(
        JSON.parse(readFileSync(prefsPath, "utf-8")),
      ).toEqual({ automaticUpdates: false });
    } finally {
      process.off("unhandledRejection", onUnhandled);
    }
  });

  it("still allows an explicit manual check when automatic updates are disabled", async () => {
    writeFileSync(
      updaterPreferencesPath(ctx.userDataPath),
      JSON.stringify({ automaticUpdates: false }),
    );
    setupAutoUpdater(() => []);

    await expect(invokeIpc("updater:check")).resolves.toMatchObject({
      ok: true,
    });

    expect(ctx.checkForUpdates).toHaveBeenCalledTimes(1);
  });

  it("forwards update progress to a live renderer", () => {
    const { win, send } = makeWindow();
    setupAutoUpdater(() => [win]);

    emitUpdater("download-progress", { percent: 42 });

    expect(send).toHaveBeenCalledWith("updater:download-progress", {
      percent: 42,
    });
  });

  it("returns a safe reason instead of the raw check failure", async () => {
    const { win, send } = makeWindow();
    setupAutoUpdater(() => [win]);
    const error = Object.assign(new Error("private headers and stack"), { code: "ERR_UPDATER_CHANNEL_FILE_NOT_FOUND" });
    ctx.checkForUpdates.mockRejectedValueOnce(error);
    await expect(invokeIpc("updater:check")).resolves.toEqual({
      ok: false,
      reason: "unavailable",
      error: "Unable to check for updates. Please try again later.",
    });
    emitUpdater("error", error);
    expect(send).not.toHaveBeenCalled();
    await invokeIpc("updater:get-preferences");
  });

  it("broadcasts a download failure once and exposes a recoverable state", async () => {
    const { win, send } = makeWindow();
    setupAutoUpdater(() => [win]);
    let rejectDownload!: (error: Error) => void;
    const downloadPromise = new Promise<unknown>((_resolve, reject) => { rejectDownload = reject; });
    ctx.checkForUpdates.mockImplementationOnce(async () => {
      emitUpdater("update-available", { version: "0.3.18" });
      return { updateInfo: { version: "0.3.18" }, isUpdateAvailable: true, downloadPromise };
    });
    await invokeIpc("updater:check");
    const error = Object.assign(new Error("secret download response"), { code: "ECONNRESET" });
    emitUpdater("error", error);
    rejectDownload(error);
    await vi.advanceTimersByTimeAsync(0);
    expect(send.mock.calls.filter(([channel, state]) => channel === "updater:download-state" && state.status === "error")).toEqual([
      ["updater:download-state", { status: "error", reason: "network" }],
    ]);
    await expect(invokeIpc("updater:get-download-state")).resolves.toEqual({ status: "error", reason: "network" });
    emitUpdater("update-available", { version: "0.3.18" });
    emitUpdater("update-downloaded", { version: "0.3.18" });
    await expect(invokeIpc("updater:get-download-state")).resolves.toEqual({ status: "downloaded", version: "0.3.18" });
  });

  it("handles a rejected download promise even without an updater error event", async () => {
    const { win, send } = makeWindow();
    setupAutoUpdater(() => [win]);
    ctx.checkForUpdates.mockImplementationOnce(async () => {
      emitUpdater("update-available", { version: "0.3.18" });
      return {
        updateInfo: { version: "0.3.18" }, isUpdateAvailable: true,
        downloadPromise: Promise.reject(new Error("download failed")),
      };
    });
    await invokeIpc("updater:check");
    await vi.advanceTimersByTimeAsync(0);
    expect(send).toHaveBeenCalledWith("updater:download-state", { status: "error", reason: "unknown" });
  });

  it("coalesces concurrent manual checks", async () => {
    setupAutoUpdater(() => []);
    let resolve!: (value: { updateInfo: { version: string }; isUpdateAvailable: boolean }) => void;
    ctx.checkForUpdates.mockImplementationOnce(() => new Promise((done) => { resolve = done; }));
    const first = invokeIpc("updater:check");
    const second = invokeIpc("updater:check");
    expect(ctx.checkForUpdates).toHaveBeenCalledTimes(1);
    resolve({ updateInfo: { version: "0.3.18" }, isUpdateAvailable: false });
    await Promise.all([first, second]);
    await invokeIpc("updater:get-preferences");
  });

  it("skips update progress when the BrowserWindow has already been destroyed", () => {
    setupAutoUpdater(() => [makeDestroyedWindow()]);

    expect(() => emitUpdater("download-progress", { percent: 42 })).not.toThrow();
  });

  it("skips update progress when the BrowserWindow webContents has already been destroyed", () => {
    const { win, send } = makeWindowWithDestroyedWebContents();
    setupAutoUpdater(() => [win]);

    expect(() => emitUpdater("download-progress", { percent: 42 })).not.toThrow();
    expect(send).not.toHaveBeenCalled();
  });

  it("skips update progress when webContents.send loses a destroy race", () => {
    const { win, send } = makeWindowWithThrowingSend(
      new TypeError("Object has been destroyed"),
    );
    setupAutoUpdater(() => [win]);

    expect(() => emitUpdater("download-progress", { percent: 42 })).not.toThrow();
    expect(send).toHaveBeenCalledWith("updater:download-progress", {
      percent: 42,
    });
  });

  it("rethrows non-destroy errors from webContents.send", () => {
    const { win } = makeWindowWithThrowingSend(new Error("boom"));
    setupAutoUpdater(() => [win]);

    expect(() => emitUpdater("download-progress", { percent: 42 })).toThrow(
      "boom",
    );
  });
});

describe("Windows update installation", () => {
  function makeGate() {
    return {
      prepare: vi.fn<UpdaterDaemonGate["prepare"]>().mockResolvedValue({ kind: "ready" }),
      resumeAfterAbortedInstall: vi.fn(),
      confirmInstallWhileBusy: vi.fn(async () => false),
    } satisfies UpdaterDaemonGate;
  }

  function emitApp(eventName: string) {
    const event = { preventDefault: vi.fn() };
    for (const handler of ctx.appHandlers.get(eventName) ?? []) handler(event);
    return event;
  }

  beforeEach(() => {
    vi.useFakeTimers();
    ctx.userDataPath = mkdtempSync(join(tmpdir(), "multica-updater-gate-"));
    ctx.handlers.clear();
    ctx.ipcHandlers.clear();
    ctx.appHandlers.clear();
    ctx.appQuit.mockClear();
    ctx.quitAndInstall.mockClear();
    ctx.ipcHandle.mockImplementation((channel: string, handler: IpcHandler) => {
      ctx.ipcHandlers.set(channel, handler);
    });
    autoUpdater.autoInstallOnAppQuit = true;
    autoUpdater.autoRunAppAfterInstall = true;
  });

  afterEach(() => {
    vi.clearAllTimers();
    vi.useRealTimers();
    rmSync(ctx.userDataPath, { recursive: true, force: true });
  });

  it("keeps macOS and Linux on the existing install path", async () => {
    for (const platform of ["darwin", "linux"] as const) {
      const gate = makeGate();
      setupAutoUpdater(() => [], { daemonGate: gate, platform });
      await invokeIpc("updater:install");
      expect(gate.prepare).not.toHaveBeenCalled();
    }
    expect(ctx.quitAndInstall).toHaveBeenCalledTimes(2);
    expect(ctx.appHandlers.get("before-quit")).toBeUndefined();
    expect(autoUpdater.autoInstallOnAppQuit).toBe(true);
  });

  it.each(["ready", "timeout", "error"])("installs after preparation returns %s", async (result) => {
    const gate = makeGate();
    if (result === "error") gate.prepare.mockRejectedValue(new Error("probe failed"));
    else gate.prepare.mockResolvedValue({ kind: result as "ready" | "timeout" });
    setupAutoUpdater(() => [], { daemonGate: gate, platform: "win32" });
    await invokeIpc("updater:install");
    expect(ctx.quitAndInstall).toHaveBeenCalledExactlyOnceWith(false, true);
  });

  it.each([false, true])("asks before interrupting busy tasks (confirmed=%s)", async (confirmed) => {
    const gate = makeGate();
    gate.prepare.mockResolvedValueOnce({ kind: "busy", activeTasks: 2 });
    gate.confirmInstallWhileBusy.mockResolvedValue(confirmed);
    setupAutoUpdater(() => [], { daemonGate: gate, platform: "win32" });
    await invokeIpc("updater:install");
    await vi.advanceTimersByTimeAsync(60_000);
    expect(gate.confirmInstallWhileBusy).toHaveBeenCalledWith(2);
    expect(gate.prepare).toHaveBeenCalledTimes(confirmed ? 2 : 1);
    expect(ctx.quitAndInstall).toHaveBeenCalledTimes(confirmed ? 1 : 0);
    if (confirmed) {
      expect(gate.prepare).toHaveBeenLastCalledWith({ interruptActiveTasks: true });
    } else {
      expect(gate.resumeAfterAbortedInstall).toHaveBeenCalledTimes(1);
    }
  });

  it("lets quit wait for a manual confirmation without opening another preparation", async () => {
    const gate = makeGate();
    gate.prepare.mockResolvedValueOnce({ kind: "busy", activeTasks: 1 });
    let confirm!: (choice: boolean) => void;
    gate.confirmInstallWhileBusy.mockImplementation(() => new Promise((resolve) => { confirm = resolve; }));
    const updater = setupAutoUpdater(() => [], { daemonGate: gate, platform: "win32" });
    emitUpdater("update-downloaded", { version: "0.7.1" });
    const manual = invokeIpc("updater:install");
    await vi.advanceTimersByTimeAsync(0);
    expect(emitApp("before-quit").preventDefault).toHaveBeenCalled();
    confirm(false);
    await manual;
    expect(gate.prepare).toHaveBeenCalledTimes(1);
    // The install was just declined, so the quit it unblocks must not run it.
    expect(updater.quitUpdate()).toBeUndefined();
    expect(ctx.appQuit).toHaveBeenCalledTimes(1);
    expect(ctx.quitAndInstall).not.toHaveBeenCalled();
  });

  it.each([false, true])("leaves stopping to the quit flow and installs only when told to (%s)", async (install) => {
    const gate = makeGate();
    const updater = setupAutoUpdater(() => [], { daemonGate: gate, platform: "win32" });
    expect(updater.quitUpdate()).toBeUndefined();
    emitUpdater("update-downloaded", { version: "0.7.1" });
    expect(updater.quitUpdate()).toBe("automatic");
    expect(emitApp("before-quit").preventDefault).not.toHaveBeenCalled();
    updater.quitAfterConfirmation(install);
    expect(gate.prepare).not.toHaveBeenCalled();
    expect(ctx.appQuit).toHaveBeenCalledTimes(1);
    // Never the hidden installer: it closes a reopened app without a word.
    expect(autoUpdater.autoInstallOnAppQuit).toBe(false);
    if (install) {
      expect(ctx.quitAndInstall).toHaveBeenCalledExactlyOnceWith(false);
      expect(autoUpdater.autoRunAppAfterInstall).toBe(false);
    } else {
      expect(ctx.quitAndInstall).not.toHaveBeenCalled();
    }
  });

  it.each([false, true])("recovers a failed install unless the app has reached will-quit (%s)", async (quitting) => {
    const gate = makeGate();
    setupAutoUpdater(() => [], { daemonGate: gate, platform: "win32" });
    await invokeIpc("updater:install");
    if (quitting) emitApp("will-quit");
    await vi.advanceTimersByTimeAsync(10_000);
    expect(gate.resumeAfterAbortedInstall).toHaveBeenCalledTimes(quitting ? 0 : 1);
    if (!quitting) {
      await invokeIpc("updater:install");
      expect(ctx.quitAndInstall).toHaveBeenCalledTimes(2);
    }
  });

  it("skips quit-time and manual installs during Windows OS session end", async () => {
    const gate = makeGate();
    const main = makeWindow();
    const updater = setupAutoUpdater(() => [main.win], { daemonGate: gate, platform: "win32" });
    emitUpdater("update-downloaded", { version: "0.7.1" });
    expect(updater.quitUpdate()).toBe("automatic");
    expect(updater.isSessionEnding()).toBe(false);

    main.emit("query-session-end");
    expect(updater.isSessionEnding()).toBe(true);
    expect(updater.quitUpdate()).toBeUndefined();

    updater.quitAfterConfirmation(true);
    expect(ctx.quitAndInstall).not.toHaveBeenCalled();
    expect(ctx.appQuit).toHaveBeenCalledTimes(1);

    await invokeIpc("updater:install");
    expect(gate.prepare).not.toHaveBeenCalled();
    expect(ctx.quitAndInstall).not.toHaveBeenCalled();
  });

  it("restores quit-time install if Windows shutdown is cancelled via WM_ENDSESSION(FALSE)", () => {
    const gate = makeGate();
    const main = makeWindow();
    const updater = setupAutoUpdater(() => [main.win], { daemonGate: gate, platform: "win32" });
    emitUpdater("update-downloaded", { version: "0.7.1" });

    main.emit("query-session-end");
    expect(updater.isSessionEnding()).toBe(true);
    expect(updater.quitUpdate()).toBeUndefined();

    main.sendWindowMessage(0x0016, Buffer.alloc(8));
    expect(updater.isSessionEnding()).toBe(false);
    expect(updater.quitUpdate()).toBe("automatic");

    updater.quitAfterConfirmation(true);
    expect(ctx.quitAndInstall).toHaveBeenCalledExactlyOnceWith(false);
  });

  it("aborts an in-flight install cleanly without spawning NSIS if Windows shutdown begins mid-preparation", async () => {
    const gate = makeGate();
    let resolvePrep!: (value: { kind: "ready" }) => void;
    gate.prepare.mockImplementation(() => new Promise((resolve) => { resolvePrep = resolve; }));
    const main = makeWindow();
    setupAutoUpdater(() => [main.win], { daemonGate: gate, platform: "win32" });
    emitUpdater("update-downloaded", { version: "0.7.1" });

    const manual = invokeIpc("updater:install");
    await vi.advanceTimersByTimeAsync(0);

    main.emit("query-session-end");
    main.emit("session-end");
    expect(emitApp("before-quit").preventDefault).not.toHaveBeenCalled();

    resolvePrep({ kind: "ready" });
    await manual;
    expect(ctx.quitAndInstall).not.toHaveBeenCalled();
    expect(gate.resumeAfterAbortedInstall).not.toHaveBeenCalled();
    expect(ctx.appQuit).toHaveBeenCalledTimes(1);
  });

  it("disables autoInstallOnAppQuit on Windows session end even without daemonGate and restores on cancel", () => {
    const main = makeWindow();
    setupAutoUpdater(() => [main.win], { platform: "win32" });
    expect(autoUpdater.autoInstallOnAppQuit).toBe(true);

    main.emit("query-session-end");
    expect(autoUpdater.autoInstallOnAppQuit).toBe(false);

    // Cancelled shutdown restores autoInstallOnAppQuit when no daemonGate owns it.
    main.sendWindowMessage(0x0016, Buffer.alloc(8));
    expect(autoUpdater.autoInstallOnAppQuit).toBe(true);

    // Confirmed session-end keeps it disabled permanently.
    main.emit("session-end");
    expect(autoUpdater.autoInstallOnAppQuit).toBe(false);
    main.sendWindowMessage(0x0016, Buffer.alloc(8));
    expect(autoUpdater.autoInstallOnAppQuit).toBe(false);
  });
});

describe("createElectronBusyInstallPrompt", () => {
  it.each([0, 1, 2])("offers only immediate installation or cancellation (response=%s)", async (response) => {
    const showMessageBox = vi.fn(async () => ({ response }));
    await expect(createElectronBusyInstallPrompt(showMessageBox)(2)).resolves.toBe(response === 0);
    expect(showMessageBox).toHaveBeenCalledWith(expect.objectContaining({
      buttons: ["Install now", "Cancel"],
      defaultId: 1,
      cancelId: 1,
      message: "2 runs are active on this device.",
    }));
  });

  it("localizes the busy-install dialog for non-English OS locales", async () => {
    const showMessageBox = vi.fn(async () => ({ response: 1 }));
    await expect(
      createElectronBusyInstallPrompt(showMessageBox, () => "zh-CN")(2),
    ).resolves.toBe(false);
    expect(showMessageBox).toHaveBeenCalledWith(expect.objectContaining({
      title: "安装更新",
      buttons: ["立即安装", "取消"],
      message: "此设备上有 2 次运行尚未结束。",
    }));
  });
});

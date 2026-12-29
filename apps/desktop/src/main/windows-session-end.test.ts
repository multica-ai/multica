// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { BrowserWindow } from "electron";

type Handler = (...args: unknown[]) => void;

const ctx = vi.hoisted(() => ({
  appHandlers: new Map<string, Handler[]>(),
  allWindows: [] as BrowserWindow[],
}));

vi.mock("electron", () => ({
  app: {
    on: vi.fn((event: string, handler: Handler) => {
      const list = ctx.appHandlers.get(event) ?? [];
      list.push(handler);
      ctx.appHandlers.set(event, list);
    }),
  },
  BrowserWindow: {
    getAllWindows: vi.fn(() => ctx.allWindows),
  },
}));

import { createWindowsSessionEndMonitor, WM_ENDSESSION } from "./windows-session-end";

function makeMockWindow(options?: { destroyed?: boolean; preHooked?: boolean }) {
  const listeners = new Map<string, Handler[]>();
  const hooks = new Map<number, Array<(wParam: Buffer, lParam: Buffer) => void>>();
  if (options?.preHooked) {
    hooks.set(WM_ENDSESSION, []);
  }
  const win = {
    isDestroyed: () => Boolean(options?.destroyed),
    on: vi.fn((event: string, handler: Handler) => {
      const list = listeners.get(event) ?? [];
      list.push(handler);
      listeners.set(event, list);
    }),
    isWindowMessageHooked: vi.fn((msg: number) => hooks.has(msg)),
    hookWindowMessage: vi.fn((msg: number, cb: (wParam: Buffer, lParam: Buffer) => void) => {
      const list = hooks.get(msg) ?? [];
      list.push(cb);
      hooks.set(msg, list);
    }),
  } as unknown as BrowserWindow;

  return {
    win,
    emit: (event: string) => {
      for (const handler of listeners.get(event) ?? []) {
        handler({ preventDefault: vi.fn() });
      }
    },
    sendWmEndSession: (ending: boolean, bytes = 8) => {
      const wParam = Buffer.alloc(bytes);
      if (ending) wParam[0] = 1;
      const lParam = Buffer.alloc(bytes);
      for (const cb of hooks.get(WM_ENDSESSION) ?? []) {
        cb(wParam, lParam);
      }
    },
  };
}

function emitBrowserWindowCreated(win: BrowserWindow) {
  for (const handler of ctx.appHandlers.get("browser-window-created") ?? []) {
    handler({}, win);
  }
}

describe("createWindowsSessionEndMonitor", () => {
  beforeEach(() => {
    ctx.appHandlers.clear();
    ctx.allWindows = [];
  });

  it("is a no-op on non-Windows platforms", () => {
    const mock = makeMockWindow();
    ctx.allWindows = [mock.win];
    const onStateChange = vi.fn();

    const monitor = createWindowsSessionEndMonitor({
      platform: "darwin",
      onStateChange,
    });

    expect(monitor.isEnding()).toBe(false);
    expect(ctx.appHandlers.get("browser-window-created")).toBeUndefined();
    expect(mock.win.on).not.toHaveBeenCalled();
    expect(onStateChange).not.toHaveBeenCalled();
  });

  it("marks session ending on query-session-end and resets on cancelled WM_ENDSESSION (wParam=FALSE)", () => {
    const mock = makeMockWindow();
    ctx.allWindows = [mock.win];
    const onStateChange = vi.fn();

    const monitor = createWindowsSessionEndMonitor({
      platform: "win32",
      onStateChange,
    });

    expect(monitor.isEnding()).toBe(false);

    mock.emit("query-session-end");
    expect(monitor.isEnding()).toBe(true);
    expect(onStateChange).toHaveBeenLastCalledWith(true);

    // Another app blocked shutdown and the user clicked Cancel.
    mock.sendWmEndSession(false);
    expect(monitor.isEnding()).toBe(false);
    expect(onStateChange).toHaveBeenLastCalledWith(false);
    expect(onStateChange).toHaveBeenCalledTimes(2);
  });

  it("keeps session ending irrevocable once session-end or WM_ENDSESSION(TRUE) fires", () => {
    const mock = makeMockWindow();
    const onStateChange = vi.fn();

    const monitor = createWindowsSessionEndMonitor({
      platform: "win32",
      getWindows: () => [mock.win],
      onStateChange,
    });

    mock.emit("query-session-end");
    mock.emit("session-end");
    expect(monitor.isEnding()).toBe(true);

    // A later FALSE notification must not revert an already-confirmed session end.
    mock.sendWmEndSession(false);
    expect(monitor.isEnding()).toBe(true);
    expect(onStateChange).toHaveBeenCalledTimes(1);
  });

  it("recognizes both 32-bit and 64-bit WM_ENDSESSION wParam TRUE buffers", () => {
    for (const bytes of [4, 8]) {
      const mock = makeMockWindow();
      const monitor = createWindowsSessionEndMonitor({
        platform: "win32",
        getWindows: () => [mock.win],
      });

      mock.sendWmEndSession(true, bytes);
      expect(monitor.isEnding()).toBe(true);
      mock.sendWmEndSession(false, bytes);
      expect(monitor.isEnding()).toBe(true);
    }
  });

  it("attaches windows created after initialization and deduplicates repeated attaches", () => {
    const monitor = createWindowsSessionEndMonitor({ platform: "win32" });
    const created = makeMockWindow();

    emitBrowserWindowCreated(created.win);
    monitor.attachWindow(created.win);

    expect(created.win.on).toHaveBeenCalledTimes(2);
    expect(created.win.hookWindowMessage).toHaveBeenCalledTimes(1);

    created.emit("query-session-end");
    expect(monitor.isEnding()).toBe(true);
  });

  it("skips destroyed windows and already-hooked WM_ENDSESSION handlers", () => {
    const destroyed = makeMockWindow({ destroyed: true });
    const preHooked = makeMockWindow({ preHooked: true });

    const monitor = createWindowsSessionEndMonitor({
      platform: "win32",
      getWindows: () => [destroyed.win, preHooked.win],
    });

    expect(destroyed.win.on).not.toHaveBeenCalled();
    expect(preHooked.win.on).toHaveBeenCalledTimes(2);
    expect(preHooked.win.hookWindowMessage).not.toHaveBeenCalled();

    preHooked.emit("session-end");
    expect(monitor.isEnding()).toBe(true);
  });
});

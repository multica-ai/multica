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
      ctx.appHandlers.set(event, [...(ctx.appHandlers.get(event) ?? []), handler]);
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
  if (options?.preHooked) hooks.set(WM_ENDSESSION, []);
  const win = {
    isDestroyed: () => Boolean(options?.destroyed),
    on: vi.fn((event: string, handler: Handler) => {
      listeners.set(event, [...(listeners.get(event) ?? []), handler]);
    }),
    isWindowMessageHooked: vi.fn((msg: number) => hooks.has(msg)),
    hookWindowMessage: vi.fn((msg: number, cb: (wParam: Buffer, lParam: Buffer) => void) => {
      hooks.set(msg, [...(hooks.get(msg) ?? []), cb]);
    }),
  } as unknown as BrowserWindow;

  return {
    win,
    emit: (event: string) => {
      for (const handler of listeners.get(event) ?? []) handler({ preventDefault: vi.fn() });
    },
    sendWmEndSession: (ending: boolean, bytes = 8) => {
      const wParam = Buffer.alloc(bytes);
      if (ending) wParam[0] = 1;
      for (const cb of hooks.get(WM_ENDSESSION) ?? []) cb(wParam, Buffer.alloc(bytes));
    },
  };
}

describe("createWindowsSessionEndMonitor", () => {
  beforeEach(() => {
    ctx.appHandlers.clear();
    ctx.allWindows = [];
  });

  it("is a no-op on non-Windows platforms", () => {
    const mock = makeMockWindow();
    ctx.allWindows = [mock.win];

    const isEnding = createWindowsSessionEndMonitor({ platform: "darwin" });

    expect(isEnding()).toBe(false);
    expect(ctx.appHandlers.get("browser-window-created")).toBeUndefined();
    expect(mock.win.on).not.toHaveBeenCalled();
  });

  it("marks session ending on query-session-end and resets on cancelled WM_ENDSESSION(FALSE)", () => {
    const mock = makeMockWindow();
    ctx.allWindows = [mock.win];

    const isEnding = createWindowsSessionEndMonitor({ platform: "win32" });
    expect(isEnding()).toBe(false);

    mock.emit("query-session-end");
    expect(isEnding()).toBe(true);

    // Another app blocked shutdown and the user clicked Cancel.
    mock.sendWmEndSession(false);
    expect(isEnding()).toBe(false);
  });

  it("keeps session ending irrevocable once session-end or WM_ENDSESSION(TRUE) fires", () => {
    for (const trigger of ["session-end", "wm-4", "wm-8"] as const) {
      const mock = makeMockWindow();
      const isEnding = createWindowsSessionEndMonitor({
        platform: "win32",
        getWindows: () => [mock.win],
      });

      if (trigger === "session-end") mock.emit("session-end");
      else mock.sendWmEndSession(true, trigger === "wm-4" ? 4 : 8);
      expect(isEnding()).toBe(true);

      // A later FALSE notification must not revert an already-confirmed session end.
      mock.sendWmEndSession(false);
      expect(isEnding()).toBe(true);
    }
  });

  it("attaches windows created after initialization and skips destroyed or pre-hooked windows", () => {
    const destroyed = makeMockWindow({ destroyed: true });
    const preHooked = makeMockWindow({ preHooked: true });
    const isEnding = createWindowsSessionEndMonitor({
      platform: "win32",
      getWindows: () => [destroyed.win, preHooked.win],
    });

    expect(destroyed.win.on).not.toHaveBeenCalled();
    expect(preHooked.win.hookWindowMessage).not.toHaveBeenCalled();

    const created = makeMockWindow();
    for (const h of ctx.appHandlers.get("browser-window-created") ?? []) h({}, created.win);
    for (const h of ctx.appHandlers.get("browser-window-created") ?? []) h({}, created.win);
    expect(created.win.on).toHaveBeenCalledTimes(2);
    expect(created.win.hookWindowMessage).toHaveBeenCalledTimes(1);

    created.emit("query-session-end");
    expect(isEnding()).toBe(true);
  });
});

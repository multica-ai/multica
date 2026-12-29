import { app, BrowserWindow } from "electron";

// Win32 WM_ENDSESSION: wParam is TRUE (non-zero) when the session is ending,
// or FALSE (0) when another application cancelled shutdown after WM_QUERYENDSESSION.
export const WM_ENDSESSION = 0x0016;

export interface WindowsSessionEndMonitor {
  isEnding: () => boolean;
  attachWindow: (win: BrowserWindow) => void;
}

export interface CreateWindowsSessionEndMonitorOptions {
  platform?: NodeJS.Platform;
  getWindows?: () => readonly BrowserWindow[];
  onStateChange?: (ending: boolean) => void;
}

function isWin32BooleanTrue(buf: unknown): boolean {
  if (!Buffer.isBuffer(buf) || buf.length === 0) return false;
  for (let i = 0; i < buf.length; i += 1) {
    if (buf[i] !== 0) return true;
  }
  return false;
}

/**
 * Tracks Windows OS shutdown, restart, and user log-off signals across all
 * BrowserWindows so quit-time update installers are never launched while
 * Windows is terminating user processes.
 */
export function createWindowsSessionEndMonitor(
  options: CreateWindowsSessionEndMonitorOptions = {},
): WindowsSessionEndMonitor {
  const platform = options.platform ?? process.platform;
  if (platform !== "win32") {
    return {
      isEnding: () => false,
      attachWindow: () => {},
    };
  }

  let ending = false;
  let confirmed = false;
  const attached = new WeakSet<BrowserWindow>();

  const setEnding = (next: boolean): void => {
    if (ending === next) return;
    ending = next;
    options.onStateChange?.(next);
  };

  const attachWindow = (win: BrowserWindow): void => {
    if (!win || attached.has(win)) return;
    if (typeof win.isDestroyed === "function" && win.isDestroyed()) return;
    attached.add(win);

    if (typeof win.on === "function") {
      // Fired on WM_QUERYENDSESSION before shutdown proceeds. We observe only
      // and never preventDefault(), so OS shutdown is not delayed or blocked.
      win.on("query-session-end", () => {
        setEnding(true);
      });
      // Fired on WM_ENDSESSION when wParam is TRUE (irrevocable session end).
      win.on("session-end", () => {
        confirmed = true;
        setEnding(true);
      });
    }

    // Electron does not emit `session-end` when Windows sends WM_ENDSESSION
    // with wParam=FALSE (user cancelled shutdown in another app). Hook the
    // message directly so cancelled shutdowns cleanly restore quit updates.
    if (typeof win.hookWindowMessage === "function") {
      try {
        const alreadyHooked =
          typeof win.isWindowMessageHooked === "function" &&
          win.isWindowMessageHooked(WM_ENDSESSION);
        if (!alreadyHooked) {
          win.hookWindowMessage(WM_ENDSESSION, (wParam) => {
            if (isWin32BooleanTrue(wParam)) {
              confirmed = true;
              setEnding(true);
            } else if (!confirmed) {
              setEnding(false);
            }
          });
        }
      } catch (err) {
        console.warn("[updater] failed to hook WM_ENDSESSION:", err);
      }
    }
  };

  if (typeof BrowserWindow.getAllWindows === "function") {
    for (const win of BrowserWindow.getAllWindows()) {
      attachWindow(win);
    }
  }
  if (options.getWindows) {
    for (const win of options.getWindows()) {
      attachWindow(win);
    }
  }
  if (typeof app.on === "function") {
    app.on("browser-window-created", (_event, win) => {
      attachWindow(win);
    });
  }

  return {
    isEnding: () => ending,
    attachWindow,
  };
}

import { app, BrowserWindow } from "electron";

// Win32 WM_ENDSESSION: wParam is TRUE (non-zero) when the session is ending,
// or FALSE (0) when another application cancelled shutdown after WM_QUERYENDSESSION.
export const WM_ENDSESSION = 0x0016;

export interface CreateWindowsSessionEndMonitorOptions {
  platform?: NodeJS.Platform;
  getWindows?: () => readonly BrowserWindow[];
}

/**
 * Tracks Windows OS shutdown, restart, and user log-off signals across all
 * BrowserWindows so quit-time update installers are never launched while
 * Windows is terminating user processes.
 */
export function createWindowsSessionEndMonitor(
  options: CreateWindowsSessionEndMonitorOptions = {},
): () => boolean {
  if ((options.platform ?? process.platform) !== "win32") return () => false;

  let ending = false;
  let confirmed = false;
  const attached = new WeakSet<BrowserWindow>();

  const attachWindow = (win: BrowserWindow): void => {
    if (!win || attached.has(win) || win.isDestroyed?.()) return;
    attached.add(win);

    // Observe only — never preventDefault() so OS shutdown is not delayed.
    win.on?.("query-session-end", () => { ending = true; });
    win.on?.("session-end", () => {
      confirmed = true;
      ending = true;
    });

    // Electron does not emit `session-end` when Windows sends WM_ENDSESSION
    // with wParam=FALSE (user cancelled shutdown in another app). Hook it
    // directly so cancelled shutdowns cleanly restore quit-time updates.
    if (typeof win.hookWindowMessage === "function") {
      try {
        if (!win.isWindowMessageHooked?.(WM_ENDSESSION)) {
          win.hookWindowMessage(WM_ENDSESSION, (wParam) => {
            if (Buffer.isBuffer(wParam) && wParam.some((b) => b !== 0)) {
              confirmed = true;
              ending = true;
            } else if (!confirmed) {
              ending = false;
            }
          });
        }
      } catch (err) {
        console.warn("[updater] failed to hook WM_ENDSESSION:", err);
      }
    }
  };

  for (const win of BrowserWindow.getAllWindows?.() ?? []) attachWindow(win);
  for (const win of options.getWindows?.() ?? []) attachWindow(win);
  app.on?.("browser-window-created", (_event, win) => attachWindow(win));

  return () => ending;
}

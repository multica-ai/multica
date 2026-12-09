import { BrowserWindow, screen, type Rectangle } from "electron";
import {
  calculateTrayPopoverBounds,
  TRAY_POPOVER_MAX_HEIGHT,
  TRAY_POPOVER_MIN_HEIGHT,
  TRAY_POPOVER_STATE_CHANNEL,
  TRAY_POPOVER_WIDTH,
  TRAY_POPOVER_WINDOW_ARG,
  type TrayPopoverState,
} from "../shared/daemon-tray";
import { createRendererWebPreferences } from "./renderer-web-preferences";

const BLUR_TOGGLE_DEBOUNCE_MS = 200;
const POPOVER_BG_LIGHT = "#ffffff";
const POPOVER_BG_DARK = "#222226";

export interface TrayPopoverWindowController {
  toggle: (trayBounds: Rectangle) => void;
  hide: () => void;
  resize: (height: number) => void;
  pushState: (state: TrayPopoverState) => void;
  isVisible: () => boolean;
  destroy: () => void;
}

export function createTrayPopoverWindowController(options: {
  platform?: NodeJS.Platform;
  preloadPath: string;
  getSystemLocale: () => string;
  getState: () => TrayPopoverState;
  loadContent: (window: BrowserWindow) => void;
  onVisibilityChange?: (visible: boolean) => void;
}): TrayPopoverWindowController {
  const platform = options.platform ?? process.platform;
  let win: BrowserWindow | null = null;
  let readyToShow = false;
  let pendingShow = false;
  let currentHeight = 320;
  let lastTrayBounds: Rectangle = { x: 0, y: 0, width: 0, height: 0 };
  let lastBlurHiddenAt = 0;
  let destroyed = false;

  const positionWindow = (target: BrowserWindow, trayBounds: Rectangle, height: number) => {
    const display =
      trayBounds.width > 0 || trayBounds.height > 0
        ? screen.getDisplayMatching(trayBounds)
        : screen.getPrimaryDisplay();
    const { x, y } = calculateTrayPopoverBounds({
      trayBounds,
      workArea: display.workArea,
      width: TRAY_POPOVER_WIDTH,
      height,
      platform,
    });
    target.setBounds(
      { x, y, width: TRAY_POPOVER_WIDTH, height },
      false,
    );
  };

  const ensureWindow = (): BrowserWindow => {
    if (win && !win.isDestroyed()) return win;
    const initialState = options.getState();
    readyToShow = false;
    win = new BrowserWindow({
      width: TRAY_POPOVER_WIDTH,
      height: currentHeight,
      show: false,
      frame: false,
      resizable: false,
      movable: false,
      minimizable: false,
      maximizable: false,
      fullscreenable: false,
      skipTaskbar: true,
      alwaysOnTop: true,
      hasShadow: true,
      roundedCorners: true,
      backgroundColor: initialState.isDark ? POPOVER_BG_DARK : POPOVER_BG_LIGHT,
      webPreferences: createRendererWebPreferences(
        options.preloadPath,
        options.getSystemLocale(),
        [TRAY_POPOVER_WINDOW_ARG],
      ),
    });

    if (platform === "darwin") {
      win.setVisibleOnAllWorkspaces(true, { visibleOnFullScreen: true });
    }

    win.on("blur", () => {
      if (!win || win.isDestroyed() || !win.isVisible()) return;
      lastBlurHiddenAt = Date.now();
      win.hide();
      options.onVisibilityChange?.(false);
    });

    win.on("closed", () => {
      win = null;
      readyToShow = false;
      pendingShow = false;
      options.onVisibilityChange?.(false);
    });

    win.webContents.on("did-finish-load", () => {
      if (!win || win.isDestroyed()) return;
      readyToShow = true;
      win.webContents.send(TRAY_POPOVER_STATE_CHANNEL, options.getState());
      if (pendingShow) {
        pendingShow = false;
        positionWindow(win, lastTrayBounds, currentHeight);
        win.show();
        win.focus();
        options.onVisibilityChange?.(true);
      }
    });

    options.loadContent(win);
    return win;
  };

  const hide = () => {
    pendingShow = false;
    if (!win || win.isDestroyed() || !win.isVisible()) return;
    win.hide();
    options.onVisibilityChange?.(false);
  };

  return {
    toggle(trayBounds: Rectangle) {
      if (destroyed) return;
      lastTrayBounds = trayBounds;
      if (win && !win.isDestroyed() && win.isVisible()) {
        hide();
        return;
      }
      // On macOS, clicking the tray icon while the popover is open triggers
      // `blur` (hiding the popover) moments before `tray.on("click")`.
      if (Date.now() - lastBlurHiddenAt < BLUR_TOGGLE_DEBOUNCE_MS) {
        return;
      }
      const target = ensureWindow();
      if (!readyToShow) {
        pendingShow = true;
        return;
      }
      target.webContents.send(TRAY_POPOVER_STATE_CHANNEL, options.getState());
      positionWindow(target, lastTrayBounds, currentHeight);
      target.show();
      target.focus();
      options.onVisibilityChange?.(true);
    },
    hide,
    resize(rawHeight: number) {
      if (destroyed || !Number.isFinite(rawHeight)) return;
      const clamped = Math.min(
        TRAY_POPOVER_MAX_HEIGHT,
        Math.max(TRAY_POPOVER_MIN_HEIGHT, Math.ceil(rawHeight)),
      );
      if (clamped === currentHeight) return;
      currentHeight = clamped;
      if (win && !win.isDestroyed()) {
        positionWindow(win, lastTrayBounds, currentHeight);
      }
    },
    pushState(state: TrayPopoverState) {
      if (destroyed || !win || win.isDestroyed()) return;
      win.setBackgroundColor(state.isDark ? POPOVER_BG_DARK : POPOVER_BG_LIGHT);
      if (readyToShow) {
        win.webContents.send(TRAY_POPOVER_STATE_CHANNEL, state);
      }
    },
    isVisible() {
      return Boolean(win && !win.isDestroyed() && win.isVisible());
    },
    destroy() {
      if (destroyed) return;
      destroyed = true;
      pendingShow = false;
      if (win && !win.isDestroyed()) {
        win.destroy();
      }
      win = null;
    },
  };
}

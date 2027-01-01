import type { WebContents } from "electron";
import type { TabSelectionShortcutKey } from "../shared/main-renderer-messages";

// Shape of the Electron `before-input-event` fields relevant to shortcut
// policy. Modeled as a structural type so the handler is unit-testable
// without a real Electron Input instance.
export type ShortcutInput = {
  type: string;
  key: string;
  code: string;
  control: boolean;
  meta: boolean;
  alt: boolean;
  shift: boolean;
  isAutoRepeat?: boolean;
};

// Subset of WebContents the zoom handler needs. Keeps the test mock tiny.
export type ZoomTarget = Pick<WebContents, "getZoomLevel" | "setZoomLevel">;

// Match Electron's built-in zoomIn/zoomOut roles (Chromium default of 0.5
// per step). Clamp to a range that keeps the UI legible — values outside
// this band turn the workspace into either confetti or a microfiche.
const ZOOM_STEP = 0.5;
const ZOOM_MIN = -3;
const ZOOM_MAX = 4.5;

/**
 * Window shortcut outcomes tell the caller whether to continue, preventDefault,
 * or dispatch a renderer action. Prevent handled input from also firing the menu
 * accelerator. Handle zoom here for consistent keyboard-layout behavior.
 * open-settings, select-tab, and new-window actions route to a main window.
 */
export type ShortcutResult =
  | boolean
  | "new-tab"
  | "reopen-closed-tab"
  | "close-tab"
  | "open-settings"
  | "new-window"
  | { action: "select-tab"; key: TabSelectionShortcutKey };

export function handleAppShortcut(
  input: ShortcutInput,
  webContents: ZoomTarget,
  platform: NodeJS.Platform = process.platform,
): ShortcutResult {
  if (input.type !== "keyDown") return false;
  const primary = platform === "darwin" ? input.meta : input.control;
  const secondary = platform === "darwin" ? input.control : input.meta;
  const noSecondaryModifiers = !secondary && !input.alt;

  // Block reload — accidental Cmd+R / Ctrl+R / F5 destroys in-memory state
  // (tabs, drafts, WS connections) with no URL bar to recover from.
  if ((primary && input.key.toLowerCase() === "r") || input.key === "F5") {
    return true;
  }

  if (!primary || !noSecondaryModifiers) return false;

  // Browser-style direct tab selection. 1..8 address that exact position;
  // 9 is interpreted by the renderer as "last tab" regardless of count.
  // Main owns the chord so it works while focus is inside any editor/control
  // and can prevent both renderer handlers and native accelerators from also
  // acting. Match the logical key, as Settings records and persists shortcuts
  // using KeyboardEvent.key. This keeps an AZERTY Ctrl+& override reachable;
  // pressing Shift on that layout produces the logical key "1" and selects
  // tab 1. On QWERTY, Shift+Digit1 produces "!", so that chord stays distinct.
  // Holding the chord is swallowed without repeatedly changing MRU.
  if (/^[1-9]$/.test(input.key)) {
    if (input.isAutoRepeat) return true;
    return {
      action: "select-tab",
      key: Number(input.key) as TabSelectionShortcutKey,
    };
  }

  // Cmd/Ctrl + "=" (unshifted) or "+" → zoom in. "+" is Shift+= on US/UK
  // but its own unshifted key on DE/ES/PT layouts and the numpad, so accept
  // it with or without Shift.
  if ((input.key === "=" && !input.shift) || input.key === "+") {
    const next = Math.min(webContents.getZoomLevel() + ZOOM_STEP, ZOOM_MAX);
    webContents.setZoomLevel(next);
    return true;
  }

  // Cmd/Ctrl + "-" (unshifted) or "_" (Shift+-) → zoom out.
  if (
    (input.key === "-" && !input.shift) ||
    (input.key === "_" && input.shift)
  ) {
    const next = Math.max(webContents.getZoomLevel() - ZOOM_STEP, ZOOM_MIN);
    webContents.setZoomLevel(next);
    return true;
  }

  // Cmd/Ctrl + 0 → reset zoom to 100%.
  if (input.key === "0" && !input.shift) {
    webContents.setZoomLevel(0);
    return true;
  }

  // Cmd/Ctrl + "," → open Settings, the macOS Preferences convention (and
  // what editors bind on every platform). Handled here rather than in the
  // renderer so the chord fires from any window and any focus context —
  // including while the caret sits in a text field, where a document-level
  // listener would have to make an exception for itself.
  if (input.key === "," && !input.shift) {
    // Holding the chord must not queue one request per repeat.
    if (input.isAutoRepeat) return true;
    return "open-settings";
  }

  // Cmd/Ctrl + Shift + N → open another workspace in a new window. The
  // renderer owns the workspace list, so main only forwards the request.
  if (input.key.toLowerCase() === "n" && input.shift) {
    if (input.isAutoRepeat) return true;
    return "new-window";
  }

  // Cmd/Ctrl + T → open a new tab in the active workspace.
  // Cmd/Ctrl + Shift + T → reopen the most recently closed tab.
  if (input.key.toLowerCase() === "t") {
    if (input.isAutoRepeat) return true;
    return input.shift ? "reopen-closed-tab" : "new-tab";
  }

  // Cmd/Ctrl + W → close active tab (or window if last tab).
  // Cmd/Ctrl + Shift + W is reserved for "close window" — do not intercept.
  // Return a signal so the caller can send IPC to the renderer.
  if (input.key.toLowerCase() === "w" && !input.shift) {
    // Holding Cmd/Ctrl+W must not race through several product tabs. Swallow
    // Electron's repeated keydown without issuing another close request.
    if (input.isAutoRepeat) return true;
    return "close-tab";
  }

  return false;
}

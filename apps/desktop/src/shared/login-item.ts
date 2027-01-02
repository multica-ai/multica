export const LOGIN_ITEM_GET_CHANNEL = "login-item:get";
export const LOGIN_ITEM_SET_CHANNEL = "login-item:set";
export const LOGIN_ITEM_HIDDEN_ARG = "--hidden";

export type LoginItemStatus =
  | "enabled"
  | "disabled"
  | "requires-approval"
  | "disabled-by-system"
  | "unmanaged-conflict"
  | "unavailable";

export type SilentLaunchSupport = "tray" | "minimize" | "unsupported";

export type StartupWindowBehavior = "normal" | "hidden-to-tray" | "minimized";

export interface LoginItemState {
  openAtLogin: boolean;
  openAsHidden: boolean;
  status: LoginItemStatus;
  supported: boolean;
  silentLaunchSupport: SilentLaunchSupport;
}

export interface LoginItemUpdate {
  openAtLogin?: boolean;
  openAsHidden?: boolean;
}

export function parseLoginItemUpdate(raw: unknown): LoginItemUpdate | null {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    return null;
  }
  const obj = raw as Record<string, unknown>;
  const update: LoginItemUpdate = {};

  if ("openAtLogin" in obj && obj.openAtLogin !== undefined) {
    if (typeof obj.openAtLogin !== "boolean") return null;
    update.openAtLogin = obj.openAtLogin;
  }

  if ("openAsHidden" in obj && obj.openAsHidden !== undefined) {
    if (typeof obj.openAsHidden !== "boolean") return null;
    update.openAsHidden = obj.openAsHidden;
  }

  if (update.openAtLogin === undefined && update.openAsHidden === undefined) {
    return null;
  }

  return update;
}

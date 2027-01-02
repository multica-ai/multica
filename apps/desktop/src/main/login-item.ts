import {
  existsSync,
  mkdirSync,
  readFileSync,
  renameSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { homedir } from "node:os";
import { dirname, join } from "node:path";
import {
  LOGIN_ITEM_HIDDEN_ARG,
  type LoginItemState,
  type LoginItemUpdate,
  type SilentLaunchSupport,
  type StartupWindowBehavior,
} from "../shared/login-item";

const LOGIN_ITEM_PREFS_FILENAME = "login-item-preferences.json";
export const LINUX_AUTOSTART_MARKER =
  "# Managed by Multica Desktop (login-item)";

const GNOME_APPINDICATOR_PATHS = (home: string): string[] => [
  join(
    home,
    ".local",
    "share",
    "gnome-shell",
    "extensions",
    "appindicatorsupport@rgcjonas.gmail.com",
  ),
  "/usr/share/gnome-shell/extensions/ubuntu-appindicators@ubuntu.com",
  "/usr/share/gnome-shell/extensions/appindicatorsupport@rgcjonas.gmail.com",
];

const NON_PLAIN_GNOME_TOKENS = [
  "ubuntu",
  "pop",
  "zorin",
  "kde",
  "plasma",
  "xfce",
  "cinnamon",
  "mate",
  "budgie",
  "lxqt",
  "deepin",
  "ukui",
  "dde",
];

export interface LoginItemAppIdentity {
  appId: string;
  productName: string;
  executableName: string;
}

export const DEFAULT_LOGIN_ITEM_IDENTITY: LoginItemAppIdentity = {
  appId: "ai.multica.desktop",
  productName: "Multica",
  executableName: "multica-desktop",
};

export type LoginItemErrorCode =
  | "unsupported"
  | "conflict"
  | "forbidden"
  | "not_found"
  | "internal";

export type LoginItemOperation =
  | "toggle_autostart"
  | "toggle_silent_launch"
  | "update"
  | "reconcile_startup";

interface LoginItemPreferences {
  openAsHidden: boolean;
}

const DEFAULT_PREFS: LoginItemPreferences = {
  openAsHidden: false,
};

export interface LoginItemAppAdapter {
  isPackaged: boolean;
  getLoginItemSettings: (
    options?: Electron.LoginItemSettingsOptions,
  ) => Partial<Electron.LoginItemSettings>;
  setLoginItemSettings: (settings: Electron.Settings) => void;
}

export interface LoginItemControllerOptions {
  app: LoginItemAppAdapter;
  identity?: LoginItemAppIdentity;
  userDataPath: string;
  platform?: NodeJS.Platform;
  env?: NodeJS.ProcessEnv;
  execPath?: string;
  homeDir?: string;
  fileExists?: (path: string) => boolean;
  trayAvailable?: boolean;
  reportError?: (
    error: unknown,
    context: {
      component: string;
      operation: LoginItemOperation;
      platform: NodeJS.Platform;
      errorCode: LoginItemErrorCode;
    },
  ) => void;
}

export interface LoginItemController {
  getState: () => LoginItemState;
  setSettings: (update: LoginItemUpdate) => LoginItemState;
  resolveStartupWindowBehavior: (argv: readonly string[]) => StartupWindowBehavior;
  reconcileOnStartup: () => boolean;
  setTrayAvailable: (available: boolean) => void;
}

export class LoginItemError extends Error {
  readonly code: LoginItemErrorCode;

  constructor(code: LoginItemErrorCode, message: string) {
    super(message);
    this.name = "LoginItemError";
    this.code = code;
  }
}

function loginItemPreferencesPath(userDataPath: string): string {
  return join(userDataPath, LOGIN_ITEM_PREFS_FILENAME);
}

function loadLoginItemPreferences(filePath: string): LoginItemPreferences {
  try {
    const parsed = JSON.parse(readFileSync(filePath, "utf8")) as unknown;
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      return { ...DEFAULT_PREFS };
    }
    const candidate = parsed as { openAsHidden?: unknown };
    return {
      openAsHidden: candidate.openAsHidden === true,
    };
  } catch {
    return { ...DEFAULT_PREFS };
  }
}

function saveLoginItemPreferences(
  filePath: string,
  prefs: LoginItemPreferences,
): void {
  mkdirSync(dirname(filePath), { recursive: true });
  const tempPath = `${filePath}.tmp`;
  writeFileSync(tempPath, JSON.stringify(prefs, null, 2), "utf8");
  renameSync(tempPath, filePath);
}

export function resolveLinuxAutostartPath(
  executableName: string,
  env: NodeJS.ProcessEnv = process.env,
  homeDir: string = homedir(),
): string {
  const xdgConfigHome = env.XDG_CONFIG_HOME?.trim();
  const baseDir = xdgConfigHome || join(homeDir, ".config");
  return join(baseDir, "autostart", `${executableName}.desktop`);
}

function resolveLinuxExecutablePath(
  env: NodeJS.ProcessEnv = process.env,
  execPath: string = process.execPath,
): string {
  const appImage = env.APPIMAGE?.trim();
  return appImage || execPath;
}

/**
 * Quote and escape an executable path per the freedesktop Desktop Entry Exec
 * specification (inside double quotes, escape `\`, `"`, `` ` ``, `$`, and
 * double `%` field-code markers).
 */
export function escapeDesktopEntryExecArg(value: string): string {
  const escaped = value
    .replaceAll("\\", "\\\\")
    .replaceAll('"', '\\"')
    .replaceAll("`", "\\`")
    .replaceAll("$", "\\$")
    .replaceAll("%", "%%");
  return `"${escaped}"`;
}

export function formatLinuxAutostartDesktopEntry(options: {
  productName: string;
  executablePath: string;
  openAsHidden: boolean;
}): string {
  const execParts = [escapeDesktopEntryExecArg(options.executablePath)];
  if (options.openAsHidden) {
    execParts.push(LOGIN_ITEM_HIDDEN_ARG);
  }
  const safeName = options.productName.replace(/[\r\n]+/g, " ").trim();
  return [
    LINUX_AUTOSTART_MARKER,
    "[Desktop Entry]",
    "Type=Application",
    "Version=1.0",
    `Name=${safeName}`,
    `Exec=${execParts.join(" ")}`,
    "Terminal=false",
    "StartupNotify=false",
    "X-GNOME-Autostart-enabled=true",
    "",
  ].join("\n");
}

function isManagedLinuxAutostartEntry(content: string): boolean {
  const normalized = content.replace(/^\uFEFF/, "");
  const firstLine = normalized.split(/\r?\n/, 1)[0]?.trim() ?? "";
  return firstLine === LINUX_AUTOSTART_MARKER;
}

function unescapeDesktopEntryQuotedValue(raw: string): string {
  let out = "";
  for (let i = 0; i < raw.length; i += 1) {
    const ch = raw[i]!;
    if (ch === "\\" && i + 1 < raw.length) {
      i += 1;
      out += raw[i]!;
    } else if (ch === "%" && raw[i + 1] === "%") {
      i += 1;
      out += "%";
    } else {
      out += ch;
    }
  }
  return out;
}

export function parseLinuxAutostartEntry(content: string): {
  managed: boolean;
  disabledBySystem: boolean;
  openAsHidden: boolean;
  executablePath: string | null;
} {
  const managed = isManagedLinuxAutostartEntry(content);
  const lines = content.replace(/^\uFEFF/, "").split(/\r?\n/);
  let inDesktopEntry = false;
  let disabledBySystem = false;
  let execLine: string | null = null;

  for (const rawLine of lines) {
    const line = rawLine.trim();
    if (!line || line.startsWith("#")) continue;
    if (line.startsWith("[") && line.endsWith("]")) {
      inDesktopEntry = line === "[Desktop Entry]";
      continue;
    }
    if (!inDesktopEntry) continue;
    const eqIndex = line.indexOf("=");
    if (eqIndex <= 0) continue;
    const key = line.slice(0, eqIndex).trim();
    const value = line.slice(eqIndex + 1).trim();
    if (key === "Hidden" && value.toLowerCase() === "true") {
      disabledBySystem = true;
    } else if (
      key === "X-GNOME-Autostart-enabled" &&
      value.toLowerCase() === "false"
    ) {
      disabledBySystem = true;
    } else if (key === "Exec") {
      execLine = value;
    }
  }

  let executablePath: string | null = null;
  let openAsHidden = false;
  if (execLine) {
    if (execLine.startsWith('"')) {
      let endIdx = 1;
      while (endIdx < execLine.length) {
        if (execLine[endIdx] === "\\") {
          endIdx += 2;
          continue;
        }
        if (execLine[endIdx] === '"') break;
        endIdx += 1;
      }
      executablePath = unescapeDesktopEntryQuotedValue(
        execLine.slice(1, endIdx),
      );
      const rest = execLine.slice(endIdx + 1).trim();
      openAsHidden = rest.split(/\s+/).includes(LOGIN_ITEM_HIDDEN_ARG);
    } else {
      const tokens = execLine.split(/\s+/).filter(Boolean);
      executablePath = tokens[0] ?? null;
      openAsHidden = tokens.slice(1).includes(LOGIN_ITEM_HIDDEN_ARG);
    }
  }

  return { managed, disabledBySystem, openAsHidden, executablePath };
}

export function detectSilentLaunchSupport(options: {
  platform: NodeJS.Platform;
  trayAvailable: boolean;
  env?: NodeJS.ProcessEnv;
  homeDir?: string;
  fileExists?: (path: string) => boolean;
}): SilentLaunchSupport {
  if (!options.trayAvailable) return "minimize";
  if (options.platform !== "linux") return "tray";

  const env = options.env ?? process.env;
  const home = options.homeDir ?? homedir();
  const fileExists = options.fileExists ?? existsSync;
  const desktopHint = [
    env.XDG_CURRENT_DESKTOP ?? "",
    env.XDG_SESSION_DESKTOP ?? "",
    env.DESKTOP_SESSION ?? "",
  ]
    .join(":")
    .toLowerCase();

  if (!desktopHint.includes("gnome")) {
    return "tray";
  }

  const tokens = desktopHint.split(/[:;\s]+/).filter(Boolean);
  if (tokens.some((token) => NON_PLAIN_GNOME_TOKENS.some((k) => token.includes(k)))) {
    return "tray";
  }

  const hasAppIndicator = GNOME_APPINDICATOR_PATHS(home).some((p) => {
    try {
      return fileExists(p);
    } catch {
      return false;
    }
  });

  return hasAppIndicator ? "tray" : "minimize";
}

function classifyLoginItemErrorCode(error: unknown): LoginItemErrorCode {
  if (error instanceof LoginItemError) return error.code;
  const code =
    error && typeof error === "object" && "code" in error
      ? String((error as { code?: unknown }).code ?? "")
      : "";
  if (code === "EACCES" || code === "EPERM") return "forbidden";
  if (code === "ENOENT") return "not_found";
  if (code === "EROFS") return "unsupported";
  return "internal";
}

function resolveOperation(
  prev: LoginItemState,
  update: LoginItemUpdate,
): LoginItemOperation {
  const changesAutostart =
    update.openAtLogin !== undefined && update.openAtLogin !== prev.openAtLogin;
  const changesSilentLaunch =
    update.openAsHidden !== undefined &&
    update.openAsHidden !== prev.openAsHidden;
  if (changesAutostart && !changesSilentLaunch) return "toggle_autostart";
  if (!changesAutostart && changesSilentLaunch) return "toggle_silent_launch";
  return "update";
}

function readWindowsMatchingItem(
  settings: Partial<Electron.LoginItemSettings>,
  appId: string,
): Electron.LaunchItems | undefined {
  const items = Array.isArray(settings.launchItems) ? settings.launchItems : [];
  return items.find((item) => item.name === appId);
}

function writeFileAtomically(filePath: string, content: string): void {
  mkdirSync(dirname(filePath), { recursive: true });
  const tempPath = `${filePath}.tmp`;
  writeFileSync(tempPath, content, "utf8");
  renameSync(tempPath, filePath);
}

export function createLoginItemController(
  options: LoginItemControllerOptions,
): LoginItemController {
  const identity = options.identity ?? DEFAULT_LOGIN_ITEM_IDENTITY;
  const platform = options.platform ?? process.platform;
  const env = options.env ?? process.env;
  const execPath = options.execPath ?? process.execPath;
  const homeDir = options.homeDir ?? homedir();
  const fileExists = options.fileExists ?? existsSync;
  const prefsPath = loginItemPreferencesPath(options.userDataPath);
  let trayAvailable = options.trayAvailable ?? true;

  const isSupportedPlatform =
    platform === "darwin" || platform === "win32" || platform === "linux";

  const currentSilentLaunchSupport = (): SilentLaunchSupport => {
    if (!isSupportedPlatform) return "unsupported";
    return detectSilentLaunchSupport({
      platform,
      trayAvailable,
      env,
      homeDir,
      fileExists,
    });
  };

  const readState = (): LoginItemState => {
    const silentLaunchSupport = currentSilentLaunchSupport();
    if (!options.app.isPackaged || !isSupportedPlatform) {
      return {
        openAtLogin: false,
        openAsHidden: false,
        status: "unavailable",
        supported: false,
        silentLaunchSupport,
      };
    }

    const prefs = loadLoginItemPreferences(prefsPath);

    if (platform === "darwin") {
      const settings = options.app.getLoginItemSettings({
        type: "mainAppService",
      });
      const rawStatus = settings.status;
      if (rawStatus === "requires-approval") {
        return {
          openAtLogin: true,
          openAsHidden: prefs.openAsHidden,
          status: "requires-approval",
          supported: true,
          silentLaunchSupport,
        };
      }
      if (rawStatus === "enabled") {
        return {
          openAtLogin: true,
          openAsHidden: prefs.openAsHidden,
          status: "enabled",
          supported: true,
          silentLaunchSupport,
        };
      }
      if (rawStatus === "not-registered" || rawStatus === "not-found") {
        return {
          openAtLogin: false,
          openAsHidden: prefs.openAsHidden,
          status: "disabled",
          supported: true,
          silentLaunchSupport,
        };
      }
      const fallbackEnabled = Boolean(settings.openAtLogin);
      return {
        openAtLogin: fallbackEnabled,
        openAsHidden: prefs.openAsHidden,
        status: fallbackEnabled ? "enabled" : "disabled",
        supported: true,
        silentLaunchSupport,
      };
    }

    if (platform === "win32") {
      const normal = options.app.getLoginItemSettings({
        path: execPath,
        args: [],
      });
      const hidden = options.app.getLoginItemSettings({
        path: execPath,
        args: [LOGIN_ITEM_HIDDEN_ARG],
      });
      const item =
        readWindowsMatchingItem(hidden, identity.appId) ??
        readWindowsMatchingItem(normal, identity.appId);
      const registeredWithHidden =
        Boolean(hidden.openAtLogin) ||
        Boolean(item?.args?.includes(LOGIN_ITEM_HIDDEN_ARG));
      const registered =
        Boolean(normal.openAtLogin) ||
        Boolean(hidden.openAtLogin) ||
        Boolean(item);
      const disabledBySystem =
        registered &&
        (normal.executableWillLaunchAtLogin === false ||
          hidden.executableWillLaunchAtLogin === false ||
          item?.enabled === false);

      return {
        openAtLogin: registered,
        openAsHidden: registered ? registeredWithHidden : prefs.openAsHidden,
        status: !registered
          ? "disabled"
          : disabledBySystem
            ? "disabled-by-system"
            : "enabled",
        supported: true,
        silentLaunchSupport,
      };
    }

    // Linux XDG autostart
    const desktopPath = resolveLinuxAutostartPath(
      identity.executableName,
      env,
      homeDir,
    );
    if (!fileExists(desktopPath)) {
      return {
        openAtLogin: false,
        openAsHidden: prefs.openAsHidden,
        status: "disabled",
        supported: true,
        silentLaunchSupport,
      };
    }

    try {
      const parsed = parseLinuxAutostartEntry(readFileSync(desktopPath, "utf8"));
      if (!parsed.managed) {
        return {
          openAtLogin: false,
          openAsHidden: prefs.openAsHidden,
          status: "unmanaged-conflict",
          supported: true,
          silentLaunchSupport,
        };
      }
      return {
        openAtLogin: true,
        openAsHidden: parsed.openAsHidden,
        status: parsed.disabledBySystem ? "disabled-by-system" : "enabled",
        supported: true,
        silentLaunchSupport,
      };
    } catch {
      return {
        openAtLogin: false,
        openAsHidden: prefs.openAsHidden,
        status: "unavailable",
        supported: true,
        silentLaunchSupport,
      };
    }
  };

  const applyLinuxAutostart = (
    openAtLogin: boolean,
    openAsHidden: boolean,
  ): void => {
    const desktopPath = resolveLinuxAutostartPath(
      identity.executableName,
      env,
      homeDir,
    );
    if (fileExists(desktopPath)) {
      const existing = readFileSync(desktopPath, "utf8");
      if (!isManagedLinuxAutostartEntry(existing)) {
        throw new LoginItemError(
          "conflict",
          "Existing autostart entry is not managed by this app",
        );
      }
    }

    if (!openAtLogin) {
      if (fileExists(desktopPath)) {
        rmSync(desktopPath, { force: true });
      }
      return;
    }

    const content = formatLinuxAutostartDesktopEntry({
      productName: identity.productName,
      executablePath: resolveLinuxExecutablePath(env, execPath),
      openAsHidden,
    });
    writeFileAtomically(desktopPath, content);
  };

  return {
    getState: readState,

    setSettings(update: LoginItemUpdate): LoginItemState {
      const prev = readState();
      const operation = resolveOperation(prev, update);
      const nextOpenAtLogin = update.openAtLogin ?? prev.openAtLogin;
      const nextOpenAsHidden = update.openAsHidden ?? prev.openAsHidden;

      if (!options.app.isPackaged || !isSupportedPlatform) {
        const err = new LoginItemError(
          "unsupported",
          "Login items are unavailable in this environment",
        );
        options.reportError?.(err, {
          component: "login-item",
          operation,
          platform,
          errorCode: err.code,
        });
        throw err;
      }

      const isNoOp =
        nextOpenAtLogin === prev.openAtLogin &&
        nextOpenAsHidden === prev.openAsHidden &&
        prev.status !== "disabled-by-system";
      if (isNoOp) {
        return prev;
      }

      try {
        if (platform === "darwin") {
          if (update.openAtLogin !== undefined || !prev.openAtLogin) {
            options.app.setLoginItemSettings({
              openAtLogin: nextOpenAtLogin,
              type: "mainAppService",
            });
          }
          saveLoginItemPreferences(prefsPath, {
            openAsHidden: nextOpenAsHidden,
          });
        } else if (platform === "win32") {
          const name = identity.appId;
          const prevArgs = prev.openAsHidden ? [LOGIN_ITEM_HIDDEN_ARG] : [];
          if (!nextOpenAtLogin) {
            options.app.setLoginItemSettings({
              openAtLogin: false,
              path: execPath,
              args: prevArgs,
              name,
            });
            // Clear the alternate args signature too so a stale entry never survives.
            options.app.setLoginItemSettings({
              openAtLogin: false,
              path: execPath,
              args: prevArgs.length > 0 ? [] : [LOGIN_ITEM_HIDDEN_ARG],
              name,
            });
          } else {
            const nextArgs = nextOpenAsHidden ? [LOGIN_ITEM_HIDDEN_ARG] : [];
            if (prev.openAtLogin && prev.openAsHidden !== nextOpenAsHidden) {
              options.app.setLoginItemSettings({
                openAtLogin: false,
                path: execPath,
                args: prevArgs,
                name,
              });
            }
            options.app.setLoginItemSettings({
              openAtLogin: true,
              path: execPath,
              args: nextArgs,
              enabled: true,
              name,
            });
          }
          saveLoginItemPreferences(prefsPath, {
            openAsHidden: nextOpenAsHidden,
          });
        } else {
          applyLinuxAutostart(nextOpenAtLogin, nextOpenAsHidden);
          saveLoginItemPreferences(prefsPath, {
            openAsHidden: nextOpenAsHidden,
          });
        }

        return readState();
      } catch (error) {
        const errorCode = classifyLoginItemErrorCode(error);
        options.reportError?.(error, {
          component: "login-item",
          operation,
          platform,
          errorCode,
        });
        throw error instanceof LoginItemError
          ? error
          : new LoginItemError(errorCode, "Failed to update login item settings");
      }
    },

    resolveStartupWindowBehavior(argv: readonly string[]): StartupWindowBehavior {
      if (!options.app.isPackaged || !isSupportedPlatform) {
        return "normal";
      }
      const hasHiddenArg = argv.includes(LOGIN_ITEM_HIDDEN_ARG);
      let shouldHide = hasHiddenArg;

      if (!shouldHide && platform === "darwin") {
        const prefs = loadLoginItemPreferences(prefsPath);
        if (prefs.openAsHidden) {
          const settings = options.app.getLoginItemSettings({
            type: "mainAppService",
          });
          shouldHide = Boolean(settings.wasOpenedAtLogin);
        }
      }

      if (!shouldHide) return "normal";
      return currentSilentLaunchSupport() === "tray"
        ? "hidden-to-tray"
        : "minimized";
    },

    reconcileOnStartup(): boolean {
      if (!options.app.isPackaged || platform !== "linux") {
        return false;
      }
      const desktopPath = resolveLinuxAutostartPath(
        identity.executableName,
        env,
        homeDir,
      );
      if (!fileExists(desktopPath)) return false;
      try {
        const raw = readFileSync(desktopPath, "utf8");
        const parsed = parseLinuxAutostartEntry(raw);
        if (!parsed.managed || parsed.disabledBySystem) return false;
        const expectedExec = resolveLinuxExecutablePath(env, execPath);
        if (parsed.executablePath === expectedExec) return false;
        const nextContent = formatLinuxAutostartDesktopEntry({
          productName: identity.productName,
          executablePath: expectedExec,
          openAsHidden: parsed.openAsHidden,
        });
        writeFileAtomically(desktopPath, nextContent);
        return true;
      } catch (error) {
        options.reportError?.(error, {
          component: "login-item",
          operation: "reconcile_startup",
          platform,
          errorCode: classifyLoginItemErrorCode(error),
        });
        return false;
      }
    },

    setTrayAvailable(available: boolean): void {
      trayAvailable = available;
    },
  };
}

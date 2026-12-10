import {
  app,
  autoUpdater as nativeAutoUpdater,
  BrowserWindow,
  dialog,
  ipcMain,
  nativeImage,
  nativeTheme,
  Notification,
  screen,
} from "electron";
import { homedir } from "os";
import { join } from "path";
import { pathToFileURL } from "url";
import { electronApp, optimizer, is } from "@electron-toolkit/utils";
import fixPath from "fix-path";
import { createElectronBusyInstallPrompt, setupAutoUpdater } from "./updater";
import { getEffectiveDialogLocale, setAppDialogLocale } from "./dialog-locale";
import {
  prepareDaemonForUpdateInstall,
  resumeDaemonAfterAbortedUpdateInstall,
  setupDaemonManager,
} from "./daemon-manager";
import { setupLocalDirectory } from "./local-directory";
import { setupThemeFolder } from "./theme-folder";
import { setupVoiceInput } from "./voice";
import { configureLinuxFileDialogs } from "./linux-file-dialog";
import { openExternalSafely, downloadURLSafely } from "./external-url";
import { installContextMenu } from "./context-menu";
import { devToolbarPreferencesPath, installDevToolbarToggle } from "./dev-toolbar-toggle";
import { handleAppShortcut } from "./keyboard-shortcuts";
import { installNavigationGestures } from "./navigation-gestures";
import { installNavigationGuard } from "./navigation-guard";
import { installWindowForegroundEvents, windowForeground } from "./window-foreground";
import {
  createWindowChromeOptions,
  installWindowFullScreenEvents,
  loadThemeMode,
  resolveWindowBackgroundColor,
  resolveWindowIsDark,
  resolveWindowsTitleBarOverlay,
  saveThemeMode,
  themePreferencesPath,
} from "./window-theme";
import {
  parseThemeMode,
  WINDOW_FULLSCREEN_GET_CHANNEL,
  WINDOW_THEME_SET_CHANNEL,
  type ThemeMode,
} from "../shared/window-chrome";
import { APP_MENU_COMMAND_CHANNEL, type AppMenuCommand } from "../shared/app-menu";
import {
  sanitizeTrayActiveTasks,
  TRAY_ACTIVE_TASKS_REPORT_CHANNEL,
  TRAY_CANCEL_TASK_CHANNEL,
  TRAY_CANCEL_TASK_RESULT_CHANNEL,
  TRAY_POPOVER_ACTION_CHANNEL,
  TRAY_POPOVER_GET_STATE_CHANNEL,
  TRAY_POPOVER_HIDE_CHANNEL,
  TRAY_POPOVER_RESIZE_CHANNEL,
  type TrayActiveTaskSummary,
  type TrayPopoverAction,
} from "../shared/daemon-tray";
import {
  setupApplicationMenu,
  type ApplicationMenuController,
} from "./app-menu";
import { setupDaemonTray, type DaemonTrayController } from "./daemon-tray";
import {
  createTrayPopoverWindowController,
  type TrayPopoverWindowController,
} from "./tray-popover-window";
import { createRendererWebPreferences } from "./renderer-web-preferences";
import { getAppVersion } from "./app-version";
import { loadRuntimeConfig } from "./runtime-config-loader";
import type { RuntimeConfigResult } from "../shared/runtime-config";
import {
  RENDERER_ROUTE_CONTEXT_CHANNEL,
  sanitizeRendererRouteContext,
  type RendererRouteContext,
} from "../shared/renderer-route-context";
import {
  createElectronReloadPrompt,
  installRendererRecoveryHandlers,
  type RendererRecoveryWindow,
} from "./renderer-recovery";
import { createBestEffortDevLog } from "./dev-log";
import { ignoreBrokenStdio } from "./stdio-guard";
import { appendMissingPathDirs } from "./path-fallback";
import {
  writeFreezeBreadcrumb,
  readFreezeBreadcrumb,
  ackFreezeBreadcrumb,
  clearFreezeBreadcrumb,
} from "./freeze-breadcrumb";
import {
  loadWindowSession,
  resolveWindowOptions,
  saveWindowSessionToFile,
  snapshotWindowState,
  windowStateFilePath,
  type WindowState,
} from "./window-state";
import {
  encodeIssueWindowArgument,
  parseIssueWindowRequest,
  type IssueWindowContext,
} from "../shared/issue-window";
import {
  encodeWorkspaceWindowArgument,
  FOCUS_WORKSPACE_WINDOW_CHANNEL,
  OPEN_WORKSPACE_WINDOW_CHANNEL,
  OTHER_WINDOW_WORKSPACES_CHANNEL,
  parseWorkspaceSlug,
  parseWorkspaceWindowPath,
  WINDOW_WORKSPACE_REPORT_CHANNEL,
} from "../shared/workspace-window";
import {
  AUTH_SESSION_STATE_CHANNEL,
  parseAuthSessionUserId,
} from "../shared/auth-session";
import {
  APP_CONNECT_CALLBACK_CHANNEL,
  parseAppConnectDeepLink,
} from "../shared/app-connect-deep-link";
import {
  MAIN_RENDERER_CHANNEL_STATE_CHANNEL,
  MainRendererMessageQueue,
  NEW_WINDOW_SHORTCUT_CHANNEL,
  parseMainRendererChannelState,
  TAB_SELECTION_SHORTCUT_CHANNEL,
  WORKSPACE_OPEN_PATH_CHANNEL,
  type MainRendererMessageChannel,
} from "../shared/main-renderer-messages";
import { AuthSessionCoordinator } from "./auth-session-coordinator";
import { PendingDesktopAuthManager } from "./auth-deep-link";
import { MainWindowRegistry } from "./main-window-registry";
import {
  NotificationGate,
  parseNativeNotificationPayload,
} from "./notification-gate";

configureLinuxFileDialogs(app.commandLine);

// Guards against registering the will-download handler more than once on the
// same session. window.webContents.session is shared, and createMainWindow() can
// be called again on macOS (app "activate" after all windows are closed).
const downloadDialogSessions = new WeakSet<Electron.Session>();

function installDownloadSaveDialogHandler(window: BrowserWindow): void {
  const { session } = window.webContents;
  if (downloadDialogSessions.has(session)) return;
  downloadDialogSessions.add(session);
  session.on("will-download", (_event, item) => {
    item.setSaveDialogOptions({
      defaultPath: join(app.getPath("downloads"), item.getFilename()),
    });
  });
}

// Bundled icon used for dock/taskbar branding. macOS/Windows production
// builds let the OS pick up the icon from the .app bundle / .exe resources,
// but Linux production needs an explicit BrowserWindow `icon` — AppImage
// direct-launch doesn't register the .desktop entry, so GNOME has no path
// from the running window to the hicolor icon and falls back to the
// theme default. Consumed in createMainWindow() (all platforms in dev, Linux
// in prod) and the macOS dev dock branch.
//
// `asarUnpack: resources/**` in electron-builder.yml extracts the icon to
// `app.asar.unpacked/`, but `__dirname` resolves into `app.asar/`. The
// Linux native window-icon code path expects a real filesystem path
// (unlike Electron's nativeImage loader which transparently reads from
// asar), so swap the segment — same pattern as bundledCliPath() in
// daemon-manager.ts. In dev `__dirname` has no `app.asar`, so the replace
// is a no-op.
const BUNDLED_ICON_PATH = join(__dirname, "../../resources/icon.png").replace(
  "app.asar",
  "app.asar.unpacked",
);

// macOS/Linux GUI launches inherit a minimal PATH from launchd that omits
// the user's shell config (~/.zshrc, Homebrew, nvm, ~/.local/bin, etc.).
// Run the user's login shell once to recover the real PATH so the bundled
// multica CLI can find agent binaries like claude/codex/opencode. Must run
// before any child_process.spawn / execFile call in the main process —
// ES module imports are hoisted, so this block executes before createMainWindow
// or any daemon-manager spawn.
if (process.platform !== "win32") {
  fixPath();
  // Fallback: ensure common install locations are on PATH when fix-path came
  // up short (broken shell rc, non-interactive $SHELL, missing entries).
  // Append only missing dirs — never prepend. Prepending /usr/local/bin over
  // a recovered login PATH shadows nvm/fnm Node with a stale system binary
  // (e.g. Node 12), which breaks shebang CLIs (`#!/usr/bin/env node`) such as
  // CodeBuddy and OpenClaw during daemon --version probes.
  process.env.PATH = appendMissingPathDirs(process.env.PATH ?? "", [
    "/opt/homebrew/bin",
    "/usr/local/bin",
    join(homedir(), ".local/bin"),
  ]);
}

// Before anything can log: release builds write to stdout/stderr too.
ignoreBrokenStdio();

const PROTOCOL = "multica";
const devLog = is.dev ? createBestEffortDevLog() : undefined;

// Where the main process parks a freeze/crash breadcrumb until the next
// renderer boot flushes it to telemetry. Lives in userData so it survives a
// force-quit. Resolved lazily — app.getPath is only valid after `ready`.
function freezeBreadcrumbPath(): string {
  return join(app.getPath("userData"), "last-client-failure.json");
}

const mainWindows = new MainWindowRegistry<BrowserWindow>();
const issueWindows = new Set<BrowserWindow>();
const issueWindowPaths = new WeakMap<BrowserWindow, string>();
const authSessionCoordinator = new AuthSessionCoordinator<BrowserWindow>(
  (window) => {
    issueWindows.delete(window);
    if (!window.isDestroyed()) window.close();
  },
);
const pendingDesktopAuth = new PendingDesktopAuthManager();
const notificationGate = new NotificationGate();
const mainRendererMessages = new MainRendererMessageQueue<BrowserWindow>(
  (window, channel, payload) => {
    if (!window.isDestroyed()) window.webContents.send(channel, payload);
  },
  (window) => !window.isDestroyed() && mainWindows.has(window),
);
const unreadBadgeCounts = new Map<BrowserWindow, number>();
let desktopInitialized = false;
let authSessionGeneration = 0;
let currentThemeMode: ThemeMode = "system";
let appMenuController: ApplicationMenuController | null = null;
let daemonTrayController: DaemonTrayController | null = null;
let trayPopoverController: TrayPopoverWindowController | null = null;

function themePreferencesFile(): string {
  return themePreferencesPath(app.getPath("userData"));
}

function isWindowDark(): boolean {
  return resolveWindowIsDark(currentThemeMode, nativeTheme.shouldUseDarkColors);
}

/**
 * OS menu bar / taskbar appearance is independent of Multica's in-app theme
 * (e.g. a user running Light mode inside a Dark macOS/Windows system bar).
 */
function isSystemTrayDark(): boolean {
  return Boolean(
    nativeTheme.shouldUseDarkColorsForSystemIntegratedUI ??
      nativeTheme.shouldUseDarkColors,
  );
}

// Windows with a full-window overlay open (see `window:setImmersive`).
const immersiveWindows = new WeakSet<BrowserWindow>();

function applyWindowsTitleBarOverlay(
  window: BrowserWindow,
  kind: "main" | "issue",
  isDark: boolean,
): void {
  if (process.platform !== "win32" || typeof window.setTitleBarOverlay !== "function") {
    return;
  }
  window.setTitleBarOverlay(
    resolveWindowsTitleBarOverlay(kind, isDark, {
      immersive: immersiveWindows.has(window),
    }),
  );
}

function syncWindowChromeTheme(): void {
  const isDark = isWindowDark();
  const applyToWindow = (window: BrowserWindow, kind: "main" | "issue") => {
    if (window.isDestroyed()) return;
    window.setBackgroundColor(resolveWindowBackgroundColor(kind, isDark));
    applyWindowsTitleBarOverlay(window, kind, isDark);
  };
  for (const window of mainWindows.all()) {
    applyToWindow(window, "main");
  }
  for (const window of issueWindows) {
    applyToWindow(window, "issue");
  }
  daemonTrayController?.setDark(isSystemTrayDark());
}
const rendererRouteContexts = new WeakMap<
  Electron.WebContents,
  RendererRouteContext
>();

let runtimeConfigResult: RuntimeConfigResult = {
  ok: false,
  error: { message: "Runtime config has not loaded yet" },
};

// --- Deep link helpers ---------------------------------------------------

function focusWindow(window: BrowserWindow): void {
  if (window.isMinimized()) window.restore();
  window.show();
  window.focus();
}

function windowStateFile(): string {
  return windowStateFilePath(app.getPath("userData"));
}

/** The main window that app-level requests land in, created on demand. */
function ensureMainWindow(): BrowserWindow | null {
  if (!desktopInitialized || !app.isReady()) return null;
  return (
    mainWindows.mostRecent() ??
    createMainWindow(loadWindowSession(windowStateFile())[0])
  );
}

/**
 * Deliver to `target` when given (a window that shows a specific workspace,
 * or the window a shortcut came from), else to the most recently focused
 * main window — creating one when none is open.
 */
function dispatchToMainRenderer(
  channel: MainRendererMessageChannel,
  payload: unknown,
  target: BrowserWindow | null = null,
): void {
  const window =
    target && !target.isDestroyed() && mainWindows.has(target)
      ? target
      : ensureMainWindow();
  mainRendererMessages.enqueue(window, channel, payload);
  if (window) focusWindow(window);
}

/** Shortcuts from a dedicated issue window go to the most recent main window. */
function mainWindowFor(window: BrowserWindow): BrowserWindow | null {
  return mainWindows.has(window) ? window : null;
}

/**
 * Give a workspace request from `source` to the other main window showing
 * that workspace: open `path` there when the request has one, else focus it.
 * Returns false when no other window shows the workspace.
 */
function handOffToWorkspaceWindow(
  source: BrowserWindow | null,
  request: unknown,
): boolean {
  if (!source || !mainWindows.has(source)) return false;
  if (!request || typeof request !== "object") return false;
  const { workspaceSlug: rawSlug, path: rawPath, navigate } = request as Record<
    string,
    unknown
  >;
  const workspaceSlug = parseWorkspaceSlug(rawSlug);
  if (!workspaceSlug) return false;
  const path =
    rawPath === undefined ? null : parseWorkspaceWindowPath(workspaceSlug, rawPath);
  if (rawPath !== undefined && !path) return false;
  const target = mainWindows.findByWorkspace(workspaceSlug, source);
  if (!target || target.isDestroyed()) return false;
  if (path) {
    dispatchToMainRenderer(
      WORKSPACE_OPEN_PATH_CHANNEL,
      { path, navigate: navigate === true },
      target,
    );
  } else {
    focusWindow(target);
  }
  return true;
}

// --- Main-window session --------------------------------------------------

// Every main window's geometry and workspace, restored on the next launch.
// Frozen once a real quit starts: windows close one by one on the way out,
// and saving after each close would leave only the last one in the file.
let windowSessionFrozen = false;
let windowSessionTimer: ReturnType<typeof setTimeout> | null = null;

function saveWindowSession(): void {
  if (windowSessionTimer) {
    clearTimeout(windowSessionTimer);
    windowSessionTimer = null;
  }
  if (windowSessionFrozen || mainWindows.size === 0) return;
  const windows: WindowState[] = [];
  for (const window of mainWindows.all()) {
    const snapshot = snapshotWindowState(window);
    if (!snapshot) continue;
    const workspaceSlug = mainWindows.workspaceOf(window);
    windows.push(workspaceSlug ? { ...snapshot, workspaceSlug } : snapshot);
  }
  if (windows.length > 0) saveWindowSessionToFile(windowStateFile(), windows);
}

function scheduleWindowSessionSave(): void {
  if (windowSessionTimer) clearTimeout(windowSessionTimer);
  windowSessionTimer = setTimeout(saveWindowSession, 400);
}

function freezeWindowSession(): void {
  saveWindowSession();
  windowSessionFrozen = true;
}

function applyUnreadBadge(): void {
  let count = 0;
  for (const value of unreadBadgeCounts.values()) count += value;
  daemonTrayController?.setUnreadInboxCount(count);
  if (process.platform === "darwin") {
    app.dock?.setBadge(count === 0 ? "" : count > 99 ? "99+" : String(count));
  } else {
    app.setBadgeCount(count);
  }
}

function handleDeepLink(url: string): void {
  try {
    const parsed = new URL(url);
    if (parsed.protocol !== `${PROTOCOL}:`) return;

    // multica://auth/callback?token=<jwt>&nonce=<nonce>
    if (parsed.hostname === "auth" && parsed.pathname === "/callback") {
      const token = parsed.searchParams.get("token");
      const nonce = parsed.searchParams.get("nonce");
      const result = pendingDesktopAuth.verifyCallback(token, nonce);
      if (result.ok) {
        dispatchToMainRenderer("auth:token", result.token);
      } else {
        console.warn(
          `[security] ignored auth deep link (${result.reason}) without a matching pending login nonce`,
        );
        dispatchToMainRenderer("auth:callback-rejected", result.reason);
      }
      return;
    }

    // multica://invite/<invitationId>
    // Dispatched from the web invite page when the user chooses "Open in
    // desktop app". The renderer opens the invite overlay — no tab, no
    // route persistence, so deep-linking the same invite twice stays safe.
    if (parsed.hostname === "invite") {
      const id = parsed.pathname.replace(/^\//, "");
      if (id) dispatchToMainRenderer("invite:open", decodeURIComponent(id));
      return;
    }

    // multica://apps/callback?app_connected=<slug>&return_to=<path>
    if (parsed.hostname === "apps" && parsed.pathname === "/callback") {
      const callback = parseAppConnectDeepLink(url);
      if (!callback) return;
      const returnPath = callback.returnTo?.split("?")[0] ?? null;
      if (returnPath) {
        for (const issueWindow of issueWindows) {
          if (
            !issueWindow.isDestroyed() &&
            issueWindowPaths.get(issueWindow) === returnPath
          ) {
            focusWindow(issueWindow);
            issueWindow.webContents.send(APP_CONNECT_CALLBACK_CHANNEL, callback);
            return;
          }
        }
      }
      const target = callback.workspaceSlug
        ? mainWindows.findByWorkspace(callback.workspaceSlug)
        : null;
      dispatchToMainRenderer(APP_CONNECT_CALLBACK_CHANNEL, callback, target);
      return;
    }

    // multica://open/issue?url=… and multica://open/chat?url=…
    if (
      parsed.hostname === "open" &&
      (parsed.pathname === "/issue" || parsed.pathname === "/chat")
    ) {
      // Keep the source instance in the payload. The authenticated renderer
      // validates it against runtime config before opening a workspace tab.
      dispatchToMainRenderer("issue:open", url);
    }
  } catch {
    // Ignore malformed URLs
  }
}

// --- Window creation -----------------------------------------------------

// Tracks the OS-preferred language as last seen by the running process.
// Updated on each window-focus check so we can emit a `locale:system-changed`
// event to the renderer when the user changes their OS language without
// quitting the app — without restart, app.getPreferredSystemLanguages()
// would still report the boot value forever.
let lastKnownSystemLocale = "en";

function getSystemLocale(): string {
  return app.getPreferredSystemLanguages()[0] ?? "en";
}

function getEffectiveLocale(): string {
  return getEffectiveDialogLocale(getSystemLocale);
}

function loadRenderer(window: BrowserWindow): void {
  installWindowForegroundEvents(window);
  installWindowFullScreenEvents(window);
  const rendererEntry = join(__dirname, "../renderer/index.html");
  const rendererURL =
    is.dev && process.env["ELECTRON_RENDERER_URL"]
      ? process.env["ELECTRON_RENDERER_URL"]
      : pathToFileURL(rendererEntry).toString();

  // Installed before the load so the very first navigation is already covered.
  // Both the main window and every issue window load through here, so guarding
  // this one site covers both — see navigation-guard.ts for what is and is not
  // in scope (it is origin hardening; in-app routing never reaches it).
  installNavigationGuard(window, rendererURL);

  if (is.dev && process.env["ELECTRON_RENDERER_URL"]) {
    void window.loadURL(process.env["ELECTRON_RENDERER_URL"]);
  } else {
    void window.loadFile(rendererEntry);
  }
}

function installLocaleRefresh(window: BrowserWindow): void {
  // Electron has no dedicated OS-language event. Check whenever any Multica
  // window regains focus, then broadcast so all open windows remain aligned.
  window.on("focus", () => {
    const current = getSystemLocale();
    if (current === lastKnownSystemLocale) return;
    lastKnownSystemLocale = current;
    const effective = getEffectiveLocale();
    appMenuController?.setLocale(effective);
    daemonTrayController?.setLocale(effective);
    for (const target of BrowserWindow.getAllWindows()) {
      if (!target.isDestroyed()) {
        target.webContents.send("locale:system-changed", current);
      }
    }
  });
}

function installWindowShortcutHandler(window: BrowserWindow): void {
  window.webContents.on("before-input-event", (event, input) => {
    const result = handleAppShortcut(input, window.webContents);
    if (result === "new-tab") {
      event.preventDefault();
      dispatchToMainRenderer(
        APP_MENU_COMMAND_CHANNEL,
        "new-tab" satisfies AppMenuCommand,
        mainWindowFor(window),
      );
    } else if (result === "reopen-closed-tab") {
      event.preventDefault();
      dispatchToMainRenderer(
        APP_MENU_COMMAND_CHANNEL,
        "reopen-closed-tab" satisfies AppMenuCommand,
        mainWindowFor(window),
      );
    } else if (result === "close-tab") {
      event.preventDefault();
      window.webContents.send("tab:close-active");
    } else if (result === "open-settings") {
      event.preventDefault();
      // Settings is a tab, so it can only live in a tabbed main window.
      // Routing through the queue means the chord also works from a
      // dedicated issue window — and from one that outlived every main
      // window, which is recreated and only then handed the request.
      dispatchToMainRenderer("settings:open", null, mainWindowFor(window));
    } else if (typeof result === "object" && result.action === "select-tab") {
      event.preventDefault();
      // Product tabs only exist in main windows. Route there even when the
      // chord came from a dedicated issue window, matching Settings behavior.
      dispatchToMainRenderer(
        TAB_SELECTION_SHORTCUT_CHANNEL,
        result.key,
        mainWindowFor(window),
      );
    } else if (result === "new-window") {
      event.preventDefault();
      dispatchToMainRenderer(
        NEW_WINDOW_SHORTCUT_CHANNEL,
        null,
        mainWindowFor(window),
      );
    } else if (result) {
      event.preventDefault();
    }
  });
}

/**
 * A tabbed main window. `saved.workspaceSlug` pins the workspace it opens on;
 * without one (first launch, or a pre-multi-window state file) the renderer
 * falls back to its persisted active workspace.
 */
function createMainWindow(saved: WindowState = {}): BrowserWindow {
  // Pass the OS-preferred language to the renderer via additionalArguments
  // instead of a sync IPC call. process.argv is available to the preload
  // script before the first network request, so the renderer's i18next
  // instance can initialize with the right locale on the very first paint.
  const systemLocale = getSystemLocale();
  lastKnownSystemLocale = systemLocale;

  // Restore prior size/position/maximized/fullscreen (#5244), constraining
  // bounds to the work area of the display the window will land on.
  const windowOpts = resolveWindowOptions(
    saved,
    screen.getAllDisplays().map((d) => d.workArea),
    screen.getPrimaryDisplay().workArea,
  );
  const workspaceSlug = saved.workspaceSlug ?? null;

  const window = new BrowserWindow({
    width: windowOpts.width,
    height: windowOpts.height,
    ...(windowOpts.x != null && windowOpts.y != null
      ? { x: windowOpts.x, y: windowOpts.y }
      : {}),
    minWidth: 900,
    minHeight: 600,
    ...createWindowChromeOptions({
      kind: "main",
      platform: process.platform,
      isDark: isWindowDark(),
    }),
    show: false,
    autoHideMenuBar: true,
    // Windows/Linux pick up the window/taskbar icon from this option.
    // On macOS it's ignored (dock comes from app.dock.setIcon below).
    // Linux production needs this explicitly because AppImage direct-launch
    // does not install a .desktop entry, so the WM has no other path to
    // the bundled icon; without it Ubuntu falls back to the theme default.
    ...(is.dev || process.platform === "linux"
      ? { icon: BUNDLED_ICON_PATH }
      : {}),
    webPreferences: createRendererWebPreferences(
      join(__dirname, "../preload/index.js"),
      systemLocale,
      workspaceSlug ? [encodeWorkspaceWindowArgument(workspaceSlug)] : [],
    ),
  });
  mainWindows.add(window, workspaceSlug);
  daemonTrayController?.setCanStopTask(mainWindows.size > 0);
  authSessionCoordinator.registerMainWindow(window);

  // Persist bounds on resize/move (debounced) so the next launch restores
  // size/position and max/fullscreen flags. getNormalBounds is used so
  // maximized/fullscreen still saves the restore size.
  window.on("focus", () => mainWindows.focus(window));
  window.on("resize", scheduleWindowSessionSave);
  window.on("move", scheduleWindowSessionSave);
  window.on("close", () => {
    // Closing the last window keeps it in the file, so the next launch (or a
    // macOS Dock click) reopens it; closing any other window forgets it.
    if (mainWindows.size === 1) saveWindowSession();
  });

  const windowId = window.id;
  window.on("closed", () => {
    daemonTrayController?.clearWindowTasks(windowId);
    mainWindows.remove(window);
    daemonTrayController?.setCanStopTask(mainWindows.size > 0);
    authSessionCoordinator.unregisterMainWindow(window);
    mainRendererMessages.release(window, mainWindows.mostRecent());
    if (unreadBadgeCounts.delete(window)) applyUnreadBadge();
    if (mainWindows.size > 0) saveWindowSession();
  });

  // Strip Origin header from WebSocket upgrade requests so the server's
  // origin whitelist doesn't reject connections from localhost dev origins.
  window.webContents.session.webRequest.onBeforeSendHeaders(
    { urls: ["wss://*/*", "ws://*/*"] },
    (details, callback) => {
      delete details.requestHeaders["Origin"];
      callback({ requestHeaders: details.requestHeaders });
    },
  );

  window.on("ready-to-show", () => {
    // Restore max/fullscreen after normal bounds are applied.
    if (windowOpts.isFullScreen) {
      window.setFullScreen(true);
    } else if (windowOpts.isMaximized) {
      window.maximize();
    }
    window.show();
  });

  installLocaleRefresh(window);

  installDownloadSaveDialogHandler(window);

  window.webContents.setWindowOpenHandler((details) => {
    openExternalSafely(details.url);
    return { action: "deny" };
  });

  // Calling preventDefault in the shared shortcut handler prevents both the
  // renderer keydown and the application-menu accelerator from double-firing.
  installWindowShortcutHandler(window);

  // Dev-mode renderer diagnostics. When the renderer crashes hard enough
  // that DevTools can't be opened (white screen with no clickable surface),
  // the only way to recover the actual JS error is to forward it from the
  // main process to the dev launcher log. Without these, the
  // user sees only the daemon-manager polling noise (`Render frame was
  // disposed before WebFrameMain could be accessed`) which is a downstream
  // symptom, not the cause.
  //
  // Gated by `is.dev` to keep production logs clean — packaged builds ship
  // failures to crash-reporting separately.
  if (devLog) {
    // Forward every renderer-side console.* call. The detail object also
    // carries source URL + line — included so a thrown stack trace from
    // window.onerror is traceable back to a file.
    window.webContents.on("console-message", (details) => {
      const { level, message, sourceId, lineNumber } = details;
      devLog(level, `${message} (${sourceId}:${lineNumber})`);
    });

    // Fires when loadURL / loadFile can't reach its target (dev server
    // not up yet, network blip, file missing). errorCode is a Chromium
    // net error number; -3 = ABORTED is normal during HMR and skipped.
    window.webContents.on(
      "did-fail-load",
      (_event, errorCode, errorDescription, validatedURL, isMainFrame) => {
        if (errorCode === -3) return;
        devLog(
          "did-fail-load",
          `code=${errorCode} desc=${errorDescription} url=${validatedURL} mainFrame=${isMainFrame}`,
        );
      },
    );
  }

  installRendererRecoveryHandlers(window as unknown as RendererRecoveryWindow, {
    isDev: is.dev,
    showReloadPrompt: createElectronReloadPrompt(
      (options) => dialog.showMessageBox(window, options),
      getEffectiveLocale,
    ),
    getDiagnosticContext: () => {
      // No `windowUrl`: it is an absolute install path (`/Users/<name>/...`
      // when installed per-user) and the bucketed route below already says
      // which page the window was on, which is the part we can act on.
      const routeContext = rendererRouteContexts.get(window.webContents);
      return routeContext ? { desktopRoute: routeContext } : {};
    },
    // Only persist in production: a true hang/crash can't report itself, so we
    // write a breadcrumb and the next renderer boot flushes it to PostHog. Dev
    // is excluded to keep field telemetry clean.
    persistBreadcrumb: is.dev
      ? undefined
      : (payload) =>
          writeFreezeBreadcrumb(freezeBreadcrumbPath(), {
            ownerId: `main:${window.id}`,
            kind: payload.kind,
            context: payload.context,
            ts: Date.now(),
            version: getAppVersion(),
          }),
    clearBreadcrumb: is.dev
      ? undefined
      : () =>
          clearFreezeBreadcrumb(freezeBreadcrumbPath(), `main:${window.id}`),
    log: devLog,
  });

  installContextMenu(window.webContents);
  installNavigationGestures(window);

  loadRenderer(window);
  return window;
}

function createIssueWindow(context: IssueWindowContext): void {
  const systemLocale = getSystemLocale();
  lastKnownSystemLocale = systemLocale;

  const window = new BrowserWindow({
    width: 960,
    height: 760,
    minWidth: 720,
    minHeight: 520,
    title: context.title,
    ...createWindowChromeOptions({
      kind: "issue",
      platform: process.platform,
      isDark: isWindowDark(),
    }),
    show: false,
    autoHideMenuBar: true,
    ...(is.dev || process.platform === "linux"
      ? { icon: BUNDLED_ICON_PATH }
      : {}),
    webPreferences: createRendererWebPreferences(
      join(__dirname, "../preload/index.js"),
      systemLocale,
      [encodeIssueWindowArgument(context)],
    ),
  });

  issueWindows.add(window);
  issueWindowPaths.set(window, context.path);
  authSessionCoordinator.registerIssueWindow(window);
  window.on("closed", () => {
    issueWindows.delete(window);
    authSessionCoordinator.unregisterIssueWindow(window);
  });

  window.on("ready-to-show", () => window.show());
  installLocaleRefresh(window);
  installDownloadSaveDialogHandler(window);

  window.webContents.setWindowOpenHandler((details) => {
    void openExternalSafely(details.url);
    return { action: "deny" };
  });
  installWindowShortcutHandler(window);

  const initialRouteContext = sanitizeRendererRouteContext({
    surface: "tab",
    path: context.path,
    workspaceSlug: context.workspaceSlug,
  });
  if (initialRouteContext) {
    rendererRouteContexts.set(window.webContents, initialRouteContext);
  }
  installRendererRecoveryHandlers(window as unknown as RendererRecoveryWindow, {
    isDev: is.dev,
    showReloadPrompt: createElectronReloadPrompt(
      (options) => dialog.showMessageBox(window, options),
      getEffectiveLocale,
    ),
    getDiagnosticContext: () => {
      // No `windowUrl`: it is an absolute install path (`/Users/<name>/...`
      // when installed per-user) and the bucketed route below already says
      // which page the window was on, which is the part we can act on.
      const routeContext = rendererRouteContexts.get(window.webContents);
      return routeContext ? { desktopRoute: routeContext } : {};
    },
    persistBreadcrumb: is.dev
      ? undefined
      : (payload) =>
          writeFreezeBreadcrumb(freezeBreadcrumbPath(), {
            ownerId: `issue:${window.id}`,
            kind: payload.kind,
            context: payload.context,
            ts: Date.now(),
            version: getAppVersion(),
          }),
    clearBreadcrumb: is.dev
      ? undefined
      : () =>
          clearFreezeBreadcrumb(freezeBreadcrumbPath(), `issue:${window.id}`),
    log: devLog,
  });

  installContextMenu(window.webContents);
  loadRenderer(window);
}

// --- Dev / production isolation -------------------------------------------
// Give dev mode a separate app name and userData path so it gets its own
// single-instance lock file and doesn't conflict with the packaged production
// app. Must run BEFORE requestSingleInstanceLock() because the lock location
// is derived from the userData path. (Same approach VS Code uses for
// Stable / Insiders coexistence.)

// DESKTOP_APP_SUFFIX lets parallel worktrees run dev Electron side-by-side
// without fighting for the shared single-instance lock. The suffix is
// appended to the app name + userData path, so each worktree gets its own
// lock file. Default (no env var) keeps behavior unchanged — the common
// single-worktree case still lands at "Multica Canary".
const DEV_APP_NAME = process.env.DESKTOP_APP_SUFFIX
  ? `Multica Canary ${process.env.DESKTOP_APP_SUFFIX}`
  : "Multica Canary";

if (is.dev) {
  app.setName(DEV_APP_NAME);
  app.setPath("userData", join(app.getPath("appData"), DEV_APP_NAME));
} else {
  // Pin the production app name in code. Electron's Linux WM_CLASS is set
  // from app.getName() when the first BrowserWindow is realized; the
  // packaged ASAR's package.json `productName` already steers app.getName()
  // to "Multica", but anchoring it here makes WM_CLASS ↔ StartupWMClass
  // (declared in electron-builder.yml) survive a regression in
  // productName / the build pipeline. Must run before requestSingleInstanceLock().
  app.setName("Multica");
}

// --- Protocol registration -----------------------------------------------

if (process.defaultApp) {
  // In dev, register with the path to the electron binary + app path
  app.setAsDefaultProtocolClient(PROTOCOL, process.execPath, [
    app.getAppPath(),
  ]);
} else {
  app.setAsDefaultProtocolClient(PROTOCOL);
}

// --- Single instance lock ------------------------------------------------

const gotTheLock = app.requestSingleInstanceLock();

if (!gotTheLock) {
  app.quit();
} else {
  // Register before `ready`: macOS can deliver a cold-start URL while runtime
  // config is still loading. handleDeepLink queues the payload until both the
  // main window and its matching React listener exist.
  app.on("open-url", (event, url) => {
    event.preventDefault();
    handleDeepLink(url);
  });

  // Windows/Linux: second instance passes deep link via argv
  app.on("second-instance", (_event, argv) => {
    const window = ensureMainWindow();
    if (window) focusWindow(window);

    // On Windows the deep link URL is the last argv entry
    const deepLinkUrl = argv.find((arg) => arg.startsWith(`${PROTOCOL}://`));
    if (deepLinkUrl) handleDeepLink(deepLinkUrl);
  });

  // Windows/Linux cold-start deep links are safe to parse now. Delivery is
  // queued because desktopInitialized remains false until runtime config and
  // IPC handlers are ready.
  const coldStartDeepLink = process.argv.find((arg) =>
    arg.startsWith(`${PROTOCOL}://`),
  );
  if (coldStartDeepLink) handleDeepLink(coldStartDeepLink);

  // scripts/dev-env.sh starts a managed dev Desktop signed in by handing it
  // the token a browser login would deliver. An environment variable rather
  // than argv keeps the token out of other users' `ps`; it is removed before
  // any child process (the daemon, agent CLIs) can inherit it. Packaged builds
  // never read it.
  const devAuthToken = is.dev ? process.env.MULTICA_DEV_AUTH_TOKEN : undefined;
  delete process.env.MULTICA_DEV_AUTH_TOKEN;
  if (devAuthToken) dispatchToMainRenderer("auth:token", devAuthToken);

  app.whenReady().then(async () => {
    const viteEnv = import.meta.env as ImportMetaEnv & {
      readonly VITE_API_URL?: string;
      readonly VITE_WS_URL?: string;
      readonly VITE_APP_URL?: string;
      readonly VITE_DEV_TOOLBAR?: string;
    };

    runtimeConfigResult = await loadRuntimeConfig({
      isDev: is.dev,
      // electron-vite exposes VITE_* on import.meta.env for the main process;
      // keep dev URL overrides on the same source the renderer used before
      // runtime config moved endpoint resolution into main/preload.
      env: {
        apiUrl: viteEnv.VITE_API_URL,
        wsUrl: viteEnv.VITE_WS_URL,
        appUrl: viteEnv.VITE_APP_URL,
      },
    });

    electronApp.setAppUserModelId(
      is.dev ? "ai.multica.desktop.dev" : "ai.multica.desktop",
    );

    // macOS: replace the default Electron dock icon with the bundled logo
    // so the Canary dev build is visually distinct from a stock Electron
    // run. `app.dock` is macOS-only — guard the call.
    if (is.dev && process.platform === "darwin" && app.dock) {
      const icon = nativeImage.createFromPath(BUNDLED_ICON_PATH);
      if (!icon.isEmpty()) app.dock.setIcon(icon);
    }

    app.on("browser-window-created", (_, window) => {
      optimizer.watchWindowShortcuts(window);
    });

    // IPC: open URL in default browser (used by renderer for Google login).
    // All scheme-allowlist enforcement lives in openExternalSafely — this
    // is the single audit point for renderer-controlled URLs reaching the
    // OS shell under the app's intentional webSecurity: false configuration
    // (the renderer itself runs sandboxed).
    ipcMain.handle("shell:openExternal", (_event, url: string) => {
      return openExternalSafely(url);
    });

    // IPC: initiate browser-based sign-in with a one-time CSRF nonce owned by
    // the main process. The callback deep link is accepted only if it returns
    // this exact nonce while the login is pending.
    ipcMain.handle("auth:start-browser-login", () => {
      if (!runtimeConfigResult.ok) {
        return { ok: false, reason: "no_runtime_config" } as const;
      }
      const { url } = pendingDesktopAuth.beginLogin(
        runtimeConfigResult.config.appUrl,
      );
      void openExternalSafely(url);
      return { ok: true } as const;
    });

    // Renderer requests its own window close (e.g. Cmd+W on the last main
    // tab, or Cmd+W anywhere in a dedicated issue window).
    ipcMain.on("window:close", (event) => {
      BrowserWindow.fromWebContents(event.sender)?.close();
    });

    ipcMain.handle("window:open-issue", (event, request: unknown) => {
      if (!BrowserWindow.fromWebContents(event.sender)) {
        return { ok: false, reason: "invalid_request" } as const;
      }
      const context = parseIssueWindowRequest(request);
      if (!context) {
        return { ok: false, reason: "invalid_request" } as const;
      }
      createIssueWindow(context);
      return { ok: true } as const;
    });

    ipcMain.handle("file:download-url", (event, url: string) => {
      const sourceWindow = BrowserWindow.fromWebContents(event.sender);
      if (!sourceWindow) {
        console.warn("[download] ignored file:download-url — source window torn down");
        return;
      }
      downloadURLSafely(sourceWindow, url);
    });

    // Sync IPC: app version + normalized OS for preload. Sync (not invoke) so
    // preload can attach the values to `desktopAPI.appInfo` before any renderer
    // code reads them, ensuring the very first HTTP request from the renderer
    // already carries X-Client-Version and X-Client-OS.
    ipcMain.on("app:get-info", (event) => {
      const p = process.platform;
      const os = p === "darwin" ? "macos" : p === "win32" ? "windows" : p === "linux" ? "linux" : "unknown";
      event.returnValue = { version: getAppVersion(), os };
    });

    // Sync IPC: read + clear any freeze/crash breadcrumb left by a previous
    // session. The renderer flushes it to telemetry on boot (it couldn't be
    // reported when it happened — the renderer was hung or gone). Read-and-
    // clear so a failure reports exactly once.
    ipcMain.on("freeze:get-last", (event) => {
      event.returnValue = readFreezeBreadcrumb(freezeBreadcrumbPath());
    });

    // The renderer got its breadcrumb event to posthog — retire that exact
    // payload. A newer failure recorded since the read keeps its own ts and
    // survives to be reported on the next boot.
    ipcMain.on("freeze:ack", (event, ts: unknown) => {
      if (!BrowserWindow.fromWebContents(event.sender)) return;
      if (typeof ts !== "number" || !Number.isFinite(ts)) return;
      ackFreezeBreadcrumb(freezeBreadcrumbPath(), ts);
    });

    // Sync IPC: preload exposes the validated runtime config before renderer
    // boot. If desktop.json exists but is invalid, renderer receives the
    // blocking error and must not silently fall back to the cloud defaults.
    ipcMain.on("runtime-config:get", (event) => {
      event.returnValue = runtimeConfigResult;
    });

    const devToolbarToggle = installDevToolbarToggle({
      enabled: is.dev && Boolean(viteEnv.VITE_DEV_TOOLBAR),
      preferencesPath: devToolbarPreferencesPath(app.getPath("userData")),
      attachToMenu: false,
    });

    ipcMain.on(RENDERER_ROUTE_CONTEXT_CHANNEL, (event, context: unknown) => {
      if (!BrowserWindow.fromWebContents(event.sender)) return;
      const sanitized = sanitizeRendererRouteContext(context);
      if (!sanitized) return;
      rendererRouteContexts.set(event.sender, sanitized);
    });

    // Preload announces each listener only after it has been installed by a
    // main renderer. Ignore issue-window senders so they can never drain a
    // payload intended for a tabbed application window.
    ipcMain.on(
      MAIN_RENDERER_CHANNEL_STATE_CHANNEL,
      (event, state: unknown) => {
        const window = BrowserWindow.fromWebContents(event.sender);
        if (!window || !mainWindows.has(window)) return;
        const parsed = parseMainRendererChannelState(state);
        if (!parsed) return;
        mainRendererMessages.setReady(window, parsed.channel, parsed.ready);
      },
    );

    // Each main window reports the workspace it shows, so routing by
    // workspace and the restored session follow in-window switches.
    ipcMain.on(WINDOW_WORKSPACE_REPORT_CHANNEL, (event, value: unknown) => {
      const window = BrowserWindow.fromWebContents(event.sender);
      if (!window || !mainWindows.has(window)) return;
      const workspaceSlug = value === null ? null : parseWorkspaceSlug(value);
      if (value !== null && !workspaceSlug) return;
      if (mainWindows.setWorkspace(window, workspaceSlug)) {
        scheduleWindowSessionSave();
      }
    });

    // Sync IPC: the renderer reads this while deciding where a workspace
    // link goes, inside a click handler, so it must answer synchronously.
    ipcMain.on(OTHER_WINDOW_WORKSPACES_CHANNEL, (event) => {
      const window = BrowserWindow.fromWebContents(event.sender);
      event.returnValue =
        window && mainWindows.has(window)
          ? mainWindows.otherWorkspaces(window)
          : [];
    });

    // Sync IPC: returns whether another main window took the request, so
    // the caller only falls back to switching its own workspace when not.
    // Assigning returnValue sends the reply, so it is assigned exactly once.
    ipcMain.on(FOCUS_WORKSPACE_WINDOW_CHANNEL, (event, request: unknown) => {
      event.returnValue = handOffToWorkspaceWindow(
        BrowserWindow.fromWebContents(event.sender),
        request,
      );
    });

    // A workspace lives in at most one window: focus the window that already
    // shows it, else open a new one cascaded from the requesting window.
    ipcMain.handle(OPEN_WORKSPACE_WINDOW_CHANNEL, (event, value: unknown) => {
      const source = BrowserWindow.fromWebContents(event.sender);
      const workspaceSlug = parseWorkspaceSlug(value);
      if (!source || !mainWindows.has(source) || !workspaceSlug) {
        return { ok: false } as const;
      }
      const existing = mainWindows.findByWorkspace(workspaceSlug);
      if (existing) {
        focusWindow(existing);
        return { ok: true } as const;
      }
      const bounds = source.getNormalBounds();
      createMainWindow({
        x: bounds.x + 28,
        y: bounds.y + 28,
        width: bounds.width,
        height: bounds.height,
        workspaceSlug,
      });
      return { ok: true } as const;
    });

    // Account identity is the only cross-renderer auth signal. Main remains
    // authoritative and closes windows instead of copying credentials.
    ipcMain.on(AUTH_SESSION_STATE_CHANNEL, (event, value: unknown) => {
      const sourceWindow = BrowserWindow.fromWebContents(event.sender);
      const userId = parseAuthSessionUserId(value);
      if (!sourceWindow || userId === undefined) return;

      if (mainWindows.has(sourceWindow)) {
        const accountInvalidated = authSessionCoordinator.reportMain(
          sourceWindow,
          userId,
        );
        if (accountInvalidated) {
          authSessionGeneration += 1;
          mainRendererMessages.clear("inbox:open");
          mainRendererMessages.clear(APP_MENU_COMMAND_CHANNEL);
        }
        return;
      }
      if (issueWindows.has(sourceWindow)) {
        authSessionCoordinator.reportIssue(sourceWindow, userId);
      }
    });

    // IPC: toggle immersive mode for full-screen overlays. macOS hides the
    // traffic lights so overlays (e.g. create-workspace) can place UI in the
    // top-left corner without fighting the native controls' hit-test.
    // Windows cannot hide its caption buttons; overlays pad around them, and
    // the glyphs switch to light so they stay visible on the dark overlay.
    ipcMain.handle("window:setImmersive", (event, immersive: boolean) => {
      const window = BrowserWindow.fromWebContents(event.sender);
      if (!window || window.isDestroyed()) return;
      if (process.platform === "darwin") {
        window.setWindowButtonVisibility(!immersive);
        return;
      }
      if (process.platform === "win32") {
        if (immersive) immersiveWindows.add(window);
        else immersiveWindows.delete(window);
        applyWindowsTitleBarOverlay(
          window,
          issueWindows.has(window) ? "issue" : "main",
          isWindowDark(),
        );
      }
    });

    ipcMain.handle("window:foreground", (event) =>
      windowForeground(BrowserWindow.fromWebContents(event.sender)),
    );

    // Sync IPC: lets the renderer know on initial mount whether this window is
    // already in native fullscreen (e.g. restored from window-state.json or
    // reloaded while fullscreen) so traffic-light clearance matches frame 0.
    ipcMain.on(WINDOW_FULLSCREEN_GET_CHANNEL, (event) => {
      const window = BrowserWindow.fromWebContents(event.sender);
      event.returnValue =
        window && !window.isDestroyed() ? window.isFullScreen() : false;
    });

    // Persist the renderer's theme preference so cold launches, new workspace
    // windows, and pop-out issue windows start with the matching native
    // BrowserWindow background before the first paint.
    currentThemeMode = loadThemeMode(themePreferencesFile());
    nativeTheme.themeSource = currentThemeMode;

    ipcMain.on(WINDOW_THEME_SET_CHANNEL, (_event, rawMode: unknown) => {
      const mode = parseThemeMode(rawMode);
      if (!mode) return;
      if (mode !== currentThemeMode) {
        currentThemeMode = mode;
        saveThemeMode(themePreferencesFile(), mode);
      }
      if (nativeTheme.themeSource !== mode) {
        nativeTheme.themeSource = mode;
      }
      syncWindowChromeTheme();
    });

    ipcMain.on(TRAY_ACTIVE_TASKS_REPORT_CHANNEL, (event, rawTasks: unknown) => {
      const window = BrowserWindow.fromWebContents(event.sender);
      if (!window || !mainWindows.has(window)) return;
      const tasks = sanitizeTrayActiveTasks(rawTasks);
      if (!tasks) return;
      daemonTrayController?.setActiveTasksForWindow(window.id, tasks);
    });

    nativeTheme.on("updated", syncWindowChromeTheme);

    // Main owns foreground detection and item-level dedupe. Every renderer
    // has its own WebSocket and `document.hasFocus()` only describes that one
    // window, so renderer-only gating can emit N duplicate system banners.
    ipcMain.on("notification:show", (event, value: unknown) => {
      const sourceWindow = BrowserWindow.fromWebContents(event.sender);
      if (!sourceWindow) return;
      if (mainWindows.has(sourceWindow)) {
        if (!authSessionCoordinator.hasActiveMainSession(sourceWindow)) return;
      } else if (
        !issueWindows.has(sourceWindow) ||
        !authSessionCoordinator.isCurrentIssueSession(sourceWindow)
      ) {
        return;
      }

      const payload = parseNativeNotificationPayload(value);
      if (!payload || !Notification.isSupported()) return;
      const anyWindowFocused = BrowserWindow.getAllWindows().some(windowForeground);
      if (!notificationGate.shouldShow(payload.itemId, anyWindowFocused)) {
        return;
      }

      const notification = new Notification({
        title: payload.title,
        body: payload.body,
      });
      const notificationSessionGeneration = authSessionGeneration;
      notification.on("click", () => {
        // A banner emitted for user A must not navigate after the main window
        // logs out or switches to user B.
        if (notificationSessionGeneration !== authSessionGeneration) return;
        // Prefer the window that shows the item's workspace. Recreate a main
        // window when an issue-only window outlived them all, then wait for
        // the inbox listener before delivering the navigation.
        dispatchToMainRenderer(
          "inbox:open",
          {
            slug: payload.slug,
            itemId: payload.itemId,
            ...(payload.chatSessionId
              ? { chatSessionId: payload.chatSessionId }
              : { issueKey: payload.issueKey }),
          },
          mainWindows.findByWorkspace(payload.slug),
        );
      });
      notification.on("failed", (_event, error) => {
        console.warn("Native notification delivery failed:", error);
      });
      notification.on("show", () => console.info("Native notification displayed"));
      notification.show();
    });

    // IPC: update the dock / taskbar unread badge. Values above 99 render as
    // "99+". macOS is the primary target (user-visible dock badge); Linux
    // Unity launchers also respect `setBadgeCount`. Windows' taskbar overlay
    // needs a pre-rendered PNG and is deferred — the OS notification + the
    // in-app inbox sidebar cover the core UX there for now. Each main window
    // counts its own workspace's unread items; the badge shows the total.
    ipcMain.on("badge:set", (event, rawCount: unknown) => {
      const window = BrowserWindow.fromWebContents(event.sender);
      if (!window || !mainWindows.has(window)) return;
      const count =
        typeof rawCount === "number" && Number.isFinite(rawCount)
          ? Math.max(0, Math.floor(rawCount))
          : 0;
      unreadBadgeCounts.set(window, count);
      applyUnreadBadge();
    });

    ipcMain.on("locale:set", (_event, rawLocale: unknown) => {
      setAppDialogLocale(typeof rawLocale === "string" ? rawLocale : null);
      const effective = getEffectiveLocale();
      appMenuController?.setLocale(effective);
      daemonTrayController?.setLocale(effective);
    });

    desktopInitialized = true;
    for (const saved of loadWindowSession(windowStateFile())) {
      createMainWindow(saved);
    }

    const dispatchAppMenuCommand = (command: AppMenuCommand) => {
      const focused = BrowserWindow.getFocusedWindow();
      dispatchToMainRenderer(
        APP_MENU_COMMAND_CHANNEL,
        command,
        focused ? mainWindowFor(focused) : null,
      );
    };

    const openTaskFromTray = (task: TrayActiveTaskSummary) => {
      if (!task.path || !task.workspaceSlug) {
        focusOrCreateMainWindow();
        return;
      }
      const target = mainWindows.findByWorkspace(task.workspaceSlug);
      dispatchToMainRenderer(
        WORKSPACE_OPEN_PATH_CHANNEL,
        { path: task.path, navigate: true },
        target,
      );
      const win = target ?? mainWindows.mostRecent();
      if (win && !win.isDestroyed()) focusWindow(win);
    };

    const focusOrCreateMainWindow = () => {
      const win = ensureMainWindow();
      if (win) focusWindow(win);
    };

    const openNewWorkspaceWindow = (source: BrowserWindow | null = null) => {
      // When no main window exists yet (e.g. macOS after closing all windows),
      // creating the first window already fulfills the request — dispatching
      // `NEW_WINDOW_SHORTCUT_CHANNEL` on top of `ensureMainWindow()` would open
      // two windows back-to-back.
      if (mainWindows.size === 0) {
        focusOrCreateMainWindow();
        return;
      }
      dispatchToMainRenderer(NEW_WINDOW_SHORTCUT_CHANNEL, null, source);
    };

    // Register first so the update quit gate can block daemon autoStop.
    const updaterController = setupAutoUpdater(() => mainWindows.all(), {
      // Windows only (the updater ignores it elsewhere): stop the bundled
      // daemon before the installer runs so multica.exe is replaced. #8823
      daemonGate: {
        prepare: prepareDaemonForUpdateInstall,
        resumeAfterAbortedInstall: resumeDaemonAfterAbortedUpdateInstall,
        confirmInstallWhileBusy: createElectronBusyInstallPrompt((options) => {
          const parent = mainWindows.mostRecent();
          return parent && !parent.isDestroyed()
            ? dialog.showMessageBox(parent, options)
            : dialog.showMessageBox(options);
        }, getEffectiveLocale),
      },
      onDownloadStateChange: (state) => {
        appMenuController?.setUpdateState(state);
        daemonTrayController?.setUpdateState(state);
      },
    });
    const daemonController = setupDaemonManager(
      () => mainWindows.mostRecent(),
      () => mainWindows.all(),
      {
        onStatusChange: (status) => {
          daemonTrayController?.setStatus(status);
        },
        onPrefsChange: (prefs) => {
          daemonTrayController?.setShowTaskCount(Boolean(prefs.showTrayTaskCount));
        },
      },
    );

    const handleCheckForUpdates = () => {
      dispatchAppMenuCommand("open-updates-settings");
      void updaterController.checkForUpdates();
    };
    const handleInstallUpdate = () => {
      void updaterController.installUpdate();
    };
    const handleZoom = (action: "in" | "out" | "reset") => {
      const target = BrowserWindow.getFocusedWindow() ?? mainWindows.mostRecent();
      if (!target || target.isDestroyed()) return;
      const wc = target.webContents;
      if (action === "reset") {
        wc.setZoomLevel(0);
      } else if (action === "in") {
        wc.setZoomLevel(Math.min(wc.getZoomLevel() + 0.5, 4.5));
      } else {
        wc.setZoomLevel(Math.max(wc.getZoomLevel() - 0.5, -3));
      }
    };

    appMenuController = setupApplicationMenu({
      appName: app.getName(),
      initialLocale: getEffectiveLocale(),
      isDev: is.dev,
      devToolbar: devToolbarToggle.enabled
        ? {
            visible: devToolbarToggle.isVisible(),
            onToggle: (visible) => {
              devToolbarToggle.setVisible(visible);
              appMenuController?.setDevToolbarVisible(visible);
            },
          }
        : undefined,
      onCommand: dispatchAppMenuCommand,
      onOpenSettings: () => {
        const focused = BrowserWindow.getFocusedWindow();
        dispatchToMainRenderer(
          "settings:open",
          null,
          focused ? mainWindowFor(focused) : null,
        );
      },
      onNewWindow: () => {
        const focused = BrowserWindow.getFocusedWindow();
        openNewWorkspaceWindow(focused ? mainWindowFor(focused) : null);
      },
      onCloseTab: () => {
        const focused = BrowserWindow.getFocusedWindow();
        if (focused && !focused.isDestroyed()) {
          focused.webContents.send("tab:close-active");
        }
      },
      onZoom: handleZoom,
      onCheckForUpdates: handleCheckForUpdates,
      onInstallUpdate: handleInstallUpdate,
      onOpenDocs: () => {
        void openExternalSafely("https://multica.ai/docs");
      },
      onReportIssue: () => {
        void openExternalSafely("https://github.com/multica-ai/multica/issues");
      },
    });

    const focusAndDispatchAppMenuCommand = (command: AppMenuCommand) => {
      const win = ensureMainWindow();
      if (win) focusWindow(win);
      dispatchToMainRenderer(APP_MENU_COMMAND_CHANNEL, command, win);
    };

    let trayCancelRequestSeq = 0;
    const pendingTrayCancels = new Map<
      string,
      { resolve: (ok: boolean) => void; timer: ReturnType<typeof setTimeout> }
    >();
    const settleTrayCancel = (requestId: string, ok: boolean) => {
      const entry = pendingTrayCancels.get(requestId);
      if (!entry) return;
      pendingTrayCancels.delete(requestId);
      clearTimeout(entry.timer);
      entry.resolve(ok);
      if (ok) {
        void daemonController.getStatus().then((status) => {
          daemonTrayController?.setStatus(status);
        });
      }
    };

    ipcMain.on(TRAY_CANCEL_TASK_RESULT_CHANNEL, (_event, raw: unknown) => {
      if (!raw || typeof raw !== "object") return;
      const obj = raw as Record<string, unknown>;
      if (typeof obj.requestId !== "string") return;
      settleTrayCancel(obj.requestId, obj.ok === true);
    });

    const stopTaskFromTray = (
      taskId: string,
      workspaceSlug?: string,
    ): Promise<boolean> => {
      const target =
        (workspaceSlug ? mainWindows.findByWorkspace(workspaceSlug) : null) ??
        mainWindows.mostRecent();
      if (!target || target.isDestroyed()) return Promise.resolve(false);
      const requestId = `tray-cancel-${++trayCancelRequestSeq}`;
      return new Promise<boolean>((resolve) => {
        const timer = setTimeout(() => settleTrayCancel(requestId, false), 10_000);
        pendingTrayCancels.set(requestId, { resolve, timer });
        mainRendererMessages.enqueue(target, TRAY_CANCEL_TASK_CHANNEL, {
          requestId,
          taskId,
          ...(workspaceSlug ? { workspaceSlug } : {}),
        });
      });
    };

    // Custom menu bar Popover is macOS-only: Linux AppIndicator requires a
    // native `setContextMenu` (click/right-click events are unsupported), and
    // Windows/Linux keep their native focus-on-click + clean window-all-closed
    // quit lifecycle without a hidden popover window holding the process alive.
    const enableTrayPopover = process.platform === "darwin";

    if (enableTrayPopover) {
      trayPopoverController = createTrayPopoverWindowController({
        preloadPath: join(__dirname, "../preload/index.js"),
        getSystemLocale,
        getState: () =>
          daemonTrayController?.getPopoverState() ?? {
            appName: app.getName(),
            locale: getEffectiveLocale(),
            isDark: isSystemTrayDark(),
            status: { state: "installing_cli" },
            activeCount: 0,
            activeTasks: [],
            recentTasks: [],
            unreadInboxCount: 0,
            updateState: { status: "idle" },
            canStopTask: mainWindows.size > 0,
          },
        loadContent: (win) => loadRenderer(win),
      });

      ipcMain.handle(TRAY_POPOVER_GET_STATE_CHANNEL, () =>
        daemonTrayController?.getPopoverState(),
      );
      ipcMain.on(TRAY_POPOVER_RESIZE_CHANNEL, (_event, height: unknown) => {
        if (typeof height === "number") {
          trayPopoverController?.resize(height);
        }
      });
      ipcMain.on(TRAY_POPOVER_HIDE_CHANNEL, () => {
        trayPopoverController?.hide();
      });
      ipcMain.handle(
        TRAY_POPOVER_ACTION_CHANNEL,
        async (_event, rawAction: unknown): Promise<boolean | void> => {
          if (!rawAction || typeof rawAction !== "object") return;
          const action = rawAction as TrayPopoverAction;
          switch (action.type) {
            case "focus-app":
              trayPopoverController?.hide();
              focusOrCreateMainWindow();
              return;
            case "open-task":
              trayPopoverController?.hide();
              if (action.task) openTaskFromTray(action.task);
              return;
            case "stop-task":
              if (typeof action.taskId === "string" && action.taskId.trim()) {
                return stopTaskFromTray(action.taskId.trim(), action.workspaceSlug);
              }
              return false;
            case "new-issue":
              trayPopoverController?.hide();
              focusAndDispatchAppMenuCommand("new-issue");
              return;
            case "open-inbox":
              trayPopoverController?.hide();
              focusAndDispatchAppMenuCommand("go-inbox");
              return;
            case "open-daemon-settings":
              trayPopoverController?.hide();
              focusAndDispatchAppMenuCommand("open-daemon-panel");
              return;
            case "open-daemon-logs":
              trayPopoverController?.hide();
              focusAndDispatchAppMenuCommand("open-daemon-logs");
              return;
            case "new-workspace-window":
              trayPopoverController?.hide();
              openNewWorkspaceWindow(null);
              return;
            case "start-daemon":
              void daemonController.start();
              return;
            case "restart-daemon":
              void daemonController.restart();
              return;
            case "stop-daemon":
              void daemonController.stop();
              return;
            case "check-for-updates":
              trayPopoverController?.hide();
              handleCheckForUpdates();
              return;
            case "install-update":
              trayPopoverController?.hide();
              handleInstallUpdate();
              return;
            case "quit":
              trayPopoverController?.hide();
              app.quit();
              return;
          }
        },
      );
    }

    daemonTrayController = setupDaemonTray({
      appName: app.getName(),
      initialLocale: getEffectiveLocale(),
      initialIsDark: isSystemTrayDark(),
      initialShowTaskCount: false,
      onFocusApp: focusOrCreateMainWindow,
      onOpenTask: openTaskFromTray,
      onOpenDaemonMonitor: () => focusAndDispatchAppMenuCommand("open-daemon-logs"),
      onNewWorkspaceWindow: () => openNewWorkspaceWindow(null),
      onStartDaemon: () => {
        void daemonController.start();
      },
      onRestartDaemon: () => {
        void daemonController.restart();
      },
      onStopDaemon: () => {
        void daemonController.stop();
      },
      onCheckForUpdates: handleCheckForUpdates,
      onInstallUpdate: handleInstallUpdate,
      onQuit: () => app.quit(),
      ...(enableTrayPopover
        ? {
            onTogglePopover: (bounds) => trayPopoverController?.toggle(bounds),
            onHidePopover: () => trayPopoverController?.hide(),
            onStateChange: (state) => trayPopoverController?.pushState(state),
          }
        : {}),
    });
    daemonTrayController.setCanStopTask(mainWindows.size > 0);
    applyUnreadBadge();
    void daemonController.getPrefs().then((prefs) => {
      daemonTrayController?.setShowTaskCount(Boolean(prefs.showTrayTaskCount));
    });
    void daemonController.getStatus().then((status) => {
      daemonTrayController?.setStatus(status);
    });

    setupLocalDirectory(() => mainWindows.mostRecent());
    setupThemeFolder();
    setupVoiceInput();

    // Registered after the updater and daemon gates, so a quit they hold
    // (busy daemon, pending install) leaves the session writable; only the
    // quit that actually proceeds freezes it.
    app.on("before-quit", (event) => {
      if (event.defaultPrevented) return;
      freezeWindowSession();
    });
    app.on("will-quit", () => {
      for (const [reqId] of pendingTrayCancels) {
        settleTrayCancel(reqId, false);
      }
      trayPopoverController?.destroy();
      trayPopoverController = null;
      daemonTrayController?.destroy();
      daemonTrayController = null;
    });
    // macOS quitAndInstall closes every window before before-quit fires.
    if (process.platform === "darwin") {
      nativeAutoUpdater.on("before-quit-for-update", freezeWindowSession);
    }

    app.on("activate", () => {
      const window = ensureMainWindow();
      if (window) focusWindow(window);
    });
  });
}

app.on("window-all-closed", () => {
  if (process.platform !== "darwin") app.quit();
});

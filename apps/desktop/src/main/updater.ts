import { autoUpdater, type UpdateDownloadedEvent } from "electron-updater";
import { app, BrowserWindow, type MessageBoxOptions, ipcMain } from "electron";
import type {
  ManualUpdateCheckResult,
  UpdatePromptState,
  UpdaterDownloadState,
  UpdaterPreferences,
} from "../shared/updater-types";
import {
  DEFAULT_UPDATER_PREFERENCES,
  loadUpdaterPreferences,
  saveUpdaterPreferences,
  updaterPreferencesPath,
} from "./updater-preferences";
import type { DaemonInstallPrep } from "./update-install-gate";
import { classifyUpdaterError } from "./updater-errors";
import { type DialogLocale, resolveDialogLocale } from "./dialog-locale";
import { createWindowsSessionEndMonitor } from "./windows-session-end";

// Silent background updates: electron-updater downloads on its own as soon
// as `update-available` fires; we only surface UI when the package is fully
// downloaded and ready to install on next quit.
autoUpdater.autoDownload = true;
autoUpdater.autoInstallOnAppQuit = true;

// Windows arm64 ships its own update metadata channel because
// electron-builder's `latest.yml` is not arch-suffixed on Windows — both
// arches would otherwise collide on the same file in the GitHub Release.
// See scripts/package.mjs (builderArgsForTarget) for the publish-side half
// of this pact. Pin the channel here so arm64 clients fetch
// `latest-arm64.yml` instead of the x64 metadata.
if (process.platform === "win32" && process.arch === "arm64") {
  autoUpdater.channel = "latest-arm64";
  autoUpdater.allowDowngrade = false;
}

interface ChannelConfigurableUpdater {
  channel: string | null;
  allowDowngrade: boolean;
}

export function configureMacX64UpdateChannel(
  updater: ChannelConfigurableUpdater,
  platform: NodeJS.Platform = process.platform,
  arch: string = process.arch,
): void {
  if (platform !== "darwin" || arch !== "x64") return;

  // AppUpdater.channel enables allowDowngrade as a side effect. This channel
  // isolates a CPU architecture, not a release train, so preserve normal
  // monotonic version behavior after selecting the architecture feed.
  updater.channel = "latest-x64";
  updater.allowDowngrade = false;
}

// electron-builder does not architecture-suffix macOS update metadata.
// package.mjs publishes macOS x64 as `latest-x64-mac.yml`; the established
// arm64 feed and runtime path remain unchanged.
configureMacX64UpdateChannel(autoUpdater);

const STARTUP_CHECK_DELAY_MS = 5_000;
const PERIODIC_CHECK_INTERVAL_MS = 60 * 60 * 1000; // 1 hour
// quitAndInstall only quits once the installer has been spawned. If the app is
// still running this long afterwards, the install bailed and the daemon we
// stopped for it must be brought back.
const INSTALL_QUIT_WATCHDOG_MS = 10_000;

// Injected so the updater does not own the daemon manager's state.
export interface UpdaterDaemonGate {
  prepare: (options: {
    interruptActiveTasks: boolean;
  }) => Promise<DaemonInstallPrep>;
  resumeAfterAbortedInstall: () => void;
  confirmInstallWhileBusy: (activeTasks: number) => Promise<boolean>;
}

export interface SetupAutoUpdaterOptions {
  daemonGate?: UpdaterDaemonGate;
  platform?: NodeJS.Platform;
  onDownloadStateChange?: (state: UpdaterDownloadState) => void;
  getPreferredPromptWindow?: () => BrowserWindow | null;
}

export interface AutoUpdaterController {
  isSessionEnding: () => boolean;
  quitUpdate: () => "manual" | "automatic" | undefined;
  quitAfterConfirmation: (install: boolean) => void;
  checkForUpdates: () => Promise<ManualUpdateCheckResult>;
  installUpdate: () => Promise<void>;
  getDownloadState: () => UpdaterDownloadState;
}

const BUSY_INSTALL_COPY: Record<
  DialogLocale,
  {
    title: string;
    installNow: string;
    cancel: string;
    message: (count: number) => string;
    detail: string;
  }
> = {
  en: {
    title: "Install update",
    installNow: "Install now",
    cancel: "Cancel",
    message: (count) =>
      `${count} ${count === 1 ? "run is" : "runs are"} active on this device.`,
    detail: "Installing now stops the daemon and interrupts active runs.",
  },
  "zh-Hans": {
    title: "安装更新",
    installNow: "立即安装",
    cancel: "取消",
    message: (count) => `此设备上有 ${count} 次运行尚未结束。`,
    detail: "立即安装会停止守护进程并中断这些运行。",
  },
  "zh-Hant": {
    title: "安裝更新",
    installNow: "立即安裝",
    cancel: "取消",
    message: (count) => `此裝置上有 ${count} 次執行尚未結束。`,
    detail: "立即安裝會停止守護進程並中斷這些執行。",
  },
  ja: {
    title: "アップデートをインストール",
    installNow: "今すぐインストール",
    cancel: "キャンセル",
    message: (count) => `このデバイスで ${count} 件の実行が進行中です。`,
    detail: "今すぐインストールするとデーモンが停止し、実行中の処理が中断されます。",
  },
  ko: {
    title: "업데이트 설치",
    installNow: "지금 설치",
    cancel: "취소",
    message: (count) => `이 기기에서 ${count}개의 실행이 진행 중입니다.`,
    detail: "지금 설치하면 데몬이 중지되고 진행 중인 실행이 중단됩니다.",
  },
  fr: {
    title: "Installer la mise à jour",
    installNow: "Installer maintenant",
    cancel: "Annuler",
    message: (count) =>
      count === 1
        ? "1 exécution est en cours sur cet appareil."
        : `${count} exécutions sont en cours sur cet appareil.`,
    detail: "L'installation immédiate arrête le démon et interrompt les exécutions en cours.",
  },
  es: {
    title: "Instalar actualización",
    installNow: "Instalar ahora",
    cancel: "Cancelar",
    message: (count) =>
      count === 1
        ? "Hay 1 ejecución activa en este dispositivo."
        : `Hay ${count} ejecuciones activas en este dispositivo.`,
    detail: "Instalar ahora detiene el daemon e interrumpe las ejecuciones activas.",
  },
  ru: {
    title: "Установить обновление",
    installNow: "Установить сейчас",
    cancel: "Отмена",
    message: (count) => `На этом устройстве активно запусков: ${count}.`,
    detail: "Установка сейчас остановит демон и прервёт активные запуски.",
  },
  "pt-BR": {
    title: "Instalar atualização",
    installNow: "Instalar agora",
    cancel: "Cancelar",
    message: (count) =>
      count === 1
        ? "Há 1 execução ativa neste dispositivo."
        : `Há ${count} execuções ativas neste dispositivo.`,
    detail: "Instalar agora para o daemon e interrompe as execuções ativas.",
  },
};

export function createElectronBusyInstallPrompt(
  showMessageBox: (
    options: MessageBoxOptions,
  ) => Promise<{ response: number }>,
  getPreferredLanguage: () => string = () => "en",
): (activeTasks: number) => Promise<boolean> {
  return async (activeTasks) => {
    const copy = BUSY_INSTALL_COPY[resolveDialogLocale(getPreferredLanguage())];
    const { response } = await showMessageBox({
      type: "question",
      buttons: [copy.installNow, copy.cancel],
      defaultId: 1,
      cancelId: 1,
      title: copy.title,
      message: copy.message(activeTasks),
      detail: copy.detail,
    });
    return response === 0;
  };
}

type RendererChannel =
  | "updater:update-available"
  | "updater:download-progress"
  | "updater:download-state"
  | "updater:update-downloaded"
  | "updater:prompt-state";

function isDestroyedObjectError(err: unknown): boolean {
  return err instanceof Error && err.message.includes("Object has been destroyed");
}

function sendToLiveRenderer(
  win: BrowserWindow | null,
  channel: RendererChannel,
  payload: unknown,
): void {
  if (!win || win.isDestroyed()) return;

  try {
    const { webContents } = win;
    if (webContents.isDestroyed()) return;
    webContents.send(channel, payload);
  } catch (err) {
    if (isDestroyedObjectError(err)) return;
    throw err;
  }
}

export function setupAutoUpdater(
  getMainWindows: () => readonly BrowserWindow[],
  options: SetupAutoUpdaterOptions = {},
): AutoUpdaterController {
  // Every main window mounts the update banner, so each one hears progress.
  const broadcast = (channel: RendererChannel, payload: unknown) => {
    for (const win of getMainWindows()) sendToLiveRenderer(win, channel, payload);
  };
  let downloadState: UpdaterDownloadState = { status: "idle" };
  const setDownloadState = (state: UpdaterDownloadState) => {
    downloadState = state;
    options.onDownloadStateChange?.(state);
    broadcast("updater:download-state", state);
  };
  const reportDownloadFailure = (err: unknown) => {
    if (downloadState.status === "downloading") {
      setDownloadState({ status: "error", reason: classifyUpdaterError(err) });
    }
  };
  // Startup, periodic, and manual checks share one in-flight metadata request.
  let inFlightCheck: ReturnType<typeof autoUpdater.checkForUpdates> | null = null;
  function checkForUpdatesOnce(): ReturnType<typeof autoUpdater.checkForUpdates> {
    if (inFlightCheck) return inFlightCheck;
    const pending = autoUpdater.checkForUpdates().then((result) => {
      // Metadata resolves before the automatic download. Handle rejection even
      // when a provider does not emit an error event for that failure.
      void result?.downloadPromise?.catch((err) => {
        console.error("Failed to download update:", err);
        reportDownloadFailure(err);
      });
      return result;
    }).finally(() => {
      if (inFlightCheck === pending) inFlightCheck = null;
    });
    inFlightCheck = pending;
    return pending;
  }
  const platform = options.platform ?? process.platform;
  // Only Windows locks a running executable against replacement; macOS and
  // Linux keep their existing update path untouched.
  const daemonGate = platform === "win32" ? (options.daemonGate ?? null) : null;
  // electron-updater installs on quit with a hidden installer. It closes every
  // process running from the install directory, so an app reopened meanwhile
  // vanishes without a message, and a failed install is never reported.
  // quitAfterConfirmation runs the visible installer instead. #11040
  if (daemonGate) autoUpdater.autoInstallOnAppQuit = false;
  // Never spawn the Windows NSIS installer while the OS is shutting down,
  // restarting, or logging off: NSIS deletes the old executable before
  // extracting the new one, and Windows kills the installer mid-flight,
  // leaving shortcuts pointing at a missing executable.
  const sessionEndMonitor = createWindowsSessionEndMonitor({
    platform,
    getWindows: getMainWindows,
    onStateChange: (ending) => {
      if (ending) {
        autoUpdater.autoInstallOnAppQuit = false;
      } else if (!daemonGate) {
        autoUpdater.autoInstallOnAppQuit = true;
      }
    },
  });
  const preferencesFilePath = updaterPreferencesPath(app.getPath("userData"));
  let automaticUpdatesEnabled =
    DEFAULT_UPDATER_PREFERENCES.automaticUpdates;
  let dismissedVersion: string | undefined;
  let preferencesWriteChain: Promise<void> = Promise.resolve();
  let startupCheckElapsed = false;
  let startupTimer: ReturnType<typeof setTimeout> | null = null;
  let periodicTimer: ReturnType<typeof setInterval> | null = null;
  const preferencesReady = loadUpdaterPreferences(preferencesFilePath).then(
    (preferences) => {
      automaticUpdatesEnabled = preferences.automaticUpdates;
      dismissedVersion = preferences.dismissedVersion;
      return preferences;
    },
  );

  const currentPreferences = (
    overrides?: Partial<UpdaterPreferences>,
  ): UpdaterPreferences => {
    const automaticUpdates =
      overrides?.automaticUpdates ?? automaticUpdatesEnabled;
    const dismissed =
      overrides && "dismissedVersion" in overrides
        ? overrides.dismissedVersion
        : dismissedVersion;
    return dismissed !== undefined
      ? { automaticUpdates, dismissedVersion: dismissed }
      : { automaticUpdates };
  };

  const persistPreferences = (
    overrides?: Partial<UpdaterPreferences>,
  ): Promise<UpdaterPreferences> => {
    const run = preferencesWriteChain.then(async () => {
      const snapshot = currentPreferences(overrides);
      await saveUpdaterPreferences(preferencesFilePath, snapshot);
      if (overrides?.automaticUpdates !== undefined) {
        automaticUpdatesEnabled = overrides.automaticUpdates;
      }
      return snapshot;
    });
    // Swallow rejection on the internal serialization tail so callers observe
    // disk failures via `run` without leaking an unhandledRejection in Node/Electron.
    preferencesWriteChain = run.then(
      () => undefined,
      () => undefined,
    );
    return run;
  };

  let promptWindow: BrowserWindow | null = null;
  let promptShownVersion: string | null = null;
  const watchedPromptWindows = new WeakSet<BrowserWindow>();

  const isMinimized = (win: BrowserWindow): boolean =>
    typeof win.isMinimized === "function" && win.isMinimized();

  const watchPromptWindow = (win: BrowserWindow): void => {
    if (watchedPromptWindows.has(win) || typeof win.once !== "function") return;
    watchedPromptWindows.add(win);
    win.once("closed", () => {
      if (promptWindow !== win) return;
      promptWindow = null;
      promptShownVersion = null;
      if (
        downloadState.status === "downloaded" &&
        dismissedVersion !== downloadState.version
      ) {
        broadcastPromptState();
      }
    });
  };

  const resolvePromptWindow = (fallback?: BrowserWindow | null): BrowserWindow | null => {
    const live = getMainWindows().filter((win) => !win.isDestroyed());
    // Once a window has actually shown this version, keep ownership pinned to
    // it while it remains alive (even if minimized) so new/reloaded windows do
    // not show a duplicate Stage 1 prompt for the same version.
    if (
      promptWindow &&
      live.includes(promptWindow) &&
      downloadState.status === "downloaded" &&
      promptShownVersion === downloadState.version
    ) {
      return promptWindow;
    }
    const visible = live.filter((win) => !isMinimized(win));
    const candidates = visible.length > 0 ? visible : live;
    if (promptWindow && candidates.includes(promptWindow)) return promptWindow;
    const preferred =
      options.getPreferredPromptWindow?.() ??
      candidates.find((win) => typeof win.isFocused === "function" && win.isFocused()) ??
      null;
    const chosen =
      preferred && candidates.includes(preferred)
        ? preferred
        : fallback && candidates.includes(fallback)
          ? fallback
          : (candidates[0] ?? null);
    promptWindow = chosen;
    if (chosen) watchPromptWindow(chosen);
    return chosen;
  };

  const promptStateForWindow = (win: BrowserWindow | null): UpdatePromptState => {
    if (downloadState.status !== "downloaded") {
      return { version: null, shouldAutoOpen: false, dismissed: false };
    }
    const { version } = downloadState;
    if (dismissedVersion === version) {
      return { version, shouldAutoOpen: false, dismissed: true };
    }
    const target = resolvePromptWindow(win);
    const shouldAutoOpen = target !== null && (win === null || win === target);
    return { version, shouldAutoOpen, dismissed: false };
  };

  const broadcastPromptState = (): void => {
    for (const win of getMainWindows()) {
      sendToLiveRenderer(win, "updater:prompt-state", promptStateForWindow(win));
    }
  };

  // While a downloaded release has not actually been shown yet, let the
  // proactive prompt follow whichever main window the user focuses so switching
  // or minimizing the initial window never strands the update unseen. Once the
  // renderer reports that it actually displayed the card (`mark-prompt-shown`),
  // lock to that window so the same version only prompts once.
  if (typeof app.on === "function") {
    app.on("browser-window-focus", (_event, win: BrowserWindow) => {
      if (!win || win.isDestroyed() || isMinimized(win)) return;
      if (downloadState.status !== "downloaded") return;
      const { version } = downloadState;
      if (dismissedVersion === version || promptShownVersion === version) return;
      const live = getMainWindows().filter((w) => !w.isDestroyed());
      if (!live.includes(win) || promptWindow === win) return;
      promptWindow = win;
      watchPromptWindow(win);
      broadcastPromptState();
    });
  }

  const runAutomaticCheck = (errorMessage: string): void => {
    void preferencesReady
      .then(() => {
        if (!automaticUpdatesEnabled) return;
        return checkForUpdatesOnce();
      })
      .catch((err) => {
        console.error(errorMessage, err);
      });
  };

  // Arm the startup + periodic background checks. Idempotent: an already-armed
  // timer is left in place so re-enabling never stacks duplicate schedules.
  const scheduleBackgroundChecks = (): void => {
    if (startupTimer === null && !startupCheckElapsed) {
      // Initial check shortly after startup so we don't block boot.
      startupTimer = setTimeout(() => {
        startupTimer = null;
        startupCheckElapsed = true;
        runAutomaticCheck("Failed to check for updates:");
      }, STARTUP_CHECK_DELAY_MS);
    }
    if (periodicTimer === null) {
      // Background poll so long-running sessions still pick up new releases
      // without requiring the user to restart the app.
      periodicTimer = setInterval(() => {
        runAutomaticCheck("Periodic update check failed:");
      }, PERIODIC_CHECK_INTERVAL_MS);
    }
  };

  // Tear down the scheduled checks outright when automatic updates are turned
  // off. Relying only on an in-callback preference guard leaves the timers
  // running and lets a tick that races the preference flip still fire a check;
  // clearing them makes "disabled" mean no future background work, full stop.
  const cancelBackgroundChecks = (): void => {
    if (startupTimer !== null) {
      clearTimeout(startupTimer);
      startupTimer = null;
    }
    if (periodicTimer !== null) {
      clearInterval(periodicTimer);
      periodicTimer = null;
    }
  };

  let restarting = false;
  let updateReadyToInstall = false;
  let installFlow: Promise<void> | null = null;
  let quitRequested = false;
  let finishing = false;
  let appQuitting = false;

  const finish = (install: boolean): void => {
    finishing = true;
    setTimeout(() => {
      if (appQuitting) return;
      finishing = false;
      quitRequested = false;
      if (!sessionEndMonitor.isEnding()) {
        daemonGate?.resumeAfterAbortedInstall();
      }
    }, INSTALL_QUIT_WATCHDOG_MS);
    if (install && !sessionEndMonitor.isEnding()) {
      autoUpdater.quitAndInstall(false, true);
    } else {
      app.quit();
    }
  };

  // All entry points join this promise. Once stopping starts, nobody cancels
  // or replaces its PID wait, and no other flow can resume the daemon.
  const installWithDaemonGate = (): Promise<void> => {
    if (installFlow) return installFlow;
    if (finishing || !daemonGate || sessionEndMonitor.isEnding()) return Promise.resolve();
    installFlow = (async () => {
      let install = true;
      try {
        const prep = await daemonGate.prepare({ interruptActiveTasks: false });
        if (prep.kind === "busy") {
          install =
            !sessionEndMonitor.isEnding() &&
            (await daemonGate.confirmInstallWhileBusy(prep.activeTasks));
          if (install && !sessionEndMonitor.isEnding()) {
            await daemonGate.prepare({ interruptActiveTasks: true });
          }
        }
      } catch (err) {
        // Preserve the existing installer fallback if preparation fails.
        console.error("[updater] daemon preparation failed; installing anyway:", err);
      }
      if (sessionEndMonitor.isEnding()) install = false;
      if (install) finish(true);
      else {
        if (!sessionEndMonitor.isEnding()) {
          daemonGate.resumeAfterAbortedInstall();
        }
        if (quitRequested || sessionEndMonitor.isEnding()) finish(false);
      }
    })().finally(() => { installFlow = null; });
    return installFlow;
  };

  if (daemonGate) {
    app.on("will-quit", () => { appQuitting = true; });
    app.on("before-quit", (event) => {
      if (sessionEndMonitor.isEnding()) return;
      // Only an already-running install takes precedence. Ordinary quit
      // must go through the desktop confirmation before stopping anything.
      if (finishing || !installFlow) return;
      event.preventDefault();
      quitRequested = true;
    });
  }

  autoUpdater.on("update-available", (info) => {
    setDownloadState({ status: "downloading", version: info.version });
    // Forwarded for renderer-side state tracking only; the notification UI
    // does not render an "available" affordance with autoDownload=true.
    broadcast("updater:update-available", {
      version: info.version,
      releaseNotes: info.releaseNotes,
    });
  });

  autoUpdater.on("download-progress", (progress) => {
    broadcast("updater:download-progress", {
      percent: progress.percent,
    });
  });

  autoUpdater.on("update-downloaded", (info: UpdateDownloadedEvent) => {
    updateReadyToInstall = true;
    for (const win of getMainWindows()) {
      sessionEndMonitor.attachWindow(win);
    }
    // Duplicate download events for a version that is already shown in a live
    // window must preserve ownership instead of re-prompting in another window.
    const sameShownInLiveWindow =
      promptShownVersion === info.version &&
      promptWindow !== null &&
      !promptWindow.isDestroyed();
    if (!sameShownInLiveWindow) {
      promptWindow = null;
      if (promptShownVersion !== info.version) {
        promptShownVersion = null;
      }
    }
    setDownloadState({ status: "downloaded", version: info.version });
    broadcast("updater:update-downloaded", {
      version: info.version,
      releaseNotes: info.releaseNotes,
    });
    void preferencesReady.then(() => {
      if (downloadState.status === "downloaded" && downloadState.version === info.version) {
        broadcastPromptState();
      }
    });
  });

  autoUpdater.on("error", (err) => {
    restarting = false;
    console.error("Auto-updater error:", err);
    reportDownloadFailure(err);
  });

  ipcMain.handle("updater:get-download-state", (): UpdaterDownloadState => downloadState);

  ipcMain.handle(
    "updater:get-prompt-state",
    async (event): Promise<UpdatePromptState> => {
      await preferencesReady;
      const senderWin =
        event?.sender && typeof BrowserWindow.fromWebContents === "function"
          ? BrowserWindow.fromWebContents(event.sender)
          : null;
      return promptStateForWindow(senderWin);
    },
  );

  ipcMain.handle(
    "updater:mark-prompt-shown",
    async (event, version: unknown): Promise<void> => {
      if (typeof version !== "string" || version.trim().length === 0) {
        throw new TypeError("version must be a non-empty string");
      }
      const normalized = version.trim();
      await preferencesReady;
      if (
        downloadState.status !== "downloaded" ||
        downloadState.version !== normalized ||
        dismissedVersion === normalized
      ) {
        return;
      }
      promptShownVersion = normalized;
      const senderWin =
        event?.sender && typeof BrowserWindow.fromWebContents === "function"
          ? BrowserWindow.fromWebContents(event.sender)
          : null;
      if (senderWin && !senderWin.isDestroyed()) {
        const live = getMainWindows().filter((w) => !w.isDestroyed());
        if (live.includes(senderWin)) {
          promptWindow = senderWin;
          watchPromptWindow(senderWin);
        }
      }
    },
  );

  ipcMain.handle(
    "updater:dismiss-prompt",
    async (_event, version: unknown): Promise<void> => {
      if (typeof version !== "string" || version.trim().length === 0) {
        throw new TypeError("version must be a non-empty string");
      }
      const normalized = version.trim();
      await preferencesReady;
      if (dismissedVersion === normalized && promptWindow === null) return;
      dismissedVersion = normalized;
      promptWindow = null;
      promptShownVersion = null;
      broadcastPromptState();
      await persistPreferences();
    },
  );

  // Retained for IPC back-compat with older renderer bundles. With
  // autoDownload=true the renderer no longer triggers this path.
  ipcMain.handle("updater:download", () => {
    return autoUpdater.downloadUpdate();
  });

  const installUpdate = async () => {
    if (sessionEndMonitor.isEnding()) return;
    if (!daemonGate) {
      restarting = true;
      setTimeout(() => { restarting = false; }, INSTALL_QUIT_WATCHDOG_MS);
      autoUpdater.quitAndInstall(false, true);
      return;
    }
    await installWithDaemonGate();
  };

  ipcMain.handle("updater:install", installUpdate);

  ipcMain.handle(
    "updater:get-preferences",
    async (): Promise<UpdaterPreferences> => {
      await preferencesReady;
      return currentPreferences();
    },
  );

  ipcMain.handle(
    "updater:set-automatic-updates",
    async (_event, enabled: unknown): Promise<UpdaterPreferences> => {
      if (typeof enabled !== "boolean") {
        throw new TypeError("automaticUpdates must be a boolean");
      }

      await preferencesReady;
      const wasEnabled = automaticUpdatesEnabled;
      const preferences = await persistPreferences({ automaticUpdates: enabled });

      if (!enabled) {
        cancelBackgroundChecks();
      } else if (!wasEnabled) {
        // If the startup check has already passed while the preference was off,
        // enabling it should take effect now instead of waiting up to one hour.
        if (startupCheckElapsed) {
          runAutomaticCheck("Failed to check for updates:");
        }
        scheduleBackgroundChecks();
      }

      return preferences;
    },
  );

  const runManualUpdateCheck = async (): Promise<ManualUpdateCheckResult> => {
    try {
      const result = (await checkForUpdatesOnce()) as
        | { updateInfo: { version: string }; isUpdateAvailable?: boolean }
        | null;
      const currentVersion = app.getVersion();
      // Trust electron-updater's own decision rather than re-deriving it from
      // a version-string compare. The two diverge for pre-release channels,
      // staged rollouts, downgrades, and minimum-system-version gates — in
      // those cases updateInfo.version differs from app.getVersion() but no
      // `update-available` event fires, so showing "available" here would
      // promise a download prompt that never appears.
      return {
        ok: true,
        currentVersion,
        latestVersion: result?.updateInfo.version ?? currentVersion,
        available: result?.isUpdateAvailable ?? false,
        downloadState,
      };
    } catch (err) {
      console.error("Manual update check failed:", err);
      return {
        ok: false,
        error: "Unable to check for updates. Please try again later.",
        reason: classifyUpdaterError(err),
      };
    }
  };

  ipcMain.handle("updater:check", runManualUpdateCheck);

  // Initial check shortly after startup so we don't block boot, plus a
  // background poll for long-running sessions. Both are torn down when the
  // user disables automatic updates and re-armed when they turn them back on.
  scheduleBackgroundChecks();

  return {
    isSessionEnding: () => sessionEndMonitor.isEnding(),
    quitUpdate: () => {
      if (sessionEndMonitor.isEnding()) return undefined;
      if (restarting) return "manual";
      // While finishing, the user already accepted or declined this install.
      return daemonGate && updateReadyToInstall && !finishing ? "automatic" : undefined;
    },
    quitAfterConfirmation: (install) => {
      // The quit flow already stopped the daemon for an approved install.
      if (daemonGate && install && !sessionEndMonitor.isEnding()) {
        // build/installer.nsh keeps this install from reopening the app.
        autoUpdater.autoRunAppAfterInstall = false;
        autoUpdater.quitAndInstall(false);
      }
      // quitAndInstall does not quit when the installer cannot start.
      app.quit();
    },
    checkForUpdates: runManualUpdateCheck,
    installUpdate,
    getDownloadState: () => downloadState,
  };
}

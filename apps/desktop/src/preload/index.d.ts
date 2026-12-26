import { ElectronAPI } from "@electron-toolkit/preload";
import type { RuntimeConfigResult } from "../shared/runtime-config";
import type { NavigationGesture } from "../shared/navigation-gestures";
import type { ContextMenuCommand, ContextMenuRequest } from "../shared/context-menu";
import type { RendererRouteContextInput } from "../shared/renderer-route-context";
import type { FreezeBreadcrumb } from "../shared/freeze-breadcrumb";
import type { AppConnectDeepLink } from "../shared/app-connect-deep-link";
import type { DesktopAuthCallbackRejection } from "../shared/auth-session";
import type {
  ListLocalFileOpenersResult,
  OpenLocalFileResult,
} from "../shared/open-local-file";
import type {
  DesktopWindowContext,
  EntityWindowRequest,
  IssueWindowRequest,
} from "../shared/entity-window";
import type {
  ManualUpdateCheckResult,
  UpdatePromptState,
  UpdaterDownloadState,
  UpdaterPreferences,
} from "../shared/updater-types";
import type {
  CodexHookSetting,
  DaemonStatus,
  DaemonPrefs,
  LocalRuntimeProbe,
  StorageCleanRequest,
  StorageCleanResult,
  StorageFetchResult,
  StorageRevealResult,
} from "../shared/daemon-types";
import type { TabSelectionShortcutKey } from "../shared/main-renderer-messages";
import type {
  ThemeFolderFile,
  ThemeFolderSnapshot,
  ThemeFolderWriteResult,
} from "../shared/theme-folder";
import type {
  GithubStarActionResult,
  GithubStarCheckResult,
} from "../shared/github-star";
import type {
  WorkspacePathOptions,
  WorkspacePathRequest,
} from "../shared/workspace-window";
import type { AppMenuCommand } from "../shared/app-menu";
import type { TrayActiveTaskSummary } from "../shared/daemon-tray";
import type { ThemeMode } from "../shared/window-chrome";
import type {
  VoiceHistoryAudio,
  VoiceHistoryEntry,
  VoiceHistorySaveRequest,
  VoiceHistoryUpdate,
  VoiceModelRequest,
  VoiceModelsSnapshot,
  VoiceTranscribeRequest,
  VoiceTranscribeResult,
} from "../shared/voice";

interface DesktopAPI {
  /** App version + normalized OS, captured synchronously at preload time. */
  appInfo: {
    version: string;
    os: "macos" | "windows" | "linux" | "unknown";
  };
  /** OS-preferred locale (BCP 47) injected by main via additionalArguments. */
  systemLocale: string;
  /** Report the resolved in-app locale to main for native dialogs and daemon errors. */
  setLocale?: (locale: string) => void;
  /** Subscribe to OS language changes detected after boot. Returns an unsubscribe function. */
  onSystemLocaleChanged: (callback: (locale: string) => void) => () => void;
  /** Validated runtime endpoint config, or a blocking config error. */
  runtimeConfig: RuntimeConfigResult;
  /** Main tabbed window or a dedicated issue-only window. */
  windowContext: DesktopWindowContext;
  /** Read any freeze/crash breadcrumb from a previous session, so the renderer
   *  can flush it to telemetry on boot. Null when nothing's pending. Reading
   *  does not consume it — acknowledge with `ackFreeze`. */
  getLastFreeze: () => FreezeBreadcrumb | null;
  /** Retire the breadcrumb with this exact timestamp once its event has been
   *  handed to analytics. Unacknowledged breadcrumbs are retried next boot. */
  ackFreeze: (ts: number) => void;
  /** Report the resolved account identity so stale issue windows can close. */
  reportAuthSession: (userId: string | null) => void;
  /** Listen for auth token delivered via deep link. Returns an unsubscribe function. */
  onAuthToken: (callback: (token: string) => void) => () => void;
  /** Listen for auth deep links main refused (expired, from an older server,
   *  or from another sign-in attempt). Returns an unsubscribe function. */
  onAuthCallbackRejected: (
    callback: (reason: DesktopAuthCallbackRejection) => void,
  ) => () => void;
  /** Listen for invitation IDs delivered via deep link. Returns an unsubscribe function. */
  onInviteOpen: (callback: (invitationId: string) => void) => () => void;
  /** Listen for issue links from the web once authentication is ready. */
  onIssueOpen: (callback: (url: string) => void) => () => void;
  /** Listen for Connect App OAuth callbacks delivered via deep link. */
  onAppConnectCallback?: (
    callback: (payload: AppConnectDeepLink) => void,
  ) => () => void;
  /** Open a URL in the default browser. */
  openExternal: (url: string) => Promise<void>;
  /**
   * Initiate browser-based Desktop sign-in with a main-owned one-time nonce.
   * `method: "passkey"` says the person chose a passkey, so the browser asks
   * before handing over a session it already has.
   */
  startBrowserLogin: (request?: {
    method?: "passkey";
  }) => Promise<{ ok: true } | { ok: false; reason: "no_runtime_config" }>;
  /** Download a file by URL through Electron's native download system.
   *  Shows a native save dialog. On non-desktop platforms this is undefined. */
  downloadURL: (url: string) => Promise<void>;
  /** Hide macOS traffic lights for full-screen modals; restore when false. */
  setImmersiveMode: (immersive: boolean) => Promise<void>;
  /** Show a native OS notification for an inbox item or chat reply. */
  showNotification: (payload: {
    slug: string;
    itemId: string;
    issueKey?: string;
    chatSessionId?: string;
    projectId?: string;
    title: string;
    body: string;
  }) => void;
  getWindowForeground: () => Promise<boolean>;
  onWindowForegroundChanged: (callback: (foreground: boolean) => void) => () => void;
  /** Whether this window is currently in native OS fullscreen (synchronous). */
  isFullScreen?: () => boolean;
  /** Subscribe to native fullscreen enter/leave events for this window. */
  onFullScreenChanged?: (callback: (fullScreen: boolean) => void) => () => void;
  /** Sync the active theme mode ("light" | "dark" | "system") to main. */
  setThemeMode?: (mode: ThemeMode) => void;
  /** Update the OS dock / taskbar unread badge. Pass 0 to clear. */
  setUnreadBadge: (count: number) => void;
  /** Listen for inbox/chat navigation from notification clicks. Returns an unsubscribe function. */
  onInboxOpen: (
    callback: (payload: {
      slug: string;
      itemId: string;
      issueKey?: string;
      chatSessionId?: string;
      projectId?: string;
    }) => void,
  ) => () => void;
  /** Listen for native macOS back/forward swipe gestures. Returns an unsubscribe function. */
  onNavigationGesture: (callback: (gesture: NavigationGesture) => void) => () => void;
  /** Listen for right-clicks the page left unhandled, to draw their menu. */
  onContextMenu: (callback: (request: ContextMenuRequest) => void) => () => void;
  /** Run the item picked in that menu. */
  runContextMenuCommand: (command: ContextMenuCommand) => void;
  /** Report the renderer's memory-router path for recovery diagnostics. */
  setRendererRouteContext: (context: RendererRouteContextInput) => void;
  /** Open the OS folder picker and return the chosen absolute path.
   *  Used by the Project settings "Add local directory" flow. */
  pickDirectory: (
    defaultPath?: string,
  ) => Promise<{
    ok: boolean;
    path?: string;
    basename?: string;
    reason?: "cancelled" | "no_window" | "error";
    error?: string;
  }>;
  /** Validate that a path is an existing readable+writable directory.
   *  Mirrors the daemon's runtime check so the user sees errors before submit. */
  validateLocalDirectory: (
    path: string,
  ) => Promise<{
    ok: boolean;
    reason?:
      | "not_absolute"
      | "not_found"
      | "not_a_directory"
      | "not_readable"
      | "not_writable"
      | "error";
    error?: string;
    /** Whether the path sits inside a git working tree. Only set when ok=true.
     *  Drives the worktree execution-mode option in the resource UI. */
    is_git_repo?: boolean;
  }>;
  /** Check whether the local gh CLI has already starred Multica. */
  checkGithubStar: () => Promise<GithubStarCheckResult>;
  /** Star Multica directly through the user's local gh CLI. */
  starGithubRepo: () => Promise<GithubStarActionResult>;
  /** Installed editors plus the OS file manager on this machine. */
  listLocalFileOpeners: () => Promise<ListLocalFileOpenersResult>;
  /** Return the subset of absolute paths that exist as a file or directory. */
  resolveLocalFiles: (paths: string[]) => Promise<string[]>;
  /** Open a validated local path with a detected editor or the file manager. */
  openLocalFile: (
    path: string,
    openerId: string,
  ) => Promise<OpenLocalFileResult>;
  /** Read every theme in the themes folder in user data, and start watching it. */
  readThemeFolder: () => Promise<ThemeFolderSnapshot>;
  /** Called once a change in the themes folder settles. Returns an unsubscribe function. */
  onThemeFolderChange: (callback: () => void) => () => void;
  /** Open the themes folder, or one theme's folder in it, in the file manager. */
  openThemeFolder: (name?: string) => Promise<{ ok: boolean; error?: string }>;
  /** Create a theme folder from files; never replaces an existing one. */
  writeThemeFolder: (name: string, files: ThemeFolderFile[]) => Promise<ThemeFolderWriteResult>;
  /** On-device voice input: speech models and transcription in main. */
  voice: {
    listModels: () => Promise<VoiceModelsSnapshot>;
    /** Called on every model status or download-progress change. Returns an unsubscribe function. */
    onModelsChanged: (callback: (snapshot: VoiceModelsSnapshot) => void) => () => void;
    /** Start a download; progress arrives through onModelsChanged. */
    downloadModel: (id: string) => Promise<void>;
    cancelDownload: (id: string) => Promise<void>;
    deleteModel: (id: string) => Promise<void>;
    /** Load the model while the user is still speaking. */
    prepare: (request: VoiceModelRequest) => void;
    transcribe: (request: VoiceTranscribeRequest) => Promise<VoiceTranscribeResult>;
    /** Recordings and their transcripts, kept on this device. */
    history: {
      /** Newest first. */
      list: () => Promise<VoiceHistoryEntry[]>;
      /** Called after any change. Returns an unsubscribe function. */
      onChanged: (callback: () => void) => () => void;
      /** Null when the request is invalid. */
      save: (request: VoiceHistorySaveRequest) => Promise<VoiceHistoryEntry | null>;
      update: (id: string, patch: VoiceHistoryUpdate) => Promise<void>;
      audio: (id: string) => Promise<VoiceHistoryAudio | null>;
      remove: (id: string) => Promise<void>;
      /** Remember how many days to keep (0 keeps none, null forever) and drop older entries now. */
      setRetention: (keepDays: number | null) => Promise<void>;
      /** Delete every entry, including one still being transcribed. */
      clear: () => Promise<void>;
    };
  };
  /** Listen for Cmd/Ctrl+W tab-close requests from the main process.
   *  Returns an unsubscribe function. */
  onCloseActiveTab: (callback: () => void) => () => void;
  /** Listen for Cmd/Ctrl+, requests to open Settings, delivered to the main
   *  window whichever window had focus. Returns an unsubscribe function. */
  onOpenSettings: (callback: () => void) => () => void;
  /** Listen for Cmd/Ctrl+1..9 tab-selection requests, delivered to the main
   *  window whichever window had focus. Returns an unsubscribe function. */
  onSelectTabShortcut: (
    callback: (key: TabSelectionShortcutKey) => void,
  ) => () => void;
  /** Ask the main process to close the window. */
  closeWindow: () => void;
  /** Open an issue or doc route in a dedicated native window. */
  openEntityWindow?: (
    request: EntityWindowRequest,
  ) => Promise<{ ok: true } | { ok: false; reason: "invalid_request" }>;
  /** Open an issue-detail tab in a dedicated native window. */
  openIssueWindow: (
    request: IssueWindowRequest,
  ) => Promise<{ ok: true } | { ok: false; reason: "invalid_request" }>;
  /** Open an in-app workspace path in the tabbed main window for that workspace. */
  openInMainWindow?: (
    path: string,
  ) => Promise<{ ok: true } | { ok: false; reason: "invalid_request" }>;
  /** Report the current route of a dedicated entity window to main. */
  reportEntityWindowPath?: (path: string) => void;
  /** Listen for route updates when an existing dedicated entity window is refocused. */
  onEntityWindowNavigate?: (callback: (path: string) => void) => () => void;
  /** Tell main which workspace this main window shows (null while none). */
  reportWindowWorkspace: (workspaceSlug: string | null) => void;
  /** Workspaces shown by the other main windows (synchronous). */
  getOtherWindowWorkspaces: () => string[];
  /** Hand a workspace (and optionally a path inside it) to the other main
   *  window that shows it. Returns false when no other window does. */
  focusWorkspaceWindow: (
    workspaceSlug: string,
    path?: string,
    options?: WorkspacePathOptions,
  ) => boolean;
  /** Open a workspace in its own main window, or focus the one showing it. */
  openWorkspaceWindow: (workspaceSlug: string) => Promise<{ ok: boolean }>;
  /** Listen for workspace paths routed here from another window.
   *  Returns an unsubscribe function. */
  onOpenWorkspacePath: (callback: (request: WorkspacePathRequest) => void) => () => void;
  /** Listen for Cmd/Ctrl+Shift+N new-window requests. Returns an
   *  unsubscribe function. */
  onNewWindowShortcut: (callback: () => void) => () => void;
  /** Listen for native application menu commands routed from main. */
  onAppMenuCommand?: (callback: (command: AppMenuCommand) => void) => () => void;
  /** Report live local-daemon tasks for this window's workspace to the system tray. */
  reportTrayActiveTasks?: (tasks: TrayActiveTaskSummary[]) => void;
  /** Whether View → Show Dev Toolbar is checked; false unless VITE_DEV_TOOLBAR is set. */
  getDevToolbarVisible: () => boolean;
  /** Listen for View → Show Dev Toolbar being toggled. Returns an unsubscribe function. */
  onDevToolbarVisibleChange: (callback: (visible: boolean) => void) => () => void;
}

type DaemonReauthResult =
  | { ok: true }
  | { ok: false; reason: "session_invalid" }
  | { ok: false; reason: "transient"; message: string };

type FocusEnvironmentResult =
  | { ok: true }
  | { ok: false; reason: "gone" | "unsupported" | "unavailable" | "failed"; error?: string };

interface DaemonAPI {
  start: () => Promise<{ success: boolean; error?: string }>;
  stop: () => Promise<{ success: boolean; error?: string }>;
  restart: () => Promise<{ success: boolean; error?: string }>;
  codexHooks: (profile: string, enabled?: boolean) => Promise<CodexHookSetting>;
  getStatus: () => Promise<DaemonStatus>;
  probeRuntimes: () => Promise<LocalRuntimeProbe>;
  getHostName: () => Promise<string>;
  /** Brings forward a desktop app environment the local daemon detected. */
  focusEnvironment: (key: string) => Promise<FocusEnvironmentResult>;
  onStatusChange: (callback: (status: DaemonStatus) => void) => () => void;
  setTargetApiUrl: (url: string) => Promise<void>;
  syncToken: (token: string, userId: string) => Promise<void>;
  clearToken: () => Promise<void>;
  reauthenticate: (
    token: string,
    userId: string,
  ) => Promise<DaemonReauthResult>;
  isCliInstalled: () => Promise<boolean>;
  getPrefs: () => Promise<DaemonPrefs>;
  setPrefs: (prefs: Partial<DaemonPrefs>) => Promise<DaemonPrefs>;
  autoStart: () => Promise<void>;
  retryInstall: () => Promise<void>;
  startLogStream: () => void;
  stopLogStream: () => void;
  onLogLine: (callback: (line: string) => void) => () => void;
  openLogFile: () => Promise<{ success: boolean; error?: string }>;
  getStorage: (opts?: { includeGit?: boolean; refresh?: boolean }) => Promise<StorageFetchResult>;
  cleanStorage: (req: StorageCleanRequest) => Promise<StorageCleanResult>;
  revealStoragePath: (targetPath: string) => Promise<StorageRevealResult>;
}

interface UpdaterAPI {
  getDownloadState: () => Promise<UpdaterDownloadState>;
  getPromptState: () => Promise<UpdatePromptState>;
  onPromptState: (callback: (state: UpdatePromptState) => void) => () => void;
  markPromptShown: (version: string) => Promise<void>;
  dismissPrompt: (version: string) => Promise<void>;
  onDownloadState: (callback: (state: UpdaterDownloadState) => void) => () => void;
  onUpdateAvailable: (callback: (info: { version: string; releaseNotes?: string }) => void) => () => void;
  onDownloadProgress: (callback: (progress: { percent: number }) => void) => () => void;
  onUpdateDownloaded: (
    callback: (info: { version: string; releaseNotes?: string }) => void,
  ) => () => void;
  downloadUpdate: () => Promise<void>;
  installUpdate: () => Promise<void>;
  getPreferences: () => Promise<UpdaterPreferences>;
  setAutomaticUpdates: (enabled: boolean) => Promise<UpdaterPreferences>;
  checkForUpdates: () => Promise<ManualUpdateCheckResult>;
}

declare global {
  interface Window {
    electron: ElectronAPI;
    desktopAPI: DesktopAPI;
    daemonAPI: DaemonAPI;
    updater: UpdaterAPI;
  }
}

export {};

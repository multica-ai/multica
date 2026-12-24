export interface UpdaterPreferences {
  automaticUpdates: boolean;
  /** Version whose proactive update prompt has been dismissed/deferred. */
  dismissedVersion?: string;
}

export interface UpdatePromptState {
  /** Downloaded version ready to install on restart, or null when none is ready. */
  version: string | null;
  /** True when this window should proactively open the bottom-right update card once for this version. */
  shouldAutoOpen: boolean;
  /**
   * True once the user deferred/dismissed this version so the persistent AppRail
   * entry should surface across all windows. Omitted by older preloads, which
   * callers treat as `!shouldAutoOpen`.
   */
  dismissed?: boolean;
}

export type UpdaterFailureReason = "unavailable" | "network" | "unknown";

export type UpdaterDownloadState =
  | { status: "idle" }
  | { status: "downloading"; version: string }
  | { status: "downloaded"; version: string }
  | { status: "error"; reason: UpdaterFailureReason };

export type ManualUpdateCheckResult =
  | {
      ok: true;
      currentVersion: string;
      latestVersion: string;
      available: boolean;
      downloadState: UpdaterDownloadState;
    }
  | { ok: false; error: string; reason: UpdaterFailureReason };

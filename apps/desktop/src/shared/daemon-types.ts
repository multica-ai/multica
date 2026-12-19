export type DaemonState =
  | "running"
  | "stopped"
  | "starting"
  | "stopping"
  | "installing_cli"
  | "cli_not_found"
  // Automatic starts hit the rolling safety budget. The daemon is offline and
  // a member must explicitly Start/Restart before recovery resumes.
  | "recovery_paused"
  // The daemon can't start because the server rejected its credentials (the
  // cached PAT expired / was revoked, or the session token is dead). Without
  // this, an auth failure silently sticks at "starting" forever — see #3512.
  | "auth_expired";

export type DaemonTaskKind =
  | "issue"
  | "chat"
  | "doc"
  | "autopilot"
  | "quick_create"
  | "agent";

export type DaemonTaskPhase =
  | "running"
  | "waiting_local_directory"
  | "completed"
  | "failed"
  | "cancelled";

export interface DaemonTaskSummary {
  taskId: string;
  agentName: string;
  provider?: string;
  kind: DaemonTaskKind;
  title: string;
  issueId?: string;
  issueIdentifier?: string;
  chatSessionId?: string;
  docId?: string;
  autopilotId?: string;
  workspaceSlug?: string;
  phase: DaemonTaskPhase;
  startedAt: string;
  completedAt?: string;
  durationMs?: number;
}

export interface CodexHookSetting {
  enabled: boolean;
  managed: boolean;
}

export interface DaemonStatus {
  /** Actual startup value reported by the local daemon, absent on older builds. */
  codexInheritUserHooks?: boolean;
  codexHooksEnvOverride?: boolean;
  state: DaemonState;
  pid?: number;
  uptime?: string;
  daemonId?: string;
  deviceName?: string;
  agents?: string[];
  workspaceCount?: number;
  /** Number of claimed/in-flight tasks currently owned by the local daemon. */
  activeTaskCount?: number;
  /** Number of live provider execution sessions currently running. */
  runningTaskCount?: number;
  /** Sanitized metadata for active tasks currently owned by the local daemon. */
  activeTasks?: DaemonTaskSummary[];
  /** Bounded ring of recently finished tasks owned by this daemon process. */
  recentTasks?: DaemonTaskSummary[];
  /** CLI profile this daemon belongs to. Empty string means the default profile. */
  profile?: string;
  /** Backend URL the daemon connects to. */
  serverUrl?: string;
  /**
   * True when a daemon is running but in an environment the app can't control
   * — its reported OS differs from the desktop host's (e.g. a Linux daemon
   * inside WSL2 behind a Windows desktop, reachable only via localhost
   * forwarding). The app's start/stop CLI acts on the host process namespace,
   * so auto-start/auto-stop can't reach it; the UI disables those toggles
   * instead of silently no-op'ing. Only ever set on a running daemon, so it
   * never disables the toggles for a normally-managed native daemon. See #3916.
   */
  externallyManaged?: boolean;
  /**
   * True on a non-running status when the last daemon seen for this profile
   * was externally managed and has stopped answering /health. A display hint
   * only: the runtime card keeps the managed-outside note and labels Start as
   * starting the local daemon. Unlike `externallyManaged`, it does not lock
   * lifecycle controls or settings. Cleared by a local start/restart or a
   * profile change.
   */
  externalDaemonObserved?: boolean;
}

export const PREVENT_SLEEP_MODES = ["on", "agent", "off"] as const;

/**
 * When Desktop blocks system idle sleep: always ("on"), only while the local
 * daemon has tasks in flight ("agent"), or never ("off").
 */
export type PreventSleepMode = (typeof PREVENT_SLEEP_MODES)[number];

export interface DaemonPrefs {
  autoStart: boolean;
  autoStop: boolean;
  /** macOS menu bar: show active task count beside the icon. Defaults to false. */
  showTrayTaskCount?: boolean;
  preventSleep: PreventSleepMode;
}

/** Falls back to "off" for a missing or unrecognized stored value. */
export function normalizePreventSleepMode(value: unknown): PreventSleepMode {
  return PREVENT_SLEEP_MODES.find((mode) => mode === value) ?? "off";
}

export type LocalRuntimeProbe =
  | {
      probeResult: "success";
      runtimeCount: number;
      providerSummary: Record<string, number>;
      onlineCount: number;
      offlineCount: number;
    }
  | { probeResult: "error" };

export const DAEMON_STATE_COLORS: Record<DaemonState, string> = {
  running: "bg-success",
  stopped: "bg-muted-foreground/40",
  starting: "bg-warning animate-pulse motion-reduce:animate-none",
  stopping: "bg-warning animate-pulse motion-reduce:animate-none",
  installing_cli: "bg-info animate-pulse motion-reduce:animate-none",
  cli_not_found: "bg-destructive",
  recovery_paused: "bg-warning",
  auth_expired: "bg-destructive",
};

export function formatUptime(uptime?: string): string {
  if (!uptime) return "";
  const match = uptime.match(/(?:(\d+)h)?(\d+)m/);
  if (!match) return uptime;
  const h = match[1] ? `${match[1]}h ` : "";
  const m = match[2] ? `${match[2]}m` : "";
  return `${h}${m}`.trim() || uptime;
}

/**
 * Whether a raw daemon `/health` `status` value means a live daemon is on the
 * port — either fully "running" (ready) or still "starting" (port bound,
 * preflight in progress). Mirrors the Go `daemonAlive()` in
 * server/cmd/multica/cmd_daemon.go so the Desktop lifecycle agrees with the
 * CLI: a "starting" daemon is already there and must not be spawned over (the
 * CLI rejects that as "already running"). This is liveness, not readiness —
 * version-restart decisions still gate on the stricter "running".
 */
export function daemonStatusAlive(status: string | undefined): boolean {
  return status === "running" || status === "starting";
}

/**
 * User-facing description for the local daemon's current state. Replaces the
 * raw state label ("Running" / "Stopped") with a sentence that answers
 * "what does this mean for me?" — i.e. whether tasks can run on this device.
 *
 * `runtimeCount` is the number of runtimes the local daemon has registered
 * (claude / codex / gemini / ... — one per detected CLI). It's only consulted
 * when state === "running".
 */
export function daemonStateDescription(state: DaemonState, runtimeCount: number): string {
  switch (state) {
    case "running":
      if (runtimeCount === 0) {
        return "Running, but no runtimes have registered yet.";
      }
      if (runtimeCount === 1) {
        return "Running here · 1 runtime available for tasks.";
      }
      return `Running here · ${runtimeCount} runtimes available for tasks.`;
    case "stopped":
      return "Not running · this device can't take new tasks.";
    case "starting":
      return "Starting up the local daemon…";
    case "stopping":
      return "Shutting down the local daemon…";
    case "installing_cli":
      return "Setting up the runtime for the first time. Only happens once.";
    case "cli_not_found":
      return "Setup failed · couldn't download the runtime. Check your network.";
    case "recovery_paused":
      return "Automatic recovery paused after repeated failures · start manually to retry.";
    case "auth_expired":
      return "Sign-in expired · sign in again to bring this device back online.";
  }
}

export type StorageGitState =
  | "running"
  | "merged"
  | "unchanged"
  | "pushed_unmerged"
  | "dirty"
  | "unpushed"
  | "no_repo"
  | "unknown";

export interface StorageTaskItem {
  workspace_id: string;
  workspace_short: string;
  task_short: string;
  display_label?: string;
  path: string;
  kind: string;
  parent_id?: string;
  parent_status: string;
  local_directory?: boolean;
  age_seconds: number;
  size_bytes: number;
  artifact_size_bytes: number;
  physical_bytes: number;
  reclaimable_bytes: number;
  artifact_reclaimable_bytes: number;
  dedup_saved_bytes?: number;
  has_pnpm_virtual_store?: boolean;
  scan_truncated?: boolean;
  git_state?: StorageGitState;
  is_active?: boolean;
  protection_reason?: string;
  safe_to_delete?: boolean;
}

export interface StorageRepoCacheItem {
  workspace_id: string;
  name: string;
  path: string;
  size_bytes: number;
  physical_bytes: number;
  worktree_count: number;
  last_modified?: string;
  safe_to_remove: boolean;
}

export interface StorageWorkspaceSummary {
  workspace_id: string;
  workspace_short: string;
  task_count: number;
  size_bytes: number;
  artifact_size_bytes: number;
  physical_bytes: number;
  reclaimable_bytes: number;
  artifact_reclaimable_bytes: number;
  artifact_ratio: number;
  oldest_age_seconds: number;
}

export interface StorageReport {
  workspaces_root: string;
  generated_at: string;
  tasks: StorageTaskItem[];
  workspaces: StorageWorkspaceSummary[];
  repo_caches?: StorageRepoCacheItem[];
  total_task_count: number;
  total_workspace_count: number;
  total_size_bytes: number;
  total_artifact_size_bytes: number;
  total_physical_bytes: number;
  total_reclaimable_bytes: number;
  total_artifact_reclaimable_bytes: number;
  total_artifact_ratio: number;
  repo_cache_size_bytes: number;
  repo_cache_physical_bytes: number;
  repo_cache_count: number;
  trash_size_bytes?: number;
  trash_entry_count?: number;
  orphan_session_bytes?: number;
  orphan_session_count?: number;
  max_bytes?: number;
  safe_reclaimable_bytes?: number;
}

export type StorageCleanMode = "safe_gc" | "artifacts" | "delete" | "repo_cache" | "trash";

export interface StorageCleanRequest {
  mode: StorageCleanMode;
  target_paths?: string[];
  force?: boolean;
  dry_run?: boolean;
}

export interface StorageCleanItemResult {
  path: string;
  action: string;
  reason?: string;
  bytes_reclaimed: number;
  removed: boolean;
  error?: string;
}

export interface StorageCleanResponse {
  mode: string;
  dry_run: boolean;
  items: StorageCleanItemResult[];
  total_items: number;
  total_bytes_reclaimed: number;
  skipped: number;
  errors?: string[];
}

/**
 * Expected Storage failures the main process detects itself. The renderer maps
 * these to localized copy; `error` stays as the English detail for logs and
 * for unexpected daemon / CLI / OS failures, which carry no code.
 */
export type StorageErrorCode = "daemon_unavailable" | "daemon_stopped" | "reveal_rejected";

export type StorageFetchResult =
  | { ok: true; report: StorageReport; source: "daemon" | "cli" }
  | { ok: false; error: string; code?: StorageErrorCode };

export type StorageCleanResult =
  | { ok: true; result: StorageCleanResponse }
  | { ok: false; error: string; code?: StorageErrorCode };

export type StorageRevealResult =
  | { ok: true }
  | { ok: false; error: string; code?: StorageErrorCode };

export function formatStorageBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  const decimals = unit === 0 ? 0 : value >= 100 ? 0 : 1;
  return `${value.toFixed(decimals)} ${units[unit]}`;
}

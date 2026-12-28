import { app, ipcMain, BrowserWindow, shell, dialog, net, type MessageBoxOptions } from "electron";
import { execFile } from "child_process";
import {
  readFile,
  writeFile,
  mkdir,
  rm,
  open,
  stat,
} from "fs/promises";
import {
  existsSync,
  watchFile,
  unwatchFile,
  type StatsListener,
} from "fs";
import { isAbsolute, join, relative, resolve } from "path";
import { homedir, hostname } from "os";
import type {
  CodexHookSetting,
  DaemonStatus,
  DaemonPrefs,
  DaemonTaskKind,
  DaemonTaskPhase,
  DaemonTaskSummary,
  LocalRuntimeProbe,
  StorageCleanRequest,
  StorageCleanResponse,
  StorageCleanResult,
  StorageFetchResult,
  StorageReport,
  StorageRevealResult,
} from "../shared/daemon-types";
import { daemonStatusAlive } from "../shared/daemon-types";
import { ensureManagedCli, managedCliPath } from "./cli-bootstrap";
import { decideVersionAction } from "./version-decision";
import { createDaemonQuitHandler, needsNewApproval, type QuitActivity } from "./daemon-quit";
import { quitConfirmationOptions, quitFailureOptions } from "./daemon-quit-dialogs";
import { getEffectiveDialogLocale } from "./dialog-locale";
import { getDaemonErrorCopy } from "./daemon-manager-copy";
import {
  prepareDaemonForInstall,
  type DaemonInstallPrep,
} from "./update-install-gate";
import {
  deriveProfileName,
  profileArgs,
  profileConfigPath,
  profileDir,
  profileLogPath,
  profilePidPath,
  profileUserIdPath,
} from "./daemon-profile";
import { probeProfileHealth, readDaemonPortRecord } from "./daemon-port";
import {
  DaemonOperationGate,
  DaemonRecoveryPolicy,
  daemonProcessExists,
  parseDaemonPid,
  recoveryStartAllowed,
  runDaemonRecoveryAttempt,
} from "./daemon-recovery";
import {
  daemonLifecycleUnreachable,
  isDaemonExternallyManaged,
  normalizeHostOS,
} from "./daemon-os";
import {
  classifyAuthProbe,
  isAuthStatusError,
  type AuthProbeResult,
} from "./daemon-auth-probe";
import { daemonSpawnEnv } from "./daemon-spawn-env";
import { focusEnvironmentAt, type FocusEnvironmentResult } from "./environment-focus";

const POLL_INTERVAL_MS = 5_000;
const PREFS_PATH = join(homedir(), ".multica", "desktop_prefs.json");
const LOG_TAIL_RETRY_MS = 2_000;
const LOG_TAIL_MAX_RETRIES = 5;
// How long a start may sit in "starting" (with no /health) before we probe the
// token to find out whether login expired. The daemon's own startup can legitimately
// take a while (it renews the PAT and lists workspaces before serving /health), so we
// wait past the common case to avoid probing healthy-but-slow starts.
const AUTH_PROBE_GRACE_MS = 10_000;
// `multica daemon start` blocks until the daemon reports ready, polling /health
// for up to its own startup timeout (45s in server/cmd/multica/cmd_daemon.go) to
// cover cold-start agent-version detection. This execFile timeout MUST stay
// above that — otherwise Electron kills the CLI supervisor mid-startup and a
// healthy-but-slow start is misreported as a failure (the detached daemon child
// keeps running, so the UI flashes "stopped" then "running").
const DAEMON_START_EXEC_TIMEOUT_MS = 60_000;
const HEALTH_PROBE_TIMEOUT_MS = 2_000;
// Five times the UI probe and equal to the auth-probe grace: a daemon that
// misses this second independent window is no longer treated as merely busy.
const RECOVERY_HEALTH_PROBE_TIMEOUT_MS = 10_000;

const DEFAULT_PREFS: DaemonPrefs = {
  autoStart: true,
  autoStop: false,
  confirmQuitWhenIdle: true,
  showTrayTaskCount: false,
};

// Always a resolved Desktop-owned profile. "Not resolved yet" is represented by
// `null` at every call site, never by an empty name — see daemon-profile.ts.
interface ActiveProfile {
  name: string;
}

let statusPollTimer: ReturnType<typeof setInterval> | null = null;
let logTailWatcher: { path: string; listener: StatsListener } | null = null;
let logTailRetryTimer: ReturnType<typeof setTimeout> | undefined;
let logTailGeneration = 0;
let logTailOwner: Electron.WebContents | null = null;
let currentState: DaemonStatus["state"] = "installing_cli";
let getMainWindow: () => BrowserWindow | null = () => null;
let getStatusWindows: () => readonly BrowserWindow[] = () => [];
let onDaemonStatusChange: ((status: DaemonStatus) => void) | null = null;
let statusPollInProgress = false;
let cachedCliBinary: string | null | undefined = undefined;
let cliResolvePromise: Promise<string | null> | null = null;
let cachedCliBinaryVersion: string | null | undefined = undefined;
// Set when a CLI version mismatch was detected but the running daemon is
// busy executing tasks. The poll loop retries the check on each tick and
// fires the restart once active_task_count drops to 0.
let pendingVersionRestart = false;
let targetApiBaseUrl: string | null = null;
let activeProfile: ActiveProfile | null = null;
// Recovery is intentionally process-local: it keeps a daemon alive while the
// Desktop main process is running, but is not an OS service/watchdog.
let desiredDaemonRunning = false;
// Non-null while the Windows updater owns daemon shutdown and installation.
let desiredRunningBeforeUpdateStop: boolean | null = null;
function currentLanguage(): string {
  return getEffectiveDialogLocale(() => app.getPreferredSystemLanguages()[0] ?? "en");
}

function updateInProgressResult(): { success: false; error: string } {
  return { success: false, error: getDaemonErrorCopy(currentLanguage()).updateInProgress };
}
let quitting = false;
// Renderer recreation must not undo a failed-quit cancellation. Keep this
// process-local until an explicit start/restart, without changing preferences.
let autoStartSuppressedAfterQuit = false;
// Once a foreign-OS daemon (for example WSL2) is observed on this profile, do
// not replace it with a native daemon if its forwarded health endpoint drops.
let externalDaemonObserved = false;
const recoveryPolicy = new DaemonRecoveryPolicy();
const lifecycleOperations = new DaemonOperationGate();

// Auth-probe state for the current start attempt. When a start fails to reach
// "running", we probe the daemon's token once (after AUTH_PROBE_GRACE_MS) to
// decide whether the cause is an expired/invalid login. `authExpired` is sticky
// until the next start attempt or a successful /health, so the UI keeps showing
// the re-login prompt instead of flapping back to "starting". See #3512.
let startingSince: number | null = null;
let authProbeDone = false;
let authExpired = false;

// Serialize all writes to any profile config file. Multiple paths
// (syncToken, resolveActiveProfile, clearToken, watch/unwatch handlers)
// may try to write concurrently; chaining them avoids interleaved writes
// corrupting the JSON.
let configWriteChain: Promise<void> = Promise.resolve();

async function readProfileUserId(profile: string): Promise<string | null> {
  try {
    const raw = await readFile(profileUserIdPath(profile), "utf-8");
    const trimmed = raw.trim();
    return trimmed || null;
  } catch {
    return null;
  }
}

async function writeProfileUserId(
  profile: string,
  userId: string,
): Promise<void> {
  await mkdir(profileDir(profile), { recursive: true });
  await writeFile(profileUserIdPath(profile), userId, "utf-8");
}

async function removeProfileUserId(profile: string): Promise<void> {
  try {
    await rm(profileUserIdPath(profile));
  } catch {
    // Already gone — nothing to do.
  }
}

function normalizeUrl(u: string): string {
  if (!u) return "";
  try {
    const parsed = new URL(u);
    return `${parsed.protocol}//${parsed.host}`.toLowerCase();
  } catch {
    return u.replace(/\/+$/, "").toLowerCase();
  }
}

function urlsMatch(a: string, b: string): boolean {
  const na = normalizeUrl(a);
  const nb = normalizeUrl(b);
  return na.length > 0 && na === nb;
}

function sendStatus(status: DaemonStatus): void {
  onDaemonStatusChange?.(status);
  // One daemon serves every main window, and each shows its status.
  for (const win of getStatusWindows()) {
    if (!win.isDestroyed()) win.webContents.send("daemon:status", status);
  }
}

interface RawHealthTaskSummary {
  task_id?: unknown;
  agent_name?: unknown;
  provider?: unknown;
  kind?: unknown;
  title?: unknown;
  issue_id?: unknown;
  issue_identifier?: unknown;
  chat_session_id?: unknown;
  doc_id?: unknown;
  autopilot_id?: unknown;
  workspace_slug?: unknown;
  phase?: unknown;
  started_at?: unknown;
  completed_at?: unknown;
  duration_ms?: unknown;
}

const VALID_TASK_KINDS = new Set<DaemonTaskKind>([
  "issue",
  "chat",
  "doc",
  "autopilot",
  "quick_create",
  "agent",
]);

const VALID_TASK_PHASES = new Set<DaemonTaskPhase>([
  "running",
  "waiting_local_directory",
  "completed",
  "failed",
  "cancelled",
]);

function parseHealthTaskSummaries(
  raw: unknown,
  defaultPhase: DaemonTaskPhase,
): DaemonTaskSummary[] | undefined {
  if (!Array.isArray(raw)) return undefined;
  const out: DaemonTaskSummary[] = [];
  const seen = new Set<string>();
  for (const item of raw) {
    if (!item || typeof item !== "object") continue;
    const r = item as RawHealthTaskSummary;
    const taskId = typeof r.task_id === "string" ? r.task_id.trim() : "";
    if (!taskId || seen.has(taskId)) continue;
    seen.add(taskId);
    const kind =
      typeof r.kind === "string" && VALID_TASK_KINDS.has(r.kind as DaemonTaskKind)
        ? (r.kind as DaemonTaskKind)
        : "agent";
    const phase =
      typeof r.phase === "string" && VALID_TASK_PHASES.has(r.phase as DaemonTaskPhase)
        ? (r.phase as DaemonTaskPhase)
        : defaultPhase;
    const agentName =
      typeof r.agent_name === "string" && r.agent_name.trim()
        ? r.agent_name.trim()
        : "Agent";
    const title = typeof r.title === "string" ? r.title.trim() : "";
    const startedAt = typeof r.started_at === "string" ? r.started_at.trim() : "";
    const optStr = (v: unknown) =>
      typeof v === "string" && v.trim() ? v.trim() : undefined;
    const durationMs =
      typeof r.duration_ms === "number" && Number.isFinite(r.duration_ms) && r.duration_ms >= 0
        ? Math.floor(r.duration_ms)
        : undefined;
    out.push({
      taskId,
      agentName,
      kind,
      title,
      phase,
      startedAt,
      ...(optStr(r.provider) ? { provider: optStr(r.provider) } : {}),
      ...(optStr(r.issue_id) ? { issueId: optStr(r.issue_id) } : {}),
      ...(optStr(r.issue_identifier) ? { issueIdentifier: optStr(r.issue_identifier) } : {}),
      ...(optStr(r.chat_session_id) ? { chatSessionId: optStr(r.chat_session_id) } : {}),
      ...(optStr(r.doc_id) ? { docId: optStr(r.doc_id) } : {}),
      ...(optStr(r.autopilot_id) ? { autopilotId: optStr(r.autopilot_id) } : {}),
      ...(optStr(r.workspace_slug) ? { workspaceSlug: optStr(r.workspace_slug) } : {}),
      ...(optStr(r.completed_at) ? { completedAt: optStr(r.completed_at) } : {}),
      ...(durationMs !== undefined ? { durationMs } : {}),
    });
  }
  return out;
}

interface HealthPayload {
  codex_inherit_user_hooks?: boolean;
  codex_hooks_env_override?: boolean;
  status?: string;
  pid?: number;
  profile?: string;
  /** Daemon's runtime.GOOS. Absent on daemons older than the #3916 fix. */
  os?: string;
  uptime?: string;
  daemon_id?: string;
  device_name?: string;
  server_url?: string;
  cli_version?: string;
  active_task_count?: number;
  has_active_environments?: boolean;
  running_task_count?: number;
  active_tasks?: RawHealthTaskSummary[];
  recent_tasks?: RawHealthTaskSummary[];
  agents?: string[];
  workspaces?: unknown[];
}

async function fetchHealthAtPort(
  port: number,
  timeoutMs = HEALTH_PROBE_TIMEOUT_MS,
): Promise<HealthPayload | null> {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), timeoutMs);
  try {
    const res = await fetch(`http://127.0.0.1:${port}/health`, {
      signal: controller.signal,
    });
    if (!res.ok) return null;
    return (await res.json()) as HealthPayload;
  } catch {
    return null;
  } finally {
    clearTimeout(timeout);
  }
}

async function fetchProfileHealth(
  active: ActiveProfile,
  timeoutMs = HEALTH_PROBE_TIMEOUT_MS,
): Promise<HealthPayload | null> {
  return probeProfileHealth(active.name, (port) =>
    fetchHealthAtPort(port, timeoutMs),
  );
}

/** Brings forward a desktop app this profile's daemon detected. */
async function focusEnvironment(key: unknown): Promise<FocusEnvironmentResult> {
  if (typeof key !== "string" || key === "" || key.length > 128) {
    return { ok: false, reason: "failed", error: "invalid environment key" };
  }
  const active = await ensureActiveProfile();
  if (!active) return { ok: false, reason: "unavailable" };
  const health = await probeProfileHealth(active.name, async (port) => {
    const payload = await fetchHealthAtPort(port);
    return payload ? { ...payload, port } : null;
  });
  if (!health || health.status !== "running") return { ok: false, reason: "unavailable" };
  return focusEnvironmentAt(health.port, key);
}

let lastObservedWorkspacesRoot: string | null = null;

async function resolveRunningDaemonPort(): Promise<number | null> {
  const active = await ensureActiveProfile();
  if (!active) return null;
  const health = await probeProfileHealth(active.name, async (port) => {
    const payload = await fetchHealthAtPort(port);
    return payload ? { ...payload, port } : null;
  });
  if (!health || health.status !== "running") return null;
  return health.port;
}

async function fetchStorageReport(opts?: {
  includeGit?: boolean;
  refresh?: boolean;
}): Promise<StorageFetchResult> {
  const includeGit = opts?.includeGit !== false;
  const refresh = opts?.refresh === true;

  const port = await resolveRunningDaemonPort();
  if (port !== null) {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 30_000);
    try {
      const qs = new URLSearchParams({
        include_git: includeGit ? "true" : "false",
        refresh: refresh ? "true" : "false",
      });
      const res = await fetch(`http://127.0.0.1:${port}/disk-usage?${qs.toString()}`, {
        signal: controller.signal,
      });
      if (!res.ok) {
        return { ok: false, error: (await res.text()) || `HTTP ${res.status}` };
      }
      const report = (await res.json()) as StorageReport;
      if (report.workspaces_root) {
        lastObservedWorkspacesRoot = report.workspaces_root;
      }
      return { ok: true, report, source: "daemon" };
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : String(err) };
    } finally {
      clearTimeout(timer);
    }
  }

  // Fallback when the daemon is stopped: run bundled CLI read-only disk-usage scan.
  const active = await ensureActiveProfile();
  const bin = await resolveCliBinary();
  if (!active || !bin) {
    return {
      ok: false,
      code: "daemon_unavailable",
      error: "Local daemon is not running and CLI is unavailable.",
    };
  }
  try {
    const stdout = await new Promise<string>((res, rej) => {
      execFile(
        bin,
        ["daemon", "disk-usage", "--profile", active.name, "--output", "json"],
        { timeout: 30_000, maxBuffer: 16 * 1024 * 1024 },
        (err, out) => (err ? rej(err) : res(out)),
      );
    });
    const report = JSON.parse(stdout) as StorageReport;
    if (report.workspaces_root) {
      lastObservedWorkspacesRoot = report.workspaces_root;
    }
    return { ok: true, report, source: "cli" };
  } catch (err) {
    return { ok: false, error: err instanceof Error ? err.message : String(err) };
  }
}

async function runStorageClean(req: StorageCleanRequest): Promise<StorageCleanResult> {
  const port = await resolveRunningDaemonPort();
  if (port === null) {
    return {
      ok: false,
      code: "daemon_stopped",
      error: "Start the local daemon to clean workspace directories.",
    };
  }
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 60_000);
  try {
    const res = await fetch(`http://127.0.0.1:${port}/storage/clean`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(req),
      signal: controller.signal,
    });
    if (!res.ok) {
      return { ok: false, error: (await res.text()) || `HTTP ${res.status}` };
    }
    const result = (await res.json()) as StorageCleanResponse;
    return { ok: true, result };
  } catch (err) {
    return { ok: false, error: err instanceof Error ? err.message : String(err) };
  } finally {
    clearTimeout(timer);
  }
}

async function revealStoragePath(targetPath: unknown): Promise<StorageRevealResult> {
  if (typeof targetPath !== "string" || targetPath.trim() === "") {
    return { ok: false, code: "reveal_rejected", error: "Invalid path" };
  }
  if (!lastObservedWorkspacesRoot) {
    return { ok: false, code: "reveal_rejected", error: "Storage root not loaded yet" };
  }
  const resolvedRoot = resolve(lastObservedWorkspacesRoot);
  const resolvedTarget = resolve(targetPath);
  const rel = relative(resolvedRoot, resolvedTarget);
  if (!rel || rel.startsWith("..") || isAbsolute(rel)) {
    return { ok: false, code: "reveal_rejected", error: "Path is outside managed workspaces root" };
  }
  shell.showItemInFolder(resolvedTarget);
  return { ok: true };
}

/**
 * Validates the daemon profile's token against the backend to find out whether
 * a stuck start is an auth problem. Hits the same endpoint `multica auth status`
 * uses (GET /api/me) with the exact token the daemon loads from config.json, so
 * the verdict matches what the daemon itself would get from the server.
 *
 * Only the HTTP status is inspected (never the body) so a future change to the
 * /api/me response shape can't break this — a 401 means the token is rejected,
 * a 2xx means it's fine, and a thrown request means the network is the problem,
 * not auth. See classifyAuthProbe for the full rule set.
 */
async function probeTokenValidity(profile: string): Promise<AuthProbeResult> {
  if (!targetApiBaseUrl) return "unknown";
  const cfg = await readProfileConfig(profile);
  const token = typeof cfg.token === "string" ? cfg.token : "";
  if (!token) return classifyAuthProbe({ noToken: true });
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 4_000);
  try {
    const res = await net.fetch(`${targetApiBaseUrl.replace(/\/+$/, "")}/api/me`, {
      headers: { Authorization: `Bearer ${token}` },
      signal: controller.signal,
    });
    return classifyAuthProbe({ status: res.status });
  } catch {
    return classifyAuthProbe({ networkError: true });
  } finally {
    clearTimeout(timeout);
  }
}

async function readProfileConfig(
  profile: string,
  mode: "optional" | "auth" | "strict" = "optional",
): Promise<Record<string, unknown>> {
  let raw: string;
  try {
    raw = await readFile(profileConfigPath(profile), "utf-8");
  } catch (error) {
    if (mode === "optional" || (error as NodeJS.ErrnoException).code === "ENOENT") return {};
    throw new Error("Cannot read daemon profile");
  }
  // Login can rebuild a malformed Desktop profile. A settings edit must
  // never replace an unreadable profile and lose its authentication data.
  try {
    const parsed = JSON.parse(raw);
    if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) return parsed;
  } catch {
    // Invalid JSON follows the same recovery policy as a non-object root.
  }
  if (mode === "strict") throw new Error("Cannot read daemon profile");
  return {};
}

// Read inside the queue so token rotation and settings changes cannot
// overwrite one another with an earlier snapshot of the profile.
async function patchProfileConfig(
  profile: string,
  patch: Record<string, unknown>,
  mode: "auth" | "strict",
): Promise<void> {
  const op = async () => {
    const cfg = { ...await readProfileConfig(profile, mode), ...patch };
    await mkdir(profileDir(profile), { recursive: true });
    await writeFile(
      profileConfigPath(profile),
      JSON.stringify(cfg, null, 2),
      "utf-8",
    );
  };
  const next = configWriteChain.catch(() => {}).then(op);
  configWriteChain = next.catch(() => {});
  return next;
}

/**
 * Returns the Desktop-owned profile for the current target API URL. Creates
 * the profile's config.json on demand with `server_url` pinned to the target.
 *
 * Returns `null` until the renderer reports its `apiUrl`. There is no profile
 * to act on in that window, and callers must do nothing rather than reach for
 * the user's default CLI profile at `~/.multica/` — neither its files nor its
 * health port.
 */
async function resolveActiveProfile(): Promise<ActiveProfile | null> {
  const target = targetApiBaseUrl;
  if (!target) return null;

  const name = deriveProfileName(target);
  const cfg = await readProfileConfig(name);

  if (cfg.server_url !== target) {
    await patchProfileConfig(name, { server_url: target }, "auth");
    console.log(`[daemon] initialized profile "${name}" → ${target}`);
  }

  return { name };
}

async function ensureActiveProfile(): Promise<ActiveProfile | null> {
  if (activeProfile) return activeProfile;
  // Only a resolved profile is cached; the target URL arrives over IPC shortly
  // after startup, and caching "unresolved" would persist until something
  // happened to invalidate it.
  activeProfile = await resolveActiveProfile();
  return activeProfile;
}

function invalidateActiveProfile(): void {
  activeProfile = null;
  externalDaemonObserved = false;
  recoveryPolicy.reset();
}

function setDesiredDaemonRunning(desired: boolean, explicit = false): void {
  if (desired && desiredRunningBeforeUpdateStop !== null) return;
  if (desired && explicit) autoStartSuppressedAfterQuit = false;
  if (desiredDaemonRunning === desired && !explicit) return;
  desiredDaemonRunning = desired;
  recoveryPolicy.reset();
}

function observeDaemonBoundary(status: DaemonStatus): void {
  if (status.state !== "running") return;
  externalDaemonObserved = status.externallyManaged === true;
  if (externalDaemonObserved) {
    recoveryPolicy.reset();
  }
}

async function fetchHealth(): Promise<DaemonStatus> {
  // While the CLI is being downloaded or has permanently failed, short-circuit
  // polling — there's nothing to probe yet and /health calls would just return
  // "stopped", which would overwrite the correct setup state in the UI.
  if (currentState === "installing_cli" || currentState === "cli_not_found") {
    return { state: currentState };
  }

  const active = await ensureActiveProfile();
  // No profile yet means no daemon of ours to probe. Reporting "stopped" is the
  // honest answer; probing the default port would surface the user's own CLI
  // daemon as if it were Desktop's.
  if (!active) return { state: "stopped" };
  const data = await fetchProfileHealth(active);

  if (!data || data.status !== "running") {
    // A start that never reaches "running" is the symptom; an expired/invalid
    // login is the most common cause and the one with no other signal (the
    // daemon exits before it can serve /health, so we can't read the reason
    // from it). Probe the token once per attempt, after a grace period, to
    // surface a re-login prompt instead of spinning on "starting" forever.
    if (
      currentState === "starting" &&
      !authExpired &&
      !authProbeDone &&
      startingSince !== null &&
      Date.now() - startingSince >= AUTH_PROBE_GRACE_MS
    ) {
      authProbeDone = true;
      if ((await probeTokenValidity(active.name)) === "auth_expired") {
        authExpired = true;
      }
    }
    // Sticky: once login is known-expired, keep reporting it (even after
    // currentState flips away from "starting") until the next start attempt or
    // a successful /health clears the flag.
    if (authExpired) {
      return { state: "auth_expired", profile: active.name };
    }
    // The daemon binds /health before preflight finishes and self-reports
    // "starting" until it's ready. Trust that over our own currentState, so a
    // daemon booting on its own — or started via the CLI — surfaces as
    // "starting" instead of "stopped".
    if (data?.status === "starting") {
      return {
        state: "starting",
        profile: active.name,
      };
    }
    // The CLI can return while the daemon is still in preflight. Once the
    // launch operation has finished, a vanished process must reach the
    // stopped state so normal recovery can take over.
    if (
      currentState === "starting" &&
      (lifecycleOperations.inProgress ||
        // Keep the startup auth grace window: reporting stopped before its
        // probe would let recovery reset the window without detecting expiry.
        (!authProbeDone && startingSince !== null) ||
        !(await daemonProcessIsConfirmedAbsent(active.name)))
    ) {
      return { state: "starting", profile: active.name };
    }
    return {
      state: recoveryPolicy.isPaused ? "recovery_paused" : "stopped",
      profile: active.name,
      externalDaemonObserved,
    };
  }

  // A live, authenticated daemon clears any prior auth-failure verdict so the
  // re-login prompt disappears once the user reconnects.
  authExpired = false;
  startingSince = null;

  // A running daemon whose OS differs from this host's is one we can't drive
  // via the native lifecycle CLI (e.g. Linux-in-WSL2 behind a Windows desktop,
  // reachable only over localhost forwarding). Surface it so the UI disables
  // the auto-start/auto-stop toggles instead of letting them silently no-op,
  // and so before-quit skips a stop that would never land. See #3916.
  const externallyManaged = isDaemonExternallyManaged(
    data.os,
    normalizeHostOS(process.platform),
  );

  // Safety: if we have a target URL and the daemon on our port reports a
  // different server_url, it's not "our" daemon — drop it and re-resolve.
  if (
    targetApiBaseUrl &&
    data.server_url &&
    !urlsMatch(data.server_url, targetApiBaseUrl)
  ) {
    invalidateActiveProfile();
    return { state: "stopped" };
  }

  return {
    state: "running",
    pid: data.pid,
    codexInheritUserHooks: data.codex_inherit_user_hooks,
    codexHooksEnvOverride: data.codex_hooks_env_override,
    uptime: data.uptime,
    daemonId: data.daemon_id,
    deviceName: data.device_name,
    agents: data.agents ?? [],
    workspaceCount: Array.isArray(data.workspaces)
      ? data.workspaces.length
      : 0,
    activeTaskCount:
      typeof data.active_task_count === "number" &&
      Number.isFinite(data.active_task_count) &&
      data.active_task_count >= 0
        ? Math.floor(data.active_task_count)
        : 0,
    runningTaskCount:
      typeof data.running_task_count === "number" &&
      Number.isFinite(data.running_task_count) &&
      data.running_task_count >= 0
        ? Math.floor(data.running_task_count)
        : 0,
    ...(data.active_tasks !== undefined
      ? { activeTasks: parseHealthTaskSummaries(data.active_tasks, "running") ?? [] }
      : {}),
    ...(data.recent_tasks !== undefined
      ? { recentTasks: parseHealthTaskSummaries(data.recent_tasks, "completed") ?? [] }
      : {}),
    profile: active.name,
    serverUrl: data.server_url,
    externallyManaged,
  };
}

// Resolve the target in the main process. The renderer supplies only a
// stale-view guard, never a path or an arbitrary daemon configuration key.
async function codexHooks(profile: string, enabled?: boolean): Promise<CodexHookSetting> {
  const status = await fetchHealth();
  if (!profile || status.profile !== profile || status.externallyManaged ||
      !targetApiBaseUrl || deriveProfileName(targetApiBaseUrl) !== profile) {
    throw new Error("Daemon profile unavailable");
  }
  const env = desktopSpawnEnv().MULTICA_CODEX_INHERIT_USER_HOOKS?.trim().toLowerCase();
  const override = env && ["1", "on", "yes", "true"].includes(env) ? true
    : env && ["0", "off", "no", "false"].includes(env) ? false : undefined;
  const managed = status.codexHooksEnvOverride || override !== undefined;
  if (enabled !== undefined) {
    if (typeof enabled !== "boolean" || managed ||
        (status.state === "running" && status.codexInheritUserHooks === undefined)) {
      throw new Error("Cannot update Codex hook setting");
    }
    await patchProfileConfig(profile, { codex_inherit_user_hooks: enabled }, "strict");
    return { enabled, managed: false };
  }
  await configWriteChain;
  const cfg = await readProfileConfig(profile, "strict");
  const saved = cfg.codex_inherit_user_hooks === true;
  return {
    enabled: managed ? status.codexInheritUserHooks ?? override ?? saved : saved,
    managed,
  };
}

function findCliOnPath(): string | null {
  const candidates = process.platform === "win32" ? ["multica.exe"] : ["multica"];
  const paths = (process.env["PATH"] ?? "").split(
    process.platform === "win32" ? ";" : ":",
  );
  if (process.platform === "darwin") {
    paths.push("/opt/homebrew/bin", "/usr/local/bin");
  }
  for (const name of candidates) {
    for (const dir of paths) {
      const full = join(dir, name);
      if (existsSync(full)) return full;
    }
  }
  return null;
}

/**
 * Returns the path to the CLI binary bundled inside the Desktop app.
 *
 * - Dev (`electron-vite dev`): `app.getAppPath()` → `apps/desktop`, resolving
 *   to `apps/desktop/resources/bin/multica`. `bundle-cli.mjs` populates this
 *   before dev starts, so iterating on Go changes is "make build → restart".
 * - Packaged: `app.getAppPath()` → `<Multica.app>/Contents/Resources/app.asar`.
 *   electron-builder's `asarUnpack: resources/**` extracts the binary to
 *   `app.asar.unpacked/`, so we swap the path segment to execute it.
 */
function bundledCliPath(): string {
  const binName = process.platform === "win32" ? "multica.exe" : "multica";
  return join(app.getAppPath(), "resources", "bin", binName).replace(
    "app.asar",
    "app.asar.unpacked",
  );
}

async function probeCliBinary(
  bin: string,
  source: "bundled" | "managed" | "path",
): Promise<string | null> {
  try {
    const stdout = await new Promise<string>((resolve, reject) => {
      execFile(
        bin,
        ["version", "--output", "json"],
        { timeout: 5_000 },
        (err, out) => {
          if (err) reject(err);
          else resolve(out);
        },
      );
    });
    const parsed = JSON.parse(stdout) as { version?: string };
    if (typeof parsed.version === "string" && parsed.version.length > 0) {
      return parsed.version;
    }
    console.warn(
      `[daemon] ignoring ${source} CLI at ${bin}: version output was missing or invalid`,
    );
    return null;
  } catch (err) {
    console.warn(`[daemon] ignoring ${source} CLI at ${bin}:`, err);
    return null;
  }
}

/**
 * Returns a usable `multica` binary path. Priority:
 *   1. Cached result from a previous successful resolve.
 *   2. Bundled binary shipped with the Desktop app (`bundle-cli.mjs`).
 *   3. Managed binary already installed in userData (`managedCliPath`).
 *   4. Download + install latest release into userData.
 *   5. `multica` on PATH (dev convenience / user-installed via brew).
 * Returns `null` only when all of the above fail.
 *
 * Bundled is preferred so Desktop iterates in lockstep with Go changes in
 * the same repo — avoids the 404 / stale-API problem when the Desktop's
 * TS side is ahead of the last published CLI release.
 *
 * This function is idempotent and safe to call concurrently — in-flight
 * installs are de-duplicated via `cliResolvePromise`.
 */
async function resolveCliBinary(): Promise<string | null> {
  if (quitting) return cachedCliBinary ?? null;
  if (cachedCliBinary !== undefined) return cachedCliBinary;
  if (cliResolvePromise) return cliResolvePromise;

  cliResolvePromise = (async () => {
    const bundled = bundledCliPath();
    if (existsSync(bundled)) {
      const version = await probeCliBinary(bundled, "bundled");
      if (version) {
        console.log(`[daemon] using bundled CLI at ${bundled}`);
        cachedCliBinary = bundled;
        cachedCliBinaryVersion = version;
        return bundled;
      }
    }

    const managed = managedCliPath();
    if (existsSync(managed)) {
      const version = await probeCliBinary(managed, "managed");
      if (version) {
        cachedCliBinary = managed;
        cachedCliBinaryVersion = version;
        return managed;
      }
    }

    try {
      const installed = await ensureManagedCli({
        forceInstall: existsSync(managed),
      });
      const version = await probeCliBinary(installed, "managed");
      if (version) {
        cachedCliBinary = installed;
        cachedCliBinaryVersion = version;
        return installed;
      }
      console.warn(
        `[daemon] managed CLI at ${installed} failed validation after install`,
      );
    } catch (err) {
      console.warn("[daemon] CLI auto-install failed, falling back to PATH:", err);
    }

    const onPath = findCliOnPath();
    if (onPath) {
      const version = await probeCliBinary(onPath, "path");
      if (version) {
        cachedCliBinary = onPath;
        cachedCliBinaryVersion = version;
        return onPath;
      }
    }

    cachedCliBinary = null;
    cachedCliBinaryVersion = null;
    return null;
  })();

  try {
    return await cliResolvePromise;
  } finally {
    cliResolvePromise = null;
  }
}

/**
 * Reads the version of the currently resolved CLI binary. Cached for the
 * process lifetime — the bundled binary doesn't change after bundle time.
 * Returns null on any failure (unknown `go` at bundle time, broken binary,
 * wrong-arch bundled binary, etc.) so callers can fail open.
 */
async function getCliBinaryVersion(): Promise<string | null> {
  if (cachedCliBinaryVersion !== undefined) return cachedCliBinaryVersion;
  const bin = await resolveCliBinary();
  if (!bin) {
    cachedCliBinaryVersion = null;
    return null;
  }
  cachedCliBinaryVersion = await probeCliBinary(bin, "path");
  return cachedCliBinaryVersion;
}

/**
 * Compares the running daemon's `cli_version` against the CLI binary we
 * would use to spawn a new one, and restarts only when safe. The decision
 * logic itself is in `version-decision.ts` (pure, unit-tested); this
 * wrapper handles the async plumbing and side effects.
 *
 * Restart is only fired when ALL of:
 *   - a daemon is actually running on the active profile's port
 *   - both sides report a version and the strings differ
 *   - `active_task_count` is 0 (no in-flight agent work would be killed)
 *
 * On a confirmed mismatch while the daemon is busy, `pendingVersionRestart`
 * is set; the poll loop retries this function on each 5s tick and will fire
 * the restart as soon as the daemon drains.
 */
async function ensureRunningDaemonVersionMatches(): Promise<
  "restarted" | "deferred" | "ok" | "not_running"
> {
  if (quitting || autoStartSuppressedAfterQuit) return "deferred";
  const active = await ensureActiveProfile();
  if (!active) return "not_running";
  const running = await fetchProfileHealth(active);

  // Don't try to version-match a daemon we can't restart (e.g. WSL2). Treat it
  // as up-to-date — restartDaemon would no-op anyway, and skipping here avoids
  // a misleading "restarting daemon" log on every auto-start. #3916.
  if (isDaemonExternallyManaged(running?.os, normalizeHostOS(process.platform))) {
    pendingVersionRestart = false;
    return "ok";
  }

  const bundled = await getCliBinaryVersion();
  if (
    quitting ||
    autoStartSuppressedAfterQuit ||
    desiredRunningBeforeUpdateStop !== null
  ) {
    pendingVersionRestart = true;
    return "deferred";
  }
  const action = decideVersionAction(bundled, running);

  switch (action) {
    case "not_running":
      pendingVersionRestart = false;
      return "not_running";
    case "ok":
      pendingVersionRestart = false;
      return "ok";
    case "defer": {
      if (!pendingVersionRestart) {
        const activeTasks = running?.active_task_count ?? 0;
        console.log(
          `[daemon] CLI version mismatch (bundled=${bundled} running=${running?.cli_version}); deferring restart until ${activeTasks} active task(s) finish`,
        );
      }
      pendingVersionRestart = true;
      return "deferred";
    }
    case "restart":
      console.log(
        `[daemon] CLI version mismatch (bundled=${bundled} running=${running?.cli_version}) — restarting daemon`,
      );
      pendingVersionRestart = false;
      await restartDaemon();
      return "restarted";
  }
}

/**
 * Exchange the user's JWT for a long-lived PAT via POST /api/tokens. The
 * daemon needs a PAT (or `mul_` / `mdt_` token) because JWTs expire in 30
 * days and signatures are tied to a specific backend instance.
 */
async function mintPat(jwt: string): Promise<string> {
  if (!targetApiBaseUrl) {
    throw new Error("mint PAT: target API URL not set");
  }
  const url = `${targetApiBaseUrl.replace(/\/+$/, "")}/api/tokens`;
  const res = await net.fetch(url, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      Authorization: `Bearer ${jwt}`,
    },
    // Omit expires_in_days → server treats as null → non-expiring PAT.
    body: JSON.stringify({ name: "Multica Desktop" }),
  });
  if (!res.ok) {
    const body = await res.text().catch(() => "");
    // Attach the status so callers can tell a genuine auth rejection (401 — the
    // session token is dead) apart from a transient failure (5xx, etc.) without
    // string-matching the message.
    throw Object.assign(
      new Error(`mint PAT failed: ${res.status} ${res.statusText} ${body}`),
      { status: res.status },
    );
  }
  const data = (await res.json()) as { token?: unknown };
  if (typeof data.token !== "string" || !data.token.startsWith("mul_")) {
    throw new Error("mint PAT: response missing token");
  }
  return data.token;
}

/**
 * Ensure the active profile's config.json has a usable token for the daemon.
 *
 * - Input from the renderer is the user's JWT (from localStorage) plus the
 *   current user's id, so we can detect session changes.
 * - If the profile already has a cached PAT (`mul_...`) AND the sidecar user
 *   id matches the caller, reuse it — minting fresh on every launch would
 *   accumulate garbage in the user's tokens page.
 * - On user mismatch (or first run) call POST /api/tokens with the JWT to
 *   mint a fresh PAT, overwriting any stale cached PAT. This is the critical
 *   path: without it, a previous user's PAT would be used by a new session.
 * - If the caller happens to pass a PAT directly, write it through.
 * - Reports a user mismatch to the caller; the IPC boundary owns the gated
 *   restart so internal callers such as reauthenticate never re-enter it.
 */
async function syncToken(
  tokenFromRenderer: string,
  userId: string,
): Promise<{ active: ActiveProfile; userChanged: boolean }> {
  const active = await ensureActiveProfile();
  if (!active) {
    // Writing here would land the token and server_url in the user's default
    // CLI config. The renderer awaits setTargetApiUrl before calling this, so
    // reaching this branch is a real error rather than a normal startup race.
    throw new Error("daemon profile is not resolved yet; token sync skipped");
  }
  const config = await readProfileConfig(active.name);
  const previousUserId = await readProfileUserId(active.name);
  const userChanged = Boolean(previousUserId) && previousUserId !== userId;
  const sameUserWithCachedPat =
    !userChanged &&
    previousUserId === userId &&
    typeof config.token === "string" &&
    config.token.startsWith("mul_");

  let finalToken: string;
  if (tokenFromRenderer.startsWith("mul_")) {
    finalToken = tokenFromRenderer;
  } else if (sameUserWithCachedPat) {
    finalToken = config.token as string;
  } else {
    try {
      finalToken = await mintPat(tokenFromRenderer);
      console.log(
        `[daemon] minted PAT for profile "${active.name}" (user_changed=${userChanged})`,
      );
    } catch (err) {
      console.error("[daemon] failed to mint PAT:", err);
      throw err;
    }
  }

  await patchProfileConfig(active.name, {
    token: finalToken,
    ...(targetApiBaseUrl ? { server_url: targetApiBaseUrl } : {}),
  }, "auth");
  await writeProfileUserId(active.name, userId);

  return { active, userChanged };
}

async function restartDaemonAfterUserSwitch(
  active: ActiveProfile,
): Promise<void> {
  // If we just rotated credentials onto a running daemon, restart it so the
  // in-memory token in the Go process matches the new config.
  const existing = await fetchProfileHealth(active);
  if (daemonStatusAlive(existing?.status)) {
    // Restart whether it's "running" or still "starting" — a booting daemon
    // already loaded the old token at startup, so it must be restarted to
    // pick up the rotated credentials.
    console.log(
      "[daemon] user switched — restarting daemon with new credentials",
    );
    // Credential rotation is a one-shot login intent, not poll-driven
    // maintenance: wait for bootstrap/recovery instead of dropping it.
    const restarted = await lifecycleOperations.runForeground(() =>
      restartDaemon(),
    );
    if (!restarted.success) {
      console.warn(
        `[daemon] restart-on-user-switch failed: ${restarted.error ?? "unknown error"}`,
      );
    }
  }
}

async function loadPrefs(): Promise<DaemonPrefs> {
  try {
    const raw = await readFile(PREFS_PATH, "utf-8");
    const parsed = JSON.parse(raw);
    return { ...DEFAULT_PREFS, ...parsed };
  } catch {
    return { ...DEFAULT_PREFS };
  }
}

async function savePrefs(prefs: DaemonPrefs): Promise<void> {
  const dir = join(homedir(), ".multica");
  await mkdir(dir, { recursive: true });
  await writeFile(PREFS_PATH, JSON.stringify(prefs, null, 2), "utf-8");
}

async function clearToken(): Promise<void> {
  const active = await ensureActiveProfile();
  // Nothing of ours to clear yet, and the default CLI profile is not ours to
  // strip a token from.
  if (!active) return;
  const config = await readProfileConfig(active.name);
  if ("token" in config) {
    await patchProfileConfig(active.name, { token: undefined }, "auth");
  }
  // Always drop the sidecar so a subsequent syncToken from any user is
  // treated as a fresh mint, not a reuse of a stale cached PAT.
  await removeProfileUserId(active.name);
}

// Result of a user-initiated daemon re-authentication. The distinction matters:
// only `session_invalid` justifies signing the user out of the whole app; a
// `transient` failure must keep them logged in so they can retry.
export type ReauthResult =
  | { ok: true }
  | { ok: false; reason: "session_invalid" }
  | { ok: false; reason: "transient"; message: string };

function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

/**
 * Recover the local daemon from the "auth_expired" state. Drops the stale
 * cached PAT, mints a fresh one from the current session token, and restarts
 * the daemon so it loads the new credential.
 *
 * Failures are classified rather than collapsed: a 401 from the mint means the
 * session token itself is dead (`session_invalid` → the renderer drives a full
 * re-login); anything else — mint 5xx, a network blip, a config write error, a
 * restart hiccup — is `transient`, leaving the user signed in so they can retry.
 * This mirrors the conservative classification the startup probe already uses.
 */
async function reauthenticate(
  token: string,
  userId: string,
): Promise<ReauthResult> {
  try {
    await clearToken();
    // syncToken mints a fresh PAT because clearToken just removed any cache.
    await syncToken(token, userId);
  } catch (err) {
    if (isAuthStatusError(err)) return { ok: false, reason: "session_invalid" };
    return { ok: false, reason: "transient", message: errorMessage(err) };
  }
  const restart = await restartDaemon();
  if (!restart.success) {
    return {
      ok: false,
      reason: "transient",
      message: restart.error ?? getDaemonErrorCopy(currentLanguage()).failedToRestartDaemon,
    };
  }
  return { ok: true };
}

function successfulRuntimeProbe(
  providers: string[],
  daemonRunning: boolean,
): Extract<LocalRuntimeProbe, { probeResult: "success" }> {
  const providerSummary: Record<string, number> = {};
  for (const rawProvider of providers) {
    const provider = rawProvider.trim().toLowerCase();
    if (!/^[a-z0-9][a-z0-9_-]{0,63}$/.test(provider)) continue;
    providerSummary[provider] = (providerSummary[provider] ?? 0) + 1;
  }
  const runtimeCount = Object.values(providerSummary).reduce(
    (sum, count) => sum + count,
    0,
  );
  return {
    probeResult: "success",
    runtimeCount,
    providerSummary,
    onlineCount: daemonRunning ? runtimeCount : 0,
    offlineCount: daemonRunning ? 0 : runtimeCount,
  };
}

async function probeLocalRuntimes(): Promise<LocalRuntimeProbe> {
  const health = await fetchHealth();
  if (health.state === "running") {
    return successfulRuntimeProbe(health.agents ?? [], true);
  }

  const bin = await resolveCliBinary();
  if (!bin) return { probeResult: "error" };
  const active = await ensureActiveProfile();
  if (!active) return { probeResult: "error" };
  return new Promise((resolve) => {
    execFile(
      bin,
      ["daemon", "probe-runtimes", ...profileArgs(active.name)],
      { timeout: 15_000, env: desktopSpawnEnv(), maxBuffer: 64 * 1024 },
      (error, stdout) => {
        if (error) {
          resolve({ probeResult: "error" });
          return;
        }
        try {
          const parsed = JSON.parse(stdout) as {
            probe_result?: unknown;
            runtime_count?: unknown;
            provider_summary?: unknown;
          };
          if (
            parsed.probe_result !== "success" ||
            typeof parsed.runtime_count !== "number" ||
            !parsed.provider_summary ||
            typeof parsed.provider_summary !== "object" ||
            Array.isArray(parsed.provider_summary)
          ) {
            resolve({ probeResult: "error" });
            return;
          }
          const providers: string[] = [];
          for (const [provider, count] of Object.entries(
            parsed.provider_summary as Record<string, unknown>,
          )) {
            if (
              !Number.isInteger(count) ||
              (count as number) < 0 ||
              (count as number) > 1000
            ) {
              resolve({ probeResult: "error" });
              return;
            }
            providers.push(...Array<string>(count as number).fill(provider));
          }
          const probe = successfulRuntimeProbe(providers, false);
          resolve(
            probe.runtimeCount === parsed.runtime_count
              ? probe
              : { probeResult: "error" },
          );
        } catch {
          resolve({ probeResult: "error" });
        }
      },
    );
  });
}

// Env passed to every CLI child so the daemon process knows it was spawned
// by the Desktop app. The server uses this to mark runtimes as managed and
// hide CLI self-update UI. Computed lazily so it picks up the PATH fix
// applied by fix-path in main/main-app.ts — as a top-level const it would
// snapshot process.env at import time, before that block runs.
function desktopSpawnEnv(): NodeJS.ProcessEnv {
  return daemonSpawnEnv(process.env);
}

function scheduleStatusRefresh(): void {
  setTimeout(() => void pollOnce(), 0);
}

async function startDaemon(
  recoveryProfile?: ActiveProfile,
): Promise<{ success: boolean; error?: string }> {
  if (desiredRunningBeforeUpdateStop !== null) return updateInProgressResult();
  if (quitting) return { success: false, error: getDaemonErrorCopy(currentLanguage()).appQuitting };
  const bin = await resolveCliBinary();
  if (!bin) return { success: false, error: getDaemonErrorCopy(currentLanguage()).cliNotInstalled };

  const active = await ensureActiveProfile();
  if (!active) {
    return { success: false, error: getDaemonErrorCopy(currentLanguage()).waitingServiceAddress };
  }
  if (
    recoveryProfile &&
    !recoveryStartAllowed({
      desiredRunning: desiredDaemonRunning,
      externalDaemonObserved,
      expected: recoveryProfile,
      current: active,
    })
  ) {
    return { success: false, error: getDaemonErrorCopy(currentLanguage()).recoverySuperseded };
  }
  const existing = await fetchProfileHealth(active);
  if (daemonStatusAlive(existing?.status)) {
    // A daemon is already up ("running") or booting ("starting") on this port —
    // don't spawn a second one (the CLI rejects that as "already running").
    // Let polling track it through to "running".
    externalDaemonObserved = isDaemonExternallyManaged(
      existing?.os,
      normalizeHostOS(process.platform),
    );
    scheduleStatusRefresh();
    return { success: true };
  }
  if (
    recoveryProfile &&
    !recoveryStartAllowed({
      desiredRunning: desiredDaemonRunning,
      externalDaemonObserved,
      expected: recoveryProfile,
      current: active,
    })
  ) {
    return { success: false, error: getDaemonErrorCopy(currentLanguage()).recoverySuperseded };
  }

  if (desiredRunningBeforeUpdateStop !== null) return updateInProgressResult();
  if (quitting) return { success: false, error: getDaemonErrorCopy(currentLanguage()).appQuitting };
  if (recoveryProfile) recoveryPolicy.recordRecoveryAttempt(Date.now());
  currentState = "starting";
  // Begin a fresh auth-probe window for this attempt.
  startingSince = Date.now();
  authProbeDone = false;
  authExpired = false;
  sendStatus({ state: "starting" });

  const args = ["daemon", "start", ...profileArgs(active.name)];

  return new Promise((resolve) => {
    execFile(
      bin,
      args,
      { timeout: DAEMON_START_EXEC_TIMEOUT_MS, env: desktopSpawnEnv() },
      (err) => {
        if (err) {
          currentState = "stopped";
          sendStatus({ state: "stopped" });
          resolve({ success: false, error: err.message });
          return;
        }
        // Stay in "starting" until pollOnce confirms /health — the CLI
        // returning 0 only means the supervisor was spawned, not that the
        // daemon process is already listening.
        scheduleStatusRefresh();
        resolve({ success: true });
      },
    );
  });
}

/**
 * Fresh boundary preflight for stop/restart: read the active profile's CURRENT
 * /health and decide whether the daemon runs somewhere the app can't drive
 * (WSL2 etc.). Done per call rather than off the poll cache, so a lifecycle op
 * never shells out to a CLI that can't reach the daemon's process — even on
 * paths that didn't just poll (e.g. restart-on-user-switch in syncToken, which
 * calls restartDaemon directly). See #3916.
 */
async function lifecycleBlockedByForeignDaemon(): Promise<boolean> {
  const active = await ensureActiveProfile();
  if (!active) return false;
  return daemonLifecycleUnreachable(
    async () => (await fetchProfileHealth(active))?.os,
    normalizeHostOS(process.platform),
  );
}

async function stopDaemon(
  // `preflighted`: the caller just read /health and may act on that reading.
  options: { force?: boolean; signal?: AbortSignal; preflighted?: boolean } = {},
): Promise<{ success: boolean; error?: string }> {
  const { signal } = options;
  if (signal?.aborted) return { success: true };
  // Central lifecycle guard: a daemon running in an environment we can't drive
  // (e.g. Linux in WSL2 behind a Windows desktop) can't be stopped by the
  // native CLI — it would act on the host process namespace and no-op, while
  // still flipping our state to "stopped". Bail as a successful no-op so every
  // caller (logout, quit, restart, the Runtime card) is covered in one place
  // rather than each remembering to check. Preflighted against live /health so
  // it holds even when no poll ran first. #3916.
  if (!options.preflighted && await lifecycleBlockedByForeignDaemon()) return { success: true };

  const bin = await resolveCliBinary();
  if (!bin) return { success: false, error: getDaemonErrorCopy(currentLanguage()).cliNotInstalled };

  const active = await ensureActiveProfile();
  if (!active) return { success: true };
  // A queued update stop can expire while resolving the CLI/profile/preflight.
  if (signal?.aborted) return { success: true };
  currentState = "stopping";
  // An explicit stop is a clean reset — drop any pending auth-failure verdict.
  authExpired = false;
  startingSince = null;
  sendStatus({ state: "stopping" });

  const args = ["daemon", "stop", ...(options.force ? ["--force"] : []), ...profileArgs(active.name)];

  return new Promise((resolve) => {
    // The CLI's forced stop includes the existing 40s shutdown budget.
    execFile(bin, args, { timeout: options.force ? 55_000 : 15_000 }, (err) => {
      if (err) {
        resolve({ success: false, error: err.message });
      } else {
        resolve({ success: true });
      }
      currentState = "stopped";
      sendStatus({ state: "stopped" });
    });
  });
}

async function restartDaemon(): Promise<{ success: boolean; error?: string }> {
  if (desiredRunningBeforeUpdateStop !== null) return updateInProgressResult();
  if (quitting) return { success: false, error: getDaemonErrorCopy(currentLanguage()).appQuitting };
  // Same central, live-preflighted guard as stopDaemon: we can neither stop nor
  // start a daemon we don't manage, so don't try (user-switch, reauth,
  // first-workspace, and any future restart caller all route through here).
  // #3916.
  if (await lifecycleBlockedByForeignDaemon()) return { success: true };
  const stopResult = await stopDaemon();
  if (!stopResult.success) return stopResult;
  return startDaemon();
}

async function daemonPidIsConfirmedAbsent(profile: string): Promise<boolean> {
  try {
    const raw = await readFile(profilePidPath(profile), "utf-8");
    const pid = parseDaemonPid(raw);
    if (pid === null) {
      console.warn(
        `[daemon] recovery deferred: ${profilePidPath(profile)} is invalid`,
      );
      return false;
    }
    return !daemonProcessExists(pid);
  } catch (err) {
    if (
      err &&
      typeof err === "object" &&
      "code" in err &&
      err.code === "ENOENT"
    ) {
      return true;
    }
    console.warn("[daemon] recovery deferred: unable to read daemon PID:", err);
    return false;
  }
}

async function daemonProcessIsConfirmedAbsent(profile: string): Promise<boolean> {
  const record = await readDaemonPortRecord(profile);
  return await daemonPidIsConfirmedAbsent(profile)
    && !(record && daemonProcessExists(record.pid));
}

async function attemptDaemonRecovery(active: ActiveProfile): Promise<void> {
  const startAllowed = () =>
    recoveryStartAllowed({
      desiredRunning: desiredDaemonRunning,
      externalDaemonObserved,
      expected: active,
      current: activeProfile,
    });
  const outcome = await runDaemonRecoveryAttempt({
    startAllowed,
    // A normal UI poll intentionally gives up after 2s. Before treating that
    // as process death, use an independent longer probe so a busy daemon is
    // not restarted merely because one health request was slow.
    confirmAlive: async () => {
      const health = await fetchProfileHealth(active, RECOVERY_HEALTH_PROBE_TIMEOUT_MS);
      if (!daemonStatusAlive(health?.status)) return false;
      externalDaemonObserved = isDaemonExternallyManaged(
        health?.os,
        normalizeHostOS(process.platform),
      );
      recoveryPolicy.observe({
        desiredRunning: desiredDaemonRunning,
        externalDaemonObserved,
        lifecycleBusy: lifecycleOperations.inProgress,
        state: health?.status === "running" ? "running" : "starting",
        now: Date.now(),
      });
      scheduleStatusRefresh();
      return true;
    },
    pidConfirmedAbsent: () => daemonPidIsConfirmedAbsent(active.name),
    recordPidDeferral: () => recoveryPolicy.recordPidDeferral(Date.now()),
    recordPidAbsent: () => recoveryPolicy.recordPidAbsent(),
    // Force-kill leaves daemon.pid behind, and Windows can reuse the number
    // for another process. After three spaced deferrals, let the CLI recheck
    // health and attempt the start; an occupied port then fails safely into
    // the normal retry backoff and absolute budget.
    onPidFallback: () =>
      console.warn(
        "[daemon] daemon PID stayed unverifiable; proceeding through CLI safety checks",
      ),
    start: () => {
      console.warn("[daemon] managed daemon disappeared; attempting recovery");
      return startDaemon(active);
    },
    desiredRunning: () => desiredDaemonRunning,
    stop: () => stopDaemon(),
  });

  if (outcome.kind === "alive") {
    console.log("[daemon] recovery cancelled: longer health probe succeeded");
  } else if (outcome.kind === "pid_deferred") {
    console.warn(
      "[daemon] recovery deferred: daemon PID is still alive or could not be verified",
    );
  } else if (outcome.kind === "start_failed") {
    console.warn(
      `[daemon] recovery failed: ${outcome.error ?? "unknown error"}`,
    );
  }
}

function recoveryDecision(status: DaemonStatus) {
  return recoveryPolicy.observe({
    desiredRunning: desiredDaemonRunning,
    externalDaemonObserved,
    lifecycleBusy: lifecycleOperations.inProgress,
    state: status.state,
    now: Date.now(),
  });
}

async function pollOnce(): Promise<void> {
  if (quitting || statusPollInProgress) return;
  statusPollInProgress = true;
  try {
    const status = await fetchHealth();
    if (quitting) return;
    currentState = status.state;
    observeDaemonBoundary(status);
    const decision = recoveryDecision(status);
    sendStatus(
      decision === "pause" ? { ...status, state: "recovery_paused" } : status,
    );
    if (decision === "confirm") {
      const active = await ensureActiveProfile();
      if (active) {
        // Recovery can spend 10s confirming health plus 60s in the CLI start.
        // Do not hold the poll lock across it: startDaemon publishes
        // "starting" immediately, and subsequent polls keep that visible.
        void lifecycleOperations
          .runBackground(() => attemptDaemonRecovery(active))
          .catch((err) => {
            console.warn("[daemon] background recovery failed:", err);
          });
      }
    }
    // Retry a deferred version-mismatch restart once the daemon drains. Route
    // it through the same singleflight guard as user and recovery operations.
    if (pendingVersionRestart && status.state === "running") {
      void lifecycleOperations
        .runBackground(() => ensureRunningDaemonVersionMatches())
        .catch((err) => {
          console.warn("[daemon] deferred version restart failed:", err);
        });
    }
  } finally {
    statusPollInProgress = false;
  }
}

function startPolling(): void {
  if (quitting || statusPollTimer || desiredRunningBeforeUpdateStop !== null) return;
  void pollOnce();
  statusPollTimer = setInterval(() => void pollOnce(), POLL_INTERVAL_MS);
}

/**
 * Ensures the CLI binary is available, then transitions into the normal
 * stopped/running state machine. Called once at startup and again on
 * user-triggered `daemon:retry-install`.
 */
async function bootstrapCli(): Promise<void> {
  const bin = await resolveCliBinary();
  if (!bin) {
    currentState = "cli_not_found";
    sendStatus({ state: "cli_not_found" });
    return;
  }
  currentState = "stopped";
  sendStatus({ state: "stopped" });
  startPolling();
}

function stopPolling(): void {
  if (statusPollTimer) {
    clearInterval(statusPollTimer);
    statusPollTimer = null;
  }
}

const LOG_TAIL_INITIAL_WINDOW_BYTES = 32 * 1024;
const LOG_TAIL_INITIAL_LINES = 200;
const LOG_TAIL_POLL_MS = 500;

async function readLogRange(
  path: string,
  startAt: number,
  length: number,
): Promise<string> {
  const handle = await open(path, "r");
  try {
    const buffer = Buffer.alloc(length);
    const { bytesRead } = await handle.read(buffer, 0, length, startAt);
    return buffer.subarray(0, bytesRead).toString("utf-8");
  } finally {
    await handle.close();
  }
}

function sendLines(win: BrowserWindow, text: string): void {
  if (win.isDestroyed()) return;
  const lines = text.split("\n").filter((line) => line.length > 0);
  for (const line of lines) {
    win.webContents.send("daemon:log-line", line);
  }
}

// Cross-platform tail -f replacement: read the tail of the file once, then
// poll its stat with fs.watchFile and forward any new bytes since the last
// known offset. watchFile works on macOS, Linux, and Windows; spawn("tail")
// would silently fail on Windows.
function startLogTail(win: BrowserWindow): void {
  stopLogTail();
  void attachLogTail(win, logTailGeneration);
}

async function attachLogTail(
  win: BrowserWindow,
  generation: number,
  retryCount = 0,
): Promise<void> {
  const isCurrent = () => generation === logTailGeneration && !win.isDestroyed();
  try {
    const active = await ensureActiveProfile();
    if (!isCurrent()) return;
    // Before the renderer reports its apiUrl there is no Desktop-owned profile
    // yet, and therefore no log file of ours to tail. Retry rather than reach
    // for the default profile's log.
    const logPath = active ? profileLogPath(active.name) : null;
    if (!logPath || !existsSync(logPath)) {
      if (retryCount < LOG_TAIL_MAX_RETRIES) {
        logTailRetryTimer = setTimeout(() => {
          logTailRetryTimer = undefined;
          if (isCurrent()) void attachLogTail(win, generation, retryCount + 1);
        }, LOG_TAIL_RETRY_MS);
      }
      return;
    }

    const initialStats = await stat(logPath);
    if (!isCurrent()) return;
    let position = initialStats.size;
    const windowBytes = Math.min(
      initialStats.size,
      LOG_TAIL_INITIAL_WINDOW_BYTES,
    );
    const startAt = initialStats.size - windowBytes;
    if (windowBytes > 0) {
      const text = await readLogRange(logPath, startAt, windowBytes);
      if (!isCurrent()) return;
      const lines = text
        .split("\n")
        .filter((line) => line.length > 0)
        .slice(-LOG_TAIL_INITIAL_LINES);
      for (const line of lines) {
        win.webContents.send("daemon:log-line", line);
      }
    }

    const listener: StatsListener = (curr) => {
      if (generation !== logTailGeneration) return;
      if (win.isDestroyed()) {
        stopLogTail();
        return;
      }
      // File rotated/truncated — restart from the new beginning.
      if (curr.size < position) position = 0;
      if (curr.size === position) return;
      const from = position;
      const length = curr.size - from;
      position = curr.size;
      readLogRange(logPath, from, length)
        .then((text) => {
          if (isCurrent()) sendLines(win, text);
        })
        .catch((err) => {
          console.warn("[daemon] log tail read failed:", err);
        });
    };

    watchFile(logPath, { interval: LOG_TAIL_POLL_MS }, listener);
    logTailWatcher = { path: logPath, listener };
  } catch (err) {
    if (isCurrent()) console.warn("[daemon] log tail initial read failed:", err);
  }
}

function stopLogTail(): void {
  logTailGeneration++;
  clearTimeout(logTailRetryTimer);
  logTailRetryTimer = undefined;
  if (logTailWatcher) {
    unwatchFile(logTailWatcher.path, logTailWatcher.listener);
    logTailWatcher = null;
  }
}

export function prepareDaemonForUpdateInstall(options: {
  interruptActiveTasks: boolean;
}): Promise<DaemonInstallPrep> {
  desiredRunningBeforeUpdateStop ??= desiredDaemonRunning;
  setDesiredDaemonRunning(false);
  stopPolling();
  return prepareDaemonForInstall({
    probe: async () => {
      const active = await ensureActiveProfile();
      if (!active) return null;
      const health = await fetchProfileHealth(active);
      return {
        alive: daemonStatusAlive(health?.status),
        pid: health?.pid,
        activeTasks: health?.active_task_count ?? 0,
        externallyManaged: isDaemonExternallyManaged(health?.os, normalizeHostOS(process.platform)),
      };
    },
    stop: async (signal) => {
      const result = await lifecycleOperations.runForeground(() => stopDaemon({ signal }));
      if (!result.success) throw new Error(result.error ?? "daemon stop failed");
    },
    processExists: daemonProcessExists,
    sleep: (ms) => new Promise((resolve) => setTimeout(resolve, ms)),
  }, options);
}

export function resumeDaemonAfterAbortedUpdateInstall(): void {
  if (desiredRunningBeforeUpdateStop === null) return;
  const desired = desiredRunningBeforeUpdateStop;
  desiredRunningBeforeUpdateStop = null;
  setDesiredDaemonRunning(desired, true);
  startPolling();
}

// Windows keeps the executable locked until the process itself is gone.
async function waitForDaemonExit(pid: number): Promise<void> {
  const deadline = Date.now() + 15_000;
  while (daemonProcessExists(pid)) {
    if (Date.now() >= deadline) throw new Error(getDaemonErrorCopy(currentLanguage()).couldNotStopDaemon);
    await new Promise((resolve) => setTimeout(resolve, 250));
  }
}

async function quitActivity(): Promise<QuitActivity> {
  const active = await ensureActiveProfile();
  if (!active) return { runs: null, environments: null, absent: true };
  return profileActivity(active, await fetchProfileHealth(active));
}

async function profileActivity(active: ActiveProfile, health: HealthPayload | null): Promise<QuitActivity> {
  if (!health && currentState !== "running" && currentState !== "starting"
    && await daemonProcessIsConfirmedAbsent(active.name)) {
    return { runs: 0, environments: false, absent: true };
  }
  const count = health?.active_task_count;
  return {
    runs: health?.status === "running" && typeof count === "number" && Number.isSafeInteger(count) && count >= 0
      ? count : null,
    environments: typeof health?.has_active_environments === "boolean" ? health.has_active_environments : null,
    external: isDaemonExternallyManaged(health?.os, normalizeHostOS(process.platform)),
  };
}

export interface SetupDaemonManagerOptions {
  updater?: Pick<import("./updater").AutoUpdaterController, "quitUpdate" | "quitAfterConfirmation">;
  onStatusChange?: (status: DaemonStatus) => void;
  onPrefsChange?: (prefs: DaemonPrefs) => void;
}

export interface DaemonManagerController {
  start: () => Promise<{ success: boolean; error?: string }>;
  stop: () => Promise<{ success: boolean; error?: string }>;
  restart: () => Promise<{ success: boolean; error?: string }>;
  getStatus: () => Promise<DaemonStatus>;
  getPrefs: () => Promise<DaemonPrefs>;
}

/**
 * `windowGetter` is the main window that hosts dialogs and progress;
 * `statusWindowsGetter` lists every main window that shows daemon status.
 */
export function setupDaemonManager(
  windowGetter: () => BrowserWindow | null,
  statusWindowsGetter: () => readonly BrowserWindow[] = () => {
    const window = windowGetter();
    return window ? [window] : [];
  },
  options: SetupDaemonManagerOptions = {},
): DaemonManagerController {
  getMainWindow = windowGetter;
  getStatusWindows = statusWindowsGetter;
  onDaemonStatusChange = options.onStatusChange ?? null;

  const requestStart = () => {
    if (desiredRunningBeforeUpdateStop !== null) return Promise.resolve(updateInProgressResult());
    externalDaemonObserved = false;
    setDesiredDaemonRunning(true, true);
    return lifecycleOperations.runForeground(() => startDaemon());
  };
  const requestStop = () => {
    if (desiredRunningBeforeUpdateStop !== null) {
      desiredRunningBeforeUpdateStop = false;
      return Promise.resolve({ success: true });
    }
    setDesiredDaemonRunning(false, true);
    return lifecycleOperations.runForeground(() => stopDaemon());
  };
  const requestRestart = () => {
    if (desiredRunningBeforeUpdateStop !== null) return Promise.resolve(updateInProgressResult());
    externalDaemonObserved = false;
    setDesiredDaemonRunning(true, true);
    return lifecycleOperations.runForeground(() => restartDaemon());
  };

  ipcMain.handle("daemon:set-target-api-url", async (_e, url: string) => {
    const normalized = url || null;
    if (targetApiBaseUrl !== normalized) {
      console.log(`[daemon] target API URL set to ${normalized ?? "(none)"}`);
      setDesiredDaemonRunning(false);
      targetApiBaseUrl = normalized;
      invalidateActiveProfile();
      await pollOnce();
    }
  });
  ipcMain.handle("daemon:start", requestStart);
  ipcMain.handle("daemon:stop", requestStop);
  ipcMain.handle("daemon:restart", requestRestart);
  ipcMain.handle("daemon:get-status", () => fetchHealth());
  ipcMain.handle("daemon:codex-hooks", (_event, profile: string, enabled?: boolean) =>
    codexHooks(profile, enabled),
  );
  ipcMain.handle("daemon:probe-runtimes", () => probeLocalRuntimes());
  ipcMain.handle("daemon:focus-environment", (_e, key: unknown) => focusEnvironment(key));
  ipcMain.handle("daemon:get-storage", (_e, opts?: { includeGit?: boolean; refresh?: boolean }) =>
    fetchStorageReport(opts),
  );
  ipcMain.handle("daemon:clean-storage", (_e, req: StorageCleanRequest) => runStorageClean(req));
  ipcMain.handle("daemon:reveal-storage-path", (_e, targetPath: unknown) =>
    revealStoragePath(targetPath),
  );
  // The host's OS name, available regardless of daemon state. The Runtimes
  // page uses it as a fallback identity for "this machine" when no
  // app-managed daemon is reporting a device name (e.g. the daemon runs
  // out-of-band in WSL2). See desktop-runtimes-page.tsx.
  ipcMain.handle("daemon:get-host-name", () => hostname());
  ipcMain.handle(
    "daemon:sync-token",
    async (_event, token: string, userId: string) => {
      const result = await syncToken(token, userId);
      if (result.userChanged) {
        await restartDaemonAfterUserSwitch(result.active);
      }
    },
  );
  ipcMain.handle("daemon:clear-token", () => {
    setDesiredDaemonRunning(false, true);
    return clearToken();
  });
  ipcMain.handle(
    "daemon:reauthenticate",
    async (_event, token: string, userId: string): Promise<ReauthResult> => {
      setDesiredDaemonRunning(true, true);
      return lifecycleOperations.runForeground(() =>
        reauthenticate(token, userId),
      );
    },
  );
  ipcMain.handle("daemon:is-cli-installed", async () => {
    const bin = await resolveCliBinary();
    return bin !== null;
  });
  ipcMain.handle("daemon:retry-install", async () => {
    cachedCliBinary = undefined;
    cliResolvePromise = null;
    // A retry-install may land a new CLI at a different version; drop the
    // cached version string so the next check re-reads the binary.
    cachedCliBinaryVersion = undefined;
    await lifecycleOperations.runForeground(() => bootstrapCli());
  });
  ipcMain.handle("daemon:get-prefs", () => loadPrefs());
  ipcMain.handle(
    "daemon:set-prefs",
    (_event, prefs: Partial<DaemonPrefs>) =>
      loadPrefs().then((cur) => {
        const merged = { ...cur, ...prefs };
        // Changing the preference still affects the next logged-in launch; it
        // does not start/stop the current session. The Settings copy explicitly
        // states that a launched daemon is supervised while Desktop stays open.
        return savePrefs(merged).then(() => {
          options.onPrefsChange?.(merged);
          return merged;
        });
      }),
  );
  ipcMain.handle("daemon:auto-start", async () => {
    const prefs = await loadPrefs();
    if (quitting || autoStartSuppressedAfterQuit) return;
    setDesiredDaemonRunning(prefs.autoStart);
    if (!prefs.autoStart) return;
    // Login auto-start is emitted once per session. Queue it behind bootstrap
    // instead of dropping it like a retryable poll operation.
    await lifecycleOperations.runForeground(async () => {
      if (quitting || autoStartSuppressedAfterQuit) return;
      const bin = await resolveCliBinary();
      if (!bin) return;
      const health = await fetchHealth();
      if (quitting || autoStartSuppressedAfterQuit) return;
      observeDaemonBoundary(health);
      if (health.state === "running") {
        // Daemon is up but may be running an older CLI than the one we just
        // bundled. Restart it so the new binary actually takes effect.
        await ensureRunningDaemonVersionMatches();
        return;
      }
      await startDaemon();
    });
  });

  // One tail at a time, streamed to the window that opened the log view
  // last; a window closing its view does not stop another window's stream.
  ipcMain.on("daemon:start-log-stream", (event) => {
    const win = BrowserWindow.fromWebContents(event.sender);
    if (!win) return;
    logTailOwner = event.sender;
    startLogTail(win);
  });

  ipcMain.on("daemon:stop-log-stream", (event) => {
    if (logTailOwner && logTailOwner !== event.sender) return;
    logTailOwner = null;
    stopLogTail();
  });

  // Reveal the daemon's log file in the user's default editor / Console
  // app. Acts as the escape hatch when the in-app log viewer isn't enough
  // (full history, complex search, copy-to-clipboard at scale).
  ipcMain.handle("daemon:open-log-file", async () => {
    const active = await ensureActiveProfile();
    const logPath = active ? profileLogPath(active.name) : null;
    if (!logPath || !existsSync(logPath)) {
      return { success: false, error: getDaemonErrorCopy(currentLanguage()).logFileNotFound };
    }
    // shell.openPath returns "" on success, error string on failure.
    const error = await shell.openPath(logPath);
    return error === "" ? { success: true } : { success: false, error };
  });

  // First-run CLI install kicks off here. Status bar shows "Setting up…"
  // until the managed binary is on disk (instant on subsequent launches).
  currentState = "installing_cli";
  sendStatus({ state: "installing_cli" });
  void lifecycleOperations.runBackground(() => bootstrapCli());

  let desiredBeforeQuit = false;
  let hiddenQuitWindows: BrowserWindow[] = [];
  const hideQuitWindows = () => {
    hiddenQuitWindows = BrowserWindow.getAllWindows().filter((window) =>
      !window.isDestroyed() && window.isVisible(),
    );
    for (const window of hiddenQuitWindows) window.hide();
  };
  const restoreQuitWindows = () => {
    for (const window of hiddenQuitWindows) {
      if (!window.isDestroyed()) window.show();
    }
    hiddenQuitWindows = [];
  };
  const confirm = async (options: MessageBoxOptions) => {
    const window = getMainWindow();
    const { response, checkboxChecked } = await (window && !window.isDestroyed() && window.isVisible()
      ? dialog.showMessageBox(window, options) : dialog.showMessageBox(options));
    return { confirmed: response !== options.cancelId, checkboxChecked };
  };
  const handleQuit = createDaemonQuitHandler({
    loadPrefs,
    activity: quitActivity,
    update: () => options.updater?.quitUpdate(),
    confirm: (activity, stopping) => confirm(quitConfirmationOptions(currentLanguage(), activity, stopping)),
    skipIdleConfirmation: async () => {
      try {
        await savePrefs({ ...await loadPrefs(), confirmQuitWhenIdle: false });
      } catch (error) {
        console.warn("[daemon] could not save quit preference:", error);
      }
    },
    pause: () => {
      desiredBeforeQuit = desiredDaemonRunning;
      quitting = true;
      setDesiredDaemonRunning(false);
      stopPolling();
    },
    resume: (restoreDesired) => {
      restoreQuitWindows();
      if (!restoreDesired) autoStartSuppressedAfterQuit = true;
      quitting = false;
      setDesiredDaemonRunning(restoreDesired && desiredBeforeQuit);
      startPolling();
      if (!getMainWindow()) app.emit("activate");
    },
    stop: async (approved, install) => {
      const active = await ensureActiveProfile();
      if (!active) return undefined;
      const stopIfApproved = async (): Promise<QuitActivity | undefined> => {
        const health = await fetchProfileHealth(active);
        const current = await profileActivity(active, health);
        if (needsNewApproval(approved, current)) return current;
        if (current.absent || current.external) return undefined;
        if (!cachedCliBinary) throw new Error(getDaemonErrorCopy(currentLanguage()).cliNotAvailable);
        const result = await stopDaemon({ force: true, preflighted: true });
        if (!result.success) throw new Error(result.error ?? getDaemonErrorCopy(currentLanguage()).couldNotStopDaemon);
        if (install && health?.pid) await waitForDaemonExit(health.pid);
        return undefined;
      };
      const window = getMainWindow();
      if (!approved.absent && !approved.external) {
        window?.setProgressBar(2);
        // Make the accepted quit visible even while a prior start or cleanup drains.
        hideQuitWindows();
      }
      try {
        // Reuse the lifecycle queue: an earlier start must finish before stop.
        // Do not queue behind an unresolved CLI installation during quit.
        const changed = cachedCliBinary
          ? await lifecycleOperations.runForeground(stopIfApproved)
          : await stopIfApproved();
        if (changed) restoreQuitWindows();
        return changed;
      } finally {
        if (window && !window.isDestroyed()) window.setProgressBar(-1);
      }
    },
    confirmIgnore: async (error) => {
      console.warn("[daemon] could not stop on quit:", error);
      restoreQuitWindows();
      const active = await ensureActiveProfile();
      const health = active ? await fetchProfileHealth(active) : null;
      const daemonStopped = Boolean(active && !daemonStatusAlive(health?.status)
        && await daemonProcessIsConfirmedAbsent(active.name));
      return (await confirm(quitFailureOptions(currentLanguage(), daemonStopped))).confirmed;
    },
    quit: (install) => {
      stopLogTail();
      if (options.updater) options.updater.quitAfterConfirmation(install);
      else app.quit();
    },
  });
  app.on("before-quit", (event) => {
    // The Windows updater registers first and owns its pending or approved quit.
    if (event.defaultPrevented) return;
    if (desiredRunningBeforeUpdateStop !== null) {
      setDesiredDaemonRunning(false);
      stopPolling();
      stopLogTail();
      return;
    }
    handleQuit(event);
  });

  return {
    start: requestStart,
    stop: requestStop,
    restart: requestRestart,
    getStatus: fetchHealth,
    getPrefs: loadPrefs,
  };
}

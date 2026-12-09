import type {
  DaemonStatus,
  DaemonTaskKind,
  DaemonTaskPhase,
  DaemonTaskSummary,
} from "./daemon-types";
import type { UpdaterDownloadState } from "./updater-types";
import { parseWorkspaceSlug, parseWorkspaceWindowPath } from "./workspace-window";

export const TRAY_ACTIVE_TASKS_REPORT_CHANNEL = "tray:active-tasks:report";
export const TRAY_CANCEL_TASK_CHANNEL = "tray:cancel-task";
export const TRAY_CANCEL_TASK_RESULT_CHANNEL = "tray:cancel-task:result";

export const TRAY_POPOVER_WINDOW_ARG = "--multica-tray-popover";
export const TRAY_POPOVER_GET_STATE_CHANNEL = "tray-popover:get-state";
export const TRAY_POPOVER_STATE_CHANNEL = "tray-popover:state";
export const TRAY_POPOVER_ACTION_CHANNEL = "tray-popover:action";
export const TRAY_POPOVER_RESIZE_CHANNEL = "tray-popover:resize";
export const TRAY_POPOVER_HIDE_CHANNEL = "tray-popover:hide";

export const TRAY_POPOVER_WIDTH = 356;
export const TRAY_POPOVER_MIN_HEIGHT = 160;
export const TRAY_POPOVER_MAX_HEIGHT = 560;

export const MAX_TRAY_ACTIVE_TASKS = 5;
const MAX_REPORTED_TASKS = 10;
const MAX_LABEL_LENGTH = 100;

export interface TrayActiveTaskSummary {
  taskId: string;
  agentName: string;
  title: string;
  identifier?: string;
  workspaceSlug: string;
  path: string;
  kind?: DaemonTaskKind;
  provider?: string;
  phase?: DaemonTaskPhase;
  startedAt?: string;
  completedAt?: string;
  durationMs?: number;
}

export interface TrayPopoverState {
  appName: string;
  locale: string;
  isDark: boolean;
  status: DaemonStatus;
  activeCount: number;
  activeTasks: TrayActiveTaskSummary[];
  recentTasks: TrayActiveTaskSummary[];
  unreadInboxCount: number;
  updateState: UpdaterDownloadState;
  canStopTask: boolean;
}

export type TrayPopoverAction =
  | { type: "focus-app" }
  | { type: "open-task"; task: TrayActiveTaskSummary }
  | { type: "stop-task"; taskId: string; workspaceSlug?: string }
  | { type: "new-issue" }
  | { type: "open-inbox" }
  | { type: "open-daemon-settings" }
  | { type: "open-daemon-logs" }
  | { type: "new-workspace-window" }
  | { type: "start-daemon" }
  | { type: "restart-daemon" }
  | { type: "stop-daemon" }
  | { type: "check-for-updates" }
  | { type: "install-update" }
  | { type: "quit" };

export interface TrayCancelTaskPayload {
  requestId: string;
  taskId: string;
  workspaceSlug?: string;
}

function clampString(value: unknown, maxLen: number): string {
  if (typeof value !== "string") return "";
  const trimmed = value.trim().replace(/\s+/g, " ");
  if (trimmed.length <= maxLen) return trimmed;
  return `${trimmed.slice(0, maxLen - 1)}…`;
}

const VALID_KINDS = new Set<DaemonTaskKind>([
  "issue",
  "chat",
  "doc",
  "autopilot",
  "quick_create",
  "agent",
]);

const VALID_PHASES = new Set<DaemonTaskPhase>([
  "running",
  "waiting_local_directory",
  "completed",
  "failed",
  "cancelled",
]);

export function sanitizeTrayActiveTasks(
  value: unknown,
): TrayActiveTaskSummary[] | null {
  if (!Array.isArray(value)) return null;
  const out: TrayActiveTaskSummary[] = [];
  const seen = new Set<string>();
  for (const item of value) {
    if (out.length >= MAX_REPORTED_TASKS) break;
    if (!item || typeof item !== "object") continue;
    const raw = item as Record<string, unknown>;
    const taskId = clampString(raw.taskId, 64);
    const agentName = clampString(raw.agentName, 48);
    const title = clampString(raw.title, MAX_LABEL_LENGTH);
    const identifier = clampString(raw.identifier, 32) || undefined;
    const workspaceSlug = parseWorkspaceSlug(raw.workspaceSlug);
    if (!taskId || !workspaceSlug || seen.has(taskId)) continue;
    const path = parseWorkspaceWindowPath(workspaceSlug, raw.path);
    if (!path) continue;
    seen.add(taskId);
    const kind =
      typeof raw.kind === "string" && VALID_KINDS.has(raw.kind as DaemonTaskKind)
        ? (raw.kind as DaemonTaskKind)
        : undefined;
    const provider = clampString(raw.provider, 32) || undefined;
    const phase =
      typeof raw.phase === "string" && VALID_PHASES.has(raw.phase as DaemonTaskPhase)
        ? (raw.phase as DaemonTaskPhase)
        : undefined;
    const startedAt = clampString(raw.startedAt, 48) || undefined;
    const completedAt = clampString(raw.completedAt, 48) || undefined;
    const durationMs =
      typeof raw.durationMs === "number" &&
      Number.isFinite(raw.durationMs) &&
      raw.durationMs >= 0
        ? Math.floor(raw.durationMs)
        : undefined;
    out.push({
      taskId,
      agentName: agentName || "Agent",
      title: title || identifier || "",
      ...(identifier ? { identifier } : {}),
      workspaceSlug,
      path,
      ...(kind ? { kind } : {}),
      ...(provider ? { provider } : {}),
      ...(phase ? { phase } : {}),
      ...(startedAt ? { startedAt } : {}),
      ...(completedAt ? { completedAt } : {}),
      ...(durationMs !== undefined ? { durationMs } : {}),
    });
  }
  return out;
}

/**
 * Convert a local daemon `/health` task summary into a navigable tray summary.
 * Works across every workspace owned by the daemon even when all Desktop
 * windows are closed.
 */
export function daemonTaskToTraySummary(
  task: DaemonTaskSummary,
): TrayActiveTaskSummary {
  const workspaceSlug = parseWorkspaceSlug(task.workspaceSlug ?? "") ?? "";
  const identifier = task.issueIdentifier?.trim() || undefined;
  let path = "";
  if (workspaceSlug) {
    if (task.issueId) {
      const ref = identifier || task.issueId;
      path = `/${workspaceSlug}/issues/${encodeURIComponent(ref)}`;
    } else if (task.chatSessionId) {
      path = `/${workspaceSlug}/chat`;
    } else if (task.docId) {
      path = `/${workspaceSlug}/docs/${encodeURIComponent(task.docId)}`;
    } else if (task.autopilotId) {
      path = `/${workspaceSlug}/autopilots/${encodeURIComponent(task.autopilotId)}`;
    } else {
      path = `/${workspaceSlug}/agents`;
    }
  }
  return {
    taskId: task.taskId,
    agentName: task.agentName || "Agent",
    title: clampString(task.title, MAX_LABEL_LENGTH),
    ...(identifier ? { identifier } : {}),
    workspaceSlug,
    path,
    kind: task.kind,
    ...(task.provider ? { provider: task.provider } : {}),
    phase: task.phase,
    ...(task.startedAt ? { startedAt: task.startedAt } : {}),
    ...(task.completedAt ? { completedAt: task.completedAt } : {}),
    ...(task.durationMs !== undefined ? { durationMs: task.durationMs } : {}),
  };
}

/**
 * Merge local daemon `/health` active tasks (authoritative across all
 * workspaces and window-closed states) with renderer-reported summaries
 * (fallback for older daemons that do not yet emit `active_tasks`).
 */
export function mergeDaemonAndRendererTasks(
  daemonTasks: readonly DaemonTaskSummary[] | undefined,
  rendererTasks: readonly TrayActiveTaskSummary[],
): TrayActiveTaskSummary[] {
  const rendererById = new Map(rendererTasks.map((t) => [t.taskId, t]));
  if (daemonTasks !== undefined) {
    return daemonTasks.map((dt) => {
      const base = daemonTaskToTraySummary(dt);
      const r = rendererById.get(dt.taskId);
      if (!r) return base;
      return {
        ...base,
        title: base.title || r.title,
        identifier: base.identifier || r.identifier,
        workspaceSlug: base.workspaceSlug || r.workspaceSlug,
        path: base.path || r.path,
        provider: base.provider || r.provider,
        startedAt: base.startedAt || r.startedAt,
      };
    });
  }
  return [...rendererTasks];
}

export interface RectLike {
  x: number;
  y: number;
  width: number;
  height: number;
}

/**
 * Compute screen coordinates for the tray popover anchored to the tray icon
 * while clamping inside the display's workArea (supports top menu bar on macOS
 * and top/bottom/side taskbars on Windows/Linux).
 */
export function calculateTrayPopoverBounds(options: {
  trayBounds: RectLike;
  workArea: RectLike;
  width: number;
  height: number;
  platform: NodeJS.Platform;
}): { x: number; y: number } {
  const { trayBounds, workArea, width, height, platform } = options;
  const margin = 8;
  const gap = 6;

  // Center horizontally under/over the tray icon; if trayBounds is degenerate
  // (e.g. certain Linux trays report 0x0), anchor to top-right of workArea.
  const hasBounds = trayBounds.width > 0 || trayBounds.height > 0;
  let x = hasBounds
    ? Math.round(trayBounds.x + trayBounds.width / 2 - width / 2)
    : workArea.x + workArea.width - width - margin;

  const minX = workArea.x + margin;
  const maxX = Math.max(minX, workArea.x + workArea.width - width - margin);
  x = Math.min(Math.max(x, minX), maxX);

  let y: number;
  if (!hasBounds) {
    y = workArea.y + margin;
  } else if (platform === "darwin") {
    y = Math.round(trayBounds.y + trayBounds.height + gap);
  } else {
    // Place below if tray is in the upper half of the display, else above.
    const trayMidY = trayBounds.y + trayBounds.height / 2;
    const workMidY = workArea.y + workArea.height / 2;
    y =
      trayMidY <= workMidY
        ? Math.round(trayBounds.y + trayBounds.height + gap)
        : Math.round(trayBounds.y - height - gap);
  }

  const minY = workArea.y + margin;
  const maxY = Math.max(minY, workArea.y + workArea.height - height - margin);
  y = Math.min(Math.max(y, minY), maxY);

  return { x, y };
}

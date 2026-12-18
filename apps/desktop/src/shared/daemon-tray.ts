import type {
  DaemonTaskKind,
  DaemonTaskPhase,
  DaemonTaskSummary,
} from "./daemon-types";
import { parseWorkspaceSlug, parseWorkspaceWindowPath } from "./workspace-window";

export const TRAY_ACTIVE_TASKS_REPORT_CHANNEL = "tray:active-tasks:report";

export const MAX_TRAY_ACTIVE_TASKS = 5;
export const MAX_TRAY_RECENT_TASKS = 5;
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

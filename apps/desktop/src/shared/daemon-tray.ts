import { parseWorkspaceSlug, parseWorkspaceWindowPath } from "./workspace-window";

export const TRAY_ACTIVE_TASKS_REPORT_CHANNEL = "tray:active-tasks:report";

export const MAX_TRAY_ACTIVE_TASKS = 5;
const MAX_REPORTED_TASKS = 10;
const MAX_LABEL_LENGTH = 80;

export interface TrayActiveTaskSummary {
  taskId: string;
  agentName: string;
  title: string;
  identifier?: string;
  workspaceSlug: string;
  path: string;
}

function clampString(value: unknown, maxLen: number): string {
  if (typeof value !== "string") return "";
  const trimmed = value.trim().replace(/\s+/g, " ");
  if (trimmed.length <= maxLen) return trimmed;
  return `${trimmed.slice(0, maxLen - 1)}…`;
}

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
    out.push({
      taskId,
      agentName: agentName || "Agent",
      title: title || identifier || "Active task",
      ...(identifier ? { identifier } : {}),
      workspaceSlug,
      path,
    });
  }
  return out;
}

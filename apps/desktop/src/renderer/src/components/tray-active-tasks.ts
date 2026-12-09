import { issueRouteRef, paths } from "@multica/core/paths";
import type { Agent, AgentRuntime, AgentTask } from "@multica/core/types";
import type { TrayActiveTaskSummary } from "../../../shared/daemon-tray";

/**
 * Selects active tasks owned strictly by this machine's local daemon.
 *
 * Returns `[]` whenever `localDaemonId` is unknown or has no registered
 * runtimes in this workspace so cloud/remote tasks never leak into the local
 * Daemon Menu Bar / System Tray.
 */
export type TrayTaskSnapshotItem = Pick<
  AgentTask,
  | "id"
  | "agent_id"
  | "runtime_id"
  | "issue_id"
  | "issue_identifier"
  | "issue_title"
  | "chat_session_id"
  | "status"
>;

export function selectLocalDaemonTrayTasks(options: {
  slug: string;
  localDaemonId: string | null;
  snapshot: readonly TrayTaskSnapshotItem[];
  agents: readonly Pick<Agent, "id" | "name">[];
  runtimes: readonly Pick<AgentRuntime, "id" | "daemon_id">[];
}): TrayActiveTaskSummary[] {
  const { slug, localDaemonId, snapshot, agents, runtimes } = options;
  if (!slug || !localDaemonId) return [];

  const localRuntimeIds = new Set<string>();
  for (const runtime of runtimes) {
    if (runtime.daemon_id === localDaemonId) {
      localRuntimeIds.add(runtime.id);
    }
  }
  if (localRuntimeIds.size === 0) return [];

  const agentNames = new Map(agents.map((a) => [a.id, a.name]));
  const wsPaths = paths.workspace(slug);
  const out: TrayActiveTaskSummary[] = [];

  for (const task of snapshot) {
    if (task.status !== "running" && task.status !== "dispatched") continue;
    if (!localRuntimeIds.has(task.runtime_id)) continue;

    const agentName = agentNames.get(task.agent_id) ?? "Agent";
    const identifier = task.issue_identifier || undefined;
    const title =
      task.issue_title ||
      identifier ||
      (task.chat_session_id ? "Chat session" : "Agent run");
    const path = task.issue_id
      ? wsPaths.issueDetail(
          issueRouteRef({ id: task.issue_id, identifier: identifier ?? null }),
        )
      : task.chat_session_id
        ? wsPaths.chat()
        : wsPaths.agents();

    out.push({
      taskId: task.id,
      agentName,
      title,
      ...(identifier ? { identifier } : {}),
      workspaceSlug: slug,
      path,
    });
  }

  return out;
}

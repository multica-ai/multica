import { issueRouteRef, paths } from "@multica/core/paths";
import type { Agent, AgentRuntime, AgentTask } from "@multica/core/types";
import type { DaemonTaskKind, DaemonTaskPhase } from "../../../shared/daemon-types";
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
> &
  Partial<
    Pick<
      AgentTask,
      "doc_id" | "autopilot_run_id" | "kind" | "started_at" | "dispatched_at"
    >
  >;

export function selectLocalDaemonTrayTasks(options: {
  slug: string;
  localDaemonId: string | null;
  snapshot: readonly TrayTaskSnapshotItem[];
  agents: readonly Pick<Agent, "id" | "name">[];
  runtimes: readonly (Pick<AgentRuntime, "id" | "daemon_id"> &
    Partial<Pick<AgentRuntime, "provider">>)[];
}): TrayActiveTaskSummary[] {
  const { slug, localDaemonId, snapshot, agents, runtimes } = options;
  if (!slug || !localDaemonId) return [];

  const localRuntimeProviders = new Map<string, string | undefined>();
  for (const runtime of runtimes) {
    if (runtime.daemon_id === localDaemonId) {
      localRuntimeProviders.set(runtime.id, runtime.provider);
    }
  }
  if (localRuntimeProviders.size === 0) return [];

  const agentNames = new Map(agents.map((a) => [a.id, a.name]));
  const wsPaths = paths.workspace(slug);
  const out: TrayActiveTaskSummary[] = [];

  for (const task of snapshot) {
    if (
      task.status !== "running" &&
      task.status !== "dispatched" &&
      task.status !== "waiting_local_directory"
    ) {
      continue;
    }
    if (!localRuntimeProviders.has(task.runtime_id)) continue;

    const agentName = agentNames.get(task.agent_id) ?? "Agent";
    const provider = localRuntimeProviders.get(task.runtime_id);
    const identifier = task.issue_identifier || undefined;

    let kind: DaemonTaskKind = "agent";
    if (task.issue_id) kind = "issue";
    else if (task.chat_session_id) kind = "chat";
    else if (task.doc_id) kind = "doc";
    else if (task.autopilot_run_id) kind = "autopilot";
    else if (task.kind === "quick_create") kind = "quick_create";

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
        : task.doc_id
          ? wsPaths.docDetail(task.doc_id)
          : wsPaths.agents();

    const phase: DaemonTaskPhase =
      task.status === "waiting_local_directory"
        ? "waiting_local_directory"
        : "running";
    const startedAt = task.started_at || task.dispatched_at || undefined;

    out.push({
      taskId: task.id,
      agentName,
      title,
      ...(identifier ? { identifier } : {}),
      workspaceSlug: slug,
      path,
      kind,
      ...(provider ? { provider } : {}),
      phase,
      ...(startedAt ? { startedAt } : {}),
    });
  }

  return out;
}

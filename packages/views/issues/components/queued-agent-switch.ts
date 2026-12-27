import { deriveAgentPresenceDetail } from "@multica/core/agents";
import type { AgentPresenceDetail } from "@multica/core/agents";
import type { Agent, AgentRuntime, AgentTask, Issue } from "@multica/core/types";

export type SwitchCandidateBucket = "available" | "busy" | "offline";
export type SwitchBusyReason = "agent_full" | "runtime_full" | "busy_on_issue";

export interface SwitchAgentCandidate {
  agent: Agent;
  presence: AgentPresenceDetail;
  bucket: SwitchCandidateBucket;
  busyReason?: SwitchBusyReason;
}

export interface GroupedSwitchCandidates {
  available: SwitchAgentCandidate[];
  busy: SwitchAgentCandidate[];
  offline: SwitchAgentCandidate[];
}

export type QueuedWaitKind =
  | "offline"
  | "busy_same_issue"
  | "runtime_full"
  | "agent_busy"
  | "generic";

const ACTIVE_NON_QUEUED_STATUSES: ReadonlySet<AgentTask["status"]> = new Set([
  "running",
  "dispatched",
  "waiting_local_directory",
]);

/** Only queued issue tasks (excluding quick-create/chat/autopilot/doc/wakeup) can be switched. */
export function canSwitchQueuedTask(task: AgentTask): boolean {
  return (
    task.status === "queued" &&
    Boolean(task.issue_id) &&
    !task.chat_session_id &&
    !task.autopilot_run_id &&
    !task.doc_id &&
    !task.wakeup_id &&
    task.kind !== "quick_create"
  );
}

/**
 * Mirrors backend `isDirectAssignQueuedTask`: direct-assign queued runs (no
 * triggering comments, no wakeup) that belong to the current issue assignee
 * update the issue's assignee when switched to another agent.
 */
export function willSwitchUpdateIssueAssignee(
  task: AgentTask,
  issue?: Pick<Issue, "assignee_type" | "assignee_id"> | null,
): boolean {
  if (!issue) return false;
  if (task.trigger_comment_id || (task.coalesced_comment_ids?.length ?? 0) > 0 || task.wakeup_id) {
    return false;
  }
  if (issue.assignee_type === "agent" && issue.assignee_id === task.agent_id) {
    return true;
  }
  if (issue.assignee_type === "squad" && Boolean(task.squad_id) && issue.assignee_id === task.squad_id) {
    return true;
  }
  return false;
}

export function countActiveRuntimeTasks(snapshot: readonly AgentTask[]): Map<string, number> {
  const counts = new Map<string, number>();
  for (const task of snapshot) {
    if (!task.runtime_id || !ACTIVE_NON_QUEUED_STATUSES.has(task.status)) continue;
    counts.set(task.runtime_id, (counts.get(task.runtime_id) ?? 0) + 1);
  }
  return counts;
}

export function classifySwitchCandidates(args: {
  agents: readonly Agent[];
  runtimes: readonly AgentRuntime[];
  snapshot: readonly AgentTask[];
  issueTasks: readonly AgentTask[];
  currentAgentId: string;
  issueId: string;
  presenceByAgent?: ReadonlyMap<string, AgentPresenceDetail>;
  now?: number;
}): GroupedSwitchCandidates {
  const now = args.now ?? Date.now();
  const runtimesById = new Map<string, AgentRuntime>();
  for (const r of args.runtimes) runtimesById.set(r.id, r);

  const runtimeActiveCounts = countActiveRuntimeTasks(args.snapshot);
  const busyOnIssueAgents = new Set<string>();
  for (const t of args.issueTasks) {
    if (t.issue_id === args.issueId && ACTIVE_NON_QUEUED_STATUSES.has(t.status)) {
      busyOnIssueAgents.add(t.agent_id);
    }
  }

  const available: SwitchAgentCandidate[] = [];
  const busy: SwitchAgentCandidate[] = [];
  const offline: SwitchAgentCandidate[] = [];

  for (const agent of args.agents) {
    if (agent.id === args.currentAgentId) continue;
    const runtime = runtimesById.get(agent.runtime_id) ?? null;
    const presence =
      args.presenceByAgent?.get(agent.id) ??
      deriveAgentPresenceDetail({
        agent,
        runtime,
        tasks: args.snapshot.filter((t) => t.agent_id === agent.id),
        now,
      });

    if (presence.availability === "offline" || presence.availability === "archived") {
      offline.push({ agent, presence, bucket: "offline" });
      continue;
    }

    if (busyOnIssueAgents.has(agent.id)) {
      busy.push({ agent, presence, bucket: "busy", busyReason: "busy_on_issue" });
      continue;
    }

    if (presence.capacity > 0 && presence.runningCount >= presence.capacity) {
      busy.push({ agent, presence, bucket: "busy", busyReason: "agent_full" });
      continue;
    }

    const runtimeCap = runtime?.max_concurrent_tasks;
    if (
      runtime &&
      typeof runtimeCap === "number" &&
      runtimeCap > 0 &&
      (runtimeActiveCounts.get(runtime.id) ?? 0) >= runtimeCap
    ) {
      busy.push({ agent, presence, bucket: "busy", busyReason: "runtime_full" });
      continue;
    }

    available.push({ agent, presence, bucket: "available" });
  }

  available.sort((a, b) => {
    const availRank = (v: SwitchAgentCandidate) => (v.presence.availability === "online" ? 0 : 1);
    return (
      availRank(a) - availRank(b) ||
      a.presence.runningCount - b.presence.runningCount ||
      a.agent.name.localeCompare(b.agent.name)
    );
  });

  busy.sort((a, b) => {
    return (
      a.presence.queuedCount - b.presence.queuedCount ||
      a.agent.name.localeCompare(b.agent.name)
    );
  });

  offline.sort((a, b) => a.agent.name.localeCompare(b.agent.name));

  return { available, busy, offline };
}

export function deriveQueuedWaitKind(args: {
  task: AgentTask;
  presence: AgentPresenceDetail | "loading" | null;
  issueTasks?: readonly AgentTask[];
  runtime?: AgentRuntime | null;
  runtimeActiveCount?: number;
}): QueuedWaitKind {
  const { task, presence, issueTasks = [], runtime, runtimeActiveCount = 0 } = args;
  if (presence && presence !== "loading" && (presence.availability === "offline" || presence.availability === "archived")) {
    return "offline";
  }
  const hasActiveOnSameIssue = issueTasks.some(
    (other) =>
      other.id !== task.id &&
      other.agent_id === task.agent_id &&
      other.issue_id === task.issue_id &&
      ACTIVE_NON_QUEUED_STATUSES.has(other.status),
  );
  if (hasActiveOnSameIssue) {
    return "busy_same_issue";
  }
  if (
    runtime &&
    typeof runtime.max_concurrent_tasks === "number" &&
    runtime.max_concurrent_tasks > 0 &&
    runtimeActiveCount >= runtime.max_concurrent_tasks
  ) {
    return "runtime_full";
  }
  if (
    presence &&
    presence !== "loading" &&
    presence.runningCount > 0 &&
    (presence.capacity <= 0 || presence.runningCount >= presence.capacity)
  ) {
    return "agent_busy";
  }
  return "generic";
}

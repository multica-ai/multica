import { isHeldRun } from "@multica/core/run-verification";
import { matchesPinyin } from "@multica/core/search/pinyin";
import type {
  AgentTask,
  Issue,
  IssueStatusCategory,
  IssueWorkflow,
  IssueWorkflowStep,
  Project,
} from "@multica/core/types";

export type WorkflowScopeFilter = "all" | "active" | "mine";

export type WorkflowViewMode = "overview" | "board";

export type IssueExecutionState = "running" | "queued" | "failed" | null;

export interface WorkflowStageCounts {
  unstarted: number;
  started: number;
  blocked: number;
  done: number;
  closed: number;
}

export interface WorkflowStepStats {
  total: number;
  running: number;
  queued: number;
  failed: number;
  blocked: number;
}

export interface IssueStepPosition {
  stepIndex: number;
  totalSteps: number;
  percent: number;
}

export type StepEntryLockReason = "gate" | "terminal" | "blocked";

export interface StepEntryEligibility {
  allowed: boolean;
  reason?: StepEntryLockReason;
}

export interface WorkflowBoardSummary {
  workflow: IssueWorkflow;
  linkedProjects: Project[];
  workflowIssues: Issue[];
  activeIssueCount: number;
  blockedIssueCount: number;
  runningIssueCount: number;
  queuedIssueCount: number;
  failedIssueCount: number;
  runningAgentCount: number;
  completionPercent: number;
  stageCounts: WorkflowStageCounts;
  stepStats: Record<string, WorkflowStepStats>;
  totalIssueCount: number;
  visibleSteps: IssueWorkflowStep[];
  fallbackSteps: IssueWorkflowStep[];
}

function isQueuedTask(task: AgentTask): boolean {
  const { status } = task;
  return (
    status === "queued" ||
    status === "dispatched" ||
    status === "waiting_local_directory" ||
    (status === "deferred" && Boolean(task.wakeup_id)) ||
    isHeldRun(task)
  );
}

/**
 * Derive each issue's current execution badge from the workspace agent task
 * snapshot. Precedence: running > queued > failed (only when the latest task
 * for that issue failed).
 */
export function deriveIssueExecutionMap(
  tasks: readonly AgentTask[],
): Map<string, IssueExecutionState> {
  const grouped = new Map<string, AgentTask[]>();
  for (const task of tasks) {
    if (!task.issue_id) continue;
    const list = grouped.get(task.issue_id) ?? [];
    list.push(task);
    grouped.set(task.issue_id, list);
  }

  const result = new Map<string, IssueExecutionState>();
  for (const [issueId, issueTasks] of grouped) {
    if (issueTasks.some((task) => task.status === "running")) {
      result.set(issueId, "running");
      continue;
    }
    if (issueTasks.some(isQueuedTask)) {
      result.set(issueId, "queued");
      continue;
    }
    let latest = issueTasks[0]!;
    let latestTs = Date.parse(latest.created_at);
    for (let i = 1; i < issueTasks.length; i += 1) {
      const candidate = issueTasks[i]!;
      const ts = Date.parse(candidate.created_at);
      if (Number.isFinite(ts) && (!Number.isFinite(latestTs) || ts >= latestTs)) {
        latest = candidate;
        latestTs = ts;
      } else if (!Number.isFinite(ts) && !Number.isFinite(latestTs)) {
        latest = candidate;
      }
    }
    if (latest.status === "failed") {
      result.set(issueId, "failed");
    } else {
      result.set(issueId, null);
    }
  }
  return result;
}

export function deriveIssueStepPosition(
  statusKey: string,
  visibleSteps: readonly IssueWorkflowStep[],
): IssueStepPosition | null {
  if (visibleSteps.length === 0) return null;
  const idx = visibleSteps.findIndex((step) => step.status_key === statusKey);
  if (idx === -1) return null;
  return {
    stepIndex: idx + 1,
    totalSteps: visibleSteps.length,
    percent: Math.round(((idx + 1) / visibleSteps.length) * 100),
  };
}

export function getInitials(name: string): string {
  const trimmed = name.trim();
  if (!trimmed) return "?";
  const parts = trimmed.split(/\s+/);
  if (parts.length >= 2) {
    return `${parts[0]!.charAt(0)}${parts[1]!.charAt(0)}`.toUpperCase();
  }
  return trimmed.slice(0, 2).toUpperCase();
}

export function isFallbackStep(
  step: IssueWorkflowStep,
  categoryOf: (statusKey: string) => IssueStatusCategory,
): boolean {
  return step.status_key === "blocked" || categoryOf(step.status_key) === "closed";
}

export function splitWorkflowSteps(
  workflow: IssueWorkflow,
  categoryOf: (statusKey: string) => IssueStatusCategory,
): { visibleSteps: IssueWorkflowStep[]; fallbackSteps: IssueWorkflowStep[] } {
  const visibleSteps: IssueWorkflowStep[] = [];
  const fallbackSteps: IssueWorkflowStep[] = [];
  for (const step of workflow.steps) {
    if (isFallbackStep(step, categoryOf)) {
      fallbackSteps.push(step);
    } else {
      visibleSteps.push(step);
    }
  }
  return { visibleSteps, fallbackSteps };
}

export function checkWorkflowStepEntry(
  step: IssueWorkflowStep,
  categoryOf: (statusKey: string) => IssueStatusCategory,
): StepEntryEligibility {
  if (step.status_key === "blocked") {
    return { allowed: false, reason: "blocked" };
  }
  const category = categoryOf(step.status_key);
  if (category === "done" || category === "closed") {
    return { allowed: false, reason: "terminal" };
  }
  if (step.status_key === "in_review") {
    return { allowed: false, reason: "gate" };
  }
  return { allowed: true };
}

/**
 * Resolve issues governed by a workflow.
 * - Default workflow governs unprojected issues and projects without an explicit workflow.
 * - Custom workflows govern only issues belonging to projects explicitly assigned to them.
 */
export function resolveWorkflowIssues(
  workflow: IssueWorkflow,
  linkedProjects: readonly Project[],
  allIssues: readonly Issue[],
): Issue[] {
  const linkedProjectIds = new Set(linkedProjects.map((project) => project.id));
  if (workflow.is_default) {
    return allIssues.filter(
      (issue) => !issue.project_id || linkedProjectIds.has(issue.project_id),
    );
  }
  if (linkedProjectIds.size === 0) return [];
  return allIssues.filter(
    (issue) => Boolean(issue.project_id) && linkedProjectIds.has(issue.project_id!),
  );
}

export function buildWorkflowBoardSummaries(
  workflows: readonly IssueWorkflow[],
  projects: readonly Project[],
  issues: readonly Issue[],
  categoryOf: (statusKey: string) => IssueStatusCategory,
  agentTasks: readonly AgentTask[] = [],
): WorkflowBoardSummary[] {
  const activeProjects = projects.filter((project) => !project.archived_at);
  const executionMap = deriveIssueExecutionMap(agentTasks);

  const runningAgentsByIssue = new Map<string, Set<string>>();
  for (const task of agentTasks) {
    if (!task.issue_id || task.status !== "running") continue;
    const set = runningAgentsByIssue.get(task.issue_id) ?? new Set<string>();
    set.add(task.agent_id);
    runningAgentsByIssue.set(task.issue_id, set);
  }

  const summaries = workflows.map<WorkflowBoardSummary>((workflow) => {
    const linkedProjects = workflow.is_default
      ? activeProjects.filter((project) => !project.workflow_id)
      : activeProjects.filter((project) => project.workflow_id === workflow.id);
    const workflowIssues = resolveWorkflowIssues(workflow, linkedProjects, issues);
    const { visibleSteps, fallbackSteps } = splitWorkflowSteps(workflow, categoryOf);

    const stageCounts: WorkflowStageCounts = {
      unstarted: 0,
      started: 0,
      blocked: 0,
      done: 0,
      closed: 0,
    };
    const stepStats: Record<string, WorkflowStepStats> = {};
    for (const step of workflow.steps) {
      stepStats[step.status_key] = {
        total: 0,
        running: 0,
        queued: 0,
        failed: 0,
        blocked: 0,
      };
    }

    let blockedIssueCount = 0;
    let activeIssueCount = 0;
    let runningIssueCount = 0;
    let queuedIssueCount = 0;
    let failedIssueCount = 0;
    const runningAgentIds = new Set<string>();

    for (const issue of workflowIssues) {
      const execState = executionMap.get(issue.id) ?? null;
      const stats =
        stepStats[issue.status] ??
        (stepStats[issue.status] = {
          total: 0,
          running: 0,
          queued: 0,
          failed: 0,
          blocked: 0,
        });
      stats.total += 1;

      if (execState === "running") {
        runningIssueCount += 1;
        stats.running += 1;
        const agents = runningAgentsByIssue.get(issue.id);
        if (agents) {
          for (const agentId of agents) runningAgentIds.add(agentId);
        }
      } else if (execState === "queued") {
        queuedIssueCount += 1;
        stats.queued += 1;
      } else if (execState === "failed") {
        failedIssueCount += 1;
        stats.failed += 1;
      }

      if (issue.status === "blocked") {
        blockedIssueCount += 1;
        stageCounts.blocked += 1;
        stats.blocked += 1;
        continue;
      }

      const category = categoryOf(issue.status);
      stageCounts[category] += 1;
      if (category === "started" || category === "unstarted") {
        activeIssueCount += 1;
      }
    }

    const denom =
      stageCounts.unstarted + stageCounts.started + stageCounts.blocked + stageCounts.done;
    const completionPercent = denom === 0 ? 0 : Math.round((stageCounts.done / denom) * 100);

    return {
      workflow,
      linkedProjects,
      workflowIssues,
      activeIssueCount,
      blockedIssueCount,
      runningIssueCount,
      queuedIssueCount,
      failedIssueCount,
      runningAgentCount: runningAgentIds.size,
      completionPercent,
      stageCounts,
      stepStats,
      totalIssueCount: workflowIssues.length,
      visibleSteps,
      fallbackSteps,
    };
  });

  return summaries.sort((a, b) => {
    if (a.blockedIssueCount !== b.blockedIssueCount) {
      return b.blockedIssueCount - a.blockedIssueCount;
    }
    if (a.failedIssueCount !== b.failedIssueCount) {
      return b.failedIssueCount - a.failedIssueCount;
    }
    if (a.runningIssueCount !== b.runningIssueCount) {
      return b.runningIssueCount - a.runningIssueCount;
    }
    if (a.activeIssueCount !== b.activeIssueCount) {
      return b.activeIssueCount - a.activeIssueCount;
    }
    if (a.workflow.is_default !== b.workflow.is_default) {
      return a.workflow.is_default ? -1 : 1;
    }
    return a.workflow.name.localeCompare(b.workflow.name);
  });
}

export function filterWorkflowBoardSummaries(
  summaries: readonly WorkflowBoardSummary[],
  scope: WorkflowScopeFilter,
  query: string,
  currentUserId: string | null,
  handlerLabelOf: (step: IssueWorkflowStep) => string,
): WorkflowBoardSummary[] {
  const trimmed = query.trim().toLowerCase();

  return summaries.filter((summary) => {
    if (
      scope === "active" &&
      summary.activeIssueCount === 0 &&
      summary.blockedIssueCount === 0 &&
      summary.runningIssueCount === 0 &&
      summary.queuedIssueCount === 0 &&
      summary.failedIssueCount === 0
    ) {
      return false;
    }
    if (scope === "mine") {
      if (!currentUserId) return false;
      const ownsWorkflow = summary.workflow.owner_id === currentUserId;
      const leadsLinkedProject = summary.linkedProjects.some(
        (project) => project.lead_type === "member" && project.lead_id === currentUserId,
      );
      if (!ownsWorkflow && !leadsLinkedProject) return false;
    }

    if (!trimmed) return true;

    const matchName =
      summary.workflow.name.toLowerCase().includes(trimmed) ||
      matchesPinyin(summary.workflow.name, trimmed);
    if (matchName) return true;

    if (
      summary.workflow.description &&
      (summary.workflow.description.toLowerCase().includes(trimmed) ||
        matchesPinyin(summary.workflow.description, trimmed))
    ) {
      return true;
    }

    if (
      summary.linkedProjects.some(
        (project) =>
          project.title.toLowerCase().includes(trimmed) ||
          matchesPinyin(project.title, trimmed),
      )
    ) {
      return true;
    }

    return summary.workflow.steps.some((step) => {
      const label = handlerLabelOf(step);
      return label.toLowerCase().includes(trimmed) || matchesPinyin(label, trimmed);
    });
  });
}

/**
 * Build the `create-issue` modal payload for starting an issue directly in a
 * workflow step. When a linked project is provided, assignee fields are cleared
 * explicitly so the project's workflow handoff rules determine the handler
 * without colliding with stale create-draft values.
 */
export function buildWorkflowStepCreateSeed(input: {
  step: IssueWorkflowStep;
  projectId?: string | null;
}): Record<string, unknown> {
  const projectId = input.projectId ?? null;
  if (projectId) {
    return {
      status: input.step.status_key,
      project_id: projectId,
      assignee_type: null,
      assignee_id: null,
    };
  }
  const { type, id } = input.step.handler;
  const hasConcreteHandler =
    (type === "agent" || type === "squad" || type === "member") && Boolean(id);
  return {
    status: input.step.status_key,
    project_id: null,
    assignee_type: hasConcreteHandler ? type : null,
    assignee_id: hasConcreteHandler ? id : null,
  };
}

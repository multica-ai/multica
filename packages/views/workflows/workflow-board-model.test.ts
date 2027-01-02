// @vitest-environment node
import { describe, expect, it } from "vitest";
import type {
  AgentTask,
  Issue,
  IssueStatusCategory,
  IssueWorkflow,
  IssueWorkflowStep,
  Project,
} from "@multica/core/types";
import {
  buildWorkflowBoardSummaries,
  buildWorkflowStepCreateSeed,
  checkWorkflowStepEntry,
  deriveIssueExecutionMap,
  deriveIssueStepPosition,
  filterWorkflowBoardSummaries,
  resolveWorkflowIssues,
  splitWorkflowSteps,
} from "./workflow-board-model";

const CATEGORY_MAP: Record<string, IssueStatusCategory> = {
  backlog: "unstarted",
  todo: "unstarted",
  in_progress: "started",
  in_review: "started",
  blocked: "started",
  done: "done",
  cancelled: "closed",
};

const categoryOf = (key: string): IssueStatusCategory =>
  CATEGORY_MAP[key] ?? "unstarted";

function makeStep(overrides: Partial<IssueWorkflowStep> & { status_key: string }): IssueWorkflowStep {
  return {
    handler: { type: "none" },
    instructions: "",
    ...overrides,
  };
}

function makeWorkflow(overrides: Partial<IssueWorkflow> & { id: string; name: string }): IssueWorkflow {
  return {
    workspace_id: "ws-1",
    description: "",
    is_default: false,
    owner_id: null,
    steps: [
      makeStep({ status_key: "todo" }),
      makeStep({ status_key: "in_progress" }),
      makeStep({ status_key: "in_review" }),
      makeStep({ status_key: "blocked" }),
      makeStep({ status_key: "done" }),
      makeStep({ status_key: "cancelled" }),
    ],
    project_ids: [],
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

function makeProject(overrides: Partial<Project> & { id: string; title: string }): Project {
  return {
    workspace_id: "ws-1",
    description: null,
    icon: null,
    status: "planned",
    lead_type: null,
    lead_id: null,
    workflow_id: null,
    visibility: "workspace",
    archived_at: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  } as Project;
}

function makeIssue(overrides: Partial<Issue> & { id: string; status: string }): Issue {
  return {
    workspace_id: "ws-1",
    number: 1,
    identifier: `ACM-${overrides.id}`,
    title: `Issue ${overrides.id}`,
    description: null,
    priority: "medium",
    project_id: null,
    parent_issue_id: null,
    assignee_type: null,
    assignee_id: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  } as Issue;
}

describe("workflow-board-model", () => {
  it("separates main steps from blocked/cancelled fallback steps", () => {
    const wf = makeWorkflow({ id: "wf-1", name: "Delivery" });
    const { visibleSteps, fallbackSteps } = splitWorkflowSteps(wf, categoryOf);
    expect(visibleSteps.map((s) => s.status_key)).toEqual([
      "todo",
      "in_progress",
      "in_review",
      "done",
    ]);
    expect(fallbackSteps.map((s) => s.status_key)).toEqual(["blocked", "cancelled"]);
  });

  it("enforces entry lock rules for gate, terminal, and blocked steps", () => {
    expect(checkWorkflowStepEntry(makeStep({ status_key: "todo" }), categoryOf)).toEqual({
      allowed: true,
    });
    expect(checkWorkflowStepEntry(makeStep({ status_key: "in_progress" }), categoryOf)).toEqual({
      allowed: true,
    });
    expect(checkWorkflowStepEntry(makeStep({ status_key: "in_review" }), categoryOf)).toEqual({
      allowed: false,
      reason: "gate",
    });
    expect(checkWorkflowStepEntry(makeStep({ status_key: "blocked" }), categoryOf)).toEqual({
      allowed: false,
      reason: "blocked",
    });
    expect(checkWorkflowStepEntry(makeStep({ status_key: "done" }), categoryOf)).toEqual({
      allowed: false,
      reason: "terminal",
    });
    expect(checkWorkflowStepEntry(makeStep({ status_key: "cancelled" }), categoryOf)).toEqual({
      allowed: false,
      reason: "terminal",
    });
  });

  it("scopes default vs custom workflow issues strictly", () => {
    const defaultWf = makeWorkflow({ id: "wf-default", name: "Default", is_default: true });
    const customWf = makeWorkflow({ id: "wf-custom", name: "Release" });
    const unusedWf = makeWorkflow({ id: "wf-unused", name: "Unused" });

    const projDefault = makeProject({ id: "p-def", title: "Core", workflow_id: null });
    const projCustom = makeProject({ id: "p-rel", title: "Release 1.0", workflow_id: "wf-custom" });

    const issues = [
      makeIssue({ id: "1", status: "todo", project_id: null }),
      makeIssue({ id: "2", status: "in_progress", project_id: "p-def" }),
      makeIssue({ id: "3", status: "blocked", project_id: "p-rel" }),
    ];

    expect(resolveWorkflowIssues(defaultWf, [projDefault], issues).map((i) => i.id)).toEqual([
      "1",
      "2",
    ]);
    expect(resolveWorkflowIssues(customWf, [projCustom], issues).map((i) => i.id)).toEqual([
      "3",
    ]);
    expect(resolveWorkflowIssues(unusedWf, [], issues)).toEqual([]);
  });

  it("sorts summaries by blocked count, then active count, then default", () => {
    const defaultWf = makeWorkflow({ id: "wf-def", name: "Default", is_default: true });
    const activeWf = makeWorkflow({ id: "wf-act", name: "Active" });
    const blockedWf = makeWorkflow({ id: "wf-blk", name: "Blocked" });

    const projects = [
      makeProject({ id: "p-act", title: "Alpha", workflow_id: "wf-act" }),
      makeProject({ id: "p-blk", title: "Beta", workflow_id: "wf-blk" }),
    ];
    const issues = [
      makeIssue({ id: "1", status: "in_progress", project_id: "p-act" }),
      makeIssue({ id: "2", status: "todo", project_id: "p-act" }),
      makeIssue({ id: "3", status: "blocked", project_id: "p-blk" }),
    ];

    const summaries = buildWorkflowBoardSummaries(
      [defaultWf, activeWf, blockedWf],
      projects,
      issues,
      categoryOf,
    );
    expect(summaries.map((s) => s.workflow.id)).toEqual(["wf-blk", "wf-act", "wf-def"]);
  });

  it("filters summaries by scope and pinyin/text query", () => {
    const wfA = makeWorkflow({
      id: "wf-a",
      name: "需求评审流",
      owner_id: "u-1",
      steps: [makeStep({ status_key: "todo", handler: { type: "agent", id: "ag-1" } })],
    });
    const wfB = makeWorkflow({
      id: "wf-b",
      name: "Support triage",
      owner_id: "u-2",
    });
    const projects = [makeProject({ id: "p-a", title: "Desktop", workflow_id: "wf-a" })];
    const issues = [makeIssue({ id: "1", status: "in_progress", project_id: "p-a" })];

    const summaries = buildWorkflowBoardSummaries([wfA, wfB], projects, issues, categoryOf);
    expect(
      filterWorkflowBoardSummaries(summaries, "active", "", "u-1", () => "Planner").map(
        (s) => s.workflow.id,
      ),
    ).toEqual(["wf-a"]);
    expect(
      filterWorkflowBoardSummaries(summaries, "mine", "", "u-1", () => "Planner").map(
        (s) => s.workflow.id,
      ),
    ).toEqual(["wf-a"]);
    expect(
      filterWorkflowBoardSummaries(summaries, "all", "xqp", "u-1", () => "Planner").map(
        (s) => s.workflow.id,
      ),
    ).toEqual(["wf-a"]);
    expect(
      filterWorkflowBoardSummaries(
        summaries,
        "all",
        "planner",
        "u-1",
        (step) => (step.handler.type === "agent" ? "Planner" : ""),
      ).map((s) => s.workflow.id),
    ).toEqual(["wf-a"]);
  });

  it("builds create-issue seed cleanly with and without a linked project", () => {
    const step = makeStep({
      status_key: "in_progress",
      handler: { type: "agent", id: "ag-42" },
    });

    expect(buildWorkflowStepCreateSeed({ step, projectId: "proj-1" })).toEqual({
      status: "in_progress",
      project_id: "proj-1",
      assignee_type: null,
      assignee_id: null,
    });

    expect(buildWorkflowStepCreateSeed({ step, projectId: null })).toEqual({
      status: "in_progress",
      project_id: null,
      assignee_type: "agent",
      assignee_id: "ag-42",
    });
  });

  it("derives execution state precedence (running > queued > failed)", () => {
    const makeTask = (
      id: string,
      issueId: string,
      status: AgentTask["status"],
      createdAt: string,
    ): AgentTask =>
      ({
        id,
        agent_id: "ag-1",
        runtime_id: "rt-1",
        issue_id: issueId,
        status,
        priority: 0,
        dispatched_at: null,
        started_at: null,
        completed_at: null,
        result: null,
        error: null,
        created_at: createdAt,
      }) as AgentTask;

    const map = deriveIssueExecutionMap([
      makeTask("t1", "i-run", "failed", "2026-01-01T00:00:00Z"),
      makeTask("t2", "i-run", "running", "2026-01-01T01:00:00Z"),
      makeTask("t3", "i-run", "queued", "2026-01-01T02:00:00Z"),
      makeTask("t4", "i-q", "failed", "2026-01-01T00:00:00Z"),
      makeTask("t5", "i-q", "dispatched", "2026-01-01T01:00:00Z"),
      makeTask("t6", "i-fail", "completed", "2026-01-01T00:00:00Z"),
      makeTask("t7", "i-fail", "failed", "2026-01-01T02:00:00Z"),
      makeTask("t8", "i-ok", "failed", "2026-01-01T00:00:00Z"),
      makeTask("t9", "i-ok", "completed", "2026-01-01T02:00:00Z"),
    ]);

    expect(map.get("i-run")).toBe("running");
    expect(map.get("i-q")).toBe("queued");
    expect(map.get("i-fail")).toBe("failed");
    expect(map.get("i-ok")).toBeNull();
  });

  it("computes stage counts, completion percent, step positions, and live heat sort", () => {
    const wfRun = makeWorkflow({ id: "wf-run", name: "Running flow" });
    const wfFail = makeWorkflow({ id: "wf-fail", name: "Failed flow" });
    const wfIdle = makeWorkflow({ id: "wf-idle", name: "Idle flow" });

    const projects = [
      makeProject({ id: "p-run", title: "P1", workflow_id: "wf-run" }),
      makeProject({ id: "p-fail", title: "P2", workflow_id: "wf-fail" }),
      makeProject({ id: "p-idle", title: "P3", workflow_id: "wf-idle" }),
    ];
    const issues = [
      makeIssue({ id: "ir-1", status: "in_progress", project_id: "p-run" }),
      makeIssue({ id: "ir-2", status: "done", project_id: "p-run" }),
      makeIssue({ id: "if-1", status: "todo", project_id: "p-fail" }),
    ];
    const tasks: AgentTask[] = [
      {
        id: "t-run",
        agent_id: "ag-1",
        runtime_id: "rt-1",
        issue_id: "ir-1",
        status: "running",
        priority: 0,
        dispatched_at: null,
        started_at: null,
        completed_at: null,
        result: null,
        error: null,
        created_at: "2026-01-01T00:00:00Z",
      } as AgentTask,
      {
        id: "t-fail",
        agent_id: "ag-2",
        runtime_id: "rt-1",
        issue_id: "if-1",
        status: "failed",
        priority: 0,
        dispatched_at: null,
        started_at: null,
        completed_at: null,
        result: null,
        error: null,
        created_at: "2026-01-01T00:00:00Z",
      } as AgentTask,
    ];

    const summaries = buildWorkflowBoardSummaries(
      [wfIdle, wfRun, wfFail],
      projects,
      issues,
      categoryOf,
      tasks,
    );
    expect(summaries.map((s) => s.workflow.id)).toEqual(["wf-fail", "wf-run", "wf-idle"]);

    const runSummary = summaries.find((s) => s.workflow.id === "wf-run")!;
    expect(runSummary.completionPercent).toBe(50);
    expect(runSummary.runningIssueCount).toBe(1);
    expect(runSummary.runningAgentCount).toBe(1);
    expect(runSummary.stepStats.in_progress?.running).toBe(1);

    expect(deriveIssueStepPosition("in_review", runSummary.visibleSteps)).toEqual({
      stepIndex: 3,
      totalSteps: 4,
      percent: 75,
    });
    expect(deriveIssueStepPosition("blocked", runSummary.visibleSteps)).toBeNull();
  });
});

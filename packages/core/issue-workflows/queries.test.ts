// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { IssueWorkflow, IssueWorkflowStep } from "../types";
import {
  issueStatusWorkflow,
  projectMoveMayHandOff,
  projectBoundWorkflows,
  resolveProjectWorkflow,
  resolveSelectedWorkflow,
  sharedWorkflowStatusKeys,
  stepHandsOff,
  statusAcceptsHandoff,
  workflowAllowsStatus,
  workflowMiddleKeys,
  workflowNextStatus,
  workflowStep,
  workspaceWorkflowOptions,
} from "./queries";

const manual = (status_key: string): IssueWorkflowStep => ({ status_key, handler: { type: "none" }, instructions: "" });

const columns = (...middle: string[]) =>
  ["backlog", "todo", ...middle, "blocked", "done", "cancelled"].map(manual);

const defaultWorkflow: IssueWorkflow = {
  id: "wf-default",
  workspace_id: "ws-1",
  name: "Default",
  description: "",
  is_default: true,
  owner_id: null,
  steps: columns("in_progress", "in_review"),
  project_ids: [],
  created_at: "",
  updated_at: "",
};

const content: IssueWorkflow = {
  ...defaultWorkflow,
  id: "wf-content",
  name: "Content",
  is_default: false,
  owner_id: null,
  steps: columns("drafting", "editing"),
};

const lead: IssueWorkflowStep = { status_key: "in_review", handler: { type: "project_lead" }, instructions: "Review it." };

describe("project workflow resolution (MUL-7420)", () => {
  it("uses the project's workflow, else Default", () => {
    expect(resolveProjectWorkflow([defaultWorkflow, content], { workflow_id: "wf-content" })?.id).toBe("wf-content");
    expect(resolveProjectWorkflow([defaultWorkflow, content], { workflow_id: null })?.id).toBe("wf-default");
    // A dangling reference renders as Default, like the server treats it.
    expect(resolveProjectWorkflow([defaultWorkflow, content], { workflow_id: "gone" })?.id).toBe("wf-default");
  });

  it("is unknown while workflows load or without a project", () => {
    expect(resolveProjectWorkflow(undefined, { workflow_id: null })).toBeNull();
    expect(resolveProjectWorkflow([defaultWorkflow], undefined)).toBeNull();
    expect(resolveProjectWorkflow([], { workflow_id: null })).toBeNull();
  });

  it("carries the workflow's own handoffs", () => {
    const reviewed = { ...content, steps: content.steps.map((s) => (s.status_key === "editing" ? { ...lead, status_key: "editing" } : s)) };
    const resolved = resolveProjectWorkflow([defaultWorkflow, reviewed], { workflow_id: "wf-content" });
    expect(stepHandsOff(workflowStep(resolved, "editing"))).toBe(true);
    expect(workflowStep(resolved, "editing")?.instructions).toBe("Review it.");
    expect(stepHandsOff(workflowStep(resolved, "drafting"))).toBe(false);
  });
});

describe("issue status workflow (MUL-8250)", () => {
  const projects = [
    { id: "p-content", workflow_id: "wf-content" },
    { id: "p-default", workflow_id: null },
  ];

  it("uses Default outside a project and the project's workflow inside one", () => {
    const workflows = [defaultWorkflow, content];
    expect(issueStatusWorkflow(workflows, projects, { project_id: null })?.id).toBe("wf-default");
    expect(issueStatusWorkflow(workflows, projects, { project_id: "p-content" })?.id).toBe("wf-content");
    expect(issueStatusWorkflow(workflows, projects, { project_id: "p-default" })?.id).toBe("wf-default");
    expect(issueStatusWorkflow(workflows, undefined, { project_id: "p-content" })).toBeNull();
    expect(issueStatusWorkflow(undefined, projects, { project_id: null })).toBeNull();
  });

  it("limits a batch to the statuses every issue's workflow lists, Default included", () => {
    const workflows = [defaultWorkflow, content];
    const outside = sharedWorkflowStatusKeys(workflows, projects, [{ project_id: null }]);
    expect(outside && [...outside]).toEqual(["backlog", "todo", "in_progress", "in_review", "blocked", "done", "cancelled"]);
    const mixed = sharedWorkflowStatusKeys(workflows, projects, [{ project_id: null }, { project_id: "p-content" }]);
    expect(mixed && [...mixed]).toEqual(["backlog", "todo", "blocked", "done", "cancelled"]);
    expect(sharedWorkflowStatusKeys(undefined, projects, [{ project_id: null }])).toBeNull();
  });
});

describe("workflow helpers (MUL-7420)", () => {
  it("allows only the statuses a workflow lists, Default included", () => {
    expect(workflowAllowsStatus(null, "drafting")).toBe(true);
    expect(workflowAllowsStatus(defaultWorkflow, "drafting")).toBe(false);
    expect(workflowAllowsStatus(defaultWorkflow, "in_review")).toBe(true);
    expect(workflowAllowsStatus(content, "drafting")).toBe(true);
    expect(workflowAllowsStatus(content, "in_progress")).toBe(false);
  });

  it("names the middle columns and who may hand off", () => {
    expect(workflowMiddleKeys(content)).toEqual(["drafting", "editing"]);
    expect(statusAcceptsHandoff("todo")).toBe(true);
    expect(statusAcceptsHandoff("blocked")).toBe(true);
    expect(statusAcceptsHandoff("backlog")).toBe(false);
    expect(statusAcceptsHandoff("done")).toBe(false);
  });

  it("points a step at the next column unless it names its own", () => {
    expect(workflowNextStatus(content, "drafting")).toBe("editing");
    // blocked is a detour, not the next step.
    expect(workflowNextStatus(content, "editing")).toBe("done");
    const own = { ...content, steps: content.steps.map((s) => (s.status_key === "drafting" ? { ...s, next_status_key: "done" } : s)) };
    expect(workflowNextStatus(own, "drafting")).toBe("done");
    expect(workflowNextStatus(content, "cancelled")).toBe("");
    expect(workflowNextStatus(content, "missing")).toBe("");
  });

  it("matches the agent's brief for custom done and closed columns", () => {
    const withWontFix = { ...content, steps: columns("drafting", "editing", "wont_fix") };
    const categoryOf = (key: string) => (key === "wont_fix" || key === "cancelled" ? "closed" : key === "done" ? "done" : "started");
    // Finished work never goes to a closed column…
    expect(workflowNextStatus(withWontFix, "editing", categoryOf)).toBe("done");
    // …and a closed column routes only where its author chose.
    expect(workflowNextStatus(withWontFix, "wont_fix", categoryOf)).toBe("");
    const own = { ...withWontFix, steps: withWontFix.steps.map((s) => (s.status_key === "wont_fix" ? { ...s, next_status_key: "done" } : s)) };
    expect(workflowNextStatus(own, "wont_fix", categoryOf)).toBe("done");
    // Without a catalog the board order alone decides, as before.
    expect(workflowNextStatus(withWontFix, "editing")).toBe("wont_fix");
  });

  it("names no next column for an agent step that routes by its instructions (MUL-11131)", () => {
    const routed = (handler: IssueWorkflowStep["handler"]) => ({
      ...content,
      steps: content.steps.map((s) => (s.status_key === "drafting" ? { ...s, handler, route_by_instructions: true } : s)),
    });
    expect(workflowNextStatus(routed({ type: "agent", id: "a-1" }), "drafting")).toBe("");
    expect(workflowNextStatus(routed({ type: "squad", id: "s-1" }), "drafting")).toBe("");
    // Only a running handler reads instructions; anyone else keeps the board order.
    expect(workflowNextStatus(routed({ type: "member", id: "u-1" }), "drafting")).toBe("editing");
  });
});

describe("projectMoveMayHandOff", () => {
  const handsOffDrafting: IssueWorkflow = {
    ...content,
    steps: content.steps.map((s) => (s.status_key === "drafting" ? { ...s, handler: { type: "agent", id: "a-1" } } : s)),
  };

  it("checks the column the issue keeps", () => {
    expect(projectMoveMayHandOff(handsOffDrafting, "drafting")).toBe(true);
    expect(projectMoveMayHandOff(handsOffDrafting, "todo")).toBe(false);
  });

  it("asks the server when the issue lands on another column", () => {
    expect(projectMoveMayHandOff(handsOffDrafting, "in_progress")).toBe(true);
    expect(projectMoveMayHandOff(content, "in_progress")).toBe(false);
  });

  it("never asks without a workflow", () => {
    expect(projectMoveMayHandOff(null, "todo")).toBe(false);
  });

  it("keeps the issue's status on a move into Default, listed or not", () => {
    const reviewing = { ...defaultWorkflow, steps: defaultWorkflow.steps.map((s) => (s.status_key === "in_review" ? lead : s)) };
    expect(projectMoveMayHandOff(reviewing, "drafting")).toBe(false);
    expect(projectMoveMayHandOff(reviewing, "in_review")).toBe(true);
  });
});

describe("view workflow selection (MUL-12100)", () => {
  const defaultWf = { ...defaultWorkflow, id: "wf-default", name: "Default" };
  const contentWf = { ...defaultWorkflow, id: "wf-content", name: "Content", is_default: false };
  const releaseWf = { ...defaultWorkflow, id: "wf-release", name: "Release", is_default: false };
  const options = [contentWf, releaseWf, defaultWf];

  it("keeps the remembered selection while it is still an option", () => {
    expect(resolveSelectedWorkflow(options, "wf-release", "wf-content")?.id).toBe("wf-release");
  });

  it("falls back to the given default once the remembered one is gone", () => {
    expect(resolveSelectedWorkflow(options, "wf-gone", "wf-content")?.id).toBe("wf-content");
    expect(resolveSelectedWorkflow(options, null, "wf-release")?.id).toBe("wf-release");
  });

  it("settles on the first option without any valid reference", () => {
    expect(resolveSelectedWorkflow(options, "wf-gone", "wf-gone")?.id).toBe("wf-content");
    expect(resolveSelectedWorkflow(options, null, null)?.id).toBe("wf-content");
  });

  it("resolves to null while no option exists", () => {
    expect(resolveSelectedWorkflow([], "wf-content", "wf-content")).toBeNull();
  });
});

describe("project workflow bindings (MUL-12100)", () => {
  const defaultWf = { ...defaultWorkflow, id: "wf-default", name: "Default" };
  const contentWf = { ...defaultWorkflow, id: "wf-content", name: "Content", is_default: false };

  it("orders a project's workflows by its binding list", () => {
    expect(
      projectBoundWorkflows([defaultWf, contentWf], ["wf-content", "wf-default"]).map((w) => w.id),
    ).toEqual(["wf-content", "wf-default"]);
  });

  it("skips bindings the workspace list does not know yet", () => {
    expect(projectBoundWorkflows([defaultWf], ["wf-content", "wf-default"]).map((w) => w.id)).toEqual(["wf-default"]);
  });

  it("is empty while either side is still loading", () => {
    expect(projectBoundWorkflows(undefined, ["wf-default"])).toEqual([]);
    expect(projectBoundWorkflows([defaultWf], undefined)).toEqual([]);
  });

  it("sorts workspace workflow options by name", () => {
    const zebra = { ...defaultWorkflow, id: "wf-zebra", name: "Zebra", is_default: false };
    expect(workspaceWorkflowOptions([zebra, defaultWf, contentWf]).map((w) => w.id)).toEqual([
      "wf-content",
      "wf-default",
      "wf-zebra",
    ]);
    expect(workspaceWorkflowOptions(undefined)).toEqual([]);
  });
});

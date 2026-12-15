// @vitest-environment jsdom

import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { buildIssueStatusCatalog } from "@multica/core/issue-statuses";
import { agentListOptions, memberListOptions, squadListOptions } from "@multica/core/workspace/queries";
import { projectListOptions } from "@multica/core/projects/queries";
import type { IssueWorkflow, IssueWorkflowStep } from "@multica/core/types";
import { renderWithI18n } from "../test/i18n";
import { HandoffFields, WorkflowHandoffForm } from "./handoff-form";

const { mutateAsync } = vi.hoisted(() => ({ mutateAsync: vi.fn() }));

vi.mock("@multica/core/api", () => ({ api: {}, clientErrorMessage: () => null }));
vi.mock("@multica/core/issue-workflows", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/issue-workflows")>()),
  useSetWorkflowHandoff: () => ({ mutateAsync, isPending: false }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/issue-statuses/hooks", () => ({ useIssueStatuses: () => buildIssueStatusCatalog([]) }));
vi.mock("../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => <span data-testid={`avatar-${actorId}`} />,
}));

const WORKFLOW = {
  steps: ["todo", "in_progress", "in_review", "done"].map((status_key) => ({
    status_key,
    handler: { type: "none" as const },
    instructions: "",
  })),
};

function renderFields(step: IssueWorkflowStep, onPatch = vi.fn()) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(agentListOptions("ws-1").queryKey, [{ id: "agent-1", name: "Builder", archived_at: null }] as never);
  qc.setQueryData(memberListOptions("ws-1").queryKey, [{ user_id: "user-1", name: "Ada" }] as never);
  qc.setQueryData(squadListOptions("ws-1").queryKey, [
    { id: "squad-1", name: "Review team", archived_at: null },
    { id: "squad-old", name: "Retired team", archived_at: "2026-01-01" },
  ] as never);
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <HandoffFields step={step} workflow={WORKFLOW} canEdit onPatch={onPatch} />
    </QueryClientProvider>,
  );
  return onPatch;
}

afterEach(cleanup);

describe("HandoffFields", () => {
  const PICKER = "Choose who to hand to";

  it("picks nobody, an agent, a squad, a member or the project lead from one list", async () => {
    const onPatch = renderFields({ status_key: "in_progress", handler: { type: "none" }, instructions: "" });

    expect(screen.getByRole("button", { name: PICKER }).textContent).toContain("Keep assignee");
    fireEvent.click(screen.getByRole("button", { name: PICKER }));
    for (const name of ["Builder", "Review team", "Ada", "Project lead"]) expect(await screen.findByText(name)).toBeTruthy();
    expect(screen.queryByText("Retired team")).toBeNull();
    fireEvent.click(screen.getByText("Builder"));

    // A step newly handed to an agent routes by its instructions.
    expect(onPatch).toHaveBeenCalledWith({ handler: { type: "agent", id: "agent-1" }, route_by_instructions: true });
  });

  it("searches across agents, squads and members", async () => {
    const onPatch = renderFields({ status_key: "in_progress", handler: { type: "none" }, instructions: "" });
    fireEvent.click(screen.getByRole("button", { name: PICKER }));
    await screen.findByText("Review team");
    fireEvent.change(screen.getByPlaceholderText("Search agents, squads and members"), { target: { value: "review" } });
    expect(screen.queryByText("Builder")).toBeNull();
    expect(screen.queryByText("Ada")).toBeNull();
    fireEvent.click(screen.getByText("Review team"));
    expect(onPatch).toHaveBeenCalledWith({ handler: { type: "squad", id: "squad-1" }, route_by_instructions: true });
  });

  it("keeps how a step routes when it moves to another agent", async () => {
    const onPatch = renderFields({ status_key: "in_review", handler: { type: "agent", id: "agent-1" }, instructions: "" });
    fireEvent.click(screen.getByRole("button", { name: PICKER }));
    fireEvent.click(await screen.findByText("Review team"));
    expect(onPatch).toHaveBeenCalledWith({ handler: { type: "squad", id: "squad-1" } });
  });

  it("reopens a saved squad with its instructions and set routes", async () => {
    renderFields({ status_key: "in_review", handler: { type: "squad", id: "squad-1" }, instructions: "Check accessibility." });
    expect(screen.getByRole("button", { name: PICKER }).textContent).toContain("Review team");
    expect(await screen.findByText("Check accessibility.")).toBeTruthy();
    expect(screen.getByRole("combobox", { name: "Next step" }).textContent).toContain("Set routes");
    expect(screen.getByRole("combobox", { name: "When done, move to" }).textContent).toContain("Next column (Done)");
    expect(screen.getByRole("combobox", { name: "If rejected, send back to" })).toBeTruthy();
  });

  it("shows no instructions or routes for a member handoff", () => {
    renderFields({ status_key: "in_review", handler: { type: "member", id: "user-1" }, instructions: "" });
    expect(screen.getByRole("button", { name: PICKER }).textContent).toContain("Ada");
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(screen.queryByRole("combobox")).toBeNull();
  });

  it("leaves the next status to the agent when the step routes by its instructions", async () => {
    const onPatch = renderFields({
      status_key: "in_review",
      handler: { type: "agent", id: "agent-1" },
      instructions: "",
      route_by_instructions: true,
    });
    expect(screen.getByText(/The agent decides where the issue goes/)).toBeTruthy();
    expect(screen.queryByRole("combobox", { name: "When done, move to" })).toBeNull();

    await userEvent.click(screen.getByRole("combobox", { name: "Next step" }));
    await userEvent.click(await screen.findByRole("option", { name: "Set routes" }));
    expect(onPatch).toHaveBeenCalledWith({ route_by_instructions: false });
  });

  it("keeps next and back in the draft when the step switches to routing by instructions", async () => {
    const onPatch = renderFields({
      status_key: "in_review",
      handler: { type: "agent", id: "agent-1" },
      instructions: "",
      next_status_key: "done",
      back_status_key: "in_progress",
    });
    await userEvent.click(screen.getByRole("combobox", { name: "Next step" }));
    await userEvent.click(await screen.findByRole("option", { name: "By instructions" }));
    expect(onPatch).toHaveBeenCalledWith({ route_by_instructions: true });
  });

  it("shows referenced steps as their status and marks one the workflow dropped", async () => {
    renderFields({
      status_key: "in_review",
      handler: { type: "agent", id: "agent-1" },
      instructions: "Send it back to {{status:in_progress}}; UI changes go to {{status:qa}}.",
      route_by_instructions: true,
    });
    const back = await waitFor(() => {
      const chip = document.querySelector('[data-step-ref="in_progress"]');
      if (!chip) throw new Error("no chip");
      return chip;
    });
    expect(back.textContent).toBe("In Progress");
    expect(back.hasAttribute("data-missing")).toBe(false);
    expect(document.querySelector('[data-step-ref="qa"]')?.hasAttribute("data-missing")).toBe(true);
  });
});

describe("WorkflowHandoffForm", () => {
  const PROJECTS = [
    { id: "p-pay", title: "Payments" },
    { id: "p-orders", title: "Orders" },
  ];
  const workflow = (projectIds: string[]): IssueWorkflow =>
    ({
      id: "wf-1",
      workspace_id: "ws-1",
      name: "Delivery",
      description: "",
      is_default: false,
      steps: WORKFLOW.steps,
      project_ids: projectIds,
      created_at: "",
      updated_at: "",
    }) as IssueWorkflow;

  function renderForm(wf: IssueWorkflow, canCopyForProject = true) {
    mutateAsync.mockReset().mockResolvedValue({ ...wf, name: "Delivery (Payments)" });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(agentListOptions("ws-1").queryKey, [{ id: "agent-1", name: "Builder", archived_at: null }] as never);
    qc.setQueryData(memberListOptions("ws-1").queryKey, [] as never);
    qc.setQueryData(squadListOptions("ws-1").queryKey, [{ id: "squad-1", name: "Review team", archived_at: null }] as never);
    qc.setQueryData(projectListOptions("ws-1").queryKey, { projects: PROJECTS } as never);
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <WorkflowHandoffForm
          workflow={wf}
          statusKey="in_progress"
          canEdit
          canCopyForProject={canCopyForProject}
          project={PROJECTS[0]}
        />
      </QueryClientProvider>,
    );
  }

  async function handToBuilder() {
    fireEvent.click(screen.getByRole("button", { name: "Choose who to hand to" }));
    fireEvent.click(await screen.findByText("Builder"));
  }

  it("saves for every project when the editor may not switch this project's workflow", async () => {
    renderForm(workflow(["p-pay", "p-orders"]), false);
    await handToBuilder();
    expect(screen.queryByText("Where should this change apply?")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await vi.waitFor(() => expect(mutateAsync).toHaveBeenCalled());
    expect(mutateAsync.mock.calls[0]![0].copyForProjectId).toBeUndefined();
  });

  it("asks where a change to a shared workflow applies, and can keep it to this project", async () => {
    renderForm(workflow(["p-pay", "p-orders"]));
    expect(screen.queryByText("Where should this change apply?")).toBeNull();

    await handToBuilder();
    expect(screen.getByRole("radio", { name: /All 2 projects using Delivery/ })).toBeTruthy();
    fireEvent.click(screen.getByRole("radio", { name: /Only Payments/ }));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await vi.waitFor(() => expect(mutateAsync).toHaveBeenCalled());
    expect(mutateAsync.mock.calls[0]![0]).toMatchObject({
      workflowId: "wf-1",
      handler: { type: "agent", id: "agent-1" },
      copyForProjectId: "p-pay",
    });
  });

  it("saves to the workflow directly when only this project uses it", async () => {
    renderForm(workflow(["p-pay"]));

    await handToBuilder();
    expect(screen.queryByText("Where should this change apply?")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await vi.waitFor(() => expect(mutateAsync).toHaveBeenCalled());
    expect(mutateAsync.mock.calls[0]![0].copyForProjectId).toBeUndefined();
  });

  it("saves a squad without dropping its instructions or next and back statuses", async () => {
    const wf = workflow(["p-pay"]);
    wf.steps = wf.steps.map((step) => step.status_key === "in_progress" ? {
      ...step, handler: { type: "agent", id: "agent-1" }, instructions: "Review the PR.",
      next_status_key: "done", back_status_key: "todo",
    } : step);
    renderForm(wf);
    fireEvent.click(screen.getByRole("button", { name: "Choose who to hand to" }));
    fireEvent.click(await screen.findByText("Review team"));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await vi.waitFor(() => expect(mutateAsync).toHaveBeenCalled());
    expect(mutateAsync.mock.calls[0]![0]).toMatchObject({
      handler: { type: "squad", id: "squad-1" }, instructions: "Review the PR.",
      next_status_key: "done", back_status_key: "todo",
    });
  });
});

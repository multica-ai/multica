import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { runtimeListOptions } from "@multica/core/runtimes";
import { agentListOptions } from "@multica/core/workspace/queries";
import type { Agent, AgentRuntime, Project } from "@multica/core/types";
import { beforeEach, describe, expect, it, vi } from "vitest";
import common from "../../locales/en/common.json";
import issues from "../../locales/en/issues.json";
import projects from "../../locales/en/projects.json";
import {
  LeadAgentSelectorList,
  recordRecentLeadAgentId,
  type WorkbenchLeadAgentOption,
} from "./lead-agent-selector-list";
import { ProjectWorkbenchLeadPicker } from "./project-workbench-lead-picker";
import { createOverviewDraft } from "@multica/core/projects";
import { ProjectWorkbenchOverview } from "./project-workbench-overview";
import {
  readSavedWorkbenchDisplay,
  readSavedWorkbenchExpanded,
  readSavedWorkbenchTab,
  saveWorkbenchDisplay,
  saveWorkbenchExpanded,
  saveWorkbenchTab,
} from "./workbench-storage";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    newAgent: () => "/ws-1/agents/new",
    projects: () => "/ws-1/projects",
  }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ push: vi.fn(), replace: vi.fn() }),
  AppLink: ({ children, ...props }: { children: React.ReactNode; href: string }) => (
    <a {...props}>{children}</a>
  ),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Alice" }),
}));
vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => <span data-testid={`avatar-${actorId}`} />,
}));
vi.mock("../../editor", () => ({
  ContentEditor: ({ value }: { value?: string }) => (
    <div data-testid="mock-content-editor">{value}</div>
  ),
}));
vi.mock("./project-resources-section", () => ({
  ProjectResourcesSection: () => <div data-testid="mock-resources-section" />,
}));
vi.mock("./project-lead-picker", () => ({
  ProjectLeadPicker: ({ renderTrigger }: { renderTrigger: (name: string) => React.ReactNode }) => (
    <>{renderTrigger("Alice")}</>
  ),
}));
vi.mock("./project-access", () => ({
  ProjectAccessControl: () => <span>Entire workspace</span>,
}));
vi.mock("./project-start-date-picker", () => ({
  ProjectStartDatePicker: () => <span>Apr 10</span>,
}));
vi.mock("./project-due-date-picker", () => ({
  ProjectDueDatePicker: () => <span>May 15</span>,
}));
vi.mock("../../workflows/project-workflow-row", () => ({
  ProjectWorkflowControl: () => <span>Workspace default</span>,
}));

function makeAgent(index: number): Agent {
  return {
    id: `agent-${index}`,
    workspace_id: "ws-1",
    name: `Agent ${index}`,
    description: index % 2 === 0 ? "Backend specialist" : "Frontend specialist",
    status: "idle",
    archived_at: null,
    runtime_id: `rt-${index}`,
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString(),
  } as unknown as Agent;
}

function makeOptions(count: number): WorkbenchLeadAgentOption[] {
  return Array.from({ length: count }, (_, i) => {
    const agent = makeAgent(i + 1);
    return {
      agent,
      isOnline: i < 15,
      providerLabel: "Claude",
      subtitle: agent.description ?? "",
    };
  });
}

function wrap(ui: React.ReactNode, client?: QueryClient) {
  const qc = client ?? new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return (
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { common, issues, projects } }}>
        {ui}
      </I18nProvider>
    </QueryClientProvider>
  );
}

describe("Project Workbench 4-block redesign", () => {
  beforeEach(() => {
    window.localStorage.clear();
  });

  it("Block 1: scales to 20 agents with search, Recently used, and total count", () => {
    recordRecentLeadAgentId("ws-1", "agent-19");
    const onSelect = vi.fn();
    const onCreateAgent = vi.fn();
    const options = makeOptions(20);

    render(
      wrap(
        <LeadAgentSelectorList
          wsId="ws-1"
          options={options}
          selectedId="agent-19"
          onSelect={onSelect}
          onCreateAgent={onCreateAgent}
        />,
      ),
    );

    expect(screen.getByText("Recently used")).toBeTruthy();
    expect(screen.getByText("Other agents")).toBeTruthy();
    expect(screen.getByText("20 total")).toBeTruthy();
    expect(screen.getByTestId("lead-agent-create-new")).toBeTruthy();

    fireEvent.change(screen.getByTestId("lead-agent-picker-search"), {
      target: { value: "Agent 12" },
    });

    expect(screen.getByTestId("lead-agent-option-agent-12")).toBeTruthy();
    expect(screen.queryByTestId("lead-agent-option-agent-1")).toBeNull();

    fireEvent.click(screen.getByTestId("lead-agent-option-agent-12"));
    expect(onSelect).toHaveBeenCalledWith("agent-12");
  });

  it("chooses from the visible order and leaves composing Enter and empty results alone", () => {
    const onSelect = vi.fn();
    recordRecentLeadAgentId("ws-1", "agent-19");
    render(wrap(
      <LeadAgentSelectorList wsId="ws-1" options={makeOptions(20)} selectedId={null} onSelect={onSelect} />,
    ));
    const search = screen.getByRole("combobox");
    fireEvent.keyDown(search, { key: "ArrowDown" });
    expect(search.getAttribute("aria-activedescendant")).toBe(screen.getByTestId("lead-agent-option-agent-19").id);
    fireEvent.change(search, { target: { value: "Agent 12" } });
    fireEvent.keyDown(search, { key: "Enter", isComposing: true });
    expect(onSelect).not.toHaveBeenCalled();
    fireEvent.keyDown(search, { key: "ArrowDown" });
    fireEvent.keyDown(search, { key: "Enter" });
    expect(onSelect).toHaveBeenCalledWith("agent-12");
    fireEvent.change(search, { target: { value: "no match" } });
    fireEvent.keyDown(search, { key: "Enter" });
    expect(onSelect).toHaveBeenCalledTimes(1);
  });

  it("Block 2: legacy adoption popover discloses shared discussion, uses inline dropdown without a secondary page, and confirms", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const agents = [makeAgent(1), makeAgent(2)];
    qc.setQueryData(agentListOptions("ws-1").queryKey, agents);
    qc.setQueryData(runtimeListOptions("ws-1").queryKey, [
      { id: "rt-1", status: "online", provider: "claude" } as unknown as AgentRuntime,
      { id: "rt-2", status: "offline", provider: "codex" } as unknown as AgentRuntime,
    ]);
    const onSelect = vi.fn();

    render(
      wrap(
        <ProjectWorkbenchLeadPicker
          variant="activate"
          leadAgentId={null}
          projectTitle="Billing Migration"
          issueCount={12}
          onSelect={onSelect}
        />,
        qc,
      ),
    );

    fireEvent.click(screen.getByTestId("activate-project-workbench-btn"));
    expect(screen.getByTestId("adopt-project-workbench-popover")).toBeTruthy();
    expect(screen.getByText('Choose a Lead Agent for "Billing Migration"')).toBeTruthy();
    expect(screen.getByText("Talk to your team here. Mention the lead to ask for help.")).toBeTruthy();

    // No agent selected yet when 2+ agents exist and no recent pick
    expect((screen.getByTestId("adopt-confirm-btn") as HTMLButtonElement).disabled).toBe(true);

    // Open inline dropdown: adoption popover & trigger stay visible (no secondary page)
    fireEvent.click(screen.getByTestId("adopt-select-agent-row"));
    expect(screen.getByTestId("adopt-lead-agent-dropdown")).toBeTruthy();
    expect(screen.queryByTestId("adopt-lead-picker-back")).toBeNull();
    expect(screen.getByTestId("adopt-confirm-btn")).toBeTruthy();

    fireEvent.click(screen.getByTestId("lead-agent-option-agent-1"));

    expect(
      screen.getByText(/Agent 1 will read the Overview and progress across 12 issues/),
    ).toBeTruthy();
    expect((screen.getByTestId("adopt-confirm-btn") as HTMLButtonElement).disabled).toBe(false);

    fireEvent.click(screen.getByTestId("adopt-select-agent-row"));
    fireEvent.keyDown(screen.getByTestId("lead-agent-picker-search"), { key: "Escape" });
    expect(screen.getByTestId("adopt-select-agent-row").textContent).toContain("Agent 1");

    fireEvent.click(screen.getByTestId("adopt-confirm-btn"));
    expect(onSelect).toHaveBeenCalledWith("agent-1");
  });

  it("Block 2: legacy adoption popover auto-preselects when only one workspace agent exists", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(agentListOptions("ws-1").queryKey, [makeAgent(1)]);
    qc.setQueryData(runtimeListOptions("ws-1").queryKey, [
      { id: "rt-1", status: "online", provider: "claude" } as unknown as AgentRuntime,
    ]);
    const onSelect = vi.fn();

    render(
      wrap(
        <ProjectWorkbenchLeadPicker
          variant="activate"
          leadAgentId={null}
          projectTitle="Solo Legacy"
          issueCount={3}
          onSelect={onSelect}
        />,
        qc,
      ),
    );

    fireEvent.click(screen.getByTestId("activate-project-workbench-btn"));
    expect(screen.getByTestId("adopt-select-agent-row").textContent).toContain("Agent 1");
    expect((screen.getByTestId("adopt-confirm-btn") as HTMLButtonElement).disabled).toBe(false);
    fireEvent.click(screen.getByTestId("adopt-confirm-btn"));
    expect(onSelect).toHaveBeenCalledWith("agent-1");
  });

  it("Block 3: Overview embeds inline core properties, collapsible More properties, and omits Progress, Breakdown, and Recent activity", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const project = {
      id: "proj-1",
      workspace_id: "ws-1",
      title: "Project Workbench V0",
      description: "Core goals",
      description_revision: 3,
      status: "in_progress",
      priority: "high",
      lead_type: "member",
      lead_id: "user-1",
      start_date: "2026-04-10",
      due_date: "2026-05-15",
      issue_count: 4,
      done_count: 1,
      archived_at: null,
    } as unknown as Project;

    render(
      wrap(
        <ProjectWorkbenchOverview
          project={project}
          overview={createOverviewDraft(qc, "ws-1", project.id)}
          onUpdate={vi.fn()}
          onStatusChange={vi.fn()}
          onOpenWorkflow={vi.fn()}
        />,
        qc,
      ),
    );

    expect(screen.getByTestId("project-overview-core-properties")).toBeTruthy();
    expect(screen.queryByTestId("project-overview-more-properties-panel")).toBeNull();
    expect(screen.queryByText(/Recent activity/i)).toBeNull();
    expect(screen.queryByTestId("project-overview-progress-section")).toBeNull();
    expect(screen.queryByTestId("project-overview-breakdown-toggle")).toBeNull();

    fireEvent.click(screen.getByTestId("project-overview-more-properties-toggle"));
    expect(screen.getByTestId("project-overview-more-properties-panel")).toBeTruthy();
    expect(screen.getByText("Priority")).toBeTruthy();
    expect(screen.getByText("Start date")).toBeTruthy();
    expect(screen.getByText("Access")).toBeTruthy();
    expect(screen.getByText("Workflow")).toBeTruthy();
  });

  it("Block 4: workbench storage defaults new projects to Issues while preserving prior tab and expanded choices per project", () => {
    expect(readSavedWorkbenchTab("proj-a")).toBe("issues");
    expect(readSavedWorkbenchExpanded("proj-a")).toBe(false);

    // Selecting Overview on proj-a persists Overview for proj-a without affecting new proj-b.
    saveWorkbenchTab("proj-a", "overview");
    saveWorkbenchExpanded("proj-a", true);

    expect(readSavedWorkbenchTab("proj-a")).toBe("overview");
    expect(readSavedWorkbenchTab("proj-b")).toBe("issues");
    expect(readSavedWorkbenchExpanded("proj-a")).toBe(true);
    expect(readSavedWorkbenchExpanded("proj-b")).toBe(false);

    // Switching back to Issues persists Issues; corrupted storage falls back to Issues.
    saveWorkbenchTab("proj-a", "issues");
    expect(readSavedWorkbenchTab("proj-a")).toBe("issues");
    window.localStorage.setItem("multica_project_workbench_tab:proj-corrupt", "unknown");
    expect(readSavedWorkbenchTab("proj-corrupt")).toBe("issues");
  });

  it("persists workbench list display settings (including no grouping) per project and sanitizes manual sort", () => {
    expect(readSavedWorkbenchDisplay("proj-a")).toEqual({});

    saveWorkbenchDisplay("proj-a", {
      listGrouping: "none",
      sortBy: "priority",
      sortDirection: "asc",
      showSubIssues: false,
      hiddenStatuses: ["cancelled"],
    });

    expect(readSavedWorkbenchDisplay("proj-a")).toEqual({
      listGrouping: "none",
      sortBy: "priority",
      sortDirection: "asc",
      showSubIssues: false,
      hiddenStatuses: ["cancelled"],
    });
    expect(readSavedWorkbenchDisplay("proj-b")).toEqual({});

    // Persisted manual sort under ungrouped list normalizes to updated_at desc.
    window.localStorage.setItem(
      "multica_project_workbench_display:proj-manual",
      JSON.stringify({ listGrouping: "none", sortBy: "position", sortDirection: "asc" }),
    );
    expect(readSavedWorkbenchDisplay("proj-manual")).toEqual({
      listGrouping: "none",
      sortBy: "updated_at",
      sortDirection: "desc",
    });

    // Corrupted JSON falls back cleanly.
    window.localStorage.setItem("multica_project_workbench_display:proj-bad", "{broken");
    expect(readSavedWorkbenchDisplay("proj-bad")).toEqual({});
  });
});

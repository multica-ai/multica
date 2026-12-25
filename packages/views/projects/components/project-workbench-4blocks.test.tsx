import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { I18nProvider } from "@multica/core/i18n/react";
import { runtimeListOptions } from "@multica/core/runtimes";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import { projectMembersOptions } from "@multica/core/projects/queries";
import type { Agent, AgentRuntime, MemberWithUser, Project, ProjectMember } from "@multica/core/types";
import { beforeEach, describe, expect, it, vi } from "vitest";
import agentStrings from "../../locales/en/agents.json";
import common from "../../locales/en/common.json";
import issues from "../../locales/en/issues.json";
import onboarding from "../../locales/en/onboarding.json";
import projects from "../../locales/en/projects.json";
import {
  LeadAgentSelectorList,
  recordRecentLeadAgentId,
  type WorkbenchLeadAgentOption,
} from "./lead-agent-selector-list";
import { ProjectLeadChooser, ProjectWorkbenchLeadPicker } from "./project-workbench-lead-picker";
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
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: { listRuntimes: vi.fn(), listRuntimeTrials: vi.fn(), createAgent: vi.fn() },
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (select: (s: { user: { id: string; name: string } }) => unknown) => select({ user: { id: "user-1", name: "Lin" } }),
}));
const v1 = vi.hoisted(() => ({ on: false }));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", feature_flags: { multica_v1: v1.on } }),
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
vi.mock("@multica/core/realtime", () => ({ useWSEvent: () => {} }));
vi.mock("../../platform", () => ({ isDesktopShell: () => true }));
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
    owner_id: "user-1",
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
      <I18nProvider locale="en" resources={{ en: { common, issues, projects, onboarding, agents: agentStrings } }}>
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

  function leadClient(agents: Agent[], projectMembers?: string[], role = "member") {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(agentListOptions("ws-1").queryKey, agents);
    qc.setQueryData(memberListOptions("ws-1").queryKey, [{ user_id: "user-1", role }] as MemberWithUser[]);
    qc.setQueryData(runtimeListOptions("ws-1").queryKey, [
      { id: "rt-1", status: "online", provider: "claude" } as unknown as AgentRuntime,
      { id: "rt-2", status: "offline", provider: "codex" } as unknown as AgentRuntime,
    ]);
    if (projectMembers) {
      qc.setQueryData(projectMembersOptions("ws-1", "p1").queryKey, {
        members: projectMembers.map((user_id) => ({ user_id }) as ProjectMember),
        total: projectMembers.length,
        manager_id: null,
      });
    }
    return qc;
  }

  it("offers retry instead of a create-agent prompt when the initial list fails", async () => {
    const qc = leadClient([]);
    qc.removeQueries({ queryKey: agentListOptions("ws-1").queryKey });
    const project = { id: "p1", visibility: "workspace" } as const;
    render(wrap(<ProjectLeadChooser project={project} onSelect={vi.fn()} />, qc));
    expect(await screen.findByText(agentStrings.page.list_load_failed)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Retry" })).toBeTruthy();
    expect(screen.queryByText(projects.workbench.lead_chooser_no_agents)).toBeNull();
  });

  /** `projectMembers` makes the project private to them. */
  function chooser(agents: Agent[], projectMembers?: string[]) {
    const onSelect = vi.fn();
    const project = { id: "p1", visibility: projectMembers ? "private" : "workspace" } as const;
    render(wrap(<ProjectLeadChooser project={project} onSelect={onSelect} />, leadClient(agents, projectMembers)));
    return onSelect;
  }

  const sharedByOutsider = {
    ...makeAgent(3),
    owner_id: "user-2",
    permission_mode: "public_to",
    invocation_targets: [{ target_type: "workspace", target_id: null }],
  } as Agent;

  it("Block 2: a private project lists only agents whose owner is in it", () => {
    chooser([makeAgent(1), sharedByOutsider], ["user-1"]);
    expect(screen.getByTestId("lead-agent-option-agent-1")).toBeTruthy();
    expect(screen.queryByTestId("lead-agent-option-agent-3")).toBeNull();
  });

  it("Block 2: the same agent is listed once its owner joins, or when the project is not private", () => {
    chooser([sharedByOutsider], ["user-1", "user-2"]);
    expect(screen.getByTestId("lead-agent-option-agent-3")).toBeTruthy();
    cleanup();
    chooser([sharedByOutsider]);
    expect(screen.getByTestId("lead-agent-option-agent-3")).toBeTruthy();
  });

  it("Block 2: with only outsiders' agents the chooser says why there is nothing to pick", () => {
    chooser([sharedByOutsider], ["user-1"]);
    expect(screen.getByText(/belong to people who aren’t members of this project/)).toBeTruthy();
    expect(screen.queryByRole("listbox")).toBeNull();
  });

  it("Block 2: the swap picker follows the project too, and still names a lead whose owner left", () => {
    const project = { id: "p1", visibility: "private", lead_agent_id: "agent-3" } as const;
    render(wrap(<ProjectWorkbenchLeadPicker project={project} onSelect={vi.fn()} />, leadClient([sharedByOutsider], ["user-1"])));
    const trigger = screen.getByTestId("project-lead-agent-trigger");
    expect(trigger).toHaveTextContent("Agent 3");
    fireEvent.click(trigger);
    expect(screen.queryByTestId("lead-agent-option-agent-3")).toBeNull();
    expect(screen.getByText(/belong to people who aren’t members of this project/)).toBeTruthy();
  });

  it("Block 2: the first-entry chooser preselects nothing, even with one agent and a recent pick", () => {
    recordRecentLeadAgentId("ws-1", "agent-1");
    const onSelect = chooser([makeAgent(1)]);
    const option = screen.getByTestId("lead-agent-option-agent-1");
    expect(option).toHaveAttribute("aria-selected", "false");
    expect(onSelect).not.toHaveBeenCalled();
    fireEvent.click(option);
    expect(onSelect).toHaveBeenCalledExactlyOnceWith("agent-1");
  });

  it("Block 2: the chooser lists only agents this person may use and says who is offline", () => {
    const someoneElses = { ...makeAgent(3), permission_mode: "private", owner_id: "user-2" } as Agent;
    chooser([makeAgent(1), makeAgent(2), someoneElses]);
    expect(screen.getByTestId("lead-agent-option-agent-1")).not.toHaveTextContent("Offline");
    expect(screen.getByTestId("lead-agent-option-agent-2")).toHaveTextContent("Offline");
    expect(screen.queryByTestId("lead-agent-option-agent-3")).toBeNull();
  });

  it("Block 2: without a usable agent the chooser explains what to do", () => {
    chooser([{ ...makeAgent(3), permission_mode: "private", owner_id: "user-2" } as Agent]);
    expect(screen.getByText(/You don’t have an agent you can use here yet/)).toBeTruthy();
    expect(screen.queryByRole("listbox")).toBeNull();
  });

  it("keeps Create and start pending when the agent arrives before its binding", async () => {
    v1.on = true;
    const runtime = { id: "rt-1", name: "claude (Mac)", status: "online", provider: "claude", runtime_mode: "local" } as AgentRuntime;
    vi.mocked(api.listRuntimes).mockResolvedValue([runtime]);
    vi.mocked(api.listRuntimeTrials).mockResolvedValue([{ runtime_id: runtime.id, task_id: "t", status: "passed" }]);
    vi.mocked(api.createAgent).mockResolvedValue(makeAgent(1) as Awaited<ReturnType<typeof api.createAgent>>);
    const qc = leadClient([]);
    let finish!: () => void;
    const onSelect = vi.fn(() => new Promise<void>((resolve) => { finish = resolve; }));
    try {
      render(wrap(<ProjectLeadChooser project={{ id: "p1", visibility: "workspace" }} onSelect={onSelect} />, qc));
      fireEvent.click(await screen.findByRole("button", { name: /Connect Claude Code/ }));
      const submit = await screen.findByRole("button", { name: "Create and start" });
      fireEvent.click(submit);
      await waitFor(() => expect(onSelect).toHaveBeenCalledWith("agent-1"));
      expect(qc.getQueryData(agentListOptions("ws-1").queryKey)).toHaveLength(1);
      expect(submit).toBeInTheDocument();
      expect(submit).toBeDisabled();
      expect(screen.getByRole("textbox")).toBeDisabled();
      expect(screen.queryByTestId("project-lead-chooser")).toBeNull();
      // If binding failed, the new agent is available to retry without creating another.
      await act(async () => finish());
      expect(await screen.findByTestId("lead-agent-option-agent-1")).toBeInTheDocument();
    } finally {
      v1.on = false;
      vi.resetAllMocks();
    }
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

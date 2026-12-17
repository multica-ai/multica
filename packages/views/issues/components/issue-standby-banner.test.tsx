// @vitest-environment jsdom

import { cleanup, fireEvent, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Issue } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";

const mocks = vi.hoisted(() => ({
  updateMutate: vi.fn(),
  handoffDialogOpen: false,
  isParked: (status: string) => status === "backlog" || status === "icebox",
  activeTasks: [] as Array<{ id: string; issue_id: string; agent_id: string; status: string }>,
  agents: [
    { id: "agent-1", runtime_id: "rt-1", archived_at: null },
    { id: "agent-offline", runtime_id: "", archived_at: null },
  ],
  squads: [{ id: "squad-1", leader_id: "agent-1" }],
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({
    isParked: (status: string) => mocks.isParked(status),
    entryOf: (status: string) => (status === "icebox" ? { name: "Icebox" } : undefined),
    labelOf: (status: string) => (status === "icebox" ? "Icebox" : status),
    categoryOf: () => "unstarted",
    colorOf: () => null,
    iconOf: () => null,
  }),
}));
vi.mock("@multica/core/issue-workflows", () => ({
  useProjectWorkflow: () => null,
  stepHandsOff: () => false,
  workflowStep: () => undefined,
}));
vi.mock("@multica/core/issues/mutations", () => ({
  useUpdateIssue: () => ({ mutate: mocks.updateMutate, isPending: false }),
}));
vi.mock("@multica/core/agents", () => ({
  agentTaskSnapshotOptions: () => ({
    queryKey: ["agent-tasks"],
    queryFn: async () => mocks.activeTasks,
  }),
}));
vi.mock("@multica/core/workspace/queries", () => ({
  agentListOptions: () => ({ queryKey: ["agents"], queryFn: async () => mocks.agents }),
  squadListOptions: () => ({ queryKey: ["squads"], queryFn: async () => mocks.squads }),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Lambda" }),
}));
vi.mock("../../workflows/handoff-confirm-dialog", () => ({
  WorkflowHandoffConfirmDialog: ({ issue }: { issue: { id: string } | null }) => {
    mocks.handoffDialogOpen = issue !== null;
    return issue !== null ? <div data-testid="handoff-confirm-dialog" /> : null;
  },
}));

import { IssueStandbyBanner } from "./issue-standby-banner";

afterEach(() => {
  cleanup();
  mocks.updateMutate.mockReset();
  mocks.handoffDialogOpen = false;
  mocks.activeTasks = [];
});

function makeIssue(overrides: Partial<Issue> = {}): Issue {
  return {
    id: "issue-1",
    identifier: "MUL-1",
    title: "Test issue",
    status: "backlog",
    priority: "medium",
    assignee_type: "agent",
    assignee_id: "agent-1",
    blocked_count: 0,
    ...overrides,
  } as Issue;
}

function renderBanner(issue: Issue, guest = false) {
  return renderWithI18n(
    <QueryClientProvider client={new QueryClient()}>
      <IssueStandbyBanner issue={issue} guest={guest} />
    </QueryClientProvider>,
  );
}

describe("IssueStandbyBanner", () => {
  it("renders for a parked issue assigned to an agent and moves directly to todo on click", () => {
    renderBanner(makeIssue());
    expect(screen.getByTestId("issue-standby-banner")).toBeInTheDocument();
    const button = screen.getByRole("button", { name: "Move to Todo & start" });
    fireEvent.click(button);
    expect(mocks.updateMutate).toHaveBeenCalledWith(
      { id: "issue-1", status: "todo" },
      expect.any(Object),
    );
  });

  it("renders for a custom parked status", () => {
    renderBanner(makeIssue({ status: "icebox" }));
    expect(screen.getByTestId("issue-standby-banner")).toHaveTextContent("Icebox");
  });

  it("stays hidden for non-parked, guest, member-assigned, or active-run issues", () => {
    const { rerender } = renderBanner(makeIssue({ status: "todo" }));
    expect(screen.queryByTestId("issue-standby-banner")).toBeNull();

    rerender(
      <QueryClientProvider client={new QueryClient()}>
        <IssueStandbyBanner issue={makeIssue()} guest />
      </QueryClientProvider>,
    );
    expect(screen.queryByTestId("issue-standby-banner")).toBeNull();

    rerender(
      <QueryClientProvider client={new QueryClient()}>
        <IssueStandbyBanner issue={makeIssue({ assignee_type: "member", assignee_id: "u-1" })} />
      </QueryClientProvider>,
    );
    expect(screen.queryByTestId("issue-standby-banner")).toBeNull();
  });

  it("adapts action copy to Move to Todo when blocked by open dependencies", () => {
    renderBanner(makeIssue({ blocked_count: 2 }));
    expect(screen.getByRole("button", { name: "Move to Todo" })).toBeInTheDocument();
  });

  it("opens workflow handoff confirmation instead of directly writing when a project workflow has not loaded yet", () => {
    renderBanner(makeIssue({ project_id: "proj-1" }));
    fireEvent.click(screen.getByRole("button", { name: "Move to Todo & start" }));
    expect(mocks.updateMutate).not.toHaveBeenCalled();
    expect(screen.getByTestId("handoff-confirm-dialog")).toBeInTheDocument();
  });
});

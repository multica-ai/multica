import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useModalStore } from "@multica/core/modals";
import type { Issue, IssueAssigneeType } from "@multica/core/types";
import { AppLink, NavigationProvider, type NavigationAdapter } from "../../navigation";
import {
  IssueSurfaceActionsProvider,
  type IssueSurfaceActions,
} from "../surface/actions-context";
import { BoardCardContent } from "./board-card";

const queryData = vi.hoisted(() => new Map<string, unknown[]>());

vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: ({ queryKey }: { queryKey: readonly unknown[] }) => ({
    data: queryData.get(queryKey.join("/")) ?? [],
  }),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/properties", () => ({
  propertyListOptions: () => ({ queryKey: ["properties"] }),
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } }) => unknown) =>
    selector({ user: { id: "viewer-1" } }),
}));

vi.mock("@multica/core/agents", () => ({
  agentTaskSnapshotOptions: () => ({ queryKey: ["agent-tasks"] }),
  isAgentRuntimeBound: () => true,
  useRecentAgents: () => ({ recentAgents: [], recentIds: new Set(), recordRecentAgent: vi.fn() }),
  useAgentPresenceDetail: () => ({ availability: "offline", workload: null }),
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", slug: "acme" }),
  useWorkspacePaths: () => ({
    memberDetail: (id: string) => `/acme/members/${id}`,
    agentDetail: (id: string) => `/acme/agents/${id}`,
    squadDetail: (id: string) => `/acme/squads/${id}`,
  }),
}));

const viewState = vi.hoisted(() => ({
  viewMode: "board",
  grouping: "status",
  swimlaneGrouping: "assignee",
  cardProperties: {
    priority: false,
    description: false,
    assignee: true,
    startDate: true,
    dueDate: true,
    project: false,
    childProgress: false,
    labels: false,
  },
  cardPropertyIds: [],
}));

vi.mock("@multica/core/issues/stores/view-store-context", () => ({
  useViewStore: (selector: (state: typeof viewState) => unknown) => selector(viewState),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (type: string) => `Assigned ${type}`,
    getActorInitials: () => "AA",
    getActorAvatarUrl: () => null,
    hasActor: () => true,
  }),
}));

vi.mock("../../i18n", () => ({
  useLocale: () => "en",
  useT: () => ({ t: () => "Translated" }),
  useTimeAgo: () => () => "now",
}));

vi.mock("../../agents/components/agent-profile-card", () => ({
  AgentProfileCard: () => null,
}));

vi.mock("../../agents/components/agent-live-peek-card", () => ({
  AgentLivePeekCard: () => null,
}));

vi.mock("../../members/member-profile-card", () => ({
  MemberProfileCard: () => null,
}));

vi.mock("../../squads/components/squad-profile-card", () => ({
  SquadProfileCard: () => null,
}));

vi.mock("./issue-agent-activity-indicator", () => ({
  IssueAgentActivityIndicator: () => null,
}));

const navigation: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/acme/issues",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (path) => `https://app.example${path}`,
};

const actions: IssueSurfaceActions = {
  isPending: false,
  createIssue: vi.fn(),
  updateIssue: vi.fn(),
  moveIssue: vi.fn(),
  batchUpdate: vi.fn().mockResolvedValue({ updated: 1 }),
  batchDelete: vi.fn().mockResolvedValue(undefined),
};

function makeIssue(assigneeType: IssueAssigneeType): Issue {
  return {
    id: `issue-${assigneeType}`,
    workspace_id: "ws-1",
    number: 6082,
    identifier: "MUL-6082",
    title: "Fix Board assignee interaction",
    description: null,
    status: "todo",
    priority: "none",
    assignee_type: assigneeType,
    assignee_id: `${assigneeType}-1`,
    creator_type: "member",
    creator_id: "member-1",
    parent_issue_id: null,
    project_id: null,
    position: 1,
    stage: null,
    start_date: "2026-08-12",
    due_date: "2026-08-13",
    metadata: {},
    properties: {},
    labels: [],
    created_at: "2026-08-12T00:00:00Z",
    updated_at: "2026-08-12T00:00:00Z",
  };
}

describe("BoardCardContent assignee picker", () => {
  it.each<IssueAssigneeType>(["member", "agent", "squad"])(
    "opens the picker from an avatar-only %s assignee without navigating the card",
    (assigneeType) => {
      const issue = makeIssue(assigneeType);
      const { container } = render(
        <NavigationProvider value={navigation}>
          <IssueSurfaceActionsProvider actions={actions}>
            <AppLink href={`/acme/issues/${issue.id}`}>
              <BoardCardContent issue={issue} editable />
            </AppLink>
          </IssueSurfaceActionsProvider>
        </NavigationProvider>,
      );
      const avatar = container.querySelector('[data-slot="avatar"]');

      expect(avatar).not.toBeNull();
      expect(avatar!.closest('[role="link"]')).toBeNull();
      expect(fireEvent.click(avatar!)).toBe(false);
      expect(screen.getByRole("textbox")).toBeInTheDocument();
      expect(navigation.push).not.toHaveBeenCalled();
    },
  );

  it("does not repeat the assignee inside an assignee-grouped board", () => {
    viewState.grouping = "assignee";
    const issue = makeIssue("member");
    const { container } = render(
      <NavigationProvider value={navigation}>
        <IssueSurfaceActionsProvider actions={actions}>
          <BoardCardContent issue={issue} editable />
        </IssueSurfaceActionsProvider>
      </NavigationProvider>,
    );

    expect(container.querySelector('[data-slot="avatar"]')).toBeNull();
    viewState.grouping = "status";
  });

  it("does not repeat the assignee inside an assignee-grouped swimlane", () => {
    viewState.viewMode = "swimlane";
    const issue = makeIssue("member");
    const { container } = render(
      <NavigationProvider value={navigation}>
        <IssueSurfaceActionsProvider actions={actions}>
          <BoardCardContent issue={issue} editable />
        </IssueSurfaceActionsProvider>
      </NavigationProvider>,
    );

    expect(container.querySelector('[data-slot="avatar"]')).toBeNull();
    viewState.viewMode = "board";
  });

  it("does not add a row when child progress arrives on an otherwise unassigned card", () => {
    const issue = {
      ...makeIssue("member"),
      assignee_type: null,
      assignee_id: null,
      start_date: null,
      due_date: null,
    };
    const card = (progress?: { done: number; total: number }) => (
      <NavigationProvider value={navigation}>
        <IssueSurfaceActionsProvider actions={actions}>
          <BoardCardContent issue={issue} editable childProgress={progress} />
        </IssueSurfaceActionsProvider>
      </NavigationProvider>
    );
    viewState.cardProperties.childProgress = true;
    try {
      const { container, rerender } = render(card());
      const rows = container.querySelector('[data-mc="board-card"]')!.children;
      const initialCount = rows.length;
      rerender(card({ done: 1, total: 2 }));
      expect(screen.getByText("1/2")).toBeInTheDocument();
      expect(rows.length).toBe(initialCount);
    } finally {
      viewState.cardProperties.childProgress = false;
    }
  });

  it("keeps empty priority and assignee fields visually silent", () => {
    viewState.cardProperties.priority = true;
    const issue = {
      ...makeIssue("member"),
      assignee_type: null,
      assignee_id: null,
      start_date: null,
      due_date: null,
    };
    const { container } = render(
      <NavigationProvider value={navigation}>
        <IssueSurfaceActionsProvider actions={actions}>
          <BoardCardContent issue={issue} editable />
        </IssueSurfaceActionsProvider>
      </NavigationProvider>,
    );

    expect(container.querySelector("svg")).toBeNull();
    expect(screen.queryByText("Translated")).not.toBeInTheDocument();
    viewState.cardProperties.priority = false;
  });
});

// The card picker is a single-issue write like the right-click menu on the
// same card, so handing the issue to an agent routes on the run-confirm gate
// (MUL-6463). The gate's matrix lives in ../actions/run-confirm-gate.test.ts.
describe("BoardCardContent assignee picker run confirmation", () => {
  afterEach(() => {
    queryData.clear();
    vi.mocked(actions.updateIssue).mockClear();
    useModalStore.getState().close();
  });

  function renderAndPick(name: string) {
    queryData.set("workspaces/ws-1/members", [
      { user_id: "viewer-1", name: "Viewer", role: "member" },
      { user_id: "member-2", name: "Teammate", role: "member" },
    ]);
    queryData.set("workspaces/ws-1/agents", [
      { id: "agent-2", name: "Builder", owner_id: "viewer-1", archived_at: null },
    ]);
    const issue = makeIssue("member");
    const { container } = render(
      <NavigationProvider value={navigation}>
        <IssueSurfaceActionsProvider actions={actions}>
          <BoardCardContent issue={issue} editable />
        </IssueSurfaceActionsProvider>
      </NavigationProvider>,
    );
    fireEvent.click(container.querySelector('[data-slot="avatar"]')!);
    fireEvent.click(screen.getByRole("button", { name: new RegExp(name) }));
    return issue;
  }

  it("confirms before handing the issue to an agent", () => {
    const issue = renderAndPick("Builder");

    const { modal, data } = useModalStore.getState();
    expect(modal).toBe("issue-run-confirm");
    expect(data).toMatchObject({
      issueIds: [issue.id],
      mode: "assign",
      assigneeType: "agent",
      assigneeId: "agent-2",
    });
    expect(actions.updateIssue).not.toHaveBeenCalled();
  });

  it("applies a member reassignment directly", () => {
    const issue = renderAndPick("Teammate");

    expect(useModalStore.getState().modal).toBeNull();
    expect(actions.updateIssue).toHaveBeenCalledWith(
      issue.id,
      { assignee_type: "member", assignee_id: "member-2" },
      expect.anything(),
    );
  });
});

import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useModalStore } from "@multica/core/modals";
import { renderWithI18n } from "../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { WorkflowsPage } from "./workflows-page";

const fixture = vi.hoisted(() => ({
  search: "",
  replace: vi.fn(),
  workflows: [
    {
      id: "wf-delivery",
      workspace_id: "ws-1",
      name: "Delivery",
      description: "Build and ship features",
      is_default: false,
      owner_id: "u-1",
      steps: [
        {
          status_key: "todo",
          handler: { type: "agent", id: "ag-1" },
          instructions: "Scope the work",
        },
        {
          status_key: "in_review",
          handler: { type: "member", id: "u-1" },
          instructions: "Verify before merge",
        },
        {
          status_key: "blocked",
          handler: { type: "none" },
          instructions: "Record blocker",
        },
      ],
      project_ids: ["p-1"],
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    },
  ],
  projects: [
    {
      id: "p-1",
      title: "Desktop 2.0",
      workflow_id: "wf-delivery",
      icon: null,
      lead_type: "member",
      lead_id: "u-1",
      archived_at: null,
    },
  ],
  issues: [
    {
      id: "iss-1",
      identifier: "ACM-1",
      title: "Add native workflow board",
      status: "todo",
      project_id: "p-1",
      assignee_type: "agent",
      assignee_id: "ag-1",
    },
    {
      id: "iss-2",
      identifier: "ACM-2",
      title: "Waiting for API spec",
      status: "blocked",
      project_id: "p-1",
      assignee_type: null,
      assignee_id: null,
    },
  ],
  agentTasks: [
    {
      id: "task-1",
      agent_id: "ag-1",
      runtime_id: "rt-1",
      issue_id: "iss-1",
      status: "running",
      priority: 0,
      dispatched_at: null,
      started_at: null,
      completed_at: null,
      result: null,
      error: null,
      created_at: "2026-01-01T00:00:00Z",
    },
  ],
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (sel: (s: { user: { id: string } }) => unknown) =>
    sel({ user: { id: "u-1" } }),
}));
vi.mock("@multica/core/permissions", () => ({ useIsGuest: () => false }));
vi.mock("@multica/core/workspace/avatar-url", () => ({
  resolvePublicFileUrl: (url: string | null | undefined) => url ?? null,
}));
vi.mock("@multica/core/agents", () => ({
  agentTaskSnapshotOptions: () => ({
    queryKey: ["agent-tasks"],
    queryFn: async () => fixture.agentTasks,
    initialData: fixture.agentTasks,
  }),
}));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useWorkspacePaths: () => actual.paths.workspace("acme"),
  };
});
vi.mock("@multica/core/issue-workflows/queries", () => ({
  issueWorkflowListOptions: () => ({
    queryKey: ["workflows"],
    queryFn: async () => fixture.workflows,
    initialData: fixture.workflows,
  }),
}));
vi.mock("@multica/core/projects/queries", () => ({
  projectListOptions: () => ({
    queryKey: ["projects"],
    queryFn: async () => fixture.projects,
    initialData: fixture.projects,
  }),
}));
vi.mock("@multica/core/issues/queries", () => ({
  issueListOptions: () => ({
    queryKey: ["issues"],
    queryFn: async () => fixture.issues,
    initialData: fixture.issues,
  }),
}));
vi.mock("@multica/core/workspace/queries", () => ({
  agentListOptions: () => ({
    queryKey: ["agents"],
    queryFn: async () => [{ id: "ag-1", name: "Builder", avatar_url: null }],
    initialData: [{ id: "ag-1", name: "Builder", avatar_url: null }],
  }),
  squadListOptions: () => ({
    queryKey: ["squads"],
    queryFn: async () => [],
    initialData: [],
  }),
  memberListOptions: () => ({
    queryKey: ["members"],
    queryFn: async () => [{ user_id: "u-1", name: "Alex", avatar_url: null }],
    initialData: [{ user_id: "u-1", name: "Alex", avatar_url: null }],
  }),
}));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({
    categoryOf: (key: string) =>
      key === "done" ? "done" : key === "cancelled" ? "closed" : "started",
  }),
}));
vi.mock("../issues/utils/status-label", () => ({
  useStatusLabel: () => (key: string) =>
    key === "todo"
      ? "Todo"
      : key === "in_review"
        ? "In Review"
        : key === "blocked"
          ? "Blocked"
          : key,
}));
vi.mock("../navigation", () => ({
  AppLink: ({
    href,
    children,
    ...props
  }: { href: string; children: ReactNode } & Record<string, unknown>) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
  useNavigation: () => ({
    pathname: "/acme/workflows",
    searchParams: new URLSearchParams(fixture.search),
    hash: "",
    push: vi.fn(),
    replace: fixture.replace,
    back: vi.fn(),
    getShareableUrl: (path: string) => path,
  }),
  NavigationProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
}));

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const nav = {
    pathname: "/acme/workflows",
    searchParams: new URLSearchParams(fixture.search),
    hash: "",
    push: vi.fn(),
    replace: fixture.replace,
    back: vi.fn(),
    getShareableUrl: (path: string) => path,
  } as NavigationAdapter;

  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <NavigationProvider value={nav}>
        <WorkflowsPage />
      </NavigationProvider>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  useModalStore.setState({ modal: null, data: null });
  fixture.search = "";
  fixture.replace.mockReset();
  fixture.workflows = [fixture.workflows[0]!];
});

describe("WorkflowsPage", () => {
  it("renders workflow steps, live running badge, step progress, and toggles blocked filter", () => {
    renderPage();

    expect(screen.getByText("Delivery")).toBeInTheDocument();
    expect(screen.getByText("Todo")).toBeInTheDocument();
    expect(screen.getByText("In Review")).toBeInTheDocument();
    expect(screen.queryByText("Blocked")).toBeNull();
    expect(screen.getByText("Add native workflow board")).toBeInTheDocument();
    expect(screen.getByText("Running")).toBeInTheDocument();
    expect(screen.getByText("1/2")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /1 blocked/i }));
    expect(screen.getByText("Blocked")).toBeInTheDocument();
    expect(screen.getByText("Waiting for API spec")).toBeInTheDocument();
    expect(screen.queryByText("Todo")).toBeNull();
  });

  it("opens create-issue modal seeded with the step and linked project", () => {
    renderPage();

    fireEvent.click(screen.getByRole("button", { name: "Start here" }));
    expect(useModalStore.getState().modal).toBe("create-issue");
    expect(useModalStore.getState().data).toEqual({
      status: "todo",
      project_id: "p-1",
      assignee_type: null,
      assignee_id: null,
    });
  });

  it("defaults to Overview when multiple workflows exist and drills into Board view", () => {
    fixture.workflows = [
      fixture.workflows[0]!,
      {
        ...fixture.workflows[0]!,
        id: "wf-default",
        name: "Default",
        is_default: true,
        project_ids: [],
      },
    ];

    renderPage();

    expect(screen.getByText("Running now")).toBeInTheDocument();
    expect(screen.getByText("Blocked & failed")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Open board" }).length).toBe(2);

    fireEvent.click(screen.getAllByRole("button", { name: "Open board" })[0]!);
    expect(fixture.replace).toHaveBeenCalledWith(
      "/acme/workflows?view=board&workflow=wf-delivery",
    );
  });
});

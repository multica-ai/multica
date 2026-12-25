// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { setApiInstance } from "@multica/core/api";
import { I18nProvider } from "@multica/core/i18n/react";
import { issueStatusKeys } from "@multica/core/issue-statuses";
import { issueKeys } from "@multica/core/issues/queries";
import { DEFAULT_SUB_ISSUE_ROW_PROPERTIES } from "@multica/core/issues/stores/sub-issue-display-store";
import { useModalStore } from "@multica/core/modals";
import { workspaceUndoStack } from "@multica/core/undo";
import type {
  Issue,
  IssueStatusEntry,
  IssueWorkflow,
  WorkflowHandoffPreview,
} from "@multica/core/types";
import enCommon from "../../locales/en/common.json";
import enIssues from "../../locales/en/issues.json";
import enModals from "../../locales/en/modals.json";

const WS_ID = "ws-1";
const TEST_RESOURCES = {
  en: { common: enCommon, issues: enIssues, modals: enModals },
};

const mockApi = vi.hoisted(() => ({
  updateIssue: vi.fn(),
  previewWorkflowHandoff: vi.fn(),
  listMembers: vi.fn(),
  listAgents: vi.fn(),
  listSquads: vi.fn(),
}));

const mockNavigate = vi.hoisted(() => vi.fn());
let activeWorkflow: IssueWorkflow | null = null;

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => WS_ID,
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector?: (s: { user: { id: string; email: string; name: string }; isAuthenticated: boolean }) => unknown) => {
      const state = {
        user: { id: "user-1", email: "user@test.com", name: "Alice" },
        isAuthenticated: true,
      };
      return selector ? selector(state) : state;
    },
    {
      getState: () => ({
        user: { id: "user-1", email: "user@test.com", name: "Alice" },
        isAuthenticated: true,
      }),
    },
  ),
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useCurrentWorkspace: () => ({ id: WS_ID, name: "Test WS", slug: "test" }),
    useWorkspacePaths: () => actual.paths.workspace("test"),
  };
});

vi.mock("@multica/core/issue-workflows", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/issue-workflows")>()),
  useProjectWithWorkflow: () => ({
    project: null,
    workflow: activeWorkflow,
    defaultWorkflow: null,
  }),
}));

vi.mock("@multica/core/workspace/queries", () => ({
  memberListOptions: () => ({
    queryKey: ["workspaces", WS_ID, "members"],
    queryFn: () => mockApi.listMembers(),
  }),
  agentListOptions: () => ({
    queryKey: ["workspaces", WS_ID, "agents"],
    queryFn: () => mockApi.listAgents(),
  }),
  squadListOptions: () => ({
    queryKey: ["workspaces", WS_ID, "squads"],
    queryFn: () => mockApi.listSquads(),
  }),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getMemberName: (id: string) => (id === "user-1" ? "Alice" : "Unknown"),
    getAgentName: (id: string) =>
      ({ "agent-a": "Agent A", "agent-b": "Agent B" }[id] ?? "Unknown Agent"),
    getActorName: (type: string, id: string) => {
      if (type === "member" && id === "user-1") return "Alice";
      if (type === "agent") return { "agent-a": "Agent A", "agent-b": "Agent B" }[id] ?? "Unknown Agent";
      if (type === "squad" && id === "squad-1") return "Core Squad";
      return "Unknown";
    },
    getActorInitials: (type: string, id: string) => {
      if (type === "member") return "AL";
      if (type === "squad") return "CS";
      return id === "agent-b" ? "AB" : "AA";
    },
    getActorAvatarUrl: () => null,
    hasActor: () => true,
  }),
}));

vi.mock("../../navigation", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../navigation")>();
  return {
    ...actual,
    AppLink: ({ children, href, ...props }: React.AnchorHTMLAttributes<HTMLAnchorElement> & { href: string }) => (
      <a href={href} {...props}>
        {children}
      </a>
    ),
    useNavigation: () => ({
      push: mockNavigate,
      pathname: "/test/issues/TES-1",
      getShareableUrl: (p: string) => `https://app.multica.com${p}`,
    }),
    useIntentNavigate: () => mockNavigate,
  };
});

vi.mock("./issue-agent-activity-indicator", () => ({
  IssueAgentActivityIndicator: () => null,
}));

vi.mock("sonner", () => ({
  toast: {
    error: vi.fn(),
    success: vi.fn(),
    warning: vi.fn(),
    dismiss: vi.fn(),
  },
}));

import { SubIssueRow } from "./issue-detail";
import { IssueContextMenuProvider } from "../actions";
import { IssueSurfaceSelectionProvider, useCreateIssueSurfaceSelection } from "../surface/selection-context";
import { RunConfirmModal } from "../../modals/run-confirm";

const STATUS_ENTRIES: IssueStatusEntry[] = [
  {
    id: "s-backlog",
    workspace_id: WS_ID,
    key: "backlog",
    name: "Backlog",
    description: "",
    category: "unstarted",
    color: "#9ca3af",
    icon: "circle-dashed",
    position: 0,
    is_system: true,
    archived_at: null,
    parks_agent: true,
    created_at: "",
    updated_at: "",
  },
  {
    id: "s-todo",
    workspace_id: WS_ID,
    key: "todo",
    name: "Todo",
    description: "",
    category: "unstarted",
    color: "#6b7280",
    icon: "circle",
    position: 1,
    is_system: true,
    archived_at: null,
    parks_agent: false,
    created_at: "",
    updated_at: "",
  },
];

function makeChild(overrides: Partial<Issue> = {}): Issue {
  return {
    id: "child-1",
    workspace_id: WS_ID,
    number: 11,
    identifier: "TES-11",
    title: "Child task",
    description: "",
    status: "backlog",
    priority: "high",
    assignee_type: "agent",
    assignee_id: "agent-a",
    creator_type: "member",
    creator_id: "user-1",
    parent_issue_id: "parent-1",
    project_id: "proj-1",
    position: 0,
    stage: null,
    start_date: null,
    due_date: "2026-06-15",
    metadata: {},
    properties: {},
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    revision: 1,
    ...overrides,
  };
}

function ModalHost() {
  const modal = useModalStore((s) => s.modal);
  const data = useModalStore((s) => s.data);
  const close = useModalStore((s) => s.close);
  if (modal !== "issue-run-confirm") return null;
  return <RunConfirmModal open onClose={close} data={data} />;
}

function renderSubIssueRow(child: Issue, options: { guest?: boolean } = {}) {
  const qc = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  qc.setQueryData(issueStatusKeys.list(WS_ID), { statuses: STATUS_ENTRIES });
  qc.setQueryData<Issue[]>(issueKeys.children(WS_ID, "parent-1"), [child]);

  function Host() {
    const selection = useCreateIssueSurfaceSelection("sub-issues");
    return (
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <IssueContextMenuProvider>
            <IssueSurfaceSelectionProvider selection={selection}>
              <SubIssueRow
                child={child}
                rowProps={DEFAULT_SUB_ISSUE_ROW_PROPERTIES}
                customProperties={[]}
                guest={options.guest}
              />
              <ModalHost />
            </IssueSurfaceSelectionProvider>
          </IssueContextMenuProvider>
        </QueryClientProvider>
      </I18nProvider>
    );
  }

  return { qc, ...render(<Host />) };
}

beforeEach(() => {
  vi.clearAllMocks();
  activeWorkflow = null;
  useModalStore.getState().close();
  workspaceUndoStack.clear(WS_ID);
  mockApi.listMembers.mockResolvedValue([
    { user_id: "user-1", name: "Alice", email: "user@test.com", role: "admin" },
  ]);
  mockApi.listAgents.mockResolvedValue([
    {
      id: "agent-a",
      workspace_id: WS_ID,
      name: "Agent A",
      runtime_mode: "local",
      runtime_id: "rt-1",
      owner_id: "user-1",
      permission_mode: "private",
      archived_at: null,
    },
    {
      id: "agent-b",
      workspace_id: WS_ID,
      name: "Agent B",
      runtime_mode: "local",
      runtime_id: "rt-1",
      owner_id: "user-1",
      permission_mode: "private",
      archived_at: null,
    },
  ]);
  mockApi.listSquads.mockResolvedValue([]);
  mockApi.updateIssue.mockImplementation(async (id: string, body: Partial<Issue>) => ({
    ...makeChild({ id }),
    ...body,
    revision: 2,
  }));
  setApiInstance(mockApi as never);
});

afterEach(() => {
  cleanup();
  useModalStore.getState().close();
  workspaceUndoStack.clear(WS_ID);
});

describe("SubIssueRow regressions (MUL-11127)", () => {
  it("submits a confirmed workflow handoff directly with stop_previous_assignee_runs without double-confirming", async () => {
    activeWorkflow = {
      id: "wf-1",
      workspace_id: WS_ID,
      name: "Delivery",
      description: "",
      is_default: false,
      owner_id: null,
      project_ids: ["proj-1"],
      steps: [
        { status_key: "backlog", handler: { type: "none" }, instructions: "" },
        { status_key: "todo", handler: { type: "agent", id: "agent-b" }, instructions: "Take over" },
      ],
      created_at: "",
      updated_at: "",
    };
    mockApi.previewWorkflowHandoff.mockResolvedValue({
      handoff: true,
      workflow_name: "Delivery",
      from_status: "backlog",
      to_status: "todo",
      handler_type: "agent",
      handler_id: "agent-b",
      previous_assignee_type: "agent",
      previous_assignee_id: "agent-a",
      previous_runs: [
        {
          task_id: "task-a",
          agent_id: "agent-a",
          status: "running",
          started_at: new Date(Date.now() - 2 * 60_000).toISOString(),
        },
      ],
      brief: "Hand off to Agent B",
    } satisfies WorkflowHandoffPreview);

    const child = makeChild({ status: "backlog", assignee_type: "agent", assignee_id: "agent-a" });
    renderSubIssueRow(child);

    const row = screen.getByText("Child task").closest<HTMLElement>('[class~="group/row"]')!;
    fireEvent.click(within(row).getAllByRole("button")[0]!);
    fireEvent.click(await screen.findByText("Todo"));

    // Workflow handoff confirmation opens naming Agent B and offering to stop Agent A.
    const confirmBtn = await screen.findByRole("button", { name: "Move to Todo" });
    await waitFor(() => expect(confirmBtn).not.toBeDisabled());
    fireEvent.click(confirmBtn);

    await waitFor(() =>
      expect(mockApi.updateIssue).toHaveBeenCalledWith("child-1", {
        status: "todo",
        stop_previous_assignee_runs: true,
      }),
    );
    // Must not open a second run-confirm dialog naming Agent A.
    expect(useModalStore.getState().modal).toBeNull();
    expect(screen.queryByText("Start work now?")).toBeNull();
  });

  it("supports 'Don't start yet' in the same handoff dialog for a same-handler parked promotion", async () => {
    activeWorkflow = {
      id: "wf-1",
      workspace_id: WS_ID,
      name: "Delivery",
      description: "",
      is_default: false,
      owner_id: null,
      project_ids: ["proj-1"],
      steps: [
        { status_key: "backlog", handler: { type: "none" }, instructions: "" },
        { status_key: "todo", handler: { type: "agent", id: "agent-a" }, instructions: "Start work" },
      ],
      created_at: "",
      updated_at: "",
    };
    mockApi.previewWorkflowHandoff.mockResolvedValue({
      handoff: true,
      workflow_name: "Delivery",
      from_status: "backlog",
      to_status: "todo",
      handler_type: "agent",
      handler_id: "agent-a",
      previous_assignee_type: "agent",
      previous_assignee_id: "agent-a",
      previous_runs: [],
      brief: "Start work",
    } satisfies WorkflowHandoffPreview);

    const child = makeChild({ status: "backlog", assignee_type: "agent", assignee_id: "agent-a" });
    renderSubIssueRow(child);

    const row = screen.getByText("Child task").closest<HTMLElement>('[class~="group/row"]')!;
    fireEvent.click(within(row).getAllByRole("button")[0]!);
    fireEvent.click(await screen.findByText("Todo"));

    const dontStart = await screen.findByRole("button", { name: "Don't start yet" });
    expect(screen.getAllByText(/Agent A/).length).toBeGreaterThan(0);
    fireEvent.click(dontStart);

    await waitFor(() =>
      expect(mockApi.updateIssue).toHaveBeenCalledWith("child-1", {
        status: "todo",
        suppress_run: true,
      }),
    );
    expect(useModalStore.getState().modal).toBeNull();
    await waitFor(() => expect(workspaceUndoStack.hasUndo(WS_ID)).toBe(true));
  });

  it("supports 'Don't start yet' in the handoff dialog when reassigning A -> B, keeping stop_previous_assignee_runs independent, and writes nothing on cancel", async () => {
    activeWorkflow = {
      id: "wf-1",
      workspace_id: WS_ID,
      name: "Delivery",
      description: "",
      is_default: false,
      owner_id: null,
      project_ids: ["proj-1"],
      steps: [
        { status_key: "backlog", handler: { type: "none" }, instructions: "" },
        { status_key: "todo", handler: { type: "agent", id: "agent-b" }, instructions: "Take over" },
      ],
      created_at: "",
      updated_at: "",
    };
    mockApi.previewWorkflowHandoff.mockResolvedValue({
      handoff: true,
      workflow_name: "Delivery",
      from_status: "backlog",
      to_status: "todo",
      handler_type: "agent",
      handler_id: "agent-b",
      previous_assignee_type: "agent",
      previous_assignee_id: "agent-a",
      previous_runs: [
        {
          task_id: "task-a",
          agent_id: "agent-a",
          status: "running",
          started_at: new Date(Date.now() - 2 * 60_000).toISOString(),
        },
      ],
      brief: "Hand off to Agent B",
    } satisfies WorkflowHandoffPreview);

    const child = makeChild({ status: "backlog", assignee_type: "agent", assignee_id: "agent-a" });
    renderSubIssueRow(child);

    const openTodoHandoff = async () => {
      const row = screen.getByText("Child task").closest<HTMLElement>('[class~="group/row"]')!;
      fireEvent.click(within(row).getAllByRole("button")[0]!);
      fireEvent.click(await screen.findByText("Todo"));
      return screen.findByRole("button", { name: "Don't start yet" });
    };

    // Cancel writes nothing and registers no undo.
    await openTodoHandoff();
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(mockApi.updateIssue).not.toHaveBeenCalled();
    expect(useModalStore.getState().modal).toBeNull();
    expect(workspaceUndoStack.hasUndo(WS_ID)).toBe(false);

    // Don't start yet with "Stop Agent A" checked (default) sends both flags.
    const dontStartStop = await openTodoHandoff();
    fireEvent.click(dontStartStop);
    await waitFor(() =>
      expect(mockApi.updateIssue).toHaveBeenCalledWith("child-1", {
        status: "todo",
        stop_previous_assignee_runs: true,
        suppress_run: true,
      }),
    );
    expect(useModalStore.getState().modal).toBeNull();

    // Don't start yet with "Stop Agent A" unchecked sends only suppress_run.
    mockApi.updateIssue.mockClear();
    const dontStartKeep = await openTodoHandoff();
    const dialog = dontStartKeep.closest<HTMLElement>('[role="dialog"]')!;
    fireEvent.click(within(dialog).getByRole("checkbox"));
    fireEvent.click(dontStartKeep);
    await waitFor(() =>
      expect(mockApi.updateIssue).toHaveBeenCalledWith("child-1", {
        status: "todo",
        suppress_run: true,
      }),
    );
    expect(useModalStore.getState().modal).toBeNull();
  });

  it("falls back to normal run-confirm when workflow handoff preview reports no handoff", async () => {
    activeWorkflow = {
      id: "wf-1",
      workspace_id: WS_ID,
      name: "Delivery",
      description: "",
      is_default: false,
      owner_id: null,
      project_ids: ["proj-1"],
      steps: [
        { status_key: "backlog", handler: { type: "none" }, instructions: "" },
        { status_key: "todo", handler: { type: "agent", id: "agent-b" }, instructions: "" },
      ],
      created_at: "",
      updated_at: "",
    };
    mockApi.previewWorkflowHandoff.mockResolvedValue({
      handoff: false,
      workflow_name: "Delivery",
      from_status: "backlog",
      to_status: "todo",
      handler_type: null,
      handler_id: null,
      previous_assignee_type: "agent",
      previous_assignee_id: "agent-a",
      previous_runs: [],
      brief: "",
    } satisfies WorkflowHandoffPreview);

    const child = makeChild({ status: "backlog", assignee_type: "agent", assignee_id: "agent-a" });
    renderSubIssueRow(child);

    const row = screen.getByText("Child task").closest<HTMLElement>('[class~="group/row"]')!;
    fireEvent.click(within(row).getAllByRole("button")[0]!);
    fireEvent.click(await screen.findByText("Todo"));

    // Preview found no handoff, so normal promote run-confirm must still guard the write.
    await waitFor(() => expect(useModalStore.getState().modal).toBe("issue-run-confirm"));
    expect(useModalStore.getState().data).toEqual({
      issueIds: ["child-1"],
      mode: "promote",
      status: "todo",
      assigneeType: "agent",
      assigneeId: "agent-a",
    });
    expect(mockApi.updateIssue).not.toHaveBeenCalled();
  });

  it("preserves workspace undo after confirming agent assign, and records nothing on cancel", async () => {
    const child = makeChild({ status: "todo", assignee_type: null, assignee_id: null });
    renderSubIssueRow(child);

    const row = screen.getByText("Child task").closest<HTMLElement>('[class~="group/row"]')!;
    const openAssigneePicker = () => {
      const buttons = within(row).getAllByRole("button");
      fireEvent.click(buttons[buttons.length - 1]!);
    };

    openAssigneePicker();
    const agentOption = await waitFor(() => {
      const popover = document.querySelector<HTMLElement>('[data-slot="popover-content"]');
      if (!popover) throw new Error("assignee popover not open");
      return within(popover).getByText("Agent A");
    });
    fireEvent.click(agentOption);

    expect(await screen.findByText("Confirm assignment?")).toBeInTheDocument();
    // Dismissing without confirming writes nothing and pushes no undo entry.
    act(() => {
      useModalStore.getState().close();
    });
    expect(mockApi.updateIssue).not.toHaveBeenCalled();
    expect(workspaceUndoStack.hasUndo(WS_ID)).toBe(false);

    // Re-open and confirm.
    openAssigneePicker();
    const agentOptionAgain = await waitFor(() => {
      const popover = document.querySelector<HTMLElement>('[data-slot="popover-content"]');
      if (!popover) throw new Error("assignee popover not open");
      return within(popover).getAllByText("Agent A")[0]!;
    });
    fireEvent.click(agentOptionAgain);
    fireEvent.click(await screen.findByRole("button", { name: /Confirm assignment/ }));

    await waitFor(() => expect(workspaceUndoStack.hasUndo(WS_ID)).toBe(true));
    mockApi.updateIssue.mockClear();
    await workspaceUndoStack.undoLatest(WS_ID);

    expect(mockApi.updateIssue).toHaveBeenCalledWith("child-1", {
      assignee_type: null,
      assignee_id: null,
      suppress_run: true,
    });
  });

  it("preserves workspace undo after confirming parked promotion on a sub-issue row", async () => {
    const child = makeChild({ status: "backlog", assignee_type: "agent", assignee_id: "agent-a" });
    renderSubIssueRow(child);

    const row = screen.getByText("Child task").closest<HTMLElement>('[class~="group/row"]')!;
    fireEvent.click(within(row).getAllByRole("button")[0]!);
    fireEvent.click(await screen.findByText("Todo"));

    expect(await screen.findByText("Start work now?")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /Move and start/ }));

    await waitFor(() => expect(workspaceUndoStack.hasUndo(WS_ID)).toBe(true));
    mockApi.updateIssue.mockClear();
    await workspaceUndoStack.undoLatest(WS_ID);

    expect(mockApi.updateIssue).toHaveBeenCalledWith("child-1", {
      status: "backlog",
      suppress_run: true,
    });
  });

  it.each([
    { assignee_type: "member" as const, assignee_id: "user-1" },
    { assignee_type: "agent" as const, assignee_id: "agent-a" },
    { assignee_type: "squad" as const, assignee_id: "squad-1" },
  ])(
    "does not navigate away when a guest clicks the real $assignee_type avatar on a sub-issue row",
    ({ assignee_type, assignee_id }) => {
      const child = makeChild({ assignee_type, assignee_id });
      renderSubIssueRow(child, { guest: true });

      const row = screen.getByText("Child task").closest<HTMLElement>('[class~="group/row"]')!;
      const avatar = row.querySelector<HTMLElement>('[data-mc="avatar"]')!;
      expect(avatar).not.toBeNull();
      expect(avatar.closest('[role="link"]')).toBeNull();

      fireEvent.click(avatar);
      expect(mockNavigate).not.toHaveBeenCalled();
      expect(mockApi.updateIssue).not.toHaveBeenCalled();
    },
  );
});

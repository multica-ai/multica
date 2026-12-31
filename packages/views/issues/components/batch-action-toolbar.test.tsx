import { describe, it, expect, afterEach, beforeEach, vi } from "vitest";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { Issue, IssueProperty, UpdateIssueRequest } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { BatchActionToolbar } from "./batch-action-toolbar";
import { IssueActionsContextMenu, IssueContextMenuProvider } from "../actions/issue-actions-context-menu";

const selection = vi.hoisted(() => ({
  selectedIds: new Set<string>(),
  clear: vi.fn(),
  toggle: vi.fn(),
  select: vi.fn(),
  deselect: vi.fn(),
}));
const deletionPolicy = vi.hoisted(() => ({ allowed: true }));
const viewer = vi.hoisted(() => ({ guest: false }));
const batchUpdate = vi.hoisted(() => vi.fn());
const batchDelete = vi.hoisted(() => vi.fn());
const openModal = vi.hoisted(() => vi.fn());
const toast = vi.hoisted(() => ({
  success: vi.fn(),
  warning: vi.fn(),
  error: vi.fn(),
  dismiss: vi.fn(),
}));

const { WORKFLOWS, PROJECTS, PROPERTIES } = vi.hoisted(() => {
  const workflow = (id: string, isDefault: boolean, keys: string[]) => ({
    id,
    workspace_id: "ws-1",
    name: id,
    description: "",
    is_default: isDefault,
    steps: keys.map((status_key) => ({ status_key, handler: { type: "none" }, instructions: "" })),
    project_ids: [],
    created_at: "",
    updated_at: "",
  });
  return {
    WORKFLOWS: [
      workflow("default", true, ["todo", "in_progress", "done"]),
      workflow("dev", false, ["todo", "in_progress", "code_review", "done"]),
      workflow("design", false, ["todo", "mockup", "done"]),
    ],
    PROJECTS: [
      { id: "p-dev", workflow_id: "dev" },
      { id: "p-design", workflow_id: "design" },
      { id: "p-default", workflow_id: null },
    ],
    PROPERTIES: [
      { id: "notes", name: "Notes", type: "multi_text", config: {}, archived: false },
    ] as IssueProperty[],
  };
});

const queryFixtures = vi.hoisted(() => ({
  workflows: [] as typeof WORKFLOWS,
  projects: [] as typeof PROJECTS,
  properties: [] as IssueProperty[],
}));

vi.mock("@multica/core/issues/stores/selection-store", () => ({
  useIssueSelectionStore: (selector: (s: typeof selection) => unknown) => selector(selection),
}));
vi.mock("@multica/core/issues/use-issue-deletion", () => ({
  useIssueDeletion: () => ({ canDelete: () => deletionPolicy.allowed, offersDelete: true }),
}));
vi.mock("@multica/core/permissions", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/permissions")>()),
  useIsGuest: () => viewer.guest,
}));
vi.mock("@multica/core/issues/mutations", () => ({
  useBatchUpdateIssues: () => ({ mutateAsync: batchUpdate, isPending: false }),
  useBatchDeleteIssues: () => ({ mutateAsync: batchDelete, isPending: false }),
  useCancelIssueRun: () => ({ mutateAsync: vi.fn() }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/issue-workflows", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/issue-workflows")>()),
  useIssueWorkflows: () => ({ workflows: queryFixtures.workflows }),
}));
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: ({ queryKey }: { queryKey?: readonly unknown[] }) => {
    const key = String(queryKey?.[0] ?? "");
    if (key.includes("project")) return { data: queryFixtures.projects };
    if (key.includes("propert")) return { data: queryFixtures.properties };
    return { data: [] };
  },
}));
vi.mock("@multica/core/modals", () => ({
  useModalStore: (selector: (s: { open: typeof openModal }) => unknown) => selector({ open: openModal }),
}));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useWorkspacePaths: () => ({ issueDetail: (id: string) => `/acme/issues/${id}` }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ getShareableUrl: (path: string) => `https://app.example${path}` }),
}));
vi.mock("../../search/register-context", () => ({ useRegisterCommandBarContext: () => {} }));
vi.mock("sonner", () => ({ toast }));
vi.mock("../utils/status-options", () => ({ useIssueStatusOptions: () => ({ options: [] }) }));
vi.mock("../actions/use-issue-actions", () => ({
  useIssueActions: () => {
    throw new Error("the single-issue menu must not open for a selected row");
  },
}));

const ACTIVE_STATUSES = ["todo", "in_progress", "in_review", "blocked"] as const;
const TERMINAL_STATUSES = ["done", "cancelled"] as const;

// Render each picker as both a value probe (real `commonIssueFields` runs underneath)
// and an interactive trigger that fires `onUpdate` so status/assignee routing is covered.
vi.mock("./pickers", () => ({
  StatusPicker: ({
    status,
    allowedStatuses,
    onUpdate,
  }: {
    status: string | null;
    allowedStatuses?: ReadonlySet<string> | null;
    onUpdate: (u: Partial<UpdateIssueRequest>) => void;
  }) => (
    <div
      data-testid="status-picker"
      data-status={status ?? "__none__"}
      data-allowed={allowedStatuses ? [...allowedStatuses].sort().join(",") : "__all__"}
    >
      {[...ACTIVE_STATUSES, ...TERMINAL_STATUSES, "backlog"].map((s) => (
        <button
          key={s}
          type="button"
          data-testid={`status-${s}`}
          onClick={() => onUpdate({ status: s as UpdateIssueRequest["status"] })}
        />
      ))}
    </div>
  ),
  PriorityPicker: ({ priority }: { priority: string | null }) => (
    <div data-testid="priority-picker" data-priority={priority ?? "__none__"} />
  ),
  AssigneePicker: ({
    assigneeType,
    assigneeId,
    mixed,
    onUpdate,
  }: {
    assigneeType: string | null;
    assigneeId: string | null;
    mixed?: boolean;
    onUpdate: (u: Partial<UpdateIssueRequest>) => void;
  }) => (
    <div
      data-testid="assignee-picker"
      data-assignee-type={assigneeType ?? "__null__"}
      data-assignee-id={assigneeId ?? "__null__"}
      data-mixed={String(Boolean(mixed))}
    >
      <button
        type="button"
        data-testid="assign-agent"
        onClick={() => onUpdate({ assignee_type: "agent", assignee_id: "agent-1" })}
      />
      <button
        type="button"
        data-testid="assign-member"
        onClick={() => onUpdate({ assignee_type: "member", assignee_id: "user-1" })}
      />
    </div>
  ),
  AssigneePickerPanel: () => null,
  DueDatePicker: ({ dueDate }: { dueDate: string | null }) => (
    <div data-testid="due-date-picker" data-due={dueDate ?? "__none__"} />
  ),
  StartDatePicker: () => null,
}));
vi.mock("./pickers/batch-label-picker", () => ({
  BatchLabelPicker: ({ issues }: { issues: Issue[] }) => (
    <div data-testid="label-picker" data-issues={issues.map((issue) => issue.id).join(",")} />
  ),
  BatchLabelPanel: () => null,
}));
vi.mock("../../projects/components/project-picker", () => ({
  ProjectPicker: ({ projectId }: { projectId: string | null | undefined }) => (
    <div
      data-testid="project-picker"
      data-project={projectId === undefined ? "__mixed__" : projectId ?? "__none__"}
    />
  ),
}));

function makeIssue(overrides: Partial<Issue> = {}): Issue {
  return {
    id: "a",
    workspace_id: "ws-1",
    number: 1,
    identifier: "MUL-1",
    title: "Issue 1",
    description: null,
    status: "todo",
    priority: "none",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "user-1",
    parent_issue_id: null,
    project_id: null,
    position: 1,
    stage: null,
    start_date: null,
    due_date: null,
    metadata: {},
    properties: {},
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

beforeEach(() => {
  deletionPolicy.allowed = true;
  viewer.guest = false;
  selection.selectedIds = new Set();
  selection.clear.mockClear();
  queryFixtures.workflows = WORKFLOWS;
  queryFixtures.projects = PROJECTS;
  queryFixtures.properties = [];
  batchUpdate.mockReset().mockResolvedValue({ updated: 1 });
  batchDelete.mockReset().mockResolvedValue(undefined);
  openModal.mockClear();
  toast.success.mockClear();
  toast.warning.mockClear();
  toast.error.mockClear();
  toast.dismiss.mockClear();
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe("BatchActionToolbar for a guest (MUL-9883)", () => {
  it("offers only Copy links in place of the field pickers and the More menu", () => {
    viewer.guest = true;
    const issues = [makeIssue({ id: "a" }), makeIssue({ id: "b" })];
    selection.selectedIds = new Set(["a", "b"]);

    renderWithI18n(<BatchActionToolbar issues={issues} />);

    for (const picker of [
      "status-picker",
      "priority-picker",
      "assignee-picker",
      "label-picker",
      "project-picker",
      "due-date-picker",
    ]) {
      expect(screen.queryByTestId(picker)).not.toBeInTheDocument();
    }
    expect(document.querySelector('button[aria-haspopup="menu"]')).toBeNull();
    expect(screen.getAllByRole("button")).toHaveLength(2);
  });
});

describe("BatchActionToolbar picker wiring", () => {
  it("reflects the shared status / priority / assignee of the selected issues", () => {
    const issues = [
      makeIssue({
        id: "a",
        status: "in_progress",
        priority: "high",
        assignee_type: "member",
        assignee_id: "u-1",
      }),
      makeIssue({
        id: "b",
        status: "in_progress",
        priority: "high",
        assignee_type: "member",
        assignee_id: "u-1",
      }),
    ];
    selection.selectedIds = new Set(["a", "b"]);

    renderWithI18n(<BatchActionToolbar issues={issues} />);

    expect(screen.getByTestId("status-picker")).toHaveAttribute("data-status", "in_progress");
    expect(screen.getByTestId("priority-picker")).toHaveAttribute("data-priority", "high");
    const assignee = screen.getByTestId("assignee-picker");
    expect(assignee).toHaveAttribute("data-assignee-type", "member");
    expect(assignee).toHaveAttribute("data-assignee-id", "u-1");
    expect(assignee).toHaveAttribute("data-mixed", "false");
  });

  it("falls back to an empty (no-checkmark) state when the selection is mixed", () => {
    const issues = [
      makeIssue({ id: "a", status: "todo", priority: "none", assignee_type: "member", assignee_id: "u-1" }),
      makeIssue({ id: "b", status: "done", priority: "urgent", assignee_type: "agent", assignee_id: "ag-1" }),
    ];
    selection.selectedIds = new Set(["a", "b"]);

    renderWithI18n(<BatchActionToolbar issues={issues} />);

    expect(screen.getByTestId("status-picker")).toHaveAttribute("data-status", "__none__");
    expect(screen.getByTestId("priority-picker")).toHaveAttribute("data-priority", "__none__");
    expect(screen.getByTestId("assignee-picker")).toHaveAttribute("data-mixed", "true");
  });

  it("treats an all-unassigned selection as unassigned, not mixed", () => {
    const issues = [
      makeIssue({ id: "a", assignee_type: null, assignee_id: null }),
      makeIssue({ id: "b", assignee_type: null, assignee_id: null }),
    ];
    selection.selectedIds = new Set(["a", "b"]);

    renderWithI18n(<BatchActionToolbar issues={issues} />);

    const assignee = screen.getByTestId("assignee-picker");
    expect(assignee).toHaveAttribute("data-mixed", "false");
    expect(assignee).toHaveAttribute("data-assignee-type", "__null__");
    expect(assignee).toHaveAttribute("data-assignee-id", "__null__");
  });

  it("hands the label, project and due date pickers the selection's shared values", () => {
    const issues = [
      makeIssue({ id: "a", project_id: "p-dev", due_date: "2026-02-01" }),
      makeIssue({ id: "b", project_id: "p-dev", due_date: "2026-02-01" }),
      makeIssue({ id: "c", project_id: null, due_date: "2026-03-01" }),
    ];
    selection.selectedIds = new Set(["a", "b"]);
    const view = renderWithI18n(<BatchActionToolbar issues={issues} />);

    expect(screen.getByTestId("label-picker")).toHaveAttribute("data-issues", "a,b");
    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project", "p-dev");
    expect(screen.getByTestId("due-date-picker")).toHaveAttribute("data-due", "2026-02-01");

    selection.selectedIds = new Set(["a", "b", "c"]);
    view.rerender(<BatchActionToolbar issues={[...issues]} />);
    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project", "__mixed__");
    expect(screen.getByTestId("due-date-picker")).toHaveAttribute("data-due", "__none__");
  });

  it("offers only the statuses every selected project's workflow allows", () => {
    const issues = [
      makeIssue({ id: "a", project_id: "p-dev" }),
      makeIssue({ id: "b", project_id: "p-design" }),
      makeIssue({ id: "c", project_id: "p-default" }),
    ];
    selection.selectedIds = new Set(["a", "b", "c"]);

    renderWithI18n(<BatchActionToolbar issues={issues} />);

    expect(screen.getByTestId("status-picker")).toHaveAttribute("data-allowed", "done,todo");
  });

  it("offers Default's statuses for issues on Default or outside any project (MUL-8250)", () => {
    const issues = [makeIssue({ id: "a", project_id: "p-default" }), makeIssue({ id: "b" })];
    selection.selectedIds = new Set(["a", "b"]);

    renderWithI18n(<BatchActionToolbar issues={issues} />);

    expect(screen.getByTestId("status-picker")).toHaveAttribute("data-allowed", "done,in_progress,todo");
  });

  it("renders nothing when nothing is selected", () => {
    renderWithI18n(<BatchActionToolbar issues={[makeIssue({ id: "a" })]} />);
    expect(screen.queryByTestId("status-picker")).toBeNull();
  });

  it("removes the toolbar after the final selected issue is cleared", async () => {
    const issues = [makeIssue({ id: "a" })];
    selection.selectedIds = new Set(["a"]);
    const view = renderWithI18n(<BatchActionToolbar issues={issues} />);

    expect(screen.getByTestId("status-picker")).toBeInTheDocument();
    selection.selectedIds = new Set();
    view.rerender(<BatchActionToolbar issues={issues} />);

    await waitFor(() => {
      expect(screen.queryByTestId("status-picker")).not.toBeInTheDocument();
    });
  });

  it("defaults to content-centered absolute placement instead of viewport-fixed", () => {
    selection.selectedIds = new Set(["a"]);
    renderWithI18n(<BatchActionToolbar issues={[makeIssue({ id: "a" })]} />);

    const toolbar = screen.getByRole("toolbar");
    expect(toolbar.parentElement).toHaveClass("absolute");
    expect(toolbar.parentElement).not.toHaveClass("fixed");
  });

  it.each([
    [600, ["label-picker", "project-picker", "due-date-picker"]],
    [500, ["label-picker", "project-picker"]],
    [400, ["label-picker"]],
    [300, []],
  ])("in %ipx keeps the fields that fit and lists the rest in More", async (width, onBar) => {
    // Five controls always stay on the bar and measure 200px together; each optional field measures 100px.
    vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(width);
    vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockImplementation(function (this: HTMLElement) {
      return this.tagName === "BUTTON" ? 100 : 200;
    });
    selection.selectedIds = new Set(["a"]);
    renderWithI18n(<BatchActionToolbar issues={[makeIssue({ id: "a" })]} placement="inline" />);

    const fields = { "label-picker": "Labels", "project-picker": "Project", "due-date-picker": "Due date" };
    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    const menu = await screen.findByRole("menu");
    for (const [picker, name] of Object.entries(fields)) {
      const inBar = onBar.includes(picker);
      expect(screen.queryAllByTestId(picker)).toHaveLength(inBar ? 1 : 0);
      expect(within(menu).queryAllByRole("menuitem", { name })).toHaveLength(inBar ? 0 : 1);
    }
  });

  it("supports inline placement without floating classes", () => {
    selection.selectedIds = new Set(["a"]);
    renderWithI18n(<BatchActionToolbar issues={[makeIssue({ id: "a" })]} placement="inline" />);

    const toolbar = screen.getByRole("toolbar");
    expect(toolbar.parentElement).not.toHaveClass("absolute");
    expect(toolbar.parentElement).not.toHaveClass("fixed");
  });
});

// MUL-4155: batch status changes apply directly while agent assignment and delete confirm.
describe("BatchActionToolbar status routing & confirmations (MUL-4155)", () => {
  beforeEach(() => {
    selection.selectedIds = new Set(["a"]);
    queryFixtures.workflows = [];
    queryFixtures.projects = [];
  });

  async function openDeleteItem() {
    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    return screen.findByRole("menuitem", { name: /^Delete \d+ issue/ });
  }

  it("offers bounded stage choices for a mixed selection of sub-issues", async () => {
    const issues = [
      makeIssue({ id: "a", parent_issue_id: "parent", stage: 2 }),
      makeIssue({ id: "b", parent_issue_id: "parent", stage: 3_000_001 }),
    ];
    selection.selectedIds = new Set(["a", "b"]);
    renderWithI18n(<BatchActionToolbar issues={issues} />);
    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Stage" }));
    const options = await screen.findAllByRole("menuitem", { name: /^Stage \d+$/ });
    expect(options).toHaveLength(12);
    fireEvent.click(options[11]!);
    expect(batchUpdate).toHaveBeenCalledWith({ ids: ["a", "b"], updates: { stage: 3_000_002 } });
  });

  it("applies every status target directly, never opening the run-confirm modal", () => {
    for (const status of [...ACTIVE_STATUSES, ...TERMINAL_STATUSES, "backlog"]) {
      batchUpdate.mockClear();
      openModal.mockClear();
      const { unmount } = renderWithI18n(
        <BatchActionToolbar issues={[makeIssue({ status: "backlog" })]} />,
      );
      fireEvent.click(screen.getByTestId(`status-${status}`));
      expect(openModal).not.toHaveBeenCalled();
      expect(batchUpdate).toHaveBeenCalledWith({ ids: ["a"], updates: { status } });
      unmount();
    }
  });

  it("warns instead of reporting success when the server skips some issues", async () => {
    selection.selectedIds = new Set(["a", "b"]);
    batchUpdate.mockResolvedValueOnce({ updated: 1 });
    renderWithI18n(
      <BatchActionToolbar issues={[makeIssue({ id: "a" }), makeIssue({ id: "b" })]} />,
    );
    fireEvent.click(screen.getByTestId("status-done"));
    await waitFor(() => expect(toast.warning).toHaveBeenCalled());
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("still routes agent assignment through the run-confirm modal", () => {
    renderWithI18n(<BatchActionToolbar issues={[makeIssue({ status: "todo" })]} />);
    fireEvent.click(screen.getByTestId("assign-agent"));
    expect(openModal).toHaveBeenCalledWith(
      "issue-run-confirm",
      expect.objectContaining({
        issueIds: ["a"],
        mode: "assign",
        assigneeType: "agent",
        assigneeId: "agent-1",
      }),
    );
    expect(batchUpdate).not.toHaveBeenCalled();
  });

  it("uses assign-parked mode when a single parked issue is assigned to an agent", () => {
    renderWithI18n(<BatchActionToolbar issues={[makeIssue({ status: "backlog" })]} />);
    fireEvent.click(screen.getByTestId("assign-agent"));
    expect(openModal).toHaveBeenCalledWith(
      "issue-run-confirm",
      expect.objectContaining({
        issueIds: ["a"],
        mode: "assign-parked",
        status: "backlog",
        assigneeType: "agent",
        assigneeId: "agent-1",
      }),
    );
    expect(batchUpdate).not.toHaveBeenCalled();
  });

  it("applies agent assignment directly when every selected issue is terminal", () => {
    selection.selectedIds = new Set(["a", "b"]);
    renderWithI18n(
      <BatchActionToolbar
        issues={[makeIssue({ id: "a", status: "done" }), makeIssue({ id: "b", status: "cancelled" })]}
      />,
    );
    fireEvent.click(screen.getByTestId("assign-agent"));
    expect(openModal).not.toHaveBeenCalled();
    expect(batchUpdate).toHaveBeenCalledWith({
      ids: ["a", "b"],
      updates: { assignee_type: "agent", assignee_id: "agent-1" },
    });
  });

  it("applies member assignment directly (never starts a run)", () => {
    renderWithI18n(<BatchActionToolbar issues={[makeIssue({ status: "todo" })]} />);
    fireEvent.click(screen.getByTestId("assign-member"));
    expect(openModal).not.toHaveBeenCalled();
    expect(batchUpdate).toHaveBeenCalledWith({
      ids: ["a"],
      updates: { assignee_type: "member", assignee_id: "user-1" },
    });
  });

  it("disables deleting a selection containing an unauthorized issue", async () => {
    deletionPolicy.allowed = false;
    renderWithI18n(<BatchActionToolbar issues={[makeIssue()]} />);
    const item = await openDeleteItem();
    expect(item).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(item);
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(batchDelete).not.toHaveBeenCalled();
  });

  it("keeps delete out of the bar and opens the dedicated confirmation from the More menu", async () => {
    renderWithI18n(<BatchActionToolbar issues={[makeIssue({ status: "todo" })]} />);
    expect(screen.queryByRole("button", { name: /delete/i })).not.toBeInTheDocument();
    fireEvent.click(await openDeleteItem());
    expect(await screen.findByRole("alertdialog")).toBeInTheDocument();
    expect(openModal).not.toHaveBeenCalled();
    expect(batchDelete).not.toHaveBeenCalled();
  });
});

describe("BatchActionToolbar selection after apply (MUL-8179)", () => {
  beforeEach(() => {
    selection.selectedIds = new Set(["a"]);
    queryFixtures.workflows = [];
    queryFixtures.projects = [];
  });

  it("keeps the selection after an update by default, so edits can be chained", async () => {
    renderWithI18n(<BatchActionToolbar issues={[makeIssue()]} />);
    fireEvent.click(screen.getByTestId("status-done"));
    await waitFor(() => expect(toast.success).toHaveBeenCalled());
    expect(selection.clear).not.toHaveBeenCalled();
  });

  it("clears the selection once an update fully applies when opted in", async () => {
    renderWithI18n(<BatchActionToolbar issues={[makeIssue()]} clearSelectionOnApply />);
    fireEvent.click(screen.getByTestId("status-done"));
    await waitFor(() => expect(selection.clear).toHaveBeenCalledTimes(1));
  });

  it("keeps the selection after a partial update so it can be retried", async () => {
    selection.selectedIds = new Set(["a", "b"]);
    batchUpdate.mockResolvedValueOnce({ updated: 1 });
    renderWithI18n(
      <BatchActionToolbar
        issues={[makeIssue({ id: "a" }), makeIssue({ id: "b" })]}
        clearSelectionOnApply
      />,
    );
    fireEvent.click(screen.getByTestId("status-done"));
    await waitFor(() => expect(toast.warning).toHaveBeenCalled());
    expect(selection.clear).not.toHaveBeenCalled();
  });

  it("hands the run-confirm modal a clear callback instead of clearing up front", () => {
    renderWithI18n(<BatchActionToolbar issues={[makeIssue({ status: "todo" })]} clearSelectionOnApply />);
    fireEvent.click(screen.getByTestId("assign-agent"));
    expect(selection.clear).not.toHaveBeenCalled();
    const data = openModal.mock.calls[0]![1] as { onApplied?: () => void };
    data.onApplied?.();
    expect(selection.clear).toHaveBeenCalledTimes(1);
  });
});

describe("BatchActionToolbar multi-value property editor", () => {
  beforeEach(() => {
    selection.selectedIds = new Set(["a", "b"]);
    queryFixtures.workflows = [];
    queryFixtures.projects = [];
    queryFixtures.properties = PROPERTIES;
    batchUpdate.mockReset();
  });

  async function openNotesEditor() {
    renderWithI18n(<BatchActionToolbar issues={[makeIssue({ id: "a" }), makeIssue({ id: "b" })]} />);
    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Custom properties" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Notes" }));
    return screen.findByRole("textbox", { name: "Notes" });
  }

  async function submit(input: HTMLElement, value: string) {
    fireEvent.change(input, { target: { value } });
    fireEvent.submit(input.closest("form")!);
    await act(async () => {});
  }

  const sentNotes = () => batchUpdate.mock.calls.map(([request]) => request.properties.set.notes);

  it("keeps the draft locked while the save is in flight, so a second entry cannot replace the first", async () => {
    batchUpdate.mockReturnValue(new Promise(() => {}));
    const input = await openNotesEditor();

    await submit(input, "alpha");
    expect(batchUpdate).toHaveBeenCalledWith({
      ids: ["a", "b"],
      updates: {},
      properties: { set: { notes: ["alpha"] } },
    });
    expect(input).toHaveValue("alpha");
    expect(input).toHaveAttribute("readonly");

    await submit(input, "beta");
    expect(sentNotes()).toEqual([["alpha"]]);
  });

  it("keeps the draft and shows the failure when the write does not apply", async () => {
    batchUpdate.mockResolvedValue({
      updated: 1,
      results: [
        { issue_id: "a", outcome: "updated" },
        { issue_id: "b", outcome: "skipped", code: "properties_too_large" },
      ],
    });
    const input = await openNotesEditor();

    await submit(input, "alpha");
    expect(input).toHaveValue("alpha");
    expect(input).not.toHaveAttribute("readonly");
    expect(screen.getByText("Failed to update issues")).toBeInTheDocument();
  });

  it("clears the draft once every issue took the value", async () => {
    batchUpdate.mockResolvedValue({
      updated: 2,
      results: [
        { issue_id: "a", outcome: "updated" },
        { issue_id: "b", outcome: "updated" },
      ],
    });
    const input = await openNotesEditor();

    await submit(input, "alpha");
    expect(input).toHaveValue("");
    expect(input).not.toHaveAttribute("readonly");
  });
});

describe("BatchActionToolbar — batch context menu", () => {
  beforeEach(() => {
    selection.selectedIds = new Set(["a", "b"]);
    queryFixtures.workflows = [];
    queryFixtures.projects = [];
  });

  it("opens for a right-click on a selected row and acts on the whole selection", async () => {
    const issues = [
      makeIssue({ id: "a", identifier: "MUL-a", title: "a" }),
      makeIssue({ id: "b", identifier: "MUL-b", title: "b" }),
      makeIssue({ id: "c", identifier: "MUL-c", title: "c" }),
    ];
    renderWithI18n(
      <IssueContextMenuProvider>
        {issues.map((row) => (
          <IssueActionsContextMenu key={row.id} issue={row}>
            <div>row {row.id}</div>
          </IssueActionsContextMenu>
        ))}
        <BatchActionToolbar issues={issues} />
      </IssueContextMenuProvider>,
    );

    fireEvent.contextMenu(screen.getByText("row a"), { clientX: 10, clientY: 20 });
    const menu = await screen.findByRole("menu");
    expect(menu).toHaveTextContent("2 selected");
    expect(screen.getByRole("menuitem", { name: "Delete 2 issues" })).toBeInTheDocument();
    for (const field of ["Labels", "Project", "Due date"]) {
      expect(screen.getByRole("menuitem", { name: field })).toBeInTheDocument();
    }

    fireEvent.click(screen.getByRole("menuitem", { name: "Clear selection" }));
    expect(selection.clear).toHaveBeenCalledTimes(1);
  });
});

import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import type { Issue } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { BatchActionToolbar } from "./batch-action-toolbar";
import { IssueActionsContextMenu, IssueContextMenuProvider } from "../actions/issue-actions-context-menu";

// A right-click on a row that is part of a multi-row selection opens the
// batch menu for the whole selection instead of that row's own menu.

const selection = vi.hoisted(() => ({ selectedIds: new Set<string>(["a", "b"]), clear: vi.fn() }));
const batchUpdate = vi.hoisted(() => vi.fn().mockResolvedValue({ updated: 1 }));
const mockChildrenByParent = vi.hoisted(() => new Map<string, Issue[]>());

vi.mock("@multica/core/issues/stores/selection-store", () => ({
  useIssueSelectionStore: (selector: (s: typeof selection) => unknown) => selector(selection),
}));
vi.mock("@multica/core/issues/use-issue-deletion", () => ({
  useIssueDeletion: () => ({ canDelete: () => true, offersDelete: true }),
}));
vi.mock("@multica/core/permissions", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/permissions")>()),
  useIsGuest: () => false,
}));
vi.mock("@multica/core/issues/mutations", () => ({
  useBatchUpdateIssues: () => ({ mutateAsync: batchUpdate, isPending: false }),
  useBatchDeleteIssues: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useCancelIssueRun: () => ({ mutateAsync: vi.fn() }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/issue-workflows", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/issue-workflows")>()),
  useIssueWorkflows: () => ({ workflows: [] }),
}));
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: (opts?: { queryKey?: unknown[]; enabled?: boolean }) => {
    const key = opts?.queryKey;
    if (
      opts?.enabled !== false &&
      Array.isArray(key) &&
      key[0] === "issues" &&
      key[2] === "children" &&
      typeof key[3] === "string"
    ) {
      return { data: mockChildrenByParent.get(key[3]) ?? [] };
    }
    return { data: [] };
  },
  useQueryClient: () => ({}),
}));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useWorkspacePaths: () => ({ issueDetail: (id: string) => `/acme/issues/${id}` }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ getShareableUrl: (path: string) => `https://app.example${path}` }),
}));
vi.mock("../utils/status-options", () => ({ useIssueStatusOptions: () => ({ options: [] }) }));
vi.mock("./pickers", () => ({
  StatusPicker: () => null,
  PriorityPicker: () => null,
  AssigneePicker: () => null,
  AssigneePickerPanel: () => null,
  DueDatePicker: () => null,
  StartDatePicker: () => null,
}));
vi.mock("../../search/register-context", () => ({ useRegisterCommandBarContext: () => {} }));
vi.mock("../actions/use-issue-actions", () => ({
  useIssueActions: () => {
    throw new Error("the single-issue menu must not open for a selected row");
  },
}));

function issue(id: string, overrides: Partial<Issue> = {}): Issue {
  return {
    id,
    identifier: `MUL-${id}`,
    title: id,
    status: "todo",
    priority: "none",
    project_id: null,
    parent_issue_id: null,
    stage: null,
    ...overrides,
  } as Issue;
}

beforeEach(() => {
  selection.selectedIds = new Set(["a", "b"]);
  selection.clear.mockClear();
  batchUpdate.mockReset();
  batchUpdate.mockResolvedValue({ updated: 1 });
  mockChildrenByParent.clear();
});

describe("BatchActionToolbar — batch context menu", () => {
  it("opens for a right-click on a selected row and acts on the whole selection", async () => {
    const issues = [issue("a"), issue("b"), issue("c")];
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

describe("BatchActionToolbar — batch stage options", () => {
  it("extends More -> Stage past the highest visible sibling stage when an unstaged child is selected", async () => {
    const issues = [
      issue("s1", { parent_issue_id: "p-1", stage: 1 }),
      issue("s5", { parent_issue_id: "p-1", stage: 5 }),
      issue("u", { parent_issue_id: "p-1", stage: null }),
    ];
    selection.selectedIds = new Set(["u"]);
    renderWithI18n(<BatchActionToolbar issues={issues} />);

    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Stage" }));

    for (let n = 1; n <= 6; n++) {
      expect(await screen.findByRole("menuitem", { name: `Stage ${n}` })).toBeInTheDocument();
    }
    expect(screen.queryByRole("menuitem", { name: "Stage 7" })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("menuitem", { name: "Stage 6" }));
    expect(batchUpdate).toHaveBeenCalledWith({ ids: ["u"], updates: { stage: 6 } });
  });

  it("extends the right-click batch context menu Stage submenu past unselected sibling stages", async () => {
    const issues = [
      issue("a", { parent_issue_id: "p-1", stage: 1 }),
      issue("b", { parent_issue_id: "p-1", stage: null }),
      issue("s5", { parent_issue_id: "p-1", stage: 5 }),
    ];
    selection.selectedIds = new Set(["a", "b"]);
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
    fireEvent.click(await screen.findByRole("menuitem", { name: "Stage" }));

    expect(await screen.findByRole("menuitem", { name: "Stage 6" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("menuitem", { name: "Stage 5" }));
    expect(batchUpdate).toHaveBeenCalledWith({ ids: ["a", "b"], updates: { stage: 5 } });
  });

  it("extends Stage options from childIssuesOptions when higher-stage siblings are filtered out of issues", async () => {
    const issues = [issue("a", { parent_issue_id: "p-1", stage: 1 })];
    mockChildrenByParent.set("p-1", [
      issue("a", { parent_issue_id: "p-1", stage: 1 }),
      issue("hidden-5", { parent_issue_id: "p-1", stage: 5 }),
    ]);
    selection.selectedIds = new Set(["a"]);
    renderWithI18n(<BatchActionToolbar issues={issues} />);

    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Stage" }));

    expect(await screen.findByRole("menuitem", { name: "Stage 6" })).toBeInTheDocument();
  });

  it("includes visible sibling stages across all parents in a multi-parent sub-issue selection", async () => {
    const issues = [
      issue("a", { parent_issue_id: "p-1", stage: 1 }),
      issue("b", { parent_issue_id: "p-2", stage: 1 }),
      issue("p1-s4", { parent_issue_id: "p-1", stage: 4 }),
      issue("other-s9", { parent_issue_id: "p-3", stage: 9 }),
    ];
    selection.selectedIds = new Set(["a", "b"]);
    renderWithI18n(<BatchActionToolbar issues={issues} />);

    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Stage" }));

    expect(await screen.findByRole("menuitem", { name: "Stage 5" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Stage 6" })).not.toBeInTheDocument();
  });
});

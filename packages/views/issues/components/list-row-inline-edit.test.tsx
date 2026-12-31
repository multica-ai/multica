import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Issue } from "@multica/core/types";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import {
  IssueSurfaceActionsProvider,
  type IssueSurfaceActions,
} from "../surface/actions-context";
import { ListRow } from "./list-row";

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/paths", () => ({
  issueRouteRef: (issue: { id: string; identifier?: string | null }) =>
    issue.identifier || issue.id,
  useWorkspacePaths: () => ({ issueDetail: (id: string) => `/acme/issues/${id}` }),
}));

vi.mock("@multica/core/issues/stores/view-store-context", () => ({
  useViewStore: (selector: (state: unknown) => unknown) =>
    selector({
      cardProperties: {
        priority: true,
        project: true,
        startDate: false,
        dueDate: true,
        assignee: true,
        childProgress: true,
        labels: false,
        pullRequests: true,
      },
      cardPropertyIds: [],
    }),
}));

vi.mock("../../i18n", () => ({
  useLocale: () => "en",
  useT: () => ({
    t: (selector: (dict: Record<string, unknown>) => unknown) => {
      const dict = {
        priority: {
          none: "No priority",
          low: "Low",
          medium: "Medium",
          high: "High",
          urgent: "Urgent",
        },
        status: {
          backlog: "Backlog",
          todo: "Todo",
          in_progress: "In Progress",
          in_review: "In Review",
          done: "Done",
          blocked: "Blocked",
          cancelled: "Cancelled",
        },
        status_category: {
          unstarted: "Unstarted",
          started: "Started",
          done: "Done",
          closed: "Closed",
        },
        detail: {
          prop_project: "Project",
          prop_start_date: "Start date",
          prop_due_date: "Due date",
          prop_assignee: "Assignee",
        },
        pickers: {
          assignee: { trigger_unassigned: "Unassigned" },
          due_date: { trigger_label: "Due date", none: "No due date" },
        },
        filters: { search_status: "Search status" },
        table: { select_issue: "Select issue" },
        card: { update_failed: "Update failed" },
      };
      try {
        const value = selector(dict);
        return typeof value === "string" ? value : "Translated";
      } catch {
        return "Translated";
      }
    },
  }),
}));

vi.mock("../actions", () => ({
  IssueActionsContextMenu: ({ children }: { children: ReactNode }) => children,
}));

vi.mock("./issue-agent-activity-indicator", () => ({
  IssueAgentActivityIndicator: ({ className }: { className?: string }) => (
    <span data-testid="agent-activity" className={className} />
  ),
}));

vi.mock("./issue-blockers", () => ({
  IssueBlockedMarker: ({ className }: { className?: string }) => (
    <span data-testid="blocked-marker" className={className} />
  ),
}));

vi.mock("./issue-duplicates", () => ({
  IssueDuplicateOfMarker: ({ className }: { className?: string }) => (
    <span data-testid="duplicate-marker" className={className} />
  ),
}));

vi.mock("./pull-request-chips", () => ({
  useIssuePullRequestSummaries: () => [
    {
      id: "pr-1",
      number: 42,
      state: "open",
      url: "https://github.com/org/repo/pull/42",
      repo_owner: "org",
      repo_name: "repo",
      title: "Fix PR",
    },
  ],
  IssuePullRequestChips: ({ className }: { className?: string }) => (
    <span data-testid="pr-chips" className={className} />
  ),
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => (
    <span data-testid={`actor-avatar-${actorId}`}>Avatar</span>
  ),
}));

const assigneePickerTooltips: Array<unknown> = [];
vi.mock("./pickers/assignee-picker", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./pickers/assignee-picker")>();
  return {
    ...actual,
    AssigneePicker: (props: React.ComponentProps<typeof actual.AssigneePicker>) => {
      assigneePickerTooltips.push(props.tooltip);
      return <actual.AssigneePicker {...props} />;
    },
  };
});

vi.mock("./custom-status-chip", () => ({
  CustomStatusChip: () => null,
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

function makeActions(): IssueSurfaceActions {
  return {
    isPending: false,
    createIssue: vi.fn(),
    updateIssue: vi.fn(),
    moveIssue: vi.fn(),
    batchUpdate: vi.fn(),
    batchDelete: vi.fn(),
  };
}

const emptyIssue = {
  id: "issue-empty",
  identifier: "MUL-9",
  title: "Issue with missing trailing fields",
  status: "todo",
  priority: "high",
  project_id: null,
  start_date: null,
  due_date: null,
  assignee_type: null,
  assignee_id: null,
  labels: [],
  properties: {},
} as unknown as Issue;

function renderRow(options?: {
  issue?: Issue;
  compact?: boolean;
  actions?: IssueSurfaceActions | null;
  hideProjectSlot?: boolean;
}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const content = (
    <ListRow
      issue={options?.issue ?? emptyIssue}
      compact={options?.compact}
      parity="even"
      hideProjectSlot={options?.hideProjectSlot}
    />
  );
  return render(
    <QueryClientProvider client={qc}>
      <NavigationProvider value={navigation}>
        {options?.actions ? (
          <IssueSurfaceActionsProvider actions={options.actions}>
            {content}
          </IssueSurfaceActionsProvider>
        ) : (
          content
        )}
      </NavigationProvider>
    </QueryClientProvider>,
  );
}

describe("ListRow fixed slots and inline quick editing", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    assigneePickerTooltips.length = 0;
  });

  it("reserves fixed trailing slots even when project, due date, and assignee are empty", () => {
    const actions = makeActions();
    const { container } = renderRow({ actions });

    expect(container.querySelector('[data-slot="issue-row-priority"]')).toBeInTheDocument();
    expect(container.querySelector('[data-slot="issue-row-status"]')).toBeInTheDocument();
    expect(container.querySelector('[data-slot="issue-row-project"]')).toBeInTheDocument();
    expect(container.querySelector('[data-slot="issue-row-due-date"]')).toBeInTheDocument();
    expect(container.querySelector('[data-slot="issue-row-assignee"]')).toBeInTheDocument();
    expect(container.querySelector('[data-slot="issue-row-start-date"]')).toBeNull();
  });

  it("omits the project slot when hideProjectSlot is set (inside a project page)", () => {
    const actions = makeActions();
    const { container } = renderRow({ actions, hideProjectSlot: true });
    expect(container.querySelector('[data-slot="issue-row-project"]')).toBeNull();
    expect(container.querySelector('[data-slot="issue-row-due-date"]')).toBeInTheDocument();
  });

  it("updates priority inline without triggering row navigation", () => {
    const actions = makeActions();
    renderRow({ actions });

    const priorityTrigger = screen.getByRole("button", { name: "High" });
    fireEvent.click(priorityTrigger);

    const urgentItem = screen.getByText("Urgent");
    fireEvent.click(urgentItem);

    expect(actions.updateIssue).toHaveBeenCalledWith(
      "issue-empty",
      { priority: "urgent" },
      expect.objectContaining({ errorMessage: "Update failed" }),
    );
    expect(navigation.push).not.toHaveBeenCalled();
  });

  it("updates status inline without triggering row navigation", () => {
    const actions = makeActions();
    renderRow({ actions });

    const statusTrigger = screen.getByRole("button", { name: "Todo" });
    fireEvent.click(statusTrigger);

    const doneItem = screen.getByText("Done");
    fireEvent.click(doneItem);

    expect(actions.updateIssue).toHaveBeenCalledWith(
      "issue-empty",
      { status: "done" },
      expect.objectContaining({ errorMessage: "Update failed" }),
    );
    expect(navigation.push).not.toHaveBeenCalled();
  });

  it("keeps aligned slots read-only when surface actions are unavailable and lifts read-only avatar above row link", () => {
    const assignedIssue = {
      ...emptyIssue,
      assignee_type: "member",
      assignee_id: "user-1",
    } as unknown as Issue;
    const { container } = renderRow({ issue: assignedIssue, actions: null });
    expect(container.querySelector('[data-slot="issue-row-project"]')).toBeInTheDocument();
    expect(container.querySelector('[data-slot="issue-row-due-date"]')).toBeInTheDocument();
    expect(container.querySelector('[data-slot="issue-row-assignee"]')).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "High" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Todo" })).toBeNull();
    const avatarWrapper = screen.getByTestId("actor-avatar-user-1").parentElement;
    expect(avatarWrapper).toHaveClass("relative", "z-10");
  });

  it("omits the blocker trigger in both compact row layouts", () => {
    renderRow({ compact: true, issue: { ...emptyIssue, blocked_count: 2 } });
    expect(screen.queryAllByTestId("blocked-marker")).toHaveLength(0);
  });

  it("layers interactive and hover row badges above the stretched row link pseudo-element", () => {
    const actions = makeActions();
    renderRow({ actions });

    expect(screen.getByTestId("agent-activity")).toHaveClass("relative", "z-10");
    expect(screen.getByTestId("blocked-marker")).toHaveClass("relative", "z-10");
    expect(screen.getByTestId("duplicate-marker")).toHaveClass("relative", "z-10");
    expect(screen.getByTestId("pr-chips")).toHaveClass("relative", "z-10");
    expect(screen.getByTestId("pr-chips").closest("a")).toBeNull();
  });

  it("isolates its stacking context so internal z-10 controls cannot paint over sticky group headers", () => {
    const actions = makeActions();
    const { container } = renderRow({ actions });

    const row = container.querySelector('[data-slot="issue-list-row"]');
    expect(row).toHaveClass("relative", "isolate");
  });

  it("omits AssigneePicker tooltip when assigned so it does not collide with ActorAvatar HoverCard", () => {
    const actions = makeActions();
    const assignedIssue = {
      ...emptyIssue,
      assignee_type: "member",
      assignee_id: "user-1",
    } as unknown as Issue;

    renderRow({ issue: emptyIssue, actions });
    expect(assigneePickerTooltips.at(-1)).toBe("Unassigned");

    renderRow({ issue: assignedIssue, actions });
    expect(assigneePickerTooltips.at(-1)).toBeUndefined();
  });
});

import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Issue, TimelineEntry } from "@multica/core/types";
import { issueKeys } from "@multica/core/issues/queries";
import { renderWithI18n } from "../../test/i18n";

const updateIssueMutateAsync = vi.fn();
const openModal = vi.fn();
const toastSuccess = vi.fn();
const toastError = vi.fn();

let isGuestMock = false;
let workflowOptionsMock: { options: Array<{ key: string; label: string }>; workflow: unknown } = {
  options: [
    { key: "backlog", label: "Backlog" },
    { key: "todo", label: "Todo" },
    { key: "in_progress", label: "In Progress" },
    { key: "in_review", label: "In Review" },
    { key: "done", label: "Done" },
    { key: "cancelled", label: "Cancelled" },
  ],
  workflow: null,
};

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1" }),
}));
vi.mock("@multica/core/permissions", () => ({
  useIsGuest: () => isGuestMock,
}));
vi.mock("@multica/core/issues/mutations", () => ({
  useUpdateIssue: () => ({ mutateAsync: updateIssueMutateAsync, isPending: false }),
}));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({
    categoryOf: (k: string) => (k === "done" ? "done" : k === "cancelled" ? "closed" : "started"),
    colorOf: () => undefined,
    iconOf: () => undefined,
  }),
}));
vi.mock("../utils/status-label", () => ({
  useStatusLabel: () => (k: string) => {
    const map: Record<string, string> = {
      done: "Done",
      cancelled: "Cancelled",
      in_progress: "In Progress",
      deploy: "Deploy",
    };
    return map[k] ?? k;
  },
}));
vi.mock("../utils/status-options", () => ({
  useIssueStatusOptions: () => workflowOptionsMock,
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (_type: string, id: string) => (id === "user-alice" ? "Alice" : "Unknown"),
  }),
}));
vi.mock("@multica/core/modals", () => ({
  useModalStore: (selector: (s: { open: typeof openModal }) => unknown) => selector({ open: openModal }),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("sonner", () => ({
  toast: {
    success: (...args: unknown[]) => toastSuccess(...args),
    error: (...args: unknown[]) => toastError(...args),
  },
}));

import { CommentReplyActions } from "./comment-reply-actions";
import { commentVisibleText } from "./agent-question-card";

const ISSUE_ID = "issue-1";

function baseIssue(extra: Partial<Issue> = {}): Issue {
  return {
    id: ISSUE_ID,
    workspace_id: "ws-1",
    identifier: "MUL-100",
    number: 100,
    title: "Test issue",
    description: null,
    status: "in_review",
    priority: "medium",
    assignee_type: "agent",
    assignee_id: "agent-1",
    creator_type: "member",
    creator_id: "user-1",
    project_id: null,
    parent_issue_id: null,
    position: 0,
    due_date: null,
    created_at: "2026-12-22T00:00:00Z",
    updated_at: "2026-12-22T00:00:00Z",
    ...extra,
  } as Issue;
}

function baseEntry(extra: Partial<TimelineEntry> = {}): TimelineEntry {
  return {
    type: "comment",
    id: "comment-1",
    actor_type: "agent",
    actor_id: "agent-1",
    content: "Merged PR #412, ready to close.",
    parent_id: null,
    created_at: "2026-12-22T00:00:00Z",
    reply_actions: [{ type: "set_status", status: "done" }, { type: "resolve_thread" }],
    ...extra,
  };
}

function renderBar(
  entry: TimelineEntry,
  issue: Issue = baseIssue(),
  props: Partial<React.ComponentProps<typeof CommentReplyActions>> = {},
) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(issueKeys.detail("ws-1", ISSUE_ID), issue);
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <CommentReplyActions
        issueId={ISSUE_ID}
        entry={entry}
        onUpdateIssue={props.onUpdateIssue ?? vi.fn()}
        onResolveToggle={props.onResolveToggle ?? vi.fn()}
        {...props}
      />
    </QueryClientProvider>,
  );
}

describe("CommentReplyActions", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    isGuestMock = false;
    workflowOptionsMock = {
      options: [
        { key: "backlog", label: "Backlog" },
        { key: "todo", label: "Todo" },
        { key: "in_progress", label: "In Progress" },
        { key: "in_review", label: "In Review" },
        { key: "done", label: "Done" },
        { key: "cancelled", label: "Cancelled" },
      ],
      workflow: null,
    };
  });

  it("triggers set_status and resolve_thread on single click", () => {
    const onUpdateIssue = vi.fn();
    const onResolveToggle = vi.fn();
    renderBar(baseEntry(), baseIssue(), { onUpdateIssue, onResolveToggle });

    fireEvent.click(screen.getByRole("button", { name: "Mark as Done" }));
    expect(onUpdateIssue).toHaveBeenCalledWith({ status: "done" });

    fireEvent.click(screen.getByRole("button", { name: "Resolve thread" }));
    expect(onResolveToggle).toHaveBeenCalledWith("comment-1", true);
  });

  it("derives live applied pills from current issue and thread state", () => {
    renderBar(
      baseEntry({
        reply_actions: [
          { type: "set_status", status: "done" },
          { type: "set_priority", priority: "high" },
          { type: "resolve_thread" },
        ],
      }),
      baseIssue({ status: "done", priority: "high" }),
      { threadResolved: true },
    );

    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.getByText("Already Done")).toBeTruthy();
    expect(screen.getByText("Priority is High")).toBeTruthy();
    expect(screen.getByText("Thread resolved")).toBeTruthy();
  });

  it("executes mark_duplicate, assign, unassign, and set_priority", async () => {
    updateIssueMutateAsync.mockResolvedValue({});
    const onUpdateIssue = vi.fn();
    renderBar(
      baseEntry({
        reply_actions: [
          {
            type: "mark_duplicate",
            duplicate_of_issue_id: "issue-orig",
            duplicate_of_identifier: "MUL-842",
          },
          { type: "assign", assignee_type: "member", assignee_id: "user-alice" },
          { type: "set_priority", priority: "high" },
        ],
      }),
      baseIssue(),
      { onUpdateIssue },
    );

    fireEvent.click(screen.getByRole("button", { name: "Mark duplicate · MUL-842" }));
    await waitFor(() => {
      expect(updateIssueMutateAsync).toHaveBeenCalledWith({
        id: ISSUE_ID,
        status: "cancelled",
        duplicate_of_issue_id: "issue-orig",
      });
    });
    expect(toastSuccess).toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "Assign to Alice" }));
    expect(onUpdateIssue).toHaveBeenCalledWith({
      assignee_type: "member",
      assignee_id: "user-alice",
    });

    fireEvent.click(screen.getByRole("button", { name: "Set priority: High" }));
    expect(onUpdateIssue).toHaveBeenCalledWith({ priority: "high" });
  });

  it("opens workflow handoff modal when target status has a workflow handler", () => {
    workflowOptionsMock = {
      options: [
        { key: "in_review", label: "In Review" },
        { key: "deploy", label: "Deploy" },
      ],
      workflow: {
        id: "wf-1",
        steps: [
          { status_key: "in_review" },
          { status_key: "deploy", handler: { type: "agent", id: "deploy-agent" } },
        ],
      },
    };
    const onUpdateIssue = vi.fn();
    renderBar(
      baseEntry({ reply_actions: [{ type: "set_status", status: "deploy" }] }),
      baseIssue({ project_id: "proj-1" }),
      { onUpdateIssue },
    );

    fireEvent.click(screen.getByRole("button", { name: "Mark as Deploy" }));
    expect(openModal).toHaveBeenCalledWith("issue-workflow-handoff", {
      issueId: ISSUE_ID,
      identifier: "MUL-100",
      status: "deploy",
    });
    expect(onUpdateIssue).not.toHaveBeenCalled();
  });

  it("renders unavailable pill when status is outside current workflow", () => {
    renderBar(
      baseEntry({ reply_actions: [{ type: "set_status", status: "deploy" }] }),
      baseIssue(),
    );

    expect(screen.queryByRole("button")).toBeNull();
    expect(
      screen.getByText("Mark as Deploy").closest("[data-reply-action-unavailable]"),
    ).toHaveAttribute("aria-disabled", "true");
  });

  it("renders nothing for guests or deleted comments", () => {
    isGuestMock = true;
    const { container } = renderBar(baseEntry());
    expect(container.firstChild).toBeNull();

    isGuestMock = false;
    const { container: deletedContainer } = renderBar(
      baseEntry({ deleted_at: "2026-12-22T01:00:00Z" }),
    );
    expect(deletedContainer.firstChild).toBeNull();
  });

  it("uses reply_actions_text for modern clients so fallback summary is not duplicated", () => {
    const withFallback = baseEntry({
      content: "Ready.\n\n**Suggested actions**\n- Set priority to High",
      reply_actions_text: "Ready.",
      reply_actions: [{ type: "set_priority", priority: "high" }],
    });
    expect(commentVisibleText(withFallback)).toBe("Ready.");

    const withoutActions = baseEntry({
      content: "Plain comment.",
      reply_actions: undefined,
      reply_actions_text: undefined,
    });
    expect(commentVisibleText(withoutActions)).toBe("Plain comment.");
  });
});

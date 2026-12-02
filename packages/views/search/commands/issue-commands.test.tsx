import { cleanup } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { issueKeys } from "@multica/core/issues/queries";
import type { AgentTask, Issue } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { useIssueCommandGroup } from "./issue-commands";

const mockRerunIssue = vi.fn();

vi.mock("@multica/core/api", () => ({
  api: { rerunIssue: (...args: unknown[]) => mockRerunIssue(...args) },
  dispatchReasonCode: () => undefined,
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } | null }) => unknown) =>
    selector({ user: { id: "user-1" } }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/issues/mutations", () => ({
  useRetryIssueRun: () => ({ mutateAsync: mockRerunIssue }),
  useToggleIssueSubscriber: () => ({ mutateAsync: vi.fn() }),
}));
vi.mock("@multica/core/issues/use-issue-deletion", () => ({
  useIssueDeletion: () => ({ canDelete: () => false }),
}));
vi.mock("@multica/core/issues/stores", () => ({
  useCommentCollapseStore: () => ({ isCollapsed: () => false, setAll: vi.fn() }),
  useResolvedExpandStore: () => ({ clearIssue: vi.fn() }),
}));
vi.mock("@multica/core/permissions", () => ({ useIsGuest: () => false }));
vi.mock("@multica/core/shortcuts", () => ({ useShortcut: () => undefined }));
vi.mock("../../issues/actions/use-issue-actions", () => ({
  useIssueActions: () => ({
    copyLink: vi.fn(),
    openSetParent: vi.fn(),
    openCreateSubIssue: vi.fn(),
    isPinned: false,
    togglePin: vi.fn(),
    openDelete: vi.fn(),
  }),
}));
vi.mock("../palette-context", () => ({
  usePalette: () => ({ openHostDialog: vi.fn(), close: vi.fn() }),
}));

function makeIssue(overrides: Partial<Issue> = {}): Issue {
  return {
    id: "issue-1",
    workspace_id: "ws-1",
    identifier: "PERS-5",
    number: 5,
    title: "Usage stats",
    description: null,
    status: "in_progress",
    status_category: "started",
    priority: "none",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "user-1",
    project_id: null,
    parent_issue_id: null,
    stage: null,
    position: 0,
    due_date: null,
    start_date: null,
    labels: [],
    metadata: {},
    properties: {},
    created_at: "2026-12-02T09:50:00Z",
    updated_at: "2026-12-02T09:55:00Z",
    ...overrides,
  };
}

function makeTask(overrides: Partial<AgentTask> = {}): AgentTask {
  return {
    id: "task-1",
    agent_id: "agent-1",
    runtime_id: "runtime-1",
    issue_id: "issue-1",
    status: "failed",
    priority: 0,
    dispatched_at: "2026-12-02T09:53:36Z",
    started_at: "2026-12-02T09:53:36Z",
    completed_at: "2026-12-02T09:53:47Z",
    created_at: "2026-12-02T09:53:36Z",
    result: null,
    error: "failed",
    ...overrides,
  };
}

function collectCommandIds(issue: Issue, tasks: AgentTask[]): string[] {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(issueKeys.tasks(issue.id), tasks);
  client.setQueryData(issueKeys.subscribers(issue.id), []);
  let ids: string[] = [];

  function Probe() {
    const group = useIssueCommandGroup({ kind: "single", issue });
    ids = group?.commands.map((cmd) => cmd.id) ?? [];
    return null;
  }

  renderWithI18n(
    <QueryClientProvider client={client}>
      <Probe />
    </QueryClientProvider>,
  );
  return ids;
}

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("useIssueCommandGroup retry gating", () => {
  it("omits issue-retry-run when the latest failed run was taken over and the issue is done", () => {
    const failed = makeTask({
      id: "task-failed",
      failure_reason: "agent_error.unknown",
      created_at: "2026-12-02T09:54:00Z",
    });
    const takeover = makeTask({
      id: "task-takeover",
      status: "completed",
      created_at: "2026-12-02T09:53:50Z",
      attribution: {
        source: "delegation",
        precise: true,
        evidence: { kind: "delegated_failure", ref_id: failed.id },
      },
    });
    const ids = collectCommandIds(
      makeIssue({ status: "done", status_category: "done" }),
      [failed, takeover],
    );
    expect(ids).not.toContain("issue-retry-run");
  });

  it("omits issue-retry-run when the latest failed run lacks linkage evidence", () => {
    const legacyUnknown = makeTask({
      id: "task-legacy",
      failure_reason: "agent_error.unknown",
    });
    const ids = collectCommandIds(makeIssue(), [legacyUnknown]);
    expect(ids).not.toContain("issue-retry-run");
  });

  it("keeps issue-retry-run for a concrete retryable failure on an open issue", () => {
    const timeout = makeTask({
      id: "task-timeout",
      failure_reason: "timeout",
      attribution: { source: "direct_human", precise: true },
    });
    const ids = collectCommandIds(makeIssue(), [timeout]);
    expect(ids).toContain("issue-retry-run");
  });
});

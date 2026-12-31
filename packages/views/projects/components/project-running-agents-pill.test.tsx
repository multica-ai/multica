import type { ReactNode } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import {
  agentTaskSnapshotKeys,
  workspaceWorkingAgentsKeys,
} from "@multica/core/agents/queries";
import { issueKeys } from "@multica/core/issues/queries";
import type { AgentTask, Issue, WorkspaceWorkingAgent } from "@multica/core/types";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import agents from "../../locales/en/agents.json";
import common from "../../locales/en/common.json";
import projects from "../../locales/en/projects.json";
import zhAgents from "../../locales/zh-Hans/agents.json";
import zhCommon from "../../locales/zh-Hans/common.json";
import zhProjects from "../../locales/zh-Hans/projects.json";
import {
  IssuePeekActionsContext,
  IssuePeekPreferPlainClickContext,
  type IssuePeekActions,
} from "../../issues/surface/peek-context";
import {
  buildRunningAgentIssueEntries,
  ProjectRunningAgentsPill,
} from "./project-running-agents-pill";

const mocks = vi.hoisted(() => ({
  getWorkspaceWorkingAgents: vi.fn(),
  getAgentTaskSnapshot: vi.fn(),
  getIssue: vi.fn(),
  listIssues: vi.fn(),
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  issueRouteRef: (issue: { id: string; identifier?: string | null }) =>
    issue.identifier || issue.id,
  useWorkspacePaths: () => ({
    issueDetail: (ref: string) => `/ws-1/issues/${ref}`,
  }),
}));
vi.mock("@multica/core/api", () => ({
  api: {
    getWorkspaceWorkingAgents: (...args: unknown[]) =>
      mocks.getWorkspaceWorkingAgents(...args),
    getAgentTaskSnapshot: (...args: unknown[]) =>
      mocks.getAgentTaskSnapshot(...args),
    getIssue: (...args: unknown[]) => mocks.getIssue(...args),
    listIssues: (...args: unknown[]) => mocks.listIssues(...args),
  },
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (_type: string, id: string) =>
      id === "agent-1" ? "Nova" : id === "agent-2" ? "Orion" : "",
    getActorInitials: (_type: string, id: string) =>
      id === "agent-1" ? "NV" : "OR",
    getActorAvatarUrl: () => null,
    hasActor: () => true,
  }),
}));
vi.mock("@multica/core/appearance", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/appearance")>()),
  useReducedMotion: () => true,
}));
vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => (
    <span data-testid={`avatar-${actorId}`} />
  ),
}));
vi.mock("../../navigation", () => ({
  AppLink: ({
    children,
    href,
    onClick,
    onMouseDown,
    className,
    ...rest
  }: {
    children?: ReactNode;
    href: string;
    onClick?: React.MouseEventHandler<HTMLAnchorElement>;
    onMouseDown?: React.MouseEventHandler<HTMLAnchorElement>;
    className?: string;
    [key: string]: unknown;
  }) => (
    <a
      href={href}
      onClick={onClick}
      onMouseDown={onMouseDown}
      className={className}
      {...rest}
    >
      {children}
    </a>
  ),
}));

function makeIssue(overrides: Partial<Issue> & { id: string; identifier: string; title: string }): Issue {
  return {
    workspace_id: "ws-1",
    number: 1,
    description: null,
    status: "in_progress",
    priority: "none",
    assignee_type: "agent",
    assignee_id: "agent-1",
    creator_type: "member",
    creator_id: "user-1",
    parent_issue_id: null,
    project_id: "proj-1",
    position: 0,
    due_date: null,
    created_at: "2026-12-22T10:00:00Z",
    updated_at: "2026-12-22T10:00:00Z",
    ...overrides,
  } as Issue;
}

function makeTask(overrides: Partial<AgentTask> & { id: string; agent_id: string; issue_id: string }): AgentTask {
  return {
    runtime_id: "rt-1",
    status: "running",
    priority: 0,
    dispatched_at: null,
    started_at: "2026-12-22T10:58:00Z",
    completed_at: null,
    created_at: "2026-12-22T10:57:50Z",
    result: null,
    error: null,
    ...overrides,
  };
}

function makeClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: Infinity },
    },
  });
}

function renderPill(
  qc: QueryClient,
  options: {
    projectId?: string;
    visible?: boolean;
    peek?: IssuePeekActions | null;
    preferPlainClick?: boolean;
    locale?: "en" | "zh-Hans";
  } = {},
) {
  const {
    projectId = "proj-1",
    visible = true,
    peek = null,
    preferPlainClick = true,
    locale = "en",
  } = options;

  let content: ReactNode = (
    <ProjectRunningAgentsPill projectId={projectId} visible={visible} />
  );
  if (peek) {
    content = (
      <IssuePeekActionsContext.Provider value={peek}>
        <IssuePeekPreferPlainClickContext.Provider value={preferPlainClick}>
          {content}
        </IssuePeekPreferPlainClickContext.Provider>
      </IssuePeekActionsContext.Provider>
    );
  }

  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider
        locale={locale}
        resources={{
          en: { common, agents, projects },
          "zh-Hans": { common: zhCommon, agents: zhAgents, projects: zhProjects },
        }}
      >
        {content}
      </I18nProvider>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  mocks.getWorkspaceWorkingAgents.mockResolvedValue([]);
  mocks.getAgentTaskSnapshot.mockResolvedValue([]);
  mocks.listIssues.mockResolvedValue({ issues: [], total: 0 });
  mocks.getIssue.mockResolvedValue(null);
});

afterEach(() => {
  vi.useRealTimers();
});

describe("buildRunningAgentIssueEntries", () => {
  it("flattens multi-issue running agents into one row per (agent, issue) and picks earliest active start", () => {
    const working: WorkspaceWorkingAgent[] = [
      {
        id: "agent-1",
        name: "Nova",
        avatar_url: null,
        running_task_count: 2,
        issue_ids: ["issue-1", "issue-2", "issue-1"],
      },
      {
        id: "agent-2",
        name: "Orion",
        avatar_url: null,
        running_task_count: 1,
        issue_ids: [],
      },
    ];
    const snapshot: AgentTask[] = [
      makeTask({
        id: "t-late",
        agent_id: "agent-1",
        issue_id: "issue-1",
        started_at: "2026-12-22T10:59:00Z",
      }),
      makeTask({
        id: "t-early",
        agent_id: "agent-1",
        issue_id: "issue-1",
        started_at: "2026-12-22T10:55:00Z",
      }),
      makeTask({
        id: "t-done",
        agent_id: "agent-1",
        issue_id: "issue-2",
        status: "completed",
        started_at: "2026-12-22T10:40:00Z",
      }),
    ];

    expect(buildRunningAgentIssueEntries(working, snapshot)).toEqual([
      {
        key: "agent-1:issue-1",
        agentId: "agent-1",
        agentName: "Nova",
        issueId: "issue-1",
        startedAt: "2026-12-22T10:55:00Z",
      },
      {
        key: "agent-1:issue-2",
        agentId: "agent-1",
        agentName: "Nova",
        issueId: "issue-2",
        startedAt: null,
      },
    ]);
  });
});

describe("ProjectRunningAgentsPill", () => {
  it("renders nothing when no agents are running on the project", async () => {
    const qc = makeClient();
    renderPill(qc);

    await waitFor(() =>
      expect(mocks.getWorkspaceWorkingAgents).toHaveBeenCalledWith(
        "issue",
        undefined,
        undefined,
        "proj-1",
      ),
    );
    expect(screen.queryByTestId("project-running-agents-trigger")).toBeNull();
  });

  it("shows singular running issue count when 1 agent runs 1 issue", async () => {
    const qc = makeClient();
    qc.setQueryData(
      workspaceWorkingAgentsKeys.list("ws-1", "issue", undefined, undefined, "proj-1"),
      [
        {
          id: "agent-1",
          name: "Nova",
          avatar_url: null,
          running_task_count: 1,
          issue_ids: ["issue-1"],
        },
      ],
    );
    qc.setQueryData(agentTaskSnapshotKeys.list("ws-1"), []);
    qc.setQueryData(issueKeys.listSorted("ws-1"), {
      byStatus: {
        started: {
          issues: [makeIssue({ id: "issue-1", identifier: "SYN-412", title: "Rebuild index" })],
          total: 1,
        },
      },
    });

    renderPill(qc);

    const trigger = screen.getByTestId("project-running-agents-trigger");
    expect(trigger).toHaveTextContent("1 issue running");
    expect(trigger).toHaveAttribute("aria-label", "1 issue running");

    fireEvent.click(trigger);

    const popover = await screen.findByTestId("project-running-agents-popover");
    expect(popover).toHaveTextContent("Running in this project");
    expect(popover).toHaveTextContent("1 agent");
    expect(popover).toHaveTextContent("Rebuild index");
    expect(popover).toHaveTextContent("SYN-412");
    expect(popover).toHaveTextContent("Nova");
  });

  it("shows unique issue count on the pill when 1 agent runs multiple issues, expands into per-issue rows, and opens in-place peek on click", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    vi.setSystemTime(new Date("2026-12-22T11:00:00Z"));

    const qc = makeClient();
    const working: WorkspaceWorkingAgent[] = [
      {
        id: "agent-1",
        name: "Nova",
        avatar_url: null,
        running_task_count: 2,
        issue_ids: ["issue-1", "issue-2"],
      },
    ];
    qc.setQueryData(
      workspaceWorkingAgentsKeys.list("ws-1", "issue", undefined, undefined, "proj-1"),
      working,
    );
    qc.setQueryData(agentTaskSnapshotKeys.list("ws-1"), [
      makeTask({
        id: "task-1",
        agent_id: "agent-1",
        issue_id: "issue-1",
        started_at: "2026-12-22T10:57:00Z",
      }),
      makeTask({
        id: "task-2",
        agent_id: "agent-1",
        issue_id: "issue-2",
        started_at: "2026-12-22T10:59:15Z",
      }),
    ]);
    qc.setQueryData(issueKeys.listSorted("ws-1"), {
      byStatus: {
        started: {
          issues: [
            makeIssue({ id: "issue-1", identifier: "SYN-412", title: "Rebuild search index pipeline" }),
            makeIssue({ id: "issue-2", identifier: "SYN-418", title: "Improve CJK tokenization" }),
          ],
          total: 2,
        },
      },
    });

    const peek: IssuePeekActions = {
      open: vi.fn(),
      toggle: vi.fn(),
      close: vi.fn(),
      publishColumns: vi.fn(),
    };

    renderPill(qc, { peek });

    // 1 unique agent running across 2 distinct issues
    const trigger = screen.getByTestId("project-running-agents-trigger");
    expect(trigger).toHaveTextContent("2 issues running");
    // No leading pulsing brand status dot before the avatar stack
    expect(trigger.querySelector(".bg-brand, .animate-pulse")).toBeNull();
    // No lazy detail fetches while collapsed
    expect(mocks.getIssue).not.toHaveBeenCalled();

    fireEvent.click(trigger);

    const popover = await screen.findByTestId("project-running-agents-popover");
    expect(popover).toHaveTextContent("Running in this project");
    expect(popover).toHaveTextContent("1 agent");
    expect(popover).toHaveTextContent("Nova");
    expect(popover).toHaveTextContent("SYN-412");
    expect(popover).toHaveTextContent("Rebuild search index pipeline");
    expect(popover).toHaveTextContent("3m");
    expect(popover).toHaveTextContent("SYN-418");
    expect(popover).toHaveTextContent("45s");

    // Plain click opens right-pane peek and closes popover
    const row1 = screen.getByTestId("project-running-agent-row-issue-1");
    expect(row1).toHaveAttribute("href", "/ws-1/issues/SYN-412");
    fireEvent.click(row1);

    expect(peek.open).toHaveBeenCalledWith("issue-1");
    await waitFor(() =>
      expect(screen.queryByTestId("project-running-agents-popover")).toBeNull(),
    );
  });

  it("preserves Cmd/Ctrl+click for opening the full issue page without invoking peek", async () => {
    const qc = makeClient();
    qc.setQueryData(
      workspaceWorkingAgentsKeys.list("ws-1", "issue", undefined, undefined, "proj-1"),
      [
        {
          id: "agent-1",
          name: "Nova",
          avatar_url: null,
          running_task_count: 1,
          issue_ids: ["issue-1"],
        },
      ],
    );
    qc.setQueryData(agentTaskSnapshotKeys.list("ws-1"), []);
    qc.setQueryData(issueKeys.listSorted("ws-1"), {
      byStatus: {
        started: {
          issues: [makeIssue({ id: "issue-1", identifier: "SYN-412", title: "Rebuild index" })],
          total: 1,
        },
      },
    });

    const peek: IssuePeekActions = {
      open: vi.fn(),
      toggle: vi.fn(),
      close: vi.fn(),
      publishColumns: vi.fn(),
    };

    renderPill(qc, { peek });
    fireEvent.click(screen.getByTestId("project-running-agents-trigger"));

    const row = await screen.findByTestId("project-running-agent-row-issue-1");
    fireEvent.click(row, { metaKey: true });

    expect(peek.open).not.toHaveBeenCalled();
  });

  it("lazily resolves missing issue metadata only when expanded", async () => {
    const qc = makeClient();
    qc.setQueryData(
      workspaceWorkingAgentsKeys.list("ws-1", "issue", undefined, undefined, "proj-1"),
      [
        {
          id: "agent-1",
          name: "Nova",
          avatar_url: null,
          running_task_count: 1,
          issue_ids: ["issue-uncached"],
        },
      ],
    );
    qc.setQueryData(agentTaskSnapshotKeys.list("ws-1"), []);
    qc.setQueryData(issueKeys.listSorted("ws-1"), { byStatus: {} });
    mocks.getIssue.mockResolvedValueOnce(
      makeIssue({
        id: "issue-uncached",
        identifier: "SYN-999",
        title: "Fetched on expand",
      }),
    );

    renderPill(qc);
    expect(mocks.getIssue).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("project-running-agents-trigger"));

    await waitFor(() =>
      expect(mocks.getIssue).toHaveBeenCalledWith("issue-uncached", {
        workspace: { workspaceId: "ws-1" },
      }),
    );
    expect(await screen.findByText("SYN-999")).toBeTruthy();
    expect(screen.getByText("Fetched on expand")).toBeTruthy();
  });

  it("hides the pill and closes the popover when running tasks drop to zero", async () => {
    const qc = makeClient();
    const key = workspaceWorkingAgentsKeys.list("ws-1", "issue", undefined, undefined, "proj-1");
    qc.setQueryData(key, [
      {
        id: "agent-1",
        name: "Nova",
        avatar_url: null,
        running_task_count: 1,
        issue_ids: ["issue-1"],
      },
    ]);
    qc.setQueryData(agentTaskSnapshotKeys.list("ws-1"), []);
    qc.setQueryData(issueKeys.listSorted("ws-1"), {
      byStatus: {
        started: {
          issues: [makeIssue({ id: "issue-1", identifier: "SYN-412", title: "Rebuild index" })],
          total: 1,
        },
      },
    });

    renderPill(qc);
    fireEvent.click(screen.getByTestId("project-running-agents-trigger"));
    expect(await screen.findByTestId("project-running-agents-popover")).toBeTruthy();

    act(() => {
      qc.setQueryData(key, []);
    });

    await waitFor(() => {
      expect(screen.queryByTestId("project-running-agents-popover")).toBeNull();
      expect(screen.queryByTestId("project-running-agents-trigger")).toBeNull();
    });
  });

  it("deduplicates pill issue count to 1 when two agents run the same issue while showing both agents in the popover", async () => {
    const qc = makeClient();
    qc.setQueryData(
      workspaceWorkingAgentsKeys.list("ws-1", "issue", undefined, undefined, "proj-1"),
      [
        {
          id: "agent-1",
          name: "Nova",
          avatar_url: null,
          running_task_count: 1,
          issue_ids: ["issue-1"],
        },
        {
          id: "agent-2",
          name: "Orion",
          avatar_url: null,
          running_task_count: 1,
          issue_ids: ["issue-1"],
        },
      ],
    );
    qc.setQueryData(agentTaskSnapshotKeys.list("ws-1"), []);
    qc.setQueryData(issueKeys.listSorted("ws-1"), {
      byStatus: {
        started: {
          issues: [makeIssue({ id: "issue-1", identifier: "SYN-412", title: "Shared issue" })],
          total: 1,
        },
      },
    });

    renderPill(qc);

    expect(screen.getByTestId("project-running-agents-trigger")).toHaveTextContent(
      "1 issue running",
    );
    fireEvent.click(screen.getByTestId("project-running-agents-trigger"));

    const popover = await screen.findByTestId("project-running-agents-popover");
    expect(popover).toHaveTextContent("2 agents");
    expect(popover).toHaveTextContent("Nova");
    expect(popover).toHaveTextContent("Orion");
    expect(screen.getAllByTestId("project-running-agent-row-issue-1")).toHaveLength(2);
  });

  it("counts 3 unique issues when two agents run three issues (including overlap) and renders localized zh-Hans copy", async () => {
    const qc = makeClient();
    qc.setQueryData(
      workspaceWorkingAgentsKeys.list("ws-1", "issue", undefined, undefined, "proj-1"),
      [
        {
          id: "agent-1",
          name: "Nova",
          avatar_url: null,
          running_task_count: 2,
          issue_ids: ["issue-1", "issue-2"],
        },
        {
          id: "agent-2",
          name: "Orion",
          avatar_url: null,
          running_task_count: 2,
          issue_ids: ["issue-2", "issue-3"],
        },
      ],
    );
    qc.setQueryData(agentTaskSnapshotKeys.list("ws-1"), []);
    qc.setQueryData(issueKeys.listSorted("ws-1"), {
      byStatus: {
        started: {
          issues: [
            makeIssue({ id: "issue-1", identifier: "SYN-412", title: "Rebuild index" }),
            makeIssue({ id: "issue-2", identifier: "SYN-418", title: "Shared migration" }),
            makeIssue({ id: "issue-3", identifier: "SYN-420", title: "Webhook retry backoff" }),
          ],
          total: 3,
        },
      },
    });

    const { unmount } = renderPill(qc);

    expect(screen.getByTestId("project-running-agents-trigger")).toHaveTextContent(
      "3 issues running",
    );
    fireEvent.click(screen.getByTestId("project-running-agents-trigger"));

    const popover = await screen.findByTestId("project-running-agents-popover");
    expect(popover).toHaveTextContent("Running in this project");
    expect(popover).toHaveTextContent("2 agents");
    expect(screen.getAllByTestId("project-running-agent-row-issue-2")).toHaveLength(2);
    expect(screen.getByTestId("project-running-agent-row-issue-1")).toBeTruthy();
    expect(screen.getByTestId("project-running-agent-row-issue-3")).toBeTruthy();

    unmount();

    renderPill(qc, { locale: "zh-Hans" });

    expect(screen.getByTestId("project-running-agents-trigger")).toHaveTextContent(
      "3 个任务运行中",
    );
    fireEvent.click(screen.getByTestId("project-running-agents-trigger"));

    const zhPopover = await screen.findByTestId("project-running-agents-popover");
    expect(zhPopover).toHaveTextContent("当前项目运行中");
    expect(zhPopover).toHaveTextContent("2 个智能体");
  });
});

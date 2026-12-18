// @vitest-environment jsdom
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@multica/core/api";
import { agentTaskSnapshotOptions } from "@multica/core/agents";
import { issueDetailOptions, issueTasksOptions } from "@multica/core/issues/queries";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import type { Agent, AgentRuntime, AgentTask, Issue } from "@multica/core/types";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import { renderWithI18n } from "../../test/i18n";
import { SwitchQueuedAgentPicker } from "./switch-queued-agent-picker";

const toastMock = vi.hoisted(() => ({
  success: vi.fn(),
  info: vi.fn(),
  error: vi.fn(),
}));
const reassignTaskMock = vi.hoisted(() => vi.fn());

vi.mock("sonner", () => ({ toast: toastMock }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } }) => unknown) =>
    selector({ user: { id: "user-1" } }),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (_type: string, id: string) => (id === "mika" ? "Mika" : id) }),
}));
vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="avatar" />,
}));
vi.mock("@multica/core/api", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/api")>("@multica/core/api");
  return {
    ...actual,
    api: {
      ...actual.api,
      reassignTask: reassignTaskMock,
    },
  };
});

function makeAgent(id: string, name: string, overrides: Partial<Agent> = {}): Agent {
  return {
    id,
    workspace_id: "ws-1",
    runtime_id: `rt-${id}`,
    runtime_bound: true,
    name,
    description: "",
    instructions: "",
    avatar_url: null,
    runtime_mode: "local",
    runtime_config: {},
    model: "",
    custom_args: [],
    visibility: "workspace",
    permission_mode: "public_to",
    invocation_targets: [],
    status: "idle",
    max_concurrent_tasks: 2,
    owner_id: "user-1",
    skills: [],
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    archived_at: null,
    archived_by: null,
    ...overrides,
  };
}

function makeRuntime(id: string, overrides: Partial<AgentRuntime> = {}): AgentRuntime {
  return {
    id,
    workspace_id: "ws-1",
    daemon_id: "d-1",
    name: id,
    runtime_mode: "local",
    provider: "codex",
    launch_header: "",
    status: "online",
    device_info: "",
    metadata: {},
    owner_id: "user-1",
    visibility: "public",
    last_seen_at: new Date().toISOString(),
    max_concurrent_tasks: null,
    created_at: "2026-12-01T00:00:00Z",
    updated_at: new Date().toISOString(),
    ...overrides,
  };
}

function makeTask(overrides: Partial<AgentTask> = {}): AgentTask {
  return {
    id: "task-1",
    agent_id: "mika",
    runtime_id: "rt-mika",
    issue_id: "issue-1",
    status: "queued",
    priority: 0,
    dispatched_at: null,
    started_at: null,
    completed_at: null,
    result: null,
    error: null,
    created_at: "2026-12-07T12:00:00Z",
    trigger_comment_id: "comment-1",
    ...overrides,
  };
}

function renderPicker(task: AgentTask, issueOverrides: Partial<Issue> = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const mika = makeAgent("mika", "Mika", { max_concurrent_tasks: 1 });
  const codex = makeAgent("codex", "Codex", { max_concurrent_tasks: 3 });
  const lambda = makeAgent("lambda", "Lambda", { max_concurrent_tasks: 1 });
  const offline = makeAgent("devbox", "DevBox");
  const archived = makeAgent("old", "OldAgent", { archived_at: "2026-12-01T00:00:00Z" });

  qc.setQueryData(memberListOptions("ws-1").queryKey, [
    {
      id: "mem-1",
      workspace_id: "ws-1",
      user_id: "user-1",
      role: "owner",
      name: "Alice",
      email: "alice@example.com",
      avatar_url: null,
      created_at: "2026-12-01T00:00:00Z",
    },
  ]);
  qc.setQueryData(agentListOptions("ws-1").queryKey, [mika, codex, lambda, offline, archived]);
  qc.setQueryData(runtimeListOptions("ws-1").queryKey, [
    makeRuntime("rt-mika"),
    makeRuntime("rt-codex"),
    makeRuntime("rt-lambda"),
    makeRuntime("rt-devbox", { status: "offline", last_seen_at: "2026-12-01T00:00:00Z" }),
  ]);
  qc.setQueryData(agentTaskSnapshotOptions("ws-1").queryKey, [
    makeTask({ id: "running-lambda", agent_id: "lambda", runtime_id: "rt-lambda", issue_id: "issue-9", status: "running" }),
  ]);
  qc.setQueryData(issueTasksOptions("issue-1").queryKey, [task]);
  qc.setQueryData(issueDetailOptions("ws-1", "issue-1").queryKey, {
    id: "issue-1",
    workspace_id: "ws-1",
    assignee_type: "agent",
    assignee_id: "mika",
    ...issueOverrides,
  } as Issue);

  return renderWithI18n(
    <TooltipProvider>
      <QueryClientProvider client={qc}>
        <SwitchQueuedAgentPicker task={task} issueId="issue-1" />
      </QueryClientProvider>
    </TooltipProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("SwitchQueuedAgentPicker", () => {
  it("groups candidates by availability, excludes current/archived agents, and calls reassignTask", async () => {
    reassignTaskMock.mockResolvedValue({
      cancelled_task: makeTask({ status: "cancelled", reassigned_to_task_id: "task-2", reassigned_to_agent_id: "codex" }),
      task: makeTask({ id: "task-2", agent_id: "codex" }),
      coalesced: false,
      assignee_updated: false,
    });

    renderPicker(makeTask());
    fireEvent.click(screen.getByRole("button", { name: "Switch agent" }));

    expect(await screen.findByText("Available now")).toBeInTheDocument();
    expect(screen.getByText("Codex")).toBeInTheDocument();
    expect(screen.getByText("Idle · 0/3")).toBeInTheDocument();
    expect(screen.getByText("Busy (will still queue)")).toBeInTheDocument();
    expect(screen.getByText("Lambda")).toBeInTheDocument();
    expect(screen.getByText("Busy 1/1")).toBeInTheDocument();
    expect(screen.getByText("DevBox")).toBeInTheDocument();
    expect(screen.queryByText("Mika")).not.toBeInTheDocument();
    expect(screen.queryByText("OldAgent")).not.toBeInTheDocument();
    expect(screen.getByText("Switches only this queued run; comment and assignee stay unchanged.")).toBeInTheDocument();

    fireEvent.click(screen.getByText("Codex"));
    await waitFor(() => expect(reassignTaskMock).toHaveBeenCalledWith("task-1", "codex"));
    expect(toastMock.success).toHaveBeenCalledWith("Switched to Codex");
  });

  it("shows assignee-update footer for direct-assign tasks", async () => {
    renderPicker(makeTask({ trigger_comment_id: undefined }));
    fireEvent.click(screen.getByRole("button", { name: "Switch agent" }));
    expect(await screen.findByText("Switches this run and updates the issue assignee.")).toBeInTheDocument();
  });

  it("handles 409 task_no_longer_queued gracefully with an informative toast", async () => {
    reassignTaskMock.mockRejectedValue(
      new ApiError("task is no longer queued", 409, "Conflict", { code: "task_no_longer_queued" }),
    );
    renderPicker(makeTask());
    fireEvent.click(screen.getByRole("button", { name: "Switch agent" }));
    fireEvent.click(await screen.findByText("Codex"));
    await waitFor(() =>
      expect(toastMock.info).toHaveBeenCalledWith("Mika already started running"),
    );
  });

  it("still delivers success and 409 toasts if the picker unmounts before the request settles", async () => {
    let rejectConflict!: (err: unknown) => void;
    reassignTaskMock.mockImplementationOnce(
      () => new Promise((_resolve, reject) => { rejectConflict = reject; }),
    );
    const first = renderPicker(makeTask());
    fireEvent.click(screen.getByRole("button", { name: "Switch agent" }));
    fireEvent.click(await screen.findByText("Codex"));
    await waitFor(() => expect(reassignTaskMock).toHaveBeenCalledTimes(1));
    // Simulate WS flipping the run to running and unmounting the picker mid-flight.
    first.unmount();
    rejectConflict(new ApiError("task is no longer queued", 409, "Conflict", { code: "task_no_longer_queued" }));
    await waitFor(() =>
      expect(toastMock.info).toHaveBeenCalledWith("Mika already started running"),
    );

    let resolveSuccess!: (res: unknown) => void;
    reassignTaskMock.mockImplementationOnce(
      () => new Promise((resolve) => { resolveSuccess = resolve; }),
    );
    const second = renderPicker(makeTask());
    fireEvent.click(screen.getByRole("button", { name: "Switch agent" }));
    fireEvent.click(await screen.findByText("Codex"));
    await waitFor(() => expect(reassignTaskMock).toHaveBeenCalledTimes(2));
    // Simulate WS task:cancelled hiding the superseded row before HTTP 200 arrives.
    second.unmount();
    resolveSuccess({
      cancelled_task: makeTask({ status: "cancelled", reassigned_to_task_id: "task-2", reassigned_to_agent_id: "codex" }),
      task: makeTask({ id: "task-2", agent_id: "codex" }),
      coalesced: false,
      assignee_updated: false,
    });
    await waitFor(() =>
      expect(toastMock.success).toHaveBeenCalledWith("Switched to Codex"),
    );
  });
});

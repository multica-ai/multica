// @vitest-environment jsdom

import { act, cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import { chatKeys } from "@multica/core/chat/queries";
import type { AgentTask } from "@multica/core/types";
import type { TaskMessagePayload } from "@multica/core/types/events";
import { renderWithI18n } from "../../test/i18n";

const mockState = vi.hoisted(() => ({
  tasks: [] as AgentTask[],
  taskMessagesOptions: vi.fn(),
  popoverOpen: false,
  reducedMotion: false,
  // Captures the props the chip passes to PopoverTrigger so a test can assert
  // the card is wired to open on hover, not only on click.
  triggerProps: undefined as Record<string, unknown> | undefined,
}));

vi.mock("@multica/core/api", () => ({
  api: {
    listTaskMessages: vi.fn(),
    cancelTask: vi.fn(),
  },
  dispatchReasonCode: () => undefined,
  errorCode: () => undefined,
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "workspace-1",
}));

vi.mock("@multica/core/appearance", () => ({
  useReducedMotion: () => mockState.reducedMotion,
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (type: string, id: string) =>
      type === "squad"
        ? ({ "squad-1": "JSquad" }[id] ?? "Unknown Squad")
        : ({
            "agent-1": "Walt",
            "agent-2": "Gus",
          }[id] ?? "Unknown Agent"),
    getActorInitials: (type: string, id: string) =>
      type === "squad"
        ? ({ "squad-1": "JS" }[id] ?? "US")
        : ({
            "agent-1": "WA",
            "agent-2": "GU",
          }[id] ?? "UA"),
    getActorAvatarUrl: () => null,
    hasActor: (type: string, id: string) =>
      type === "squad" ? id === "squad-1" : true,
  }),
}));

vi.mock("@multica/core/chat/queries", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/chat/queries")>(
    "@multica/core/chat/queries",
  );
  return {
    ...actual,
    taskMessagesOptions: (...args: Parameters<typeof actual.taskMessagesOptions>) => {
      mockState.taskMessagesOptions(...args);
      return actual.taskMessagesOptions(...args);
    },
  };
});

vi.mock("./switch-queued-agent-picker", () => ({
  SwitchQueuedAgentPicker: ({ task }: { task: AgentTask }) => (
    <button type="button" data-testid={`switch-queued-${task.id}`}>
      Switch agent
    </button>
  ),
}));

vi.mock("./wakeup-source-chip", () => ({
  WakeupRunLabel: ({
    task,
    render,
  }: {
    task: AgentTask;
    fallback: string;
    render: (label: string) => React.ReactNode;
  }) => render(`Wakeup · ${task.wakeup_id ?? "rule"}`),
}));

vi.mock("@multica/ui/components/ui/popover", async () => {
  const React = await vi.importActual<typeof import("react")>("react");
  return {
    Popover: ({
      children,
      onOpenChange,
    }: {
      children: React.ReactNode;
      open?: boolean;
      onOpenChange?: (open: boolean) => void;
    }) => {
      React.useEffect(() => {
        if (mockState.popoverOpen) onOpenChange?.(true);
      }, [onOpenChange]);
      return <div data-testid="agent-popover">{children}</div>;
    },
    PopoverTrigger: ({
      render,
      children,
      ...props
    }: {
      render: React.ReactElement;
      children: React.ReactNode;
    } & Record<string, unknown>) => {
      mockState.triggerProps = props;
      return React.cloneElement(render, undefined, children);
    },
    PopoverContent: ({ children }: { children: React.ReactNode }) => (
      <div data-testid="agent-popover-content">{children}</div>
    ),
  };
});

vi.mock("../../common/task-transcript/agent-transcript-dialog", () => ({
  AgentTranscriptDialog: ({
    open,
    items,
  }: {
    open: boolean;
    items: Array<{ seq: number }>;
  }) =>
    open ? (
      <div role="dialog">
        {items.map((item) => (
          <div key={item.seq} data-testid="event" data-seq={item.seq} />
        ))}
      </div>
    ) : null,
}));

vi.mock("@tanstack/react-query", async () => {
  const actual =
    await vi.importActual<typeof import("@tanstack/react-query")>(
      "@tanstack/react-query",
    );

  return {
    ...actual,
    useQuery: (opts: { queryKey?: readonly unknown[] }) => {
      // Per-issue task list: issueKeys.tasks(issueId) === ["issues","tasks",id]
      if (opts.queryKey?.[0] === "issues" && opts.queryKey?.[1] === "tasks") {
        return { data: mockState.tasks };
      }
      return actual.useQuery(opts as Parameters<typeof actual.useQuery>[0]);
    },
  };
});

import { COMPLETED_LINGER_MS, IssueAgentHeaderChip } from "./issue-agent-header-chip";

const listTaskMessages = vi.mocked(api.listTaskMessages);
const cancelTask = vi.mocked(api.cancelTask);

const LIVE_TASK_ID = "4a2e8d1c-7f9b-4e2a-9c1d-123456789abc";
const LIVE_TASK_ID_2 = "5b3f9e2d-8a0c-4f3b-8d2e-234567890bcd";

const msg = (
  seq: number,
  overrides: Partial<TaskMessagePayload> = {},
): TaskMessagePayload => ({
  task_id: LIVE_TASK_ID,
  issue_id: "issue-1",
  seq,
  type: "tool_use",
  tool: "read_file",
  input: { path: `src/file-${seq}.ts` },
  created_at: `2026-06-08T08:00:0${seq}Z`,
  ...overrides,
});

function newClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
}

function renderChip(
  props: {
    issueId?: string;
    onJumpToRun?: (taskId: string) => void;
    handoffRound?: { agentId: string; round: number } | null;
    locale?: "en" | "zh-Hans";
    qc?: QueryClient;
  } = {},
) {
  const qc = props.qc ?? newClient();
  const result = renderWithI18n(
    <QueryClientProvider client={qc}>
      <IssueAgentHeaderChip
        issueId={props.issueId ?? "issue-1"}
        onJumpToRun={props.onJumpToRun}
        handoffRound={props.handoffRound}
      />
    </QueryClientProvider>,
    props.locale ? { locale: props.locale } : undefined,
  );
  return { ...result, qc };
}

function makeTask(overrides: Partial<AgentTask>): AgentTask {
  return {
    id: LIVE_TASK_ID,
    agent_id: "agent-1",
    runtime_id: "runtime-1",
    issue_id: "issue-1",
    status: "running",
    priority: 0,
    dispatched_at: null,
    started_at: "2026-06-08T08:00:00Z",
    completed_at: null,
    result: null,
    error: null,
    created_at: "2026-06-08T08:00:00Z",
    ...overrides,
  };
}

beforeEach(() => {
  cleanup();
  vi.clearAllMocks();
  mockState.tasks = [];
  mockState.popoverOpen = false;
  mockState.reducedMotion = false;
  mockState.triggerProps = undefined;
  listTaskMessages.mockReset();
  listTaskMessages.mockResolvedValue([]);
  cancelTask.mockReset();
  cancelTask.mockResolvedValue(makeTask({ status: "cancelled" }));
});

afterEach(() => {
  vi.useRealTimers();
});

describe("IssueAgentHeaderChip", () => {
  it("lists pending threads oldest first after the running task in the multi-run panel", () => {
    mockState.tasks = [
      makeTask({ id: "dlc", status: "queued", created_at: "2026-09-08T11:44:52+08:00" }),
      makeTask({
        id: "beginner",
        status: "queued",
        created_at: "2026-09-08T11:44:34+08:00",
        trigger_comment_id: "new-supplement",
        coalesced_comment_ids: ["original"],
      }),
      makeTask({ id: "running", created_at: "2026-09-08T11:44:26+08:00" }),
    ];
    renderChip();
    expect(
      screen.getAllByTestId("active-task-row").map((row) => row.getAttribute("data-task-id")),
    ).toEqual(["running", "beginner", "dlc"]);
  });

  it("shows live step headline, compact clock, and spinner ring for a single running agent without border beam", async () => {
    const qc = newClient();
    const steps: TaskMessagePayload[] = [
      msg(1, { tool: "grep_search", input: { query: "header chip" } }),
      msg(2, { type: "tool_result", tool: "grep_search", output: "2 hits", created_at: "2026-06-08T08:00:02Z" }),
      msg(3, { tool: "read_file", input: { path: "packages/views/issues/components/issue-detail.tsx" } }),
    ];
    mockState.tasks = [makeTask({ id: LIVE_TASK_ID })];
    qc.setQueryData(chatKeys.taskMessages(LIVE_TASK_ID), steps);
    listTaskMessages.mockResolvedValue(steps);

    renderChip({ qc });

    const button = screen.getByRole("button", { name: /Walt is working: .*issue-detail\.tsx/ });
    expect(button).toBeInTheDocument();
    expect(button.querySelector(".border-beam-ring")).toBeNull();
    expect(button.querySelector("[data-slot='spinner']")).not.toBeNull();
    expect(screen.getByTestId("agent-chip-clock")).toBeInTheDocument();

    // Expanded single-run panel shows real recent steps and real actions (no Pause).
    const stepList = screen.getByTestId("island-steps-list");
    expect(stepList.querySelectorAll("li")).toHaveLength(2);
    expect(screen.getByRole("button", { name: "View transcript" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Stop" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /pause/i })).not.toBeInTheDocument();
  });

  it("falls back to agent working copy before any step messages arrive", () => {
    mockState.tasks = [makeTask({})];

    renderChip();

    expect(screen.getByRole("button", { name: "Walt is working" })).toBeInTheDocument();
    expect(screen.getByText("Walt is working")).toBeInTheDocument();
  });

  it("shows a static queued pill without spinning indicator or message fetches", () => {
    mockState.tasks = [makeTask({ status: "queued" })];

    renderChip();

    const queued = screen.getByRole("button", { name: "Walt is queued" });
    expect(queued.querySelector("[data-slot='spinner']")).toBeNull();
    expect(screen.queryByTestId("agent-chip-clock")).not.toBeInTheDocument();
    expect(listTaskMessages).not.toHaveBeenCalled();
  });

  it("hands the clicked action's task to the jump handler in single and multi-run panels", () => {
    const onJumpToRun = vi.fn();
    mockState.tasks = [makeTask({ id: "task-1" })];

    const { unmount } = renderChip({ onJumpToRun });
    fireEvent.click(screen.getByRole("button", { name: "Jump to run" }));
    expect(onJumpToRun).toHaveBeenCalledExactlyOnceWith("task-1");
    unmount();

    onJumpToRun.mockReset();
    mockState.tasks = [
      makeTask({ id: "task-1" }),
      makeTask({ id: "task-2", status: "queued" }),
    ];
    renderChip({ onJumpToRun });
    const jumpButtons = screen.getAllByRole("button", { name: "Go to run" });
    fireEvent.click(jumpButtons[1]!);
    expect(onJumpToRun).toHaveBeenCalledExactlyOnceWith("task-2");
  });

  it("omits jump buttons when the host provides no timeline jump handler", () => {
    mockState.tasks = [makeTask({ id: "task-1" })];

    renderChip();

    expect(screen.queryByRole("button", { name: "Jump to run" })).not.toBeInTheDocument();
  });

  it("routes Stop through the confirmation dialog before cancelling a task", async () => {
    mockState.tasks = [makeTask({ id: LIVE_TASK_ID })];

    renderChip();

    fireEvent.click(screen.getByRole("button", { name: "Stop" }));
    expect(cancelTask).not.toHaveBeenCalled();
    expect(await screen.findByText("Stop this run?")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Stop run" }));
    await waitFor(() => {
      expect(cancelTask).toHaveBeenCalledWith("issue-1", LIVE_TASK_ID);
    });
  });

  it("keeps the live transcript open after the clicked task row disappears from the active list", async () => {
    const qc = newClient();
    mockState.tasks = [makeTask({ id: LIVE_TASK_ID })];
    qc.setQueryData(chatKeys.taskMessages(LIVE_TASK_ID), [msg(1)]);
    listTaskMessages.mockResolvedValue([msg(1)]);

    const { rerender } = renderChip({ qc });

    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));

    await waitFor(() => {
      expect(screen.getByRole("dialog")).toBeInTheDocument();
    });
    await waitFor(() => {
      expect(screen.getAllByTestId("event")).toHaveLength(1);
    });

    mockState.tasks = [];
    rerender(
      <QueryClientProvider client={qc}>
        <IssueAgentHeaderChip issueId="issue-2" />
      </QueryClientProvider>,
    );

    expect(screen.queryByTestId("single-run-island-panel")).not.toBeInTheDocument();
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(screen.getAllByTestId("event")).toHaveLength(1);
  });

  it("refreshes the transcript when the opened task completes", async () => {
    const qc = newClient();
    mockState.tasks = [makeTask({ id: LIVE_TASK_ID, status: "running" })];
    qc.setQueryData(chatKeys.taskMessages(LIVE_TASK_ID), [msg(1)]);
    listTaskMessages.mockResolvedValue([msg(1)]);

    const { rerender } = renderChip({ qc });

    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));

    await waitFor(() => {
      expect(screen.getByRole("dialog")).toBeInTheDocument();
    });
    const callsBeforeComplete = listTaskMessages.mock.calls.length;

    mockState.tasks = [
      makeTask({
        id: LIVE_TASK_ID,
        status: "completed",
        completed_at: "2026-06-08T08:05:00Z",
      }),
    ];
    rerender(
      <QueryClientProvider client={qc}>
        <IssueAgentHeaderChip issueId="issue-2" />
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(listTaskMessages.mock.calls.length).toBeGreaterThan(callsBeforeComplete);
    });
  });

  it("opens the activity card on hover, not only on click", () => {
    mockState.tasks = [makeTask({})];

    renderChip();

    expect(mockState.triggerProps?.openOnHover).toBe(true);
    expect(screen.getByRole("button", { name: "Walt is working" })).toBeInTheDocument();
  });

  it("uses the concise multi-agent working label and avoids fetching messages while collapsed", () => {
    mockState.tasks = [
      makeTask({ id: LIVE_TASK_ID, agent_id: "agent-1" }),
      makeTask({ id: LIVE_TASK_ID_2, agent_id: "agent-2" }),
    ];

    renderChip();

    expect(screen.getByRole("button", { name: "2 active agents" })).toBeInTheDocument();
    expect(screen.getAllByTestId("active-task-row")).toHaveLength(2);
    expect(listTaskMessages).not.toHaveBeenCalled();
  });

  it("loads live current step per running row when the multi-agent panel is open", async () => {
    mockState.popoverOpen = true;
    const qc = newClient();
    const m1 = [msg(1, { task_id: LIVE_TASK_ID, tool: "run_command", input: { command: "pnpm test" } })];
    const m2 = [msg(1, { task_id: LIVE_TASK_ID_2, tool: "read_file", input: { path: "src/app.tsx" } })];
    qc.setQueryData(chatKeys.taskMessages(LIVE_TASK_ID), m1);
    qc.setQueryData(chatKeys.taskMessages(LIVE_TASK_ID_2), m2);
    listTaskMessages.mockImplementation(async (id) => (id === LIVE_TASK_ID ? m1 : m2));

    mockState.tasks = [
      makeTask({ id: LIVE_TASK_ID, agent_id: "agent-1" }),
      makeTask({ id: LIVE_TASK_ID_2, agent_id: "agent-2" }),
    ];

    renderChip({ qc });

    await waitFor(() => {
      expect(screen.getByText("pnpm test")).toBeInTheDocument();
      expect(screen.getByText("src/app.tsx")).toBeInTheDocument();
    });
  });

  it("uses the requested Chinese single-agent copy", () => {
    mockState.tasks = [makeTask({})];

    renderChip({ locale: "zh-Hans" });

    expect(screen.getByText("Walt 在工作")).toBeInTheDocument();
  });

  it("hides the visible label on mobile while preserving a larger tap target and accessible name", () => {
    mockState.tasks = [makeTask({ status: "queued" })];

    renderChip();

    const trigger = screen.getByRole("button", { name: "Walt is queued" });
    expect(trigger.querySelector("[data-slot='avatar']")).not.toBeNull();
    expect(trigger.className).toContain("h-9 min-w-9");
    expect(trigger.className).toContain("md:h-7 md:min-w-0");
    const labelContainer = screen.getByText("Walt is queued").parentElement;
    expect(labelContainer?.className).toContain("hidden");
    expect(labelContainer?.className).toContain("md:inline-flex");
  });

  it("does not render DOM nodes when the issue starts with only terminal tasks", () => {
    mockState.tasks = [
      makeTask({
        id: "task-done",
        status: "completed",
        completed_at: "2026-06-08T08:05:00Z",
      }),
      makeTask({
        id: "task-cancelled",
        status: "cancelled",
        completed_at: "2026-06-08T08:06:00Z",
      }),
    ];

    const { container } = renderChip();

    expect(screen.queryByRole("button")).not.toBeInTheDocument();
    expect(container.firstChild).toBeNull();
  });

  it("highlights the same unfinished parallel call in both the pill and expanded steps without checking it off", () => {
    const qc = newClient();
    const parallelMessages: TaskMessagePayload[] = [
      msg(1, {
        tool: "run_command",
        call_id: "call-test",
        input: { command: "pnpm test" },
        created_at: "2026-06-08T08:00:01Z",
      }),
      msg(2, {
        tool: "read_file",
        call_id: "call-read",
        input: { path: "src/header.tsx" },
        created_at: "2026-06-08T08:00:02Z",
      }),
      msg(3, {
        type: "tool_result",
        tool: "read_file",
        call_id: "call-read",
        output: "ok",
        created_at: "2026-06-08T08:00:03Z",
      }),
    ];
    mockState.tasks = [makeTask({ id: LIVE_TASK_ID })];
    qc.setQueryData(chatKeys.taskMessages(LIVE_TASK_ID), parallelMessages);
    listTaskMessages.mockResolvedValue(parallelMessages);

    renderChip({ qc });

    // Pill headline shows the still-running test command.
    expect(screen.getByRole("button", { name: /Walt is working: .*pnpm test/ })).toBeInTheDocument();

    // Expanded panel marks the unfinished test command active (never done) and the finished read done (not active).
    const items = Array.from(screen.getByTestId("island-steps-list").querySelectorAll("li"));
    expect(items).toHaveLength(2);
    expect(items[0]).toHaveAttribute("data-active-step", "true");
    expect(items[0]).not.toHaveAttribute("data-step-done");
    expect(items[0]?.textContent).toContain("pnpm test");
    expect(items[1]).toHaveAttribute("data-step-done", "true");
    expect(items[1]).not.toHaveAttribute("data-active-step");
    expect(items[1]?.textContent).toContain("src/header.tsx");
  });

  it("keeps fixed desktop width while running and preserves visible squad name and handoff round on live steps", () => {
    const qc = newClient();
    const steps: TaskMessagePayload[] = [
      msg(1, { tool: "read_file", input: { path: "src/chip.tsx" } }),
    ];
    mockState.tasks = [
      makeTask({ id: LIVE_TASK_ID, agent_id: "agent-1", squad_id: "squad-1" }),
    ];
    qc.setQueryData(chatKeys.taskMessages(LIVE_TASK_ID), steps);
    listTaskMessages.mockResolvedValue(steps);

    renderChip({
      qc,
      locale: "zh-Hans",
      handoffRound: { agentId: "agent-1", round: 2 },
    });

    const trigger = screen.getByTestId("agent-header-chip");
    expect(trigger.className).toContain("md:w-[18rem]");
    expect(trigger.className).toContain("shrink-0");
    expect(screen.getByTestId("agent-chip-squad")).toHaveTextContent("JSquad");
    expect(screen.getByTestId("agent-chip-round")).toHaveTextContent("第 2 轮");
    expect(screen.getByTestId("agent-chip-step")).toHaveTextContent("src/chip.tsx");
  });

  it("keeps squad group natural height inside the outer scroll area when 6 tasks are queued", () => {
    mockState.tasks = Array.from({ length: 6 }, (_, i) =>
      makeTask({
        id: `queued-${i + 1}`,
        agent_id: i % 2 === 0 ? "agent-1" : "agent-2",
        squad_id: "squad-1",
        status: "queued",
        created_at: `2026-06-08T08:00:0${i}Z`,
      }),
    );

    renderChip();

    const scrollArea = screen.getByTestId("multi-run-scroll-area");
    expect(scrollArea.className).toContain("overflow-y-auto");
    expect(scrollArea.className).not.toContain("flex-col");
    expect(screen.getAllByTestId("active-task-row")).toHaveLength(6);
    expect(screen.getAllByRole("button", { name: "Cancel run" })).toHaveLength(6);
  });

  it("preserves coalesced comment coverage and wakeup rule condition in single and multi-run panels", () => {
    const wakeupTask = makeTask({
      id: "task-wakeup",
      status: "queued",
      wakeup_id: "ci-finished",
      trigger_comment_id: "c1",
      coalesced_comment_ids: ["c2", "c3"],
    });
    mockState.tasks = [wakeupTask];

    const { unmount } = renderChip();
    expect(screen.getByText("Wakeup · ci-finished")).toBeInTheDocument();
    expect(screen.getByText("Includes 3 comments")).toBeInTheDocument();
    unmount();

    mockState.tasks = [
      makeTask({
        id: "task-run",
        status: "running",
        wakeup_id: "pr-checks",
        trigger_comment_id: "c1",
        delivered_comment_ids: ["c1", "c2"],
      }),
      wakeupTask,
    ];
    renderChip();
    expect(screen.getByText("Wakeup · pr-checks")).toBeInTheDocument();
    expect(screen.getByText("Includes 2 comments")).toBeInTheDocument();
    expect(screen.getByText("Wakeup · ci-finished")).toBeInTheDocument();
    expect(screen.getByText("Includes 3 comments")).toBeInTheDocument();
  });

  it("shows a transient completed pill for 4s when an active run finishes, then clears automatically", () => {
    vi.useFakeTimers();
    mockState.reducedMotion = true;
    const qc = newClient();
    mockState.tasks = [makeTask({ id: LIVE_TASK_ID, status: "running" })];

    const { rerender } = renderChip({ qc });
    expect(screen.getByRole("button", { name: "Walt is working" })).toBeInTheDocument();

    mockState.tasks = [
      makeTask({
        id: LIVE_TASK_ID,
        status: "completed",
        completed_at: "2026-06-08T08:05:00Z",
      }),
    ];
    rerender(
      <QueryClientProvider client={qc}>
        <IssueAgentHeaderChip issueId="issue-1" onJumpToRun={vi.fn()} />
      </QueryClientProvider>,
    );

    const donePill = screen.getByTestId("agent-completed-chip");
    expect(donePill).toHaveAccessibleName("Walt finished");

    act(() => {
      vi.advanceTimersByTime(COMPLETED_LINGER_MS);
    });
    expect(screen.queryByTestId("agent-completed-chip")).not.toBeInTheDocument();
  });

  it("jumps to the completed run and dismisses the transient pill on click, and never leaks across issues", () => {
    vi.useFakeTimers();
    mockState.reducedMotion = true;
    const onJumpToRun = vi.fn();
    const qc = newClient();
    mockState.tasks = [makeTask({ id: LIVE_TASK_ID_2, status: "running" })];

    const { rerender, unmount } = renderChip({ qc, onJumpToRun });

    mockState.tasks = [makeTask({ id: LIVE_TASK_ID_2, status: "completed" })];
    rerender(
      <QueryClientProvider client={qc}>
        <IssueAgentHeaderChip
          issueId="issue-1"
          onJumpToRun={onJumpToRun}
          handoffRound={{ agentId: "agent-1", round: 1 }}
        />
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByTestId("agent-completed-chip"));
    expect(onJumpToRun).toHaveBeenCalledExactlyOnceWith(LIVE_TASK_ID_2);
    expect(screen.queryByTestId("agent-completed-chip")).not.toBeInTheDocument();
    unmount();

    // Switching to another issue while a run finishes does not flash the previous issue's pill.
    mockState.tasks = [makeTask({ id: LIVE_TASK_ID, status: "running" })];
    const second = renderChip({ qc, issueId: "issue-1" });
    mockState.tasks = [makeTask({ id: LIVE_TASK_ID, status: "completed" })];
    second.rerender(
      <QueryClientProvider client={qc}>
        <IssueAgentHeaderChip issueId="issue-2" />
      </QueryClientProvider>,
    );
    expect(screen.queryByTestId("agent-completed-chip")).not.toBeInTheDocument();
  });

  it("collapses multiple members of the same squad into one squad chip and groups them in the popover", () => {
    mockState.tasks = [
      makeTask({ id: "task-1", agent_id: "agent-1", squad_id: "squad-1", is_leader_task: true }),
      makeTask({ id: "task-2", agent_id: "agent-2", squad_id: "squad-1", is_leader_task: false }),
    ];

    renderChip({ locale: "zh-Hans" });

    expect(screen.getByRole("button", { name: "JSquad 在工作" })).toBeInTheDocument();
    expect(screen.getAllByTestId("active-task-row")).toHaveLength(2);
    expect(screen.getByTestId("agent-popover-content").textContent).toContain("JSquad");
  });

  it("falls back to the underlying agent when a task references a deleted squad", () => {
    mockState.tasks = [
      makeTask({ id: "task-1", agent_id: "agent-1", squad_id: "deleted-squad" }),
    ];

    renderChip();

    expect(screen.getByRole("button", { name: "Walt is working" })).toBeInTheDocument();
  });
});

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

import {
  COMPLETED_LINGER_MS,
  formatCompactClock,
  IssueAgentHeaderChip,
} from "./issue-agent-header-chip";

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

describe("formatCompactClock", () => {
  it("formats m:ss and h:mm:ss durations cleanly", () => {
    const base = Date.parse("2026-06-08T08:00:00Z");
    expect(formatCompactClock("2026-06-08T08:00:00Z", base + 5_000)).toBe("0:05");
    expect(formatCompactClock("2026-06-08T08:00:00Z", base + 84_000)).toBe("1:24");
    expect(formatCompactClock("2026-06-08T08:00:00Z", base + 3_665_000)).toBe("1:01:05");
    expect(formatCompactClock("2026-06-08T08:00:00Z", base - 5_000)).toBe("0:00");
    expect(formatCompactClock(null, base)).toBe("");
  });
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

  it("shows only status, elapsed clock, and spinner ring for a single running agent without fetching task messages", () => {
    mockState.popoverOpen = true;
    const qc = newClient();
    const cachedSteps = [msg(1, { tool: "read_file", input: { path: "src/secret-step.ts" } })];
    qc.setQueryData(chatKeys.taskMessages(LIVE_TASK_ID), cachedSteps);
    mockState.tasks = [makeTask({ id: LIVE_TASK_ID, trigger_summary: "Trigger summary text" })];

    renderChip({ qc });

    const button = screen.getByRole("button", { name: "Walt is working" });
    expect(button).toBeInTheDocument();
    expect(button.querySelector(".border-beam-ring")).toBeNull();
    expect(button.querySelector("[data-slot='spinner']")).not.toBeNull();
    expect(screen.getByTestId("agent-chip-clock")).toBeInTheDocument();

    // Neither collapsed nor expanded surfaces intermediate steps or trigger excerpts.
    expect(screen.queryByText(/secret-step\.ts/)).not.toBeInTheDocument();
    expect(screen.queryByText(/Trigger summary text/)).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "View transcript" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Stop" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /pause/i })).not.toBeInTheDocument();

    // Zero task-message subscriptions or fetches before explicitly opening Full log.
    expect(mockState.taskMessagesOptions).not.toHaveBeenCalled();
    expect(listTaskMessages).not.toHaveBeenCalled();
  });

  it("shows a static queued pill with switch picker and waiting_local_directory status without message fetches", () => {
    mockState.popoverOpen = true;
    mockState.tasks = [makeTask({ status: "queued" })];

    const { unmount } = renderChip();

    const queued = screen.getByRole("button", { name: "Walt is queued" });
    expect(queued.querySelector("[data-slot='spinner']")).toBeNull();
    expect(screen.queryByTestId("agent-chip-clock")).not.toBeInTheDocument();
    expect(screen.getByTestId(`switch-queued-${LIVE_TASK_ID}`)).toBeInTheDocument();
    expect(mockState.taskMessagesOptions).not.toHaveBeenCalled();
    expect(listTaskMessages).not.toHaveBeenCalled();
    unmount();

    mockState.tasks = [makeTask({ status: "waiting_local_directory" })];
    renderChip();
    expect(screen.getByRole("button", { name: "Walt is queued" })).toBeInTheDocument();
    expect(
      screen.getByText("Waiting for another run to release the working directory."),
    ).toBeInTheDocument();
    expect(listTaskMessages).not.toHaveBeenCalled();
  });

  it("never fetches task messages in multi-agent or squad views whether collapsed or expanded", () => {
    mockState.popoverOpen = true;
    mockState.tasks = [
      makeTask({ id: LIVE_TASK_ID, agent_id: "agent-1", squad_id: "squad-1" }),
      makeTask({ id: LIVE_TASK_ID_2, agent_id: "agent-2", squad_id: "squad-1", status: "queued" }),
    ];

    renderChip();

    expect(screen.getByRole("button", { name: "JSquad is working" })).toBeInTheDocument();
    expect(screen.getAllByTestId("active-task-row")).toHaveLength(2);
    expect(mockState.taskMessagesOptions).not.toHaveBeenCalled();
    expect(listTaskMessages).not.toHaveBeenCalled();
  });

  it("keeps squad name and handoff round visible in both the pill and expanded panel", () => {
    mockState.tasks = [
      makeTask({ id: LIVE_TASK_ID, agent_id: "agent-1", squad_id: "squad-1" }),
    ];

    renderChip({
      locale: "zh-Hans",
      handoffRound: { agentId: "agent-1", round: 2 },
    });

    expect(screen.getByRole("button", { name: "JSquad 在工作 · 第 2 轮" })).toBeInTheDocument();
    expect(screen.getByText("JSquad 在工作 · 第 2 轮")).toBeInTheDocument();
    expect(screen.getByTestId("single-run-island-panel").textContent).toContain("JSquad");
    expect(screen.getByTestId("single-run-island-panel").textContent).toContain("第 2 轮");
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

  it("fetches messages only when Full log is opened, and keeps the transcript open after the run leaves active list", async () => {
    const qc = newClient();
    mockState.tasks = [makeTask({ id: LIVE_TASK_ID })];
    qc.setQueryData(chatKeys.taskMessages(LIVE_TASK_ID), [msg(1)]);
    listTaskMessages.mockResolvedValue([msg(1)]);

    const { rerender } = renderChip({ qc });
    expect(listTaskMessages).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));

    await waitFor(() => {
      expect(screen.getByRole("dialog")).toBeInTheDocument();
    });
    await waitFor(() => {
      expect(screen.getAllByTestId("event")).toHaveLength(1);
    });
    expect(listTaskMessages).toHaveBeenCalledWith(LIVE_TASK_ID);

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
      expect(listTaskMessages).toHaveBeenCalledTimes(1);
    });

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
      expect(listTaskMessages).toHaveBeenCalledTimes(2);
    });
  });

  it("opens the activity card on hover, not only on click", () => {
    mockState.tasks = [makeTask({})];

    renderChip();

    expect(mockState.triggerProps?.openOnHover).toBe(true);
    expect(screen.getByRole("button", { name: "Walt is working" })).toBeInTheDocument();
  });

  it("uses the concise multi-agent working label", () => {
    mockState.tasks = [
      makeTask({ id: LIVE_TASK_ID, agent_id: "agent-1" }),
      makeTask({ id: LIVE_TASK_ID_2, agent_id: "agent-2" }),
    ];

    renderChip();

    expect(screen.getByRole("button", { name: "2 active agents" })).toBeInTheDocument();
    expect(screen.getAllByTestId("active-task-row")).toHaveLength(2);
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
    const label = screen.getByText("Walt is queued");
    expect(label.className).toContain("hidden");
    expect(label.className).toContain("md:inline");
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

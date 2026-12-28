// @vitest-environment jsdom

import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  type RenderResult,
} from "@testing-library/react";
import {
  QueryClient,
  QueryClientProvider,
} from "@tanstack/react-query";
import { api } from "@multica/core/api";
import {
  chatKeys,
  mergeTaskMessagesBySeq,
} from "@multica/core/chat/queries";
import type { AgentTask } from "@multica/core/types/agent";
import type { TaskMessagePayload } from "@multica/core/types/events";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { TranscriptButton } from "./transcript-button";
import type { TimelineItem } from "./build-timeline";

vi.mock("@multica/core/api", () => ({
  api: {
    listTaskMessages: vi.fn(),
  },
}));

// The run a mounted dialog holds a subscription for, with its ack callback.
const subscription = vi.hoisted(() => ({
  taskId: null as string | null | undefined,
  onSubscribed: () => {},
}));
const wsState = vi.hoisted(() => ({
  status: "connected" as "connecting" | "connected" | "reconnecting" | "offline",
  listeners: new Set<() => void>(),
  set(next: "connecting" | "connected" | "reconnecting" | "offline") {
    wsState.status = next;
    for (const listener of wsState.listeners) listener();
  },
}));
vi.mock("@multica/core/realtime", () => ({
  useTaskMessageSubscription: (taskId: string | null | undefined, onSubscribed: () => void) => {
    subscription.taskId = taskId;
    subscription.onSubscribed = onSubscribed;
  },
  useOptionalWS: () => ({
    subscribeStatus: (listener: () => void) => {
      wsState.listeners.add(listener);
      return () => {
        wsState.listeners.delete(listener);
      };
    },
    getStatus: () => wsState.status,
  }),
}));

// Render the timeline items so tests can assert the dialog grows in place.
// `tool_use` / `tool_result` entries don't coalesce, so each message stays a
// distinct row — unlike adjacent text/thinking, which buildTimeline merges.
vi.mock("./agent-transcript-dialog", () => ({
  AgentTranscriptDialog: ({
    open,
    onOpenChange,
    items,
  }: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    items: TimelineItem[];
  }) =>
    open ? (
      <div role="dialog" data-testid="transcript-dialog">
        <button type="button" onClick={() => onOpenChange(false)}>
          Close
        </button>
        {items.map((item) => (
          <div key={item.seq} data-testid="event" data-seq={item.seq} />
        ))}
      </div>
    ) : null,
}));

const LIVE_TASK_ID = "4a2e8d1c-7f9b-4e2a-9c1d-123456789abc";

const baseTask: AgentTask = {
  id: LIVE_TASK_ID,
  agent_id: "agent-1",
  runtime_id: "",
  issue_id: "issue-1",
  status: "running",
  priority: 0,
  dispatched_at: "2026-05-15T10:00:05.000Z",
  started_at: "2026-05-15T10:00:06.000Z",
  completed_at: null,
  result: null,
  error: null,
  created_at: "2026-05-15T10:00:00.000Z",
};

const msg = (seq: number, tool: string): TaskMessagePayload => ({
  task_id: LIVE_TASK_ID,
  issue_id: "issue-1",
  seq,
  type: "tool_use",
  tool,
  input: { i: String(seq) },
});

function newClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
}

function renderWith(qc: QueryClient, ui: React.ReactNode): RenderResult {
  return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

const listTaskMessages = vi.mocked(api.listTaskMessages);

beforeEach(() => {
  listTaskMessages.mockReset();
  listTaskMessages.mockResolvedValue([]);
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("TranscriptButton", () => {
  it("keeps raw diff messages available when opening a completed unlinked run", async () => {
    const diff: TaskMessagePayload = {
      ...msg(1, "multica_commit_diff"),
      input: {
        repository: "demo", repository_id: "repo-1", base: "a".repeat(40), head: "b".repeat(40),
        changes: [{ path: "result.ts", kind: "add", diff: "@@ -0,0 +1 @@\n+result" }],
      },
    };
    listTaskMessages.mockResolvedValue([diff]);
    const qc = newClient();
    renderWith(qc, <TranscriptButton task={{ ...baseTask, issue_id: "", status: "completed" }} agentName="Codex" />);
    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));
    await screen.findByRole("dialog");
    expect(qc.getQueryData(chatKeys.taskMessages(baseTask.id))).toEqual([diff]);
    expect(screen.queryByTestId("event")).not.toBeInTheDocument();
    expect(listTaskMessages).toHaveBeenCalledTimes(1);
  });
  it("closes the transcript dialog when desktop navigation starts", async () => {
    const items: TimelineItem[] = [{ seq: 1, type: "text", content: "hello" }];
    const qc = newClient();
    renderWith(
      qc,
      <TranscriptButton
        task={{ ...baseTask, status: "completed" }}
        agentName="Codex"
        items={items}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));
    expect(screen.getByRole("dialog")).toBeInTheDocument();

    act(() => {
      window.dispatchEvent(
        new CustomEvent("multica:navigate", {
          detail: { path: "/acme/inbox?issue=MUL-123" },
        }),
      );
    });

    await waitFor(() => {
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });
  });

  it("live mode: the open dialog grows as the shared cache receives new messages", async () => {
    const qc = newClient();
    qc.setQueryData(chatKeys.taskMessages(LIVE_TASK_ID), [msg(1, "Bash")]);
    listTaskMessages.mockResolvedValue([msg(1, "Bash")]);

    renderWith(qc, <TranscriptButton task={baseTask} agentName="Codex" isLive />);

    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));
    await waitFor(() =>
      expect(screen.getAllByTestId("event")).toHaveLength(1),
    );

    // Simulate a WS `task:message` append into the shared cache.
    act(() => {
      qc.setQueryData<TaskMessagePayload[]>(
        chatKeys.taskMessages(LIVE_TASK_ID),
        (old = []) => mergeTaskMessagesBySeq(old, [msg(2, "Read")]),
      );
    });

    await waitFor(() =>
      expect(screen.getAllByTestId("event")).toHaveLength(2),
    );
  });

  it("live mode: forces a backfill on open even when the cache already has data", async () => {
    const qc = newClient();
    qc.setQueryData(chatKeys.taskMessages(LIVE_TASK_ID), [
      msg(1, "Bash"),
      msg(2, "Read"),
    ]);
    listTaskMessages.mockResolvedValue([msg(1, "Bash"), msg(2, "Read")]);

    renderWith(qc, <TranscriptButton task={baseTask} agentName="Codex" isLive />);

    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));

    await waitFor(() =>
      expect(listTaskMessages).toHaveBeenCalledWith(LIVE_TASK_ID),
    );
  });

  it("live mode: subscribes to an issue run and backfills once the subscription is confirmed", async () => {
    const qc = newClient();
    listTaskMessages.mockResolvedValue([msg(1, "Bash")]);

    renderWith(qc, <TranscriptButton task={baseTask} agentName="Codex" isLive />);
    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));
    await waitFor(() => expect(screen.getAllByTestId("event")).toHaveLength(1));
    expect(subscription.taskId).toBe(LIVE_TASK_ID);

    // Written before the subscription took effect, so never sent here.
    listTaskMessages.mockResolvedValue([msg(1, "Bash"), msg(2, "Read")]);
    act(() => subscription.onSubscribed());
    await waitFor(() => expect(screen.getAllByTestId("event")).toHaveLength(2));
    expect(listTaskMessages).toHaveBeenCalledTimes(2);
  });

  it("live mode: leaves a run without an issue unsubscribed", async () => {
    const qc = newClient();
    renderWith(
      qc,
      <TranscriptButton task={{ ...baseTask, issue_id: "" }} agentName="Codex" isLive />,
    );
    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));
    await waitFor(() => expect(listTaskMessages).toHaveBeenCalledTimes(1));
    expect(subscription.taskId).toBeNull();
  });

  it("terminal mode: fetches once on open and does not subscribe to the cache", async () => {
    const qc = newClient();
    listTaskMessages.mockResolvedValue([msg(1, "Bash")]);

    renderWith(
      qc,
      <TranscriptButton
        task={{ ...baseTask, status: "completed", completed_at: "2026-05-15T10:00:10.000Z" }}
        agentName="Codex"
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));
    await waitFor(() =>
      expect(screen.getAllByTestId("event")).toHaveLength(1),
    );

    // A later cache write must NOT reach the terminal dialog: it renders a
    // one-shot local snapshot, never an observer of the shared cache.
    act(() => {
      qc.setQueryData(chatKeys.taskMessages(LIVE_TASK_ID), [
        msg(1, "Bash"),
        msg(2, "Read"),
      ]);
    });

    expect(screen.getAllByTestId("event")).toHaveLength(1);
    expect(listTaskMessages).toHaveBeenCalledTimes(1);
  });

  it("restores the raw messages when reopening after cache eviction", async () => {
    const qc = newClient();
    const messages = [msg(1, "multica_commit_diff")];
    listTaskMessages.mockResolvedValue(messages);
    renderWith(qc, <TranscriptButton task={{ ...baseTask, status: "completed" }} agentName="Codex" />);
    const trigger = screen.getByRole("button", { name: "View transcript" });
    fireEvent.click(trigger);
    fireEvent.click(await screen.findByRole("button", { name: "Close" }));
    const queryKey = chatKeys.taskMessages(baseTask.id);
    qc.removeQueries({ queryKey });
    fireEvent.click(trigger);
    await waitFor(() => expect(qc.getQueryData(queryKey)).toEqual(messages));
    expect(listTaskMessages).toHaveBeenCalledTimes(2);
  });

  it("running→terminal: keeps the dialog populated and takes a final backfill", async () => {
    const qc = newClient();
    qc.setQueryData(chatKeys.taskMessages(LIVE_TASK_ID), [msg(1, "Bash")]);
    listTaskMessages.mockResolvedValue([msg(1, "Bash")]);

    const { rerender } = renderWith(
      qc,
      <TranscriptButton task={baseTask} agentName="Codex" isLive />,
    );

    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));
    await waitFor(() =>
      expect(screen.getAllByTestId("event")).toHaveLength(1),
    );
    await waitFor(() => expect(listTaskMessages).toHaveBeenCalledTimes(1));

    // Task finishes: parent flips isLive→false and the status to terminal.
    rerender(
      <QueryClientProvider client={qc}>
        <TranscriptButton
          task={{ ...baseTask, status: "completed", completed_at: "2026-05-15T10:00:10.000Z" }}
          agentName="Codex"
          isLive={false}
        />
      </QueryClientProvider>,
    );

    // Dialog stays mounted (latched), and the terminal transition triggers a
    // second authoritative backfill rather than blanking to local state.
    expect(screen.getByTestId("transcript-dialog")).toBeInTheDocument();
    await waitFor(() => expect(listTaskMessages).toHaveBeenCalledTimes(2));

    // The final tail message still flows in through the shared cache.
    act(() => {
      qc.setQueryData<TaskMessagePayload[]>(
        chatKeys.taskMessages(LIVE_TASK_ID),
        (old = []) => mergeTaskMessagesBySeq(old, [msg(2, "Read")]),
      );
    });
    await waitFor(() =>
      expect(screen.getAllByTestId("event")).toHaveLength(2),
    );
  });
});


describe("TranscriptButton hosted terminal dialog", () => {
  it("hands the loaded timeline and keyboard intent to the list owner", async () => {
    listTaskMessages.mockResolvedValue([msg(1, "Read")]);
    const onOpenTranscript = vi.fn();
    renderWith(newClient(), <TranscriptButton
      task={{ ...baseTask, status: "completed" }}
      agentName="Demo agent"
      onOpenTranscript={onOpenTranscript}
    />);
    fireEvent.click(screen.getByRole("button", { name: "View transcript" }), { detail: 0 });
    await waitFor(() => expect(onOpenTranscript).toHaveBeenCalledTimes(1));
    expect(onOpenTranscript.mock.calls[0]?.[0]).toHaveLength(1);
    expect(onOpenTranscript.mock.calls[0]?.[1]).toBe(true);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "View transcript" }), { detail: 1 });
    expect(onOpenTranscript).toHaveBeenCalledTimes(2);
    expect(onOpenTranscript.mock.calls[1]?.[1]).toBe(false);
    expect(listTaskMessages).toHaveBeenCalledTimes(1);
  });

  it("polls persisted messages while live and realtime is disconnected, then stops when connected", async () => {
    vi.useFakeTimers();
    wsState.status = "reconnecting";
    listTaskMessages
      .mockResolvedValueOnce([msg(1, "Read")])
      .mockResolvedValueOnce([msg(1, "Read"), msg(2, "Edit")]);

    const qc = newClient();
    renderWith(qc, <TranscriptButton task={baseTask} agentName="Codex" isLive />);

    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(listTaskMessages).toHaveBeenCalledTimes(1);
    expect(screen.getAllByTestId("event")).toHaveLength(1);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_000);
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(listTaskMessages).toHaveBeenCalledTimes(2);
    expect(qc.getQueryData(chatKeys.taskMessages(LIVE_TASK_ID))).toHaveLength(2);
    expect(screen.getAllByTestId("event")).toHaveLength(2);

    act(() => {
      wsState.set("connected");
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(15_000);
    });
    expect(listTaskMessages).toHaveBeenCalledTimes(2);

    wsState.status = "connected";
    vi.useRealTimers();
  });
});

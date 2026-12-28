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
    listTaskMessagesPage: vi.fn(),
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
    hasOlderMessages,
    isFetchingOlderMessages,
    onLoadOlderMessages,
    transcriptComplete,
  }: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    items: TimelineItem[];
    hasOlderMessages?: boolean;
    isFetchingOlderMessages?: boolean;
    onLoadOlderMessages?: () => void;
    transcriptComplete?: boolean;
  }) =>
    open ? (
      <div
        role="dialog"
        data-testid="transcript-dialog"
        data-complete={String(transcriptComplete ?? true)}
      >
        <button type="button" onClick={() => onOpenChange(false)}>
          Close
        </button>
        {isFetchingOlderMessages ? (
          <span role="status">Loading earlier messages...</span>
        ) : hasOlderMessages && onLoadOlderMessages ? (
          <button type="button" onClick={onLoadOlderMessages}>
            Load earlier
          </button>
        ) : null}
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
const listTaskMessagesPage = vi.mocked(api.listTaskMessagesPage);

function mockPageWithOneMessage() {
  listTaskMessagesPage.mockReset();
  listTaskMessagesPage.mockResolvedValue({ ...emptyPage, messages: [msg(1, "Bash")] });
}

const emptyPage = {
  messages: [] as TaskMessagePayload[],
  limit: 50,
  has_more_before: false,
  has_more_after: false,
  next_cursor: null,
  prev_cursor: null,
};

beforeEach(() => {
  listTaskMessages.mockReset();
  listTaskMessages.mockResolvedValue([]);
  listTaskMessagesPage.mockReset();
  listTaskMessagesPage.mockResolvedValue(emptyPage);
});

afterEach(() => {
  vi.clearAllMocks();
});

describe("TranscriptButton", () => {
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

  it("terminal mode: fetches the newest page once on open and does not subscribe to the cache", async () => {
    const qc = newClient();
    listTaskMessagesPage.mockResolvedValue({ ...emptyPage, messages: [msg(1, "Bash")] });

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

    // A later cache write must NOT reach the terminal dialog: it renders the
    // paginated transcript snapshot, never an observer of the shared cache.
    act(() => {
      qc.setQueryData(chatKeys.taskMessages(LIVE_TASK_ID), [
        msg(1, "Bash"),
        msg(2, "Read"),
      ]);
    });

    expect(screen.getAllByTestId("event")).toHaveLength(1);
    expect(listTaskMessagesPage).toHaveBeenCalledTimes(1);
    expect(listTaskMessagesPage).toHaveBeenCalledWith(
      LIVE_TASK_ID,
      expect.objectContaining({ before: null, limit: 50 }),
    );
    expect(listTaskMessages).not.toHaveBeenCalled();
  });

  it("terminal mode: marks a multi-page run incomplete, then loads older pages in the background", async () => {
    const qc = newClient();
    let resolveOlder!: (page: typeof emptyPage) => void;
    const older = new Promise<typeof emptyPage>((resolve) => {
      resolveOlder = resolve;
    });
    listTaskMessagesPage
      .mockResolvedValueOnce({
        ...emptyPage,
        messages: [msg(3, "Read")],
        has_more_before: true,
        next_cursor: { seq: 3, id: "00000000-0000-0000-0000-000000000003" },
      })
      .mockImplementationOnce(() => older);

    renderWith(
      qc,
      <TranscriptButton
        task={{ ...baseTask, status: "completed", completed_at: "2026-05-15T10:00:10.000Z" }}
        agentName="Codex"
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));
    await waitFor(() => expect(screen.getAllByTestId("event")).toHaveLength(1));
    expect(screen.getByTestId("transcript-dialog")).toHaveAttribute("data-complete", "false");
    expect(screen.getByRole("status")).toHaveTextContent("Loading earlier messages...");
    // The next page starts automatically without a click.
    await waitFor(() => expect(listTaskMessagesPage).toHaveBeenCalledTimes(2));
    expect(listTaskMessagesPage).toHaveBeenNthCalledWith(
      2,
      LIVE_TASK_ID,
      expect.objectContaining({
        before: { seq: 3, id: "00000000-0000-0000-0000-000000000003" },
        limit: 50,
      }),
    );

    resolveOlder({ ...emptyPage, messages: [msg(2, "Read"), msg(1, "Bash")] });
    await waitFor(() => expect(screen.getAllByTestId("event")).toHaveLength(3));
    expect(screen.getAllByTestId("event").map((el) => el.getAttribute("data-seq"))).toEqual(["1", "2", "3"]);
    expect(screen.getByTestId("transcript-dialog")).toHaveAttribute("data-complete", "true");
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("terminal mode: keeps the run incomplete after an older-page failure and lets the reader retry", async () => {
    const qc = newClient();
    listTaskMessagesPage
      .mockResolvedValueOnce({
        ...emptyPage,
        messages: [msg(2, "Read")],
        has_more_before: true,
        next_cursor: { seq: 2, id: "00000000-0000-0000-0000-000000000002" },
      })
      .mockRejectedValueOnce(new Error("network"))
      .mockResolvedValueOnce({ ...emptyPage, messages: [msg(1, "Bash")] });

    renderWith(
      qc,
      <TranscriptButton
        task={{ ...baseTask, status: "completed", completed_at: "2026-05-15T10:00:10.000Z" }}
        agentName="Codex"
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));
    const retry = await screen.findByRole("button", { name: "Load earlier" });
    expect(screen.getByTestId("transcript-dialog")).toHaveAttribute("data-complete", "false");

    fireEvent.click(retry);
    await waitFor(() => expect(screen.getAllByTestId("event")).toHaveLength(2));
    expect(screen.getByTestId("transcript-dialog")).toHaveAttribute("data-complete", "true");
    expect(listTaskMessagesPage).toHaveBeenCalledTimes(3);
  });

  it("terminal mode: refetches a just-ended run on reopen, but not a settled one", async () => {
    const qc = newClient();
    mockPageWithOneMessage();
    const recent = renderWith(
      qc,
      <TranscriptButton
        task={{ ...baseTask, status: "completed", completed_at: new Date().toISOString() }}
        agentName="Codex"
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));
    await waitFor(() => expect(screen.getAllByTestId("event")).toHaveLength(1));
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));
    await waitFor(() => expect(listTaskMessagesPage).toHaveBeenCalledTimes(2));
    recent.unmount();

    const settledClient = newClient();
    listTaskMessagesPage.mockClear();
    mockPageWithOneMessage();
    renderWith(
      settledClient,
      <TranscriptButton
        task={{ ...baseTask, status: "completed", completed_at: "2026-05-15T10:00:10.000Z" }}
        agentName="Codex"
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));
    await waitFor(() => expect(screen.getAllByTestId("event")).toHaveLength(1));
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    fireEvent.click(screen.getByRole("button", { name: "View transcript" }));
    await waitFor(() => expect(screen.getByRole("dialog")).toBeInTheDocument());
    expect(listTaskMessagesPage).toHaveBeenCalledTimes(1);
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

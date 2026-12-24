import { act, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { AnimatePresence } from "motion/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { chatKeys } from "@multica/core/chat/queries";
import type { ChatMessage } from "@multica/core/types";
import { ChatWindowMessages } from "./chat-window-messages";

const fetchMessages = vi.hoisted(() => vi.fn());
const fetchTaskMessages = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", () => ({
  api: {
    listChatMessagesPage: fetchMessages,
    listTaskMessages: fetchTaskMessages,
  },
}));
vi.mock("@multica/core/chat/mutations", () => ({
  useRegenerateChatQuickActions: () => ({ mutateAsync: vi.fn() }),
}));
const listProps = vi.hoisted(() => ({
  current: null as null | {
    revealKey?: string | null;
    onRevealed?: () => void;
    enterTransition?: string | null;
    listHeader?: unknown;
    statusPillLabelOverrides?: { waiting?: string; thinking?: string };
  },
}));
vi.mock("./chat-message-list", () => ({
  ChatMessageList: ({
    active,
    messages,
    revealKey,
    onRevealed,
    enterTransition,
    listHeader,
    statusPillLabelOverrides,
  }: {
    active: boolean;
    messages: ChatMessage[];
    revealKey?: string | null;
    onRevealed?: () => void;
    enterTransition?: string | null;
    listHeader?: unknown;
    statusPillLabelOverrides?: { waiting?: string; thinking?: string };
  }) => {
    listProps.current = {
      revealKey,
      onRevealed,
      enterTransition,
      listHeader,
      statusPillLabelOverrides,
    };
    return (
      <div data-testid="messages" data-active={active}>
        {messages.map((message) => <p key={message.id}>{message.content}</p>)}
      </div>
    );
  },
  ChatMessageSkeleton: () => <div data-testid="skeleton" />,
}));

function message(id: string, sessionId = "session-1"): ChatMessage {
  return {
    id, chat_session_id: sessionId, role: "user", content: id,
    task_id: null, created_at: "2026-10-20T00:00:00Z",
  };
}

function pages(messages: ChatMessage[]) {
  return { pages: [{ messages, limit: 50, has_more: false }], pageParams: [null] };
}

function renderWindow(
  open: boolean,
  {
    sessionId = "session-1",
    cached = true,
    onReady,
  }: { sessionId?: string | null; cached?: boolean; onReady?: () => void } = {},
) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const key = chatKeys.messagesPage("session-1");
  if (cached) qc.setQueryData(key, pages([message("initial message")]));
  const content = (isOpen: boolean) => (
    <QueryClientProvider client={qc}>
      <AnimatePresence initial={false}>
        {isOpen && (
          <ChatWindowMessages
            sessionId={sessionId}
            pendingTask={undefined}
            pendingTaskLoading={false}
            availability={undefined}
            onQuickAction={vi.fn()}
            quickActionsDisabled={false}
            quickActionsPendingMessageId={null}
            onReady={onReady}
          >
            <div>empty</div>
          </ChatWindowMessages>
        )}
      </AnimatePresence>
    </QueryClientProvider>
  );
  const view = render(content(open));
  return {
    qc,
    key,
    setOpen: (isOpen: boolean) => view.rerender(content(isOpen)),
    setSessionId: (next: string | null) => {
      sessionId = next;
      view.rerender(content(open));
    },
    observers: () => qc.getQueryCache().find({ queryKey: key })?.getObserversCount() ?? 0,
  };
}

beforeEach(() => {
  fetchMessages.mockReset();
  fetchTaskMessages.mockReset();
  fetchTaskMessages.mockResolvedValue([]);
  listProps.current = null;
});

// MUL-8417: the window fades in around this area, so it must say when the area
// has something to show rather than an empty, hidden list.
describe("floating chat message readiness", () => {
  it("is ready at once for the empty state of a new chat", () => {
    const onReady = vi.fn();
    renderWindow(true, { sessionId: null, onReady });
    expect(screen.getByText("empty")).toBeInTheDocument();
    expect(onReady).toHaveBeenCalled();
  });

  it("is ready at once for the skeleton of an uncached session", () => {
    fetchMessages.mockReturnValue(new Promise(() => {}));
    const onReady = vi.fn();
    renderWindow(true, { cached: false, onReady });
    expect(screen.getByTestId("skeleton")).toBeInTheDocument();
    expect(onReady).toHaveBeenCalled();
  });

  it("leaves a list's readiness to the list, named by its session", () => {
    const onReady = vi.fn();
    renderWindow(true, { onReady });
    expect(screen.getByTestId("messages")).toBeInTheDocument();
    expect(onReady).not.toHaveBeenCalled();
    expect(listProps.current?.revealKey).toBe("session-1");
    expect(listProps.current?.onRevealed).toBe(onReady);
  });

  it("does not report ready while the area is leaving", () => {
    const onReady = vi.fn();
    const { setOpen } = renderWindow(true, { sessionId: null, onReady });
    onReady.mockClear();
    setOpen(false);
    expect(onReady).not.toHaveBeenCalled();
  });
});

describe("floating chat message lifetime", () => {
  it("keeps message observers absent when the window starts closed", () => {
    const { observers } = renderWindow(false);
    expect(screen.queryByTestId("messages")).not.toBeInTheDocument();
    expect(observers()).toBe(0);
    expect(fetchMessages).not.toHaveBeenCalled();
  });

  it("follows immediately on open, stops during exit, then reads new data on reopen", async () => {
    const { qc, key, setOpen, observers } = renderWindow(true);
    expect(screen.getByTestId("messages")).toHaveAttribute("data-active", "true");
    expect(observers()).toBe(1);

    setOpen(false);
    expect(screen.getByTestId("messages")).toHaveAttribute("data-active", "false");
    // The observer leaves in the unmount's passive cleanup, which can trail the DOM removal.
    await waitFor(() => {
      expect(screen.queryByTestId("messages")).not.toBeInTheDocument();
      expect(observers()).toBe(0);
    });

    act(() => qc.setQueryData(key, pages([message("arrived while closed")])));
    setOpen(true);
    expect(screen.getByText("arrived while closed")).toBeInTheDocument();
    expect(screen.getByTestId("messages")).toHaveAttribute("data-active", "true");
    expect(observers()).toBe(1);
  });

  it("cancels an interrupted exit without losing the live list", async () => {
    const { setOpen, observers } = renderWindow(true);
    const list = screen.getByTestId("messages");
    setOpen(false);
    setOpen(true);
    expect(screen.getByTestId("messages")).toBe(list);
    expect(list).toHaveAttribute("data-active", "true");
    await waitFor(() => expect(list.parentElement?.style.opacity).toBe("1"));
    expect(observers()).toBe(1);
  });

  it("fetches the full message window when its inactive cache was collected", async () => {
    const { qc, key, setOpen } = renderWindow(true);
    setOpen(false);
    await waitFor(() => expect(screen.queryByTestId("messages")).not.toBeInTheDocument());
    qc.removeQueries({ queryKey: key });
    fetchMessages.mockResolvedValue({ messages: [message("refetched after collection")], limit: 50, has_more: false });

    setOpen(true);

    expect(await screen.findByText("refetched after collection")).toBeInTheDocument();
    expect(fetchMessages).toHaveBeenCalledTimes(1);
  });
});

describe("floating chat session reveal", () => {
  it.each([null, "session-1"])("does not fade a new chat's first history after %s", (initialSession) => {
    fetchMessages.mockReturnValue(new Promise(() => {}));
    const view = renderWindow(true, { sessionId: initialSession });
    if (initialSession !== null) view.setSessionId(null);
    view.qc.setQueryData(chatKeys.messagesPage("session-2"), pages([message("target", "session-2")]));
    view.setSessionId("session-2");
    expect(listProps.current?.revealKey).toBe("session-2");
    expect(listProps.current?.enterTransition).toBeNull();
  });

  it("fades a cached target without animating initial history", () => {
    fetchMessages.mockReturnValue(new Promise(() => {}));
    const view = renderWindow(true);
    expect(listProps.current?.enterTransition).toBeNull();
    view.qc.setQueryData(chatKeys.messagesPage("session-2"), pages([message("target", "session-2")]));
    view.setSessionId("session-2");
    expect(listProps.current?.revealKey).toBe("session-2");
    expect(listProps.current?.enterTransition).toBe("fade");
  });

  it("retains the fade until an uncached target becomes visible", async () => {
    let finish!: (value: { messages: ChatMessage[]; limit: number; has_more: boolean }) => void;
    fetchMessages.mockReturnValue(new Promise((resolve) => { finish = resolve; }));
    const view = renderWindow(true);
    view.setSessionId("session-2");
    expect(screen.getByTestId("skeleton")).toBeInTheDocument();
    await act(async () => {
      finish({ messages: [message("target", "session-2")], limit: 50, has_more: false });
    });
    await waitFor(() => expect(listProps.current?.revealKey).toBe("session-2"));
    expect(listProps.current?.enterTransition).toBe("fade");
  });
});

describe("Project kickoff Option 1 (MUL-11612)", () => {
  const TASK_ID = "019c0000-0000-7000-8000-000000000099";
  const LATER_TASK_ID = "019c0000-0000-7000-8000-000000000100";
  const kickoffLabels = {
    waiting: "Waiting for Fixture Agent",
    thinking: "Preparing an introduction",
  };

  function renderColdStart({
    messages = [],
    pendingTask = null,
  }: {
    messages?: ChatMessage[];
    pendingTask?: { task_id: string; status: string; created_at: string } | null;
  }) {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(chatKeys.messagesPage("session-cold"), pages(messages));
    const header = <div data-testid="origin-header">origin</div>;
    const view = render(
      <QueryClientProvider client={qc}>
        <ChatWindowMessages
          sessionId="session-cold"
          pendingTask={pendingTask}
          pendingTaskLoading={false}
          availability={undefined}
          listHeader={header}
          kickoffStatusLabels={kickoffLabels}
          onQuickAction={vi.fn()}
          quickActionsDisabled={false}
          quickActionsPendingMessageId={null}
        >
          <div data-testid="cold-empty">welcome</div>
        </ChatWindowMessages>
      </QueryClientProvider>,
    );
    return { qc, view, header };
  }

  it("mounts ChatMessageList immediately with listHeader and kickoff status overrides while kickoff is queued/running", () => {
    renderColdStart({
      messages: [
        {
          ...message("kickoff-1", "session-cold"),
          message_kind: "project_kickoff",
          task_id: TASK_ID,
        },
      ],
      pendingTask: {
        task_id: TASK_ID,
        status: "running",
        created_at: "2026-12-20T00:00:00Z",
      },
    });

    expect(screen.getByTestId("messages")).toBeInTheDocument();
    expect(screen.queryByTestId("cold-empty")).not.toBeInTheDocument();
    expect(listProps.current?.listHeader).toBeTruthy();
    expect(listProps.current?.statusPillLabelOverrides).toEqual(kickoffLabels);
  });

  it("keeps kickoff status overrides when user speaks first into the in-flight kickoff turn", () => {
    renderColdStart({
      messages: [
        {
          ...message("kickoff-1", "session-cold"),
          message_kind: "project_kickoff",
          task_id: TASK_ID,
        },
        message("user-msg-1", "session-cold"),
      ],
      pendingTask: {
        task_id: TASK_ID,
        status: "running",
        created_at: "2026-12-20T00:00:00Z",
      },
    });

    expect(screen.getByTestId("messages")).toBeInTheDocument();
    expect(listProps.current?.statusPillLabelOverrides).toEqual(kickoffLabels);
  });

  it("uses standard status pill labels on regular turns after kickoff has finished", () => {
    renderColdStart({
      messages: [
        {
          ...message("kickoff-1", "session-cold"),
          message_kind: "project_kickoff",
          task_id: TASK_ID,
        },
        message("user-msg-1", "session-cold"),
      ],
      pendingTask: {
        task_id: LATER_TASK_ID,
        status: "running",
        created_at: "2026-12-20T00:01:00Z",
      },
    });

    expect(screen.getByTestId("messages")).toBeInTheDocument();
    expect(listProps.current?.statusPillLabelOverrides).toBeUndefined();
  });

  it("falls back to static empty state when Lead is offline or kickoff was skipped/cancelled with no visible messages", () => {
    renderColdStart({
      messages: [
        {
          ...message("kickoff-1", "session-cold"),
          message_kind: "project_kickoff",
        },
      ],
      pendingTask: null,
    });

    expect(screen.getByTestId("cold-empty")).toBeInTheDocument();
    expect(screen.queryByTestId("messages")).not.toBeInTheDocument();
  });
});

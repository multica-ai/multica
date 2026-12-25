import { useRef, useState } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Attachment } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import enChat from "../../locales/en/chat.json";
import enAgents from "../../locales/en/agents.json";
import { ChatTurnMinimap } from "./chat-turn-minimap";
import { InlineChatQueue } from "./chat-inline-queue";
import { ChatThinkingStream } from "./chat-thinking-stream";
import { bindSentRow, resetChatViewMemory, sentRowId } from "./chat-view-memory";
import { useChatFocusRedirect } from "./use-chat-focus-redirect";
import type { ChatInputHandle } from "./chat-input";
import {
  dedupeOptimisticQueuedTasks,
  mergeOptimisticMessages,
} from "./use-chat-conversation";

const RESOURCES = { en: { chat: enChat, agents: enAgents } };

function wrap(node: React.ReactNode) {
  return (
    <TooltipProvider>
      <I18nProvider locale="en" resources={RESOURCES}>
        {node}
      </I18nProvider>
    </TooltipProvider>
  );
}

describe("ChatTurnMinimap (O1 right-edge outline)", () => {
  it("stays hidden for fewer than 3 turns and jumps to the clicked turn for 3+ turns", () => {
    const onJumpToTurn = vi.fn();
    const { rerender } = render(
      wrap(
        <ChatTurnMinimap
          turns={[
            { id: "m1", renderIndex: 0, turnNumber: 1, prompt: "First question" },
            { id: "m2", renderIndex: 2, turnNumber: 2, prompt: "Second question" },
          ]}
          scrollContainerEl={null}
          onJumpToTurn={onJumpToTurn}
          onJumpToTop={vi.fn()}
          onJumpToBottom={vi.fn()}
        />,
      ),
    );
    expect(document.querySelector('[data-slot="chat-turn-minimap"]')).toBeNull();

    rerender(
      wrap(
        <ChatTurnMinimap
          turns={[
            { id: "m1", renderIndex: 0, turnNumber: 1, prompt: "First question" },
            { id: "m2", renderIndex: 2, turnNumber: 2, prompt: "Second question" },
            { id: "m3", renderIndex: 4, turnNumber: 3, prompt: "Third question" },
          ]}
          scrollContainerEl={null}
          onJumpToTurn={onJumpToTurn}
          onJumpToTop={vi.fn()}
          onJumpToBottom={vi.fn()}
        />,
      ),
    );

    const nav = document.querySelector('[data-slot="chat-turn-minimap"]');
    expect(nav).not.toBeNull();
    expect(nav?.className).toContain("right-3");

    fireEvent.click(screen.getByRole("button", { name: "3. Third question" }));
    expect(onJumpToTurn).toHaveBeenCalledWith(4);
  });
});

describe("InlineChatQueue (inline dashed bubbles & concurrency lock)", () => {
  it("renders dashed queued bubbles with direct controls and active-editing highlight", () => {
    const onSendNow = vi.fn();
    const onEdit = vi.fn();
    const onRemove = vi.fn();

    render(
      wrap(
        <InlineChatQueue
          tasks={[
            {
              task_id: "q-1",
              status: "queued",
              created_at: "2026-12-21T00:00:01Z",
              content: "Follow-up one",
            },
            {
              task_id: "q-2",
              status: "queued",
              created_at: "2026-12-21T00:00:02Z",
              content: "Follow-up two",
            },
          ]}
          headStatus="running"
          editingTaskId="q-1"
          onSendNow={onSendNow}
          onEdit={onEdit}
          onRemove={onRemove}
          onClear={vi.fn()}
        />,
      ),
    );

    expect(screen.getByText("Follow-up one")).toBeInTheDocument();
    expect(screen.getByText("Follow-up two")).toBeInTheDocument();
    expect(screen.getByText("Editing in composer...")).toBeInTheDocument();

    const bubbles = document.querySelectorAll('[data-slot="chat-queue-bubble"]');
    expect(bubbles).toHaveLength(2);
    expect(bubbles[0]).toHaveAttribute("data-editing", "true");

    const sendNowButtons = screen.getAllByRole("button", { name: enChat.queue.steer });
    fireEvent.click(sendNowButtons[1]!);
    expect(onSendNow).toHaveBeenCalledWith("q-2");
  });

  it("blocks overlapping same-tick clicks across queue actions with a synchronous lock", async () => {
    let resolveFirst!: () => void;
    const onSendNow = vi.fn(
      () => new Promise<void>((resolve) => { resolveFirst = resolve; }),
    );
    const onRemove = vi.fn();
    const onEdit = vi.fn();

    render(
      wrap(
        <InlineChatQueue
          tasks={[
            {
              task_id: "q-1",
              status: "queued",
              created_at: "2026-12-21T00:00:01Z",
              content: "First",
            },
            {
              task_id: "q-2",
              status: "queued",
              created_at: "2026-12-21T00:00:02Z",
              content: "Second",
            },
          ]}
          headStatus="running"
          onSendNow={onSendNow}
          onEdit={onEdit}
          onRemove={onRemove}
          onClear={vi.fn()}
        />,
      ),
    );

    const sendNowBtn = screen.getAllByRole("button", { name: enChat.queue.steer })[0]!;
    const removeBtn = screen.getAllByRole("button", { name: enChat.queue.remove })[1]!;

    // Fire two overlapping clicks before React re-renders disabled state.
    fireEvent.click(sendNowBtn);
    fireEvent.click(removeBtn);

    expect(onSendNow).toHaveBeenCalledTimes(1);
    expect(onRemove).not.toHaveBeenCalled();

    await act(async () => {
      resolveFirst();
    });
  });

  it("collapses queues longer than 3 items with an expand/collapse toggle and auto-expands edited overflow items", async () => {
    const tasks = [1, 2, 3, 4, 5].map((n) => ({
      task_id: `q-${n}`,
      status: "queued" as const,
      created_at: `2026-12-21T00:00:0${n}Z`,
      content: `Queued item ${n}`,
    }));

    const { rerender } = render(
      wrap(
        <InlineChatQueue
          tasks={tasks}
          headStatus="running"
          onSendNow={vi.fn()}
          onEdit={vi.fn()}
          onRemove={vi.fn()}
          onClear={vi.fn()}
        />,
      ),
    );

    expect(document.querySelectorAll('[data-slot="chat-queue-bubble"]')).toHaveLength(3);
    expect(screen.queryByText("Queued item 4")).toBeNull();
    const toggle = screen.getByRole("button", { name: "Show 2 more" });
    fireEvent.click(toggle);

    expect(document.querySelectorAll('[data-slot="chat-queue-bubble"]')).toHaveLength(5);
    expect(screen.getByText("Queued item 5")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Show fewer" }));
    await waitFor(() =>
      expect(document.querySelectorAll('[data-slot="chat-queue-bubble"]')).toHaveLength(3),
    );

    // Editing an item beyond index 2 automatically expands the queue so it stays visible.
    rerender(
      wrap(
        <InlineChatQueue
          tasks={tasks}
          headStatus="running"
          editingTaskId="q-5"
          onSendNow={vi.fn()}
          onEdit={vi.fn()}
          onRemove={vi.fn()}
          onClear={vi.fn()}
        />,
      ),
    );
    expect(document.querySelectorAll('[data-slot="chat-queue-bubble"]')).toHaveLength(5);
  });
});

describe("ChatThinkingStream (live thinking expansion -> auto-collapse on answer)", () => {
  it("expands live thinking while active, auto-collapses when final answer starts, and preserves manual open", () => {
    resetChatViewMemory();
    const items = [
      { seq: 1, type: "thinking" as const, content: "Inspecting chat pipeline in detail" },
      { seq: 2, type: "tool_use" as const, tool: "read_file", input: { file_path: "a.ts" } },
      { seq: 3, type: "tool_result" as const, tool: "read_file", output: "const x = 1;" },
    ];

    const { rerender } = render(
      wrap(
        <ChatThinkingStream
          sessionId="sess-wl"
          foldKey="task-wl-1"
          items={items}
          isStreaming
          isActivePhase
        />,
      ),
    );

    // Expanded by default during active thinking phase with pixel mark + steps visible.
    expect(document.querySelector('[data-slot="thinking-pixel-mark"]')).not.toBeNull();
    const trigger = screen.getByRole("button", { name: /2 steps/i });
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("Inspecting chat pipeline in detail")).toBeInTheDocument();

    // Auto-collapses the moment final answer starts streaming (`isActivePhase` flips false).
    rerender(
      wrap(
        <ChatThinkingStream
          sessionId="sess-wl"
          foldKey="task-wl-1"
          items={items}
          isStreaming
          isActivePhase={false}
          elapsedMs={12000}
        />,
      ),
    );
    expect(screen.getByText("Worked for 12s")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Worked for 12s/i })).toHaveAttribute("aria-expanded", "false");

    // Explicit user click keeps it open across settle and shows the completion check.
    act(() => {
      fireEvent.click(screen.getByRole("button", { name: /Worked for 12s/i }));
    });
    expect(screen.getByRole("button", { name: /Worked for 12s/i })).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("Finished thinking")).toBeInTheDocument();

    rerender(
      wrap(
        <ChatThinkingStream
          sessionId="sess-wl"
          foldKey="task-wl-1"
          items={items}
          isStreaming={false}
          isActivePhase={false}
          elapsedMs={12000}
        />,
      ),
    );
    expect(screen.getByRole("button", { name: /Worked for 12s/i })).toHaveAttribute("aria-expanded", "true");
  });

  it("auto-expands when defaultExpanded is set (manual stop)", () => {
    resetChatViewMemory();
    render(
      wrap(
        <ChatThinkingStream
          sessionId="sess-stopped"
          foldKey="task-stopped-1"
          items={[
            { seq: 1, type: "tool_use", tool: "Bash", input: { command: "pnpm test" } },
          ]}
          isStreaming={false}
          isActivePhase={false}
          defaultExpanded
          interrupted
        />,
      ),
    );
    expect(screen.getByRole("button", { name: /1 step/i })).toHaveAttribute("aria-expanded", "true");
    // Interrupted runs omit the false "Finished thinking" check row.
    expect(screen.queryByText("Finished thinking")).toBeNull();
  });
});

describe("Optimistic Steer/Queue deduplication (WS before HTTP race)", () => {
  it("suppresses optimistic message once matching new server message arrives via WS while preserving repeated identical sends", () => {
    const baseline = new Set(["m-old"]);
    const opt1 = {
      id: "optimistic:1",
      chat_session_id: "s1",
      role: "user" as const,
      content: "ping",
      task_id: null,
      created_at: "2026-12-21T00:00:01Z",
    };
    const opt2 = {
      id: "optimistic:2",
      chat_session_id: "s1",
      role: "user" as const,
      content: "ping",
      task_id: null,
      created_at: "2026-12-21T00:00:02Z",
    };
    const baselineById = new Map<string, ReadonlySet<string>>([
      ["optimistic:1", baseline],
      ["optimistic:2", baseline],
    ]);

    const merged = mergeOptimisticMessages(
      [
        {
          id: "m-old",
          chat_session_id: "s1",
          role: "user",
          content: "ping",
          task_id: "t-old",
          created_at: "2026-12-21T00:00:00Z",
        },
        {
          id: "m-new-1",
          chat_session_id: "s1",
          role: "user",
          content: "ping",
          task_id: "t-new-1",
          created_at: "2026-12-21T00:00:01Z",
        },
      ],
      [opt1, opt2],
      { baselineById },
    );

    // m-old (baseline) + m-new-1 (matched opt1 1-to-1) + opt2 (still awaiting ack) = 3 total, no duplicate!
    expect(merged.map((m) => m.id)).toEqual(["m-old", "m-new-1", "optimistic:2"]);
  });

  it("suppresses optimistic steer bubble when server WS falls back to a queued task", () => {
    const baseline = new Set<string>();
    const merged = mergeOptimisticMessages(
      [],
      [
        {
          id: "optimistic:steer-1",
          chat_session_id: "s1",
          role: "user",
          content: "change direction",
          task_id: null,
          created_at: "2026-12-21T00:00:01Z",
        },
      ],
      {
        baselineById: new Map([["optimistic:steer-1", baseline]]),
        serverQueuedTasks: [
          {
            task_id: "t-queued-1",
            status: "queued",
            created_at: "2026-12-21T00:00:01Z",
            content: "change direction",
          },
        ],
      },
    );
    expect(merged).toEqual([]);
  });

  it("deduplicates optimistic queued task against newly arrived server queued task 1-to-1", () => {
    const baseline = new Set(["q-existing"]);
    const result = dedupeOptimisticQueuedTasks(
      [
        { task_id: "q-existing", status: "queued", created_at: "2026-12-21T00:00:00Z", content: "follow up" },
        { task_id: "q-new", status: "queued", created_at: "2026-12-21T00:00:01Z", content: "follow up" },
      ],
      [
        { task_id: "optimistic:q1", status: "queued", created_at: "2026-12-21T00:00:01Z", content: "follow up" },
      ],
      new Map([["optimistic:q1", baseline]]),
    );
    expect(result.map((q) => q.task_id)).toEqual(["q-existing", "q-new"]);
  });
});

describe("Sent row identity", () => {
  const message = (id: string, taskId: string | null, content = "ping") => ({
    id,
    chat_session_id: "s1",
    role: "user" as const,
    content,
    task_id: taskId,
    created_at: "2026-12-21T00:00:01Z",
  });
  const attachment = { id: "att-1", filename: "shot.png", content_type: "image/png", url: "/shot.png" } as unknown as Attachment;

  beforeEach(() => resetChatViewMemory());

  it("keeps the attachments of the bubble when the realtime message has none", () => {
    const merged = mergeOptimisticMessages(
      [message("m1", "t1")],
      [{ ...message("optimistic:1", null), attachments: [attachment] }],
      { baselineById: new Map([["optimistic:1", new Set<string>()]]) },
    );
    expect(merged).toHaveLength(1);
    expect(merged[0]).toMatchObject({ id: "m1", attachments: [attachment] });
    expect(sentRowId("m1")).toBe("optimistic:1");
    expect(sentRowId("t1")).toBe("optimistic:1");
  });

  it("does not let a steered message take over the row of the run it joined", () => {
    mergeOptimisticMessages([message("m1", "t-running")], [message("optimistic:1", null)], {
      baselineById: new Map([["optimistic:1", new Set(["t-running"])]]),
    });
    expect(sentRowId("m1")).toBe("optimistic:1");
    expect(sentRowId("t-running")).toBe("t-running");
  });

  it("does not match a second identical send to the first one's message", () => {
    bindSentRow("optimistic:1", ["m1", "t1"]);
    const merged = mergeOptimisticMessages([message("m1", "t1")], [message("optimistic:2", null)], {
      baselineById: new Map([["optimistic:2", new Set<string>()]]),
    });
    expect(merged.map((m) => m.id)).toEqual(["m1", "optimistic:2"]);
  });

  it("lets the send response correct a match made by text", () => {
    bindSentRow("optimistic:1", ["m-other", "t-other"]);
    bindSentRow("optimistic:1", ["m1", "t1"]);
    expect(["m-other", "t-other", "m1", "t1"].map(sentRowId)).toEqual(["m-other", "t-other", "optimistic:1", "optimistic:1"]);
  });
});

describe("Alt+ArrowUp combined with active composer draft and inline queue edit", () => {
  it("opens inline edit while keeping main composer draft and preserves unsaved edits across repeated Alt+ArrowUp", async () => {
    const onUpdate = vi.fn<(taskId: string, content: string) => Promise<boolean>>().mockResolvedValue(true);

    function CombinedHarness() {
      const stageRef = useRef<HTMLDivElement>(null);
      const composerRef = useRef<HTMLTextAreaElement>(null);
      const [composerDraft, setComposerDraft] = useState("Active composer draft");
      const [inlineEditRequest, setInlineEditRequest] = useState<{
        taskId: string;
        nonce: number;
      } | null>(null);
      const tasks = [
        { task_id: "q1", status: "queued", created_at: "2026-12-21T00:00:01Z", content: "First queued" },
        { task_id: "q2", status: "queued", created_at: "2026-12-21T00:00:02Z", content: "Second queued" },
      ];
      const inputRef = useRef<ChatInputHandle | null>({
        hasDraft: () => composerDraft.trim().length > 0,
        focus: () => composerRef.current?.focus(),
        quote: vi.fn(),
        focusAndInsertText: vi.fn(),
        uploadFiles: vi.fn(),
        containsNode: (node) => Boolean(composerRef.current?.contains(node)),
      });
      inputRef.current!.hasDraft = () => composerDraft.trim().length > 0;

      useChatFocusRedirect({
        active: true,
        canType: true,
        allowBodyTarget: true,
        containerRef: stageRef,
        inputRef,
        canStop: true,
        onStop: vi.fn(),
        onEditLatestQueued: () =>
          setInlineEditRequest((prev) => ({
            taskId: "q2",
            nonce: (prev?.nonce ?? 0) + 1,
          })),
      });

      return (
        <div ref={stageRef}>
          <InlineChatQueue
            headStatus="running"
            tasks={tasks}
            inlineEditRequest={inlineEditRequest}
            onSendNow={vi.fn()}
            onEdit={vi.fn()}
            onUpdate={onUpdate}
            onRemove={vi.fn()}
            onClear={vi.fn()}
          />
          <textarea
            ref={composerRef}
            aria-label="Main composer"
            value={composerDraft}
            onChange={(e) => setComposerDraft(e.target.value)}
          />
        </div>
      );
    }

    render(wrap(<CombinedHarness />));

    const composer = screen.getByRole("textbox", { name: "Main composer" });
    expect(composer).toHaveValue("Active composer draft");

    // 1. Pressing Alt+ArrowUp while main composer has a draft opens inline editor on q2.
    composer.focus();
    fireEvent.keyDown(composer, { key: "ArrowUp", altKey: true });

    const inlineEditor = await screen.findByRole("textbox", { name: enChat.queue.edit });
    expect(inlineEditor).toHaveValue("Second queued");
    expect(composer).toHaveValue("Active composer draft");

    // 2. Edit inline text and press Alt+ArrowUp inside the inline editor -> unsaved edit stays intact.
    fireEvent.change(inlineEditor, { target: { value: "WIP edited text" } });
    fireEvent.keyDown(inlineEditor, { key: "ArrowUp", altKey: true });
    expect(inlineEditor).toHaveValue("WIP edited text");

    // 3. Focus back to composer and press Alt+ArrowUp again -> does not reset or discard WIP edit.
    composer.focus();
    fireEvent.keyDown(composer, { key: "ArrowUp", altKey: true });
    expect(screen.getByRole("textbox", { name: enChat.queue.edit })).toHaveValue("WIP edited text");
    expect(screen.getByRole("textbox", { name: enChat.queue.edit })).toHaveFocus();
    expect(composer).toHaveValue("Active composer draft");
  });
});

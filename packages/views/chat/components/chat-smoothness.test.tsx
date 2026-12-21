import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import enChat from "../../locales/en/chat.json";
import enAgents from "../../locales/en/agents.json";
import { ChatTurnMinimap } from "./chat-turn-minimap";
import { InlineChatQueue } from "./chat-inline-queue";
import { ChatWorkLog } from "./chat-worklog";
import { resetChatViewMemory } from "./chat-view-memory";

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

describe("InlineChatQueue (U2 inline dashed bubbles)", () => {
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
});

describe("ChatWorkLog (U4 / A4 temporal WorkLog + Thin Arc Spinner)", () => {
  it("renders unbranded Thin Arc Spinner while streaming and preserves user-expanded fold across settle", () => {
    resetChatViewMemory();
    const items = [
      { seq: 1, type: "thinking" as const, content: "Inspecting chat pipeline" },
      { seq: 2, type: "tool_use" as const, tool: "read_file", input: { file_path: "a.ts" } },
      { seq: 3, type: "tool_result" as const, tool: "read_file", output: "const x = 1;" },
    ];

    const { rerender } = render(
      wrap(
        <ChatWorkLog
          sessionId="sess-wl"
          foldKey="task-wl-1"
          items={items}
          isStreaming
        />,
      ),
    );

    expect(document.querySelector('[data-slot="thinking-spinner"]')).not.toBeNull();
    const trigger = screen.getByRole("button");
    expect(trigger).toHaveAttribute("aria-expanded", "false");

    act(() => {
      fireEvent.click(trigger);
    });
    expect(trigger).toHaveAttribute("aria-expanded", "true");

    rerender(
      wrap(
        <ChatWorkLog
          sessionId="sess-wl"
          foldKey="task-wl-1"
          items={items}
          isStreaming={false}
          elapsedMs={12000}
        />,
      ),
    );
    expect(document.querySelector('[data-slot="thinking-spinner"]')).toBeNull();
    expect(screen.getByText("Worked 12s · 2 steps")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /2 steps/i })).toHaveAttribute("aria-expanded", "true");
  });

  it("auto-expands when defaultExpanded is set (manual stop)", () => {
    resetChatViewMemory();
    render(
      wrap(
        <ChatWorkLog
          sessionId="sess-stopped"
          foldKey="task-stopped-1"
          items={[
            { seq: 1, type: "tool_use", tool: "Bash", input: { command: "pnpm test" } },
          ]}
          isStreaming={false}
          defaultExpanded
        />,
      ),
    );
    expect(screen.getByRole("button", { name: /1 step/i })).toHaveAttribute("aria-expanded", "true");
  });
});

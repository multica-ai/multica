import { describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactElement } from "react";
import { chatKeys } from "@multica/core/chat/queries";
import type { ChatMessage, TaskMessagePayload } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";

// Telepathy in a chat turn's own steps: a send or a wait made with the
// daemon's tool or the CLI renders as a Telepathy step, not a tool call, and a
// marker line in the agent's text renders as a chip.

vi.mock("./chat-virtual-list", () => ({
  ChatVirtualList: ({
    data,
    itemContent,
    footer,
    following,
  }: {
    data: { key: string }[];
    itemContent: (i: number, item: unknown) => ReactElement;
    footer: ReactElement;
    following: boolean;
  }) => {
    return (
      <div data-follow-at-bottom={String(following)}>
        {data.map((item, i) => (
          <div key={item.key} data-row-key={item.key}>
            {itemContent(i, item)}
          </div>
        ))}
        {footer}
      </div>
    );
  },
}));

import { ChatMessageList } from "./chat-message-list";

const TASK_ID = "6af44cbe-80ab-4dfe-b07d-bd3cfd588f4d";

function taskMsg(seq: number, type: TaskMessagePayload["type"], extra: Partial<TaskMessagePayload> = {}): TaskMessagePayload {
  return { task_id: TASK_ID, seq, type, ...extra } as TaskMessagePayload;
}

function renderLive(messages: TaskMessagePayload[], persisted: ChatMessage[] = []) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(chatKeys.taskMessages(TASK_ID), messages);
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <ChatMessageList
        messages={persisted}
        pendingTask={persisted.length ? null : { task_id: TASK_ID, status: "running" }}
        availability="online"
      />
    </QueryClientProvider>,
  );
}

describe("ChatMessageList — Telepathy steps", () => {
  it("draws the daemon tool's send as a Telepathy step, live, with its kind and message", async () => {
    renderLive([
      taskMsg(0, "tool_use", { tool: "Bash", input: { command: "go test ./..." } }),
      taskMsg(1, "tool_result", { tool: "Bash", output: "ok" }),
      taskMsg(2, "tool_use", {
        tool: "mcp__multica-telepathy__telepathy_send",
        input: { message: "Which staging account?" },
      }),
    ]);
    const step = await screen.findByTestId("telepathy-step");
    // The live header names the stage as Telepathy, not the raw tool.
    expect(screen.getByRole("button", { name: /^Sending a Telepathy message, / })).toBeTruthy();
    expect(document.body.textContent).not.toContain("mcp__multica-telepathy__telepathy_send");
    expect(step.getAttribute("data-telepathy-kind")).toBe("ask");
    expect(step.textContent).toContain("Telepathy · live run");
    expect(step.textContent).toContain("Question");
    expect(step.textContent).toContain("Which staging account?");
    // The ordinary command stays an ordinary step.
    expect(screen.getByText("go test ./...")).toBeTruthy();
    // The call stays one click away.
    fireEvent.click(step.closest("button")!);
    expect(document.querySelector('[data-slot="thinking-step-detail"]')?.textContent).toContain("Which staging account?");
  });

  it("draws a CLI share and a wait, and says the wait holds for the reply", async () => {
    renderLive([
      taskMsg(0, "tool_use", { tool: "Bash", input: { command: "multica telepathy send --kind share 'Build is green'" } }),
      taskMsg(1, "tool_result", { tool: "Bash", output: "Shared (id tp-1)." }),
      taskMsg(2, "tool_use", { tool: "mcp__multica-telepathy__telepathy_wait", input: { id: "tp-1" } }),
    ]);
    const steps = await screen.findAllByTestId("telepathy-step");
    expect(screen.getByRole("button", { name: /^Waiting for your reply, / })).toBeTruthy();
    expect(steps.map((s) => s.getAttribute("data-telepathy-action"))).toEqual(["send", "wait"]);
    expect(steps[0]!.textContent).toContain("FYI");
    expect(steps[0]!.textContent).toContain("Build is green");
    expect(steps[1]!.textContent).toContain("Waiting for the reply");
  });

  it("draws marker lines in the agent's answer as chips", async () => {
    renderLive([
      taskMsg(0, "tool_use", { tool: "Bash", input: { command: "ls" } }),
      taskMsg(1, "tool_result", { tool: "Bash", output: "a b" }),
      taskMsg(2, "text", { content: "Found two files.\n⟪telepathy:share⟫ Both look stale.\nDone." }),
    ]);
    const chip = await screen.findByTestId("telepathy-marker-chip");
    expect(chip.getAttribute("data-telepathy-kind")).toBe("share");
    expect(chip.textContent).toContain("Both look stale.");
    expect(screen.getByText("Found two files.")).toBeTruthy();
    expect(document.body.textContent).not.toContain("⟪telepathy:share⟫");
  });

  it("draws marker lines in a settled answer without a transcript", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ChatMessageList
          messages={[
            {
              id: "m-1",
              chat_session_id: "s-1",
              role: "assistant",
              content: "All set.\n\n<<telepathy>> Can I merge it?",
              task_id: null,
              created_at: "2026-12-18T10:00:00Z",
            },
          ]}
          pendingTask={null}
          availability="online"
        />
      </QueryClientProvider>,
    );
    const chip = await screen.findByTestId("telepathy-marker-chip");
    expect(chip.getAttribute("data-telepathy-kind")).toBe("ask");
    expect(chip.textContent).toContain("Can I merge it?");
  });
});

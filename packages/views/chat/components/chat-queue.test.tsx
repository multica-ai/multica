import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import { describe, expect, it, vi } from "vitest";
import enChat from "../../locales/en/chat.json";
import { InlineChatQueue } from "./chat-inline-queue";

const TEST_RESOURCES = { en: { chat: enChat } };

function renderQueue(headStatus = "running", sendNowDisabled = false, firstContent = "First follow-up", nativeSteer = false) {
  const callbacks = {
    onSendNow: vi.fn<(taskId: string) => Promise<void>>().mockResolvedValue(),
    onEdit: vi.fn<(taskId: string) => Promise<void>>().mockResolvedValue(),
    onRemove: vi.fn<(taskId: string) => Promise<void>>().mockResolvedValue(),
    onClear: vi.fn<() => Promise<void>>().mockResolvedValue(),
  };
  const view = render(
    <TooltipProvider>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <InlineChatQueue
          headStatus={headStatus}
          nativeSteer={nativeSteer}
          sendNowDisabled={sendNowDisabled}
          tasks={[
            {
              task_id: "task-2",
              status: "queued",
              content: firstContent,
              created_at: "2026-07-01T00:01:00Z",
            },
            {
              task_id: "task-3",
              status: "queued",
              content: "",
              created_at: "2026-07-01T00:02:00Z",
            },
          ]}
          {...callbacks}
        />
      </I18nProvider>
    </TooltipProvider>,
  );
  return { ...callbacks, container: view.container };
}

describe("InlineChatQueue", () => {
  it("renders inline dashed queued bubbles with direct controls and clear-all for 2+ items", () => {
    const { container } = renderQueue();

    expect(screen.getByRole("region", { name: "2 queued messages" })).toBeInTheDocument();
    expect(screen.getByText("First follow-up")).toBeInTheDocument();
    expect(screen.getByText("Queued message")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Send now (stops current reply)" })).toHaveLength(2);
    expect(screen.getAllByRole("button", { name: "Edit queued message" })).toHaveLength(2);
    expect(screen.getAllByRole("button", { name: "Remove queued message" })).toHaveLength(2);
    expect(screen.getByRole("button", { name: "Clear all" })).toBeInTheDocument();
    expect(container.querySelectorAll('[data-slot="chat-queue-bubble"]')).toHaveLength(2);
  });

  it.each([
    ["!file[report\\[1\\].pdf](/uploads/report.pdf)", "report[1].pdf"],
    ["![scan.png](/uploads/scan.png)\n!file[notes.txt](/uploads/notes.txt)", "scan.png notes.txt"],
    ["![](/uploads/scan.png)", enChat.queue.attachment],
    ["See !file[notes.txt](/uploads/notes.txt)", "See notes.txt"],
  ])("previews queued attachment content %s", async (content, preview) => {
    renderQueue("running", false, content);
    await waitFor(() => expect(screen.getByText(preview)).toBeVisible());
    expect(screen.getAllByRole("button", { name: enChat.queue.steer })[0]).toBeEnabled();
  });

  it("accepts one click while the native turn is starting and displays the wait", async () => {
    const { onSendNow } = renderQueue("waiting_remote_turn", false, undefined, true);
    let finish!: () => void;
    onSendNow.mockImplementationOnce(() => new Promise<void>((resolve) => { finish = resolve; }));
    fireEvent.click(screen.getAllByRole("button", { name: enChat.queue.native_steer })[0]!);
    expect(screen.getByRole("button", { name: enChat.queue.waiting_to_steer })).toBeDisabled();
    expect(onSendNow).toHaveBeenCalledExactlyOnceWith("task-2");
    finish();
    await waitFor(() => expect(screen.queryByText(enChat.queue.waiting_to_steer)).not.toBeInTheDocument());
  });

  it("runs steer, edit, remove, and clear actions against the selected queue state", async () => {
    const actions = renderQueue();

    fireEvent.click(screen.getAllByRole("button", { name: "Send now (stops current reply)" })[1]!);
    await waitFor(() => expect(actions.onSendNow).toHaveBeenCalledWith("task-3"));

    fireEvent.click(screen.getAllByRole("button", { name: "Edit queued message" })[0]!);
    await waitFor(() => expect(actions.onEdit).toHaveBeenCalledWith("task-2"));

    fireEvent.click(screen.getAllByRole("button", { name: "Remove queued message" })[1]!);
    await waitFor(() => expect(actions.onRemove).toHaveBeenCalledWith("task-3"));

    fireEvent.click(screen.getByRole("button", { name: "Clear all" }));
    await waitFor(() => expect(actions.onClear).toHaveBeenCalledTimes(1));
  });

  it("disables send-now until the current positional head is claimable", () => {
    const actions = renderQueue("queued");

    const buttons = screen.getAllByRole("button", {
      name: "Available after the current reply starts",
    });
    expect(buttons).toHaveLength(2);
    for (const button of buttons) expect(button).toBeDisabled();
    expect(actions.onSendNow).not.toHaveBeenCalled();
  });

  it("blocks duplicate actions while one is pending", async () => {
    let finishClear: (() => void) | undefined;
    const actions = renderQueue();
    actions.onClear.mockReturnValue(new Promise<void>((resolve) => {
      finishClear = resolve;
    }));

    fireEvent.click(screen.getByRole("button", { name: "Clear all" }));
    await waitFor(() => {
      for (const button of screen.getAllByRole("button")) {
        expect(button).toBeDisabled();
      }
    });

    finishClear?.();
    await waitFor(() => {
      for (const button of screen.getAllByRole("button")) {
        expect(button).toBeEnabled();
      }
    });
    expect(actions.onClear).toHaveBeenCalledTimes(1);
  });
});

// MUL-6380: steering a queued message dispatches it now, so it has to clear the
// same invoke gate as a fresh send. When the caller has lost permission to run
// the agent, a live-looking Steer button just walks them into a 403.
describe("InlineChatQueue send-now gating", () => {
  it("blocks Steer when the caller may no longer invoke the agent", async () => {
    const { onSendNow } = renderQueue("running", true);

    // The label must state the real reason: "wait for the reply to start" would
    // send the user waiting for something waiting cannot fix.
    const steer = screen.getAllByRole("button", {
      name: "You no longer have permission to run this agent",
    })[0]!;
    expect(steer).toBeDisabled();
    fireEvent.click(steer);
    await waitFor(() => expect(onSendNow).not.toHaveBeenCalled());
  });

  it("leaves Steer available when the head task is dispatchable and permitted", () => {
    renderQueue("running", false);

    expect(screen.getAllByRole("button", { name: "Send now (stops current reply)" })[0]!).not.toBeDisabled();
  });
});

describe("InlineChatQueue reorder and in-place edit", () => {
  it("renders move-up and move-down controls with boundary disabled states and invokes onMove", async () => {
    const onMove = vi.fn<(taskId: string, direction: "up" | "down") => Promise<void>>().mockResolvedValue();
    render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <InlineChatQueue
            headStatus="running"
            tasks={[
              { task_id: "q1", status: "queued", content: "One", created_at: "2026-07-01T00:01:00Z" },
              { task_id: "q2", status: "queued", content: "Two", created_at: "2026-07-01T00:02:00Z" },
              { task_id: "q3", status: "queued", content: "Three", created_at: "2026-07-01T00:03:00Z" },
            ]}
            onSendNow={vi.fn()}
            onEdit={vi.fn()}
            onMove={onMove}
            onRemove={vi.fn()}
            onClear={vi.fn()}
          />
        </I18nProvider>
      </TooltipProvider>,
    );

    const upButtons = screen.getAllByRole("button", { name: "Move up" });
    const downButtons = screen.getAllByRole("button", { name: "Move down" });
    expect(upButtons).toHaveLength(3);
    expect(downButtons).toHaveLength(3);
    expect(upButtons[0]).toBeDisabled();
    expect(upButtons[1]).toBeEnabled();
    expect(downButtons[1]).toBeEnabled();
    expect(downButtons[2]).toBeDisabled();

    fireEvent.click(upButtons[1]!);
    await waitFor(() => expect(onMove).toHaveBeenCalledWith("q2", "up"));

    fireEvent.click(downButtons[0]!);
    await waitFor(() => expect(onMove).toHaveBeenCalledWith("q1", "down"));
  });

  it("edits a queued message in place with Save/Enter and Cancel/Escape without touching legacy onEdit", async () => {
    const onEdit = vi.fn();
    const onUpdate = vi.fn<(taskId: string, content: string) => Promise<boolean>>().mockResolvedValue(true);
    const parentKeyDown = vi.fn();

    render(
      <div onKeyDown={parentKeyDown}>
        <TooltipProvider>
          <I18nProvider locale="en" resources={TEST_RESOURCES}>
            <InlineChatQueue
              headStatus="running"
              tasks={[
                { task_id: "q1", status: "queued", content: "Original follow-up", created_at: "2026-07-01T00:01:00Z" },
              ]}
              onSendNow={vi.fn()}
              onEdit={onEdit}
              onUpdate={onUpdate}
              onRemove={vi.fn()}
              onClear={vi.fn()}
            />
          </I18nProvider>
        </TooltipProvider>
      </div>,
    );

    // Open in-place editor and cancel via Escape: zero network calls, Escape does not bubble to single-Esc Stop.
    fireEvent.click(screen.getByRole("button", { name: "Edit queued message" }));
    const editor = screen.getByRole("textbox", { name: "Edit queued message" });
    expect(editor).toHaveValue("Original follow-up");
    fireEvent.change(editor, { target: { value: "Unsaved draft" } });
    fireEvent.keyDown(editor, { key: "Escape" });

    expect(screen.queryByRole("textbox", { name: "Edit queued message" })).not.toBeInTheDocument();
    expect(onUpdate).not.toHaveBeenCalled();
    expect(onEdit).not.toHaveBeenCalled();
    expect(parentKeyDown).not.toHaveBeenCalled();

    // Open again, edit, and save via Enter.
    fireEvent.click(screen.getByRole("button", { name: "Edit queued message" }));
    const editor2 = screen.getByRole("textbox", { name: "Edit queued message" });
    fireEvent.change(editor2, { target: { value: "Revised follow-up" } });
    fireEvent.keyDown(editor2, { key: "Enter" });

    await waitFor(() => expect(onUpdate).toHaveBeenCalledWith("q1", "Revised follow-up"));
    await waitFor(() =>
      expect(screen.queryByRole("textbox", { name: "Edit queued message" })).not.toBeInTheDocument(),
    );
    expect(onEdit).not.toHaveBeenCalled();
  });

  it("opens in-place editing on overflow items via inlineEditRequest", async () => {
    const onUpdate = vi.fn<(taskId: string, content: string) => Promise<boolean>>().mockResolvedValue(true);
    render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <InlineChatQueue
            headStatus="running"
            inlineEditRequest={{ taskId: "q4", nonce: 1 }}
            tasks={[
              { task_id: "q1", status: "queued", content: "One", created_at: "2026-07-01T00:01:00Z" },
              { task_id: "q2", status: "queued", content: "Two", created_at: "2026-07-01T00:02:00Z" },
              { task_id: "q3", status: "queued", content: "Three", created_at: "2026-07-01T00:03:00Z" },
              { task_id: "q4", status: "queued", content: "Fourth overflow", created_at: "2026-07-01T00:04:00Z" },
            ]}
            onSendNow={vi.fn()}
            onEdit={vi.fn()}
            onUpdate={onUpdate}
            onRemove={vi.fn()}
            onClear={vi.fn()}
          />
        </I18nProvider>
      </TooltipProvider>,
    );

    await waitFor(() => {
      expect(screen.getByRole("textbox", { name: "Edit queued message" })).toHaveValue("Fourth overflow");
    });
  });

  it("does not reset unsaved inline edits or switch tasks on repeated Alt+ArrowUp / inlineEditRequest", async () => {
    const onUpdate = vi.fn<(taskId: string, content: string) => Promise<boolean>>().mockResolvedValue(true);
    const tasks = [
      { task_id: "q1", status: "queued", content: "First queued", created_at: "2026-07-01T00:01:00Z" },
      { task_id: "q2", status: "queued", content: "Second queued", created_at: "2026-07-01T00:02:00Z" },
    ];
    const parentKeyDown = vi.fn();

    const { rerender } = render(
      <div onKeyDown={parentKeyDown}>
        <TooltipProvider>
          <I18nProvider locale="en" resources={TEST_RESOURCES}>
            <InlineChatQueue
              headStatus="running"
              inlineEditRequest={{ taskId: "q2", nonce: 1 }}
              tasks={tasks}
              onSendNow={vi.fn()}
              onEdit={vi.fn()}
              onUpdate={onUpdate}
              onRemove={vi.fn()}
              onClear={vi.fn()}
            />
          </I18nProvider>
        </TooltipProvider>
      </div>,
    );

    const editor = await screen.findByRole("textbox", { name: "Edit queued message" });
    expect(editor).toHaveValue("Second queued");

    // User modifies text inside the inline editor.
    fireEvent.change(editor, { target: { value: "Unsaved inline edits" } });
    expect(editor).toHaveValue("Unsaved inline edits");

    // Pressing Alt+ArrowUp inside the editor stops propagation and keeps edits intact.
    fireEvent.keyDown(editor, { key: "ArrowUp", altKey: true });
    expect(parentKeyDown).not.toHaveBeenCalled();
    expect(editor).toHaveValue("Unsaved inline edits");

    // Even if a repeated inlineEditRequest arrives (e.g. Alt+ArrowUp pressed outside
    // targeting the same or another queued task), unsaved edits are preserved and
    // focus stays on the open editor without switching items.
    rerender(
      <div onKeyDown={parentKeyDown}>
        <TooltipProvider>
          <I18nProvider locale="en" resources={TEST_RESOURCES}>
            <InlineChatQueue
              headStatus="running"
              inlineEditRequest={{ taskId: "q1", nonce: 2 }}
              tasks={tasks}
              onSendNow={vi.fn()}
              onEdit={vi.fn()}
              onUpdate={onUpdate}
              onRemove={vi.fn()}
              onClear={vi.fn()}
            />
          </I18nProvider>
        </TooltipProvider>
      </div>,
    );

    expect(screen.getByRole("textbox", { name: "Edit queued message" })).toHaveValue("Unsaved inline edits");
    expect(screen.getByRole("textbox", { name: "Edit queued message" })).toHaveFocus();

    // After cancelling, a subsequent inlineEditRequest opens normally again.
    fireEvent.keyDown(screen.getByRole("textbox", { name: "Edit queued message" }), { key: "Escape" });
    expect(screen.queryByRole("textbox", { name: "Edit queued message" })).not.toBeInTheDocument();

    rerender(
      <div onKeyDown={parentKeyDown}>
        <TooltipProvider>
          <I18nProvider locale="en" resources={TEST_RESOURCES}>
            <InlineChatQueue
              headStatus="running"
              inlineEditRequest={{ taskId: "q1", nonce: 3 }}
              tasks={tasks}
              onSendNow={vi.fn()}
              onEdit={vi.fn()}
              onUpdate={onUpdate}
              onRemove={vi.fn()}
              onClear={vi.fn()}
            />
          </I18nProvider>
        </TooltipProvider>
      </div>,
    );

    await waitFor(() => {
      expect(screen.getByRole("textbox", { name: "Edit queued message" })).toHaveValue("First queued");
    });
  });
});

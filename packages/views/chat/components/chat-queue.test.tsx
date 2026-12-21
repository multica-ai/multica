import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import { describe, expect, it, vi } from "vitest";
import enChat from "../../locales/en/chat.json";
import { InlineChatQueue } from "./chat-inline-queue";

const TEST_RESOURCES = { en: { chat: enChat } };

function renderQueue(headStatus = "running", sendNowDisabled = false) {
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
          sendNowDisabled={sendNowDisabled}
          tasks={[
            {
              task_id: "task-2",
              status: "queued",
              content: "First follow-up",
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

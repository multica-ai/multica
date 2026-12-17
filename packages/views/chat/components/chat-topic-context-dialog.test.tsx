import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import type { ChatSession } from "@multica/core/types";
import enChat from "../../locales/en/chat.json";

const mutateAsync = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/chat/mutations", () => ({
  useSetChatSessionTopicContextBudget: () => ({ mutateAsync, isPending: false }),
}));

import { ChatTopicContextDialog, parseTopicContextBudget } from "./chat-topic-context-dialog";

const TEST_RESOURCES = { en: { chat: enChat } };
const C = enChat.topics.context;

function session(overrides: Partial<ChatSession> = {}): ChatSession {
  return {
    id: "session-1",
    workspace_id: "ws-1",
    agent_id: "agent-1",
    creator_id: "user-1",
    title: "Release work",
    status: "active",
    has_unread: false,
    unread_count: 0,
    created_at: new Date(0).toISOString(),
    updated_at: new Date(0).toISOString(),
    topic_context_budget: null,
    ...overrides,
  };
}

function renderDialog(chat: ChatSession) {
  const onOpenChange = vi.fn();
  render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <ChatTopicContextDialog open onOpenChange={onOpenChange} session={chat} />
    </I18nProvider>,
  );
  return { onOpenChange };
}

const budgetInput = () => screen.getByRole("textbox", { name: C.budget_label });
const restartSwitch = () => screen.getByRole("switch", { name: C.restart_label });
const saveButton = () => screen.getByRole("button", { name: C.save });

beforeEach(() => {
  mutateAsync.mockReset();
  mutateAsync.mockResolvedValue(session());
});

describe("parseTopicContextBudget", () => {
  it("accepts whole numbers in range, with or without digit grouping", () => {
    expect(parseTopicContextBudget("100,000")).toBe(100_000);
    expect(parseTopicContextBudget("5 000")).toBe(5000);
    expect(parseTopicContextBudget("1")).toBe(1);
    expect(parseTopicContextBudget("2147483647")).toBe(2_147_483_647);
    expect(parseTopicContextBudget("100.000", "de")).toBe(100_000);
  });

  it("refuses zero, negatives, fractions, text and values past the maximum", () => {
    for (const text of ["", "0", "-5", "12.5", "1.5e3", "12a", "2147483648"]) {
      expect(parseTopicContextBudget(text), text).toBeNull();
    }
  });
});

describe("ChatTopicContextDialog", () => {
  it("starts from the default budget and offers no reset for a chat without its own value", () => {
    renderDialog(session());
    expect(restartSwitch()).toBeChecked();
    expect(budgetInput()).toHaveValue("100,000");
    expect(screen.getByText(C.help)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: C.use_default })).not.toBeInTheDocument();
  });

  it("saves the typed number and closes", async () => {
    const { onOpenChange } = renderDialog(session());
    fireEvent.change(budgetInput(), { target: { value: "50000" } });
    await act(async () => {
      fireEvent.click(saveButton());
    });
    expect(mutateAsync).toHaveBeenCalledWith({ sessionId: "session-1", budget: 50_000 });
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("submits on Enter from the number field", async () => {
    renderDialog(session({ topic_context_budget: 20_000 }));
    expect(budgetInput()).toHaveValue("20,000");
    await act(async () => {
      fireEvent.submit(budgetInput().closest("form")!);
    });
    expect(mutateAsync).toHaveBeenCalledWith({ sessionId: "session-1", budget: 20_000 });
  });

  it("sends 0 when topics should never start fresh", async () => {
    renderDialog(session());
    fireEvent.click(restartSwitch());
    expect(restartSwitch()).not.toBeChecked();
    expect(budgetInput()).toBeDisabled();
    await act(async () => {
      fireEvent.click(saveButton());
    });
    expect(mutateAsync).toHaveBeenCalledWith({ sessionId: "session-1", budget: 0 });
  });

  it("shows a chat that never restarts with the switch off", () => {
    renderDialog(session({ topic_context_budget: 0 }));
    expect(restartSwitch()).not.toBeChecked();
    expect(budgetInput()).toHaveValue("100,000");
  });

  it("returns to the default with null", async () => {
    renderDialog(session({ topic_context_budget: 20_000 }));
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: C.use_default }));
    });
    expect(mutateAsync).toHaveBeenCalledWith({ sessionId: "session-1", budget: null });
  });

  it("blocks Save on input that is not a whole number in range", async () => {
    renderDialog(session());
    for (const value of ["0", "12.5", "abc", "2147483648"]) {
      fireEvent.change(budgetInput(), { target: { value } });
      expect(saveButton(), value).toBeDisabled();
      expect(budgetInput()).toHaveAttribute("aria-invalid", "true");
    }
    expect(screen.getByText("Enter a whole number from 1 to 2,147,483,647.")).toBeInTheDocument();
    await act(async () => {
      fireEvent.submit(budgetInput().closest("form")!);
    });
    expect(mutateAsync).not.toHaveBeenCalled();
  });

  it("shows the server's error inline and stays open", async () => {
    mutateAsync.mockRejectedValue(new Error("topic_context_budget is not available"));
    const { onOpenChange } = renderDialog(session());
    await act(async () => {
      fireEvent.click(saveButton());
    });
    expect(screen.getByText("topic_context_budget is not available")).toBeInTheDocument();
    expect(onOpenChange).not.toHaveBeenCalledWith(false);
  });

  it("closes on Cancel without saving", () => {
    const { onOpenChange } = renderDialog(session());
    fireEvent.click(screen.getByRole("button", { name: C.cancel }));
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(mutateAsync).not.toHaveBeenCalled();
  });
});

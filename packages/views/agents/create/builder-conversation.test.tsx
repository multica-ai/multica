// @vitest-environment jsdom
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import { I18nProvider } from "@multica/core/i18n/react";
import type { ChatMessage } from "@multica/core/types";
import enAgents from "../../locales/en/agents.json";
import enChat from "../../locales/en/chat.json";
import enModals from "../../locales/en/modals.json";
import { BuilderConversation } from "./builder-conversation";

vi.mock("../../chat/components/chat-virtual-list", () => ({
  ChatVirtualList: ({
    data,
    itemContent,
  }: {
    data: { key: string }[];
    itemContent: (index: number, item: unknown) => React.ReactNode;
  }) => (
    <div>
      {data.map((item, idx) => (
        <div key={item.key}>{itemContent(idx, item)}</div>
      ))}
    </div>
  ),
}));

vi.mock("../../chat/components/chat-input", () => ({
  ChatInput: () => <div data-testid="builder-chat-input" />,
}));

const RESOURCES = { en: { agents: enAgents, chat: enChat, modals: enModals } };

const FAILED_MESSAGES: ChatMessage[] = [
  {
    id: "u-1",
    chat_session_id: "s-builder",
    role: "user",
    content: "Build a release triage agent",
    task_id: "t-1",
    created_at: "2026-12-22T00:00:00Z",
  },
  {
    id: "a-1",
    chat_session_id: "s-builder",
    role: "assistant",
    content: "stream disconnected",
    task_id: "t-1",
    failure_reason: "agent_error.provider_network",
    created_at: "2026-12-22T00:00:05Z",
  },
];

function renderBuilder(overrides: Partial<Parameters<typeof BuilderConversation>[0]> = {}) {
  const onSend = vi.fn().mockResolvedValue(true);
  const view = render(
    <TooltipProvider>
      <I18nProvider locale="en" resources={RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <BuilderConversation
            sessionId="s-builder"
            messages={FAILED_MESSAGES}
            loading={false}
            pendingTask={undefined}
            runtimeOnline={true}
            onSend={onSend}
            onStop={vi.fn()}
            restoreDraftRequest={null}
            onRestoreDraftApplied={vi.fn()}
            error={null}
            {...overrides}
          />
        </QueryClientProvider>
      </I18nProvider>
    </TooltipProvider>,
  );
  return { onSend, ...view };
}

describe("BuilderConversation failure recovery (MUL-11898)", () => {
  it("retries a failed turn via onSend when runtime is online and idle", () => {
    const { onSend } = renderBuilder();
    const retryBtn = screen.getByRole("button", { name: enChat.message_list.retry_action });
    fireEvent.click(retryBtn);
    expect(onSend).toHaveBeenCalledTimes(1);
    expect(onSend).toHaveBeenCalledWith("Build a release triage agent");
  });

  it("hides Retry while runtime is offline or another turn is pending", () => {
    renderBuilder({ runtimeOnline: false });
    expect(screen.queryByRole("button", { name: enChat.message_list.retry_action })).toBeNull();

    renderBuilder({
      runtimeOnline: true,
      pendingTask: { task_id: "t-running", status: "running" },
    });
    expect(screen.queryByRole("button", { name: enChat.message_list.retry_action })).toBeNull();
  });
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";

const h = vi.hoisted(() => ({
  push: vi.fn(),
  requestComposerFocus: vi.fn(),
  activeSessionId: null as string | null,
}));

vi.mock("@multica/core/chat", () => ({
  useChatStore: (selector: (state: unknown) => unknown) =>
    selector({ activeSessionId: h.activeSessionId, requestComposerFocus: h.requestComposerFocus }),
}));
vi.mock("@multica/core/chat/mutations", () => ({
  useSetChatSessionArchived: () => ({ mutate: vi.fn() }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-test" }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ chat: () => "/acme/chat" }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ push: h.push }),
}));
vi.mock("../../chat/components/chat-thread-list", () => ({
  ChatThreadList: ({
    onSelectSession,
  }: {
    onSelectSession: (session: { id: string; agent_id: string }) => void;
  }) => (
    <button type="button" onClick={() => onSelectSession({ id: "session-7", agent_id: "agent-1" })}>
      open-thread
    </button>
  ),
}));

import { chatSessionsOptions } from "@multica/core/chat/queries";
import { configureShortcutPlatform } from "@multica/core/shortcuts";
import { ChatPeek } from "./list-space-peeks";

beforeEach(() => {
  vi.clearAllMocks();
  h.activeSessionId = null;
});

afterEach(() => {
  configureShortcutPlatform(null);
});

function renderPeek(sessions: unknown[] = []) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, enabled: false } } });
  qc.setQueryData(chatSessionsOptions("ws-test").queryKey, sessions as never);
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <ChatPeek />
    </QueryClientProvider>,
  );
}

describe("ChatPeek", () => {
  it("opens the picked chat in Chat and asks the page to focus its compose box", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, enabled: false } } });
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ChatPeek />
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "open-thread" }));

    expect(h.requestComposerFocus).toHaveBeenCalledWith("session-7", "page");
    expect(h.push).toHaveBeenCalledWith("/acme/chat?session=session-7");
    expect(h.requestComposerFocus.mock.invocationCallOrder[0]!).toBeLessThan(
      h.push.mock.invocationCallOrder[0]!,
    );
  });
});

describe("ChatPeek Previous / Next chat keys", () => {
  const chat = (id: string, minutesAgo: number, archived = false) => ({
    id,
    agent_id: "agent-1",
    status: archived ? "archived" : "active",
    pinned: false,
    last_message: null,
    updated_at: new Date(Date.parse("2026-12-18T12:00:00Z") - minutesAgo * 60_000).toISOString(),
  });
  const sessions = [chat("third", 30), chat("archived", 15, true), chat("first", 5), chat("second", 20)];
  const press = (key: "[" | "]", target: EventTarget) => {
    const event = new KeyboardEvent("keydown", { key, metaKey: true, bubbles: true, cancelable: true });
    target.dispatchEvent(event);
    return event;
  };

  beforeEach(() => configureShortcutPlatform("macos"));

  it("opens the next chat in Chat with keyboard focus while the focus is in the peek", () => {
    h.activeSessionId = "first";
    renderPeek(sessions);
    const row = screen.getByRole("button", { name: "open-thread" });

    const event = press("]", row);

    expect(event.defaultPrevented).toBe(true);
    expect(h.requestComposerFocus).toHaveBeenCalledWith("second", "page", { fromKeyboard: true });
    expect(h.push).toHaveBeenCalledWith("/acme/chat?session=second");
  });

  it("skips archived chats, stops at the top, and leaves keys outside the peek alone", () => {
    h.activeSessionId = "third";
    renderPeek(sessions);
    const row = screen.getByRole("button", { name: "open-thread" });
    press("[", row);
    expect(h.push).toHaveBeenLastCalledWith("/acme/chat?session=second");

    h.push.mockClear();
    const outside = press("]", document.body);
    expect(outside.defaultPrevented).toBe(false);
    expect(h.push).not.toHaveBeenCalled();
  });

  it("stops at the top of the list", () => {
    h.activeSessionId = "first";
    renderPeek(sessions);
    press("[", screen.getByRole("button", { name: "open-thread" }));
    expect(h.push).not.toHaveBeenCalled();
  });
});

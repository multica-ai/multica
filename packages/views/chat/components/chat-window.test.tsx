// @vitest-environment jsdom

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createChatStore, registerChatStore, useChatStore } from "@multica/core/chat";
import { chatSessionsOptions } from "@multica/core/chat/queries";
import { configureShortcutPlatform } from "@multica/core/shortcuts";
import type { ChatSession } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enChat from "../../locales/en/chat.json";

const TEST_RESOURCES = { en: { common: enCommon, chat: enChat } };

const memory = new Map<string, string>();
registerChatStore(
  createChatStore({
    storage: {
      getItem: (k) => memory.get(k) ?? null,
      setItem: (k, v) => void memory.set(k, v),
      removeItem: (k) => void memory.delete(k),
    },
  }),
);

// The header is what's under test, so the conversation body, composer and
// network layer are stubbed; requests stay pending forever.
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: new Proxy({}, { get: () => () => new Promise(() => {}) }),
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (sel: (s: { user: { id: string } }) => unknown) =>
    sel({ user: { id: "user-1" } }),
}));
vi.mock("@multica/core/hooks", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/hooks")>()),
  useWorkspaceId: () => "ws-1",
}));
vi.mock("@multica/core/agents", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/agents")>()),
  useAgentPresenceDetail: () => "loading",
  useWorkspaceAgentAvailability: () => "loading",
}));
vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsMobile: () => false,
  useIsCompact: () => false,
}));
const resize = vi.hoisted(() => ({ isAtMax: false }));
vi.mock("./use-chat-resize", () => ({
  useChatResize: () => ({
    renderWidth: 380,
    renderHeight: 600,
    isAtMax: resize.isAtMax,
    boundsReady: true,
    isDragging: false,
    toggleExpand: () => {},
    startDrag: () => {},
  }),
}));
vi.mock("./use-chat-context-items", () => ({ useChatContextItems: () => [] }));
vi.mock("./chat-window-messages", () => ({ ChatWindowMessages: () => null }));
vi.mock("../../common/app-requests", () => ({ ChatAppRequests: () => null }));
const chatInputProps = vi.hoisted(() => ({
  last: null as { hidden?: boolean; focusRequest?: number } | null,
}));
vi.mock("./chat-input", () => ({
  ChatInput: (props: { hidden?: boolean; focusRequest?: number }) => {
    chatInputProps.last = props;
    return null;
  },
}));
vi.mock("./chat-queue", () => ({ ChatQueue: () => null }));
vi.mock("./chat-empty-state", () => ({ EmptyState: () => null }));
vi.mock("./session-history-list", () => ({ SessionHistoryList: () => null }));
vi.mock("./chat-resize-handles", () => ({ ChatResizeHandles: () => null }));
vi.mock("./offline-banner", () => ({ OfflineBanner: () => null }));
vi.mock("./no-agent-banner", () => ({ NoAgentBanner: () => null }));
vi.mock("./archived-agent-banner", () => ({ ArchivedAgentBanner: () => null }));
vi.mock("./agent-access-revoked-banner", () => ({ AgentAccessRevokedBanner: () => null }));
vi.mock("./runtime-required-banner", () => ({ RuntimeRequiredBanner: () => null }));

import { ChatWindow } from "./chat-window";

// With no session open the session picker's visible label is also "New chat";
// an open session keeps the header button the only control with that name.
const session: ChatSession = {
  id: "session-1",
  workspace_id: "ws-1",
  agent_id: "agent-1",
  creator_id: "user-1",
  title: "Roadmap",
  status: "active",
  has_unread: false,
  created_at: "2026-11-01T00:00:00Z",
  updated_at: "2026-11-01T00:00:00Z",
};

function renderWindow(sessions: ChatSession[] = [session]) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(chatSessionsOptions("ws-1").queryKey, sessions);
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatWindow />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  resize.isAtMax = false;
  act(() => {
    useChatStore.setState({ isOpen: true, isExpanded: false, activeSessionId: session.id });
  });
});

describe("ChatWindow header buttons", () => {
  it("names the new chat, expand, minimize and close buttons after their tooltips", () => {
    renderWindow();

    expect(screen.getByRole("button", { name: enChat.window.new_chat_tooltip })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: enChat.window.expand_tooltip })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: enChat.window.minimize_tooltip })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: enChat.window.close_tooltip })).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: enChat.window.restore_tooltip }),
    ).not.toBeInTheDocument();
  });

  it("names the toggle Restore while the window is expanded", () => {
    act(() => {
      useChatStore.setState({ isExpanded: true });
    });
    renderWindow();

    expect(screen.getByRole("button", { name: enChat.window.restore_tooltip })).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: enChat.window.expand_tooltip }),
    ).not.toBeInTheDocument();
  });

  it("names the toggle Restore when a manual resize already fills the bounds", () => {
    resize.isAtMax = true;
    renderWindow();

    expect(screen.getByRole("button", { name: enChat.window.restore_tooltip })).toBeInTheDocument();
  });
});

describe("ChatWindow minimize and close", () => {
  beforeEach(() => {
    act(() => {
      useChatStore.setState({ chatBarKept: [session.id], chatBarDismissed: {} });
    });
  });

  it("minimize hides the window and keeps the chat's chip", () => {
    renderWindow();

    fireEvent.click(screen.getByRole("button", { name: enChat.window.minimize_tooltip }));

    expect(useChatStore.getState().isOpen).toBe(false);
    expect(useChatStore.getState().chatBarKept).toEqual([session.id]);
  });

  it("close hides the window and closes the chat's chip", () => {
    renderWindow();

    fireEvent.click(screen.getByRole("button", { name: enChat.window.close_tooltip }));

    const state = useChatStore.getState();
    expect(state.isOpen).toBe(false);
    expect(state.chatBarKept).toEqual([]);
    expect(state.chatBarDismissed).toEqual({ [session.id]: session.updated_at });
  });

  it("turns off voice input in the composer while the window is closed", () => {
    renderWindow();
    expect(chatInputProps.last?.hidden).toBe(false);

    fireEvent.click(screen.getByRole("button", { name: enChat.window.minimize_tooltip }));

    expect(chatInputProps.last?.hidden).toBe(true);
  });
});

describe("ChatWindow composer focus on a chip switch", () => {
  const other: ChatSession = { ...session, id: "session-2", title: "Billing" };

  it("focuses the compose box once a chip switches the open window to its chat", () => {
    renderWindow();
    expect(chatInputProps.last?.focusRequest ?? 0).toBe(0);

    act(() => {
      useChatStore.getState().requestComposerFocus(other.id, "window");
    });
    // Still on the old chat: the intent waits for its own chat.
    expect(chatInputProps.last?.focusRequest ?? 0).toBe(0);

    act(() => {
      useChatStore.getState().setActiveSession(other.id);
    });

    expect(chatInputProps.last?.focusRequest).toBeGreaterThan(0);
    expect(useChatStore.getState().composerFocusIntent).toBeNull();
  });

  it("leaves an intent for the Chat page to the page", () => {
    renderWindow();

    act(() => {
      useChatStore.getState().requestComposerFocus(session.id, "page");
    });

    expect(chatInputProps.last?.focusRequest ?? 0).toBe(0);
    expect(useChatStore.getState().composerFocusIntent).not.toBeNull();
    act(() => {
      useChatStore.setState({ composerFocusIntent: null });
    });
  });

  it("leaves focus alone when the open chat changes without a pick", () => {
    renderWindow();

    act(() => {
      useChatStore.getState().setActiveSession(other.id);
    });

    expect(chatInputProps.last?.focusRequest ?? 0).toBe(0);
  });
});

describe("ChatWindow Previous / Next chat keys", () => {
  // Chips are ordered newest first: Today, Yesterday, Last week. "No chip" was
  // never opened in the window and has nothing running or unread.
  const chat = (id: string, title: string, created: string): ChatSession => ({
    ...session,
    id,
    title,
    created_at: created,
    updated_at: created,
  });
  const today = chat("today", "Today", "2026-12-18T09:00:00Z");
  const noChip = chat("no-chip", "No chip", "2026-12-18T08:00:00Z");
  const yesterday = chat("yesterday", "Yesterday", "2026-12-17T09:00:00Z");
  const lastWeek = chat("last-week", "Last week", "2026-12-11T09:00:00Z");
  const all = [lastWeek, noChip, today, yesterday];

  const press = (key: "[" | "]", target: EventTarget) => {
    const event = new KeyboardEvent("keydown", { key, metaKey: true, bubbles: true, cancelable: true });
    act(() => {
      target.dispatchEvent(event);
    });
    return event;
  };
  const inWindow = () => document.querySelector('[data-chat-switch-scope="window"]')!;
  const focusRequest = () => chatInputProps.last?.focusRequest ?? 0;

  beforeEach(() => {
    configureShortcutPlatform("macos");
    act(() => {
      useChatStore.setState({
        activeSessionId: yesterday.id,
        chatBarKept: [today.id, yesterday.id, lastWeek.id],
        chatBarDismissed: {},
      });
    });
  });

  afterEach(() => {
    configureShortcutPlatform(null);
    vi.unstubAllGlobals();
  });

  it("steps through the bottom bar's chips in their order and focuses the compose box", () => {
    renderWindow(all);
    const before = focusRequest();

    const next = press("]", inWindow());
    expect(next.defaultPrevented).toBe(true);
    expect(useChatStore.getState().activeSessionId).toBe(lastWeek.id);
    expect(focusRequest()).toBeGreaterThan(before);

    press("[", inWindow());
    press("[", inWindow());
    // A chat without a chip is skipped.
    expect(useChatStore.getState().activeSessionId).toBe(today.id);
  });

  it("stops at either end", () => {
    renderWindow(all);
    press("]", inWindow());
    press("]", inWindow());
    expect(useChatStore.getState().activeSessionId).toBe(lastWeek.id);

    act(() => {
      useChatStore.getState().setActiveSession(today.id);
    });
    press("[", inWindow());
    expect(useChatStore.getState().activeSessionId).toBe(today.id);
  });

  it("does nothing while the window is closed or the focus is outside it", () => {
    renderWindow(all);
    const outside = press("]", document.body);
    expect(outside.defaultPrevented).toBe(false);
    expect(useChatStore.getState().activeSessionId).toBe(yesterday.id);

    act(() => {
      useChatStore.setState({ isOpen: false });
    });
    press("]", inWindow());
    expect(useChatStore.getState().activeSessionId).toBe(yesterday.id);
  });

  it("focuses the compose box on a touch screen too, since a keyboard made the switch", () => {
    vi.stubGlobal(
      "matchMedia",
      (query: string) =>
        ({
          matches: query.includes("coarse"),
          media: query,
          addEventListener: () => {},
          removeEventListener: () => {},
        }) as unknown as MediaQueryList,
    );
    renderWindow(all);
    const before = focusRequest();
    press("[", inWindow());
    expect(useChatStore.getState().activeSessionId).toBe(today.id);
    expect(focusRequest()).toBeGreaterThan(before);
  });
});

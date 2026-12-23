import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderHook } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import { RESOURCES } from "../../locales";
import { useGlobalCommands } from "./global-commands";

const state = vi.hoisted(() => ({
  v1Enabled: true,
  chat: {
    floatingChatEnabled: true,
    activeSessionId: null as string | null,
    setOpen: vi.fn(),
  },
  push: vi.fn(),
}));

vi.mock("@multica/core/chat", () => ({
  useChatStore: Object.assign(() => null, {
    getState: () => state.chat,
    subscribe: () => () => {},
  }),
}));

vi.mock("@multica/core/config", () => ({
  useConfigStore: (selector: (s: { themeStoreEnabled: boolean }) => unknown) =>
    selector({ themeStoreEnabled: false }),
}));

vi.mock("@multica/core/inbox/mutations", () => ({
  useMarkAllInboxRead: () => ({ mutateAsync: vi.fn() }),
  useArchiveAllReadInbox: () => ({ mutateAsync: vi.fn() }),
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({
    id: "ws-1",
    slug: "acme",
    feature_flags: { multica_v1: state.v1Enabled },
  }),
  useWorkspacePaths: () => ({
    chat: () => "/acme/chat",
    settings: () => "/acme/settings",
  }),
}));

vi.mock("@multica/core/permissions", () => ({
  useIsGuest: () => false,
}));

vi.mock("@multica/core/shortcuts", () => ({
  useShortcut: () => null,
}));

vi.mock("../../navigation", () => ({
  useNavigation: () => ({
    pathname: "/acme/issues",
    push: state.push,
  }),
}));

vi.mock("../palette-context", () => ({
  usePalette: () => ({
    openHostDialog: vi.fn(),
    openSubmenu: vi.fn(),
  }),
}));

describe("useGlobalCommands under Multica 1.0 outside AppShellProvider (Desktop SearchCommand)", () => {
  beforeEach(() => {
    state.v1Enabled = true;
    state.chat.floatingChatEnabled = true;
    state.chat.activeSessionId = null;
    state.chat.setOpen.mockReset();
    state.push.mockReset();
  });

  it("navigates straight to /chat?new=1 instead of opening the removed floating window even without AppShellProvider", () => {
    const { result } = renderHook(() => useGlobalCommands([]), {
      wrapper: ({ children }) => (
        <I18nProvider locale="en" resources={RESOURCES}>
          {children}
        </I18nProvider>
      ),
    });

    const chatCmd = result.current.find((c) => c.id === "chat-with-agent");
    expect(chatCmd).toBeDefined();
    chatCmd!.run?.();

    expect(state.chat.setOpen).not.toHaveBeenCalled();
    expect(state.push).toHaveBeenCalledWith("/acme/chat?new=1");
  });

  it("resumes an existing chat session when activeSessionId is set", () => {
    state.chat.activeSessionId = "sess-9";
    const { result } = renderHook(() => useGlobalCommands([]), {
      wrapper: ({ children }) => (
        <I18nProvider locale="en" resources={RESOURCES}>
          {children}
        </I18nProvider>
      ),
    });

    const chatCmd = result.current.find((c) => c.id === "chat-with-agent");
    chatCmd!.run?.();

    expect(state.chat.setOpen).not.toHaveBeenCalled();
    expect(state.push).toHaveBeenCalledWith("/acme/chat?session=sess-9");
  });
});

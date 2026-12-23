import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { createAuthStore, registerAuthStore, useAuthStore } from "@multica/core/auth";
import type { ApiClient } from "@multica/core/api/client";
import { I18nProvider } from "@multica/core/i18n/react";
import { useV1LayoutOverrideStore } from "@multica/core/navigation";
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
    useV1LayoutOverrideStore.setState({ classicByUserId: {} });
    const store = createAuthStore({
      api: {} as ApiClient,
      storage: {
        getItem: () => null,
        setItem: () => {},
        removeItem: () => {},
      },
    });
    registerAuthStore(store);
    useAuthStore.setState({
      user: {
        id: "user-1",
        name: "Jiayuan",
        email: "jiayuan@example.com",
        avatar_url: null,
        created_at: "",
        updated_at: "",
      } as ReturnType<typeof useAuthStore.getState>["user"],
    });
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

  it("exposes the layout toggle command under multica_v1 and restores floating chat when switched to classic", () => {
    const { result } = renderHook(() => useGlobalCommands([]), {
      wrapper: ({ children }) => (
        <I18nProvider locale="en" resources={RESOURCES}>
          {children}
        </I18nProvider>
      ),
    });

    const toggleCmd = result.current.find((c) => c.id === "toggle-v1-layout");
    expect(toggleCmd?.label).toBe("Switch to classic layout");

    act(() => {
      toggleCmd!.run?.();
    });

    const toggledBackCmd = result.current.find((c) => c.id === "toggle-v1-layout");
    expect(toggledBackCmd?.label).toBe("Switch to new layout");

    const chatCmd = result.current.find((c) => c.id === "chat-with-agent");
    chatCmd!.run?.();
    expect(state.chat.setOpen).toHaveBeenCalledWith(true);
    expect(state.push).not.toHaveBeenCalled();
  });

  it("hides the layout toggle command when multica_v1 is disabled on the workspace", () => {
    state.v1Enabled = false;
    const { result } = renderHook(() => useGlobalCommands([]), {
      wrapper: ({ children }) => (
        <I18nProvider locale="en" resources={RESOURCES}>
          {children}
        </I18nProvider>
      ),
    });

    expect(result.current.find((c) => c.id === "toggle-v1-layout")).toBeUndefined();
  });
});

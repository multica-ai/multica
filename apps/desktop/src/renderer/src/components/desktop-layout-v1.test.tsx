import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { useSidebar } from "@multica/ui/components/ui/sidebar";
import { RESOURCES } from "@multica/views/locales";
import { useTabStore } from "@/stores/tab-store";
import type { AppMenuCommand } from "../../../shared/app-menu";

const state = vi.hoisted(() => ({
  v1Enabled: true,
  os: "macos" as "macos" | "windows" | "linux",
  fullScreen: false,
  navPush: vi.fn(),
  menuHandler: null as ((cmd: AppMenuCommand) => void) | null,
  chat: {
    floatingChatEnabled: true,
    isOpen: false,
    activeSessionId: "s-existing" as string | null,
    toggle: vi.fn(),
    startNewChat: vi.fn(),
    setActiveSession: vi.fn(),
  },
}));

vi.mock("@multica/core/chat", () => ({
  useChatStore: {
    getState: () => state.chat,
  },
}));

vi.mock("@/hooks/use-tab-history", () => ({
  useTabHistory: () => ({
    canGoBack: false,
    canGoForward: false,
    historyEntries: [],
    historyIndex: 0,
    browsingHistory: [],
    goBack: vi.fn(),
    goForward: vi.fn(),
    goToHistoryIndex: vi.fn(),
  }),
  useNavigationInputBindings: () => {},
}));

vi.mock("@/platform/navigation", () => ({
  DesktopNavigationProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
  routeContentLinkPath: vi.fn(),
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    WorkspaceSlugProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
    useCurrentWorkspace: () => null,
  };
});

vi.mock("@multica/core/platform", () => ({
  getCurrentSlug: () => "acme",
  subscribeToCurrentSlug: () => () => {},
}));

vi.mock("@multica/core/workspace", () => ({
  workspaceListOptions: () => ({
    queryKey: ["workspace-list"],
    queryFn: async () => [
      { id: "ws-1", slug: "acme", feature_flags: { multica_v1: state.v1Enabled } },
    ],
  }),
}));

vi.mock("@multica/views/navigation", () => ({
  useNavigation: () => ({ push: state.navPush, pathname: "/acme/issues" }),
}));

vi.mock("@multica/views/platform", () => ({
  useDesktopUnreadBadge: () => {},
  WindowTitleBarProvider: ({
    value,
    children,
  }: {
    value: { leadingInset?: number | null } | null;
    children: ReactNode;
  }) => (
    <div
      data-testid="title-bar-provider"
      data-leading-inset={value ? String(value.leadingInset ?? "null") : "none"}
    >
      {children}
    </div>
  ),
}));

vi.mock("@multica/views/layout", () => ({
  AppBottomBar: () => <div data-testid="app-bottom-bar" />,
  AppRail: () => <div data-testid="app-rail" />,
  AppShellCanvasSkeleton: () => null,
  RAIL_ICON_BUTTON_CLASS: "",
  AppShellProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
  CompactNavSheet: () => null,
  GlobalShortcuts: () => null,
  KeptRowsRelease: () => null,
  NavigationProgress: () => null,
  ShellRouteDataPrefetch: ({ children }: { children: ReactNode }) => <>{children}</>,
  SpacePanel: () => <div data-testid="space-panel" />,
  V1DocsTreeColumn: () => null,
  useV1DocsTreeVisible: () => false,
  V1Sidebar: ({
    flushTop,
    showCollapseButton,
  }: {
    flushTop?: boolean;
    showCollapseButton?: boolean;
  }) => {
    const { open } = useSidebar();
    return (
      <aside
        data-testid="v1-sidebar"
        data-state={open ? "expanded" : "collapsed"}
        data-flush-top={flushTop ? "true" : "false"}
        data-show-collapse-button={showCollapseButton === false ? "false" : "true"}
      />
    );
  },
  V1CompactNavSheet: () => null,
  useAppShell: () => ({ toggleNav: useSidebar().toggleSidebar, v1Enabled: state.v1Enabled }),
  useTabPresentation: () => ({ visual: { kind: "icon", icon: "Inbox" }, title: "" }),
  ResourceLeadingVisual: () => null,
}));

vi.mock("@multica/views/modals/registry", () => ({ ModalRegistry: () => null }));
vi.mock("@multica/views/search", () => ({ SearchCommand: () => null }));
vi.mock("@multica/views/chat/floating-chat", () => ({
  FloatingChat: () => <div data-testid="floating-chat" />,
}));
vi.mock("@multica/views/star-prompt", () => ({ StarPrompt: () => null }));
vi.mock("@multica/views/billing", () => ({ WorkspaceTrialNotices: () => null }));
vi.mock("@multica/views/whats-new", () => ({ WhatsNewDeck: () => null }));
vi.mock("./tab-bar", () => ({
  TabBar: ({ v1 }: { v1?: boolean }) => (
    <div data-testid="tab-bar" data-v1={v1 ? "true" : "false"} />
  ),
}));
vi.mock("./tab-content", () => ({ TabContent: () => <div data-testid="tab-content" /> }));
vi.mock("./window-overlay", () => ({ WindowOverlay: () => null }));
vi.mock("./daemon-panel", () => ({ DaemonPanel: () => null }));
vi.mock("./update-notification", () => ({
  UpdatePromptProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
  UpdatePromptCornerCard: () => null,
  UpdateRailEntry: () => null,
  useUpdatePromptSafe: () => ({ isDeferred: false }),
}));

import { DesktopShell } from "./desktop-layout";

function renderDesktopShell() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(
    ["workspace-list"],
    [{ id: "ws-1", slug: "acme", feature_flags: { multica_v1: state.v1Enabled } }],
  );
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={RESOURCES}>
        <DesktopShell />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

describe("DesktopShell Multica 1.0 frameless layout (1A)", () => {
  beforeEach(() => {
    state.v1Enabled = true;
    state.os = "macos";
    state.fullScreen = false;
    state.navPush.mockReset();
    state.menuHandler = null;
    useTabStore.getState().reset();
    useTabStore.getState().switchWorkspace("acme");
    state.chat.isOpen = false;
    state.chat.activeSessionId = "s-existing";
    state.chat.toggle.mockReset();
    state.chat.startNewChat.mockReset();
    state.chat.setActiveSession.mockReset();
    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: {
        appInfo: { version: "0.18.0", get os() { return state.os; } },
        isFullScreen: () => state.fullScreen,
        onFullScreenChanged: () => () => {},
        onNavigationGesture: () => () => {},
        onInboxOpen: () => () => {},
        onAppMenuCommand: (cb: (cmd: AppMenuCommand) => void) => {
          state.menuHandler = cb;
          return () => {};
        },
      },
    });
  });

  it("restores top TabBar and multi-tab chrome while removing AppRail, bottom bar, and floating chat, and keeps unified V1Sidebar below", () => {
    const { container, queryByTestId, getByTestId } = renderDesktopShell();

    expect(getByTestId("v1-sidebar")).toBeInTheDocument();
    expect(getByTestId("v1-sidebar")).toHaveAttribute("data-flush-top", "true");
    expect(getByTestId("v1-sidebar")).toHaveAttribute("data-show-collapse-button", "false");
    expect(queryByTestId("app-rail")).toBeNull();
    expect(getByTestId("tab-bar")).toHaveAttribute("data-v1", "true");
    expect(container.querySelector('[data-slot="main-top-bar"]')).not.toBeNull();
    expect(queryByTestId("app-bottom-bar")).toBeNull();
    expect(queryByTestId("floating-chat")).toBeNull();

    const topLeft = container.querySelector('[data-slot="desktop-v1-top-left"]') as HTMLElement;
    expect(topLeft).not.toBeNull();
    expect(topLeft.style.width).toBe("var(--sidebar-live-width, var(--sidebar-width))");

    // SidebarTrigger lives in DesktopV1TopBar beside Back/Forward and toggles V1Sidebar cleanly.
    const trigger = topLeft.querySelector('[data-sidebar="trigger"]') as HTMLButtonElement;
    expect(trigger).not.toBeNull();
    act(() => {
      fireEvent.click(trigger);
    });
    expect(getByTestId("v1-sidebar")).toHaveAttribute("data-state", "collapsed");
    expect(topLeft.style.width).toBe("188px");
    expect(container.querySelector('[data-slot="main-top-bar"]')).not.toBeNull();
    expect(container.querySelector('[data-slot="main-canvas"]')?.className).toContain("mb-2");
  });

  it("reserves top-right caption clearance on the top TabBar on Windows titleBarOverlay and adapts leading inset on Linux/fullscreen", () => {
    state.os = "windows";
    const win = renderDesktopShell();
    expect(
      win.container.querySelector('[data-slot="main-top-bar"]'),
    ).toHaveAttribute("data-titlebar-overlay", "true");
    win.unmount();

    state.os = "linux";
    const linux = renderDesktopShell();
    expect(
      linux.container.querySelector('[data-slot="main-top-bar"]'),
    ).not.toHaveAttribute("data-titlebar-overlay");
    linux.unmount();

    state.os = "macos";
    state.fullScreen = true;
    const fs = renderDesktopShell();
    expect(
      (fs.container.querySelector('[data-slot="desktop-v1-top-left"]') as HTMLElement | null)?.style
        .paddingLeft,
    ).toBe("12px");
  });

  it("supports native new-tab / reopen-closed-tab menu commands and routes desktop chat commands to the visible Chat page", () => {
    renderDesktopShell();
    expect(state.menuHandler).not.toBeNull();

    const tabsBefore = useTabStore.getState().byWorkspace.acme.tabs.length;
    act(() => {
      state.menuHandler!("new-tab");
    });
    expect(useTabStore.getState().byWorkspace.acme.tabs.length).toBe(tabsBefore + 1);

    act(() => {
      state.menuHandler!("toggle-chat");
    });
    expect(state.navPush).toHaveBeenCalledWith("/acme/chat?session=s-existing");
    expect(state.chat.toggle).not.toHaveBeenCalled();

    state.navPush.mockClear();
    act(() => {
      state.menuHandler!("new-chat");
    });
    expect(state.chat.setActiveSession).toHaveBeenCalledWith(null);
    expect(state.chat.startNewChat).not.toHaveBeenCalled();
    expect(state.navPush).toHaveBeenCalledWith("/acme/chat?new=1");
  });
});

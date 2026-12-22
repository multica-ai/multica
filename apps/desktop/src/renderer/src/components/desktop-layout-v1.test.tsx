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
  singleTabModeCalls: [] as boolean[],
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

vi.mock("@/platform/v1-navigation-mode", () => ({
  setDesktopV1SingleTabMode: (enabled: boolean) => {
    state.singleTabModeCalls.push(enabled);
  },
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
    topBarSlot,
    collapsedWidthClass,
  }: {
    topBarSlot?: ReactNode;
    collapsedWidthClass?: string;
  }) => {
    const { open, toggleSidebar } = useSidebar();
    return (
      <aside
        data-testid="v1-sidebar"
        data-state={open ? "expanded" : "collapsed"}
        data-collapsed-width={collapsedWidthClass}
      >
        {topBarSlot}
        <button type="button" data-sidebar="trigger" onClick={toggleSidebar}>
          Toggle
        </button>
      </aside>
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
vi.mock("./tab-bar", () => ({ TabBar: () => <div data-testid="tab-bar" /> }));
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
    state.singleTabModeCalls = [];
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

  it("removes tab bar, bottom bar, and floating chat, keeps merged-top my-2 across expand/collapse, and uses unified V1Sidebar toggle", () => {
    const { container, queryByTestId, getByTestId } = renderDesktopShell();

    expect(getByTestId("v1-sidebar")).toBeInTheDocument();
    expect(getByTestId("v1-sidebar")).toHaveAttribute("data-collapsed-width", "w-[72px]");
    expect(queryByTestId("app-rail")).toBeNull();
    expect(queryByTestId("tab-bar")).toBeNull();
    expect(container.querySelector('[data-slot="main-top-bar"]')).toBeNull();
    expect(queryByTestId("app-bottom-bar")).toBeNull();
    expect(queryByTestId("floating-chat")).toBeNull();
    expect(state.singleTabModeCalls.at(-1)).toBe(true);

    // Unified V1Sidebar owns the toggle on Desktop (>= 901px); no separate WindowToolbar
    // and MainCanvas stays merged flush to top (`my-2`) with drag-only PageHeader.
    expect(container.querySelector('[data-slot="window-toolbar"]')).toBeNull();
    expect(container.querySelector('[data-slot="v1-desktop-top-bar"]')).not.toBeNull();
    expect(getByTestId("title-bar-provider")).toHaveAttribute("data-leading-inset", "null");
    expect(container.querySelector('[data-slot="main-canvas"]')?.className).toContain("my-2");

    // Collapsing V1Sidebar switches it into the compact icon rail while MainCanvas stays
    // merged to top (`my-2`) with zero wasted top bar.
    const trigger = container.querySelector('[data-sidebar="trigger"]') as HTMLButtonElement;
    expect(trigger).not.toBeNull();
    act(() => {
      fireEvent.click(trigger);
    });
    expect(getByTestId("v1-sidebar")).toHaveAttribute("data-state", "collapsed");
    expect(container.querySelector('[data-slot="main-canvas"]')?.className).toContain("my-2");
    expect(container.querySelector('[data-slot="main-canvas"]')?.className).not.toContain("mt-10");
    expect(getByTestId("title-bar-provider")).toHaveAttribute("data-leading-inset", "null");
  });

  it("reserves top-right caption clearance on Windows titleBarOverlay across expand/collapse and keeps my-2 on Linux and macOS fullscreen", () => {
    state.os = "windows";
    const win = renderDesktopShell();
    expect(win.getByTestId("v1-sidebar")).toHaveAttribute("data-collapsed-width", "w-[52px]");
    expect(
      win.container.querySelector('[data-slot="main-canvas"]'),
    ).toHaveAttribute("data-v1-titlebar-overlay", "true");
    // When collapsed on Windows, canvas remains merged-top so overlay clearance stays active.
    act(() => {
      fireEvent.click(win.container.querySelector('[data-sidebar="trigger"]') as HTMLButtonElement);
    });
    expect(
      win.container.querySelector('[data-slot="main-canvas"]'),
    ).toHaveAttribute("data-v1-titlebar-overlay", "true");
    expect(win.container.querySelector('[data-slot="main-canvas"]')?.className).toContain("my-2");
    win.unmount();

    // Linux: 52px collapsed icon rail, canvas stays my-2
    state.os = "linux";
    const linux = renderDesktopShell();
    expect(linux.getByTestId("v1-sidebar")).toHaveAttribute("data-collapsed-width", "w-[52px]");
    expect(linux.getByTestId("title-bar-provider")).toHaveAttribute("data-leading-inset", "none");
    act(() => {
      fireEvent.click(linux.container.querySelector('[data-sidebar="trigger"]') as HTMLButtonElement);
    });
    expect(linux.container.querySelector('[data-slot="main-canvas"]')?.className).toContain("my-2");
    linux.unmount();

    // macOS Fullscreen: no traffic lights, so 52px collapsed icon rail and my-2
    state.os = "macos";
    state.fullScreen = true;
    const fs = renderDesktopShell();
    expect(fs.getByTestId("v1-sidebar")).toHaveAttribute("data-collapsed-width", "w-[52px]");
    act(() => {
      fireEvent.click(fs.container.querySelector('[data-sidebar="trigger"]') as HTMLButtonElement);
    });
    expect(fs.container.querySelector('[data-slot="main-canvas"]')?.className).toContain("my-2");
  });

  it("suppresses invisible tab menu commands and routes desktop chat commands to the visible Chat page", () => {
    renderDesktopShell();
    expect(state.menuHandler).not.toBeNull();

    const tabsBefore = useTabStore.getState().byWorkspace.acme.tabs.length;
    act(() => {
      state.menuHandler!("new-tab");
      state.menuHandler!("reopen-closed-tab");
    });
    expect(useTabStore.getState().byWorkspace.acme.tabs.length).toBe(tabsBefore);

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

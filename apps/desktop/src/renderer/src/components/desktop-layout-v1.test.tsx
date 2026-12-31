import { useEffect, useState, type ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ApiClient } from "@multica/core/api/client";
import { createAuthStore, registerAuthStore, useAuthStore } from "@multica/core/auth";
import { I18nProvider } from "@multica/core/i18n/react";
import {
  V1_LAYOUT_OVERRIDE_STORAGE_KEY,
  useV1LayoutOverrideStore,
} from "@multica/core/navigation";
import { useSidebar } from "@multica/ui/components/ui/sidebar";
import { RESOURCES } from "@multica/views/locales";
import { useTabStore } from "@/stores/tab-store";
import { useWindowOverlayStore } from "@/stores/window-overlay-store";
import type { AppMenuCommand } from "../../../shared/app-menu";

const state = vi.hoisted(() => ({
  v1Enabled: true,
  newProjectEnabled: false,
  os: "macos" as "macos" | "windows" | "linux",
  fullScreen: false,
  navPush: vi.fn(),
  menuHandler: null as ((cmd: AppMenuCommand) => void) | null,
  tabContentMounts: 0,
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
      { id: "ws-1", slug: "acme", feature_flags: { multica_v1: state.v1Enabled, new_project: state.newProjectEnabled } },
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
  PreferenceSaveFailureToast: () => null,
  ShellRouteDataPrefetch: ({ children }: { children: ReactNode }) => <>{children}</>,
  SpacePanel: () => <div data-testid="space-panel" />,
  V1DocsTreeColumn: () => null,
  useV1DocsTreeVisible: () => false,
  V1Sidebar: ({
    flushTop,
    showCollapseButton,
    footerSlot,
    railFooterSlot,
  }: {
    flushTop?: boolean;
    showCollapseButton?: boolean;
    footerSlot?: ReactNode;
    railFooterSlot?: ReactNode;
  }) => {
    const { open } = useSidebar();
    return (
      <aside
        data-testid="v1-sidebar"
        data-state={open ? "expanded" : "collapsed"}
        data-flush-top={flushTop ? "true" : "false"}
        data-show-collapse-button={showCollapseButton === false ? "false" : "true"}
      >
        <div data-testid="v1-footer">{footerSlot}</div>
        <div data-testid="v1-rail-footer">{railFooterSlot}</div>
      </aside>
    );
  },
  V1CompactNavSheet: ({ footerSlot }: { footerSlot?: ReactNode }) => (
    <div data-testid="v1-compact-footer">{footerSlot}</div>
  ),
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
vi.mock("@multica/views/layout-tour", () => ({ LayoutTour: () => null }));
vi.mock("@multica/views/projects/components/projects-feature-intro-modal", () => ({
  ProjectsFeatureIntroModal: ({ suppressed }: { suppressed?: boolean }) => (
    <div
      data-testid="projects-feature-intro-modal"
      data-suppressed={suppressed ? "true" : "false"}
    />
  ),
}));
vi.mock("./tab-bar", () => ({
  TabBar: ({ v1 }: { v1?: boolean }) => (
    <div data-testid="tab-bar" data-v1={v1 ? "true" : "false"} />
  ),
}));
vi.mock("./tab-content", () => ({
  TabContent: () => {
    const [draft, setDraft] = useState("");
    useEffect(() => {
      state.tabContentMounts += 1;
    }, []);
    return (
      <div data-testid="tab-content">
        <textarea
          aria-label="Draft editor"
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
        />
      </div>
    );
  },
}));
vi.mock("./window-overlay", () => ({ WindowOverlay: () => null }));
vi.mock("./daemon-panel", () => ({ DaemonPanel: () => null }));
vi.mock("./update-notification", () => ({
  UpdatePromptProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
  UpdatePromptCornerCard: () => null,
  UpdateRailEntry: ({ variant }: { variant?: string }) => (
    <span data-testid="update-entry" data-variant={variant} />
  ),
  useUpdatePromptSafe: () => ({ isDeferred: false }),
}));

import { DesktopShell } from "./desktop-layout";

function renderDesktopShell() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(
    ["workspace-list"],
    [{ id: "ws-1", slug: "acme", feature_flags: { multica_v1: state.v1Enabled, new_project: state.newProjectEnabled } }],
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
    state.newProjectEnabled = false;
    state.os = "macos";
    state.fullScreen = false;
    state.navPush.mockReset();
    state.menuHandler = null;
    state.tabContentMounts = 0;
    localStorage.clear();
    useV1LayoutOverrideStore.setState({ classicByUserId: {} });
    registerAuthStore(
      createAuthStore({
        api: {} as ApiClient,
        storage: {
          getItem: () => null,
          setItem: () => {},
          removeItem: () => {},
        },
      }),
    );
    useAuthStore.setState({
      user: {
        id: "user-1",
        name: "Alex",
        email: "alex@example.com",
        avatar_url: null,
        created_at: "",
        updated_at: "",
      } as ReturnType<typeof useAuthStore.getState>["user"],
    });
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

  it("shows the deferred update as a row in the sidebar and drawer, and as an icon on the collapsed rail", () => {
    const { getByTestId } = renderDesktopShell();
    const variantIn = (slot: string) =>
      getByTestId(slot).querySelector('[data-testid="update-entry"]')?.getAttribute("data-variant");
    expect(variantIn("v1-footer")).toBe("v1-row");
    expect(variantIn("v1-compact-footer")).toBe("v1-row");
    expect(variantIn("v1-rail-footer")).toBe("v1-rail");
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
    expect(state.navPush).toHaveBeenCalledWith("/acme/chat");
    expect(state.chat.toggle).not.toHaveBeenCalled();

    state.navPush.mockClear();
    act(() => {
      state.menuHandler!("new-chat");
    });
    expect(state.chat.setActiveSession).toHaveBeenCalledWith(null);
    expect(state.chat.startNewChat).not.toHaveBeenCalled();
    expect(state.navPush).toHaveBeenCalledWith("/acme/chat?new=1");
  });

  it("keeps TabContent mounted and preserves unsaved drafts across bidirectional and cross-tab v1 <-> classic switches", () => {
    const { getByLabelText, getByTestId, queryByTestId } = renderDesktopShell();

    expect(getByTestId("v1-sidebar")).toBeInTheDocument();
    expect(queryByTestId("app-rail")).toBeNull();
    expect(state.tabContentMounts).toBe(1);

    const draftInput = getByLabelText("Draft editor");
    fireEvent.change(draftInput, { target: { value: "unsaved agent instructions" } });
    expect(draftInput).toHaveValue("unsaved agent instructions");

    // V1 -> Classic (direct toggle)
    act(() => {
      useV1LayoutOverrideStore.getState().setPreferClassic("user-1", true);
    });
    expect(queryByTestId("v1-sidebar")).toBeNull();
    expect(getByTestId("app-rail")).toBeInTheDocument();
    expect(getByTestId("app-bottom-bar")).toBeInTheDocument();
    expect(getByTestId("floating-chat")).toBeInTheDocument();
    expect(getByTestId("tab-bar")).toHaveAttribute("data-v1", "false");
    expect(state.tabContentMounts).toBe(1);
    expect(getByLabelText("Draft editor")).toHaveValue("unsaved agent instructions");

    // Classic -> V1 (direct toggle)
    act(() => {
      useV1LayoutOverrideStore.getState().setPreferClassic("user-1", false);
    });
    expect(getByTestId("v1-sidebar")).toBeInTheDocument();
    expect(queryByTestId("app-rail")).toBeNull();
    expect(queryByTestId("app-bottom-bar")).toBeNull();
    expect(queryByTestId("floating-chat")).toBeNull();
    expect(getByTestId("tab-bar")).toHaveAttribute("data-v1", "true");
    expect(state.tabContentMounts).toBe(1);
    expect(getByLabelText("Draft editor")).toHaveValue("unsaved agent instructions");

    // V1 -> Classic (cross-tab storage event)
    const toClassic = JSON.stringify({
      state: { classicByUserId: { "user-1": true } },
      version: 0,
    });
    localStorage.setItem(V1_LAYOUT_OVERRIDE_STORAGE_KEY, toClassic);
    act(() => {
      window.dispatchEvent(
        new StorageEvent("storage", {
          key: V1_LAYOUT_OVERRIDE_STORAGE_KEY,
          newValue: toClassic,
        }),
      );
    });
    expect(getByTestId("app-rail")).toBeInTheDocument();
    expect(state.tabContentMounts).toBe(1);
    expect(getByLabelText("Draft editor")).toHaveValue("unsaved agent instructions");

    // Classic -> V1 (cross-tab storage event)
    const backToV1 = JSON.stringify({ state: { classicByUserId: {} }, version: 0 });
    localStorage.setItem(V1_LAYOUT_OVERRIDE_STORAGE_KEY, backToV1);
    act(() => {
      window.dispatchEvent(
        new StorageEvent("storage", {
          key: V1_LAYOUT_OVERRIDE_STORAGE_KEY,
          newValue: backToV1,
        }),
      );
    });
    expect(getByTestId("v1-sidebar")).toBeInTheDocument();
    expect(state.tabContentMounts).toBe(1);
    expect(getByLabelText("Draft editor")).toHaveValue("unsaved agent instructions");
  });

  it("keeps the classic desktop shell for the new Projects without multica_v1", () => {
    state.v1Enabled = false;
    state.newProjectEnabled = true;
    const { queryByTestId, getByTestId } = renderDesktopShell();

    expect(queryByTestId("v1-sidebar")).toBeNull();
    expect(getByTestId("app-rail")).toBeInTheDocument();
    expect(getByTestId("app-bottom-bar")).toBeInTheDocument();
    expect(getByTestId("floating-chat")).toBeInTheDocument();
    expect(getByTestId("tab-bar")).toHaveAttribute("data-v1", "false");
    expect(getByTestId("projects-feature-intro-modal")).toHaveAttribute(
      "data-suppressed",
      "false",
    );

    act(() => {
      useWindowOverlayStore.getState().open({ type: "onboarding" });
    });
    expect(getByTestId("projects-feature-intro-modal")).toHaveAttribute(
      "data-suppressed",
      "true",
    );
    act(() => {
      useWindowOverlayStore.getState().close();
    });
    expect(getByTestId("projects-feature-intro-modal")).toHaveAttribute(
      "data-suppressed",
      "false",
    );
  });
});

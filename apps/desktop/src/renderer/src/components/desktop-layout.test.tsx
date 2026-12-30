import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createChatStore, registerChatStore } from "@multica/core/chat";
import { I18nProvider } from "@multica/core/i18n/react";
import { useSidebar } from "@multica/ui/components/ui/sidebar";
import { RESOURCES } from "@multica/views/locales";

// The shell resolves the mocked `getCurrentSlug()` against the workspace list
// before mounting workspace-scoped chrome, so the list has to contain it or
// the rail under test never renders. Gating behaviour itself is covered by
// desktop-layout.workspace-gate.test.tsx.
const WORKSPACES = [{ id: "ws-1", slug: "acme" }];

// The shell is the only thing under test here, so everything it mounts around
// the rail is stubbed out. What survives is the pair that has to agree:
// `WindowToolbar`'s own trigger, and the `hasExternalTrigger` the provider
// publishes to every page header inside the canvas.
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
  DesktopNavigationProvider: ({ children }: { children: ReactNode }) => (
    <>{children}</>
  ),
  routeContentLinkPath: vi.fn(),
}));

vi.mock("@multica/core/paths", () => ({
  WorkspaceSlugProvider: ({ children }: { children: ReactNode }) => (
    <>{children}</>
  ),
  paths: { workspace: () => ({ inbox: () => "/acme/inbox", chat: () => "/acme/chat" }) },
  useCurrentWorkspace: () => null,
}));

vi.mock("@multica/core/platform", () => ({
  getCurrentSlug: () => "acme",
  subscribeToCurrentSlug: () => () => {},
}));

vi.mock("@multica/core/workspace", () => ({
  workspaceListOptions: () => ({
    queryKey: ["workspace-list"],
    queryFn: async () => WORKSPACES,
  }),
}));

vi.mock("@multica/views/navigation", () => ({
  useNavigation: () => ({ push: vi.fn(), pathname: "/acme/issues" }),
}));

vi.mock("@multica/views/platform", () => ({
  useDesktopUnreadBadge: () => {},
}));

vi.mock("@multica/views/layout", () => ({
  AppBottomBar: () => null,
  AppRail: () => null,
  RAIL_ICON_BUTTON_CLASS: "",
  AppShellProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
  CompactNavSheet: () => null,
  GlobalShortcuts: () => null,
  NavigationProgress: () => null,
  PreferenceSaveFailureToast: () => null,
  ShellRouteDataPrefetch: ({ children }: { children: ReactNode }) => <>{children}</>,
  SpacePanel: () => null,
  // In a panel space the shell's toggleNav is the sidebar toggle.
  useAppShell: () => ({ toggleNav: useSidebar().toggleSidebar }),
  useTabPresentation: () => ({ visual: { kind: "icon", icon: "Inbox" }, title: "" }),
  ResourceLeadingVisual: () => null,
}));

vi.mock("@multica/views/modals/registry", () => ({ ModalRegistry: () => null }));
vi.mock("@multica/views/search", () => ({
  SearchCommand: () => null,
}));
vi.mock("@multica/views/chat/floating-chat", () => ({ FloatingChat: () => null }));
vi.mock("@multica/views/run-verification", () => ({ HeldRunsNotice: () => null }));
vi.mock("@multica/views/star-prompt", () => ({ StarPrompt: () => null }));
vi.mock("@multica/views/whats-new", () => ({ WhatsNewDeck: () => null }));
vi.mock("@multica/views/layout-tour", () => ({ LayoutTour: () => null }));
vi.mock("@multica/views/projects/components/projects-feature-intro-modal", () => ({
  ProjectsFeatureIntroModal: () => null,
}));
vi.mock("@multica/views/billing", () => ({ WorkspaceTrialNotices: () => null }));
vi.mock("@multica/views/projects/components/project-chat-activity", () => ({
  ProjectActivityProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("./update-notification", () => ({
  UpdatePromptProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
  UpdatePromptCornerCard: () => null,
  UpdateRailEntry: () => null,
  useUpdatePromptSafe: () => ({
    version: null,
    shouldAutoOpen: false,
    isDeferred: false,
    dismiss: () => {},
    install: () => {},
  }),
}));
vi.mock("./tab-bar", () => ({ TabBar: () => null }));
vi.mock("./window-overlay", () => ({ WindowOverlay: () => null }));

// Stands in for whatever page the active tab is showing. Reports the one fact
// a `PageHeader` reads before deciding to render its own fallback trigger.
vi.mock("./tab-content", () => ({
  TabContent: () => {
    const { hasExternalTrigger, isCompact, setOpen, state } = useSidebar();
    return (
      <div
        data-compact={isCompact}
        data-external-trigger={hasExternalTrigger}
        data-sidebar-state={state}
        data-testid="page-content"
      >
        <button type="button" onClick={() => setOpen(false)}>
          Collapse sidebar
        </button>
        <button type="button" onClick={() => setOpen(true)}>
          Expand sidebar
        </button>
      </div>
    );
  },
}));

const { DesktopShell } = await import("./desktop-layout");

function renderShell(desktopOverrides: Record<string, unknown> = {}) {
  (
    window as unknown as { desktopAPI: Record<string, unknown> }
  ).desktopAPI = {
    onNavigationGesture: () => () => {},
    onInboxOpen: () => () => {},
    ...desktopOverrides,
  };

  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
  qc.setQueryData(["workspace-list"], WORKSPACES);

  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={RESOURCES}>
        <DesktopShell />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  Object.defineProperty(window, "innerWidth", {
    configurable: true,
    value: 1280,
  });
  localStorage.clear();
});

describe("DesktopShell sidebar trigger", () => {
  // The window toolbar parks a trigger beside the traffic lights that never
  // scrolls away, so nothing inside the canvas may add a second one. Desktop
  // windows often sit in the band where `PageHeader`'s fallback trigger
  // renders, so every page used to stack an identical icon 50px under
  // this one — and a third when a list/detail surface brought its own header
  // along (MUL-6218).
  it("keeps exactly one trigger and tells page headers not to add another", () => {
    const { container, getByTestId, queryByRole } = renderShell();

    expect(container.querySelectorAll("[data-sidebar='trigger']")).toHaveLength(1);
    expect(getByTestId("page-content")).toHaveAttribute(
      "data-external-trigger",
      "true",
    );
    // The toolbar floats over the 48px rail; the tabs start past the rest
    // of it whether or not the panel inside the card is open.
    const mainTopBar = container.querySelector('[data-slot="main-top-bar"]');
    expect(mainTopBar).toHaveStyle({ paddingLeft: "152px" });

    fireEvent.click(
      container.querySelector('[data-sidebar="trigger"]')!,
    );
    expect(getByTestId("page-content")).toHaveAttribute(
      "data-sidebar-state",
      "collapsed",
    );
    expect(mainTopBar).toHaveStyle({ paddingLeft: "152px" });
    expect(queryByRole("status", { name: /loading workspace/i })).toBeNull();
  });

  it("keeps full clearance for compact layouts in either sidebar state", () => {
    Object.defineProperty(window, "innerWidth", {
      configurable: true,
      value: 700,
    });

    const { container, getByRole, getByTestId } = renderShell();
    const mainTopBar = container.querySelector('[data-slot="main-top-bar"]');

    expect(getByTestId("page-content")).toHaveAttribute("data-compact", "true");
    expect(getByTestId("page-content")).toHaveAttribute(
      "data-sidebar-state",
      "expanded",
    );
    expect(mainTopBar).toHaveStyle({ paddingLeft: "200px" });

    fireEvent.click(getByRole("button", { name: "Collapse sidebar" }));
    expect(getByTestId("page-content")).toHaveAttribute(
      "data-sidebar-state",
      "collapsed",
    );
    expect(mainTopBar).toHaveStyle({ paddingLeft: "200px" });

    fireEvent.click(getByRole("button", { name: "Expand sidebar" }));
    expect(getByTestId("page-content")).toHaveAttribute(
      "data-sidebar-state",
      "expanded",
    );
    expect(mainTopBar).toHaveStyle({ paddingLeft: "200px" });
  });

  it("reclaims top-bar clearance in macOS fullscreen and marks Windows titleBarOverlay", () => {
    let onFullScreen: ((fullScreen: boolean) => void) | null = null;
    const { container, unmount } = renderShell({
      appInfo: { version: "0.14.1", os: "macos" },
      isFullScreen: () => false,
      onFullScreenChanged: (cb: (fullScreen: boolean) => void) => {
        onFullScreen = cb;
        return () => {
          onFullScreen = null;
        };
      },
    });

    const mainTopBar = container.querySelector('[data-slot="main-top-bar"]');
    expect(mainTopBar).toHaveStyle({ paddingLeft: "152px" });
    expect(mainTopBar).not.toHaveAttribute("data-titlebar-overlay");

    act(() => onFullScreen?.(true));
    expect(mainTopBar).toHaveStyle({ paddingLeft: "76px" });
    unmount();

    const winRender = renderShell({
      appInfo: { version: "0.14.1", os: "windows" },
      isFullScreen: () => false,
      onFullScreenChanged: () => () => {},
    });
    const winTopBar = winRender.container.querySelector('[data-slot="main-top-bar"]');
    expect(winTopBar).toHaveStyle({ paddingLeft: "76px" });
    expect(winTopBar).toHaveAttribute("data-titlebar-overlay", "true");
  });

  it("keeps desktop canvas framing and chat menu shortcuts working on touch-primary Windows devices", () => {
    const toggleSpy = vi.fn();
    const startNewChatSpy = vi.fn();
    const chatStore = createChatStore({
      storage: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
    });
    chatStore.setState({
      floatingChatEnabled: true,
      toggle: toggleSpy,
      startNewChat: startNewChatSpy,
    });
    registerChatStore(chatStore);

    const matchMediaSpy = vi.spyOn(window, "matchMedia").mockImplementation((query: string) => ({
      matches: query === "(pointer: coarse)",
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    }) as MediaQueryList);

    let onAppMenuCommand: ((cmd: string) => void) | null = null;
    try {
      const { container } = renderShell({
        appInfo: { version: "0.17.0", os: "windows" },
        onAppMenuCommand: (cb: (cmd: string) => void) => {
          onAppMenuCommand = cb;
          return () => {
            onAppMenuCommand = null;
          };
        },
      });

      const canvas = container.querySelector('[data-slot="main-canvas"]');
      expect(canvas).toHaveClass("mb-2", "md:mb-0", "ring-hairline", "ring-page-border");
      expect(canvas).not.toHaveClass("md:pointer-coarse:mb-2");

      act(() => {
        onAppMenuCommand?.("toggle-chat");
        onAppMenuCommand?.("new-chat");
      });

      expect(toggleSpy).toHaveBeenCalledTimes(1);
      expect(startNewChatSpy).toHaveBeenCalledTimes(1);
    } finally {
      matchMediaSpy.mockRestore();
    }
  });
});

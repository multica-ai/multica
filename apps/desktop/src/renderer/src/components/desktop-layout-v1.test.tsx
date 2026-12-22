import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { useSidebar } from "@multica/ui/components/ui/sidebar";
import { RESOURCES } from "@multica/views/locales";

const state = vi.hoisted(() => ({
  v1Enabled: true,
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

vi.mock("@multica/core/paths", () => ({
  WorkspaceSlugProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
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
    queryFn: async () => [
      { id: "ws-1", slug: "acme", feature_flags: { multica_v1: state.v1Enabled } },
    ],
  }),
}));

vi.mock("@multica/views/navigation", () => ({
  useNavigation: () => ({ push: vi.fn(), pathname: "/acme/issues" }),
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
  NavigationProgress: () => null,
  ShellRouteDataPrefetch: ({ children }: { children: ReactNode }) => <>{children}</>,
  SpacePanel: () => <div data-testid="space-panel" />,
  V1Sidebar: ({ topBarSlot }: { topBarSlot?: ReactNode }) => (
    <aside data-testid="v1-sidebar">{topBarSlot}</aside>
  ),
  V1CompactNavSheet: () => null,
  useAppShell: () => ({ toggleNav: useSidebar().toggleSidebar }),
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
    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: {
        appInfo: { version: "0.18.0", os: "macos" },
        isFullScreen: () => false,
        onFullScreenChanged: () => () => {},
        onNavigationGesture: () => () => {},
        onInboxOpen: () => () => {},
        onAppMenuCommand: () => () => {},
      },
    });
  });

  it("removes tab bar, bottom bar, and floating chat, and merges window controls into V1Sidebar", () => {
    const { container, queryByTestId, getByTestId } = renderDesktopShell();

    expect(getByTestId("v1-sidebar")).toBeInTheDocument();
    expect(queryByTestId("app-rail")).toBeNull();
    expect(queryByTestId("tab-bar")).toBeNull();
    expect(container.querySelector('[data-slot="main-top-bar"]')).toBeNull();
    expect(queryByTestId("app-bottom-bar")).toBeNull();
    expect(queryByTestId("floating-chat")).toBeNull();

    // Expanded sidebar hosts WindowToolbar inline; canvas PageHeader stays drag-only with no leading inset.
    expect(getByTestId("title-bar-provider")).toHaveAttribute("data-leading-inset", "null");
    expect(getByTestId("v1-sidebar").querySelector('[data-slot="window-toolbar"]')).not.toBeNull();

    // Collapsing the sidebar floats WindowToolbar and passes its clearance to WindowTitleBarProvider.
    const trigger = container.querySelector('[data-sidebar="trigger"]') as HTMLButtonElement;
    expect(trigger).not.toBeNull();
    act(() => {
      fireEvent.click(trigger);
    });
    expect(getByTestId("title-bar-provider")).toHaveAttribute("data-leading-inset", "200");
  });
});

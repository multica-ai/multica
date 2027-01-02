import { useEffect, useState, type ReactNode } from "react";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ApiClient } from "@multica/core/api/client";
import { createAuthStore, registerAuthStore, useAuthStore } from "@multica/core/auth";
import {
  NAV_PREVIEW_STYLES,
  V1_LAYOUT_OVERRIDE_STORAGE_KEY,
  useNavPreviewStore,
  useV1LayoutOverrideStore,
} from "@multica/core/navigation";
import { WindowTitleBarProvider, useWindowTitleBar } from "../platform/window-title-bar";
import { DashboardLayout } from "./dashboard-layout";

const state = vi.hoisted(() => ({
  pathname: "/acme/docs/doc-1",
  workspace: {
    id: "ws-1",
    slug: "acme",
    name: "Acme",
    feature_flags: { multica_v1: true },
  },
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useCurrentWorkspace: () => state.workspace,
    useWorkspacePaths: () => actual.paths.workspace("acme"),
  };
});

vi.mock("@multica/core/permissions", () => ({
  useIsGuest: () => false,
}));

vi.mock("../navigation", () => ({
  useNavigation: () => ({
    pathname: state.pathname,
    searchParams: new URLSearchParams(),
    push: vi.fn(),
    replace: vi.fn(),
  }),
}));

vi.mock("./dashboard-guard", () => ({
  DashboardGuard: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("../common/appearance-sync", () => ({ AppearanceSync: () => null }));
vi.mock("../billing/trial-notices", () => ({ WorkspaceTrialNotices: () => null }));
vi.mock("../projects/components/project-chat-activity", () => ({
  ProjectActivityProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("../modals/registry", () => ({ ModalRegistry: () => null }));
vi.mock("../onboarding", () => ({ SourceBackfillModal: () => null }));
vi.mock("./global-shortcuts", () => ({ GlobalShortcuts: () => null }));
vi.mock("./navigation-progress", () => ({ NavigationProgress: () => null }));
vi.mock("./panels/work-panel", () => ({ KeptRowsRelease: () => null }));
vi.mock("./preference-save-failure-toast", () => ({ PreferenceSaveFailureToast: () => null }));
vi.mock("./route-data-prefetch", () => ({
  ShellRouteDataPrefetch: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("./workspace-presence-prefetch", () => ({ WorkspacePresencePrefetch: () => null }));
vi.mock("./workspace-loader", () => ({ AppShellSkeleton: () => null }));
vi.mock("./app-rail", () => ({ AppRail: () => <nav data-testid="app-rail" /> }));
vi.mock("./bottom-bar", () => ({ AppBottomBar: () => <div data-testid="app-bottom-bar" /> }));
vi.mock("./preview-rail", () => ({ PreviewRail: () => null }));
vi.mock("./nav-preview-switcher", () => ({ NavPreviewSwitcher: () => null }));
vi.mock("./compact-nav-sheet", () => ({ CompactNavSheet: () => null }));
vi.mock("./space-panel", () => ({ SpacePanel: () => <aside data-testid="space-panel" /> }));
vi.mock("./v1-sidebar", () => ({
  V1Sidebar: () => <aside data-testid="v1-sidebar" />,
  V1CompactNavSheet: () => null,
}));
vi.mock("./v1-docs-tree-column", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./v1-docs-tree-column")>();
  return {
    ...actual,
    V1DocsTreeColumn: () => {
      const visible = actual.useV1DocsTreeVisible();
      return visible ? <aside data-testid="v1-docs-tree" /> : null;
    },
  };
});

function DraftProbe({ onMount }: { onMount: () => void }) {
  const [draft, setDraft] = useState("");
  const titleBar = useWindowTitleBar();
  useEffect(() => {
    onMount();
  }, [onMount]);
  return (
    <div>
      <span data-testid="title-bar-inset">
        {titleBar ? String(titleBar.leadingInset ?? "null") : "none"}
      </span>
      <textarea
        aria-label="Doc reply draft"
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
      />
    </div>
  );
}

describe("DashboardLayout v1 <-> classic toggle preserves page mount and unsaved drafts", () => {
  beforeEach(() => {
    state.pathname = "/acme/docs/doc-1";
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
    // Wide screen (> 901px) so V1DocsTreeColumn mounts on /docs routes.
    Object.defineProperty(window, "innerWidth", { writable: true, configurable: true, value: 1440 });
    Object.defineProperty(window, "matchMedia", {
      writable: true,
      configurable: true,
      value: vi.fn().mockImplementation((query: string) => ({
        matches: false,
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    });
  });

  afterEach(() => {
    localStorage.clear();
    useV1LayoutOverrideStore.setState({ classicByUserId: {} });
  });

  it("keeps the page mounted and preserves unsaved drafts on /docs across bidirectional and cross-tab layout switches", () => {
    const onMount = vi.fn();
    render(
      <WindowTitleBarProvider value={{ leadingInset: 72 }}>
        <DashboardLayout>
          <DraftProbe onMount={onMount} />
        </DashboardLayout>
      </WindowTitleBarProvider>,
    );

    // Starts in V1 layout with the docked V1 Docs tree visible and leadingInset cleared.
    expect(screen.getByTestId("v1-sidebar")).toBeInTheDocument();
    expect(screen.getByTestId("v1-docs-tree")).toBeInTheDocument();
    expect(screen.getByTestId("title-bar-inset")).toHaveTextContent("null");
    expect(onMount).toHaveBeenCalledTimes(1);

    const textarea = screen.getByLabelText("Doc reply draft");
    fireEvent.change(textarea, { target: { value: "unsaved doc comment reply" } });
    expect(textarea).toHaveValue("unsaved doc comment reply");

    // V1 -> Classic (in-tab): chrome swaps, V1DocsTreeColumn unmounts, outer titleBar restores, draft survives.
    act(() => {
      useV1LayoutOverrideStore.getState().setPreferClassic("user-1", true);
    });
    expect(screen.queryByTestId("v1-sidebar")).toBeNull();
    expect(screen.queryByTestId("v1-docs-tree")).toBeNull();
    expect(screen.getByTestId("app-rail")).toBeInTheDocument();
    expect(screen.getByTestId("space-panel")).toBeInTheDocument();
    expect(screen.getByTestId("app-bottom-bar")).toBeInTheDocument();
    expect(screen.getByTestId("title-bar-inset")).toHaveTextContent("72");
    expect(onMount).toHaveBeenCalledTimes(1);
    expect(screen.getByLabelText("Doc reply draft")).toHaveValue("unsaved doc comment reply");

    // Classic -> V1 (cross-tab storage event): draft survives without remounting.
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
    expect(screen.getByTestId("v1-sidebar")).toBeInTheDocument();
    expect(screen.getByTestId("v1-docs-tree")).toBeInTheDocument();
    expect(screen.getByTestId("title-bar-inset")).toHaveTextContent("null");
    expect(onMount).toHaveBeenCalledTimes(1);
    expect(screen.getByLabelText("Doc reply draft")).toHaveValue("unsaved doc comment reply");

    // V1 -> Classic (cross-tab storage event): draft still survives without remounting.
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
    expect(screen.getByTestId("app-rail")).toBeInTheDocument();
    expect(screen.queryByTestId("v1-docs-tree")).toBeNull();
    expect(onMount).toHaveBeenCalledTimes(1);
    expect(screen.getByLabelText("Doc reply draft")).toHaveValue("unsaved doc comment reply");
  });

  it("drops the bottom bar in every navigation preview except classic, keeping the page mounted", () => {
    useNavPreviewStore.setState({ style: null });
    const onMount = vi.fn();
    render(
      <DashboardLayout navPreview="classic">
        <DraftProbe onMount={onMount} />
      </DashboardLayout>,
    );
    fireEvent.change(screen.getByLabelText("Doc reply draft"), { target: { value: "half-written" } });

    const shown = NAV_PREVIEW_STYLES.filter((style) => {
      act(() => useNavPreviewStore.setState({ style }));
      return screen.queryByTestId("app-bottom-bar") !== null;
    });
    expect(shown).toEqual(["classic"]);

    act(() => useNavPreviewStore.setState({ style: null }));
    expect(screen.getByTestId("app-bottom-bar")).toBeInTheDocument();
    expect(onMount).toHaveBeenCalledTimes(1);
    expect(screen.getByLabelText("Doc reply draft")).toHaveValue("half-written");
  });
});

import { act, fireEvent, render as rtlRender, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { RESOURCES } from "@multica/views/locales";

function render(ui: ReactElement) {
  return rtlRender(
    <I18nProvider locale="en" resources={RESOURCES}>
      {ui}
    </I18nProvider>,
  );
}

const state = vi.hoisted(() => ({
  workspaces: [] as { id: string; slug: string }[],
  ready: false,
  unavailable: false,
  isFetching: false,
  refetch: vi.fn(),
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (auth: { user: { id: string } }) => unknown) =>
    selector({ user: { id: "user-1" } }),
}));

vi.mock("@multica/core/workspace", () => ({
  useWorkspaceList: () => ({
    workspaces: state.workspaces,
    ready: state.ready,
    unavailable: state.unavailable,
    isFetching: state.isFetching,
    refetch: state.refetch,
  }),
}));

vi.mock("@multica/core/platform", () => ({
  setCurrentWorkspace: vi.fn(),
}));

vi.mock("@multica/core/paths", () => ({
  WorkspaceSlugProvider: ({ children }: { children: React.ReactNode }) => (
    <>{children}</>
  ),
}));

vi.mock("@multica/ui/components/common/multica-icon", () => ({
  MulticaIcon: () => <div data-testid="workspace-loading" />,
}));

vi.mock("@multica/views/modals/registry", () => ({
  ModalRegistry: () => null,
}));

vi.mock("@multica/views/layout", () => ({
  WorkspacePresencePrefetch: () => null,
}));

vi.mock("./document-title-sync", () => ({
  DocumentTitleSync: () => null,
}));

vi.mock("@multica/views/voice", () => ({
  VoiceWorkspaceWords: () => null,
}));

vi.mock("@multica/views/platform", () => ({
  DragStrip: () => <div data-testid="drag-strip" />,
  WindowTitleBarProvider: ({
    value,
    children,
  }: {
    value: { leadingInset: number } | null;
    children: React.ReactNode;
  }) => (
    <div data-testid="title-bar-scope" data-leading-inset={value?.leadingInset ?? ""}>
      {children}
    </div>
  ),
}));

vi.mock("../pages/issue-detail-page", () => ({
  IssueDetailPage: () => <div data-testid="issue-detail" />,
}));

vi.mock("../pages/auth-recovery", () => ({
  DesktopAuthRecoveryPage: ({
    onRetry,
    isRetrying,
  }: {
    onRetry: () => void;
    isRetrying: boolean;
  }) => (
    <button type="button" disabled={isRetrying} onClick={onRetry}>
      Retry workspace list
    </button>
  ),
}));

vi.mock("../platform/issue-window-navigation", () => ({
  IssueWindowNavigationProvider: ({ children }: { children: React.ReactNode }) => (
    <>{children}</>
  ),
}));

import { IssueWindow } from "./issue-window";

const context = {
  kind: "issue" as const,
  path: "/acme/issues/MUL-1",
  title: "MUL-1",
  workspaceSlug: "acme",
  issueId: "MUL-1",
};

beforeEach(() => {
  state.workspaces = [];
  state.ready = false;
  state.unavailable = false;
  state.isFetching = false;
  state.refetch.mockReset();
});

afterEach(() => {
  delete (window as unknown as { desktopAPI?: unknown }).desktopAPI;
});

describe("IssueWindow", () => {
  it("keeps loading after an initial workspace-list failure", async () => {
    render(<IssueWindow context={context} />);

    expect(await screen.findByTestId("workspace-loading")).toBeInTheDocument();
    expect(screen.queryByText("Issue unavailable")).toBeNull();
  });

  it("shows unavailable only after an authoritative list omits the workspace", async () => {
    state.ready = true;

    render(<IssueWindow context={context} />);

    expect(await screen.findByText("Issue unavailable")).toBeInTheDocument();
    expect(screen.queryByTestId("workspace-loading")).toBeNull();
  });

  it("offers a retry when the initial workspace-list request fails", async () => {
    state.unavailable = true;

    render(<IssueWindow context={context} />);

    const retry = await screen.findByRole("button", {
      name: "Retry workspace list",
    });
    fireEvent.click(retry);
    expect(state.refetch).toHaveBeenCalledOnce();
    expect(screen.queryByTestId("workspace-loading")).toBeNull();
  });

  it("stacks the issue page vertically so wide sidebar content cannot stretch the window", async () => {
    state.ready = true;
    state.workspaces = [{ id: "ws-1", slug: "acme" }];

    render(<IssueWindow context={context} />);

    const page = await screen.findByTestId("issue-detail");
    expect(page.parentElement).toHaveClass("flex", "flex-col");
  });

  it("lets the issue header be the title bar instead of stacking a drag strip over it", async () => {
    state.ready = true;
    state.workspaces = [{ id: "ws-1", slug: "acme" }];

    render(<IssueWindow context={context} />);

    expect(await screen.findByTestId("issue-detail")).toBeInTheDocument();
    expect(screen.queryByTestId("drag-strip")).toBeNull();
    expect(screen.getByTestId("title-bar-scope")).toHaveAttribute("data-leading-inset", "88");
  });

  it("keeps the drag strip for states that have no page header", async () => {
    render(<IssueWindow context={context} />);

    expect(await screen.findByTestId("workspace-loading")).toBeInTheDocument();
    expect(screen.getByTestId("drag-strip")).toBeInTheDocument();
    expect(screen.getByTestId("title-bar-scope")).toHaveAttribute("data-leading-inset", "");
  });

  it("drops the 88px inset in macOS fullscreen and on Linux", async () => {
    let onFullScreen: ((fullScreen: boolean) => void) | null = null;
    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: {
        appInfo: { version: "0.14.1", os: "macos" },
        isFullScreen: () => false,
        onFullScreenChanged: (cb: (fullScreen: boolean) => void) => {
          onFullScreen = cb;
          return () => {
            onFullScreen = null;
          };
        },
      },
    });
    state.ready = true;
    state.workspaces = [{ id: "ws-1", slug: "acme" }];

    const { unmount } = render(<IssueWindow context={context} />);
    expect(await screen.findByTestId("issue-detail")).toBeInTheDocument();
    expect(screen.getByTestId("title-bar-scope")).toHaveAttribute("data-leading-inset", "88");

    act(() => onFullScreen?.(true));
    expect(screen.getByTestId("title-bar-scope")).toHaveAttribute("data-leading-inset", "");
    unmount();

    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: {
        appInfo: { version: "0.14.1", os: "linux" },
        isFullScreen: () => false,
        onFullScreenChanged: () => () => {},
      },
    });
    state.ready = false;
    render(<IssueWindow context={context} />);
    expect(await screen.findByTestId("workspace-loading")).toBeInTheDocument();
    expect(screen.queryByTestId("drag-strip")).toBeNull();
    expect(screen.getByTestId("title-bar-scope")).toHaveAttribute("data-leading-inset", "");
  });

  it("keeps a full-width drag strip on Windows so titleBarOverlay never overlaps the right sidebar header", async () => {
    let onFullScreen: ((fullScreen: boolean) => void) | null = null;
    Object.defineProperty(window, "desktopAPI", {
      configurable: true,
      value: {
        appInfo: { version: "0.14.1", os: "windows" },
        isFullScreen: () => false,
        onFullScreenChanged: (cb: (fullScreen: boolean) => void) => {
          onFullScreen = cb;
          return () => {
            onFullScreen = null;
          };
        },
      },
    });
    state.ready = true;
    state.workspaces = [{ id: "ws-1", slug: "acme" }];

    render(<IssueWindow context={context} />);
    expect(await screen.findByTestId("issue-detail")).toBeInTheDocument();
    expect(
      document.querySelector('[data-dedicated-issue-window="true"]'),
    ).toHaveAttribute("data-titlebar-overlay", "true");
    expect(screen.getByTestId("drag-strip")).toBeInTheDocument();
    expect(screen.getByTestId("title-bar-scope")).toHaveAttribute("data-leading-inset", "");

    act(() => onFullScreen?.(true));
    expect(
      document.querySelector('[data-dedicated-issue-window="true"]'),
    ).not.toHaveAttribute("data-titlebar-overlay");
    expect(screen.queryByTestId("drag-strip")).toBeNull();
  });
});

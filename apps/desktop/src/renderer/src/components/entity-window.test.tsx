import { fireEvent, render as rtlRender, screen } from "@testing-library/react";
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
  memberRole: "member" as string | null,
  memberLoading: false,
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

vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({
    userId: "user-1",
    role: state.memberRole,
    member: null,
    isLoading: state.memberLoading,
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

vi.mock("@multica/views/docs", () => ({
  DocPage: ({ docId, onDelete }: { docId: string; onDelete?: () => void }) => (
    <div data-testid="doc-detail" data-doc-id={docId}>
      <button type="button" onClick={onDelete}>
        Trigger delete
      </button>
    </div>
  ),
  DocHistoryPage: ({ docId }: { docId: string }) => (
    <div data-testid="doc-history" data-doc-id={docId} />
  ),
}));

vi.mock("../pages/auth-recovery", () => ({
  DesktopAuthRecoveryPage: ({ onRetry }: { onRetry: () => void }) => (
    <button type="button" onClick={onRetry}>
      Retry workspace list
    </button>
  ),
}));

vi.mock("../platform/entity-window-navigation", () => ({
  EntityWindowNavigationProvider: ({
    children,
  }: {
    children: React.ReactNode;
  }) => <>{children}</>,
}));

import { EntityWindow } from "./entity-window";

const docContext = {
  kind: "doc" as const,
  path: "/acme/docs/doc-42",
  title: "Runbook",
  workspaceSlug: "acme",
  docId: "doc-42",
};

const closeWindow = vi.fn();

beforeEach(() => {
  state.workspaces = [{ id: "ws-1", slug: "acme" }];
  state.ready = true;
  state.unavailable = false;
  state.isFetching = false;
  state.refetch.mockReset();
  state.memberRole = "member";
  state.memberLoading = false;
  closeWindow.mockReset();
  Object.defineProperty(window, "desktopAPI", {
    configurable: true,
    value: {
      closeWindow,
      appInfo: { version: "0.17.1", os: "macos" },
      isFullScreen: () => false,
      onFullScreenChanged: () => () => {},
    },
  });
});

afterEach(() => {
  delete (window as unknown as { desktopAPI?: unknown }).desktopAPI;
});

describe("EntityWindow (doc)", () => {
  it("renders DocPage inside the shared title-bar frame and closes the window on delete", async () => {
    render(<EntityWindow context={docContext} />);

    const detail = await screen.findByTestId("doc-detail");
    expect(detail).toHaveAttribute("data-doc-id", "doc-42");
    expect(screen.queryByTestId("drag-strip")).toBeNull();
    expect(screen.getByTestId("title-bar-scope")).toHaveAttribute(
      "data-leading-inset",
      "88",
    );
    expect(
      document.querySelector('[data-dedicated-entity-window="doc"]'),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Trigger delete" }));
    expect(closeWindow).toHaveBeenCalledOnce();
  });

  it("renders DocHistoryPage when launched on a doc history route", async () => {
    render(
      <EntityWindow
        context={{
          ...docContext,
          path: "/acme/docs/doc-42/history",
          subroute: "history",
        }}
      />,
    );

    const history = await screen.findByTestId("doc-history");
    expect(history).toHaveAttribute("data-doc-id", "doc-42");
  });

  it("fails closed with Document unavailable for guest members", async () => {
    state.memberRole = "guest";

    render(<EntityWindow context={docContext} />);

    expect(await screen.findByText("Document unavailable")).toBeInTheDocument();
    expect(screen.queryByTestId("doc-detail")).toBeNull();
  });

  it("shows Document unavailable when the workspace is omitted from the account list", async () => {
    state.workspaces = [];

    render(<EntityWindow context={docContext} />);

    expect(await screen.findByText("Document unavailable")).toBeInTheDocument();
  });
});

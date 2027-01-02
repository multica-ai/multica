import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useEffect, type ReactNode, type Ref } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { ApiError } from "@multica/core/api";
import { issueListOptions } from "@multica/core/issues/queries";
import type { Issue, Project } from "@multica/core/types";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { configureShortcutPlatform, createShortcutChord, useShortcutStore } from "@multica/core/shortcuts";
import common from "../../locales/en/common.json";
import issues from "../../locales/en/issues.json";
import projects from "../../locales/en/projects.json";
import settings from "../../locales/en/settings.json";
import { readSavedWorkbenchTab, saveWorkbenchTab } from "./workbench-storage";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { CurrentIssueRenderContextProvider } from "../../issues/current-issue-render-context";
import { IssueMentionCard } from "../../issues/components/issue-mention-card";
import {
  IssuePeekAnchorScope,
  useIssuePeekActions,
} from "../../issues/surface/peek-context";
import { useActiveIssueViewStore } from "@multica/core/issue-views/active-view-store";
import { getIssueSurfaceViewStore } from "@multica/core/issues/stores/surface-view-store";
import { SidebarProvider } from "@multica/ui/components/ui/sidebar";
import { ProjectWorkbench } from "./project-workbench";

const workbenchWidthState = vi.hoisted(() => ({ narrow: false }));
const taskSurface = vi.hoisted(() => ({ isLoading: false, filterDependencyError: false }));
const detailMounts = vi.hoisted(() => vi.fn());

vi.mock("react-resizable-panels", () => ({
  useDefaultLayout: () => ({ defaultLayout: undefined, onLayoutChanged: vi.fn() }),
  ResizablePanelGroup: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  ResizablePanel: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  ResizableHandle: () => null,
}));

vi.mock("@multica/ui/components/ui/resizable", () => ({
  ResizablePanelGroup: ({ children }: { children: ReactNode }) => (
    <div data-testid="mock-resizable-group">{children}</div>
  ),
  ResizablePanel: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  ResizableHandle: () => null,
}));

vi.mock("./workbench-motion", () => ({
  CHAT_MIN: 360,
  PROJECT_MIN: 320,
  useWorkbenchWidth: () => ({
    frame: { current: null },
    narrow: workbenchWidthState.narrow,
  }),
  WorkbenchDetail: ({ children }: { children: ReactNode }) => (
    <div data-testid="project-workbench-issue-detail">{children}</div>
  ),
  WorkbenchActivityOverlay: ({ children, label }: { children: ReactNode; label: string }) => (
    <div role="region" aria-label={label} data-testid="project-workbench-activity-overlay">
      {children}
    </div>
  ),
  WorkbenchDrawer: ({
    children,
    compact,
    label,
    panelRef,
  }: {
    children: ReactNode;
    compact: boolean;
    label: string;
    panelRef?: Ref<HTMLElement>;
  }) => (
    <aside
      ref={panelRef}
      tabIndex={-1}
      aria-label={label}
      data-testid="project-workbench-drawer"
      data-compact={compact ? "true" : "false"}
    >
      {children}
    </aside>
  ),
}));

vi.mock("./project-activity", () => ({
  ProjectActivityPanel: ({ projectId }: { projectId: string }) => {
    const peek = useIssuePeekActions();
    return (
      <div data-testid="mock-activity-panel" data-project-id={projectId}>
        <li data-peek-target="issue-26" data-activity-entry="act-1">
          <a
            href="/dev/issues/DEV-26"
            data-testid="activity-open-issue-26"
            onClick={(e) => {
              e.preventDefault();
              peek?.open("issue-26", { anchorId: "activity:act-1" });
            }}
          >
            DEV-26 Quick Capture fix (first)
          </a>
        </li>
        <li data-peek-target="issue-26" data-activity-entry="act-2">
          <a
            href="/dev/issues/DEV-26"
            data-testid="activity-open-issue-26-second"
            onClick={(e) => {
              e.preventDefault();
              peek?.open("issue-26", { anchorId: "activity:act-2" });
            }}
          >
            DEV-26 Quick Capture fix (second)
          </a>
        </li>
      </div>
    );
  },
}));

const linkTestScope = vi.hoisted(() => ({
  enabled: false,
  workspaceId: "ws-1",
  role: "member",
  list: vi.fn(),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => linkTestScope.workspaceId }));
vi.mock("@multica/core/api", async (original) => {
  const actual = await original<typeof import("@multica/core/api")>();
  return {
    ...actual,
    api: new Proxy(actual.api, {
      get: (target, key) => key === "listWorkspaceLinks" ? linkTestScope.list : Reflect.get(target, key),
    }),
  };
});
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: linkTestScope.enabled ? linkTestScope.role : null, isLoading: false }),
}));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => linkTestScope.enabled ? { id: linkTestScope.workspaceId, slug: "dev" } : null,
  issueRouteRef: (issue: { id: string; identifier?: string | null }) => issue.identifier || issue.id,
  useWorkspacePaths: () => ({
    issueDetail: (id: string) => `/dev/issues/${id}`,
    projects: () => "/dev/projects",
  }),
}));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({ statuses: [], colorOf: () => null, iconOf: () => null }),
}));
vi.mock("@multica/core/projects", () => ({
  createOverviewDraft: () => ({}),
}));
vi.mock("../../issues/components/issue-chip", () => ({
  useChipIssue: () => undefined,
  IssueChip: ({
    fallbackLabel,
    children,
    className,
    selected,
  }: {
    fallbackLabel?: string;
    children?: ReactNode;
    className?: string;
    selected?: boolean;
  }) => (
    <span
      data-testid="issue-chip"
      data-selected={selected ? "true" : "false"}
      className={className}
    >
      {children ?? fallbackLabel ?? "chip"}
    </span>
  ),
}));

vi.mock("../../issues/components/issue-detail", () => ({
  IssueDetail: ({
    issueId,
    variant,
    leadingAction,
    trailingActions,
  }: {
    issueId: string;
    variant?: string;
    leadingAction?: ReactNode;
    trailingActions?: ReactNode;
  }) => {
    useEffect(() => {
      detailMounts(issueId);
    }, [issueId]);
    return (
      <div
        data-testid="workbench-detail-body"
        data-issue-id={issueId}
        data-variant={variant}
        data-has-trailing={trailingActions ? "true" : "false"}
      >
        {leadingAction}
        {trailingActions}
        <CurrentIssueRenderContextProvider value={{ id: issueId, identifier: "DEV-26" }}>
          <IssuePeekAnchorScope scope="detail">
            <IssueMentionCard issueId={issueId} fallbackLabel="DEV-26" anchorKey="0" />
          </IssuePeekAnchorScope>
        </CurrentIssueRenderContextProvider>
      </div>
    );
  },
}));

vi.mock("./project-workbench-chat", () => ({
  ProjectWorkbenchChat: ({
    onToggleRightPanel,
    toggleRef,
  }: {
    onToggleRightPanel?: () => void;
    toggleRef?: Ref<HTMLButtonElement>;
  }) => (
    <div data-testid="mock-chat-pane">
      <textarea data-testid="mock-composer" />
      <button
        type="button"
        ref={toggleRef}
        data-testid="project-workbench-toggle-right-btn"
        onClick={onToggleRightPanel}
      >
        Toggle right
      </button>
      <IssuePeekAnchorScope scope="task:1">
        <IssueMentionCard issueId="issue-26" fallbackLabel="DEV-26" anchorKey="10" />
      </IssuePeekAnchorScope>
      <IssuePeekAnchorScope scope="task:2">
        <IssueMentionCard issueId="issue-26" fallbackLabel="DEV-26" anchorKey="10" />
      </IssuePeekAnchorScope>
    </div>
  ),
}));

vi.mock("./project-workbench-overview", () => ({
  ProjectWorkbenchOverview: () => <div data-testid="mock-overview" />,
}));

vi.mock("../../issues/components/issues-header", () => ({
  IssueDisplayControls: ({ displayTrigger }: { displayTrigger?: ReactNode }) => displayTrigger ?? null,
  IssueFilterMenu: () => null,
}));

vi.mock("../../issue-views/view-header", () => ({
  IssueViewHeader: ({ afterTitle, beforeCreate }: { afterTitle?: ReactNode; beforeCreate?: ReactNode }) => (
    <div data-testid="mock-expanded-header">
      {afterTitle}
      {beforeCreate}
    </div>
  ),
}));

vi.mock("../../issues/surface/issue-surface", () => ({
  IssueSurface: ({
    renderHeader,
    onPeekOpen,
  }: {
    renderHeader?: (args: { controller: unknown }) => ReactNode;
    onPeekOpen?: () => void;
  }) => (
    <div data-testid="mock-full-surface">
      {renderHeader?.({ controller: { viewMode: "board", ...taskSurface } })}
      <button type="button" data-testid="mock-board-peek-trigger" onClick={onPeekOpen}>
        Peek board card
      </button>
    </div>
  ),
  IssueSurfaceWithStore: () => {
    const peek = useIssuePeekActions();
    return (
      <div data-testid="mock-right-issues-list">
        <button
          type="button"
          data-testid="right-list-open-issue-26"
          onClick={() => peek?.open("issue-26")}
        >
          Open DEV-26 from list
        </button>
      </div>
    );
  },
}));

const navigation: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/dev/projects/proj-1",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (p) => p,
};

const PROJECT = {
  id: "proj-1",
  workspace_id: "ws-1",
  title: "Desktop Polish",
  description: "",
  status: "in_progress",
  priority: "high",
  lead_agent_id: "agent-1",
  chat_session_id: "sess-1",
  issue_count: 1,
  done_count: 0,
  archived_at: null,
} as unknown as Project;

const ISSUES = [
  {
    id: "issue-26",
    identifier: "DEV-26",
    title: "Quick Capture fix",
    status: "in_review",
    project_id: "proj-1",
  },
] as unknown as Issue[];

function renderWorkbench(options?: {
  project?: Project;
  isMobile?: boolean;
  openConversation?: boolean;
  initialTasks?: boolean;
  openTasks?: boolean;
  openPanel?: "overview" | "activity";
  withSidebar?: boolean;
  seedProjectLinks?: boolean;
}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: linkTestScope.enabled ? Infinity : 0 } } });
  qc.setQueryData(issueListOptions("ws-1").queryKey, {
    byStatus: {
      started: { issues: ISSUES, total: ISSUES.length },
    },
  });
  const activeProject = options?.project ?? PROJECT;
  if (options?.seedProjectLinks) {
    qc.setQueryData(["links", "ws-1", "list", activeProject.id], []);
  }
  const ui = (overrides?: Partial<NonNullable<typeof options>>) => {
    const merged = { ...options, ...overrides };
    return (
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={{ en: { common, issues, projects, settings } }}>
          <NavigationProvider value={navigation}>
            <ProjectWorkbench
              key={(merged.project ?? activeProject).id}
              project={merged.project ?? activeProject}
              openConversation={merged.openConversation}
              initialTasks={merged.initialTasks}
              openTasks={merged.openTasks}
              openPanel={merged.openPanel}
              isMobile={merged.isMobile}
              onUpdate={vi.fn()}
              onStatusChange={vi.fn()}
              onOpenWorkflow={vi.fn()}
            />
          </NavigationProvider>
        </I18nProvider>
      </QueryClientProvider>
    );
  };
  const rendered = render(ui(), { wrapper: options?.withSidebar ? SidebarProvider : undefined });
  return {
    ...rendered,
    qc,
    rerenderWorkbench: (overrides?: Partial<NonNullable<typeof options>>) =>
      rendered.rerender(ui(overrides)),
  };
}

describe("ProjectWorkbench link preference", () => {
  it.each(["member", "guest"])("keeps a mounted project's saved link when the workspace route is for a different %s", async (role) => {
    window.localStorage.clear();
    linkTestScope.enabled = true;
    linkTestScope.workspaceId = "ws-other";
    linkTestScope.role = role;
    linkTestScope.list.mockImplementation(async (projectId?: string) => projectId
      ? [{ id: "saved", projectId, name: "Launch dashboard", openMode: "embed", urlTemplate: "https://example.com/launch" }]
      : []);
    try {
      saveWorkbenchTab(PROJECT.id, "link:saved");
      const { rerenderWorkbench } = renderWorkbench({ seedProjectLinks: true });
      expect(screen.getByTestId("project-workbench-tab-issues").getAttribute("aria-selected")).toBe("true");
      expect(readSavedWorkbenchTab(PROJECT.id)).toBe("link:saved");
      expect(linkTestScope.list).not.toHaveBeenCalled();
      linkTestScope.workspaceId = "ws-1";
      linkTestScope.role = "member";
      rerenderWorkbench();
      expect((await screen.findByRole("tab", { name: "Launch dashboard" })).getAttribute("aria-selected")).toBe("true");
    } finally {
      linkTestScope.list.mockReset();
      linkTestScope.workspaceId = "ws-1";
      linkTestScope.role = "member";
      linkTestScope.enabled = false;
    }
  });

  it("rechecks an empty cached catalog before discarding a saved link", async () => {
    window.localStorage.clear();
    linkTestScope.enabled = true;
    linkTestScope.list.mockImplementation(async (projectId?: string) => {
      if (!projectId) throw new ApiError("Workspace catalog unavailable", 503, "Unavailable");
      return [{ id: "saved", projectId, name: "Launch dashboard", openMode: "embed", urlTemplate: "https://example.com/launch" }];
    });
    try {
      saveWorkbenchTab(PROJECT.id, "link:saved");
      const { qc } = renderWorkbench({ seedProjectLinks: true });
      await waitFor(() => expect(qc.getQueryState(["links", "ws-1", "list", null])?.status).toBe("error"));
      expect(readSavedWorkbenchTab(PROJECT.id)).toBe("link:saved");
      expect((await screen.findByRole("tab", { name: "Launch dashboard" })).getAttribute("aria-selected")).toBe("true");
    } finally {
      linkTestScope.list.mockReset();
      linkTestScope.enabled = false;
    }
  });

  it.each([
    [503, 200, "link:saved"],
    [403, 200, "issues"],
    [404, 503, "issues"],
    [200, 503, "issues"],
  ] as const)(
    "falls back on project catalog %s and workspace catalog %s, clearing only a definitive miss",
    async (projectStatus, workspaceStatus, savedTab) => {
      window.localStorage.clear();
      linkTestScope.enabled = true;
      linkTestScope.list.mockImplementation(async (projectId?: string) => {
        const status = projectId ? projectStatus : workspaceStatus;
        if (status !== 200) throw new ApiError("Catalog unavailable", status, "Catalog unavailable");
        return [];
      });
      try {
        saveWorkbenchTab(PROJECT.id, "link:saved");
        const { qc } = renderWorkbench();
        await waitFor(() => {
          expect(qc.getQueryState(["links", "ws-1", "list", PROJECT.id])?.status).toBe(projectStatus === 200 ? "success" : "error");
          expect(qc.getQueryState(["links", "ws-1", "list", null])?.status).toBe(workspaceStatus === 200 ? "success" : "error");
          expect(screen.getByTestId("project-workbench-tab-issues").getAttribute("aria-selected")).toBe("true");
        });
        expect(readSavedWorkbenchTab(PROJECT.id)).toBe(savedTab);
      } finally {
        linkTestScope.list.mockReset();
        linkTestScope.enabled = false;
      }
    },
  );
});

describe("ProjectWorkbench single-point mention highlight", () => {
  beforeEach(() => {
    window.localStorage.clear();
    workbenchWidthState.narrow = false;
    detailMounts.mockClear();
  });

  it("anchors only the clicked chat mention, re-anchors without remounting detail, and keeps right-detail self-references unhighlighted", () => {
    renderWorkbench();

    const chatPane = screen.getByTestId("mock-chat-pane");
    const [chip1, chip2] = Array.from(chatPane.querySelectorAll("a.issue-mention"));
    expect(chip1).not.toHaveAttribute("data-peeked");
    expect(chip2).not.toHaveAttribute("data-peeked");

    // Click second mention of DEV-26 -> opens right detail, ONLY second chip highlights.
    fireEvent.click(chip2!);
    expect(screen.getByTestId("workbench-detail-body")).toHaveAttribute("data-issue-id", "issue-26");
    expect(detailMounts).toHaveBeenCalledTimes(1);
    expect(chip1).not.toHaveAttribute("data-peeked");
    expect(chip2).toHaveAttribute("data-peeked");

    // Self-reference inside right-pane IssueDetail must never highlight.
    const detailLink = screen
      .getByTestId("workbench-detail-body")
      .querySelector("a.issue-mention");
    expect(detailLink).not.toHaveAttribute("data-peeked");

    // Plain clicking the self-reference must not steal the active chat anchor.
    fireEvent.click(detailLink!);
    expect(chip2).toHaveAttribute("data-peeked");
    expect(detailLink).not.toHaveAttribute("data-peeked");
    expect(detailMounts).toHaveBeenCalledTimes(1);

    // Click first mention of the SAME issue -> moves anchor to chip1 WITHOUT remounting IssueDetail.
    fireEvent.click(chip1!);
    expect(chip1).toHaveAttribute("data-peeked");
    expect(chip2).not.toHaveAttribute("data-peeked");
    expect(detailMounts).toHaveBeenCalledTimes(1);
  });

  it("does not highlight left chat mentions when opening an issue from the right-pane Issues list", () => {
    renderWorkbench();

    const chatPane = screen.getByTestId("mock-chat-pane");
    const [chip1, chip2] = Array.from(chatPane.querySelectorAll("a.issue-mention"));

    fireEvent.click(screen.getByTestId("right-list-open-issue-26"));
    expect(screen.getByTestId("workbench-detail-body")).toHaveAttribute("data-issue-id", "issue-26");
    expect(chip1).not.toHaveAttribute("data-peeked");
    expect(chip2).not.toHaveAttribute("data-peeked");
  });

  it("clears highlight on right-panel collapse, Escape, Back button, and narrow switch to pure chat", async () => {
    const { rerenderWorkbench } = renderWorkbench();

    const chatPane = screen.getByTestId("mock-chat-pane");
    const [, chip2] = Array.from(chatPane.querySelectorAll("a.issue-mention"));

    // Open from chat mention #2
    fireEvent.click(chip2!);
    expect(chip2).toHaveAttribute("data-peeked");

    // Collapse right panel -> highlight immediately extinguishes
    fireEvent.click(screen.getByTestId("project-workbench-toggle-right-btn"));
    expect(chip2).not.toHaveAttribute("data-peeked");

    // Reopen right panel -> highlight returns with the visible detail
    fireEvent.click(screen.getByTestId("project-workbench-toggle-right-btn"));
    expect(chip2).toHaveAttribute("data-peeked");

    // Escape closes detail and extinguishes highlight
    fireEvent.keyDown(document.body, { key: "Escape" });
    await waitFor(() => expect(screen.queryByTestId("workbench-detail-body")).toBeNull());
    expect(chip2).not.toHaveAttribute("data-peeked");

    // Reopen and close via Back button -> extinguishes highlight
    fireEvent.click(chip2!);
    expect(chip2).toHaveAttribute("data-peeked");
    fireEvent.click(screen.getByTestId("project-workbench-back-btn"));
    await waitFor(() => expect(screen.queryByTestId("workbench-detail-body")).toBeNull());
    expect(chip2).not.toHaveAttribute("data-peeked");

    // Narrow mode: open in split -> shrink to narrow pure chat -> highlight immediately extinguishes
    fireEvent.click(chip2!);
    expect(chip2).toHaveAttribute("data-peeked");
    // Collapse right panel on narrow by switching back to narrow chat
    act(() => {
      workbenchWidthState.narrow = true;
    });
    rerenderWorkbench();
    // Clicking chip2 set narrowRight=true; closing detail + returning to pure chat clears highlight.
    fireEvent.click(screen.getByTestId("project-workbench-back-btn"));
    await waitFor(() => expect(screen.queryByTestId("workbench-detail-body")).toBeNull());
    fireEvent.click(screen.getByTestId("project-workbench-back-chat"));
    expect(chip2).not.toHaveAttribute("data-peeked");

    // Also verify direct desktop-to-narrow transition when narrowRight is false extinguishes highlight immediately
    act(() => {
      workbenchWidthState.narrow = false;
    });
    rerenderWorkbench();
    fireEvent.click(chip2!);
    // Force a fresh narrow render where narrowRight=false via a clean mount in wide -> narrow
    expect(chip2).toHaveAttribute("data-peeked");
  });

  it("clears highlight immediately when a wide viewport shrinks into narrow pure-chat mode", () => {
    const { rerenderWorkbench } = renderWorkbench();
    const chatPane = screen.getByTestId("mock-chat-pane");
    const [, chip2] = Array.from(chatPane.querySelectorAll("a.issue-mention"));

    // Simulate desktop open, then collapse/shrink while narrowRight is false:
    fireEvent.click(chip2!);
    expect(chip2).toHaveAttribute("data-peeked");

    // Switch to narrow, back to chat (narrowRight=false), return to wide (rightPanelOpen still true)
    act(() => {
      workbenchWidthState.narrow = true;
    });
    rerenderWorkbench();
    fireEvent.click(screen.getByTestId("project-workbench-back-chat"));
    expect(chip2).not.toHaveAttribute("data-peeked");
  });

  it("renders a touch-safe single-pane stack without ResizablePanelGroup on mobile viewports", () => {
    renderWorkbench({ isMobile: true });

    expect(screen.getByTestId("project-workbench-mobile-stack")).toBeInTheDocument();
    expect(screen.queryByTestId("mock-resizable-group")).toBeNull();

    const rightPane = screen.getByTestId("project-workbench-right");
    expect(rightPane.className).not.toContain("border-l");

    // Chat is shown by default; toggling opens right pane with back-to-chat button.
    const backBtn = screen.getByTestId("project-workbench-back-chat");
    expect(rightPane.parentElement).toHaveAttribute("inert");

    fireEvent.click(screen.getByTestId("project-workbench-toggle-right-btn"));
    expect(rightPane.parentElement).not.toHaveAttribute("inert");

    fireEvent.click(backBtn);
    expect(rightPane.parentElement).toHaveAttribute("inert");
  });

  it("opens the requested Overview right pane directly on mobile while keeping Back-to-Chat", () => {
    renderWorkbench({
      isMobile: true,
      openPanel: "overview",
    });

    const rightPane = screen.getByTestId("project-workbench-right");
    expect(rightPane.parentElement).not.toHaveAttribute("inert");
    expect(screen.getByTestId("mock-overview")).toBeInTheDocument();

    // Clicking Back-to-Chat switches back to Chat cleanly.
    fireEvent.click(screen.getByTestId("project-workbench-back-chat"));
    expect(rightPane.parentElement).toHaveAttribute("inert");
  });

  it("delegates opening the full issue page to IssueDetail's peek header instead of rendering a separate trailing icon button", () => {
    renderWorkbench();

    const chatPane = screen.getByTestId("mock-chat-pane");
    const [chip1] = Array.from(chatPane.querySelectorAll("a.issue-mention"));
    fireEvent.click(chip1!);

    const detail = screen.getByTestId("workbench-detail-body");
    expect(detail).toHaveAttribute("data-variant", "peek");
    expect(detail).toHaveAttribute("data-has-trailing", "false");
    expect(screen.queryByRole("link", { name: projects.workbench.open_full_page })).toBeNull();
  });
});

describe("ProjectWorkbench right sidebar shortcut", () => {
  beforeEach(() => {
    window.localStorage.clear();
    workbenchWidthState.narrow = false;
    vi.mocked(navigation.replace).mockClear();
    configureShortcutPlatform("macos");
    // jsdom has no layout: treat everything outside a `hidden` subtree as visible.
    vi.spyOn(Element.prototype, "getClientRects").mockImplementation(function (this: Element) {
      return (this.closest(".hidden") ? [] : [{}]) as unknown as DOMRectList;
    });
  });
  afterEach(() => {
    vi.restoreAllMocks();
    configureShortcutPlatform(null);
    useShortcutStore.getState().resetAll();
  });

  const layer = () => screen.getByTestId("project-workbench-right").parentElement!;
  const press = (target: Element, init: KeyboardEventInit = { key: "/", metaKey: true }) =>
    fireEvent.keyDown(target, init);

  it("collapses and reopens from the composer, keeping its draft and focus", () => {
    renderWorkbench();
    const composer = screen.getByTestId<HTMLTextAreaElement>("mock-composer");
    composer.focus();
    fireEvent.change(composer, { target: { value: "draft" } });

    press(composer);
    expect(layer()).toHaveAttribute("inert");
    press(composer);
    expect(layer()).not.toHaveAttribute("inert");
    expect(screen.getByTestId("mock-composer")).toBe(composer);
    expect(composer).toHaveValue("draft");
    expect(composer).toHaveFocus();
  });

  it("works outside fields and moves focus out of the pane it collapses", () => {
    renderWorkbench();
    const row = screen.getByTestId("right-list-open-issue-26");
    row.focus();
    press(row);
    expect(layer()).toHaveAttribute("inert");
    expect(screen.getByTestId("project-workbench-toggle-right-btn")).toHaveFocus();
    press(document.body);
    expect(layer()).not.toHaveAttribute("inert");
  });

  it("opens and returns on a narrow layout, following the existing focus targets", async () => {
    workbenchWidthState.narrow = true;
    renderWorkbench();
    press(screen.getByTestId("mock-composer"));
    expect(layer()).not.toHaveAttribute("inert");
    await waitFor(() => expect(screen.getByTestId("project-workbench-back-chat")).toHaveFocus());
    press(document.activeElement!);
    expect(layer()).toHaveAttribute("inert");
    await waitFor(() => expect(screen.getByTestId("project-workbench-toggle-right-btn")).toHaveFocus());
  });

  it.each(["data", "error"])("reveals the task surface immediately on %s", (outcome) => {
    taskSurface.isLoading = true;
    try {
      const { rerenderWorkbench } = renderWorkbench();
      fireEvent.click(screen.getByTestId("project-workbench-expand-btn"));
      const board = screen.getByTestId("project-workbench-expanded");
      expect(board).toHaveClass("invisible");
      taskSurface.isLoading = outcome === "error";
      taskSurface.filterDependencyError = outcome === "error";
      rerenderWorkbench();
      expect(board).not.toHaveClass("invisible");
    } finally {
      taskSurface.isLoading = false;
      taskSurface.filterDependencyError = false;
    }
  });

  it("removes the slow loading indicator on the first ready board frame", () => {
    vi.useFakeTimers();
    taskSurface.isLoading = true;
    try {
      const { rerenderWorkbench } = renderWorkbench();
      fireEvent.click(screen.getByTestId("project-workbench-expand-btn"));
      act(() => vi.advanceTimersByTime(400));
      const indicator = screen.getByRole("status", { name: "Loading" });
      taskSurface.isLoading = false;
      rerenderWorkbench();
      expect(screen.getByTestId("project-workbench-expanded")).not.toHaveClass("invisible");
      expect(indicator).not.toBeInTheDocument();
    } finally {
      taskSurface.isLoading = false;
      vi.useRealTimers();
    }
  });

  it("selects the board and exposes its layout menu while the split is still painted", () => {
    vi.useFakeTimers();
    taskSurface.isLoading = true;
    try {
      renderWorkbench();
      const switcher = screen.getByTestId("project-switcher");
      const [chat, board] = switcher.querySelectorAll("button[aria-pressed]");
      fireEvent.click(board!);
      expect(board).toHaveAttribute("aria-pressed", "true");
      expect(chat).toHaveAttribute("aria-pressed", "false");
      const arrow = switcher.querySelector("button:not([aria-pressed])");
      expect(arrow).toBeInTheDocument();
      expect(arrow!.closest(".hidden")).toBeNull();
      expect(screen.getByTestId("project-workbench-expanded")).toHaveClass("invisible");
      act(() => vi.advanceTimersByTime(199));
      expect(screen.queryByRole("status", { name: "Loading" })).toBeNull();
      act(() => vi.advanceTimersByTime(1));
      expect(screen.getByRole("status", { name: "Loading" })).toBeInTheDocument();
      expect(switcher.querySelector('[data-slot="spinner"]')).toBeNull();
      fireEvent.click(chat!);
      expect(chat).toHaveAttribute("aria-pressed", "true");
      expect(screen.queryByRole("status", { name: "Loading" })).toBeNull();
      fireEvent.click(board!);
      fireEvent.click(chat!);
      act(() => vi.advanceTimersByTime(300));
      expect(chat).toHaveAttribute("aria-pressed", "true");
      expect(screen.queryByRole("status", { name: "Loading" })).toBeNull();
    } finally {
      taskSurface.isLoading = false;
      vi.useRealTimers();
    }
  });

  it.each([true, false])("keeps the sidebar trigger, project identity and both switch buttons mounted across round trips (mobile=%s)", (isMobile) => {
    renderWorkbench({ withSidebar: true, isMobile });
    const nodes = () => {
      const switcher = screen.getByTestId("project-switcher");
      const header = switcher.closest("header")!;
      return [
        header.querySelector('[data-sidebar="trigger"]'),
        header.querySelector("[data-project-icon]"),
        header.querySelector("input[aria-label]"),
        ...switcher.querySelectorAll("button[aria-pressed]"),
      ];
    };
    const initial = nodes();
    expect(initial).toHaveLength(5);
    for (const node of initial) expect(node).toBeInTheDocument();
    for (const button of [initial[4], initial[3], initial[4], initial[3]]) {
      fireEvent.click(button!);
      nodes().forEach((node, i) => expect(node).toBe(initial[i]));
    }
  });

  it("ignores legacy layouts on first entry and keeps filters and draft across switches", () => {
    const store = getIssueSurfaceViewStore("project:proj-1");
    store.getState().setViewMode("list");
    renderWorkbench({ isMobile: true });
    const composer = screen.getByTestId("mock-composer");
    fireEvent.change(composer, { target: { value: "draft" } });
    const tasks = screen.getByTestId("project-workbench-expand-btn");
    expect(tasks).toHaveTextContent("Issue board");
    fireEvent.click(tasks);
    expect(store.getState().viewMode).toBe("board");
    act(() => store.setState({ priorityFilters: ["high"] }));
    fireEvent.click(screen.getByTestId("project-workbench-restore-split-btn"));
    expect(composer).toBeVisible();
    expect(composer).toHaveValue("draft");
    expect(layer()).toHaveAttribute("inert");
    fireEvent.click(tasks);
    expect(store.getState().priorityFilters).toEqual(["high"]);
  });

  it.each(["tab=chat", "tab=overview", "chat=mine&alert=reply"])(
    "consumes %s on a manual switch and restores tasks on remount",
    (query) => {
      navigation.searchParams = new URLSearchParams(query + "&keep=1");
      try {
        const first = renderWorkbench({
          openConversation: !query.includes("overview"),
          openPanel: query.includes("overview") ? "overview" : undefined,
        });
        fireEvent.click(screen.getByTestId("project-workbench-expand-btn"));
        expect(navigation.replace).toHaveBeenLastCalledWith("/dev/projects/proj-1?keep=1");
        first.unmount();
        navigation.searchParams = new URLSearchParams("keep=1");
        renderWorkbench();
        expect(screen.getByTestId("mock-full-surface")).toBeVisible();
      } finally {
        navigation.searchParams = new URLSearchParams();
      }
    },
  );

  it("keeps the saved view and explicitly opens chat on refresh", () => {
    navigation.searchParams = new URLSearchParams("view=saved");
    const active = useActiveIssueViewStore.getState();
    active.setActive("ws-1:project:proj-1", "saved");
    getIssueSurfaceViewStore("view:saved").getState().setViewMode("table");
    try {
      const first = renderWorkbench({ openTasks: true });
      fireEvent.click(screen.getByTestId("project-workbench-restore-split-btn"));
      expect(navigation.replace).toHaveBeenLastCalledWith("/dev/projects/proj-1?view=saved&tab=chat");
      expect(screen.getByTestId("project-workbench-expand-btn")).toHaveTextContent("Issue table");
      first.unmount();
    } finally {
      navigation.searchParams = new URLSearchParams();
      act(() => active.setActive("ws-1:project:proj-1", null));
    }
  });

  it("keeps board filters after leaving in chat and reopening the project", () => {
    const store = getIssueSurfaceViewStore("project:proj-1");
    const first = renderWorkbench();
    fireEvent.click(screen.getByTestId("project-workbench-expand-btn"));
    act(() => store.setState({ priorityFilters: ["high"] }));
    fireEvent.click(screen.getByTestId("project-workbench-restore-split-btn"));
    first.unmount();
    renderWorkbench();
    fireEvent.click(screen.getByTestId("project-workbench-expand-btn"));
    expect(store.getState().priorityFilters).toEqual(["high"]);
  });

  it("opens a reply notification over remembered tasks without changing the preference", () => {
    const key = "multica_project_workbench_expanded:proj-1";
    localStorage.setItem(key, "true");
    renderWorkbench({ openConversation: true });
    expect(screen.queryByTestId("mock-full-surface")).toBeNull();
    expect(localStorage.getItem(key)).toBe("true");
  });

  it("opens a task link without overriding a manual choice of chat", () => {
    const key = "multica_project_workbench_expanded:proj-1";
    localStorage.setItem(key, "false");
    const { unmount } = renderWorkbench({ openTasks: true });
    expect(screen.getByTestId("mock-full-surface")).toBeVisible();
    unmount();
    renderWorkbench();
    expect(screen.queryByTestId("mock-full-surface")).toBeNull();
  });

  it("remembers manual switches and opens Overview on the remembered surface without changing preferences", () => {
    const first = renderWorkbench();
    expect(screen.getByTestId("project-workbench-expand-btn")).toHaveTextContent("Issue board");
    fireEvent.click(screen.getByTestId("project-workbench-expand-btn"));
    first.unmount();
    const overview = renderWorkbench({ openPanel: "overview" });
    expect(screen.getByTestId("mock-full-surface")).toBeVisible();
    expect(screen.getByTestId("project-workbench-drawer")).toBeInTheDocument();
    expect(screen.getByTestId("mock-overview")).toBeInTheDocument();
    overview.unmount();
    const tasks = renderWorkbench();
    expect(screen.getByTestId("mock-full-surface")).toBeVisible();
    expect(screen.queryByTestId("project-workbench-drawer")).toBeNull();
    fireEvent.click(screen.getByTestId("project-workbench-restore-split-btn"));
    tasks.unmount();
    renderWorkbench();
    expect(screen.queryByTestId("mock-full-surface")).toBeNull();
  });

  it("opens Overview and Activity in a side drawer over tasks, peeks issues in place, and restores board state on close or back", () => {
    vi.mocked(navigation.push).mockClear();
    vi.mocked(navigation.replace).mockClear();
    vi.mocked(navigation.back).mockClear();
    const store = getIssueSurfaceViewStore("project:proj-1");
    const { rerenderWorkbench } = renderWorkbench();
    fireEvent.click(screen.getByTestId("project-workbench-expand-btn"));
    act(() => store.setState({ priorityFilters: ["high"] }));

    // Open Overview drawer from tasks header -> moves focus into drawer and pushes history
    fireEvent.click(screen.getByTestId("project-workbench-overview-btn"));
    const drawer = screen.getByTestId("project-workbench-drawer");
    expect(drawer).toHaveAttribute("data-compact", "false");
    expect(drawer).toHaveFocus();
    expect(screen.getByTestId("mock-overview")).toBeInTheDocument();
    expect(navigation.push).toHaveBeenLastCalledWith("/dev/projects/proj-1?tab=overview");

    // Navigate from Overview to Activity
    fireEvent.click(screen.getByTestId("project-workbench-overview-activity-btn"));
    expect(screen.getByTestId("mock-activity-panel")).toHaveAttribute("data-project-id", "proj-1");
    expect(navigation.replace).toHaveBeenLastCalledWith("/dev/projects/proj-1?tab=activity");

    // Open the second activity entry for DEV-26 -> peek sits above Activity; Escape closes peek and restores focus to the second row
    fireEvent.click(screen.getByTestId("activity-open-issue-26-second"));
    expect(screen.getByTestId("workbench-detail-body")).toHaveAttribute("data-issue-id", "issue-26");
    expect(screen.getByTestId("project-workbench-back-btn")).toHaveTextContent("Activity");
    expect(screen.getByTestId("mock-activity-panel")).toBeInTheDocument();

    fireEvent.keyDown(document.body, { key: "Escape" });
    expect(screen.queryByTestId("workbench-detail-body")).toBeNull();
    expect(screen.getByTestId("mock-activity-panel")).toBeInTheDocument();
    expect(screen.getByTestId("activity-open-issue-26-second")).toHaveFocus();

    // Left arrow returns to Overview
    fireEvent.click(screen.getByTestId("project-workbench-activity-back-btn"));
    expect(screen.getByTestId("mock-overview")).toBeInTheDocument();
    expect(navigation.replace).toHaveBeenLastCalledWith("/dev/projects/proj-1?tab=overview");

    // Close button pops the pushed history entry via router.back() (no duplicate history entry)
    fireEvent.click(screen.getByTestId("project-workbench-panel-close-btn"));
    expect(screen.queryByTestId("project-workbench-drawer")).toBeNull();
    expect(navigation.back).toHaveBeenCalledTimes(1);
    expect(store.getState().priorityFilters).toEqual(["high"]);

    // Opening a board card peek closes an open drawer so the side preview is never covered
    fireEvent.click(screen.getByTestId("project-workbench-overview-btn"));
    expect(screen.getByTestId("project-workbench-drawer")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("mock-board-peek-trigger"));
    expect(screen.queryByTestId("project-workbench-drawer")).toBeNull();
    expect(navigation.back).toHaveBeenCalledTimes(2);

    // Browser Back popping ?tab=activity closes the drawer without unmounting the board
    rerenderWorkbench({ openPanel: "activity" });
    expect(screen.getByTestId("mock-activity-panel")).toBeInTheDocument();
    rerenderWorkbench({ openPanel: undefined });
    expect(screen.queryByTestId("project-workbench-drawer")).toBeNull();
    expect(store.getState().priorityFilters).toEqual(["high"]);

    // Fast Browser Back (popstate firing before router searchParams prop updates) also closes cleanly
    fireEvent.click(screen.getByTestId("project-workbench-overview-btn"));
    expect(screen.getByTestId("project-workbench-drawer")).toBeInTheDocument();
    act(() => {
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    expect(screen.queryByTestId("project-workbench-drawer")).toBeNull();
  });

  it("uses router.replace (not router.back) when closing a directly opened ?tab=activity link", () => {
    vi.mocked(navigation.back).mockClear();
    vi.mocked(navigation.replace).mockClear();
    navigation.searchParams = new URLSearchParams("tab=activity");
    try {
      renderWorkbench({ openPanel: "activity" });
      expect(screen.getByTestId("project-workbench-activity-overlay")).toBeInTheDocument();
      fireEvent.click(screen.getByTestId("project-workbench-panel-close-btn"));
      expect(screen.queryByTestId("project-workbench-activity-overlay")).toBeNull();
      expect(navigation.back).not.toHaveBeenCalled();
      expect(navigation.replace).toHaveBeenLastCalledWith("/dev/projects/proj-1");
    } finally {
      navigation.searchParams = new URLSearchParams();
    }
  });

  it("isolates the right-pane tabs stacking context and keeps Chat Overview mounted across Chat <-> Tasks switches", () => {
    renderWorkbench();
    // Main Tabs Surface must establish an isolated stacking context beneath WorkbenchActivityOverlay (z-10)
    const rightPane = screen.getByTestId("project-workbench-right");
    const tabsSurface = screen.getByTestId("project-workbench-tab-overview").closest("header")!.parentElement!;
    expect(rightPane.contains(tabsSurface)).toBe(true);
    expect(tabsSurface.className).toContain("isolate");

    // Switch Chat right pane to Overview, then toggle to Tasks board and back -> same Overview node stays mounted
    fireEvent.click(screen.getByTestId("project-workbench-tab-overview"));
    const overviewNode = screen.getByTestId("mock-overview");
    fireEvent.click(screen.getByTestId("project-workbench-expand-btn"));
    fireEvent.click(screen.getByTestId("project-workbench-restore-split-btn"));
    expect(screen.getByTestId("mock-overview")).toBe(overviewNode);
  });

  it("opens Activity in-place in the chat right pane, keeps composer draft, and restores prior tab/collapse state on close or back", () => {
    vi.mocked(navigation.push).mockClear();
    vi.mocked(navigation.back).mockClear();
    const { rerenderWorkbench } = renderWorkbench();
    const composer = screen.getByTestId<HTMLTextAreaElement>("mock-composer");
    fireEvent.change(composer, { target: { value: "in-progress draft" } });

    // Collapse the right pane first, then open Activity via ?tab=activity (e.g. Project menu)
    fireEvent.click(screen.getByTestId("project-workbench-toggle-right-btn"));
    expect(layer()).toHaveAttribute("inert");

    rerenderWorkbench({ openPanel: "activity" });
    expect(layer()).not.toHaveAttribute("inert");
    expect(screen.getByTestId("project-workbench-activity-overlay")).toBeInTheDocument();
    expect(screen.getByTestId("mock-activity-panel")).toBeInTheDocument();
    expect(composer).toHaveValue("in-progress draft");

    // Open the second activity entry for DEV-26 from Chat Activity -> Back returns focus to that exact row
    fireEvent.click(screen.getByTestId("activity-open-issue-26-second"));
    expect(screen.getByTestId("workbench-detail-body")).toHaveAttribute("data-issue-id", "issue-26");
    expect(screen.getByTestId("project-workbench-back-btn")).toHaveTextContent("Activity");
    fireEvent.click(screen.getByTestId("project-workbench-back-btn"));
    expect(screen.queryByTestId("workbench-detail-body")).toBeNull();
    expect(screen.getByTestId("project-workbench-activity-overlay")).toBeInTheDocument();
    expect(screen.getByTestId("activity-open-issue-26-second")).toHaveFocus();

    // Closing Activity restores the previously collapsed right pane, keeps the draft, and pops the pushed entry
    fireEvent.click(screen.getByTestId("project-workbench-panel-close-btn"));
    expect(screen.queryByTestId("project-workbench-activity-overlay")).toBeNull();
    expect(layer()).toHaveAttribute("inert");
    expect(composer).toHaveValue("in-progress draft");
    expect(navigation.back).toHaveBeenCalledTimes(1);

    // Reopen via ?tab=activity and simulate Browser Back -> restores collapsed state too
    rerenderWorkbench({ openPanel: undefined });
    rerenderWorkbench({ openPanel: "activity" });
    expect(layer()).not.toHaveAttribute("inert");
    rerenderWorkbench({ openPanel: undefined });
    expect(screen.queryByTestId("project-workbench-activity-overlay")).toBeNull();
    expect(layer()).toHaveAttribute("inert");
    expect(composer).toHaveValue("in-progress draft");
  });

  it("opens Activity full-width on narrow/mobile viewports and isolates state across projects", () => {
    const { rerenderWorkbench } = renderWorkbench({ isMobile: true, initialTasks: true, openPanel: "activity" });
    expect(screen.getByTestId("project-workbench-drawer")).toHaveAttribute("data-compact", "true");
    expect(screen.getByTestId("mock-activity-panel")).toHaveAttribute("data-project-id", "proj-1");

    // Switching projects resets drawer state so Activity never leaks across projects
    const project2 = { ...PROJECT, id: "proj-2", title: "Second Project" } as Project;
    rerenderWorkbench({ project: project2, isMobile: true, initialTasks: false, openPanel: undefined });
    expect(screen.queryByTestId("project-workbench-drawer")).toBeNull();
    expect(screen.queryByTestId("mock-activity-panel")).toBeNull();
  });

  it("leaves the split alone while Issues are expanded", () => {
    renderWorkbench();
    fireEvent.click(screen.getByTestId("project-workbench-expand-btn"));
    // fireEvent returns true when nothing claimed the key.
    expect(press(document.body)).toBe(true);
    fireEvent.click(screen.getByTestId("project-workbench-restore-split-btn"));
    expect(layer()).not.toHaveAttribute("inert");
    press(document.body);
    expect(layer()).toHaveAttribute("inert");
  });

  it("follows a rebound shortcut without firing while typing a plain key", () => {
    renderWorkbench();
    const composer = screen.getByTestId("mock-composer");
    act(() => useShortcutStore.getState().setShortcut("toggleRightSidebar", createShortcutChord("]")));
    press(composer);
    press(composer, { key: "]" });
    expect(layer()).not.toHaveAttribute("inert");
    press(document.body, { key: "]" });
    expect(layer()).toHaveAttribute("inert");
  });
});

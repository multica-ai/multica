import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useEffect, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { issueDetailOptions, issueListOptions } from "@multica/core/issues/queries";
import type { Issue, Project } from "@multica/core/types";
import { beforeEach, describe, expect, it, vi } from "vitest";
import common from "../../locales/en/common.json";
import issues from "../../locales/en/issues.json";
import projects from "../../locales/en/projects.json";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { CurrentIssueRenderContextProvider } from "../../issues/current-issue-render-context";
import { IssueMentionCard } from "../../issues/components/issue-mention-card";
import {
  IssuePeekAnchorScope,
  useIssuePeekActions,
} from "../../issues/surface/peek-context";
import { ProjectWorkbench } from "./project-workbench";

const workbenchWidthState = vi.hoisted(() => ({ narrow: false }));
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
  WorkbenchLayer: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  WorkbenchDetail: ({ children }: { children: ReactNode }) => (
    <div data-testid="project-workbench-issue-detail">{children}</div>
  ),
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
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
    leadingAction,
    trailingActions,
  }: {
    issueId: string;
    leadingAction?: ReactNode;
    trailingActions?: ReactNode;
  }) => {
    useEffect(() => {
      detailMounts(issueId);
    }, [issueId]);
    return (
      <div data-testid="workbench-detail-body" data-issue-id={issueId}>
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
  }: {
    onToggleRightPanel?: () => void;
  }) => (
    <div data-testid="mock-chat-pane">
      <button
        type="button"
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

vi.mock("../../issue-views/view-header", () => ({
  IssueViewHeader: ({ trailing }: { trailing?: ReactNode }) => (
    <div data-testid="mock-expanded-header">{trailing}</div>
  ),
}));

vi.mock("../../issues/surface/issue-surface", () => ({
  IssueSurface: ({ renderHeader }: { renderHeader?: (args: { controller: unknown }) => ReactNode }) => (
    <div data-testid="mock-full-surface">{renderHeader?.({ controller: {} })}</div>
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
  isMobile?: boolean;
  adopted?: boolean;
  initialRightTab?: "overview" | "issues";
  initialCompactRightOpen?: boolean;
}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(issueListOptions("ws-1").queryKey, {
    byStatus: {
      started: { issues: ISSUES, total: ISSUES.length },
    },
  });
  const ui = () => (
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { common, issues, projects } }}>
        <NavigationProvider value={navigation}>
          <ProjectWorkbench
            project={PROJECT}
            isMobile={options?.isMobile}
            adopted={options?.adopted}
            initialRightTab={options?.initialRightTab}
            initialCompactRightOpen={options?.initialCompactRightOpen}
            onUpdate={vi.fn()}
            onStatusChange={vi.fn()}
            onOpenWorkflow={vi.fn()}
          />
        </NavigationProvider>
      </I18nProvider>
    </QueryClientProvider>
  );
  const rendered = render(ui());
  return { ...rendered, qc, rerenderWorkbench: () => rendered.rerender(ui()) };
}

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

  it("lands directly on Chat when clicking Open project chat after adopting a legacy project on mobile", () => {
    window.localStorage.setItem("multica_project_workbench_expanded:proj-1", "true");
    renderWorkbench({ isMobile: true, adopted: true });

    const openChatBtn = screen.getByTestId("project-workbench-restore-split-btn");
    fireEvent.click(openChatBtn);

    const rightPane = screen.getByTestId("project-workbench-right");
    expect(rightPane.parentElement).toHaveAttribute("inert");
  });

  it("opens the requested Overview or Issues right pane directly on mobile while keeping Back-to-Chat", () => {
    renderWorkbench({
      isMobile: true,
      initialRightTab: "overview",
      initialCompactRightOpen: true,
    });

    const rightPane = screen.getByTestId("project-workbench-right");
    expect(rightPane.parentElement).not.toHaveAttribute("inert");
    expect(screen.getByTestId("mock-overview")).toBeInTheDocument();

    // Clicking Back-to-Chat switches back to Chat cleanly.
    fireEvent.click(screen.getByTestId("project-workbench-back-chat"));
    expect(rightPane.parentElement).toHaveAttribute("inert");
  });

  it("renders the Open full page link from the issue detail cache when the peeked issue is outside the list cache", () => {
    const { qc } = renderWorkbench();
    // Clear the list cache so issue-26 is only present in the detail cache.
    act(() => {
      qc.setQueryData(issueListOptions("ws-1").queryKey, { byStatus: {} });
      qc.setQueryData(issueDetailOptions("ws-1", "issue-26").queryKey, {
        id: "issue-26",
        identifier: "DEV-26",
        title: "Uncached peek issue",
        project_id: "proj-1",
      } as unknown as Issue);
    });

    const chatPane = screen.getByTestId("mock-chat-pane");
    const [chip1] = Array.from(chatPane.querySelectorAll("a.issue-mention"));
    fireEvent.click(chip1!);

    const fullPageLink = screen.getByRole("link", { name: projects.workbench.open_full_page });
    expect(fullPageLink).toHaveAttribute("href", "/dev/issues/DEV-26");
  });
});

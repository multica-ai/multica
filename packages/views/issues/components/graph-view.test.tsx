// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createStore, type StoreApi } from "zustand/vanilla";
import { buildIssueStatusCatalog } from "@multica/core/issue-statuses/queries";
import {
  type IssueViewState,
  viewStoreSlice,
} from "@multica/core/issues/stores/view-store";
import { ViewStoreProvider } from "@multica/core/issues/stores/view-store-context";
import type { Issue } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { IssueContextMenuProvider } from "../actions";
import { IssuePeekActionsContext } from "../surface/peek-context";

const navigateMock = vi.hoisted(() => vi.fn());
const reducedMotionMock = vi.hoisted(() => ({ value: true }));

vi.mock("@multica/core/appearance", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/appearance")>()),
  useReducedMotion: () => reducedMotionMock.value,
}));

vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => buildIssueStatusCatalog([]),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (_type: string, id: string) => `Actor ${id}`,
  }),
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useWorkspaceSlug: () => "acme",
    useRequiredWorkspaceSlug: () => "acme",
    useWorkspacePaths: () => actual.paths.workspace("acme"),
  };
});

vi.mock("@multica/ui/components/ui/tooltip", () => ({
  Tooltip: ({ children }: { children: React.ReactNode }) => children,
  TooltipTrigger: ({ render }: { render: React.ReactNode }) => render,
  TooltipContent: ({ children }: { children: React.ReactNode }) => children,
}));

vi.mock("../../navigation", () => ({
  AppLink: ({
    children,
    href,
    className,
  }: {
    children: React.ReactNode;
    href: string;
    className?: string;
  }) => (
    <a href={href} className={className}>
      {children}
    </a>
  ),
  useNavigation: () => ({ push: navigateMock, pathname: "/acme/issues" }),
  resolveClickIntent: () => "push",
  useIntentNavigate: () => navigateMock,
}));

import { GraphView, type GraphViewProps } from "./graph-view";

function makeIssue(
  overrides: Partial<Issue> & Pick<Issue, "id" | "identifier" | "title" | "status">,
): Issue {
  return {
    workspace_id: "ws-1",
    number: 1,
    description: null,
    priority: "medium",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "user-1",
    parent_issue_id: null,
    project_id: "proj-1",
    position: 0,
    stage: null,
    start_date: null,
    due_date: null,
    metadata: {},
    properties: {},
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

const SAMPLE_ISSUES: Issue[] = [
  makeIssue({
    id: "issue-root",
    identifier: "SZ-1",
    title: "Core architecture",
    status: "in_progress",
  }),
  makeIssue({
    id: "issue-child",
    identifier: "SZ-2",
    title: "Implement layout engine",
    status: "todo",
    parent_issue_id: "issue-root",
    stage: 1,
  }),
  makeIssue({
    id: "issue-blocked",
    identifier: "SZ-3",
    title: "Wire graph interactions",
    status: "todo",
    parent_issue_id: "issue-root",
    stage: 2,
    blocked_count: 1,
    blocked_by: [
      {
        id: "issue-child",
        identifier: "SZ-2",
        title: "Implement layout engine",
        status: "todo",
        via: "manual",
        closed: false,
      },
    ],
  }),
  makeIssue({
    id: "issue-dup",
    identifier: "SZ-4",
    title: "Duplicate layout ticket",
    status: "cancelled",
    duplicate_of: {
      id: "issue-child",
      identifier: "SZ-2",
      title: "Implement layout engine",
      status: "todo",
    },
  }),
  makeIssue({
    id: "issue-orphan",
    identifier: "SZ-5",
    title: "Unconnected backlog item",
    status: "backlog",
  }),
];

function renderGraph(
  props: Partial<GraphViewProps> = {},
  setupStore?: (store: StoreApi<IssueViewState>) => void,
) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  const store = createStore<IssueViewState>()(viewStoreSlice);
  store.getState().setViewMode("graph");
  setupStore?.(store);

  const peekActions = {
    open: vi.fn(),
    toggle: vi.fn(),
    close: vi.fn(),
    publishColumns: vi.fn(),
  };

  const result = renderWithI18n(
    <QueryClientProvider client={qc}>
      <ViewStoreProvider store={store}>
        <IssueContextMenuProvider>
          <IssuePeekActionsContext.Provider value={peekActions}>
            <GraphView
              issues={SAMPLE_ISSUES}
              total={SAMPLE_ISSUES.length}
              truncated={false}
              isError={false}
              onRetry={vi.fn()}
              projectMap={new Map()}
              {...props}
            />
          </IssuePeekActionsContext.Provider>
        </IssueContextMenuProvider>
      </ViewStoreProvider>
    </QueryClientProvider>,
  );

  return { store, peekActions, ...result };
}

afterEach(() => {
  cleanup();
  navigateMock.mockClear();
  reducedMotionMock.value = true;
});

describe("GraphView", () => {
  it("renders issue nodes and all three relationship edge types", () => {
    renderGraph();

    expect(screen.getByTestId("graph-node-SZ-1")).toBeInTheDocument();
    expect(screen.getByTestId("graph-node-SZ-2")).toBeInTheDocument();
    expect(screen.getByTestId("graph-node-SZ-3")).toBeInTheDocument();
    expect(screen.getByTestId("graph-node-SZ-4")).toBeInTheDocument();
    expect(screen.getByTestId("graph-node-SZ-5")).toBeInTheDocument();

    expect(screen.getAllByTestId("graph-edge-dependency")).toHaveLength(1);
    expect(screen.getAllByTestId("graph-edge-parent")).toHaveLength(2);
    expect(screen.getAllByTestId("graph-edge-duplicate")).toHaveLength(1);
    expect(screen.getByTestId("graph-summary")).toHaveTextContent("5 nodes · 4 links");
  });

  it("toggles edge types and isolated nodes cleanly", () => {
    const { store } = renderGraph();

    // Hide dependencies
    fireEvent.click(screen.getByRole("button", { name: /Dependencies/i }));
    expect(store.getState().graphShowDependencies).toBe(false);
    expect(screen.queryAllByTestId("graph-edge-dependency")).toHaveLength(0);

    // Hide isolated issues
    fireEvent.click(screen.getByRole("button", { name: "Isolated" }));
    expect(store.getState().graphShowOrphans).toBe(false);
    expect(screen.queryByTestId("graph-node-SZ-5")).not.toBeInTheDocument();
    expect(screen.getByTestId("graph-node-SZ-1")).toBeInTheDocument();
  });

  it("opens the node inspector on click, shows grouped relations, and navigates neighbors", () => {
    const { peekActions } = renderGraph();

    fireEvent.click(screen.getByTestId("graph-node-SZ-2"));

    const inspector = screen.getByTestId("graph-node-inspector");
    expect(within(inspector).getByText("SZ-2")).toBeInTheDocument();
    expect(within(inspector).getByText("Implement layout engine")).toBeInTheDocument();
    // SZ-2 is blocking SZ-3, has parent SZ-1, and has duplicate SZ-4
    expect(within(inspector).getByText("Blocking")).toBeInTheDocument();
    expect(within(inspector).getByText("SZ-3")).toBeInTheDocument();
    expect(within(inspector).getByText("Parent issue")).toBeInTheDocument();
    expect(within(inspector).getByText("SZ-1")).toBeInTheDocument();
    expect(within(inspector).getByText("Duplicates")).toBeInTheDocument();
    expect(within(inspector).getByText("SZ-4")).toBeInTheDocument();

    // Clicking a related issue focuses that neighbor in the inspector
    fireEvent.click(within(inspector).getByRole("button", { name: /SZ-3/ }));
    expect(within(screen.getByTestId("graph-node-inspector")).getByText("Wire graph interactions")).toBeInTheDocument();

    // Clicking Peek triggers Side Peek for the selected issue
    fireEvent.click(within(screen.getByTestId("graph-node-inspector")).getByRole("button", { name: "Peek" }));
    expect(peekActions.open).toHaveBeenCalledWith("issue-blocked");

    // Closing the inspector hides it
    fireEvent.click(screen.getByRole("button", { name: "Close details" }));
    expect(screen.queryByTestId("graph-node-inspector")).not.toBeInTheDocument();
  });

  it("navigates to issue detail on double click", () => {
    renderGraph();

    fireEvent.doubleClick(screen.getByTestId("graph-node-SZ-1"));
    expect(navigateMock).toHaveBeenCalledWith("/acme/issues/SZ-1", "push", "SZ-1");
  });

  it("filters highlights via search and reports no matches cleanly", () => {
    renderGraph();
    const search = screen.getByPlaceholderText("Search graph...");

    fireEvent.change(search, { target: { value: "layout" } });
    expect(screen.getByTestId("graph-node-SZ-2")).toHaveAttribute("opacity", "1");
    expect(screen.getByTestId("graph-node-SZ-5")).toHaveAttribute("opacity", "0.18");

    fireEvent.change(search, { target: { value: "does-not-exist" } });
    expect(screen.getByText("No matching issues in graph")).toBeInTheDocument();
  });

  it("supports zoom controls and legend toggle", () => {
    renderGraph();

    const beforeZoom = screen.getByTestId("graph-zoom-percent").textContent;
    fireEvent.click(screen.getByRole("button", { name: "Zoom in" }));
    expect(screen.getByTestId("graph-zoom-percent").textContent).not.toBe(beforeZoom);

    expect(screen.getByTestId("graph-legend")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Legend" }));
    expect(screen.queryByTestId("graph-legend")).not.toBeInTheDocument();
  });

  it("offers recovery actions when all issues are hidden by graph toggles", () => {
    const onlyOrphans = [SAMPLE_ISSUES[4]!];
    renderGraph({ issues: onlyOrphans, total: 1 }, (store) => {
      store.getState().toggleGraphShowOrphans();
    });

    expect(screen.getByText("No issues shown in graph")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Show 1 isolated issue" }));
    expect(screen.getByTestId("graph-node-SZ-5")).toBeInTheDocument();
  });

  it("renders a retryable error state when loading fails", () => {
    const onRetry = vi.fn();
    renderGraph({ issues: [], total: 0, isError: true, onRetry });

    expect(screen.getByText("Failed to load the issue relationship graph.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });
});

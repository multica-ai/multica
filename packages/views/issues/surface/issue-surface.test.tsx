/**
 * @vitest-environment jsdom
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { issueKeys } from "@multica/core/issues/queries";
import { getApi, setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import {
  getIssueSurfaceViewStore,
  pruneIssueSurfaceViewStates,
} from "@multica/core/issues/stores/surface-view-store";
import type {
  AgentTask,
  Issue,
  IssueStatusEntry,
  IssueTableRowsRequest,
  ListIssuesParams,
  ListIssuesResponse,
  WorkspaceWorkingAgent,
} from "@multica/core/types";
import { IssueSurface, IssueSurfaceWithStore } from "./issue-surface";
import { createIssueStatusListStore } from "@multica/core/issue-statuses";
import { baselineFromQuery } from "@multica/core/issue-views/baseline";
import { useActiveIssueViewStore } from "@multica/core/issue-views/active-view-store";
import { setCurrentWorkspace } from "@multica/core/platform";
import { memberListOptions } from "@multica/core/workspace/queries";
import { statusTableMethodsFromLegacy } from "./status-table-test-api";

// Mutable so tests can simulate a workspace switch — the workspace layout
// does not remount its children on switch, so the surface must handle the
// wsId change itself.
const mockWsId = vi.hoisted(() => ({ current: "ws-1" }));
const mockTranslate = vi.hoisted(() => vi.fn(() => "translated"));
vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => mockWsId.current,
}));

// The list/board virtualize their rows via react-virtuoso; jsdom has no layout
// so the real Virtuoso renders nothing (and throws on its resize plumbing).
// Render items inline so these surface-level loading-semantics assertions still
// see the issues the virtualized list would show.
vi.mock("react-virtuoso", () => ({
  Virtuoso: ({ data, itemContent, components }: any) => (
    <div data-testid="virtuoso-mock">
      {(data ?? []).map((item: any, i: number) => (
        <div key={i}>{itemContent(i, item)}</div>
      ))}
      {components?.Footer ? <components.Footer /> : null}
    </div>
  ),
}));

vi.mock("@tanstack/react-virtual", () => ({
  useVirtualizer: ({ count, estimateSize }: any) => ({
    getVirtualItems: () =>
      Array.from({ length: count }, (_, index) => ({
        index,
        start: index * estimateSize(),
        end: (index + 1) * estimateSize(),
      })),
    getTotalSize: () => count * estimateSize(),
  }),
}));

const mockAuthUser = { id: "user-1", email: "test@test.com", name: "Test User" };
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector?: (state: unknown) => unknown) => {
      const state = { user: mockAuthUser, isAuthenticated: true };
      return selector ? selector(state) : state;
    },
    { getState: () => ({ user: mockAuthUser, isAuthenticated: true }) },
  ),
  registerAuthStore: vi.fn(),
  createAuthStore: vi.fn(),
}));

vi.mock("../../i18n", () => ({
  useLocale: () => "en",
  // TableView also reads `i18n.language` for its date formatting.
  useT: () => ({ t: mockTranslate, i18n: { language: "en" } }),
  useTimeAgo: () => () => "now",
}));

vi.mock("../../navigation", () => ({
  useWarmRoute: () => undefined,
  AppLink: ({ children, href, ...props }: React.ComponentProps<"a">) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
  useNavigation: () => ({ push: vi.fn(), pathname: "/" }),
  resolveClickIntent: () => "push",
  useIntentNavigate: () => () => {},
}));

vi.mock("@multica/core/paths", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/paths")>(
    "@multica/core/paths",
  );
  return {
    ...actual,
    useCurrentWorkspace: () => ({ id: "ws-1", name: "Test WS", slug: "test" }),
    useWorkspacePaths: () => actual.paths.workspace("test"),
  };
});

function makeIssue(id: string, title: string, projectId: string): Issue {
  return {
    id,
    workspace_id: "ws-1",
    number: 1,
    identifier: `MUL-${id}`,
    title,
    description: null,
    status: "todo",
    priority: "none",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "user-1",
    parent_issue_id: null,
    project_id: projectId,
    position: 1,
    stage: null,
    start_date: null,
    due_date: null,
    labels: [],
    metadata: {},
    properties: {},
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };
}

function never<T>() {
  return new Promise<T>(() => {});
}

function projectSurface(projectId: string) {
  return (
    <IssueSurface
      scope={{ type: "project", projectId }}
      modes={["list"]}
      renderHeader={() => null}
      renderLoading={() => <div data-testid="surface-loading" />}
      batchToolbar="never"
    />
  );
}

describe("IssueSurface — scope switch loading semantics", () => {
  let qc: QueryClient;

  beforeEach(() => {
    mockWsId.current = "ws-1";
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    // p1 answers immediately with one issue; p2 stays in flight forever so
    // the test can observe the in-between state after switching.
    const listIssues = vi.fn((params?: ListIssuesParams) => {
      if (params?.project_id === "p2") return never<ListIssuesResponse>();
      const issues =
        params?.status === "todo" ? [makeIssue("i1", "P1 issue", "p1")] : [];
      return Promise.resolve({ issues, total: issues.length });
    });
    setApiInstance({
      // The board pages by category, so every surface stub answers the catalog
      // read. Empty is the real shape for a workspace with no custom statuses:
      // a built-in key IS its own category. (MUL-6243)
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listIssues,
      ...statusTableMethodsFromLegacy(listIssues),
      listProjects: vi.fn(() => never()),
      getAgentTaskSnapshot: vi.fn(() => never<AgentTask[]>()),
      getChildIssueProgress: vi.fn(() => never()),
    } as unknown as ApiClient);
    pruneIssueSurfaceViewStates([]);
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    pruneIssueSurfaceViewStates([]);
    vi.restoreAllMocks();
  });

  it("renders an exact-status transient list without reading or changing the active saved view", async () => {
    const stored = getIssueSurfaceViewStore("workspace:all");
    stored.setState({ statusFilters: ["cancelled"], showSubIssues: false });
    const previous = stored.getState();
    useActiveIssueViewStore.getState().setActive("ws-1:workspace", "saved-view");
    const store = createIssueStatusListStore("todo");
    const { unmount } = render(<QueryClientProvider client={qc}>
      <IssueSurfaceWithStore store={store} baseline={baselineFromQuery({ statusFilters: ["todo"] })}
        scope={{ type: "workspace", actorKind: "all" }} modes={["list"]} renderHeader={() => null} batchToolbar="never" />
    </QueryClientProvider>);
    await screen.findByText("P1 issue");
    expect(store.getState().statusFilters).toEqual(["todo"]);
    unmount();
    expect(stored.getState()).toBe(previous);
    expect(useActiveIssueViewStore.getState().active["ws-1:workspace"]).toBe("saved-view");
    useActiveIssueViewStore.getState().setActive("ws-1:workspace", null);
  });

  it("shows loading — not the previous project's issues — while the next project is fetching", async () => {
    // Regression: the list queries use `placeholderData: keepPreviousData` to
    // keep sort/filter changes flicker-free WITHIN one surface. Without a
    // scope-keyed remount, that placeholder leaks ACROSS surfaces: switching
    // pinned projects kept rendering project A's cards (isLoading=false, so
    // no skeleton either) until project B's response landed — the "click does
    // nothing, then it snaps" bug.
    const { rerender } = render(
      <QueryClientProvider client={qc}>{projectSurface("p1")}</QueryClientProvider>,
    );

    await screen.findByText("P1 issue");

    rerender(
      <QueryClientProvider client={qc}>{projectSurface("p2")}</QueryClientProvider>,
    );

    // The switch must be honest: p2 has no data yet, so the surface is
    // loading — p1's cards must not impersonate p2.
    expect(screen.getByTestId("surface-loading")).toBeInTheDocument();
    expect(screen.queryByText("P1 issue")).not.toBeInTheDocument();
  });

  it("shows a cached project instantly on switch-back (no loading flash)", async () => {
    const { rerender } = render(
      <QueryClientProvider client={qc}>{projectSurface("p1")}</QueryClientProvider>,
    );
    await screen.findByText("P1 issue");

    rerender(
      <QueryClientProvider client={qc}>{projectSurface("p2")}</QueryClientProvider>,
    );
    expect(screen.getByTestId("surface-loading")).toBeInTheDocument();

    // Back to p1: its cache is warm, so the list renders immediately from
    // cache — remounting must not degrade the instant-switch path.
    rerender(
      <QueryClientProvider client={qc}>{projectSurface("p1")}</QueryClientProvider>,
    );
    await waitFor(() =>
      expect(screen.getByText("P1 issue")).toBeInTheDocument(),
    );
    expect(screen.queryByTestId("surface-loading")).not.toBeInTheDocument();
  });

  it("shows loading on a workspace switch even though the scope key is identical", async () => {
    // The workspace layout does NOT remount children on switch, and two
    // workspaces share the same scope key (e.g. "workspace:all") — so the
    // remount key must include wsId, or workspace A's issues impersonate
    // workspace B's while B is still fetching.
    //
    // A fresh element per render — reusing one element reference would let
    // React bail out of re-rendering the subtree entirely, and the wsId
    // change would never propagate.
    const workspaceSurface = () => (
      <IssueSurface
        scope={{ type: "workspace" }}
        modes={["list"]}
        renderHeader={() => null}
        renderLoading={() => <div data-testid="surface-loading" />}
        batchToolbar="never"
      />
    );

    const listIssues = vi.fn((params?: ListIssuesParams) => {
      const issues =
        params?.status === "todo" ? [makeIssue("i1", "WS1 issue", "p1")] : [];
      return Promise.resolve({ issues, total: issues.length });
    });
    setApiInstance({
      // The board pages by category, so every surface stub answers the catalog
      // read. Empty is the real shape for a workspace with no custom statuses:
      // a built-in key IS its own category. (MUL-6243)
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listIssues,
      ...statusTableMethodsFromLegacy(listIssues),
      listProjects: vi.fn(() => never()),
      getAgentTaskSnapshot: vi.fn(() => never<AgentTask[]>()),
      getChildIssueProgress: vi.fn(() => never()),
    } as unknown as ApiClient);

    const { rerender } = render(
      <QueryClientProvider client={qc}>{workspaceSurface()}</QueryClientProvider>,
    );
    await screen.findByText("WS1 issue");

    // Switch workspace: same scope, new wsId, and the new workspace's
    // fetches hang so the in-between state is observable.
    listIssues.mockImplementation(() => never<ListIssuesResponse>());
    mockWsId.current = "ws-2";
    rerender(
      <QueryClientProvider client={qc}>{workspaceSurface()}</QueryClientProvider>,
    );

    expect(screen.getByTestId("surface-loading")).toBeInTheDocument();
    expect(screen.queryByText("WS1 issue")).not.toBeInTheDocument();
  });
});

describe("IssueSurface — table pagination ownership", () => {
  let qc: QueryClient;
  let listIssues: ReturnType<
    typeof vi.fn<(params?: ListIssuesParams) => Promise<ListIssuesResponse>>
  >;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    listIssues = vi.fn(() => never<ListIssuesResponse>());
    mockTranslate.mockClear();
    pruneIssueSurfaceViewStates([]);
    mockWsId.current = "ws-1";
    // jsdom has no IntersectionObserver; the table footer sentinel constructs
    // one on mount. A stub that never fires keeps the sentinel inert, so the
    // structure loop is the only automatic pagination driver under test.
    vi.stubGlobal(
      "IntersectionObserver",
      class {
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    );
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    pruneIssueSurfaceViewStates([]);
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("waits for working membership, offers retry on failure, and starts only the resolved cursor root branch", async () => {
    const { getIssueSurfaceViewStore } = await import(
      "@multica/core/issues/stores/surface-view-store"
    );
    const store = getIssueSurfaceViewStore("project:pt");
    store.getState().setViewMode("table");
    if (!store.getState().agentRunningFilter) {
      store.getState().toggleAgentRunningFilter();
    }

    const runningIssues = Array.from({ length: 250 }, (_, index) => ({
      ...makeIssue(`run-${index}`, `Running ${index}`, "pt"),
      status: "in_progress" as const,
    }));
    const listIssueTableRows = vi.fn(() => never());
    let failMembership!: (reason: Error) => void;
    const getWorkspaceWorkingAgents = vi.fn(async (): Promise<WorkspaceWorkingAgent[]> =>
      runningIssues.map((issue, index) => ({
        id: `agent-${index}`,
        name: `Agent ${index}`,
        avatar_url: null,
        running_task_count: 1,
        issue_ids: [issue.id],
      })),
    ).mockImplementationOnce(() => new Promise<WorkspaceWorkingAgent[]>((_, reject) => {
      failMembership = reject;
    }));
    setApiInstance({
      // The board pages by category, so every surface stub answers the catalog
      // read. Empty is the real shape for a workspace with no custom statuses:
      // a built-in key IS its own category. (MUL-6243)
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listIssues,
      listIssueTableRows,
      listIssueTableFacets: vi.fn(() => never()),
      listProjects: vi.fn(() => never()),
      getAgentTaskSnapshot: vi.fn(() =>
        Promise.resolve(
          runningIssues.map((issue, index) => ({
            id: `task-${index}`,
            agent_id: `agent-${index}`,
            issue_id: issue.id,
            status: "running",
          })) as unknown as AgentTask[],
        ),
      ),
      getWorkspaceWorkingAgents,
      getChildIssueProgress: vi.fn(() => never()),
      listProperties: vi.fn(() => never()),
      listMembers: vi.fn(() => never()),
      listAgents: vi.fn(() => never()),
      listSquads: vi.fn(() => never()),
    } as unknown as ApiClient);

    render(
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "project", projectId: "pt" }}
          modes={["table"]}
          renderHeader={() => null}
          renderLoading={() => <div data-testid="surface-loading" />}
          batchToolbar="never"
        />
      </QueryClientProvider>,
    );

    // Unknown membership must not mount an empty Table branch or show an
    // empty-state claim. A failed initial request must provide recovery.
    expect(screen.queryByTestId("surface-loading")).not.toBeNull();
    expect(listIssueTableRows).not.toHaveBeenCalled();
    await act(async () => failMembership(new Error("offline")));
    const alert = await screen.findByRole("alert");
    expect(screen.queryByTestId("surface-loading")).toBeNull();
    expect(listIssueTableRows).not.toHaveBeenCalled();
    fireEvent.click(alert.querySelector("button")!);
    await waitFor(() => expect(listIssueTableRows).toHaveBeenCalledTimes(1));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(listIssueTableRows).toHaveBeenLastCalledWith(
      expect.objectContaining({
        group: { kind: "none" },
        group_key: null,
        parent_id: null,
        query: expect.objectContaining({
          filters: expect.objectContaining({
            working_issue_ids: runningIssues.map((issue) => issue.id),
          }),
        }),
      }),
    );
    expect(listIssues).not.toHaveBeenCalled();
  });

  it("keeps loaded rows when a continuation page reports zero", async () => {
    const { getIssueSurfaceViewStore } = await import(
      "@multica/core/issues/stores/surface-view-store"
    );
    const store = getIssueSurfaceViewStore("project:pt-pages");
    store.getState().setViewMode("table");
    const first = makeIssue("page-1", "First cursor row", "pt-pages");
    const second = makeIssue("page-2", "Second cursor row", "pt-pages");
    const listIssueTableRows = vi.fn((request: IssueTableRowsRequest) =>
      Promise.resolve(
        request.page?.cursor == null
          ? {
              query_fingerprint: "sha256:pages",
              group_key: null,
              parent_id: null,
              total: 2,
              rows: [{ issue: first, direct_child_count: 0 }],
              branch_total: 1,
              next_cursor: "cursor-2",
            }
          : {
              query_fingerprint: "sha256:pages",
              group_key: null,
              parent_id: null,
              total: 0,
              rows: [{ issue: second, direct_child_count: 0 }],
              branch_total: 1,
              next_cursor: null,
            },
      ),
    );
    setApiInstance({
      // The board pages by category, so every surface stub answers the catalog
      // read. Empty is the real shape for a workspace with no custom statuses:
      // a built-in key IS its own category. (MUL-6243)
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listIssues,
      listIssueTableRows,
      listIssueTableFacets: vi.fn(() => never()),
      listProjects: vi.fn(() => Promise.resolve([])),
      getAgentTaskSnapshot: vi.fn(() => Promise.resolve([])),
      getChildIssueProgress: vi.fn(() => Promise.resolve([])),
      listProperties: vi.fn(() => Promise.resolve({ properties: [] })),
      listMembers: vi.fn(() => Promise.resolve([])),
      listAgents: vi.fn(() => Promise.resolve([])),
      listSquads: vi.fn(() => Promise.resolve([])),
    } as unknown as ApiClient);

    // Continuation is driven by the shared footer's sentinel, the same one
    // Board / List / Swimlane use — there is no manual button to press, so the
    // observer has to actually report the footer as visible.
    vi.stubGlobal(
      "IntersectionObserver",
      class {
        private readonly callback: IntersectionObserverCallback;
        constructor(callback: IntersectionObserverCallback) {
          this.callback = callback;
        }
        observe(target: Element) {
          this.callback(
            [{ isIntersecting: true, target } as IntersectionObserverEntry],
            this as unknown as IntersectionObserver,
          );
        }
        unobserve() {}
        disconnect() {}
        takeRecords() {
          return [];
        }
        root = null;
        rootMargin = "0px";
        thresholds = [0];
      },
    );

    render(
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "project", projectId: "pt-pages" }}
          modes={["table"]}
          renderHeader={() => null}
          batchToolbar="never"
        />
      </QueryClientProvider>,
    );

    await screen.findByText("First cursor row");
    await screen.findByText("Second cursor row");
    expect(listIssueTableRows).toHaveBeenCalledWith(
      expect.objectContaining({ page: { limit: 50, cursor: "cursor-2" } }),
    );
    expect(screen.getByText("First cursor row")).toBeInTheDocument();
  });

  it("feeds loaded Table rows to the shared batch toolbar", async () => {
    const { getIssueSurfaceViewStore } = await import(
      "@multica/core/issues/stores/surface-view-store"
    );
    const store = getIssueSurfaceViewStore("project:pt-batch");
    store.getState().setViewMode("table");
    const issue = makeIssue("table-selected", "Loaded Table issue", "pt-batch");

    setApiInstance({
      // The board pages by category, so every surface stub answers the catalog
      // read. Empty is the real shape for a workspace with no custom statuses:
      // a built-in key IS its own category. (MUL-6243)
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listIssues,
      listIssueTableRows: vi.fn(() =>
        Promise.resolve({
          query_fingerprint: "sha256:table-batch",
          group_key: null,
          parent_id: null,
          total: 1,
          rows: [{ issue, direct_child_count: 0 }],
          branch_total: 1,
          next_cursor: null,
        }),
      ),
      listIssueTableFacets: vi.fn(() => never()),
      listProjects: vi.fn(() => Promise.resolve([])),
      getAgentTaskSnapshot: vi.fn(() => Promise.resolve([])),
      getChildIssueProgress: vi.fn(() => Promise.resolve([])),
      listProperties: vi.fn(() => Promise.resolve({ properties: [] })),
      listMembers: vi.fn(() => Promise.resolve([])),
      listAgents: vi.fn(() => Promise.resolve([])),
      listSquads: vi.fn(() => Promise.resolve([])),
    } as unknown as ApiClient);

    const { container } = render(
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "project", projectId: "pt-batch" }}
          modes={["table"]}
          renderHeader={() => null}
          batchToolbar="always"
        />
      </QueryClientProvider>,
    );

    await screen.findByText("Loaded Table issue");
    const checkboxes = screen.getAllByRole("checkbox");
    fireEvent.click(checkboxes[1]!);

    await waitFor(() => {
      expect(container.querySelector(".absolute.bottom-6")).not.toBeNull();
    });
  });

  it("keeps the previous Table rows painted while a new sort is loading", async () => {
    const { getIssueSurfaceViewStore } = await import(
      "@multica/core/issues/stores/surface-view-store"
    );
    const store = getIssueSurfaceViewStore("project:pt-sort-transition");
    store.getState().setViewMode("table");
    const issue = makeIssue(
      "table-sort-placeholder",
      "Table row kept during sort",
      "pt-sort-transition",
    );
    const listIssueTableRows = vi.fn((request: IssueTableRowsRequest) =>
      request.query.sort.field === "updated_at"
        ? Promise.resolve({
            query_fingerprint: "sha256:initial-sort",
            group_key: null,
            parent_id: null,
            total: 1,
            rows: [{ issue, direct_child_count: 0 }],
            branch_total: 1,
            next_cursor: null,
          })
        : never(),
    );
    setApiInstance({
      // The board pages by category, so every surface stub answers the catalog
      // read. Empty is the real shape for a workspace with no custom statuses:
      // a built-in key IS its own category. (MUL-6243)
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listIssues,
      listIssueTableRows,
      listIssueTableFacets: vi.fn(() => never()),
      listProjects: vi.fn(() => Promise.resolve([])),
      getAgentTaskSnapshot: vi.fn(() => Promise.resolve([])),
      getChildIssueProgress: vi.fn(() => Promise.resolve([])),
      listProperties: vi.fn(() => Promise.resolve({ properties: [] })),
      listMembers: vi.fn(() => Promise.resolve([])),
      listAgents: vi.fn(() => Promise.resolve([])),
      listSquads: vi.fn(() => Promise.resolve([])),
    } as unknown as ApiClient);

    render(
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "project", projectId: "pt-sort-transition" }}
          modes={["table"]}
          renderHeader={() => null}
          batchToolbar="never"
        />
      </QueryClientProvider>,
    );

    await screen.findByText("Table row kept during sort");
    act(() => store.getState().setSortBy("title"));
    await waitFor(() => expect(listIssueTableRows).toHaveBeenCalledTimes(2));
    expect(screen.getByText("Table row kept during sort")).toBeInTheDocument();
  });

  it("keeps selected Table rows in the batch universe after their group collapses", async () => {
    const { getIssueSurfaceViewStore } = await import(
      "@multica/core/issues/stores/surface-view-store"
    );
    const store = getIssueSurfaceViewStore("project:pt-collapsed-batch");
    store.getState().setViewMode("table");
    store.getState().setTableGrouping("status");
    const issue = makeIssue(
      "table-collapsed-selected",
      "Selected issue in collapsed group",
      "pt-collapsed-batch",
    );

    vi.stubGlobal(
      "IntersectionObserver",
      class {
        private readonly callback: IntersectionObserverCallback;
        constructor(callback: IntersectionObserverCallback) {
          this.callback = callback;
        }
        observe(target: Element) {
          this.callback(
            [{ isIntersecting: true, target } as IntersectionObserverEntry],
            this as unknown as IntersectionObserver,
          );
        }
        unobserve() {}
        disconnect() {}
        takeRecords() {
          return [];
        }
        root = null;
        rootMargin = "0px";
        thresholds = [0];
      },
    );

    setApiInstance({
      // The board pages by category, so every surface stub answers the catalog
      // read. Empty is the real shape for a workspace with no custom statuses:
      // a built-in key IS its own category. (MUL-6243)
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listIssues,
      listIssueTableGroups: vi.fn(() =>
        Promise.resolve({
          query_fingerprint: "sha256:collapsed-groups",
          total: 1,
          groups: [
            {
              key: "status:todo",
              value: { kind: "status", status: "todo" },
              count: 1,
            },
          ],
          next_cursor: null,
        }),
      ),
      listIssueTableRows: vi.fn(() =>
        Promise.resolve({
          query_fingerprint: "sha256:collapsed-rows",
          group_key: "status:todo",
          parent_id: null,
          total: 1,
          rows: [{ issue, direct_child_count: 0 }],
          branch_total: 1,
          next_cursor: null,
        }),
      ),
      listIssueTableFacets: vi.fn(() => never()),
      listProjects: vi.fn(() => Promise.resolve([])),
      getAgentTaskSnapshot: vi.fn(() => Promise.resolve([])),
      getChildIssueProgress: vi.fn(() => Promise.resolve([])),
      listProperties: vi.fn(() => Promise.resolve({ properties: [] })),
      listMembers: vi.fn(() => Promise.resolve([])),
      listAgents: vi.fn(() => Promise.resolve([])),
      listSquads: vi.fn(() => Promise.resolve([])),
    } as unknown as ApiClient);

    const { container } = render(
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "project", projectId: "pt-collapsed-batch" }}
          modes={["table"]}
          renderHeader={() => null}
          batchToolbar="always"
        />
      </QueryClientProvider>,
    );

    await screen.findByText("Selected issue in collapsed group");
    fireEvent.click(screen.getAllByRole("checkbox")[1]!);
    await waitFor(() => {
      expect(container.querySelector(".absolute.bottom-6")).not.toBeNull();
    });

    fireEvent.click(screen.getByRole("button", { name: "translated1" }));
    await waitFor(() => {
      expect(screen.queryByText("Selected issue in collapsed group")).toBeNull();
    });
    expect(container.querySelector(".absolute.bottom-6")).not.toBeNull();
  });
});

// MUL-5525. A surface whose filters match nothing is not an empty surface.
// Every caller's own empty copy ("No issues linked — create one") describes the
// UNFILTERED case, so the shared filtered state has to win before `renderEmpty`
// runs. The agents-working chip is the most common way into this state.
describe("IssueSurface — filtered empty state", () => {
  const listIssues = vi.fn<() => Promise<ListIssuesResponse>>();
  let qc: QueryClient;

  beforeEach(() => {
    mockWsId.current = "ws-1";
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    // Resolve `t(($) => $.a.b)` to "a.b" so copy can be asserted by key
    // without loading the locale bundles into this suite.
    mockTranslate.mockImplementation(((...args: unknown[]) => {
      const path: string[] = [];
      const probe: unknown = new Proxy(() => {}, {
        get: (_target, property) => {
          path.push(String(property));
          return probe;
        },
      });
      (args[0] as (value: unknown) => unknown)(probe);
      return path.join(".");
    }) as unknown as () => string);
    listIssues.mockResolvedValue({ issues: [], total: 0 });
    setApiInstance({
      // The board pages by category, so every surface stub answers the catalog
      // read. Empty is the real shape for a workspace with no custom statuses:
      // a built-in key IS its own category. (MUL-6243)
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listIssues,
      ...statusTableMethodsFromLegacy(listIssues),
      listProjects: vi.fn(() => never()),
      getAgentTaskSnapshot: vi.fn(() => never<AgentTask[]>()),
      getWorkspaceWorkingAgents: vi.fn(() => Promise.resolve([])),
      getChildIssueProgress: vi.fn(() => never()),
      listIssueUnread: vi.fn(() => Promise.resolve([])),
      listSubscribedIssueIds: vi.fn(() => Promise.resolve([])),
      listIssueViews: vi.fn(() => Promise.resolve([])),
    } as unknown as ApiClient);
    pruneIssueSurfaceViewStates([]);
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    pruneIssueSurfaceViewStates([]);
    useActiveIssueViewStore.getState().setActive("ws-1:workspace", null);
    mockTranslate.mockImplementation(() => "translated");
    vi.restoreAllMocks();
  });

  function filteredSurface() {
    return (
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "project", projectId: "pf" }}
          modes={["list"]}
          renderHeader={({ controller }) => controller.isRefreshing ? <span data-testid="refreshing" /> : null}
          batchToolbar="never"
        />
      </QueryClientProvider>
    );
  }

  it.each([false, true])("keeps the empty node during a same-query refresh (filtered=%s)", async (filtered) => {
    if (filtered) getIssueSurfaceViewStore("project:pf").getState().toggleAgentRunningFilter();
    render(filteredSurface());
    const title = filtered ? "filtered_empty.title" : "detail.empty_issues_title";
    const node = await screen.findByText(title);
    const pending = Promise.withResolvers<ListIssuesResponse>();
    listIssues.mockReturnValue(pending.promise);
    void qc.invalidateQueries({ queryKey: issueKeys.tableAll("ws-1") });
    await screen.findByTestId("refreshing");
    expect(screen.getByText(title)).toBe(node);
    pending.resolve({ issues: [], total: 0 });
    await waitFor(() => expect(screen.queryByTestId("refreshing")).toBeNull());
    expect(screen.getByText(title)).toBe(node);
  });

  it("says the filters hid everything instead of offering to create the first issue", async () => {
    const store = getIssueSurfaceViewStore("project:pf");
    act(() => store.getState().toggleAgentRunningFilter());

    render(filteredSurface());

    await screen.findByText("filtered_empty.title");
    expect(screen.getByRole("button", { name: "filtered_empty.clear_button" })).toBeEnabled();
    // The project's own "nothing linked yet" copy would be a lie here.
    expect(screen.queryByText("detail.empty_issues_title")).toBeNull();
  });

  it("clears exactly the filters it blamed, then hands the surface back", async () => {
    const store = getIssueSurfaceViewStore("project:pf");
    act(() => store.getState().toggleAgentRunningFilter());

    render(filteredSurface());

    await screen.findByText("filtered_empty.title");
    fireEvent.click(
      screen.getByRole("button", { name: "filtered_empty.clear_button" }),
    );

    expect(store.getState().agentRunningFilter).toBe(false);
    await screen.findByText("detail.empty_issues_title");
    expect(screen.queryByText("filtered_empty.title")).toBeNull();
  });

  it("keeps the unfiltered empty state when no filter is active", async () => {
    render(filteredSurface());

    await screen.findByText("detail.empty_issues_title");
    expect(screen.queryByText("filtered_empty.title")).toBeNull();
  });

  function subscribedViewSurface() {
    useActiveIssueViewStore.getState().setActive("ws-1:workspace", "subscribed");
    return (
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "workspace", actorKind: "all" }}
          modes={["list"]}
          renderHeader={() => null}
          batchToolbar="never"
        />
      </QueryClientProvider>
    );
  }

  it.each(["board", "list"] as const)(
    "requests the default and custom finished branches in the No project %s",
    async (mode) => {
      const statuses = [
        ["done", "done"], ["released", "done"],
        ["cancelled", "closed"], ["retired", "closed"],
      ] as const;
      const catalog: IssueStatusEntry[] = statuses.map(([key, category], position) => ({
        id: key, workspace_id: "ws-1", key, name: key, category,
        is_system: key === "done" || key === "cancelled", position,
        description: "", color: "#888888", archived_at: null, created_at: "", updated_at: "",
      }));
      vi.spyOn(getApi(), "listIssueStatuses").mockResolvedValue({
        statuses: catalog, categories: [], total: catalog.length,
      });
      const rows = vi.spyOn(getApi(), "listIssueTableRows");
      useActiveIssueViewStore.getState().setActive("ws-1:workspace", "no_project");
      render(
        <QueryClientProvider client={qc}>
          <IssueSurface
            scope={{ type: "workspace", actorKind: "agents" }}
            modes={[mode]}
            renderHeader={() => null}
            batchToolbar="never"
          />
        </QueryClientProvider>,
      );

      await waitFor(() => {
        const branches = rows.mock.calls.map(([request]) => request.group_key);
        expect(branches).toEqual(expect.arrayContaining(statuses.map(([key]) => `status:${key}`)));
      });
      for (const [{ query }] of rows.mock.calls) {
        expect(query.scope).toEqual({ kind: "workspace", assignee_types: ["agent", "squad"] });
        expect(query.filters.include_no_project).toBe(true);
        expect(query.filters.project_ids).toBeUndefined();
      }
    },
  );

  it("keeps No project outside editable filters and restores the original issues window", async () => {
    const active = useActiveIssueViewStore.getState();
    const ordinary = getIssueSurfaceViewStore("workspace:agents");
    ordinary.setState({ projectFilters: ["original"] });
    const query = () => JSON.parse(screen.getByTestId("query").textContent!);
    render(
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "workspace", actorKind: "agents" }}
          modes={["list"]}
          renderHeader={({ controller }) => (
            <output data-testid="query">{JSON.stringify(controller.tableQuerySpec)}</output>
          )}
          batchToolbar="never"
        />
      </QueryClientProvider>,
    );
    const previous = query();
    expect(previous.filters.project_ids).toEqual(["original"]);
    act(() => active.setActive("ws-1:workspace", "no_project"));
    const store = getIssueSurfaceViewStore("view:no_project");
    act(() => store.setState({
      projectFilters: ["other"],
      includeNoProject: false,
      negatedFilters: ["project"],
      priorityFilters: ["high"],
    }));
    expect(query().filters).toMatchObject({ include_no_project: true, priorities: ["high"] });
    expect(query().filters.project_ids).toBeUndefined();
    expect(query().filters.negate).toBeUndefined();

    act(() => store.getState().enterAdvancedFilter());
    expect(query().filters.include_no_project).toBe(true);
    expect(query().filters.advanced.children).toEqual([
      expect.objectContaining({ field: "priorities", values: ["high"] }),
    ]);
    fireEvent.click(await screen.findByRole("button", { name: "filtered_empty.clear_button" }));
    expect(query().filters.include_no_project).toBe(true);
    expect(query().filters.advanced).toBeUndefined();
    act(() => active.setActive("ws-1:workspace", null));
    expect(query()).toEqual(previous);
  });

  it("keeps a built-in view's condition when its filters are cleared", async () => {
    const store = getIssueSurfaceViewStore("view:subscribed");
    act(() => store.setState({ relationFilters: ["subscribed"], agentRunningFilter: true }));

    render(subscribedViewSurface());

    fireEvent.click(await screen.findByRole("button", { name: "filtered_empty.clear_button" }));
    expect(store.getState().agentRunningFilter).toBe(false);
    expect(store.getState().relationFilters).toEqual(["subscribed"]);
    await screen.findByText("filtered_empty.title");
    expect(screen.queryByRole("button", { name: "filtered_empty.clear_button" })).toBeNull();
  });

  it.each(["created_at", "updated_at"] as const)(
    "clears %s with other user filters while preserving the built-in view's condition and display",
    async (field) => {
      const store = getIssueSurfaceViewStore("view:subscribed");
      act(() => store.setState({
        dateFilter: { field, from: "2026-01-01", to: "2026-01-02" },
        priorityFilters: ["high"],
        agentRunningFilter: true,
        sortBy: "title",
        sortDirection: "asc",
        showSubIssues: false,
      }));

      render(subscribedViewSurface());

      fireEvent.click(await screen.findByRole("button", { name: "filtered_empty.clear_button" }));

      expect(store.getState()).toMatchObject({
        dateFilter: null,
        priorityFilters: [],
        agentRunningFilter: false,
        relationFilters: ["subscribed"],
        sortBy: "title",
        sortDirection: "asc",
        showSubIssues: false,
      });
      await waitFor(() =>
        expect(screen.queryByRole("button", { name: "filtered_empty.clear_button" })).toBeNull(),
      );
    },
  );

  it("clears a date interval on an ordinary surface without adding a relation", async () => {
    const store = getIssueSurfaceViewStore("project:pf");
    act(() => store.getState().setDateFilter({ field: "created_at", from: "2026-01-01", to: "2026-01-02" }));

    render(filteredSurface());

    fireEvent.click(await screen.findByRole("button", { name: "filtered_empty.clear_button" }));

    expect(store.getState().dateFilter).toBeNull();
    expect(store.getState().relationFilters).toEqual([]);
    await screen.findByText("detail.empty_issues_title");
  });

  it("keeps a built-in view's condition when a workspace switch reloads its state", async () => {
    setCurrentWorkspace("acme", "ws-1");
    const store = getIssueSurfaceViewStore("view:subscribed");
    render(subscribedViewSurface());
    await screen.findByText("filtered_empty.title");

    // The next workspace has no saved state for this view, so the reload
    // resets the store to defaults, without the relation.
    await act(async () => {
      setCurrentWorkspace("beta", "ws-1");
      await new Promise((resolve) => setTimeout(resolve, 20));
    });

    expect(store.getState().relationFilters).toEqual(["subscribed"]);
    setCurrentWorkspace(null, null);
  });

  it("restores a built-in view's condition from state saved without it, and un-negates it", async () => {
    const store = getIssueSurfaceViewStore("view:subscribed");
    act(() => store.setState({ relationFilters: [], negatedFilters: ["relation"] }));

    render(subscribedViewSurface());

    await screen.findByText("filtered_empty.title");
    expect(store.getState().relationFilters).toEqual(["subscribed"]);
    expect(store.getState().negatedFilters).toEqual([]);
  });

  it("keeps a built-in view to exactly its relations: another one would widen it", async () => {
    const store = getIssueSurfaceViewStore("view:subscribed");
    render(subscribedViewSurface());
    await screen.findByText("filtered_empty.title");

    act(() => store.getState().toggleRelationFilter("assigned"));

    expect(store.getState().relationFilters).toEqual(["subscribed"]);
  });

  it("seeds Working with no hidden statuses on first open so running Done and Cancelled issues stay visible", async () => {
    useActiveIssueViewStore.getState().setActive("ws-1:workspace", "working");
    render(
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "workspace", actorKind: "all" }}
          modes={["list"]}
          renderHeader={() => null}
          batchToolbar="never"
        />
      </QueryClientProvider>,
    );

    const store = getIssueSurfaceViewStore("view:working");
    await waitFor(() => expect(store.getState().agentRunningFilter).toBe(true));
    expect(store.getState().hiddenStatuses).toEqual([]);
  });

  it("keeps Working to running agents: adding idle would list every issue", async () => {
    const store = getIssueSurfaceViewStore("view:working");
    useActiveIssueViewStore.getState().setActive("ws-1:workspace", "working");
    render(
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "workspace", actorKind: "all" }}
          modes={["list"]}
          renderHeader={() => null}
          batchToolbar="never"
        />
      </QueryClientProvider>,
    );
    await waitFor(() => expect(store.getState().agentRunningFilter).toBe(true));

    act(() => store.setState({ agentIdleFilter: true }));

    expect(store.getState()).toMatchObject({ agentRunningFilter: true, agentIdleFilter: false });
  });

  it("puts back the agent filter Working is defined by", async () => {
    const store = getIssueSurfaceViewStore("view:working");
    act(() => store.setState({ agentRunningFilter: false, agentIdleFilter: true }));
    useActiveIssueViewStore.getState().setActive("ws-1:workspace", "working");

    render(
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "workspace", actorKind: "all" }}
          modes={["list"]}
          renderHeader={() => null}
          batchToolbar="never"
        />
      </QueryClientProvider>,
    );

    await waitFor(() => expect(store.getState()).toMatchObject({ agentRunningFilter: true, agentIdleFilter: false }));
  });
});

/**
 * The status catalog is server state, so it can fail. A CUSTOM status filter
 * cannot be routed to a column without it, so row fetching is suspended — which
 * means every other branch of the surface would render an unexplained empty
 * view. The user has to see WHY and be able to do something about it.
 */
describe("IssueSurface — status catalog failure", () => {
  let qc: QueryClient;

  function installApi(listIssueStatuses: () => Promise<unknown>) {
    rowRequests.length = 0;
    const listIssues = vi.fn(() => Promise.resolve({ issues: [], total: 0 }));
    const tableMethods = statusTableMethodsFromLegacy(listIssues);
    setApiInstance({
      listIssueStatuses,
      listIssues,
      ...tableMethods,
      listIssueTableRows: vi.fn((request: IssueTableRowsRequest) => {
        rowRequests.push(request);
        return tableMethods.listIssueTableRows(request);
      }),
      listProjects: vi.fn(() => never()),
      getAgentTaskSnapshot: vi.fn(() => never<AgentTask[]>()),
      getChildIssueProgress: vi.fn(() => never()),
    } as unknown as ApiClient);
  }

  const rowRequests: IssueTableRowsRequest[] = [];

  const QA_ENTRY = {
    id: "s-qa",
    workspace_id: "ws-1",
    key: "qa",
    name: "QA",
    description: "",
    category: "in_progress" as const,
    color: "#ff0000",
    is_system: false,
    position: 1,
    archived_at: null,
    created_at: "",
    updated_at: "",
  };

  beforeEach(() => {
    mockWsId.current = "ws-1";
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    pruneIssueSurfaceViewStates([]);
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    pruneIssueSurfaceViewStates([]);
    vi.restoreAllMocks();
  });

  it("shows a retryable error, and recovers fetching when the retry succeeds", async () => {
    let attempt = 0;
    installApi(() => {
      attempt += 1;
      return attempt === 1
        ? Promise.reject(new Error("catalog unavailable"))
        // The retry answers with the entry the `qa` filter needs, so a
        // recovered catalog routes it to the in_review column and fetches.
        : Promise.resolve({ statuses: [QA_ENTRY], categories: [], total: 1 });
    });

    const store = getIssueSurfaceViewStore("project:cat-fail");
    act(() => store.getState().toggleStatusFilter("qa"));

    render(
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "project", projectId: "cat-fail" }}
          modes={["list"]}
          renderHeader={() => null}
          renderLoading={() => <div data-testid="surface-loading" />}
          batchToolbar="never"
        />
      </QueryClientProvider>,
    );

    // The regression: row fetching is suspended, isLoading/isEmpty are both
    // false, and the surface fell straight through to the content branch — an
    // empty view with no explanation and no way out.
    const alert = await screen.findByRole("alert");
    expect(rowRequests).toEqual([]);
    expect(screen.queryByTestId("surface-loading")).toBeNull();

    const retry = alert.querySelector("button");
    expect(retry).not.toBeNull();

    fireEvent.click(retry!);

    // Retry succeeds → the error clears and the surface resumes fetching.
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
    await waitFor(() => expect(rowRequests.length).toBeGreaterThan(0));
  });

  // The stale-data RULE lives in status-behavior.test.ts ("keeps resolving from
  // a cached catalog when a refetch fails"); this is the wiring check that the
  // surface actually honours it end to end.
  it("keeps using the last successful catalog when a refetch fails", async () => {
    let attempt = 0;
    installApi(() => {
      attempt += 1;
      return attempt === 1
        ? Promise.resolve({ statuses: [QA_ENTRY], categories: [], total: 1 })
        : Promise.reject(new Error("refetch failed"));
    });

    const store = getIssueSurfaceViewStore("project:cat-stale");
    act(() => store.getState().toggleStatusFilter("qa"));

    render(
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "project", projectId: "cat-stale" }}
          modes={["list"]}
          renderHeader={() => null}
          renderLoading={() => <div data-testid="surface-loading" />}
          batchToolbar="never"
        />
      </QueryClientProvider>,
    );

    await waitFor(() => expect(rowRequests.length).toBeGreaterThan(0));
    const before = rowRequests.length;

    await act(async () => {
      await qc.refetchQueries({ queryKey: ["issue-statuses", "ws-1"] }).catch(() => {});
    });

    // Precondition: the refetch really did fail, and the cached catalog
    // survived it. Without this the assertions below would pass vacuously.
    const state = qc.getQueryState(["issue-statuses", "ws-1", "list"]);
    expect(state?.status).toBe("error");
    expect(state?.data).toBeDefined();

    // Still no blocking error, and the surface never stopped fetching.
    expect(screen.queryByRole("alert")).toBeNull();
    expect(rowRequests.length).toBeGreaterThanOrEqual(before);
  });
});

describe("IssueSurface — guest create affordances (MUL-9420)", () => {
  let qc: QueryClient;

  function seedRole(role: "member" | "guest") {
    qc.setQueryData(memberListOptions("ws-1").queryKey, [
      {
        id: "m-1",
        workspace_id: "ws-1",
        user_id: mockAuthUser.id,
        role,
        created_at: "2026-01-01T00:00:00Z",
        name: mockAuthUser.name,
        email: mockAuthUser.email,
        avatar_url: null,
      },
    ]);
  }

  function useIssues(issues: Issue[]) {
    const listIssues = vi.fn((params?: ListIssuesParams) => {
      const rows = params?.status === "todo" ? issues : [];
      return Promise.resolve({ issues: rows, total: rows.length } satisfies ListIssuesResponse);
    });
    setApiInstance({
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listIssues,
      ...statusTableMethodsFromLegacy(listIssues),
      listProjects: vi.fn(() => never()),
      listMembers: vi.fn(() => never()),
      getAgentTaskSnapshot: vi.fn(() => never<AgentTask[]>()),
      getWorkspaceWorkingAgents: vi.fn(() => Promise.resolve([])),
      getChildIssueProgress: vi.fn(() => never()),
      listIssueUnread: vi.fn(() => Promise.resolve([])),
      listSubscribedIssueIds: vi.fn(() => Promise.resolve([])),
      listIssueViews: vi.fn(() => Promise.resolve([])),
    } as unknown as ApiClient);
  }

  beforeEach(() => {
    mockWsId.current = "ws-1";
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    // Resolve `t(($) => $.a.b)` to "a.b" so controls can be found by key.
    mockTranslate.mockImplementation(((...args: unknown[]) => {
      const path: string[] = [];
      const probe: unknown = new Proxy(() => {}, {
        get: (_target, property) => {
          path.push(String(property));
          return probe;
        },
      });
      (args[0] as (value: unknown) => unknown)(probe);
      return path.join(".");
    }) as unknown as () => string);
    pruneIssueSurfaceViewStates([]);
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    pruneIssueSurfaceViewStates([]);
    mockTranslate.mockImplementation(() => "translated");
    vi.restoreAllMocks();
  });

  function surface(renderEmpty?: (context: { canCreate: boolean }) => React.ReactNode) {
    return (
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "project", projectId: "pg" }}
          modes={["list"]}
          renderHeader={() => null}
          renderEmpty={renderEmpty}
          batchToolbar="never"
        />
      </QueryClientProvider>
    );
  }

  it("offers a member the empty state's create actions", async () => {
    useIssues([]);
    seedRole("member");
    render(surface());

    await screen.findByText("detail.empty_issues_title");
    expect(screen.getByRole("button", { name: "detail.empty_issues_new_button" })).toBeInTheDocument();
  });

  it("drops the empty state's create actions for a guest", async () => {
    useIssues([]);
    seedRole("guest");
    render(surface());

    await screen.findByText("detail.empty_issues_title");
    expect(screen.queryByRole("button", { name: "detail.empty_issues_new_button" })).toBeNull();
    expect(screen.queryByRole("button", { name: "detail.empty_issues_add_existing" })).toBeNull();
  });

  it("tells a page's own empty state that a guest cannot create", async () => {
    useIssues([]);
    seedRole("guest");
    const renderEmpty = vi.fn(({ canCreate }: { canCreate: boolean }) => (
      <div data-testid="custom-empty">{String(canCreate)}</div>
    ));
    render(surface(renderEmpty));

    expect(await screen.findByTestId("custom-empty")).toHaveTextContent("false");
  });

  it("hides the list group's add-issue button from a guest only", async () => {
    useIssues([makeIssue("g1", "Guest-visible issue", "pg")]);
    seedRole("member");
    const { unmount } = render(surface());
    await screen.findByText("Guest-visible issue");
    expect(screen.getAllByRole("button", { name: "list.add_issue_tooltip" }).length).toBeGreaterThan(0);
    unmount();

    seedRole("guest");
    render(surface());
    await screen.findByText("Guest-visible issue");
    expect(screen.queryByRole("button", { name: "list.add_issue_tooltip" })).toBeNull();
  });
});

describe("IssueSurface — date presets", () => {
  const rowRequests: IssueTableRowsRequest[] = [];

  beforeEach(() => {
    mockWsId.current = "ws-1";
    rowRequests.length = 0;
    const listIssues = vi.fn(() => Promise.resolve({ issues: [], total: 0 }));
    const tableMethods = statusTableMethodsFromLegacy(listIssues);
    setApiInstance({
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listIssues,
      ...tableMethods,
      listIssueTableRows: vi.fn((request: IssueTableRowsRequest) => {
        rowRequests.push(request);
        return tableMethods.listIssueTableRows(request);
      }),
      listProjects: vi.fn(() => never()),
      getAgentTaskSnapshot: vi.fn(() => never<AgentTask[]>()),
      getChildIssueProgress: vi.fn(() => never()),
    } as unknown as ApiClient);
    pruneIssueSurfaceViewStates([]);
  });

  afterEach(() => {
    cleanup();
    pruneIssueSurfaceViewStates([]);
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("lists a saved Today against the viewer's current day", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date(2026, 11, 2, 9, 30));
    const store = getIssueSurfaceViewStore("project:p1");
    act(() => store.getState().setDateFilter({ field: "created_at", preset: "today" }));

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(<QueryClientProvider client={qc}>{projectSurface("p1")}</QueryClientProvider>);

    await waitFor(() => expect(rowRequests.length).toBeGreaterThan(0));
    expect(rowRequests.every((request) => request.query.filters.date !== undefined)).toBe(true);
    expect(rowRequests[0]!.query.filters.date).toEqual({
      field: "created_at",
      start: new Date(2026, 11, 2).toISOString(),
      end: new Date(2026, 11, 3).toISOString(),
    });
    qc.clear();
  });
});

describe("IssueSurface — expanding a collapsed list status group (MUL-11745)", () => {
  beforeEach(() => {
    mockWsId.current = "ws-1";
    pruneIssueSurfaceViewStates([]);
  });

  afterEach(() => {
    cleanup();
    pruneIssueSurfaceViewStates([]);
    vi.restoreAllMocks();
  });

  it("keeps ListView mounted with inline section loading instead of flashing the full-surface skeleton", async () => {
    const todoIssue: Issue = { ...makeIssue("todo-1", "Active task", "p-collapse"), status: "todo" };
    const doneIssue: Issue = { ...makeIssue("done-1", "Finished task", "p-collapse"), status: "done" };

    let resolveDone!: (value: {
      query_fingerprint: string;
      group_key: string;
      parent_id: null;
      total: number;
      rows: Array<{ issue: Issue; direct_child_count: number }>;
      branch_total: number;
      next_cursor: null;
    }) => void;

    setApiInstance({
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listIssues: vi.fn(() => Promise.resolve({ issues: [], total: 0 })),
      listIssueTableFacets: vi.fn(async () => ({
        query_fingerprint: "fp-collapse",
        total: 2,
        facets: [
          {
            kind: "status",
            values: [
              { key: "todo", count: 1 },
              { key: "done", count: 1 },
            ],
          },
        ],
      })),
      listIssueTableRows: vi.fn((request: IssueTableRowsRequest) => {
        if (request.group_key === "status:done") {
          return new Promise<Awaited<ReturnType<ApiClient["listIssueTableRows"]>>>((resolve) => {
            resolveDone = resolve;
          });
        }
        const rows =
          request.group_key === "status:todo"
            ? [{ issue: todoIssue, direct_child_count: 0 }]
            : [];
        return Promise.resolve({
          query_fingerprint: "fp-collapse",
          group_key: request.group_key ?? null,
          parent_id: null,
          total: rows.length,
          rows,
          branch_total: rows.length,
          next_cursor: null,
        });
      }),
      listProjects: vi.fn(() => never()),
      getAgentTaskSnapshot: vi.fn(() => never<AgentTask[]>()),
      getWorkspaceWorkingAgents: vi.fn(() => Promise.resolve([])),
      getChildIssueProgress: vi.fn(() => never()),
      listIssueUnread: vi.fn(() => Promise.resolve([])),
      listSubscribedIssueIds: vi.fn(() => Promise.resolve([])),
      listIssueViews: vi.fn(() => Promise.resolve([])),
    } as unknown as ApiClient);

    const store = getIssueSurfaceViewStore("project:p-collapse");
    act(() => {
      store.setState({ viewMode: "list", listCollapsedStatuses: ["done"] });
    });

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    const { container } = render(
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "project", projectId: "p-collapse" }}
          modes={["list"]}
          compact
          renderHeader={() => null}
          renderLoading={() => <div data-testid="surface-loading" />}
          batchToolbar="never"
        />
      </QueryClientProvider>,
    );

    await screen.findByText("Active task");
    const scrollerBefore = container.querySelector('[data-tab-scroll-root="list"]');
    expect(scrollerBefore).not.toBeNull();

    // Expand collapsed Done while its first fetch is still in flight.
    const doneTrigger = container.querySelector<HTMLButtonElement>(
      '[data-status="done"] button[aria-expanded]',
    );
    expect(doneTrigger).not.toBeNull();
    fireEvent.click(doneTrigger!);

    // Surface must NOT unmount into the full-surface loading skeleton.
    expect(screen.queryByTestId("surface-loading")).toBeNull();
    expect(container.querySelector('[data-tab-scroll-root="list"]')).toBe(scrollerBefore);
    expect(screen.getByText("Active task")).toBeInTheDocument();
    expect(container.querySelector('[data-slot="issue-group-loading"]')).not.toBeNull();

    // Once the Done rows resolve, they render directly without unmounting ListView.
    await act(async () => {
      resolveDone({
        query_fingerprint: "fp-collapse",
        group_key: "status:done",
        parent_id: null,
        total: 1,
        rows: [{ issue: doneIssue, direct_child_count: 0 }],
        branch_total: 1,
        next_cursor: null,
      });
    });

    await screen.findByText("Finished task");
    expect(container.querySelector('[data-slot="issue-group-loading"]')).toBeNull();
    expect(container.querySelector('[data-tab-scroll-root="list"]')).toBe(scrollerBefore);

    // Collapsing and re-expanding from cache shows rows synchronously with no loading/empty flash.
    fireEvent.click(doneTrigger!);
    expect(screen.queryByText("Finished task")).toBeNull();
    fireEvent.click(doneTrigger!);
    expect(screen.getByText("Finished task")).toBeInTheDocument();

    qc.clear();
  });

  it("keeps BoardView mounted with per-column loading when unhiding a cold status column", async () => {
    const todoIssue: Issue = { ...makeIssue("todo-b1", "Visible board task", "p-board-unhide"), status: "todo" };
    const cancelledIssue: Issue = { ...makeIssue("cancel-b1", "Cancelled board task", "p-board-unhide"), status: "cancelled" };

    let resolveCancelled!: (value: {
      query_fingerprint: string;
      group_key: string;
      parent_id: null;
      total: number;
      rows: Array<{ issue: Issue; direct_child_count: number }>;
      branch_total: number;
      next_cursor: null;
    }) => void;

    setApiInstance({
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listIssues: vi.fn(() => Promise.resolve({ issues: [], total: 0 })),
      listIssueTableFacets: vi.fn(async () => ({
        query_fingerprint: "fp-board-unhide",
        total: 2,
        facets: [
          {
            kind: "status",
            values: [
              { key: "todo", count: 1 },
              { key: "cancelled", count: 1 },
            ],
          },
        ],
      })),
      listIssueTableRows: vi.fn((request: IssueTableRowsRequest) => {
        if (request.group_key === "status:cancelled") {
          return new Promise<Awaited<ReturnType<ApiClient["listIssueTableRows"]>>>((resolve) => {
            resolveCancelled = resolve;
          });
        }
        const rows =
          request.group_key === "status:todo"
            ? [{ issue: todoIssue, direct_child_count: 0 }]
            : [];
        return Promise.resolve({
          query_fingerprint: "fp-board-unhide",
          group_key: request.group_key ?? null,
          parent_id: null,
          total: rows.length,
          rows,
          branch_total: rows.length,
          next_cursor: null,
        });
      }),
      listProjects: vi.fn(() => never()),
      getAgentTaskSnapshot: vi.fn(() => never<AgentTask[]>()),
      getWorkspaceWorkingAgents: vi.fn(() => Promise.resolve([])),
      getChildIssueProgress: vi.fn(() => never()),
      listIssueUnread: vi.fn(() => Promise.resolve([])),
      listSubscribedIssueIds: vi.fn(() => Promise.resolve([])),
      listIssueViews: vi.fn(() => Promise.resolve([])),
    } as unknown as ApiClient);

    const store = getIssueSurfaceViewStore("project:p-board-unhide");
    act(() => {
      store.setState({ viewMode: "board", hiddenStatuses: ["cancelled"] });
    });

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    const { container } = render(
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "project", projectId: "p-board-unhide" }}
          modes={["board"]}
          renderHeader={() => null}
          renderLoading={() => <div data-testid="surface-loading" />}
          batchToolbar="never"
        />
      </QueryClientProvider>,
    );

    await screen.findByText("Visible board task");

    // Unhide `cancelled` while its branch fetch is still pending.
    act(() => {
      store.getState().showStatus("cancelled");
    });

    // Existing BoardView stays mounted; only the new column shows loading cards.
    expect(screen.queryByTestId("surface-loading")).toBeNull();
    expect(screen.getByText("Visible board task")).toBeInTheDocument();
    expect(container.querySelector('[data-slot="board-column-loading"]')).not.toBeNull();

    await act(async () => {
      resolveCancelled({
        query_fingerprint: "fp-board-unhide",
        group_key: "status:cancelled",
        parent_id: null,
        total: 1,
        rows: [{ issue: cancelledIssue, direct_child_count: 0 }],
        branch_total: 1,
        next_cursor: null,
      });
    });

    await screen.findByText("Cancelled board task");
    expect(container.querySelector('[data-slot="board-column-loading"]')).toBeNull();

    qc.clear();
  });

  it("queries flat rows with group=none and keeps hiddenStatuses excluded unless overridden by a positive status filter", async () => {
    const todoIssue: Issue = { ...makeIssue("flat-1", "Visible flat todo", "p-flat"), status: "todo" };
    const inProgressIssue: Issue = { ...makeIssue("flat-2", "Visible flat progress", "p-flat"), status: "in_progress" };
    const cancelledIssue: Issue = { ...makeIssue("flat-3", "Hidden flat cancelled", "p-flat"), status: "cancelled" };
    const allIssues = [todoIssue, inProgressIssue, cancelledIssue];

    const listIssueTableRows = vi.fn((request: IssueTableRowsRequest) => {
      const statuses = request.query.filters.statuses ?? [];
      const negated = request.query.filters.negate?.includes("statuses") ?? false;
      const filtered = allIssues.filter((issue) => {
        if (statuses.length === 0) return true;
        return negated ? !statuses.includes(issue.status) : statuses.includes(issue.status);
      });
      return Promise.resolve({
        query_fingerprint: "fp-flat",
        group_key: request.group_key ?? null,
        parent_id: null,
        total: filtered.length,
        rows: filtered.map((issue) => ({ issue, direct_child_count: 0 })),
        branch_total: filtered.length,
        next_cursor: null,
      });
    });

    setApiInstance({
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listIssues: vi.fn(() => Promise.resolve({ issues: [], total: 0 })),
      listIssueTableFacets: vi.fn(async () => ({
        query_fingerprint: "fp-flat",
        total: allIssues.length,
        facets: [],
      })),
      listIssueTableRows,
      listProjects: vi.fn(() => never()),
      getAgentTaskSnapshot: vi.fn(() => never<AgentTask[]>()),
      getWorkspaceWorkingAgents: vi.fn(() => Promise.resolve([])),
      getChildIssueProgress: vi.fn(() => never()),
      listIssueUnread: vi.fn(() => Promise.resolve([])),
      listSubscribedIssueIds: vi.fn(() => Promise.resolve([])),
      listIssueViews: vi.fn(() => Promise.resolve([])),
    } as unknown as ApiClient);

    const store = getIssueSurfaceViewStore("project:p-flat");
    act(() => {
      store.setState({
        viewMode: "list",
        listGrouping: "none",
        hiddenStatuses: ["cancelled"],
      });
    });

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    const { container } = render(
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "project", projectId: "p-flat" }}
          modes={["list"]}
          renderHeader={() => null}
          batchToolbar="never"
        />
      </QueryClientProvider>,
    );

    await screen.findByText("Visible flat todo");
    expect(screen.getByText("Visible flat progress")).toBeInTheDocument();
    expect(screen.queryByText("Hidden flat cancelled")).not.toBeInTheDocument();
    expect(container.querySelector('[data-slot="issue-flat-list"]')).not.toBeNull();
    expect(container.querySelector('[data-slot="issue-group-header"]')).toBeNull();

    // Verify backend request uses group=none + positive allowlist excluding hiddenStatuses.
    expect(listIssueTableRows).toHaveBeenCalledWith(
      expect.objectContaining({
        group: { kind: "none" },
        group_key: null,
        query: expect.objectContaining({
          filters: expect.objectContaining({
            statuses: expect.arrayContaining(["todo", "in_progress"]),
          }),
        }),
      }),
    );
    const flatCall = listIssueTableRows.mock.calls.find(
      ([req]) => req.group.kind === "none",
    )?.[0];
    expect(flatCall?.query.filters.statuses).not.toContain("cancelled");
    expect(flatCall?.query.filters.negate).toBeUndefined();

    // Explicit positive status filter overrides hiddenStatuses (matching grouped List).
    act(() => {
      store.getState().toggleStatusFilter("cancelled");
    });
    await screen.findByText("Hidden flat cancelled");
    expect(screen.queryByText("Visible flat todo")).not.toBeInTheDocument();

    // Negated status filter merges with hiddenStatuses.
    act(() => {
      store.setState({ statusFilters: ["todo"], negatedFilters: ["status"] });
    });
    await screen.findByText("Visible flat progress");
    expect(screen.queryByText("Visible flat todo")).not.toBeInTheDocument();
    expect(screen.queryByText("Hidden flat cancelled")).not.toBeInTheDocument();

    qc.clear();
  });

  it("shares the pre-collapse workflow-scoped visible status set across grouped and ungrouped List", async () => {
    const todoIssue: Issue = { ...makeIssue("wf-1", "Workflow todo", "p-a"), status: "todo" };
    const inProgressIssue: Issue = { ...makeIssue("wf-2", "Workflow in progress", "p-a"), status: "in_progress" };
    const blockedIssue: Issue = { ...makeIssue("wf-3", "Other project blocked", "p-b"), status: "blocked" };
    const cancelledIssue: Issue = { ...makeIssue("wf-4", "Hidden cancelled", "p-a"), status: "cancelled" };
    const allIssues = [todoIssue, inProgressIssue, blockedIssue, cancelledIssue];

    const listIssueTableRows = vi.fn((request: IssueTableRowsRequest) => {
      const statuses = request.query.filters.statuses ?? [];
      const negated = request.query.filters.negate?.includes("statuses") ?? false;
      const groupStatus =
        request.group.kind === "status" && request.group_key?.startsWith("status:")
          ? request.group_key.slice("status:".length)
          : null;
      const filtered = allIssues.filter((issue) => {
        if (groupStatus && issue.status !== groupStatus) return false;
        if (statuses.length === 0) return true;
        return negated ? !statuses.includes(issue.status) : statuses.includes(issue.status);
      });
      return Promise.resolve({
        query_fingerprint: "fp-wf-flat",
        group_key: request.group_key ?? null,
        parent_id: null,
        total: filtered.length,
        rows: filtered.map((issue) => ({ issue, direct_child_count: 0 })),
        branch_total: filtered.length,
        next_cursor: null,
      });
    });

    setApiInstance({
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      // Workspace Default workflow intentionally omits `blocked`.
      listIssueWorkflows: async () => ({
        workflows: [
          {
            id: "wf-default",
            workspace_id: "ws-1",
            name: "Default",
            is_default: true,
            steps: [
              { status_key: "backlog", position: 0 },
              { status_key: "todo", position: 1 },
              { status_key: "in_progress", position: 2 },
              { status_key: "in_review", position: 3 },
              { status_key: "done", position: 4 },
              { status_key: "cancelled", position: 5 },
            ],
          },
        ],
      }),
      listIssues: vi.fn(() => Promise.resolve({ issues: [], total: 0 })),
      listIssueTableFacets: vi.fn(async () => ({
        query_fingerprint: "fp-wf-flat",
        total: allIssues.length,
        facets: [
          {
            kind: "status",
            values: [
              { key: "todo", count: 1 },
              { key: "in_progress", count: 1 },
              { key: "blocked", count: 1 },
              { key: "cancelled", count: 1 },
            ],
          },
        ],
      })),
      listIssueTableRows,
      listProjects: vi.fn(() => never()),
      getAgentTaskSnapshot: vi.fn(() => never<AgentTask[]>()),
      getWorkspaceWorkingAgents: vi.fn(() => Promise.resolve([])),
      getChildIssueProgress: vi.fn(() => never()),
      listIssueUnread: vi.fn(() => Promise.resolve([])),
      listSubscribedIssueIds: vi.fn(() => Promise.resolve([])),
      listIssueViews: vi.fn(() => Promise.resolve([])),
    } as unknown as ApiClient);

    const store = getIssueSurfaceViewStore("workspace:all:wf-parity");
    act(() => {
      store.setState({
        viewMode: "list",
        listGrouping: "status",
        hiddenStatuses: ["cancelled"],
        listCollapsedStatuses: [],
      });
    });

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    const { container } = render(
      <QueryClientProvider client={qc}>
        <IssueSurface
          scope={{ type: "workspace", actorKind: "all" }}
          surfaceKey="workspace:all:wf-parity"
          modes={["list"]}
          renderHeader={() => null}
          batchToolbar="never"
        />
      </QueryClientProvider>,
    );

    // 1. Grouped List shows 2 issues (excludes cancelled + out-of-workflow blocked).
    await screen.findByText("Workflow todo");
    expect(screen.getByText("Workflow in progress")).toBeInTheDocument();
    expect(screen.queryByText("Other project blocked")).not.toBeInTheDocument();
    expect(screen.queryByText("Hidden cancelled")).not.toBeInTheDocument();

    // 2. Toggle to ungrouped List: keeps the exact same 2 issues, filtering before pagination.
    listIssueTableRows.mockClear();
    act(() => {
      store.getState().setListGrouping("none");
    });

    await waitFor(() => {
      expect(container.querySelector('[data-slot="issue-flat-list"]')).not.toBeNull();
      expect(screen.getByText("Workflow todo")).toBeInTheDocument();
      expect(screen.getByText("Workflow in progress")).toBeInTheDocument();
    });
    expect(screen.queryByText("Other project blocked")).not.toBeInTheDocument();
    expect(screen.queryByText("Hidden cancelled")).not.toBeInTheDocument();

    const flatReq = listIssueTableRows.mock.calls.find(([req]) => req.group.kind === "none")?.[0];
    expect(flatReq?.query.filters.statuses).toEqual([
      "backlog",
      "todo",
      "in_progress",
      "in_review",
      "done",
    ]);
    expect(flatReq?.query.filters.negate).toBeUndefined();

    // 3. Explicit positive status filter for `blocked` overrides workflow scoping and finds it.
    act(() => {
      store.setState({ statusFilters: ["blocked"], negatedFilters: [] });
    });
    await screen.findByText("Other project blocked");
    expect(screen.queryByText("Workflow todo")).not.toBeInTheDocument();

    // 4. Negated status filter ("status is not todo") excludes `todo` without bringing back `blocked` or `cancelled`.
    act(() => {
      store.setState({ statusFilters: ["todo"], negatedFilters: ["status"] });
    });
    await screen.findByText("Workflow in progress");
    expect(screen.queryByText("Workflow todo")).not.toBeInTheDocument();
    expect(screen.queryByText("Other project blocked")).not.toBeInTheDocument();
    expect(screen.queryByText("Hidden cancelled")).not.toBeInTheDocument();

    // 5. Hiding every workflow status sends zero flat row requests and stays mounted without leaking rows.
    listIssueTableRows.mockClear();
    act(() => {
      store.setState({
        statusFilters: [],
        negatedFilters: [],
        hiddenStatuses: ["backlog", "todo", "in_progress", "in_review", "done", "cancelled"],
      });
    });
    await waitFor(() => {
      expect(screen.queryByText("Workflow in progress")).not.toBeInTheDocument();
    });
    expect(
      listIssueTableRows.mock.calls.filter(([req]) => req.group.kind === "none"),
    ).toHaveLength(0);

    qc.clear();
  });
});

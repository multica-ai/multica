import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { useSidebarTreeStore } from "@multica/core/issues/stores/sidebar-tree-store";
import { builtinSidebarSource, viewSidebarSource } from "@multica/core/issues/sidebar-list";
import { issueViewContainerKey, useActiveIssueViewStore } from "@multica/core/issue-views/active-view-store";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { ViewsSection } from "./views-section";
import type { IssueViewActions } from "../../issue-views/use-view-actions";

const actions = vi.hoisted(() => ({
  sidebar: { items: [] as unknown[], reorder: vi.fn(), unstar: vi.fn() },
  create: vi.fn(),
  edit: vi.fn(),
  remove: vi.fn(),
  canManage: vi.fn(() => true),
  setVisibility: vi.fn(),
}));

vi.mock("../../issue-views/use-view-actions", () => ({ useIssueViewActions: () => actions }));
vi.mock("../../issue-views/delete-view-dialog", () => ({ DeleteViewDialog: () => null }));
vi.mock("@multica/ui/components/common/tooltip-hint", () => ({
  TooltipHint: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...actual, useWorkspacePaths: () => actual.paths.workspace("acme") };
});
vi.mock("@multica/core/hooks", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/hooks")>()),
  useWorkspaceId: () => "ws-1",
}));

function makeAdapter(overrides: Partial<NavigationAdapter> = {}): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/issues",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
    ...overrides,
  };
}

let listIssueUnread: ReturnType<typeof vi.fn>;
let listIssueTableRows: ReturnType<typeof vi.fn>;
let listIssueStatuses: ReturnType<typeof vi.fn>;
let listIssueTableFacets: ReturnType<typeof vi.fn>;
let getWorkspaceWorkingAgents: ReturnType<typeof vi.fn>;

function renderSection(
  options: { adapter?: NavigationAdapter; activeIssueId?: string | null } = {},
) {
  const adapter = options.adapter ?? makeAdapter();
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const tree = (issueId: string | null) => (
    <QueryClientProvider client={qc}>
      <NavigationProvider value={adapter}>
        <ViewsSection
          wsId="ws-1"
          pathname={issueId ? `/acme/issues/${issueId}` : adapter.pathname}
          plainRowsLit
          issueInAllIssues={false}
          activeIssueId={issueId}
          litSource={null}
          actions={actions as unknown as IssueViewActions}
        />
      </NavigationProvider>
    </QueryClientProvider>
  );
  const view = renderWithI18n(tree(options.activeIssueId ?? null));
  return { ...view, qc, openIssue: (issueId: string | null) => view.rerender(tree(issueId)) };
}

const WORKSPACE_KEY = "ws-1:workspace";
const SAVED_VIEW = {
  id: "v1",
  name: "Not done",
  scope_type: "workspace",
  scope_id: null,
  scope_variant: null,
  query: { statusFilters: ["done"], negatedFilters: ["status"], relationFilters: ["assigned"] },
  display: {},
};
const UNREAD_VIEW = {
  id: "v1",
  name: "Mine unread",
  scope_type: "workspace",
  scope_id: null,
  scope_variant: null,
  query: { unreadFilter: true },
  display: {},
};
const TODO_STATUS = {
  id: "s-todo",
  workspace_id: "ws-1",
  key: "todo",
  name: "Todo",
  description: "",
  category: "unstarted",
  color: "",
  is_system: true,
  position: 0,
  archived_at: null,
  created_at: "",
  updated_at: "",
};

beforeEach(() => {
  listIssueUnread = vi.fn(async () => []);
  listIssueTableRows = vi.fn(async () => ({
    rows: [],
    total: 0,
    next_cursor: null,
    query_fingerprint: "fp",
    group_key: null,
    parent_id: null,
  }));
  listIssueStatuses = vi.fn(async () => ({ statuses: [], categories: [], total: 0 }));
  listIssueTableFacets = vi.fn(async () => ({ query_fingerprint: "fp", total: 0, facets: [] }));
  getWorkspaceWorkingAgents = vi.fn(async () => []);
  setApiInstance({
    listIssueUnread,
    listIssueTableRows,
    listIssueTableFacets,
    listIssueStatuses,
    getWorkspaceWorkingAgents,
    listIssueViews: vi.fn(async () => []),
    getIssueViewPreference: vi.fn(() => new Promise(() => {})),
  } as unknown as ApiClient);

  actions.create.mockReset();
  actions.edit.mockReset();
  actions.remove.mockReset();
  actions.setVisibility.mockReset();
  actions.sidebar.unstar.mockReset();
  actions.canManage.mockImplementation(() => true);
  actions.sidebar.items = [];
  useSidebarTreeStore.setState({ viewsCollapsed: false, expanded: [], viewsShowCount: false });
  useActiveIssueViewStore.setState({ active: {} });
});

describe("ViewsSection", () => {
  it("collapses from the section label", async () => {
    renderSection();
    expect(screen.getByText("All views")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Views" }));
    expect(useSidebarTreeStore.getState().viewsCollapsed).toBe(true);
    expect(screen.getByRole("button", { name: "Views" })).toHaveAttribute("aria-expanded", "false");
    await waitFor(() => expect(screen.queryByText("All views")).toBeNull());
  });

  it("opens again to show a new view, named in the page header", () => {
    useSidebarTreeStore.setState({ viewsCollapsed: true });
    renderSection();

    fireEvent.click(screen.getByRole("button", { name: "New view" }));
    expect(useSidebarTreeStore.getState().viewsCollapsed).toBe(false);
    expect(actions.create).toHaveBeenCalledWith(expect.objectContaining({ renameIn: "header" }));
  });

  it("lets every view expand, built-in or saved, whatever its filters", () => {
    actions.sidebar.items = [
      { id: "builtin:all_issues", kind: "builtin", key: "all_issues" },
      { id: "view:v1", kind: "view", view: SAVED_VIEW },
    ];
    renderSection();
    expect(screen.getByRole("button", { name: "Issues in All issues" })).toHaveAttribute("aria-expanded", "false");
    expect(screen.getByRole("button", { name: "Issues in Not done" })).toHaveAttribute("aria-expanded", "false");
  });

  it("edits a saved view from its right-click menu", async () => {
    actions.sidebar.items = [{ id: "view:v1", kind: "view", view: SAVED_VIEW }];
    renderSection();

    fireEvent.contextMenu(screen.getByRole("link", { name: "Not done" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Edit view" }));
    expect(actions.edit).toHaveBeenCalledWith(SAVED_VIEW);
  });

  it("offers no Edit view on a view the user cannot manage", async () => {
    actions.canManage.mockImplementation(() => false);
    actions.sidebar.items = [{ id: "view:v1", kind: "view", view: SAVED_VIEW }];
    renderSection();

    fireEvent.contextMenu(screen.getByRole("link", { name: "Not done" }));
    expect(await screen.findByRole("menuitem", { name: "Duplicate" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Edit view" })).toBeNull();
  });

  it("shares a saved project view from its right-click menu", async () => {
    const view = { ...SAVED_VIEW, scope_type: "project", scope_id: "project-1", visibility: "private" };
    actions.sidebar.items = [{ id: "view:v1", kind: "view", view }];
    renderSection();

    fireEvent.contextMenu(screen.getByRole("link", { name: "Not done" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /^Visible to\s*Only me/ }));
    fireEvent.click(await screen.findByRole("menuitemradio", { name: "Workspace members" }));

    expect(actions.setVisibility).toHaveBeenCalledWith(view, "workspace");
    expect(useActiveIssueViewStore.getState().active).toEqual({});
  });

  it("does not open the view released at the end of a drag, and opens it on the next click", async () => {
    actions.sidebar.items = [{ id: "view:v1", kind: "view", view: SAVED_VIEW }];
    const push = vi.fn();
    renderSection({ adapter: makeAdapter({ push }) });
    const row = screen.getByRole("link", { name: "Not done" });
    const pointer = { isPrimary: true, button: 0, clientX: 30, clientY: 100 };
    fireEvent.pointerDown(row, pointer);
    fireEvent.pointerMove(document, { ...pointer, clientY: 110 });
    fireEvent.pointerUp(document, { ...pointer, clientY: 110 });

    expect(fireEvent.click(row)).toBe(false);
    expect(push).not.toHaveBeenCalled();

    await new Promise((resolve) => setTimeout(resolve, 60));
    fireEvent.click(row);
    expect(push).toHaveBeenCalledWith("/acme/issues?view=v1");
  });

  describe("view state follows where the click actually navigates", () => {
    beforeEach(() => {
      actions.sidebar.items = [
        { id: "builtin:all_issues", kind: "builtin", key: "all_issues" },
        { id: "view:v1", kind: "view", view: SAVED_VIEW },
      ];
    });

    it("leaves the open view alone when All issues or a view opens in a new tab", () => {
      useActiveIssueViewStore.setState({ active: { [WORKSPACE_KEY]: "v-open" } });
      const openInNewTab = vi.fn();
      renderSection({ adapter: makeAdapter({ openInNewTab }) });

      fireEvent.click(screen.getByRole("link", { name: "All issues" }), { metaKey: true });
      fireEvent.click(screen.getByRole("link", { name: "Not done" }), { metaKey: true });

      expect(openInNewTab).toHaveBeenCalledWith("/acme/issues", "All issues");
      expect(openInNewTab).toHaveBeenCalledWith("/acme/issues?view=v1", "Not done");
      expect(useActiveIssueViewStore.getState().active[WORKSPACE_KEY]).toBe("v-open");
    });

    it("closes the open view for a desktop shift-click on All issues, which navigates in place", () => {
      useActiveIssueViewStore.setState({ active: { [WORKSPACE_KEY]: "v1" } });
      const push = vi.fn();
      renderSection({ adapter: makeAdapter({ push, openInNewTab: vi.fn() }) });

      fireEvent.click(screen.getByRole("link", { name: "All issues" }), { shiftKey: true });

      expect(push).toHaveBeenCalledWith("/acme/issues");
      expect(useActiveIssueViewStore.getState().active[WORKSPACE_KEY]).toBeUndefined();
    });

    it("opens a view for a desktop shift-click", () => {
      renderSection({ adapter: makeAdapter({ openInNewTab: vi.fn() }) });
      fireEvent.click(screen.getByRole("link", { name: "Not done" }), { shiftKey: true });
      expect(useActiveIssueViewStore.getState().active[WORKSPACE_KEY]).toBe("v1");
    });

    it("leaves state alone for a web shift-click, which the browser opens in a new window", () => {
      useActiveIssueViewStore.setState({ active: { [WORKSPACE_KEY]: "v-open" } });
      const push = vi.fn();
      renderSection({ adapter: makeAdapter({ push }) });

      fireEvent.click(screen.getByRole("link", { name: "All issues" }), { shiftKey: true });
      fireEvent.click(screen.getByRole("link", { name: "Not done" }), { shiftKey: true });

      expect(push).not.toHaveBeenCalled();
      expect(useActiveIssueViewStore.getState().active[WORKSPACE_KEY]).toBe("v-open");
    });
  });
});

describe("ViewsSection saved view with the unread filter", () => {
  beforeEach(() => {
    actions.sidebar.items = [{ id: "view:v1", kind: "view", view: UNREAD_VIEW }];
    useSidebarTreeStore.setState({ viewsCollapsed: false, expanded: [viewSidebarSource("v1")] });
  });

  it("holds its placeholder while the unread list loads, then lists the view's issues", async () => {
    let finish!: (marks: unknown[]) => void;
    listIssueUnread.mockImplementation(() => new Promise((resolve) => { finish = resolve; }));
    renderSection();

    await waitFor(() => expect(listIssueUnread).toHaveBeenCalled());
    expect(screen.queryByText("No issues")).toBeNull();
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
    expect(listIssueTableRows).not.toHaveBeenCalled();

    finish([{ issue_id: "issue-1", outcome: "manual", agent_id: null, created_at: "2026-01-01T00:00:00Z" }]);
    await screen.findByText("No issues");
    expect(listIssueTableRows).toHaveBeenCalledWith(
      expect.objectContaining({
        query: expect.objectContaining({
          filters: expect.objectContaining({ unread_issue_ids: ["issue-1"] }),
        }),
      }),
    );
  });

  it("counts the issues it lists, under the same filters", async () => {
    listIssueUnread.mockResolvedValue([
      { issue_id: "issue-1", outcome: "manual", agent_id: null, created_at: "2026-01-01T00:00:00Z" },
    ]);
    listIssueTableFacets.mockResolvedValue({ query_fingerprint: "fp", total: 7, facets: [] });
    useSidebarTreeStore.setState({ viewsShowCount: true });
    renderSection();

    const link = await screen.findByRole("link", { name: /^Mine unread/ });
    await waitFor(() => expect(link.closest("div")).toHaveTextContent(/^Mine unread7$/));
    expect(listIssueTableFacets).toHaveBeenCalledWith(
      expect.objectContaining({
        query: expect.objectContaining({
          filters: expect.objectContaining({ unread_issue_ids: ["issue-1"] }),
        }),
        include_total: true,
      }),
    );
  });

  it("offers a retry when the unread list fails, then lists the view's issues", async () => {
    listIssueUnread.mockRejectedValueOnce(new Error("offline"));
    renderSection();

    const retry = await screen.findByRole("button", { name: "Retry" });
    expect(screen.getByText("Couldn't load issues")).toBeInTheDocument();
    expect(listIssueTableRows).not.toHaveBeenCalled();

    listIssueUnread.mockResolvedValue([
      { issue_id: "issue-1", outcome: "manual", agent_id: null, created_at: "2026-01-01T00:00:00Z" },
    ]);
    fireEvent.click(retry);

    await screen.findByText("No issues");
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
    await waitFor(() =>
      expect(listIssueTableRows).toHaveBeenCalledWith(
        expect.objectContaining({
          query: expect.objectContaining({
            filters: expect.objectContaining({ unread_issue_ids: ["issue-1"] }),
          }),
        }),
      ),
    );
  });
});

describe("ViewsSection built-in filtered views", () => {
  const items = (...keys: string[]) => keys.map((key) => ({ id: `builtin:${key}`, kind: "builtin", key }));

  beforeEach(() => {
    listIssueUnread.mockResolvedValue([]);
    listIssueStatuses.mockResolvedValue({ statuses: [TODO_STATUS], categories: [], total: 1 });
    actions.sidebar.items = items("all_issues", "my_work", "working", "subscribed");
    useSidebarTreeStore.setState({ viewsCollapsed: false, expanded: [] });
  });

  it("opens All issues under each built-in's filter", async () => {
    renderSection();
    await screen.findByRole("link", { name: "All issues" });
    const href = (name: string) => screen.getByRole("link", { name: new RegExp(`^${name}`) }).getAttribute("href");
    expect(href("My work")).toBe("/acme/issues?view=my_work");
    expect(href("Working")).toBe("/acme/issues?view=working");
    expect(href("Subscribed")).toBe("/acme/issues?view=subscribed");
  });

  it.each([
    ["my_work", "My work", { relations: ["assigned", "my_agents"] }],
    ["subscribed", "Subscribed", { relations: ["subscribed"] }],
  ])("lists %s's issues when expanded", async (key, name, filters) => {
    useSidebarTreeStore.setState({ expanded: [builtinSidebarSource(key as "my_work")] });
    renderSection();
    await screen.findByRole("link", { name });
    await waitFor(() =>
      expect(listIssueTableRows).toHaveBeenCalledWith(
        expect.objectContaining({
          query: expect.objectContaining({
            scope: { kind: "workspace" },
            filters: expect.objectContaining(filters),
          }),
        }),
      ),
    );
  });

  it("counts and lists the issues agents are running on under Working without project status or sub-issue hiding", async () => {
    listIssueStatuses.mockResolvedValue({
      statuses: [
        TODO_STATUS,
        { ...TODO_STATUS, key: "done", name: "Done", category: "done", position: 1 },
        { ...TODO_STATUS, key: "cancelled", name: "Cancelled", category: "closed", position: 2 },
      ],
      categories: [],
      total: 3,
    });
    getWorkspaceWorkingAgents.mockResolvedValue([
      { id: "a1", name: "A", avatar_url: null, running_task_count: 2, issue_ids: ["i2", "i1"] },
      { id: "a2", name: "B", avatar_url: null, running_task_count: 1, issue_ids: ["i1"] },
    ]);
    useSidebarTreeStore.setState({
      viewsShowCount: true,
      expanded: [builtinSidebarSource("working")],
      issueSettings: {
        ...useSidebarTreeStore.getState().issueSettings,
        hiddenStatuses: null,
        showSubIssues: false,
      },
    });
    renderSection();

    const link = await screen.findByRole("link", { name: /^Working/ });
    await waitFor(() => expect(link.closest("div")).toHaveTextContent(/^Working2/));
    await waitFor(() =>
      expect(listIssueTableRows).toHaveBeenCalledWith(
        expect.objectContaining({
          query: expect.objectContaining({
            filters: { working_issue_ids: ["i1", "i2"], include_sub_issues: true },
          }),
        }),
      ),
    );
  });

  it("counts the issues each built-in lists, and stops once counts are off", async () => {
    listIssueTableFacets.mockImplementation(async ({ query }) => {
      const relations: string[] = query.filters.relations ?? [];
      const total = relations.includes("subscribed") ? 3 : relations.length > 0 ? 4 : 12;
      return { query_fingerprint: "fp", total, facets: [] };
    });
    useSidebarTreeStore.setState({ viewsShowCount: true });
    renderSection();

    const row = (name: string) => screen.getByRole("link", { name: new RegExp(`^${name}`) }).closest("div");
    await waitFor(() => expect(row("All issues")).toHaveTextContent(/^All issues12$/));
    await waitFor(() => expect(row("My work")).toHaveTextContent(/^My work4$/));
    await waitFor(() => expect(row("Subscribed")).toHaveTextContent(/^Subscribed3$/));

    act(() => useSidebarTreeStore.setState({ viewsShowCount: false }));
    expect(row("All issues")).toHaveTextContent(/^All issues$/);
    expect(row("Subscribed")).toHaveTextContent(/^Subscribed$/);
  });

  it("lights while its page is open, instead of All issues", async () => {
    useActiveIssueViewStore
      .getState()
      .setActive(issueViewContainerKey("ws-1", { scope_type: "workspace" }), "subscribed");
    renderSection();
    const link = await screen.findByRole("link", { name: "Subscribed" });
    expect(link).toHaveAttribute("aria-current", "page");
    expect(screen.getByRole("link", { name: "All issues" })).not.toHaveAttribute("aria-current");
  });

  it("is removed from the sidebar from its row menu", async () => {
    renderSection();
    fireEvent.contextMenu(await screen.findByRole("link", { name: "Subscribed" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Remove from sidebar" }));
    expect(actions.sidebar.unstar).toHaveBeenCalledWith("builtin:subscribed");
  });
});

describe("ViewsSection built-in All issues view", () => {
  beforeEach(() => {
    listIssueUnread.mockResolvedValue([]);
    actions.sidebar.items = [{ id: "builtin:all_issues", kind: "builtin", key: "all_issues" }];
    useSidebarTreeStore.setState({ viewsCollapsed: false, expanded: [builtinSidebarSource("all_issues")] });
  });

  it("offers a retry when the status catalog fails, then lists its issues", async () => {
    listIssueStatuses.mockRejectedValueOnce(new Error("offline"));
    renderSection();

    const retry = await screen.findByRole("button", { name: "Retry" });
    expect(screen.getByText("Couldn't load issues")).toBeInTheDocument();
    expect(listIssueTableRows).not.toHaveBeenCalled();

    listIssueStatuses.mockResolvedValue({ statuses: [TODO_STATUS], categories: [], total: 1 });
    fireEvent.click(retry);

    await screen.findByText("No issues");
    expect(listIssueTableRows).toHaveBeenCalledWith(
      expect.objectContaining({ query: expect.objectContaining({ scope: { kind: "workspace" } }) }),
    );
  });

  it("links to the workspace Workflows board below All views", () => {
    renderSection();
    const link = screen.getByRole("link", { name: "Workflows" });
    expect(link).toHaveAttribute("href", "/acme/workflows");
  });
});

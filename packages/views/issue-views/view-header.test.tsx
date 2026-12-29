import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { IssueView } from "@multica/core/api/schemas";
import { myIssuesViewStore } from "@multica/core/issues/stores/my-issues-view-store";
import { ViewStoreProvider } from "@multica/core/issues/stores/view-store-context";
import { getIssueSurfaceViewStore } from "@multica/core/issues/stores/surface-view-store";
import { issueViewSeedDefinition } from "@multica/core/issue-views/definition";
import { useIssueViewRenameStore } from "@multica/core/issue-views/rename-store";
import { useIssueViewEditStore } from "@multica/core/issue-views/edit-store";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { renderWithI18n } from "../test/i18n";
import type { IssueSurfaceController } from "../issues/surface/use-issue-surface-controller";
import { IssueViewHeader } from "./view-header";

const copyLink = vi.hoisted(() => vi.fn());
const rename = vi.hoisted(() => vi.fn());
const setVisibility = vi.hoisted(() => vi.fn());
const save = vi.hoisted(() => vi.fn());
const create = vi.hoisted(() => vi.fn());
const selectWorkflow = vi.hoisted(() => vi.fn());
const active = vi.hoisted(() => ({ view: null as IssueView | null }));
const viewer = vi.hoisted(() => ({ guest: false, v1Enabled: false }));

vi.mock("../layout/app-shell-context", () => ({
  useAppShell: () => (viewer.v1Enabled ? { v1Enabled: true } : null),
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/permissions", () => ({ useCurrentMember: () => ({ role: viewer.guest ? "guest" : "member", isLoading: false }) }));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...actual, useWorkspacePaths: () => actual.paths.workspace("acme") };
});
vi.mock("@multica/core/issue-views/use-active-view", () => ({
  useActiveIssueView: () => ({ activeView: active.view, setActive: vi.fn(), missing: false }),
}));
vi.mock("./use-view-actions", () => ({
  useIssueViewActions: () => ({
    sidebar: { isStarred: () => false, star: vi.fn(), unstar: vi.fn() },
    canManage: () => true,
    copyLink,
    rename,
    setVisibility,
    save,
    remove: vi.fn(),
    create,
  }),
}));
vi.mock("../issues/components/filter-chips-bar", () => ({
  useFilterChips: () => ({ chips: [] }),
  ChipSpan: () => null,
}));
vi.mock("../issues/components/issues-header", () => ({
  IssueDisplayControls: () => null,
  IssueFilterMenu: ({ trigger, open }: { trigger: React.ReactNode; open?: boolean }) => (
    <>
      {trigger}
      {open && <div role="menu" aria-label="Filter menu" />}
    </>
  ),
}));

const adapterFor = (pathname: string, search = ""): NavigationAdapter => ({
  pathname,
  searchParams: new URLSearchParams(search),
  hash: "",
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  getShareableUrl: (path) => path,
});

const controller = {
  hasActiveFilters: false,
  isRefreshing: false,
  surfaceIssues: [],
  workingAgents: [],
  allowGantt: false,
  facetCountsExact: false,
  workflowSwitch: { options: [], selected: null, select: vi.fn() },
  openCreateIssue: vi.fn(),
} as unknown as IssueSurfaceController;

function savedView(definition: Partial<Pick<IssueView, "query" | "display">> = {}): IssueView {
  return {
    id: "view-1",
    workspace_id: "ws-1",
    name: "Untitled view",
    scope_type: "workspace",
    scope_id: null,
    scope_variant: null,
    visibility: "private",
    owner_id: "user-1",
    definition_version: 1,
    revision: 1,
    ...issueViewSeedDefinition({ query: {}, display: {} }),
    ...definition,
  } as unknown as IssueView;
}

function renderHeader(kind: "workspace" | "my", store: string, adapter = adapterFor("/acme/issues")) {
  return renderWithI18n(
    <NavigationProvider value={adapter}>
      <ViewStoreProvider store={getIssueSurfaceViewStore(store)}>
        <IssueViewHeader controller={controller} base={{ kind }} />
      </ViewStoreProvider>
    </NavigationProvider>,
  );
}

beforeEach(() => {
  copyLink.mockClear();
  rename.mockClear();
  setVisibility.mockClear();
  save.mockClear();
  create.mockClear();
  selectWorkflow.mockClear();
  active.view = null;
  viewer.guest = false;
  viewer.v1Enabled = false;
  useIssueViewRenameStore.setState({ target: null });
  useIssueViewEditStore.setState({ viewId: null });
  myIssuesViewStore.setState({ scope: "assigned" });
});

describe("IssueViewHeader copy link", () => {
  it.each([
    {
      kind: "workspace",
      title: "All issues",
      pathname: "/acme/issues",
      search: "",
      expected: "/acme/issues",
    },
    {
      kind: "my",
      title: "My issues",
      pathname: "/acme/my-issues",
      search: "",
      expected: "/acme/my-issues",
    },
    {
      kind: "my",
      title: "My agents' work",
      pathname: "/acme/my-issues",
      search: "scope=agents",
      expected: "/acme/my-issues?scope=agents",
    },
  ] as const)("copies the URL for $title", async ({ kind, title, pathname, search, expected }) => {
    renderHeader(kind, "header-copy-link", adapterFor(pathname, search));

    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: title }));
    await user.click(await screen.findByRole("menuitem", { name: "Copy link" }));
    expect(copyLink).toHaveBeenCalledWith(expected);
  });
});

describe("IssueViewHeader new issue button", () => {
  it("offers a member the new-issue button", () => {
    renderHeader("my", "header-new-issue-member", adapterFor("/acme/my-issues"));
    expect(screen.getByRole("button", { name: "New issue" })).toBeInTheDocument();
  });

  it("hides the new-issue button from a guest (MUL-9420)", () => {
    viewer.guest = true;
    renderHeader("my", "header-new-issue-guest", adapterFor("/acme/my-issues"));
    expect(screen.queryByRole("button", { name: "New issue" })).toBeNull();
  });
});

describe("IssueViewHeader workflow switch", () => {
  const options = [
    { id: "wf-default", name: "Default", steps: [{ status_key: "todo" }, { status_key: "done" }] },
    { id: "wf-triage", name: "Bug Triage", steps: [{ status_key: "backlog" }, { status_key: "in_review" }] },
  ];

  function renderWithWorkflows(workflows: typeof options) {
    const workflowController = {
      ...controller,
      workflowSwitch: {
        options: workflows,
        selected: workflows[0] ?? null,
        storedId: workflows[0]?.id ?? null,
        select: selectWorkflow,
      },
    } as unknown as IssueSurfaceController;
    return renderWithI18n(
      <NavigationProvider value={adapterFor("/acme/issues")}>
        <ViewStoreProvider store={getIssueSurfaceViewStore("header-workflow-switch")}>
          <IssueViewHeader controller={workflowController} base={{ kind: "workspace" }} />
        </ViewStoreProvider>
      </NavigationProvider>,
    );
  }

  it("renders a standalone dropdown right after the title dropdown and selects a workflow", async () => {
    const { container } = renderWithWorkflows(options as never);
    const titleButton = screen.getByRole("button", { name: "All issues" });
    const workflowButton = screen.getByRole("button", { name: "Workflow: Default" });
    const buttons = Array.from(container.querySelectorAll<HTMLElement>("button"));
    expect(buttons.indexOf(workflowButton)).toBe(buttons.indexOf(titleButton) + 1);

    const user = userEvent.setup();
    await user.click(workflowButton);
    expect(await screen.findByRole("menuitemradio", { name: "Default" })).toHaveAttribute("aria-checked", "true");
    await user.click(screen.getByRole("menuitemradio", { name: "Bug Triage" }));
    expect(selectWorkflow).toHaveBeenCalledWith("wf-triage");
  });

  it("hides the dropdown when the context offers fewer than two workflows", () => {
    renderWithWorkflows([options[0]] as never);
    expect(screen.queryByRole("button", { name: /^Workflow:/ })).toBeNull();
  });
});

describe("IssueViewHeader visibility", () => {
  it("keeps the visibility controls in the view's title menu", async () => {
    active.view = savedView();
    renderHeader("workspace", "header-visibility");
    const user = userEvent.setup();

    await user.click(screen.getByRole("button", { name: "Untitled view" }));
    await user.click(await screen.findByRole("menuitem", { name: /^Visible to\s*Only me/ }));
    expect(await screen.findByRole("menuitemradio", { name: "Only me" })).toHaveAttribute("aria-checked", "true");
    // The open submenu marks its parent menu `pointer-events: none` in jsdom.
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Workspace members" }));

    expect(setVisibility).toHaveBeenCalledWith(active.view, "workspace");
  });
});

describe("IssueViewHeader setup of a new view", () => {
  it("opens the filter menu once the new view is named with Enter", async () => {
    active.view = savedView();
    useIssueViewRenameStore.setState({ target: { viewId: "view-1", surface: "header" } });
    renderHeader("workspace", "header-setup-enter");

    expect(screen.getByTestId("view-setup-bar")).toHaveTextContent(
      "No conditions yet, so this view shows every issue",
    );
    expect(screen.queryByRole("menu", { name: "Filter menu" })).toBeNull();

    const user = userEvent.setup();
    await user.clear(screen.getByRole("textbox", { name: "Rename" }));
    await user.type(screen.getByRole("textbox", { name: "Rename" }), "Open bugs{Enter}");

    expect(rename).toHaveBeenCalledWith(active.view, "Open bugs");
    expect(useIssueViewRenameStore.getState().target).toBeNull();
    expect(screen.getByRole("menu", { name: "Filter menu" })).toBeInTheDocument();
  });

  it("leaves the menu closed when naming ends another way", async () => {
    active.view = savedView();
    useIssueViewRenameStore.setState({ target: { viewId: "view-1", surface: "header" } });
    renderHeader("workspace", "header-setup-escape");

    const user = userEvent.setup();
    await user.type(screen.getByRole("textbox", { name: "Rename" }), "{Escape}");

    expect(rename).not.toHaveBeenCalled();
    expect(screen.queryByRole("menu", { name: "Filter menu" })).toBeNull();
    expect(screen.getByRole("button", { name: "Add filter" })).toBeInTheDocument();
  });

  it("shows no setup bar once the view saves a condition", () => {
    active.view = savedView({ query: { labelFilters: ["bug"] } });
    renderHeader("workspace", "header-setup-defined");

    expect(screen.queryByTestId("view-setup-bar")).toBeNull();
  });
});

describe("IssueViewHeader edit from elsewhere", () => {
  it("opens the filter menu of the view asked to be edited, once", () => {
    active.view = savedView({ query: { labelFilters: ["bug"] } });
    useIssueViewEditStore.setState({ viewId: "view-1" });
    renderHeader("workspace", "header-edit-defined");

    expect(screen.getByRole("menu", { name: "Filter menu" })).toBeInTheDocument();
    expect(useIssueViewEditStore.getState().viewId).toBeNull();
  });

  it("opens the setup bar's menu for a view that saves nothing yet", () => {
    active.view = savedView();
    useIssueViewEditStore.setState({ viewId: "view-1" });
    renderHeader("workspace", "header-edit-setup");

    expect(within(screen.getByTestId("view-setup-bar")).getByRole("menu", { name: "Filter menu" })).toBeInTheDocument();
    expect(screen.getAllByRole("menu", { name: "Filter menu" })).toHaveLength(1);
  });

  it("leaves another view's request alone", () => {
    active.view = savedView({ query: { labelFilters: ["bug"] } });
    useIssueViewEditStore.setState({ viewId: "view-2" });
    renderHeader("workspace", "header-edit-other");

    expect(screen.queryByRole("menu", { name: "Filter menu" })).toBeNull();
    expect(useIssueViewEditStore.getState().viewId).toBe("view-2");
  });
});

describe("IssueViewHeader assignee type save and reset", () => {
  it("saves scope_variant when creating a view from workspace with assigneeTypeFilter", async () => {
    const store = getIssueSurfaceViewStore("header-assignee-type-create");
    store.setState({ assigneeTypeFilter: "agents" });
    const dirtyController = { ...controller, hasActiveFilters: true } as IssueSurfaceController;

    renderWithI18n(
      <NavigationProvider value={adapterFor("/acme/issues")}>
        <ViewStoreProvider store={store}>
          <IssueViewHeader controller={dirtyController} base={{ kind: "workspace" }} />
        </ViewStoreProvider>
      </NavigationProvider>,
    );

    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Save as view" }));
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({
        scope: { scope_type: "workspace" },
        scopeVariant: "agents",
      }),
    );

    await user.click(screen.getByRole("button", { name: "Reset" }));
    expect(store.getState().assigneeTypeFilter).toBe("all");
  });

  it("resets and updates scope_variant when editing assigneeTypeFilter on a saved view", async () => {
    const view = { ...savedView(), scope_variant: "agents" } as IssueView;
    active.view = view;
    const store = getIssueSurfaceViewStore("header-assignee-type-saved");
    store.setState({ assigneeTypeFilter: "members" });

    renderHeader("workspace", "header-assignee-type-saved");

    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(save).toHaveBeenCalledWith(view, expect.any(Object), "members");

    await user.click(screen.getByRole("button", { name: "Reset" }));
    expect(store.getState().assigneeTypeFilter).toBe("agents");
  });
});

describe("IssueViewHeader sidebar star controls under Multica 1.0", () => {
  it("keeps Add to sidebar for built-in views in classic layout", async () => {
    viewer.v1Enabled = false;
    renderHeader("workspace", "header-star-classic");

    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "All issues" }));
    expect(await screen.findByRole("menuitem", { name: "Add to sidebar" })).toBeInTheDocument();
  });

  it("hides Add/Remove sidebar items for built-in views in Multica 1.0 while keeping them for custom views", async () => {
    viewer.v1Enabled = true;
    const user = userEvent.setup();

    // Built-in All issues
    const first = renderHeader("workspace", "header-star-v1-all");
    await user.click(screen.getByRole("button", { name: "All issues" }));
    await screen.findByRole("menuitem", { name: "Copy link" });
    expect(screen.queryByRole("menuitem", { name: "Add to sidebar" })).toBeNull();
    expect(screen.queryByRole("menuitem", { name: "Remove from sidebar" })).toBeNull();
    first.unmount();

    // Filtered built-in Subscribed
    active.view = { ...savedView(), id: "subscribed", name: "Subscribed" } as IssueView;
    const second = renderHeader("workspace", "header-star-v1-subscribed");
    await user.click(screen.getByRole("button", { name: "Subscribed" }));
    await screen.findByRole("menuitem", { name: "Copy link" });
    expect(screen.queryByRole("menuitem", { name: "Add to sidebar" })).toBeNull();
    expect(screen.queryByRole("menuitem", { name: "Remove from sidebar" })).toBeNull();
    second.unmount();

    // Custom saved view keeps Add to sidebar
    active.view = savedView();
    renderHeader("workspace", "header-star-v1-custom");
    await user.click(screen.getByRole("button", { name: "Untitled view" }));
    expect(await screen.findByRole("menuitem", { name: "Add to sidebar" })).toBeInTheDocument();
  });
});

import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { IssueView } from "@multica/core/api/schemas";
import { renderWithI18n } from "../test/i18n";
import { useActiveIssueViewStore } from "@multica/core/issue-views/active-view-store";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { AllViewsPage } from "./all-views-page";

const WORKSPACE_KEY = "ws-1:workspace";

const mocks = vi.hoisted(() => ({
  views: [] as IssueView[],
  starred: new Set<string>(),
  star: vi.fn(),
  unstar: vi.fn(),
  open: vi.fn(),
  create: vi.fn(),
  edit: vi.fn(),
  rename: vi.fn(),
  canManage: vi.fn(() => true),
  setVisibility: vi.fn(),
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: ({ queryKey }: { queryKey: unknown[] }) => ({
    data: queryKey.includes("views") ? mocks.views : [],
  }),
}));
vi.mock("@multica/core/issue-views/queries", () => ({
  issueViewEverywhereOptions: () => ({ queryKey: ["views"] }),
}));
vi.mock("@multica/core/projects/queries", () => ({
  projectListOptions: () => ({ queryKey: ["projects"] }),
}));
vi.mock("@multica/core/workspace/queries", () => ({
  memberListOptions: () => ({ queryKey: ["members"] }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    issues: () => "/acme/issues",
    myIssues: () => "/acme/my-issues",
    myAgents: () => "/acme/my-issues?scope=agents",
    projectDetail: (id: string) => `/acme/projects/${id}`,
  }),
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (select: (s: { user: { id: string } }) => unknown) => select({ user: { id: "me" } }),
}));
vi.mock("../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("./use-view-actions", () => ({
  useIssueViewActions: () => ({
    sidebar: {
      isStarred: (id: string) => mocks.starred.has(id),
      star: mocks.star,
      unstar: mocks.unstar,
    },
    canManage: mocks.canManage,
    setVisibility: mocks.setVisibility,
    open: mocks.open,
    create: mocks.create,
    edit: mocks.edit,
    rename: mocks.rename,
    duplicate: vi.fn(),
    remove: vi.fn(),
    copyLink: vi.fn(),
  }),
}));

function view(id: string, name: string, patch: Partial<IssueView> = {}): IssueView {
  return {
    id,
    name,
    workspace_id: "ws-1",
    owner_id: "me",
    scope_type: "workspace",
    scope_id: null,
    scope_variant: null,
    visibility: "private",
    definition_version: 1,
    query: {},
    display: {},
    revision: 1,
    created_at: "2026-10-01T00:00:00Z",
    updated_at: "2026-10-01T00:00:00Z",
    ...patch,
  } as IssueView;
}

function renderPage(overrides: Partial<NavigationAdapter> = {}) {
  const adapter: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/views",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
    ...overrides,
  };
  renderWithI18n(
    <NavigationProvider value={adapter}>
      <AllViewsPage />
    </NavigationProvider>,
  );
  return adapter;
}

beforeEach(() => {
  mocks.views = [
    view("v1", "Needs review", { query: { statusFilters: ["in_review"], labelFilters: ["l1"] } }),
    view("v2", "Team backlog", { owner_id: "someone", visibility: "workspace" }),
  ];
  mocks.starred = new Set(["builtin:my_issues", "view:v1"]);
  mocks.star.mockReset();
  mocks.unstar.mockReset();
  mocks.open.mockReset();
  mocks.create.mockReset();
  mocks.edit.mockReset();
  mocks.rename.mockReset();
  mocks.canManage.mockReturnValue(true);
  mocks.setVisibility.mockReset();
  useActiveIssueViewStore.setState({ active: {} });
});

describe("AllViewsPage", () => {
  it("lists built-in and saved views with their filter counts", () => {
    renderPage();
    expect(screen.getByRole("button", { name: "Add All issues to sidebar" })).toBeInTheDocument();
    expect(screen.getByText("Needs review")).toBeInTheDocument();
    expect(screen.getByText("Team backlog")).toBeInTheDocument();
    expect(screen.getByText("2")).toBeInTheDocument();
  });

  it("titles the page with the scope and switches scope from the title menu", async () => {
    const user = userEvent.setup();
    renderPage();

    expect(screen.getByRole("heading", { level: 1, name: "All views" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "All views" }));
    expect(await screen.findByRole("menuitemradio", { name: /^All views/ })).toHaveTextContent("6");
    expect(screen.getByRole("menuitemradio", { name: /^Built-in/ })).toHaveTextContent("4");
    expect(screen.getByRole("menuitemradio", { name: /^Created by me/ })).toHaveTextContent("1");
    await user.click(screen.getByRole("menuitemradio", { name: /^Shared/ }));

    expect(screen.getByRole("heading", { level: 1, name: "Shared" })).toBeInTheDocument();
    expect(screen.queryByText("Needs review")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add All issues to sidebar" })).not.toBeInTheDocument();
    expect(screen.getByText("Team backlog")).toBeInTheDocument();
  });

  it("has no search in the header", () => {
    renderPage();

    expect(screen.queryByRole("button", { name: "Search views" })).not.toBeInTheDocument();
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });

  it("creates a view from the header", async () => {
    const user = userEvent.setup();
    renderPage();

    await user.click(screen.getByRole("button", { name: "New view" }));
    expect(mocks.create).toHaveBeenCalledWith(
      expect.objectContaining({ scope: { scope_type: "workspace" }, renameIn: "header" }),
    );
  });

  it("renames a saved view in its row without opening it", async () => {
    const user = userEvent.setup();
    const { push } = renderPage();
    const trigger = screen.getByRole("button", { name: "Actions for Needs review" });

    await user.click(trigger);
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
    const input = screen.getByRole("textbox", { name: "Rename" });
    expect(input).toHaveFocus();
    expect(input).toHaveValue("Needs review");
    await user.clear(input);
    await user.type(input, "Ready for review{Enter}");

    expect(mocks.rename).toHaveBeenCalledExactlyOnceWith(mocks.views[0], "Ready for review");
    expect(screen.queryByRole("textbox", { name: "Rename" })).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
    expect(push).not.toHaveBeenCalled();
  });

  it("returns focus to the row menu when an inline rename is cancelled", async () => {
    const user = userEvent.setup();
    renderPage();
    const trigger = screen.getByRole("button", { name: "Actions for Needs review" });

    await user.click(trigger);
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
    await user.type(screen.getByRole("textbox", { name: "Rename" }), "Discarded{Escape}");

    expect(mocks.rename).not.toHaveBeenCalled();
    expect(screen.getByText("Needs review")).toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it("opens the existing filter editor from the row context menu", async () => {
    const user = userEvent.setup();
    renderPage();

    fireEvent.contextMenu(screen.getByText("Needs review"));
    await user.click(await screen.findByRole("menuitem", { name: "Edit view" }));

    expect(mocks.edit).toHaveBeenCalledExactlyOnceWith(mocks.views[0]);
  });

  it("shares a project view from its row menu without opening it", async () => {
    const projectView = view("project-view", "Project review", {
      scope_type: "project",
      scope_id: "project-1",
    });
    mocks.views = [projectView];
    const user = userEvent.setup();
    const { push } = renderPage();

    await user.click(screen.getByRole("button", { name: "Actions for Project review" }));
    await user.click(await screen.findByRole("menuitem", { name: /^Visible to\s*Only me/ }));
    expect(await screen.findByRole("menuitemradio", { name: "Only me" })).toHaveAttribute("aria-checked", "true");
    // The open submenu marks its parent menu `pointer-events: none` in jsdom.
    fireEvent.click(screen.getByRole("menuitemradio", { name: "Workspace members" }));

    expect(mocks.setVisibility).toHaveBeenCalledWith(projectView, "workspace");
    expect(push).not.toHaveBeenCalled();
  });

  it.each(["my", "unmanaged"])("hides sharing for %s views", async (kind) => {
    mocks.views = [view("v1", "Needs review", { scope_type: kind === "my" ? "my" : "workspace" })];
    mocks.canManage.mockReturnValue(kind !== "unmanaged");
    const user = userEvent.setup();
    renderPage();

    await user.click(screen.getByRole("button", { name: "Actions for Needs review" }));
    expect(await screen.findByRole("menuitem", { name: "Duplicate" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: /^Visible to/ })).not.toBeInTheDocument();
    if (kind === "unmanaged") {
      expect(screen.queryByRole("menuitem", { name: "Edit view" })).not.toBeInTheDocument();
      expect(screen.queryByRole("menuitem", { name: "Rename" })).not.toBeInTheDocument();
    }
  });

  it("stars and unstars without opening the view", async () => {
    const user = userEvent.setup();
    const { push } = renderPage();

    await user.click(screen.getByRole("button", { name: "Remove Needs review from sidebar" }));
    expect(mocks.unstar).toHaveBeenCalledWith("view:v1");
    await user.click(screen.getByRole("button", { name: "Add Team backlog to sidebar" }));
    expect(mocks.star).toHaveBeenCalledWith("view:v2");
    expect(push).not.toHaveBeenCalled();
    expect(useActiveIssueViewStore.getState().active).toEqual({});

    await user.click(screen.getByText("Team backlog"));
    expect(push).toHaveBeenCalledWith("/acme/issues?view=v2");
    expect(useActiveIssueViewStore.getState().active[WORKSPACE_KEY]).toBe("v2");
  });

  it.each([
    ["My work", "my_work"],
    ["Working", "working"],
    ["Subscribed", "subscribed"],
  ])("lists %s as a built-in that is starred on demand and opens its view", async (name, id) => {
    const user = userEvent.setup();
    const { push } = renderPage();

    await user.click(screen.getByRole("button", { name: `Add ${name} to sidebar` }));
    expect(mocks.star).toHaveBeenCalledWith(`builtin:${id}`);
    expect(push).not.toHaveBeenCalled();

    await user.click(screen.getByText(name));
    expect(push).toHaveBeenCalledWith(`/acme/issues?view=${id}`);
    expect(useActiveIssueViewStore.getState().active[WORKSPACE_KEY]).toBe(id);
  });

  it("opens a view in place for a shift-click, which rows never hand to the browser", async () => {
    const user = userEvent.setup();
    const { push } = renderPage();

    await user.keyboard("{Shift>}");
    await user.click(screen.getByText("Team backlog"));
    await user.keyboard("{/Shift}");

    expect(push).toHaveBeenCalledWith("/acme/issues?view=v2");
    expect(useActiveIssueViewStore.getState().active[WORKSPACE_KEY]).toBe("v2");
  });

  it("leaves the open view alone when a view or All issues opens in a new tab", async () => {
    const user = userEvent.setup();
    useActiveIssueViewStore.setState({ active: { [WORKSPACE_KEY]: "v-open" } });
    const openInNewTab = vi.fn();
    renderPage({ openInNewTab });

    const allIssuesRow = screen.getByRole("button", { name: "Add All issues to sidebar" }).closest('[role="row"]')!;
    await user.keyboard("{Meta>}");
    await user.click(screen.getByText("Team backlog"));
    await user.click(allIssuesRow);
    await user.keyboard("{/Meta}");

    expect(openInNewTab).toHaveBeenCalledWith("/acme/issues?view=v2", "Team backlog");
    expect(openInNewTab).toHaveBeenCalledWith("/acme/issues", "All issues");
    expect(useActiveIssueViewStore.getState().active[WORKSPACE_KEY]).toBe("v-open");
  });

  it("opens a built-in view's own URL in a new tab", async () => {
    const user = userEvent.setup();
    const openInNewTab = vi.fn();
    renderPage({ openInNewTab });
    const row = screen
      .getByRole("button", { name: /^(Add My work to|Remove My work from) sidebar$/ })
      .closest('[role="row"]')!;

    await user.keyboard("{Meta>}");
    await user.click(row);
    await user.keyboard("{/Meta}");
    expect(openInNewTab).toHaveBeenCalledWith("/acme/issues?view=my_work", "My work");
  });
});

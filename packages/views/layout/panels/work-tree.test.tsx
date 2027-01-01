import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider, QueryObserver } from "@tanstack/react-query";
import { act, fireEvent, renderHook, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DragEndEvent } from "@dnd-kit/core";
import type { IssueViewPreference } from "@multica/core/api/schemas";
import { issueViewPreferenceOptions } from "@multica/core/issue-views/preferences";
import { buildIssueStatusCatalog } from "@multica/core/issue-statuses/queries";
import { issueTableFacetsOptions } from "@multica/core/issues/queries";
import {
  NO_PROJECT_FACET_KEY,
  NO_PROJECT_ORDER_ID,
  NO_PROJECT_SIDEBAR_SOURCE,
  noProjectCountRequest,
} from "@multica/core/issues/sidebar-list";
import { SIDEBAR_PROJECTS_SCOPE } from "@multica/core/issues/sidebar-project-prefs";
import {
  DEFAULT_SIDEBAR_ISSUE_SETTINGS,
  DEFAULT_SIDEBAR_PROJECT_SETTINGS,
  useSidebarTreeStore,
  type SidebarProjectSettings,
} from "@multica/core/issues/stores/sidebar-tree-store";
import type { SidebarFolder } from "@multica/core/projects/folder-tree";
import type { Project } from "@multica/core/types";
import { DropdownMenuItem } from "@multica/ui/components/ui/dropdown-menu";
import { renderWithI18n } from "../../test/i18n";
import { IssueContextMenuProvider } from "../../issues/actions";
import { registerProjectFoldersExtension, type ProjectFolders } from "../../extensions";
import { issueKeys } from "@multica/core/issues/queries";
import { useSidebarKeptStore } from "@multica/core/issues/stores/sidebar-kept-store";
import type { Issue, ListIssuesResponse } from "@multica/core/types";
import { ApiError } from "@multica/core/api";
import { workspaceUndoStack } from "@multica/core/undo";
import { toast } from "sonner";
import { PanelBody } from "../panel-nav";
import { ProjectsSection, useIssueInTree } from "./work-tree";

const apiMock = vi.hoisted(() => ({ putIssueViewPreference: vi.fn(), updateIssue: vi.fn(), getIssue: vi.fn() }));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: apiMock,
}));

const openCreateIssue = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/issues/stores/create-mode-store", () => ({
  openCreateIssueWithPreference: openCreateIssue,
}));

const dnd = vi.hoisted(() => ({ onDragEnd: undefined as ((event: DragEndEvent) => void) | undefined }));

vi.mock("@dnd-kit/core", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@dnd-kit/core")>();
  return {
    ...actual,
    DndContext: (props: React.ComponentProps<typeof actual.DndContext>) => {
      dnd.onDragEnd = props.onDragEnd;
      return <actual.DndContext {...props} />;
    },
  };
});

const updateIssueMutate = vi.hoisted(() => vi.fn(async (): Promise<unknown> => ({})));
vi.mock("@multica/core/issues/mutations", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/issues/mutations")>()),
  useUpdateIssue: () => ({ mutateAsync: updateIssueMutate }),
}));

const workflowState = vi.hoisted(() => ({ workflows: [] as never[] }));
vi.mock("@multica/core/issue-workflows", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/issue-workflows")>()),
  useIssueWorkflows: () => ({ workflows: workflowState.workflows }),
}));

vi.mock("../../workflows/handoff-confirm-dialog", () => ({
  WorkflowHandoffConfirmDialog: ({
    issue,
    onCancel,
    onConfirm,
  }: {
    issue: { identifier: string } | null;
    onCancel: () => void;
    onConfirm: (options: { stopPreviousRuns: boolean }) => void;
  }) =>
    issue ? (
      <div role="dialog">
        <span>{issue.identifier}</span>
        <button type="button" onClick={onCancel}>
          Cancel handoff
        </button>
        <button type="button" onClick={() => onConfirm({ stopPreviousRuns: false })}>
          Confirm handoff
        </button>
      </div>
    ) : null,
}));

const dragIssueState = vi.hoisted(() => ({ issue: null as import("@multica/core/types").Issue | null }));

vi.mock("./sidebar-tree", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./sidebar-tree")>();
  return {
    ...actual,
    // The pointer-pipeline tests need a draggable issue row inside the
    // projects tree without wiring the sidebar issue queries; one row under
    // each project's disclosed list is enough to exercise the drag. Without
    // a staged issue the sidebar's list mounts as its bare shell, which is
    // all the other tests look at.
    SidebarIssueList: (props: { source: string }) => {
      const issue = dragIssueState.issue;
      if (!issue) return <ul data-sidebar-list={props.source} />;
      return (
        <ul data-sidebar-list={props.source}>
          <actual.SidebarDraggableIssueRow
            wsId="ws-1"
            issue={issue}
            href="#"
            active={false}
            locating={false}
            statusColor={null}
            statusIcon={null}
            statusLabel="Todo"
            onKeyDown={() => {}}
          />
        </ul>
      );
    },
  };
});
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => buildIssueStatusCatalog([]),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "u1" } };
  return {
    useAuthStore: Object.assign(
      (selector?: (s: typeof state) => unknown) => (selector ? selector(state) : state),
      { getState: () => state },
    ),
  };
});
vi.mock("../../navigation", () => ({
  useWarmRoute: () => undefined,
  useIntentNavigate: () => vi.fn(),
  useNavigation: () => ({ getShareableUrl: (path: string) => `https://app.example${path}` }),
  AppLink: ({
    children,
    href,
    newTabTitle: _newTabTitle,
    ...props
  }: { children: ReactNode; href: string; newTabTitle?: string } & React.ComponentProps<"a">) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
}));
vi.mock("../../issues/components/status-icon", () => ({ StatusIcon: () => <span /> }));
vi.mock("@multica/ui/components/common/tooltip-hint", () => ({
  TooltipHint: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...actual, useWorkspacePaths: () => actual.paths.workspace("acme") };
});

const project = (id: string, title: string, icon: string | null = null): Project =>
  ({ id, title, icon, status: "in_progress", issue_count: 4, done_count: 1 }) as Project;
const PROJECTS = [project("p1", "Desktop"), project("p2", "Mobile"), project("p3", "Web")];

beforeEach(() => {
  useSidebarTreeStore.setState({ expanded: [], projectsCollapsed: false });
  apiMock.putIssueViewPreference
    .mockReset()
    .mockImplementation(async ({ prefs }: { prefs: Record<string, unknown> }) => savedPrefs(prefs));
});

afterEach(() => registerProjectFoldersExtension(null));

const GROWTH: SidebarFolder = { id: "f1", name: "Growth", parent_id: null };
const ADS: SidebarFolder = { id: "f2", name: "Ads", parent_id: "f1" };
const moveProject = vi.fn();

/** Registers folders the way packages/ee provides them. */
function provideFolders(folders: SidebarFolder[], folderOf: Record<string, string> = {}, canFile = true) {
  moveProject.mockReset();
  const value: ProjectFolders = {
    folders,
    folderOf: new Map(Object.entries(folderOf)),
    canFile,
    moveProject,
    labels: { group: "Folder", noFolder: "No folder", empty: "No projects", addTo: (name) => `Add to ${name}` },
  };
  registerProjectFoldersExtension({
    useProjectFolders: () => value,
    AddMenuItems: ({ parent }) => <DropdownMenuItem>{parent ? "New subfolder" : "New folder"}</DropdownMenuItem>,
    FolderMenu: () => null,
    ProjectMenuItems: () => null,
    CreateProjectField: () => null,
    Host: () => null,
  });
}

const savedPrefs = (prefs: Record<string, unknown>): IssueViewPreference => ({
  scope_type: "sidebar_projects",
  scope_id: "u1",
  updated_at: "2026-10-31T00:00:00Z",
  prefs: { hidden: [], order: [], ...prefs },
});

function renderSection(
  projects = PROJECTS,
  projectSettings: Partial<SidebarProjectSettings> = {},
  order: string[] = ["p9"],
): QueryClient {
  const qc = new QueryClient({ defaultOptions: { queries: { enabled: false, retry: false } } });
  qc.setQueryData(issueTableFacetsOptions("ws-1", noProjectCountRequest([])).queryKey, {
    query_fingerprint: "",
    total: 0,
    facets: [{ kind: "project", values: [{ key: "p1", count: 3 }, { key: NO_PROJECT_FACET_KEY, count: 7 }] }],
  });
  qc.setQueryData(
    issueViewPreferenceOptions("ws-1", SIDEBAR_PROJECTS_SCOPE).queryKey,
    savedPrefs({
      projects: { ...DEFAULT_SIDEBAR_PROJECT_SETTINGS, ordering: "name", ...projectSettings },
      issues: DEFAULT_SIDEBAR_ISSUE_SETTINGS,
      order,
    }),
  );
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <IssueContextMenuProvider variant="sidebar">
        <PanelBody>
          <ProjectsSection
            wsId="ws-1"
            userId="u1"
            pathname="/acme/issues"
            projects={projects}
            totalProjects={4}
            plainRowsLit
            activeIssueId={null}
            litSource={null}
            locatedSource={null}
          />
        </PanelBody>
      </IssueContextMenuProvider>
    </QueryClientProvider>,
  );
  return qc;
}

const rowNames = () =>
  screen
    .getAllByRole("button", { name: /^(No project|Issues in .+)$/ })
    .map((button) => button.getAttribute("aria-label")?.replace(/^Issues in /, "") ?? button.textContent);

describe("ProjectsSection", () => {
  it("shows the project's chosen icon, keeping the folder when it has none", () => {
    renderSection([project("p1", "Desktop", "🚀"), project("p2", "Mobile")]);
    const iconSlot = (name: string) =>
      screen.getByRole("button", { name: `Issues in ${name}` }).previousElementSibling;
    expect(iconSlot("Desktop")).toHaveTextContent("🚀");
    expect(iconSlot("Desktop")?.querySelector("svg")).toBeNull();
    expect(iconSlot("Mobile")).toHaveTextContent("");
    expect(iconSlot("Mobile")?.querySelector("svg")).not.toBeNull();
  });

  it("shows the folder for every project when minimal icons are on", () => {
    renderSection([project("p1", "Desktop", "🚀")], { minimalIcons: true });
    const iconSlot = screen.getByRole("button", { name: "Issues in Desktop" }).previousElementSibling;
    expect(iconSlot).not.toHaveTextContent("🚀");
    expect(iconSlot?.querySelector("svg")).not.toBeNull();
  });

  it("marks a private project with a lock inside its link", () => {
    renderSection([{ ...project("p1", "Desktop"), visibility: "private" }, { ...project("p2", "Mobile"), visibility: "workspace" }]);
    const lock = screen.getByRole("img", { name: "Visible to project members only" });
    expect(lock.closest("a")).toHaveTextContent("Desktop");
    expect(screen.getAllByRole("img", { name: "Visible to project members only" })).toHaveLength(1);
  });

  it("expands a project in place, keeping its count", () => {
    renderSection(PROJECTS, { showCount: true });
    expect(screen.getAllByText("3")).toHaveLength(3);

    fireEvent.click(screen.getByRole("button", { name: "Issues in Mobile" }));
    expect(useSidebarTreeStore.getState().expanded).toEqual(["project:p2"]);
    expect(screen.getByRole("button", { name: "Issues in Mobile" })).toHaveAttribute("aria-expanded", "true");
    expect(screen.getAllByText("3")).toHaveLength(3);
  });

  it("keeps display settings on the section header only", () => {
    renderSection();
    fireEvent.click(screen.getByRole("button", { name: "Issues in Mobile" }));
    expect(screen.getAllByRole("button", { name: "Project display" })).toHaveLength(1);
  });

  it("saves a manual order for every device, keeping hidden projects after the shown ones", async () => {
    renderSection();
    act(() => dnd.onDragEnd?.({ active: { id: "p3" }, over: { id: "p1" } } as DragEndEvent));
    await waitFor(() => expect(apiMock.putIssueViewPreference).toHaveBeenCalledTimes(1));
    const { prefs } = apiMock.putIssueViewPreference.mock.calls[0]![0];
    expect(prefs.order).toEqual([NO_PROJECT_ORDER_ID, "p3", "p1", "p2", "p9"]);
    expect(prefs.projects.ordering).toBe("manual");
  });

  it("files projects under their folders, which only expand", () => {
    provideFolders([GROWTH], { p2: "f1" });
    renderSection([project("p1", "Desktop"), project("p2", "Mobile")], {}, []);
    expect(screen.queryByRole("link", { name: "Mobile" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Growth" }));
    expect(useSidebarTreeStore.getState().expanded).toEqual(["folder:f1"]);
    const mobile = screen.getByRole("link", { name: "Mobile" });
    expect(mobile.closest("ul")).toHaveAttribute("id", screen.getByRole("button", { name: "Growth" }).getAttribute("aria-controls"));
    expect(rowNames()).toEqual(["No project", "Mobile", "Desktop"]);
  });

  it("keeps an empty folder so projects can be filed in it", () => {
    provideFolders([GROWTH]);
    renderSection(PROJECTS, {}, []);
    fireEvent.click(screen.getByRole("button", { name: "Growth" }));
    expect(screen.getByText("No projects")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add to Growth" })).toBeInTheDocument();
  });

  it("hides a folder whose projects the settings hide", () => {
    provideFolders([GROWTH], { p2: "f1" });
    renderSection([project("p1", "Desktop")], {}, []);
    expect(screen.queryByRole("button", { name: "Growth" })).toBeNull();
  });

  it("files a project dropped on a folder", () => {
    provideFolders([GROWTH]);
    renderSection(PROJECTS, {}, []);
    act(() => dnd.onDragEnd?.({ active: { id: "p1" }, over: { id: "folder-drop:f1" } } as DragEndEvent));
    expect(moveProject).toHaveBeenCalledWith("p1", "f1");
    expect(apiMock.putIssueViewPreference).not.toHaveBeenCalled();
  });

  it("moves a project dragged out of its folder to the top level, where it was dropped", async () => {
    useSidebarTreeStore.setState({ expanded: ["folder:f1"] });
    provideFolders([GROWTH], { p2: "f1" });
    renderSection(PROJECTS, {}, []);
    act(() => dnd.onDragEnd?.({ active: { id: "p2" }, over: { id: "p3" } } as DragEndEvent));
    expect(moveProject).toHaveBeenCalledWith("p2", null);
    await waitFor(() => expect(apiMock.putIssueViewPreference).toHaveBeenCalledTimes(1));
    const { prefs } = apiMock.putIssueViewPreference.mock.calls[0]![0];
    expect(prefs.order).toEqual([NO_PROJECT_ORDER_ID, "f1", "p1", "p2", "p3"]);
  });

  it("files nothing while filing is unavailable, but still lets projects out", () => {
    useSidebarTreeStore.setState({ expanded: ["folder:f1"] });
    provideFolders([GROWTH], { p2: "f1" }, false);
    renderSection(PROJECTS, {}, []);
    expect(screen.queryByRole("button", { name: "Add to Growth" })).toBeNull();
    act(() => dnd.onDragEnd?.({ active: { id: "p1" }, over: { id: "folder-drop:f1" } } as DragEndEvent));
    act(() => dnd.onDragEnd?.({ active: { id: "p3" }, over: { id: "p2" } } as DragEndEvent));
    expect(moveProject).not.toHaveBeenCalled();
    act(() => dnd.onDragEnd?.({ active: { id: "p2" }, over: { id: "p3" } } as DragEndEvent));
    expect(moveProject).toHaveBeenCalledWith("p2", null);
  });

  it("nests subfolders under their folder, before its projects", () => {
    useSidebarTreeStore.setState({ expanded: ["folder:f1", "folder:f2"] });
    provideFolders([ADS, GROWTH], { p1: "f2", p2: "f1" });
    renderSection(PROJECTS, {}, []);
    const ads = screen.getByRole("button", { name: "Ads" });
    expect(ads.closest("ul")).toHaveAttribute("id", screen.getByRole("button", { name: "Growth" }).getAttribute("aria-controls"));
    expect(screen.getByRole("link", { name: "Desktop" }).closest("ul")).toHaveAttribute("id", ads.getAttribute("aria-controls"));
    expect(rowNames()).toEqual(["No project", "Desktop", "Mobile", "Web"]);
  });

  it("offers a project or a subfolder from a folder's add button", async () => {
    provideFolders([GROWTH]);
    renderSection(PROJECTS, {}, []);
    fireEvent.click(screen.getByRole("button", { name: "Add to Growth" }));
    const menu = await screen.findByRole("menu");
    const items = Array.from(menu.querySelectorAll('[role="menuitem"]'), (el) => el.textContent?.trim());
    expect(items).toEqual(["New project", "New subfolder"]);
  });

  it("files a project dropped on a subfolder, and sorts rows within one", async () => {
    useSidebarTreeStore.setState({ expanded: ["folder:f1", "folder:f2"] });
    provideFolders([GROWTH, ADS], { p1: "f2", p2: "f2" });
    renderSection(PROJECTS, {}, []);
    act(() => dnd.onDragEnd?.({ active: { id: "p3" }, over: { id: "folder-drop:f2" } } as DragEndEvent));
    expect(moveProject).toHaveBeenCalledWith("p3", "f2");

    act(() => dnd.onDragEnd?.({ active: { id: "p2" }, over: { id: "p1" } } as DragEndEvent));
    await waitFor(() => expect(apiMock.putIssueViewPreference).toHaveBeenCalledTimes(1));
    const { prefs } = apiMock.putIssueViewPreference.mock.calls[0]![0];
    expect(prefs.order).toEqual([NO_PROJECT_ORDER_ID, "f1", "f2", "p2", "p1", "p3"]);
  });

  it("adds the extension's items to the section's add menu", async () => {
    provideFolders([]);
    renderSection();
    fireEvent.click(screen.getByRole("button", { name: "New project" }));
    const menu = await screen.findByRole("menu");
    const items = Array.from(menu.querySelectorAll('[role="menuitem"]'), (el) => el.textContent?.trim());
    expect(items).toEqual(["New project", "New folder"]);
  });

  it("opens a new project straight from the add button without folders", () => {
    renderSection();
    fireEvent.click(screen.getByRole("button", { name: "New project" }));
    expect(screen.queryByRole("menu")).toBeNull();
  });

  // dnd-kit stops the release's click at the document without cancelling
  // it. Where React listens below the document (Desktop), it never sees that
  // click, so the row must not wait for it before opening on the next one.
  it("does not open the project released at the end of a drag, and opens it on the next click", async () => {
    renderSection();
    const row = screen.getByRole("link", { name: "Mobile" });
    const pointer = { isPrimary: true, button: 0, clientX: 30, clientY: 100 };
    fireEvent.pointerDown(row, pointer);
    fireEvent.pointerMove(document, { ...pointer, clientY: 110 });
    fireEvent.pointerUp(document, { ...pointer, clientY: 110 });

    expect(fireEvent.click(row)).toBe(false);

    await new Promise((resolve) => setTimeout(resolve, 60));
    expect(fireEvent.click(row)).toBe(true);
  });

  it("creates an issue in a project from its row", () => {
    renderSection();
    fireEvent.click(screen.getByRole("button", { name: "New issue in Mobile" }));
    expect(openCreateIssue).toHaveBeenCalledWith({ project_id: "p2" });
  });

  it("opens the project's menu on right-click, led by a new issue in it", async () => {
    renderSection();
    fireEvent.contextMenu(screen.getByText("Mobile"), { clientX: 20, clientY: 40 });

    const menu = await screen.findByRole("menu");
    const items = Array.from(menu.querySelectorAll('[role="menuitem"]'), (el) => el.textContent?.trim());
    expect(items).toEqual([
      "New issue in this project",
      "Rename",
      "Open in new tab",
      "Pin",
      "Copy link",
      "Copy link with title",
      "Archive",
    ]);

    fireEvent.click(screen.getByRole("menuitem", { name: "New issue in this project" }));
    expect(openCreateIssue).toHaveBeenCalledWith({ project_id: "p2" });
  });

  it("lists issues outside every project under No project, which only expands", () => {
    renderSection();
    expect(screen.queryByRole("link", { name: "No project" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "No project" }));
    expect(useSidebarTreeStore.getState().expanded).toEqual([NO_PROJECT_SIDEBAR_SOURCE]);
    expect(screen.getByRole("button", { name: "No project" })).toHaveAttribute("aria-expanded", "true");
    const link = screen.getByRole("link", { name: "View all" });
    expect(link.closest("ul")).toHaveAttribute("data-sidebar-list", NO_PROJECT_SIDEBAR_SOURCE);
    expect(link).toHaveAttribute("href", "/acme/issues?view=no_project");
    link.focus();
    fireEvent.keyDown(link, { key: "ArrowLeft" });
    expect(screen.getByRole("button", { name: "No project" })).toHaveFocus();
    expect(useSidebarTreeStore.getState().expanded).toEqual([]);
  });

  it("counts the open issues outside every project", () => {
    renderSection(PROJECTS, { showCount: true });
    expect(screen.getByRole("button", { name: "No project" }).parentElement).toHaveTextContent("7");
  });

  it("shows no counts by default", () => {
    renderSection();
    expect(screen.queryByText("3")).toBeNull();
    expect(screen.getByRole("button", { name: "No project" }).parentElement).not.toHaveTextContent("7");
  });

  it("creates an issue without a project from the No project row", () => {
    renderSection();
    openCreateIssue.mockClear();
    fireEvent.click(screen.getByRole("button", { name: "New issue without a project" }));
    expect(openCreateIssue).toHaveBeenCalledWith({ project_id: null });
  });

  it("lists No project first, and saves where it is dragged", async () => {
    renderSection();
    expect(rowNames()).toEqual(["No project", "Desktop", "Mobile", "Web"]);

    act(() => dnd.onDragEnd?.({ active: { id: NO_PROJECT_ORDER_ID }, over: { id: "p2" } } as DragEndEvent));
    await waitFor(() => expect(apiMock.putIssueViewPreference).toHaveBeenCalledTimes(1));
    const { prefs } = apiMock.putIssueViewPreference.mock.calls[0]![0];
    expect(prefs.order).toEqual(["p1", "p2", NO_PROJECT_ORDER_ID, "p3", "p9"]);
    expect(prefs.projects.ordering).toBe("manual");
  });

  it("keeps No project where it was dragged", () => {
    renderSection(PROJECTS, { ordering: "manual" }, ["p1", NO_PROJECT_ORDER_ID, "p2", "p3"]);
    expect(rowNames()).toEqual(["Desktop", "No project", "Mobile", "Web"]);
  });

  it("leaves out No project when its setting is off", () => {
    renderSection(PROJECTS, { showNoProject: false });
    expect(screen.queryByRole("button", { name: "No project" })).toBeNull();
  });

  it("collapses from the section label", () => {
    renderSection();
    fireEvent.click(screen.getByRole("button", { name: "Projects" }));
    expect(useSidebarTreeStore.getState().projectsCollapsed).toBe(true);
  });

  // The regression runs the real pointer pipeline: a pointerdown on the
  // staged issue row, a pointermove past dnd-kit's activation distance, and
  // a release — the collision detector's answer decides whether the move
  // request is sent.
  describe("sidebar issue drag", () => {
    const dragIssue = (projectId: string | null): Issue =>
      ({
        id: "i7",
        workspace_id: "ws-1",
        number: 7,
        identifier: "MUL-7",
        title: "Drag me",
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
        metadata: {},
        properties: {},
        labels: [],
        created_at: "2026-01-01T00:00:00Z",
        updated_at: "2026-01-01T00:00:00Z",
      }) as Issue;

    const rect = (y: number, height: number): DOMRect =>
      ({
        x: 0,
        y,
        width: 220,
        height,
        top: y,
        left: 0,
        right: 220,
        bottom: y + height,
        toJSON: () => ({}),
      }) as DOMRect;

    /** Desktop spans [0,100), Mobile [100,200), Web [200,300); the staged
     *  issue row sits at y=150 inside Mobile. Blocks are told apart by the
     *  project link they contain, so the row inside a block never blurs
     *  into its block. */
    const measureBlocks = (panel = rect(0, 400)) =>
      vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
        if (this.classList.contains("overflow-y-auto")) return panel;
        const isRow = this.tagName === "LI" && this.textContent?.includes("Drag me") && !this.querySelector('a[href*="/projects/"]');
        if (isRow) return rect(150, 28);
        if (this.querySelector?.('a[href*="/projects/p1"]')) return rect(0, 100);
        if (this.querySelector?.('a[href*="/projects/p2"]')) return rect(100, 100);
        if (this.querySelector?.('a[href*="/projects/p3"]')) return rect(200, 100);
        return rect(0, 0);
      });

    const dragFromTo = async (fromY: number, toY: number) => {
      const row = screen.getByText("Drag me").closest("li")!;
      const pointer = { isPrimary: true, button: 0, clientX: 30, clientY: fromY };
      fireEvent.pointerDown(row, pointer);
      fireEvent.pointerMove(document, { ...pointer, clientY: fromY + 10 });
      fireEvent.pointerMove(document, { ...pointer, clientY: toY });
      fireEvent.pointerUp(document, { ...pointer, clientY: toY });
      // dnd-kit stops every click at the document until 50ms after a drop.
      // Outlast that timer, or a click on the handoff dialog races it, and it
      // carries over into the next test's drag.
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 60));
      });
    };

    beforeEach(() => {
      updateIssueMutate.mockReset().mockResolvedValue({});
      dragIssueState.issue = dragIssue("p2");
      // The staged row lives under Mobile's disclosed list.
      useSidebarTreeStore.setState({ expanded: ["project:p2"], projectsCollapsed: false });
    });

    afterEach(() => {
      dragIssueState.issue = null;
      vi.restoreAllMocks();
    });

    it("keeps a small drag inside the issue's own project from sending a request", async () => {
      renderSection(PROJECTS, {}, []);
      const spy = measureBlocks();
      await dragFromTo(150, 160);
      expect(updateIssueMutate).not.toHaveBeenCalled();
      spy.mockRestore();
    });

    it("files the issue into the project whose block the pointer released over", async () => {
      renderSection(PROJECTS, {}, []);
      const spy = measureBlocks();
      await dragFromTo(150, 250);
      expect(updateIssueMutate).toHaveBeenCalledWith(
        expect.objectContaining({ id: "i7", project_id: "p3" }),
      );
      spy.mockRestore();
    });

    // Scrolled down by 120px, Desktop's block is clipped by the panel and sits
    // under the fixed panel header, where the pointer can still reach its rect.
    it("ignores a drop on a block that is scrolled out of the panel", async () => {
      renderSection(PROJECTS, {}, []);
      const spy = measureBlocks(rect(120, 280));
      await dragFromTo(150, 50);
      expect(updateIssueMutate).not.toHaveBeenCalled();
      await dragFromTo(150, 250);
      expect(updateIssueMutate).toHaveBeenCalledWith(
        expect.objectContaining({ id: "i7", project_id: "p3" }),
      );
      spy.mockRestore();
    });

    describe("undo", () => {
      const moveAndUndo = async (moved: Partial<Issue>) => {
        updateIssueMutate.mockResolvedValue({ ...dragIssue("p3"), revision: 5, ...moved });
        const qc = renderSection(PROJECTS, {}, []);
        const spy = measureBlocks();
        await dragFromTo(150, 250);
        spy.mockRestore();
        await waitFor(() => expect(workspaceUndoStack.hasUndo("ws-1")).toBe(true));
        await act(async () => {
          await workspaceUndoStack.undoLatest("ws-1");
        });
        return qc;
      };

      beforeEach(() => {
        workspaceUndoStack.clear();
        workflowState.workflows = [];
        apiMock.updateIssue.mockReset().mockImplementation(async (_id: string, patch: object) => ({
          ...dragIssue("p2"),
          ...patch,
          revision: 6,
        }));
      });

      afterEach(() => workspaceUndoStack.clear());

      it("sends back only the project when the move changed nothing else", async () => {
        await moveAndUndo({});
        expect(apiMock.updateIssue).toHaveBeenCalledExactlyOnceWith("i7", {
          project_id: "p2",
          expected_revision: 5,
          suppress_run: true,
        });
      });

      // The server puts an issue that changes column on top of it unless the
      // write names a position, equal numbers in both columns included.
      it("restores the status the target workflow remapped, and the place in its column", async () => {
        dragIssueState.issue = { ...dragIssue("p2"), position: 3 };
        await moveAndUndo({ status: "backlog", position: 3 });
        expect(apiMock.updateIssue).toHaveBeenCalledExactlyOnceWith("i7", {
          project_id: "p2",
          status: "todo",
          position: 3,
          expected_revision: 5,
          suppress_run: true,
        });
      });

      it("restores an unassigned issue after a handoff assigned it", async () => {
        await moveAndUndo({ assignee_type: "agent", assignee_id: "agent-1" });
        expect(apiMock.updateIssue).toHaveBeenCalledExactlyOnceWith("i7", {
          project_id: "p2",
          assignee_type: null,
          assignee_id: null,
          expected_revision: 5,
          suppress_run: true,
        });
      });

      it("restores the previous assignee's type and id after a handoff", async () => {
        dragIssueState.issue = { ...dragIssue("p2"), assignee_type: "member", assignee_id: "user-1" };
        await moveAndUndo({ assignee_type: "agent", assignee_id: "agent-1" });
        expect(apiMock.updateIssue).toHaveBeenCalledExactlyOnceWith(
          "i7",
          expect.objectContaining({ assignee_type: "member", assignee_id: "user-1" }),
        );
      });

      it("reports a conflict instead of overwriting a later edit", async () => {
        const error = vi.spyOn(toast, "error");
        apiMock.updateIssue.mockRejectedValue(
          new ApiError("resource changed since it was loaded", 409, "Conflict", { code: "revision_conflict" }),
        );
        await moveAndUndo({ status: "backlog" });
        expect(apiMock.updateIssue).toHaveBeenCalledOnce();
        expect(error).toHaveBeenCalledExactlyOnceWith(
          "The issue or comment changed. The latest version was refreshed; compare it before saving again.",
        );
      });
    });

    describe("when the issue changed before the drop", () => {
      const conflict = () =>
        new ApiError("resource changed since it was loaded", 409, "Conflict", { code: "revision_conflict" });
      const drop = async () => {
        const qc = renderSection(PROJECTS, {}, []);
        const spy = measureBlocks();
        await dragFromTo(150, 250);
        spy.mockRestore();
        return qc;
      };

      beforeEach(() => {
        workspaceUndoStack.clear();
        workflowState.workflows = [];
        apiMock.updateIssue.mockReset().mockResolvedValue({ ...dragIssue("p2"), revision: 8 });
        apiMock.getIssue.mockReset();
        dragIssueState.issue = { ...dragIssue("p2"), revision: 4 };
      });

      afterEach(() => workspaceUndoStack.clear());

      // Revision 5 assigned the issue. Moving it from the revision-4 row would
      // read that assignment as the move's own and undo would clear it.
      it("refuses the move when someone reassigned it", async () => {
        const error = vi.spyOn(toast, "error");
        const assigned = { ...dragIssue("p2"), assignee_type: "member" as const, assignee_id: "user-2", revision: 5 };
        updateIssueMutate.mockRejectedValue(conflict());
        apiMock.getIssue.mockResolvedValue(assigned);
        await drop();
        await waitFor(() =>
          expect(error).toHaveBeenCalledExactlyOnceWith(
            "The issue or comment changed. The latest version was refreshed; compare it before saving again.",
          ),
        );
        expect(updateIssueMutate).toHaveBeenCalledExactlyOnceWith({
          id: "i7",
          project_id: "p3",
          expected_revision: 4,
        });
        expect(workspaceUndoStack.hasUndo("ws-1")).toBe(false);
      });

      // A comment advances the revision too, and sidebar rows do not follow it.
      it("moves it when only something like a comment was added", async () => {
        const error = vi.spyOn(toast, "error");
        updateIssueMutate
          .mockRejectedValueOnce(conflict())
          .mockResolvedValueOnce({ ...dragIssue("p3"), revision: 7 });
        apiMock.getIssue.mockResolvedValue({ ...dragIssue("p2"), revision: 6 });
        await drop();
        await waitFor(() => expect(workspaceUndoStack.hasUndo("ws-1")).toBe(true));
        expect(updateIssueMutate).toHaveBeenCalledTimes(2);
        expect(updateIssueMutate).toHaveBeenLastCalledWith({ id: "i7", project_id: "p3", expected_revision: 6 });
        expect(error).not.toHaveBeenCalled();
        await act(async () => {
          await workspaceUndoStack.undoLatest("ws-1");
        });
        expect(apiMock.updateIssue).toHaveBeenCalledExactlyOnceWith("i7", {
          project_id: "p2",
          expected_revision: 7,
          suppress_run: true,
        });
      });

      // The dialog names who gets the issue from the status and assignee it
      // opened on. The live update reaches the cache while it is open.
      describe("while the handoff confirmation is open", () => {
        const openThenChange = async (change: Partial<Issue>) => {
          const user = userEvent.setup();
          workflowState.workflows = [
            {
              id: "wf-1",
              workspace_id: "ws-1",
              name: "Handoff",
              description: "",
              is_default: false,
              owner_id: null,
              steps: [{ status_key: "todo", handler: { type: "member" }, instructions: "" }],
              project_ids: ["p3"],
              created_at: "2026-01-01T00:00:00Z",
              updated_at: "2026-01-01T00:00:00Z",
            },
          ] as never[];
          const qc = renderSection(
            PROJECTS.map((p) => (p.id === "p3" ? { ...p, workflow_id: "wf-1" } : p)),
            {},
            [],
          );
          const refresh = vi.spyOn(qc, "invalidateQueries");
          const spy = measureBlocks();
          await dragFromTo(150, 250);
          spy.mockRestore();
          qc.setQueryData(issueKeys.detail("ws-1", "i7"), { ...dragIssue("p2"), revision: 5, ...change });
          await user.click(screen.getByRole("button", { name: "Confirm handoff" }));
          return refresh;
        };

        it.each<[string, Partial<Issue>]>([
          ["status", { status: "in_progress" }],
          ["assignee", { assignee_type: "member", assignee_id: "user-2" }],
        ])("refuses the move when the %s changed", async (_field, change) => {
          const error = vi.spyOn(toast, "error");
          const refresh = await openThenChange(change);
          await waitFor(() =>
            expect(error).toHaveBeenCalledExactlyOnceWith(
              "The issue or comment changed. The latest version was refreshed; compare it before saving again.",
            ),
          );
          expect(updateIssueMutate).not.toHaveBeenCalled();
          expect(refresh).toHaveBeenCalledWith({ queryKey: issueKeys.sidebarAll("ws-1") });
          expect(workspaceUndoStack.hasUndo("ws-1")).toBe(false);
        });

        it("moves it on the current revision when only a comment was added", async () => {
          updateIssueMutate.mockResolvedValue({ ...dragIssue("p3"), revision: 6 });
          await openThenChange({});
          expect(updateIssueMutate).toHaveBeenCalledExactlyOnceWith({
            id: "i7",
            project_id: "p3",
            enter_workflow_step: true,
            expected_revision: 5,
          });
        });
      });
    });

    it("confirms a workflow handoff before the move writes", async () => {
      const user = userEvent.setup();
      // Both inputs are set up before the first render: the move callback
      // captures the projects and workflows it was last rendered with.
      workflowState.workflows = [
        {
          id: "wf-1",
          workspace_id: "ws-1",
          name: "Handoff",
          description: "",
          is_default: false,
          owner_id: null,
          steps: [{ status_key: "todo", handler: { type: "member" }, instructions: "" }],
          project_ids: ["p3"],
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-01-01T00:00:00Z",
        },
      ] as never[];
      renderSection(
        PROJECTS.map((p) => (p.id === "p3" ? { ...p, workflow_id: "wf-1" } : p)),
        {},
        [],
      );
      const spy = measureBlocks();
      await dragFromTo(150, 250);
      // The dialog asks first; nothing has been written yet.
      expect(screen.getByRole("dialog")).toHaveTextContent("MUL-7");
      expect(updateIssueMutate).not.toHaveBeenCalled();
      await user.click(screen.getByRole("button", { name: "Confirm handoff" }));
      expect(updateIssueMutate).toHaveBeenCalledWith(
        expect.objectContaining({ id: "i7", project_id: "p3", enter_workflow_step: true }),
      );
      spy.mockRestore();
    });

    it("writes nothing when the handoff confirmation is cancelled", async () => {
      const user = userEvent.setup();
      // Both inputs are set up before the first render: the move callback
      // captures the projects and workflows it was last rendered with.
      workflowState.workflows = [
        {
          id: "wf-1",
          workspace_id: "ws-1",
          name: "Handoff",
          description: "",
          is_default: false,
          owner_id: null,
          steps: [{ status_key: "todo", handler: { type: "member" }, instructions: "" }],
          project_ids: ["p3"],
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-01-01T00:00:00Z",
        },
      ] as never[];
      renderSection(
        PROJECTS.map((p) => (p.id === "p3" ? { ...p, workflow_id: "wf-1" } : p)),
        {},
        [],
      );
      const spy = measureBlocks();
      await dragFromTo(150, 250);
      await user.click(screen.getByRole("button", { name: "Cancel handoff" }));
      expect(updateIssueMutate).not.toHaveBeenCalled();
      expect(screen.queryByRole("dialog")).toBeNull();
      spy.mockRestore();
    });

    it("keeps the dragged row's li out of the tab order", async () => {
      const user = userEvent.setup();
      renderSection(PROJECTS, {}, []);
      const row = screen.getByText("Drag me").closest("li")!;
      // useDraggable's attributes used to make the li a focusable button
      // around the link and status button while only a pointer sensor exists.
      expect(row).not.toHaveAttribute("tabindex");
      expect(row).not.toHaveAttribute("role");
      for (let i = 0; i < 10; i++) {
        await user.tab();
        expect(document.activeElement?.tagName).not.toBe("LI");
      }
    });
  });
});

describe("work-tree useIssueInTree", () => {
const WS = "ws-1";
const SOURCE = "project:p-1";
const LIST_KEY = [...issueKeys.sidebarAll(WS), SOURCE, {}, 25];

function issue(id: string, identifier: string): Issue {
  return { id, identifier } as Issue;
}

function list(...issues: Issue[]): ListIssuesResponse {
  return { issues, total: issues.length } as ListIssuesResponse;
}

/** A mounted observer on `queryKey`, as a rendered list or detail would hold. */
function observe(qc: QueryClient, queryKey: readonly unknown[]) {
  return new QueryObserver(qc, { queryKey, enabled: false }).subscribe(() => {});
}

function setup(ref: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: Infinity } } });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  );
  const hook = renderHook(() => useIssueInTree(WS, ref), { wrapper });
  return { qc, hook };
}

beforeEach(() => {
  useSidebarKeptStore.setState({ held: {} });
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe("useIssueInTree", () => {
  it("finds the issue once an expanded row's list holds it", () => {
    const { qc, hook } = setup("MUL-1");
    expect(hook.result.current.issueId).toBeNull();

    act(() => {
      observe(qc, LIST_KEY);
      qc.setQueryData(LIST_KEY, list(issue("i-1", "MUL-1")));
    });

    expect(hook.result.current).toEqual({ issueId: "i-1", sources: [SOURCE] });
  });

  it("finds an issue a shown list keeps after its query dropped it", () => {
    const { qc, hook } = setup("i-1");
    act(() => {
      observe(qc, LIST_KEY);
      qc.setQueryData(LIST_KEY, list());
      useSidebarKeptStore.setState({ held: { [SOURCE]: { id: "i-1", index: 0 } } });
    });
    expect(hook.result.current.issueId).toBeNull();

    // The kept issue's detail arriving is what lets the answer match it.
    act(() => {
      qc.setQueryData(issueKeys.detail(WS, "i-1"), issue("i-1", "MUL-1"));
    });

    expect(hook.result.current).toEqual({ issueId: "i-1", sources: [SOURCE] });
  });

  // MUL-9375: opening an issue mounts hundreds of observers on unrelated
  // queries, and a rescan of the whole cache for each blocked the main thread.
  it("does not rescan the cache for queries the answer does not read", () => {
    const { qc } = setup("MUL-1");
    const findAll = vi.spyOn(qc.getQueryCache(), "findAll");

    act(() => {
      for (let i = 0; i < 20; i += 1) {
        observe(qc, ["comments", WS, `c-${i}`]);
        qc.setQueryData(["comments", WS, `c-${i}`], { n: i });
      }
      // A detail no list keeps.
      observe(qc, issueKeys.detail(WS, "i-2"));
      qc.setQueryData(issueKeys.detail(WS, "i-2"), issue("i-2", "MUL-2"));
    });

    expect(findAll).not.toHaveBeenCalled();
  });
});
});

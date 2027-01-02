import React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, screen, waitFor, within } from "@testing-library/react";
import { onlineManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError, setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { recentProjectIds, recordProjectUse } from "@multica/core/projects";
import { projectKeys } from "@multica/core/projects/queries";
import { useModalStore } from "@multica/core/modals";
import userEvent from "@testing-library/user-event";
import type { Project } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { useProjectTabStore } from "@multica/core/projects/tab-store";
import { ProjectDetail } from "./project-detail";

const mocks = vi.hoisted(() => ({
  role: "admin",
  isMobile: false as boolean | undefined,
  defaultLayout: undefined as Record<string, number> | undefined,
  copyText: vi.fn(),
  copyTextAndHtml: vi.fn(),
  deleteProject: vi.fn(),
  updateProject: vi.fn(),
  getProject: vi.fn(),
  getProjectMembers: vi.fn(),
  getProjectSubscription: vi.fn(),
  setProjectSubscription: vi.fn(),
  getShareableUrl: vi.fn((path: string) => `https://app.example${path}`),
  push: vi.fn(),
  replace: vi.fn(),
  recordVisit: vi.fn(),
  toastSuccess: vi.fn(),
  toastError: vi.fn(),
}));

vi.mock("../../links/components/links-section", () => ({
  LinksSection: ({ projectId }: { projectId?: string }) => (
    <div data-testid="project-links" data-project-id={projectId} />
  ),
}));

vi.mock("../../links/components/links-bar", () => ({ LinksBar: () => null }));

vi.mock("@multica/ui/lib/clipboard", () => ({
  copyText: mocks.copyText,
  copyTextAndHtml: mocks.copyTextAndHtml,
}));

vi.mock("../../workflows/project-workflow-sheet", () => ({
  ProjectWorkflowMenuItem: () => null,
  ProjectWorkflowSheet: () => null,
}));
vi.mock("../../workflows/project-workflow-row", () => ({ ProjectWorkflowControl: () => null }));

vi.mock("@multica/core/pins", () => ({
  pinListOptions: () => ({ queryKey: ["pins"], queryFn: async () => [] }),
  useCreatePin: () => ({ mutate: vi.fn() }),
  useDeletePin: () => ({ mutate: vi.fn() }),
}));

vi.mock("@multica/core/workspace/queries", () => ({
  memberListOptions: () => ({
    queryKey: ["members"],
    queryFn: async () => [{ user_id: "user-1", name: "User One", role: mocks.role }],
  }),
  runtimeListOptions: () => ({ queryKey: ["runtimes"], queryFn: async () => [] }),
  agentListOptions: () => ({ queryKey: ["agents"], queryFn: async () => [] }),
  workspaceListOptions: () => ({
    queryKey: ["workspaces"],
    queryFn: async () => [],
  }),
}));

vi.mock("./project-workbench", () => ({
  ProjectWorkbench: ({
    project,
    isMobile,
    openConversation,
    initialTasks,
    openTasks,
    openPanel,
    menu,
  }: {
    project: Project;
    isMobile?: boolean;
    openConversation?: boolean;
    initialTasks?: boolean;
    openTasks?: boolean;
    openPanel?: string;
    menu?: React.ReactNode;
  }) => (
    <div
      data-testid="project-workbench"
      data-project-id={project.id}
      data-is-mobile={isMobile ? "true" : "false"}
      data-open-conversation={!!openConversation}
      data-initial-tasks={!!initialTasks}
      data-open-tasks={!!openTasks}
      data-open-panel={openPanel ?? ""}
    >
      {menu}
    </div>
  ),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "workspace-1",
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } }) => unknown) =>
    selector({ user: { id: "user-1" } }),
}));

vi.mock("@multica/core/chat", () => ({
  useRecentContextStore: (
    selector: (state: { recordVisit: typeof mocks.recordVisit }) => unknown,
  ) => selector({ recordVisit: mocks.recordVisit }),
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    projects: () => "/test-workspace/projects",
  }),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "User One" }),
}));

vi.mock("sonner", () => ({
  toast: { success: mocks.toastSuccess, error: mocks.toastError },
}));

vi.mock("react-resizable-panels", () => ({
  useDefaultLayout: () => ({
    defaultLayout: mocks.defaultLayout,
    onLayoutChanged: vi.fn(),
  }),
  usePanelRef: () => ({
    current: {
      isCollapsed: () => false,
      expand: vi.fn(),
      collapse: vi.fn(),
    },
  }),
}));

vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsMobile: () => mocks.isMobile === true,
  useIsCompact: () => mocks.isMobile === true,
  useMobileBreakpoint: () => mocks.isMobile,
}));

vi.mock("@multica/ui/components/common/emoji-picker", () => ({
  EmojiPicker: () => null,
}));

vi.mock("@multica/ui/components/ui/resizable", () => ({
  ResizablePanelGroup: ({ children }: { children: React.ReactNode }) => (
    <div data-testid="project-resizable-panel-group">{children}</div>
  ),
  ResizablePanel: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
  ResizableHandle: () => <div data-testid="project-resizable-handle" />,
}));

vi.mock("@multica/ui/components/ui/dropdown-menu", () => ({
  DropdownMenu: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  DropdownMenuTrigger: ({ render }: { render: React.ReactNode }) => <>{render}</>,
  DropdownMenuContent: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
  DropdownMenuItem: ({
    children,
    onClick,
    disabled,
  }: {
    children: React.ReactNode;
    onClick?: () => void;
    disabled?: boolean;
  }) => (
    <button type="button" onClick={onClick} disabled={disabled}>
      {children}
    </button>
  ),
  DropdownMenuSeparator: () => <hr />,
}));

vi.mock("@multica/ui/components/ui/tooltip", () => ({
  Tooltip: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  TooltipTrigger: ({ render }: { render: React.ReactNode }) => <>{render}</>,
  TooltipContent: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
}));

vi.mock("@multica/ui/components/ui/sheet", () => ({
  Sheet: ({
    children,
    open = false,
  }: {
    children: React.ReactNode;
    open?: boolean;
    onOpenChange?: (open: boolean) => void;
  }) => (
    <div data-testid="project-mobile-sidebar-sheet" data-open={open ? "true" : "false"}>
      {open ? children : null}
    </div>
  ),
  SheetContent: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
}));

vi.mock("../../editor", () => ({
  TitleEditor: ({
    defaultValue,
    onChange,
    onBlur,
  }: {
    defaultValue: string;
    onChange?: (value: string) => void;
    onBlur?: (value: string) => void;
  }) => {
    const [value, setValue] = React.useState(defaultValue);
    const inputRef = React.useRef<HTMLInputElement>(null);
    // Like the real editor: accept an external value unless the user is typing.
    React.useEffect(() => {
      if (document.activeElement !== inputRef.current) setValue(defaultValue);
    }, [defaultValue]);
    return (
      <input
        ref={inputRef}
        aria-label="Project title"
        value={value}
        onChange={(event) => {
          setValue(event.target.value);
          onChange?.(event.target.value);
        }}
        onBlur={() => onBlur?.(value)}
      />
    );
  },
  ContentEditor: ({ flushPendingOnUnmount }: { flushPendingOnUnmount?: boolean }) => (
    <div
      data-testid="project-description"
      data-flush-on-unmount={flushPendingOnUnmount ? "true" : undefined}
    />
  ),
  ReadonlyContent: ({ content }: { content: string }) => <div>{content}</div>,
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => null,
}));

vi.mock("../../issues/components/priority-icon", () => ({
  PriorityIcon: () => null,
}));

vi.mock("./project-resources-section", () => ({
  ProjectResourcesSection: ({ readOnly }: { readOnly?: boolean }) => (
    <div data-testid="project-resources" data-read-only={String(!!readOnly)} />
  ),
}));

vi.mock("./project-insights", () => ({
  ProjectInsights: ({ onShowActivity }: { onShowActivity: () => void }) => (
    <div data-testid="project-insights">
      <button type="button" onClick={onShowActivity}>View all activity</button>
    </div>
  ),
}));

vi.mock("./project-activity", () => ({
  ProjectActivityPage: () => <div data-testid="project-activity-page" />,
}));

vi.mock("./project-start-date-picker", () => ({
  ProjectStartDatePicker: () => null,
}));

vi.mock("./project-due-date-picker", () => ({
  ProjectDueDatePicker: () => null,
}));

vi.mock("../../issues/surface/issue-surface", () => ({
  IssueSurface: ({
    renderHeader,
  }: {
    renderHeader?: (ctx: { controller: unknown }) => React.ReactNode;
  }) => <>{renderHeader?.({ controller: {} })}</>,
}));

vi.mock("../../issue-views/view-header", () => ({
  IssueViewHeader: ({
    baseMenu,
    afterTitle,
    trailing,
  }: {
    baseMenu?: React.ReactNode;
    afterTitle?: React.ReactNode;
    trailing?: React.ReactNode;
  }) => (
    <header data-testid="issue-view-header">
      {baseMenu}
      {afterTitle}
      {trailing}
    </header>
  ),
}));

vi.mock("../../layout/animated-right-sidebar", () => ({
  AnimatedRightSidebar: ({ children }: { children: React.ReactNode }) => (
    <aside>{children}</aside>
  ),
  getAnimatedRightSidebarInitialOpen: (
    defaultOpen: boolean,
    layout?: Record<string, number>,
  ) => (typeof layout?.sidebar === "number" ? layout.sidebar > 0 : defaultOpen),
  rightSidebarPanelMotionProps: {},
  useRightSidebarShortcut: vi.fn(),
  useAnimatedRightSidebarState: (initialOpen: boolean) => ({
    open: initialOpen,
    defaultOpen: initialOpen,
    toggle: vi.fn(),
    panelRef: { current: null },
    contentRef: { current: null },
    handleResize: vi.fn(),
  }),
}));

const PROJECT: Project = {
  id: "project-1",
  workspace_id: "workspace-1",
  title: "Launch Plan",
  description: null,
  icon: null,
  status: "in_progress",
  priority: "high",
  lead_type: null,
  lead_id: null,
  start_date: null,
  due_date: null,
  created_at: "2026-06-01T00:00:00Z",
  updated_at: "2026-06-01T00:00:00Z",
  issue_count: 3,
  done_count: 1,
  resource_count: 0,
};

let qc: QueryClient;
let pending: ReturnType<typeof deferred>;

function deferred() {
  let resolve!: () => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<void>((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

function projectDetailTree(search = "", extraNav?: Partial<NavigationAdapter>) {
  qc.setQueryData(["members"], [{ user_id: "user-1", name: "User One", role: mocks.role }]);
  const adapter: NavigationAdapter = {
    push: mocks.push,
    replace: mocks.replace,
    back: vi.fn(),
    pathname: "/test-workspace/projects/project-1",
    searchParams: new URLSearchParams(search),
    hash: "",
    getShareableUrl: mocks.getShareableUrl,
    ...extraNav,
  };

  return (
    <QueryClientProvider client={qc}>
      <NavigationProvider value={adapter}>
        <ProjectDetail projectId={PROJECT.id} />
      </NavigationProvider>
    </QueryClientProvider>
  );
}

function renderProjectDetail(search = "", extraNav?: Partial<NavigationAdapter>) {
  return renderWithI18n(projectDetailTree(search, extraNav));
}

beforeEach(() => {
  mocks.role = "admin";
  mocks.isMobile = false;
  mocks.defaultLayout = undefined;
  qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), PROJECT);
  qc.setQueryData(["agents"], []);
  qc.setQueryData(["pins"], []);
  pending = deferred();
  mocks.copyText.mockReset().mockResolvedValue(true);
  mocks.copyTextAndHtml.mockReset().mockResolvedValue(true);
  mocks.updateProject.mockReset();
  mocks.deleteProject.mockReset().mockReturnValue(pending.promise);
  mocks.getProject.mockReset().mockResolvedValue(PROJECT);
  mocks.getProjectMembers.mockReset().mockResolvedValue({ members: [], manager_id: null });
  mocks.getProjectSubscription.mockReset().mockResolvedValue(false);
  mocks.setProjectSubscription.mockReset().mockImplementation(async (_id: string, subscribed: boolean) => subscribed);
  setApiInstance({
    deleteProject: mocks.deleteProject,
    updateProject: mocks.updateProject,
    getProject: mocks.getProject,
    getProjectMembers: mocks.getProjectMembers,
    getProjectSubscription: mocks.getProjectSubscription,
    setProjectSubscription: mocks.setProjectSubscription,
  } as unknown as ApiClient);
  mocks.getShareableUrl.mockClear();
  mocks.push.mockReset();
  mocks.replace.mockReset();
  useProjectTabStore.setState({ lastTab: {} });
  mocks.recordVisit.mockReset();
  mocks.toastSuccess.mockReset();
  mocks.toastError.mockReset();
});

afterEach(() => {
  onlineManager.setOnline(true);
  qc.clear();
  useModalStore.getState().close();
});

it("records a project visit, but not background edits to the open project", async () => {
  recordProjectUse("user-1", "workspace-1", "another");
  renderProjectDetail();
  expect(recentProjectIds("user-1", "workspace-1")[0]).toBe(PROJECT.id);
  recordProjectUse("user-1", "workspace-1", "another");
  qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), { ...PROJECT, title: "Renamed" });
  await waitFor(() => expect(mocks.recordVisit).toHaveBeenCalledWith(
    "workspace-1", expect.objectContaining({ label: "Renamed" }),
  ));
  expect(recentProjectIds("user-1", "workspace-1")[0]).toBe("another");
});

describe("ProjectDetail tabs", () => {
  it("opens on Overview, with the title and description in the page and not the sidebar", () => {
    renderProjectDetail();
    expect(screen.getByRole("tab", { name: "Overview" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("tab", { name: /Issues\s*3/ })).toBeInTheDocument();
    expect(screen.queryByTestId("issue-view-header")).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Description" })).toBeInTheDocument();
    expect(within(screen.getByRole("complementary")).queryByText("Description")).not.toBeInTheDocument();
  });

  it("saves a pending description edit when the tab or page closes", () => {
    renderProjectDetail();
    // Switching tabs unmounts the editor, so a still-debounced edit has to
    // flush then; ContentEditor's own tests cover the flush itself.
    expect(screen.getByTestId("project-description")).toHaveAttribute("data-flush-on-unmount", "true");
  });

  it("opens the panel with the properties, above the insights", () => {
    renderProjectDetail();
    const sidebar = screen.getByRole("complementary");
    const properties = within(sidebar).getByTestId("project-properties");
    expect(within(properties).getByRole("button", { name: "No lead" })).toBeInTheDocument();
    expect(within(sidebar).getByTestId("project-insights")).toBeInTheDocument();
    expect(
      properties.compareDocumentPosition(within(sidebar).getByTestId("project-insights")) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("shows the activity feed for ?tab=activity", async () => {
    renderProjectDetail("tab=activity");
    expect(screen.getByRole("tab", { name: "Activity" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByTestId("project-activity-page")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Description" })).not.toBeInTheDocument();
    expect(within(screen.getByRole("complementary")).getByTestId("project-properties")).toBeInTheDocument();
  });

  it("opens the Activity tab from the sidebar digest", async () => {
    renderProjectDetail();
    await userEvent.click(screen.getByRole("button", { name: "View all activity" }));
    expect(mocks.replace).toHaveBeenCalledWith("/test-workspace/projects/project-1?tab=activity");
  });

  it("shows the issue views for ?tab=issues and remembers that choice", () => {
    renderProjectDetail("tab=issues");
    expect(screen.getByTestId("issue-view-header")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Issues/ })).toHaveAttribute("aria-selected", "true");
    expect(useProjectTabStore.getState().lastTab["project-1"]).toBe("issues");
  });

  it("switches tabs through the URL", async () => {
    renderProjectDetail();
    await userEvent.click(screen.getByRole("tab", { name: /Issues/ }));
    expect(mocks.replace).toHaveBeenCalledWith("/test-workspace/projects/project-1?tab=issues");
    expect(useProjectTabStore.getState().lastTab["project-1"]).toBe("issues");
  });

  it("reopens on the remembered tab unless the project has no issues", () => {
    useProjectTabStore.setState({ lastTab: { "project-1": "issues" } });
    const { unmount } = renderProjectDetail();
    expect(screen.getByTestId("issue-view-header")).toBeInTheDocument();
    unmount();

    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), { ...PROJECT, issue_count: 0, done_count: 0 });
    renderProjectDetail();
    expect(screen.queryByTestId("issue-view-header")).not.toBeInTheDocument();
  });
});

describe("ProjectDetail rename", () => {
  it("opens the rename dialog with the current name from the header menu", async () => {
    const user = userEvent.setup();
    renderProjectDetail();

    await user.click(screen.getByRole("button", { name: "Rename project" }));

    expect(useModalStore.getState()).toMatchObject({
      modal: "project-rename",
      data: { projectId: "project-1", title: "Launch Plan" },
    });
  });
});

describe("ProjectDetail lead permissions", () => {
  it("does not let ordinary members change the lead of a private project", async () => {
    mocks.role = "member";
    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), { ...PROJECT, visibility: "private" });
    renderProjectDetail();
    expect(screen.getByRole("button", { name: "No lead" })).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "No lead" }));
    expect(screen.queryByPlaceholderText("Assign lead...")).not.toBeInTheDocument();
  });

  it("keeps the lead of a workspace project editable for ordinary members", async () => {
    mocks.role = "member";
    renderProjectDetail();
    expect(screen.getByRole("button", { name: "No lead" })).toBeEnabled();
    await userEvent.click(screen.getByRole("button", { name: "No lead" }));
    expect(screen.getByPlaceholderText("Assign lead...")).toBeInTheDocument();
  });
});

describe("ProjectDetail for a guest", () => {
  beforeEach(() => {
    mocks.role = "guest";
    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), { ...PROJECT, description: "Ship the launch." });
  });

  it("keeps sharing, pinning and following, and drops every change to the project", async () => {
    renderProjectDetail();
    expect(screen.getByRole("button", { name: "Copy link" })).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Subscribe to all issues" })).toBeInTheDocument();
    for (const name of ["Rename project", "Archive project", "Delete project"]) {
      expect(screen.queryByRole("button", { name })).not.toBeInTheDocument();
    }
  });

  it("shows the overview as read-only, without the agent context", () => {
    renderProjectDetail();
    expect(screen.getByRole("heading", { name: "Launch Plan" })).toBeInTheDocument();
    expect(screen.getByText("Ship the launch.")).toBeInTheDocument();
    expect(screen.queryByText("Agent context")).not.toBeInTheDocument();
    expect(screen.getByTestId("project-resources")).toHaveAttribute("data-read-only", "true");
    expect(screen.queryByTestId("project-links")).not.toBeInTheDocument();
  });

  it("locks the properties for guests", () => {
    renderProjectDetail();
    const properties = screen.getByTestId("project-properties");
    expect(within(properties).getByRole("button", { name: "No lead" }).closest("[inert]")).not.toBeNull();
    expect(within(properties).getByText("Guests can view this project, but cannot change its properties.")).toBeInTheDocument();
  });

  it("does not ask for the members of a private project it was shared", async () => {
    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), { ...PROJECT, visibility: "private" });
    renderProjectDetail();
    expect(await screen.findByRole("button", { name: "Subscribe to all issues" })).toBeInTheDocument();
    expect(mocks.getProjectMembers).not.toHaveBeenCalled();
  });

  it("says an archived project is archived without offering Restore", () => {
    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), { ...PROJECT, archived_at: "2026-11-01T00:00:00Z" });
    renderProjectDetail();
    expect(screen.getByRole("status")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Restore" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Restore project" })).not.toBeInTheDocument();
  });

  it("does not offer deletion to a creator who is now a guest", () => {
    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), {
      ...PROJECT,
      creator_type: "member",
      creator_id: "user-1",
    });
    renderProjectDetail();
    expect(screen.queryByRole("button", { name: "Delete project" })).not.toBeInTheDocument();
  });

  it("leaves a member's page editable", () => {
    mocks.role = "member";
    renderProjectDetail();
    expect(screen.getByRole("button", { name: "Rename project" })).toBeInTheDocument();
    expect(screen.getByText("Agent context")).toBeInTheDocument();
    expect(screen.getByTestId("project-resources")).toHaveAttribute("data-read-only", "false");
    expect(screen.getByTestId("project-links")).toHaveAttribute("data-project-id", PROJECT.id);
    expect(within(screen.getByTestId("project-properties")).getByRole("button", { name: "No lead" }).closest("[inert]")).toBeNull();
  });
});

describe("ProjectDetail sharing", () => {
  it("copies the platform shareable URL instead of the renderer URL", async () => {
    const user = userEvent.setup();
    renderProjectDetail();

    await user.click(screen.getByRole("button", { name: "Copy link" }));

    expect(mocks.getShareableUrl).toHaveBeenCalledWith(
      "/test-workspace/projects/project-1",
    );
    expect(mocks.copyText).toHaveBeenCalledWith(
      "https://app.example/test-workspace/projects/project-1",
    );
  });

  it("offers Open in Desktop on web and passes the current project path", async () => {
    const user = userEvent.setup();
    const openInDesktop = vi.fn();
    renderProjectDetail("tab=activity", { openInDesktop });

    await user.click(screen.getByRole("button", { name: "Open in Desktop" }));
    expect(openInDesktop).toHaveBeenCalledWith(
      "/test-workspace/projects/project-1?tab=activity",
    );
  });
});

describe("ProjectDetail subscription", () => {
  it("subscribes to every issue in the project and can unsubscribe again", async () => {
    const user = userEvent.setup();
    renderProjectDetail();

    await user.click(await screen.findByRole("button", { name: "Subscribe to all issues" }));
    expect(mocks.setProjectSubscription).toHaveBeenCalledWith("project-1", true);
    expect(mocks.toastSuccess).toHaveBeenCalled();

    await user.click(await screen.findByRole("button", { name: "Unsubscribe from project" }));
    expect(mocks.setProjectSubscription).toHaveBeenLastCalledWith("project-1", false);
    expect(await screen.findByRole("button", { name: "Subscribe to all issues" })).toBeInTheDocument();
  });

  it("keeps the current state and reports a failed update", async () => {
    mocks.setProjectSubscription.mockRejectedValueOnce(new Error("boom"));
    const user = userEvent.setup();
    renderProjectDetail();

    await user.click(await screen.findByRole("button", { name: "Subscribe to all issues" }));
    await waitFor(() => expect(mocks.toastError).toHaveBeenCalled());
    expect(screen.getByRole("button", { name: "Subscribe to all issues" })).toBeInTheDocument();
  });
});

describe("ProjectDetail copy link with title", () => {
  it("copies the project title as a Markdown link and an HTML anchor", async () => {
    const user = userEvent.setup();
    renderProjectDetail();

    await user.click(screen.getByRole("button", { name: "Copy link with title" }));

    expect(mocks.copyTextAndHtml).toHaveBeenCalledWith(
      "[Launch Plan](https://app.example/test-workspace/projects/project-1)",
      '<a href="https://app.example/test-workspace/projects/project-1">Launch Plan</a>',
    );
    expect(mocks.toastSuccess).toHaveBeenCalledWith("Link copied with title");
  });

  it("reports a failed copy without a success toast", async () => {
    mocks.copyTextAndHtml.mockResolvedValueOnce(false);
    const user = userEvent.setup();
    renderProjectDetail();

    await user.click(screen.getByRole("button", { name: "Copy link with title" }));

    expect(mocks.toastError).toHaveBeenCalledWith("Failed to copy link");
    expect(mocks.toastSuccess).not.toHaveBeenCalled();
  });
});

describe("ProjectDetail access refresh", () => {
  const queryKey = projectKeys.detail("workspace-1", PROJECT.id);

  it.each([403, 404])("discards a cached project after a %i and allows access to return", async (status) => {
    renderProjectDetail();
    expect(screen.getByTestId("project-description")).toBeInTheDocument();
    const denial = new ApiError("Unavailable", status, "Unavailable");
    mocks.getProject.mockRejectedValueOnce(denial);
    await act(async () => {
      await qc.invalidateQueries({ queryKey, exact: true });
    });
    expect(await screen.findByText("Project not found")).toBeInTheDocument();
    expect(screen.queryByTestId("project-description")).not.toBeInTheDocument();
    expect(qc.getQueryData(queryKey)).toBeUndefined();
    expect(qc.getQueryState(queryKey)?.error).toBe(denial);
    expect(mocks.getProject).toHaveBeenCalledOnce();

    await act(async () => {
      await qc.invalidateQueries({ queryKey, exact: true });
    });
    expect(await screen.findByTestId("project-description")).toBeInTheDocument();
  });

  it("keeps the current project on a transient refetch failure", async () => {
    renderProjectDetail();
    const failure = new ApiError("Unavailable", 503, "Service Unavailable");
    mocks.getProject.mockRejectedValueOnce(failure);
    await act(async () => {
      await qc.invalidateQueries({ queryKey, exact: true });
    });
    expect(qc.getQueryState(queryKey)?.error).toBe(failure);
    expect(qc.getQueryData(queryKey)).toEqual(PROJECT);
    expect(screen.getByTestId("project-description")).toBeInTheDocument();
  });
});

describe("ProjectDetail project deletion", () => {
  it("allows cancelling an offline detail deletion without executing it on reconnect", async () => {
    onlineManager.setOnline(false);
    renderProjectDetail();
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Delete project" }));
    await user.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(mocks.toastError).toHaveBeenCalledWith(
      "You're offline. Reconnect and try deleting again.",
    ));
    expect(mocks.deleteProject).not.toHaveBeenCalled();
    expect(qc.getQueryData(projectKeys.detail("workspace-1", PROJECT.id))).toEqual(PROJECT);
    const dialog = screen.getByRole("alertdialog");
    expect(within(dialog).getByRole("button", { name: "Delete" })).toBeEnabled();
    const cancel = within(dialog).getByRole("button", { name: "Cancel" });
    expect(cancel).toBeEnabled();
    await user.click(cancel);
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    await act(async () => {
      onlineManager.setOnline(true);
      await qc.resumePausedMutations();
    });
    expect(mocks.deleteProject).not.toHaveBeenCalled();
    expect(mocks.push).not.toHaveBeenCalled();
  });

  it("requires confirmation and navigates only after deletion succeeds", async () => {
    const user = userEvent.setup();
    renderProjectDetail();

    await user.click(screen.getByRole("button", { name: "Delete project" }));

    expect(screen.getByRole("alertdialog")).toBeInTheDocument();
    expect(mocks.deleteProject).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Delete" }));

    await waitFor(() => expect(mocks.deleteProject).toHaveBeenCalledWith(PROJECT.id));
    expect(mocks.push).not.toHaveBeenCalled();
    const dialog = screen.getByRole("alertdialog");
    const confirm = within(dialog).getByRole("button", { name: "Delete" });
    expect(confirm).toBeDisabled();
    expect(confirm).toHaveAttribute("aria-busy", "true");
    expect(confirm.querySelector("svg")).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Cancel" })).toBeDisabled();
    await user.keyboard("{Escape}");
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();
    await user.click(confirm);
    expect(mocks.deleteProject).toHaveBeenCalledOnce();
    await act(async () => pending.resolve());
    await waitFor(() => expect(mocks.toastSuccess).toHaveBeenCalledWith("Project deleted"));
    expect(mocks.push).toHaveBeenCalledWith("/test-workspace/projects");
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(mocks.getProject).not.toHaveBeenCalled();
    expect(screen.queryByText("Project not found")).not.toBeInTheDocument();
  });

  it.each([
    ["403", new Error("Forbidden")],
    ["network error", new TypeError("Failed to fetch")],
  ])("reports %s, retains the detail and allows retry", async (_label, error) => {
    renderProjectDetail();
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Delete project" }));
    await user.click(within(screen.getByRole("alertdialog")).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(mocks.deleteProject).toHaveBeenCalledOnce());
    await act(async () => pending.reject(error));
    await waitFor(() => expect(mocks.toastError).toHaveBeenCalledWith(error.message));
    const confirm = within(screen.getByRole("alertdialog")).getByRole("button", { name: "Delete" });
    expect(confirm).toBeEnabled();
    expect(qc.getQueryData(projectKeys.detail("workspace-1", PROJECT.id))).toEqual(PROJECT);
    expect(mocks.push).not.toHaveBeenCalled();
    expect(mocks.getProject).not.toHaveBeenCalled();
    mocks.deleteProject.mockResolvedValue(undefined);
    await user.click(confirm);
    await waitFor(() => expect(mocks.push).toHaveBeenCalledWith("/test-workspace/projects"));
    expect(mocks.deleteProject).toHaveBeenCalledTimes(2);
  });

  it("offers deletion to the project creator", () => {
    mocks.role = "member";
    PROJECT.creator_type = "member";
    PROJECT.creator_id = "user-1";
    try {
      renderProjectDetail();
      expect(screen.getByRole("button", { name: "Delete project" })).toBeInTheDocument();
    } finally {
      delete PROJECT.creator_type;
      delete PROJECT.creator_id;
    }
  });

  it("does not offer project deletion to regular members with an unknown creator", () => {
    mocks.role = "member";

    renderProjectDetail();

    expect(
      screen.queryByRole("button", { name: "Delete project" }),
    ).not.toBeInTheDocument();
  });
});

describe("ProjectDetail loading skeleton", () => {
  beforeEach(() => {
    qc.removeQueries({ queryKey: projectKeys.detail("workspace-1", PROJECT.id) });
    mocks.getProject.mockReturnValue(new Promise<never>(() => {}));
  });

  it("renders aligned page header, tab slots, body, and 320px desktop sidebar while loading", () => {
    renderProjectDetail();

    const skeleton = screen.getByTestId("project-detail-skeleton");
    expect(skeleton).toHaveAttribute("data-mc", "object-page");
    expect(skeleton).toHaveAttribute("data-type", "project");
    expect(skeleton).toHaveAttribute("aria-busy", "true");
    expect(skeleton.querySelector('header[data-mc="page-header"]')).not.toBeNull();
    expect(screen.getByTestId("project-detail-skeleton-tabs").children).toHaveLength(3);

    const sidebar = screen.getByTestId("project-detail-skeleton-sidebar");
    expect(sidebar.className).toContain("w-80");
    expect(sidebar.className).toContain("border-l");
  });

  it("omits the desktop sidebar placeholder when the saved layout collapsed it", () => {
    mocks.defaultLayout = { content: 100, sidebar: 0 };
    renderProjectDetail();

    expect(screen.getByTestId("project-detail-skeleton")).toBeInTheDocument();
    expect(screen.queryByTestId("project-detail-skeleton-sidebar")).not.toBeInTheDocument();
  });

  it("matches a saved custom sidebar width percentage during loading", () => {
    mocks.defaultLayout = { content: 72, sidebar: 28 };
    renderProjectDetail();

    const sidebar = screen.getByTestId("project-detail-skeleton-sidebar");
    expect(sidebar).toHaveStyle({ width: "28%" });
  });

  it("hides the desktop sidebar placeholder on mobile viewports", () => {
    mocks.isMobile = true;
    renderProjectDetail();

    expect(screen.getByTestId("project-detail-skeleton")).toBeInTheDocument();
    expect(screen.queryByTestId("project-detail-skeleton-sidebar")).not.toBeInTheDocument();
  });
});

describe("ProjectDetail mobile layout", () => {
  it("renders a plain container instead of ResizablePanelGroup", () => {
    mocks.isMobile = true;
    renderProjectDetail();

    expect(screen.queryByTestId("project-resizable-panel-group")).not.toBeInTheDocument();
    expect(screen.queryByTestId("project-resizable-handle")).not.toBeInTheDocument();
    expect(screen.getByTestId("project-mobile-page").className).toContain("min-w-0");
    expect(screen.getByRole("tab", { name: "Overview" })).toHaveAttribute("aria-selected", "true");
    expect(screen.queryByRole("complementary")).not.toBeInTheDocument();
    expect(screen.getByTestId("project-mobile-sidebar-sheet")).toHaveAttribute("data-open", "false");
  });

  it("opens the properties sidebar in a sheet", async () => {
    mocks.isMobile = true;
    renderProjectDetail();

    await userEvent.click(screen.getByRole("button", { name: "Toggle right sidebar" }));

    const sheet = screen.getByTestId("project-mobile-sidebar-sheet");
    expect(sheet).toHaveAttribute("data-open", "true");
    expect(within(sheet).getByTestId("project-properties")).toBeInTheDocument();
    expect(within(sheet).getByTestId("project-insights")).toBeInTheDocument();
    expect(screen.queryByTestId("project-resizable-panel-group")).not.toBeInTheDocument();
  });

  it("keeps the desktop resizable layout above the mobile breakpoint", () => {
    renderProjectDetail();

    expect(screen.getByTestId("project-resizable-panel-group")).toBeInTheDocument();
    expect(screen.getByTestId("project-resizable-handle")).toBeInTheDocument();
    expect(screen.queryByTestId("project-mobile-sidebar-sheet")).not.toBeInTheDocument();
    expect(screen.getByRole("complementary")).toBeInTheDocument();
  });

  it("does not mount the desktop resizable group until the breakpoint is known", () => {
    mocks.isMobile = undefined;
    renderProjectDetail();

    expect(screen.getByTestId("project-layout-pending")).toBeInTheDocument();
    expect(screen.queryByTestId("project-resizable-panel-group")).not.toBeInTheDocument();
    expect(screen.queryByTestId("project-resizable-handle")).not.toBeInTheDocument();
    expect(screen.queryByTestId("project-mobile-page")).not.toBeInTheDocument();
    expect(screen.queryByTestId("project-mobile-sidebar-sheet")).not.toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Overview" })).toBeInTheDocument();
  });

  it("keeps an unsaved overview title when crossing the mobile breakpoint", async () => {
    const user = userEvent.setup();
    const view = renderProjectDetail();

    const input = screen.getByRole("textbox", { name: "Project title" });
    expect(input).toHaveValue("Launch Plan");
    await user.clear(input);
    await user.type(input, "Draft title");
    expect(input).toHaveValue("Draft title");

    mocks.isMobile = true;
    view.rerender(projectDetailTree());

    expect(screen.getByTestId("project-mobile-page")).toBeInTheDocument();
    expect(screen.queryByTestId("project-resizable-panel-group")).not.toBeInTheDocument();
    expect(screen.getByRole("textbox", { name: "Project title" })).toHaveValue("Draft title");

    mocks.isMobile = false;
    view.rerender(projectDetailTree());

    expect(screen.getByTestId("project-resizable-panel-group")).toBeInTheDocument();
    expect(screen.getByRole("textbox", { name: "Project title" })).toHaveValue("Draft title");
  });

  it("does not light the sidebar toggle before the breakpoint is known", () => {
    mocks.isMobile = undefined;
    renderProjectDetail();

    expect(screen.getByRole("button", { name: "Toggle right sidebar" })).toHaveClass("text-muted-foreground");
  });

  it("follows an external rename after the title loses focus, in place and across the breakpoint", async () => {
    const user = userEvent.setup();
    const view = renderProjectDetail();

    const input = screen.getByRole("textbox", { name: "Project title" });
    await user.click(input);
    act(() => input.blur());

    act(() => {
      qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), { ...PROJECT, title: "Renamed elsewhere" });
    });
    await waitFor(() =>
      expect(screen.getByRole("textbox", { name: "Project title" })).toHaveValue("Renamed elsewhere"),
    );

    mocks.isMobile = true;
    view.rerender(projectDetailTree());
    expect(screen.getByRole("textbox", { name: "Project title" })).toHaveValue("Renamed elsewhere");
  });

  it("restores the saved title after the title is cleared and loses focus", async () => {
    const user = userEvent.setup();
    const view = renderProjectDetail();

    const input = screen.getByRole("textbox", { name: "Project title" });
    await user.clear(input);
    act(() => input.blur());

    mocks.isMobile = true;
    view.rerender(projectDetailTree());
    expect(screen.getByRole("textbox", { name: "Project title" })).toHaveValue("Launch Plan");
  });
});

describe("ProjectDetail shared project with private Lead chat", () => {
  it("opens incoming view links without treating a restored view as a task entry", async () => {
    qc.setQueryData(["workspaces"], [{ id: "workspace-1", feature_flags: { multica_v1: true } }]);
    const bare = renderProjectDetail();
    const workbench = await screen.findByTestId("project-workbench");
    bare.rerender(projectDetailTree("?view=saved"));
    expect(workbench).toHaveAttribute("data-open-tasks", "false");
    bare.rerender(projectDetailTree("?view=saved&tab=issues"));
    expect(screen.getByTestId("project-workbench")).toHaveAttribute("data-open-tasks", "true");
    bare.unmount();

    const linked = renderProjectDetail("?view=saved");
    expect(await screen.findByTestId("project-workbench")).toHaveAttribute("data-open-tasks", "true");
    linked.rerender(projectDetailTree("?view=saved&tab=chat"));
    expect(screen.getByTestId("project-workbench")).toHaveAttribute("data-open-conversation", "true");
    // Opening Activity from chat while a view param stays in the URL must not force tasks open.
    linked.rerender(projectDetailTree("?view=saved&tab=activity"));
    expect(screen.getByTestId("project-workbench")).toHaveAttribute("data-open-tasks", "false");
    expect(screen.getByTestId("project-workbench")).toHaveAttribute("data-open-panel", "activity");
  });

  it.each(["tab=chat", "tab=overview", "tab=activity", "tab=issues&layout=list"])(
    "keeps the same workbench when consuming %s",
    async (query) => {
      qc.setQueryData(["workspaces"], [{ id: "workspace-1", feature_flags: { multica_v1: true } }]);
      const view = renderProjectDetail(query);
      const original = await screen.findByTestId("project-workbench");
      view.rerender(projectDetailTree());
      expect(screen.getByTestId("project-workbench")).toBe(original);
    },
  );

  it("routes a verified notification to the conversation instead of remembered tasks", async () => {
    qc.setQueryData(["workspaces"], [
      { id: "workspace-1", feature_flags: { multica_v1: true } },
    ]);
    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), {
      ...PROJECT, lead_agent_id: "agent-lead", chat_session_id: "mine", chat_session_owner_id: "user-1",
    });
    qc.setQueryData(["project-chat-target", "workspace-1", "user-1", PROJECT.id, "mine", "reply"], [
      { session_id: "mine", project_id: PROJECT.id },
    ]);
    renderProjectDetail("?chat=mine&alert=reply");
    expect(await screen.findByTestId("project-workbench")).toHaveAttribute("data-open-conversation", "true");
  });

  it("stays on the shared view when an older server names another member's chat", () => {
    qc.setQueryData(["agents"], [{ id: "agent-lead", name: "Lead" }]);
    qc.setQueryData(["workspaces"], [
      { id: "workspace-1", feature_flags: { multica_v1: true } },
    ]);
    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), {
      ...PROJECT,
      lead_agent_id: "agent-lead",
      chat_session_id: "chat-owner",
      chat_session_owner_id: "user-owner",
    });

    renderProjectDetail();

    expect(screen.queryByTestId("project-workbench")).not.toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Overview" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Issues\s*3/ })).toBeInTheDocument();
  });

  it("renders ProjectWorkbench in mobile mode on narrow viewports for the chat owner", async () => {
    mocks.isMobile = true;
    qc.setQueryData(["workspaces"], [
      { id: "workspace-1", feature_flags: { multica_v1: true } },
    ]);
    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), {
      ...PROJECT,
      lead_agent_id: "agent-lead",
      chat_session_id: "chat-owner",
      chat_session_owner_id: "user-1",
    });

    renderProjectDetail();

    const workbench = await screen.findByTestId("project-workbench");
    expect(workbench).toHaveAttribute("data-is-mobile", "true");
    expect(workbench).toHaveAttribute("data-open-panel", "");

    // Workbench menu pushes ?tab=activity so Activity opens in-place and browser Back returns cleanly.
    const activityItem = screen.getByRole("button", { name: "Activity" });
    await userEvent.click(activityItem);
    expect(mocks.push).toHaveBeenCalledWith("/test-workspace/projects/project-1?tab=activity");
  });

  it("replaces ?tab=overview with ?tab=activity from the project menu so closing still pops in one step", async () => {
    qc.setQueryData(["workspaces"], [
      { id: "workspace-1", feature_flags: { multica_v1: true } },
    ]);
    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), {
      ...PROJECT,
      lead_agent_id: "agent-lead",
      chat_session_id: "chat-owner",
      chat_session_owner_id: "user-1",
    });

    renderProjectDetail("?tab=overview");
    await screen.findByTestId("project-workbench");
    mocks.push.mockClear();
    mocks.replace.mockClear();

    await userEvent.click(screen.getByRole("button", { name: "Activity" }));
    expect(mocks.replace).toHaveBeenCalledWith("/test-workspace/projects/project-1?tab=activity");
    expect(mocks.push).not.toHaveBeenCalled();
  });

  it("opens ?tab=activity and ?tab=overview inside ProjectWorkbench instead of falling back to legacy tabs", async () => {
    mocks.isMobile = true;
    qc.setQueryData(["workspaces"], [
      { id: "workspace-1", feature_flags: { multica_v1: true } },
    ]);
    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), {
      ...PROJECT,
      lead_agent_id: "agent-lead",
      chat_session_id: "chat-owner",
      chat_session_owner_id: "user-1",
    });

    const view = renderProjectDetail("?tab=activity");

    const activityWb = await screen.findByTestId("project-workbench");
    expect(activityWb).toHaveAttribute("data-open-panel", "activity");
    expect(screen.queryByTestId("project-activity-page")).not.toBeInTheDocument();

    view.rerender(projectDetailTree("?tab=overview"));
    expect(screen.getByTestId("project-workbench")).toBe(activityWb);
    expect(activityWb).toHaveAttribute("data-open-panel", "overview");

    view.rerender(projectDetailTree("?tab=chat"));
    expect(screen.getByTestId("project-workbench")).toBe(activityWb);
    expect(activityWb).toHaveAttribute("data-open-conversation", "true");
    expect(activityWb).toHaveAttribute("data-open-panel", "");
  });

  it("reopens a workbench link drawer URL on the full-screen issue board", async () => {
    qc.setQueryData(["workspaces"], [
      { id: "workspace-1", feature_flags: { multica_v1: true } },
    ]);
    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), {
      ...PROJECT,
      lead_agent_id: "agent-lead",
      chat_session_id: "chat-owner",
      chat_session_owner_id: "user-1",
    });

    renderProjectDetail("?tab=link%3Adashboard");
    const workbench = await screen.findByTestId("project-workbench");
    expect(workbench).toHaveAttribute("data-initial-tasks", "true");
    expect(workbench).toHaveAttribute("data-open-conversation", "false");
  });

  it("preserves legacy ?tab=activity page for guests and archived projects without chat", () => {
    qc.setQueryData(["workspaces"], [
      { id: "workspace-1", feature_flags: { multica_v1: true } },
    ]);
    mocks.role = "guest";
    renderProjectDetail("?tab=activity");

    expect(screen.queryByTestId("project-workbench")).not.toBeInTheDocument();
    expect(screen.getByTestId("project-activity-page")).toBeInTheDocument();
  });

  it("keeps standard shared project view on mobile for a non-owner member", () => {
    mocks.isMobile = true;
    qc.setQueryData(["workspaces"], [
      { id: "workspace-1", feature_flags: { multica_v1: true } },
    ]);
    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), {
      ...PROJECT,
      lead_agent_id: "agent-lead",
      chat_session_id: "chat-owner",
      chat_session_owner_id: "user-owner",
    });

    renderProjectDetail();

    expect(screen.queryByTestId("project-workbench")).not.toBeInTheDocument();
    expect(screen.getByTestId("project-mobile-page")).toBeInTheDocument();
  });

  it("renders ProjectWorkbench for the chat owner when the workspace flag is enabled", async () => {
    qc.setQueryData(["workspaces"], [
      { id: "workspace-1", feature_flags: { multica_v1: true } },
    ]);
    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), {
      ...PROJECT,
      lead_agent_id: "agent-lead",
      chat_session_id: "chat-owner",
      chat_session_owner_id: "user-1",
    });

    renderProjectDetail();

    expect(await screen.findByTestId("project-workbench")).toBeInTheDocument();
  });

  it.each([
    { name: "opens the workbench to choose a Lead Agent", project: {}, role: "member", workbench: true },
    { name: "keeps an archived project read-only", project: { archived_at: "2026-01-01T00:00:00Z" }, role: "member", workbench: false },
    { name: "tells a guest why there is no chat", project: {}, role: "guest", workbench: false },
  ])("without a chat of their own: $name", async ({ project, role, workbench }) => {
    qc.setQueryData(["workspaces"], [
      { id: "workspace-1", feature_flags: { multica_v1: true } },
    ]);
    mocks.role = role;
    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), {
      ...PROJECT,
      ...project,
      lead_agent_id: null,
      chat_session_id: null,
      chat_session_owner_id: null,
    });

    renderProjectDetail();

    if (workbench) {
      expect(await screen.findByTestId("project-workbench")).toBeInTheDocument();
    } else {
      expect(screen.getByRole("tab", { name: "Overview" })).toBeInTheDocument();
      expect(screen.queryByTestId("project-workbench")).not.toBeInTheDocument();
    }
    expect(Boolean(screen.queryByTestId("project-guest-chat-note"))).toBe(role === "guest");
  });

  it("renders ProjectWorkbench and verifies ?chat= deep link on the classic layout, and shows the classic page on a server without the new Projects", async () => {
    qc.setQueryData(["workspaces"], [
      { id: "workspace-1", feature_flags: { new_project: true, multica_v1: false } },
    ]);
    qc.setQueryData(projectKeys.detail("workspace-1", PROJECT.id), {
      ...PROJECT,
      lead_agent_id: "agent-lead",
      chat_session_id: "mine",
      chat_session_owner_id: "user-1",
    });
    qc.setQueryData(["project-chat-target", "workspace-1", "user-1", PROJECT.id, "mine", "reply"], [
      { session_id: "mine", project_id: PROJECT.id },
    ]);

    const view = renderProjectDetail("?chat=mine&alert=reply");
    expect(await screen.findByTestId("project-workbench")).toHaveAttribute("data-open-conversation", "true");
    view.unmount();

    // A server up to v0.19.1 answers 403 to the project chat, so keep classic tabs.
    qc.setQueryData(["workspaces"], [
      { id: "workspace-1", feature_flags: { new_project: false, multica_v1: false } },
    ]);
    renderProjectDetail();
    expect(screen.queryByTestId("project-workbench")).not.toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Overview" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Issues\s*3/ })).toBeInTheDocument();
  });
});

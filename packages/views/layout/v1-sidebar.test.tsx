import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { SidebarProvider, useSidebar } from "@multica/ui/components/ui/sidebar";
import { RESOURCES } from "../locales";
import { V1CompactNavSheet, V1Sidebar } from "./v1-sidebar";
import { useV1SidebarStore } from "@multica/core/navigation";

const navState = vi.hoisted(() => ({
  pathname: "/acme/issues",
  searchParams: new URLSearchParams(),
  push: vi.fn(),
  isGuest: false,
  role: "admin" as "owner" | "admin" | "member" | "guest",
  stuckCount: 0,
  inboxUnread: 0,
  inboxItems: [] as Array<{
    id: string;
    issue_id: string | null;
    read: boolean;
    archived: boolean;
  }>,
  activeTasks: [] as Array<{ id: string; issue_id: string; status: string }>,
  subscribedIssueIds: [] as string[],
  quotaTone: "none" as "none" | "healthy" | "warning",
  globalPins: [] as Array<{ id: string; item_type: "issue" | "project"; item_id: string }>,
  isActivePinnedRoute: false,
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string; name: string } }) => unknown) =>
    selector({ user: { id: "u-1", name: "Alex" } }),
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({
    id: "ws-1",
    slug: "acme",
    name: "Acme",
    feature_flags: { multica_v1: true },
  }),
  useWorkspacePaths: () => ({
    inbox: () => "/acme/inbox",
    chat: () => "/acme/chat",
    agents: () => "/acme/agents",
    newAgent: () => "/acme/agents/new",
    agentDetail: (id: string) => `/acme/agents/${id}`,
    squads: () => "/acme/squads",
    squadDetail: (id: string) => `/acme/squads/${id}`,
    projects: () => "/acme/projects",
    projectDetail: (id: string) => `/acme/projects/${id}`,
    issues: () => "/acme/issues",
    myIssues: () => "/acme/my-issues",
    views: () => "/acme/views",
    docs: () => "/acme/docs",
    autopilots: () => "/acme/autopilots",
    settings: () => "/acme/settings",
    runtimes: () => "/acme/runtimes",
    runtimeSettings: (machineId: string, runtimeId: string) =>
      `/acme/runtimes/${machineId}/${runtimeId}`,
    skills: () => "/acme/skills",
    apps: () => "/acme/apps",
    usage: () => "/acme/usage",
  }),
}));

vi.mock("@multica/core/permissions", () => ({
  useIsGuest: () => navState.isGuest,
  useCurrentMember: () => ({ userId: "u-1", role: navState.role, isLoading: false }),
}));

vi.mock("@multica/core/agents", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/agents")>();
  return {
    ...actual,
    agentTaskSnapshotOptions: () => ({
      queryKey: ["agent-task-snapshot"],
      queryFn: async () => navState.activeTasks,
      initialData: navState.activeTasks,
    }),
  };
});

vi.mock("@multica/core/issues/subscribed", () => ({
  subscribedIssueIdsOptions: () => ({
    queryKey: ["issue-subscribed"],
    queryFn: async () => navState.subscribedIssueIds,
    initialData: navState.subscribedIssueIds,
  }),
}));

vi.mock("@multica/core/inbox/queries", () => ({
  useInboxUnreadCount: () => navState.inboxUnread,
  inboxListOptions: () => ({
    queryKey: ["inbox-list"],
    queryFn: async () => navState.inboxItems,
    initialData: navState.inboxItems,
  }),
  snoozedInboxOptions: () => ({
    queryKey: ["inbox-snoozed"],
    queryFn: async () => [],
    initialData: [],
  }),
  deduplicateInboxItems: <T extends { archived?: boolean }>(items: readonly T[]) =>
    items.filter((item) => !item.archived),
}));

vi.mock("@multica/core/inbox/use-snooze-wake", () => ({
  useInboxSnoozeWake: () => {},
}));

vi.mock("@multica/core/command-bar", () => ({
  useSearchStore: { getState: () => ({ setOpen: vi.fn() }) },
}));

vi.mock("@multica/core/modals", () => ({
  useModalStore: (selector: (s: { open: () => void }) => unknown) =>
    selector({ open: vi.fn() }),
}));

vi.mock("@multica/core/shortcuts", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/shortcuts")>();
  return {
    ...actual,
    useShortcut: () => null,
  };
});

vi.mock("@multica/core/chat/queries", () => ({
  chatSessionsOptions: () => ({
    queryKey: ["chat-sessions"],
    queryFn: async () => [
      {
        id: "sess-ag-1",
        agent_id: "ag-1",
        status: "active",
        created_at: "2026-06-01T00:00:00Z",
        updated_at: "2026-06-01T01:00:00Z",
      },
    ],
  }),
}));

vi.mock("@multica/core/projects/queries", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/projects/queries")>();
  return {
    ...actual,
    projectListOptions: () => ({
      queryKey: ["projects"],
      queryFn: async () => [
        { id: "p-1", title: "Multica 1.0", icon: null, updated_at: "2026-06-01T00:00:00Z", archived_at: null },
      ],
    }),
  };
});

vi.mock("@multica/core/workspace/avatar-url", () => ({
  resolvePublicFileUrl: (url: string | null | undefined) => url ?? null,
}));

vi.mock("@multica/core/workspace/queries", () => ({
  squadListOptions: () => ({
    queryKey: ["squads"],
    queryFn: async () => [
      { id: "sq-1", name: "JSquad", leader_id: "ag-1", avatar_url: null, updated_at: "2026-06-01T00:00:00Z", archived_at: null },
      { id: "sq-2", name: "OpsSquad", leader_id: "ag-1", avatar_url: null, updated_at: "2026-06-01T00:00:00Z", archived_at: null },
    ],
  }),
  memberListOptions: () => ({
    queryKey: ["members"],
    queryFn: async () => [{ user_id: "u-1", name: "Alex", role: "admin" }],
  }),
  skillListOptions: () => ({
    queryKey: ["skills"],
    queryFn: async () => [{ id: "sk-1", name: "Review" }],
  }),
}));

vi.mock("@multica/core/runtimes", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/runtimes")>();
  return {
    ...actual,
    runtimeListOptions: () => ({
      queryKey: ["runtimes", navState.quotaTone],
      queryFn: async () =>
        navState.quotaTone === "none"
          ? []
          : [
              {
                id: "rt-1",
                name: "MacBook",
                provider: "claude",
                status: "online",
                owner_id: "u-1",
                daemon_id: "d-1",
                last_seen_at: new Date().toISOString(),
              },
            ],
    }),
    workspaceRuntimeRateLimitsOptions: () => ({
      queryKey: ["runtime-rate-limits", navState.quotaTone],
      queryFn: async () =>
        navState.quotaTone === "none"
          ? { rate_limits: {} }
          : {
              rate_limits: {
                "rt-1": {
                  observed_at: new Date().toISOString(),
                  windows: [
                    {
                      kind: "session",
                      window_minutes: 300,
                      used_percent: navState.quotaTone === "warning" ? 100 : 20,
                      status: navState.quotaTone === "warning" ? "rejected" : "allowed",
                      resets_at: new Date(Date.now() + 3600_000).toISOString(),
                    },
                  ],
                },
              },
            },
    }),
  };
});

vi.mock("@multica/core/runtimes/queries", () => ({
  runtimeListOptions: () => ({
    queryKey: ["runtimes", navState.quotaTone],
    queryFn: async () => [],
  }),
}));

vi.mock("@multica/core/connected-apps", () => ({
  appsOverviewOptions: () => ({
    queryKey: ["apps"],
    queryFn: async () => null,
  }),
}));

vi.mock("../common/use-composio-available", () => ({
  useComposioAvailable: () => true,
}));

vi.mock("../common/use-viewer-apps-overview", () => ({
  useViewerAppsOverview: () => null,
}));

vi.mock("../docs/components/doc-tree", () => ({
  DocTree: () => <div data-testid="compact-doc-tree">DocTree</div>,
}));

vi.mock("../issues/actions", () => ({
  IssueContextMenuProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
}));

vi.mock("./panels/pinned-section", () => ({
  usePanelPins: () => ({
    visible: navState.globalPins,
    displayed: navState.globalPins,
    expanded: false,
    limit: 5,
    isActivePinnedRoute: navState.isActivePinnedRoute,
    isPinActive: () => navState.isActivePinnedRoute,
    setExpanded: vi.fn(),
    setLocalPinned: vi.fn(),
    isDraggingRef: { current: false },
    viewPins: [],
  }),
  PinnedSection: ({ pins, variant }: { pins: { visible: Array<{ id: string }> }; variant?: string }) =>
    pins.visible.length > 0 ? (
      <section data-pinned-section="" data-variant={variant} aria-label="Pinned">
        Pinned items ({pins.visible.length})
      </section>
    ) : null,
}));

vi.mock("../navigation", () => ({
  useNavigation: () => ({
    pathname: navState.pathname,
    searchParams: navState.searchParams,
    push: navState.push,
    replace: vi.fn(),
  }),
  AppLink: ({ href, children, ...props }: { href: string; children: ReactNode } & Record<string, unknown>) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
}));

vi.mock("./rail-workspaces", () => ({
  RailWorkspaces: () => <div data-testid="workspace-switcher">Acme</div>,
}));

vi.mock("./account-menu", () => ({
  AccountMenu: () => <div data-testid="account-menu">Alex</div>,
}));

vi.mock("./global-actions", () => ({
  NewIssueButton: () => <button type="button" data-testid="new-issue-btn">New</button>,
  SearchButton: () => <button type="button" data-testid="search-btn" data-action="search">Search</button>,
}));

vi.mock("./realtime-status", () => ({
  RealtimeConnectionStatus: () => null,
}));

vi.mock("../billing/trial-status", () => ({
  TrialStatus: () => null,
}));

vi.mock("./panels/team-status", () => ({
  useTeamAgentStatus: () => {
    const stuck =
      navState.stuckCount > 0
        ? [{ id: "ag-1", name: "Lambda", avatar_url: null, updated_at: "2026-06-01T00:00:00Z", archived_at: null }]
        : [];
    const byAgent = new Map(
      navState.stuckCount > 0
        ? [["ag-1", { availability: "offline", workload: "idle", runningCount: 0, queuedCount: navState.stuckCount }]]
        : [["ag-1", { availability: "online", workload: "idle", runningCount: 0, queuedCount: 0 }]],
    );
    return {
      agents: [{ id: "ag-1", name: "Lambda", avatar_url: null, updated_at: "2026-06-01T00:00:00Z", archived_at: null }],
      stuck,
      working: [],
      byAgent,
    };
  },
}));

vi.mock("../settings/components/use-settings-tabs", () => ({
  useVisibleSettingsTabs: ({ isGuest }: { isGuest: boolean }) => {
    const personalEntries = [
      { value: "profile", label: "Profile", icon: () => null },
      { value: "preferences", label: "Preferences", icon: () => null },
    ];
    const workspaceEntries = [
      { value: "workspace", label: "General", icon: () => null },
      { value: "members", label: "Members", icon: () => null },
    ];
    const issueEntries = [
      { value: "workflows", label: "Workflows & statuses", icon: () => null },
    ];
    const connectionEntries = [
      { value: "code", label: "Code", icon: () => null },
    ];
    const tabs = [
      ...personalEntries.map((e) => ({
        ...e,
        scopeKey: "personal" as const,
        scopeLabel: "Personal",
        scopeNavLabel: "Personal",
      })),
      ...(!isGuest
        ? [...workspaceEntries, ...issueEntries, ...connectionEntries].map((e) => ({
            ...e,
            scopeKey: "workspace" as const,
            scopeLabel: "Acme",
            scopeNavLabel: "Workspace",
          }))
        : []),
    ];
    return {
      groups: [
        {
          key: "personal",
          label: "Personal",
          subgroups: [{ key: "personal", entries: personalEntries }],
        },
        ...(!isGuest
          ? [
              {
                key: "workspace",
                label: "Acme",
                navLabel: "Workspace",
                subgroups: [
                  { key: "workspace", entries: workspaceEntries },
                  { key: "issues", label: "Issue customization", entries: issueEntries },
                  { key: "connections", label: "Integrations", entries: connectionEntries },
                ],
              },
            ]
          : []),
      ],
      tabs,
      tabByValue: new Map(tabs.map((tab) => [tab.value, tab])),
    };
  },
}));

function renderV1Sidebar() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={RESOURCES}>
        <SidebarProvider>
          <V1Sidebar />
        </SidebarProvider>
      </I18nProvider>
    </QueryClientProvider>,
  );
}

describe("V1Sidebar", () => {
  beforeEach(() => {
    navState.pathname = "/acme/issues";
    navState.searchParams = new URLSearchParams();
    navState.isGuest = false;
    navState.role = "admin";
    navState.stuckCount = 0;
    navState.inboxUnread = 0;
    navState.quotaTone = "none";
    navState.globalPins = [];
    navState.isActivePinnedRoute = false;
    useV1SidebarStore.setState({ byWorkspace: {}, lastWorkspacePath: {} });
  });

  it("does not duplicate active highlight in Projects or Workbench when the active route is already lit in Pinned", async () => {
    navState.pathname = "/acme/projects/p-1";
    navState.globalPins = [{ id: "pin-p1", item_type: "project", item_id: "p-1" }];
    navState.isActivePinnedRoute = true;
    const { unmount } = renderV1Sidebar();
    const projectLink = (await screen.findByText("Multica 1.0")).closest("a");
    expect(projectLink).not.toHaveAttribute("aria-current", "page");
    unmount();

    navState.pathname = "/acme/issues/ACM-1";
    navState.globalPins = [{ id: "pin-i1", item_type: "issue", item_id: "iss-1" }];
    navState.isActivePinnedRoute = true;
    renderV1Sidebar();
    await screen.findByText("JSquad");
    const issuesLink = screen.getByText("Issues").closest("a");
    expect(issuesLink).not.toHaveAttribute("aria-current", "page");
  });

  it("renders global Pinned section above Agents when pins exist and hides it when empty", async () => {
    const emptyRender = renderV1Sidebar();
    await screen.findByText("JSquad");
    expect(emptyRender.container.querySelector("[data-pinned-section]")).toBeNull();
    emptyRender.unmount();

    navState.globalPins = [{ id: "pin-1", item_type: "issue", item_id: "iss-1" }];
    const { container } = renderV1Sidebar();
    await screen.findByText("JSquad");

    const scrollSections = Array.from(container.querySelectorAll("nav section")).map((el) =>
      el.getAttribute("aria-label"),
    );
    expect(scrollSections).toEqual(["Pinned", "Agents", "Projects"]);
    expect(container.querySelector("[data-pinned-section]")).toHaveAttribute("data-variant", "v1");
  });

  it("supports drag-to-reorder on Agents and Projects without redundant per-group pin buttons", async () => {
    const { container } = renderV1Sidebar();
    const jsquadRow = (await screen.findByText("JSquad")).closest("li");
    const projectRow = screen.getByText("Multica 1.0").closest("li");
    expect(jsquadRow).toHaveAttribute("aria-roledescription", "sortable");
    expect(projectRow).toHaveAttribute("aria-roledescription", "sortable");
    expect(container.querySelector('button[aria-label*="Pin to sidebar"]')).toBeNull();
  });

  it("renders Agents (with Squads merged) above Projects in scroll nav and pins Workbench outside scroll nav (2B)", async () => {
    const { container } = renderV1Sidebar();

    expect(await screen.findByText("JSquad")).toBeInTheDocument();
    expect(screen.getAllByText("Squad")).toHaveLength(2);
    expect(screen.getByText("Lambda")).toBeInTheDocument();
    expect(screen.getByText("Multica 1.0")).toBeInTheDocument();

    // Agents and Projects live inside the scrollable <nav>
    const scrollSections = Array.from(container.querySelectorAll("nav section")).map((el) =>
      el.getAttribute("aria-label"),
    );
    expect(scrollSections).toEqual(["Agents", "Projects"]);

    // Workbench is pinned outside the scrollable <nav> so many pins never scroll it off-screen
    const allSections = Array.from(
      container.querySelectorAll('[data-slot="v1-workspace-sidebar"] section'),
    ).map((el) => el.getAttribute("aria-label"));
    expect(allSections).toEqual(["Agents", "Projects", "Workbench"]);
    expect(container.querySelector('nav section[aria-label="Workbench"]')).toBeNull();

    // Healthy state renders zero runtime anomaly banner
    expect(container.querySelector('[data-slot="v1-runtime-anomaly"]')).toBeNull();
  });

  it("keeps squads sharing a leader strictly separate from the leader agent in links and active highlights", async () => {
    navState.pathname = "/acme/chat";
    navState.searchParams = new URLSearchParams("session=sess-ag-1");

    renderV1Sidebar();

    const jsquadLink = (await screen.findByText("JSquad")).closest("a");
    const opsSquadLink = screen.getByText("OpsSquad").closest("a");
    const leaderLink = screen.getByText("Lambda").closest("a");

    // Each squad links to its own squad detail route, never the leader's 1-on-1 chat.
    expect(jsquadLink).toHaveAttribute("href", "/acme/squads/sq-1");
    expect(opsSquadLink).toHaveAttribute("href", "/acme/squads/sq-2");
    expect(leaderLink).toHaveAttribute("href", "/acme/chat?session=sess-ag-1");

    // Chatting with the leader highlights ONLY the leader agent, never either squad.
    expect(leaderLink).toHaveAttribute("aria-current", "page");
    expect(jsquadLink).not.toHaveAttribute("aria-current", "page");
    expect(opsSquadLink).not.toHaveAttribute("aria-current", "page");
  });

  it("highlights only the active squad when viewing a squad route", async () => {
    navState.pathname = "/acme/squads/sq-2";
    renderV1Sidebar();

    const jsquadLink = (await screen.findByText("JSquad")).closest("a");
    const opsSquadLink = screen.getByText("OpsSquad").closest("a");
    const leaderLink = screen.getByText("Lambda").closest("a");

    expect(opsSquadLink).toHaveAttribute("aria-current", "page");
    expect(jsquadLink).not.toHaveAttribute("aria-current", "page");
    expect(leaderLink).not.toHaveAttribute("aria-current", "page");
  });

  it("surfaces a dismissible runtime anomaly pill linking to Runtimes only when tasks are stuck", async () => {
    navState.stuckCount = 2;
    const { container } = renderV1Sidebar();

    const pill = await screen.findByText(/2 runs waiting on an offline runtime/i);
    expect(pill.closest("a")).toHaveAttribute("href", "/acme/runtimes");
    expect(container.querySelector('[data-slot="v1-runtime-anomaly"]')).not.toBeNull();

    // Clicking the dismiss button closes the runtime anomaly banner cleanly
    const dismissBtn = container.querySelector('[data-slot="v1-runtime-anomaly-dismiss"]') as HTMLButtonElement;
    expect(dismissBtn).not.toBeNull();
    fireEvent.click(dismissBtn);
    expect(container.querySelector('[data-slot="v1-runtime-anomaly"]')).toBeNull();
  });

  it("places Search beside New Issue in the header and consolidates Account + Runtimes + Usage + Quota + Settings in one bottom dock row", async () => {
    navState.quotaTone = "warning";
    const { container } = renderV1Sidebar();
    await screen.findByText("JSquad");

    // Search sits inline beside New Issue in the workspace header
    expect(screen.getByTestId("search-btn")).toBeInTheDocument();
    expect(screen.getByTestId("new-issue-btn")).toBeInTheDocument();

    // Bottom dock holds Account + Runtimes + Usage + Quota + Settings in one row
    const dock = container.querySelector('[data-slot="v1-bottom-dock"]')!;
    expect(dock).not.toBeNull();
    expect(dock.querySelector('[data-testid="account-menu"]')).not.toBeNull();
    expect(dock.querySelector('[data-slot="v1-runtimes-entry"]')).toHaveAttribute("href", "/acme/runtimes");
    expect(dock.querySelector('[data-slot="v1-usage-entry"]')).toHaveAttribute("href", "/acme/usage");
    expect(dock.querySelector('[data-slot="v1-settings-entry"]')).toHaveAttribute("href", "/acme/settings");
    expect(dock.querySelectorAll('[data-slot="runtime-quota-trigger"]')).toHaveLength(1);
    expect(container.querySelector('[data-slot="v1-quota-anomaly"]')).toBeNull();
    expect(screen.queryByText("Runtime quota low")).toBeNull();
  });

  it("restricts guests to Inbox, Shared Projects, Issues, and Personal Settings", async () => {
    navState.isGuest = true;
    navState.role = "guest";
    navState.stuckCount = 3;
    const { container } = renderV1Sidebar();

    expect(await screen.findByText("Multica 1.0")).toBeInTheDocument();
    expect(screen.queryByText("JSquad")).toBeNull();
    expect(screen.queryByText("Automation")).toBeNull();
    expect(screen.queryByText("Docs")).toBeNull();
    expect(container.querySelector('[data-slot="v1-runtime-anomaly"]')).toBeNull();
    const dock = container.querySelector('[data-slot="v1-bottom-dock"]')!;
    expect(dock.querySelector('[data-slot="v1-runtimes-entry"]')).toBeNull();
    expect(dock.querySelector('[data-slot="v1-usage-entry"]')).toBeNull();
    expect(dock.querySelector('[data-slot="v1-settings-entry"]')).toHaveAttribute("href", "/acme/settings");
  });

  it("transforms in place into the Settings sidebar on consolidated infrastructure routes (3A)", async () => {
    navState.pathname = "/acme/runtimes";
    useV1SidebarStore.setState({
      byWorkspace: {},
      lastWorkspacePath: { "ws-1": "/acme/projects/p-1" },
    });

    const { container } = renderV1Sidebar();
    expect(container.querySelector('[data-slot="v1-settings-sidebar"]')).not.toBeNull();

    const backLink = container.querySelector('[data-slot="v1-settings-back"]');
    expect(backLink).toHaveAttribute("href", "/acme/projects/p-1");

    expect(screen.getByText("Acme")).toBeInTheDocument();
    expect(screen.getByText("Issue customization")).toBeInTheDocument();
    expect(screen.getByText("Capabilities & infra")).toBeInTheDocument();
    expect(screen.getByText("Integrations")).toBeInTheDocument();
    const runtimesLink = screen.getByText("Runtimes").closest("a");
    expect(runtimesLink).toHaveAttribute("aria-current", "page");
    expect(runtimesLink).toHaveClass("bg-sidebar-accent", "text-sidebar-accent-foreground");
    expect(runtimesLink).not.toHaveClass("shadow-surface");
    expect(screen.getByText("Skills").closest("a")).toHaveAttribute("href", "/acme/skills");
    expect(screen.getByText("Apps").closest("a")).toHaveAttribute("href", "/acme/apps");
    expect(screen.getByText("Analytics").closest("a")).toHaveAttribute("href", "/acme/usage");
    expect(screen.getByText("Members").closest("a")).toHaveAttribute("href", "/acme/settings?tab=members");
    expect(screen.getByText("Workflows & statuses").closest("a")).toHaveAttribute(
      "href",
      "/acme/settings?tab=workflows",
    );
    expect(screen.getByText("Code").closest("a")).toHaveAttribute("href", "/acme/settings?tab=code");
  });

  it("supports deep settings anchor search and consolidated route search inside V1SettingsSidebar", () => {
    navState.pathname = "/acme/settings";
    navState.searchParams = new URLSearchParams("tab=workspace");
    renderV1Sidebar();

    const searchInput = screen.getByRole("searchbox", { name: "Search settings" });
    fireEvent.change(searchInput, { target: { value: "Language" } });
    expect(screen.getByRole("listbox", { name: "Search settings" })).toBeInTheDocument();
    fireEvent.keyDown(searchInput, { key: "Enter" });
    expect(navState.push).toHaveBeenCalledWith("/acme/settings?tab=preferences&section=language");

    navState.push.mockClear();
    fireEvent.change(searchInput, { target: { value: "Runtimes" } });
    fireEvent.click(screen.getAllByRole("option")[0]!);
    expect(navState.push).toHaveBeenCalledWith("/acme/runtimes");
  });

  it("closes V1CompactNavSheet when searchParams change on the same pathname", async () => {
    Object.defineProperty(window, "innerWidth", { configurable: true, writable: true, value: 860 });
    navState.pathname = "/acme/chat";
    navState.searchParams = new URLSearchParams("session=s-1");

    const drawer = { open: () => {}, isOpen: false };
    function Probe() {
      const sb = useSidebar();
      drawer.open = () => sb.setOpenMobile(true);
      drawer.isOpen = sb.openMobile;
      return null;
    }

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const tree = () => (
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={RESOURCES}>
          <SidebarProvider compactBreakpoint={901}>
            <Probe />
            <V1CompactNavSheet />
          </SidebarProvider>
        </I18nProvider>
      </QueryClientProvider>
    );

    const { rerender } = render(tree());
    // Open the compact drawer while on /acme/chat?session=s-1
    drawer.open();
    rerender(tree());
    expect(drawer.isOpen).toBe(true);

    // Switching to another session on the same /acme/chat pathname closes the drawer
    navState.searchParams = new URLSearchParams("session=s-2");
    rerender(tree());
    expect(drawer.isOpen).toBe(false);

    Object.defineProperty(window, "innerWidth", { configurable: true, writable: true, value: 1280 });
  });

  it("renders DocTree inside V1CompactNavSheet on /docs routes at <=900px with workspace toggle", () => {
    Object.defineProperty(window, "innerWidth", { configurable: true, writable: true, value: 860 });
    navState.pathname = "/acme/docs/doc-1";
    navState.searchParams = new URLSearchParams();

    const drawer = { open: () => {} };
    function Probe() {
      const sb = useSidebar();
      drawer.open = () => sb.setOpenMobile(true);
      return null;
    }

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const tree = () => (
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={RESOURCES}>
          <SidebarProvider compactBreakpoint={901}>
            <Probe />
            <V1CompactNavSheet />
          </SidebarProvider>
        </I18nProvider>
      </QueryClientProvider>
    );

    const { rerender } = render(tree());
    drawer.open();
    rerender(tree());

    expect(screen.getByTestId("compact-doc-tree")).toBeInTheDocument();

    // Switching the compact drawer tab reveals the workspace sidebar
    fireEvent.click(screen.getByRole("tab", { name: "Back to workspace" }));
    expect(screen.queryByTestId("compact-doc-tree")).toBeNull();
    expect(screen.getByTestId("workspace-switcher")).toBeInTheDocument();

    Object.defineProperty(window, "innerWidth", { configurable: true, writable: true, value: 1280 });
  });

  it("uses shared VisibilityToggleIcon in both Agents and Projects customize popovers", async () => {
    renderV1Sidebar();
    await screen.findByText("JSquad");

    // 1. Agents customize popover
    fireEvent.click(screen.getByRole("button", { name: "Customize agents" }));
    const agentHideButtons = await screen.findAllByRole("button", { name: "Hide from sidebar" });
    const firstAgentBtn = agentHideButtons[0]!;
    const agentIcon = firstAgentBtn.querySelector('[data-slot="visibility-toggle-icon"]');
    expect(agentIcon).toHaveAttribute("data-visible", "true");
    expect(firstAgentBtn.querySelector(".icon-eye-off")).toBeNull();

    fireEvent.click(firstAgentBtn);
    const agentShowBtn = await screen.findByRole("button", { name: "Show in sidebar" });
    expect(agentShowBtn.querySelector('[data-slot="visibility-toggle-icon"]')).toHaveAttribute(
      "data-visible",
      "false",
    );
    fireEvent.click(agentShowBtn);
    expect(agentShowBtn.querySelector('[data-slot="visibility-toggle-icon"]')).toHaveAttribute(
      "data-visible",
      "true",
    );

    // 2. Projects customize popover
    fireEvent.click(screen.getByRole("button", { name: "Customize projects" }));
    const projectHideButtons = await screen.findAllByRole("button", { name: "Hide from sidebar" });
    const firstProjectBtn = projectHideButtons[projectHideButtons.length - 1]!;
    const projectIcon = firstProjectBtn.querySelector('[data-slot="visibility-toggle-icon"]');
    expect(projectIcon).toHaveAttribute("data-visible", "true");
    expect(firstProjectBtn.querySelector(".icon-eye-off")).toBeNull();

    fireEvent.click(firstProjectBtn);
    const projectShowBtn = await screen.findByRole("button", { name: "Show in sidebar" });
    expect(projectShowBtn.querySelector('[data-slot="visibility-toggle-icon"]')).toHaveAttribute(
      "data-visible",
      "false",
    );
  });

  it("shows working inbox issue count beside the Needs me unread badge and hides it for guests", async () => {
    navState.inboxItems = [
      { id: "n-1", issue_id: "iss-running", read: false, archived: false },
      { id: "n-2", issue_id: "iss-idle", read: false, archived: false },
      { id: "n-3", issue_id: null, read: false, archived: false },
    ];
    navState.activeTasks = [{ id: "t-1", issue_id: "iss-running", status: "running" }];
    navState.inboxUnread = 3;

    const { unmount } = renderV1Sidebar();
    await screen.findByText("JSquad");

    const workingBadge = document.querySelector('[data-slot="v1-inbox-working-badge"]');
    expect(workingBadge).not.toBeNull();
    expect(workingBadge?.textContent).toBe("1");
    // Unread badge excludes the running issue (2 Needs me unread, not 3)
    const inboxLink = workingBadge?.closest("a");
    expect(inboxLink?.textContent).toContain("2");

    unmount();
    navState.isGuest = true;
    renderV1Sidebar();
    expect(document.querySelector('[data-slot="v1-inbox-working-badge"]')).toBeNull();

    navState.isGuest = false;
    navState.inboxItems = [];
    navState.activeTasks = [];
    navState.inboxUnread = 0;
  });
});

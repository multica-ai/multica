import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQueryClient } from "@tanstack/react-query";
import { configStore } from "@multica/core/config";
import { COMPOSIO_MCP_APPS_FLAG } from "@multica/core/feature-flags";
import { I18nProvider } from "@multica/core/i18n/react";
import type { AppRequest, IssueWaitingSummaryRow } from "@multica/core/types";
import { SidebarProvider, useSidebar } from "@multica/ui/components/ui/sidebar";
import { RESOURCES } from "../locales";
import { V1CompactNavSheet, V1Sidebar } from "./v1-sidebar";
import {
  DEFAULT_V1_SIDEBAR_PREFS,
  useV1SidebarStore,
  v1SidebarPrefsToDoc,
  type V1WorkspaceSidebarPrefs,
} from "@multica/core/navigation";

const navState = vi.hoisted(() => ({
  pathname: "/acme/issues",
  searchParams: new URLSearchParams(),
  push: vi.fn(),
  openModal: vi.fn(),
  isGuest: false,
  role: "admin" as "owner" | "admin" | "member" | "guest",
  stuckCount: 0,
  inboxUnread: 0,
  inboxItems: [] as Array<{
    id: string;
    issue_id: string | null;
    type?: string;
    actor_type?: "member" | "agent" | "system" | null;
    read: boolean;
    archived: boolean;
    created_at?: string;
  }>,
  pendingAppRequests: [] as Array<Pick<AppRequest, "id" | "issue_id" | "status" | "can_decide">>,
  waitingSummaries: [] as IssueWaitingSummaryRow[],
  activeTasks: [] as Array<{ id: string; issue_id: string; status: string }>,
  subscribedIssueIds: [] as string[],
  quotaTone: "none" as "none" | "healthy" | "warning",
  globalPins: [] as Array<{ id: string; item_type: "issue" | "project"; item_id: string }>,
  isActivePinnedRoute: false,
  agents: [
    { id: "ag-1", name: "Lambda", avatar_url: null, updated_at: "2026-06-01T00:00:00Z", archived_at: null },
    { id: "ag-2", name: "ColleagueBot", avatar_url: null, updated_at: "2026-06-02T00:00:00Z", archived_at: null },
  ] as Array<Record<string, unknown>>,
  squads: [
    {
      id: "sq-1",
      name: "JSquad",
      leader_id: "ag-1",
      creator_id: "u-1",
      avatar_url: null,
      updated_at: "2026-06-01T00:00:00Z",
      archived_at: null,
    },
    {
      id: "sq-2",
      name: "OpsSquad",
      leader_id: "ag-1",
      creator_id: "u-1",
      avatar_url: null,
      updated_at: "2026-06-01T00:00:00Z",
      archived_at: null,
    },
  ] as Array<Record<string, unknown>>,
  sessions: [
    {
      id: "sess-ag-1",
      is_agent_main: true,
      agent_id: "ag-1",
      status: "active",
      is_project_main: false,
      created_at: "2026-06-01T00:00:00Z",
      updated_at: "2026-06-01T01:00:00Z",
      last_message: { created_at: "2026-06-01T01:00:00Z" },
    },
  ] as Array<Record<string, unknown>>,
  v1Prefs: null as Partial<V1WorkspaceSidebarPrefs> | null,
  projectGate: null as Promise<void> | null,
  v1PrefsGate: null as Promise<void> | null,
  projects: [
    {
      id: "p-1",
      title: "Multica 1.0",
      icon: null,
      creator_id: "u-1",
      lead_type: "member",
      lead_id: "u-1",
      created_at: "2026-06-01T00:00:00Z",
      updated_at: "2026-06-01T00:00:00Z",
      archived_at: null,
    },
    {
      id: "p-other",
      title: "Other Team Project",
      icon: null,
      creator_id: "u-2",
      lead_type: "member",
      lead_id: "u-2",
      created_at: "2026-06-02T00:00:00Z",
      updated_at: "2026-06-05T00:00:00Z",
      archived_at: null,
    },
  ] as Array<Record<string, unknown>>,
  customViews: [
    {
      id: "v-1",
      name: "Needs Review",
      scope_type: "workspace",
      scope_id: null,
      owner_id: "u-1",
      visibility: "private",
    },
  ] as Array<Record<string, unknown>>,
  activeWorkspaceView: null as string | null,
  // The agents section is switched off in the product; the tests that cover it
  // turn it on.
  agentsSection: false,
  chat: { activeSessionId: null as string | null, isOpen: false },
}));

vi.mock("../common/use-app-foreground", () => ({ useAppForeground: () => true }));

vi.mock("@multica/core/chat", () => ({
  useChatStore: (selector: (s: typeof navState.chat) => unknown) => selector(navState.chat),
}));

vi.mock("@multica/core/navigation", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/navigation")>();
  return {
    ...actual,
    get V1_SIDEBAR_AGENTS_ENABLED() {
      return navState.agentsSection;
    },
    availableV1Sections: (order: Parameters<typeof actual.availableV1Sections>[0]) =>
      navState.agentsSection ? [...order] : actual.availableV1Sections(order),
  };
});

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string; name: string } }) => unknown) =>
    selector({ user: { id: "u-1", name: "Alex" } }),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/paths", () => ({
  issueRouteRef: (issue: { identifier?: string; id: string }) => issue.identifier ?? issue.id,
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
    issueDetail: (ref: string) => `/acme/issues/${ref}`,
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
  useCurrentMember: () => ({ userId: "u-1", role: navState.isGuest ? "guest" : navState.role, isLoading: false }),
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
  deduplicateInboxItems: <
    T extends { id: string; issue_id?: string | null; archived?: boolean; created_at?: string },
  >(
    items: readonly T[],
  ) => {
    const byKey = new Map<string, T>();
    for (const item of items) {
      if (item.archived) continue;
      const key = item.issue_id ?? item.id;
      const prev = byKey.get(key);
      if (
        !prev ||
        (item.created_at && (!prev.created_at || item.created_at > prev.created_at))
      ) {
        byKey.set(key, item);
      }
    }
    return [...byKey.values()];
  },
}));

vi.mock("@multica/core/issues/subscribed", () => ({
  subscribedIssueIdsOptions: () => ({
    queryKey: ["issue-subscribed"],
    queryFn: async () => navState.subscribedIssueIds,
    initialData: navState.subscribedIssueIds,
  }),
}));

vi.mock("@multica/core/issues/wakeups", () => ({
  workspaceWaitingSummariesOptions: (wsId: string) => ({
    queryKey: ["issue-waiting-summaries", wsId],
    queryFn: async () => navState.waitingSummaries,
    initialData: navState.waitingSummaries,
  }),
}));

vi.mock("@multica/core/inbox/use-snooze-wake", () => ({
  useInboxSnoozeWake: () => {},
}));

vi.mock("@multica/core/command-bar", () => ({
  useSearchStore: { getState: () => ({ setOpen: vi.fn() }) },
}));

vi.mock("@multica/core/modals", () => ({
  useModalStore: (selector: (s: { open: typeof navState.openModal }) => unknown) =>
    selector({ open: navState.openModal }),
}));

vi.mock("@multica/core/shortcuts", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/shortcuts")>();
  return {
    ...actual,
    useShortcut: () => null,
  };
});

vi.mock("@multica/core/issue-views/preferences", () => ({
  issueViewPreferenceOptions: (wsId: string, scope: { scope_type: string }) => ({
    queryKey: ["issue-view-prefs", wsId, scope.scope_type],
    queryFn: async () => {
      if (scope.scope_type === "v1_projects") {
        await navState.projectGate;
        return {
          scope_type: scope.scope_type,
          prefs: {
            projectOrder: ["p-1", "p-active"],
            addedProjectIds: navState.v1Prefs?.addedProjectIds,
            removedProjectIds: navState.v1Prefs?.removedProjectIds,
          },
          updated_at: "2026-12-23T00:00:00Z",
        };
      }
      if (scope.scope_type === "v1_sidebar") await navState.v1PrefsGate;
      if (scope.scope_type === "v1_sidebar" && navState.v1Prefs) {
        return {
          scope_type: scope.scope_type,
          scope_id: null,
          prefs: v1SidebarPrefsToDoc({ ...DEFAULT_V1_SIDEBAR_PREFS, ...navState.v1Prefs }),
          updated_at: "2026-12-23T00:00:00Z",
        };
      }
      return {
        scope_type: scope.scope_type,
        scope_id: null,
        prefs: { hidden: [], order: [] },
        updated_at: "",
      };
    },
  }),
  useUpdateIssueViewPreference: (wsId: string, scope: { scope_type: string }) => {
    const qc = useQueryClient();
    return (prefs: Record<string, unknown>) => {
      qc.setQueryData(["issue-view-prefs", wsId, scope.scope_type], {
        scope_type: scope.scope_type,
        scope_id: null,
        prefs,
        updated_at: "2026-12-23T00:00:00Z",
      });
    };
  },
}));

vi.mock("@multica/core/issues/queries", () => ({
  issueDetailOptions: (_wsId: string, issueId: string) => ({
    queryKey: ["issue-detail", issueId],
    queryFn: async () => ({
      id: issueId,
      identifier: "ACM-1",
      title: `Pinned Issue ${issueId}`,
      status: "in_progress",
    }),
  }),
}));

vi.mock("@multica/core/issue-views/sidebar-views", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/issue-views/sidebar-views")>();
  return {
    ...actual,
    useSidebarViews: () => ({
      items: navState.customViews.map((view) => ({
        id: `view:${String(view.id)}`,
        kind: "view" as const,
        view,
      })),
      viewsPending: false,
      isStarred: () => true,
      star: vi.fn(),
      unstar: vi.fn(),
      reorder: vi.fn(),
    }),
  };
});

vi.mock("@multica/core/issue-views/active-view-store", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/issue-views/active-view-store")>();
  return {
    ...actual,
    useActiveIssueViewStore: (selector: (s: { active: Record<string, string | null>; setActive: () => void }) => unknown) =>
      selector({
        active: { "ws-1:workspace:": navState.activeWorkspaceView },
        setActive: vi.fn(),
      }),
  };
});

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

vi.mock("@multica/core/chat/queries", () => ({
  chatSessionsOptions: () => ({
    queryKey: ["chat-sessions", navState.sessions],
    queryFn: async () => navState.sessions,
  }),
}));

vi.mock("@multica/core/projects/queries", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/projects/queries")>();
  return {
    ...actual,
    projectListOptions: () => ({
      queryKey: ["projects", navState.projects],
      queryFn: async () => navState.projects,
    }),
  };
});

vi.mock("@multica/core/workspace/avatar-url", () => ({
  resolvePublicFileUrl: (url: string | null | undefined) => url ?? null,
}));

vi.mock("@multica/core/workspace/queries", () => ({
  workspaceListOptions: () => ({
    queryKey: ["workspaces"],
    queryFn: async () => [{ id: "ws-1", slug: "acme", name: "Acme", feature_flags: { multica_v1: true } }],
  }),
  squadListOptions: () => ({
    queryKey: ["squads", navState.squads],
    queryFn: async () => navState.squads,
  }),
  agentListOptions: () => ({ queryKey: ["agents"], queryFn: async () => navState.agents }),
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
  myPendingAppRequestsOptions: () => ({
    queryKey: ["connected-apps", "requests", "mine"],
    queryFn: async () => navState.pendingAppRequests,
    initialData: navState.pendingAppRequests,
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
  PinnedSection: ({
    pins,
    variant,
  }: {
    pins: { visible: Array<{ id: string }> };
    variant?: string;
  }) =>
    pins.visible.length > 0 ? (
      <section data-pinned-section="" data-variant={variant ?? "panel"} aria-label="Pinned">
        Pinned items ({pins.visible.length})
      </section>
    ) : null,
}));

vi.mock("./app-shell-context", () => ({ useAppShell: () => ({ v1Enabled: true }) }));
vi.mock("@multica/core/pins/queries", () => ({
  pinListOptions: () => ({ queryKey: ["pins"], queryFn: async () => navState.globalPins, initialData: navState.globalPins }),
}));
vi.mock("../navigation", () => ({
  useIntentNavigate: () => vi.fn(),
  useNavigation: () => ({
    pathname: navState.pathname,
    searchParams: navState.searchParams,
    push: navState.push,
    replace: vi.fn(),
    getShareableUrl: (href: string) => `https://app.multica.ai${href}`,
  }),
  AppLink: ({ href, children, ...props }: { href: string; children: ReactNode } & Record<string, unknown>) => (
    <a href={href} {...props}>
      {children}
    </a>
  ),
}));

vi.mock("./rail-workspaces", () => ({
  RailWorkspaces: ({ onCustomizeSidebar }: { onCustomizeSidebar?: () => void }) => (
    <div data-testid="workspace-switcher">
      <span>Acme</span>
      {onCustomizeSidebar ? (
        <button type="button" data-testid="open-customize-sidebar" onClick={onCustomizeSidebar}>
          Customize sidebar...
        </button>
      ) : null}
    </div>
  ),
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
  useTeamAgentStatus: () => ({
    agents: navState.agents,
    stuck: [],
    working: [],
    byAgent: new Map([
      ["ag-1", { availability: "online", workload: "idle", runningCount: 0, queuedCount: 0 }],
    ]),
  }),
  // The real hook reports nothing without a workspace id, which guests don't pass.
  useOwnOfflineRunsAlert: (wsId: string | undefined) =>
    wsId && navState.stuckCount > 0
      ? {
          count: navState.stuckCount,
          label: `Studio offline · ${navState.stuckCount} runs waiting`,
          href: "/acme/runtimes/m1",
        }
      : null,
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

function renderV1Sidebar(defaultOpen = true) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const result = render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={RESOURCES}>
        <SidebarProvider defaultOpen={defaultOpen}>
          <V1Sidebar />
        </SidebarProvider>
      </I18nProvider>
    </QueryClientProvider>,
  );
  return { ...result, qc };
}

describe("V1Sidebar (Plan 1: dynamic/static separation + independent Issues section)", () => {
  beforeEach(() => {
    navState.pathname = "/acme/issues";
    navState.searchParams = new URLSearchParams();
    navState.push.mockReset();
    navState.openModal.mockReset();
    navState.isGuest = false;
    navState.role = "admin";
    navState.projectGate = null;
    navState.v1PrefsGate = null;
    navState.stuckCount = 0;
    navState.inboxUnread = 0;
    navState.inboxItems = [];
    navState.pendingAppRequests = [];
    navState.waitingSummaries = [];
    navState.activeTasks = [];
    navState.subscribedIssueIds = [];
    navState.quotaTone = "none";
    navState.globalPins = [];
    navState.isActivePinnedRoute = false;
    navState.activeWorkspaceView = null;
    navState.agentsSection = false;
    navState.chat = { activeSessionId: null, isOpen: false };
    navState.agents = [
      { id: "ag-1", name: "Lambda", owner_id: "u-1", avatar_url: null, created_at: "2026-06-01T00:00:00Z", updated_at: "2026-06-01T00:00:00Z", archived_at: null },
      { id: "ag-2", name: "ColleagueBot", owner_id: "u-2", avatar_url: null, created_at: "2026-06-02T00:00:00Z", updated_at: "2026-06-02T00:00:00Z", archived_at: null },
    ];
    navState.squads = [
      {
        id: "sq-1",
        name: "JSquad",
        leader_id: "ag-1",
        creator_id: "u-1",
        avatar_url: null,
        created_at: "2026-06-01T00:00:00Z",
        updated_at: "2026-06-01T00:00:00Z",
        archived_at: null,
      },
      {
        id: "sq-2",
        name: "OpsSquad",
        leader_id: "ag-1",
        creator_id: "u-1",
        avatar_url: null,
        created_at: "2026-06-02T00:00:00Z",
        updated_at: "2026-06-02T00:00:00Z",
        archived_at: null,
      },
    ];
    navState.sessions = [
      {
        id: "sess-ag-1",
        is_agent_main: true,
        agent_id: "ag-1",
        status: "active",
        is_project_main: false,
        created_at: "2026-06-01T00:00:00Z",
        updated_at: "2026-06-01T01:00:00Z",
        last_message: { created_at: "2026-06-01T01:00:00Z" },
      },
    ];
    navState.v1Prefs = {
      addedAgentKeys: ["squad:sq-1", "squad:sq-2"],
      agentOrder: ["squad:sq-1", "squad:sq-2"],
    };
    navState.projects = [
      {
        id: "p-1",
        title: "Multica 1.0",
        icon: null,
        creator_id: "u-1",
        lead_type: "member",
        lead_id: "u-1",
        created_at: "2026-06-01T00:00:00Z",
        updated_at: "2026-06-01T00:00:00Z",
        archived_at: null,
      },
      {
        id: "p-other",
        title: "Other Team Project",
        icon: null,
        creator_id: "u-2",
        lead_type: "member",
        lead_id: "u-2",
        created_at: "2026-06-02T00:00:00Z",
        updated_at: "2026-06-05T00:00:00Z",
        archived_at: null,
      },
    ];
    navState.customViews = [
      {
        id: "v-1",
        name: "Needs Review",
        scope_type: "workspace",
        scope_id: null,
        owner_id: "u-1",
        visibility: "private",
      },
    ];
    useV1SidebarStore.setState({ lastWorkspacePath: {} });
  });

  it("renders Agents (dynamic), Projects (static), and independent Issues section with standalone Docs/Automation and no Workbench heading", async () => {
    navState.agentsSection = true;
    const { container } = renderV1Sidebar();

    // Unified Agents: shows owned/chatted Lambda & squads, hides unrelated ColleagueBot
    expect(await screen.findByText("Lambda")).toBeInTheDocument();
    expect(await screen.findByText("JSquad")).toBeInTheDocument();
    expect(screen.queryByText("ColleagueBot")).toBeNull();

    // Static Projects: shows user's Multica 1.0, hides unrelated Other Team Project
    expect(screen.getByText("Multica 1.0")).toBeInTheDocument();
    expect(screen.queryByText("Other Team Project")).toBeNull();

    // Independent Issues section with core 3 built-ins + starred custom view + All views
    expect(screen.getByText("Working")).toBeInTheDocument();
    expect(screen.getByText("My work")).toBeInTheDocument();
    expect(screen.getByText("All issues")).toBeInTheDocument();
    expect(screen.getByText("Needs Review")).toBeInTheDocument();
    expect(screen.getByText("All views")).toBeInTheDocument();

    // No redundant sidebar counts on All agents, All projects, Working, or All views
    expect(screen.getByText("All agents").closest("a")?.textContent?.trim()).toBe("All agents");
    expect(screen.getByText("All projects").closest("a")?.textContent?.trim()).toBe("All projects");
    expect(screen.getByText("Working").closest("a")?.textContent?.trim()).toBe("Working");
    expect(screen.getByText("All views").closest("a")?.textContent?.trim()).toBe("All views");
    expect(container.querySelector('[data-slot="v1-working-count"]')).toBeNull();

    // Top global utility block: Inbox -> Docs -> Automation at the top of nav
    const topNavLinks = Array.from(
      container.querySelectorAll('[data-slot="v1-top-global-nav"] a'),
    ).map((el) => el.textContent?.trim());
    expect(topNavLinks).toEqual(["Inbox", "Chat", "Docs", "Automation"]);

    // Sections inside scroll nav: Agents, Projects, Issues — NO Workbench section anywhere
    const scrollSections = Array.from(container.querySelectorAll("nav section")).map((el) =>
      el.getAttribute("aria-label"),
    );
    expect(scrollSections).toEqual(["Agents", "Projects", "Issues"]);
    expect(screen.queryByText("Workbench")).toBeNull();

    // Zero legacy customize popovers / sliders buttons
    expect(screen.queryByRole("button", { name: "Customize agents" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Customize projects" })).toBeNull();
  });

  // The expanded sidebar and the rail are both mounted, whichever is showing.
  describe("with the saved layout arriving last", () => {
    beforeEach(() => {
      navState.agentsSection = true;
    });

    const layouts = (container: HTMLElement) =>
      ['[data-slot="v1-sidebar-content"]', '[data-slot="v1-sidebar-rail"]'].map((root) => {
        const nav = container.querySelector(`${root} nav`)!;
        return {
          top: ["inbox", "chat", "docs", "autopilots"].filter((path) => nav.querySelector(`a[href="/acme/${path}"]`)),
          sections: Array.from(nav.querySelectorAll('section[aria-label], [data-slot^="v1-rail-section-"]')).map((el) =>
            (el.getAttribute("aria-label") ?? el.getAttribute("data-slot")!.replace("v1-rail-section-", "")).toLowerCase(),
          ),
        };
      });
    const both = <T,>(layout: T) => [layout, layout];

    async function renderWithLatePrefs() {
      let release!: () => void;
      let fail!: (error: Error) => void;
      navState.v1PrefsGate = new Promise<void>((resolve, reject) => {
        release = resolve;
        fail = reject;
      });
      const view = renderV1Sidebar();
      // Every section has its rows; only the layout is missing.
      await waitFor(() =>
        expect(view.qc.getQueryCache().getAll().filter((query) => query.state.fetchStatus === "fetching")).toHaveLength(1),
      );
      await act(async () => {});
      return { ...view, release, fail };
    }

    it("shows Inbox and Chat, then the saved order without the hidden entries", async () => {
      navState.v1Prefs = {
        showDocs: false,
        showAutomation: false,
        sectionOrder: ["issues", "projects", "agents", "pinned"],
      };
      const { container, release } = await renderWithLatePrefs();
      expect(layouts(container)).toEqual(both({ top: ["inbox", "chat"], sections: [] }));

      await act(async () => release());
      await waitFor(() =>
        expect(layouts(container)).toEqual(both({ top: ["inbox", "chat"], sections: ["issues", "projects", "agents"] })),
      );
    });

    it("keeps Issues available while the project list is pending in both widths", async () => {
      let release!: () => void;
      navState.projectGate = new Promise<void>((resolve) => { release = resolve; });
      const { container } = renderV1Sidebar();
      await waitFor(() =>
        expect(layouts(container).map(({ sections }) => sections)).toEqual(both(["agents", "projects", "issues"])),
      );
      expect(screen.queryByText("No projects in sidebar yet")).toBeNull();
      expect(screen.queryByText("All projects")).toBeNull();
      await act(async () => release());
      expect(await screen.findByText("All projects")).toBeInTheDocument();
    });

    it("falls back to the default layout when the read fails", async () => {
      const { container, fail } = await renderWithLatePrefs();
      await act(async () => fail(new Error("offline")));
      await waitFor(() =>
        expect(layouts(container)).toEqual(
          both({ top: ["inbox", "chat", "docs", "autopilots"], sections: ["agents", "projects", "issues"] }),
        ),
      );
    });

    it("does not make a guest wait for a layout it cannot change", async () => {
      navState.isGuest = true;
      const { container } = await renderWithLatePrefs();
      expect(layouts(container)).toEqual(both({ top: ["inbox"], sections: ["projects", "issues"] }));
    });
  });

  it("supports Plan A sidebar customization: toggling top entries, hiding & reordering sections, resetting, and syncing 52px rail", async () => {
    navState.agentsSection = true;
    const { container, unmount, qc } = renderV1Sidebar();
    await screen.findByText("Lambda");
    await waitFor(() =>
      expect(qc.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar"])?.status).toBe("success"),
    );

    // Open Customize Sidebar from Workspace menu hook
    fireEvent.click(screen.getByTestId("open-customize-sidebar"));
    expect(await screen.findByText("Customize sidebar")).toBeInTheDocument();
    expect(screen.getAllByText("Always shown")).toHaveLength(2);

    // Toggle Docs & Automation off
    fireEvent.click(screen.getByRole("switch", { name: "Toggle Docs" }));
    fireEvent.click(screen.getByRole("switch", { name: "Toggle Automation" }));
    await waitFor(() =>
      expect(
        Array.from(container.querySelectorAll('[data-slot="v1-top-global-nav"] a')).map((el) =>
          el.textContent?.trim(),
        ),
      ).toEqual(["Inbox", "Chat"]),
    );

    // Hide Issues section via switch
    fireEvent.click(screen.getByRole("switch", { name: "Toggle Issues" }));
    await waitFor(() =>
      expect(
        Array.from(container.querySelectorAll("nav section")).map((el) =>
          el.getAttribute("aria-label"),
        ),
      ).toEqual(["Agents", "Projects"]),
    );

    // Reorder sections via cloud preference doc update (simulating drag reorder) and re-enable Issues at the top
    act(() => {
      qc.setQueryData(["issue-view-prefs", "ws-1", "v1_sidebar"], {
        scope_type: "v1_sidebar",
        scope_id: null,
        prefs: v1SidebarPrefsToDoc({
          ...DEFAULT_V1_SIDEBAR_PREFS,
          addedAgentKeys: ["squad:sq-1", "squad:sq-2"],
          agentOrder: ["squad:sq-1", "squad:sq-2"],
          showDocs: false,
          showAutomation: false,
          hiddenSections: [],
          sectionOrder: ["issues", "projects", "agents", "pinned"],
        }),
        updated_at: "2026-12-23T00:00:01Z",
      });
    });
    await waitFor(() =>
      expect(
        Array.from(container.querySelectorAll("nav section")).map((el) =>
          el.getAttribute("aria-label"),
        ),
      ).toEqual(["Issues", "Projects", "Agents"]),
    );

    // Reset restores top entries & default section order
    fireEvent.click(screen.getByRole("button", { name: "Reset" }));
    await waitFor(() =>
      expect(
        Array.from(container.querySelectorAll('[data-slot="v1-top-global-nav"] a')).map((el) =>
          el.textContent?.trim(),
        ),
      ).toEqual(["Inbox", "Chat", "Docs", "Automation"]),
    );
    expect(
      Array.from(container.querySelectorAll("nav section")).map((el) =>
        el.getAttribute("aria-label"),
      ),
    ).toEqual(["Agents", "Projects", "Issues"]);
    unmount();

    // Verify 52px collapsed rail mirrors top-block toggles, hidden sections, pinned items, and custom section order
    navState.globalPins = [{ id: "pin-1", item_type: "issue", item_id: "iss-1" }];
    navState.v1Prefs = {
      showDocs: false,
      hiddenSections: ["agents"],
      sectionOrder: ["issues", "pinned", "projects", "agents"],
    };

    const collapsed = renderV1Sidebar(false);
    await waitFor(() =>
      expect(collapsed.qc.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar"])?.status).toBe(
        "success",
      ),
    );
    const rail = collapsed.container.querySelector('[data-slot="v1-sidebar-rail"]')!;
    expect(rail.querySelector('a[aria-label="Inbox"]')).not.toBeNull();
    expect(rail.querySelector('a[aria-label="Docs"]')).toBeNull();
    expect(rail.querySelector('a[aria-label="Automation"]')).not.toBeNull();
    expect(rail.querySelector('[data-slot="v1-rail-section-agents"]')).toBeNull();
    const railSectionSlots = Array.from(
      rail.querySelectorAll('[data-slot^="v1-rail-section-"]'),
    ).map((el) => el.getAttribute("data-slot"));
    expect(railSectionSlots).toEqual([
      "v1-rail-section-issues",
      "v1-rail-section-pinned",
      "v1-rail-section-projects",
    ]);
    collapsed.unmount();

    // Hiding pinned hides the pinned rail block too
    navState.v1Prefs = {
      hiddenSections: ["pinned"],
      sectionOrder: ["issues", "pinned", "projects", "agents"],
    };
    const collapsedHiddenPin = renderV1Sidebar(false);
    await waitFor(() =>
      expect(
        collapsedHiddenPin.qc.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar"])?.status,
      ).toBe("success"),
    );
    const railHiddenPin = collapsedHiddenPin.container.querySelector('[data-slot="v1-sidebar-rail"]')!;
    expect(railHiddenPin.querySelector('[data-slot="v1-rail-section-pinned"]')).toBeNull();
  });

  it("leads with Inbox and Chat, and puts agents & squads first in the bottom toolbar", async () => {
    const { container, unmount } = renderV1Sidebar();
    await screen.findByText("Multica 1.0");

    const topLinks = Array.from(
      container.querySelectorAll<HTMLAnchorElement>('[data-slot="v1-top-global-nav"] a'),
    ).map((el) => [el.textContent?.trim(), el.getAttribute("href")]);
    expect(topLinks).toEqual([
      ["Inbox", "/acme/inbox"],
      ["Chat", "/acme/chat"],
      ["Docs", "/acme/docs"],
      ["Automation", "/acme/autopilots"],
    ]);
    expect(
      Array.from(container.querySelectorAll("nav section")).map((el) => el.getAttribute("aria-label")),
    ).toEqual(["Projects", "Issues"]);
    expect(screen.queryByText("Lambda")).toBeNull();
    expect(screen.queryByText("JSquad")).toBeNull();
    const dock = container.querySelector('[data-slot="v1-bottom-dock"]')!;
    expect(
      Array.from(dock.querySelectorAll("a")).map((el) => [el.getAttribute("aria-label"), el.getAttribute("href")]),
    ).toEqual([
      ["Agents & squads", "/acme/agents"],
      ["Runtimes", "/acme/runtimes"],
      ["Analytics", "/acme/usage"],
      ["Settings", "/acme/settings"],
    ]);
    unmount();

    // The 52px rail keeps the same split.
    const rail = renderV1Sidebar(false).container.querySelector('[data-slot="v1-sidebar-rail"]')!;
    await waitFor(() =>
      expect(rail.querySelector('nav a[aria-label="Chat"]')).toHaveAttribute("href", "/acme/chat"),
    );
    expect(rail.querySelector('a[href="/acme/agents"]')).toHaveAttribute("aria-label", "Agents & squads");
    expect(rail.querySelector('nav a[href="/acme/agents"]')).toBeNull();
    expect(rail.querySelector('[data-slot="v1-rail-section-agents"]')).toBeNull();
  });

  it.each([
    ["/acme/chat", "Chat"],
    ["/acme/agents", "Agents & squads"],
    ["/acme/agents/ag-1", "Agents & squads"],
    ["/acme/squads", "Agents & squads"],
    ["/acme/squads/sq-1", "Agents & squads"],
  ])("highlights only its own entry on %s", async (pathname, label) => {
    navState.pathname = pathname;
    const { container } = renderV1Sidebar();
    await screen.findByText("Multica 1.0");
    const current = Array.from(
      container.querySelectorAll('[data-slot="v1-sidebar-content"] a[aria-current="page"]'),
    ).map((el) => el.getAttribute("aria-label") ?? el.textContent?.trim());
    expect(current).toEqual([label]);
  });

  it("counts unread replies on Chat, leaving out the chat being read", async () => {
    navState.sessions = [
      { ...navState.sessions[0], unread_count: 2 },
      { ...navState.sessions[0], id: "sess-2", unread_count: 1 },
    ];
    // A leftover open flag from the classic floating window shows nothing here.
    navState.chat = { activeSessionId: "sess-ag-1", isOpen: true };

    const onIssues = renderV1Sidebar();
    await waitFor(() =>
      expect(onIssues.container.querySelector('[data-slot="v1-chat-unread-badge"]')?.textContent).toBe("3"),
    );
    // Same look as the Inbox count (MUL-12049).
    expect(onIssues.container.querySelector('[data-slot="v1-chat-unread-badge"]')).toHaveClass(
      "bg-brand/12",
      "text-brand",
      "font-medium",
    );
    expect(
      onIssues.container.querySelector('[data-slot="v1-sidebar-rail"] a[aria-label="Chat · 3"]'),
    ).not.toBeNull();
    onIssues.unmount();

    navState.pathname = "/acme/chat";
    const onChat = renderV1Sidebar();
    await waitFor(() =>
      expect(onChat.container.querySelector('[data-slot="v1-chat-unread-badge"]')?.textContent).toBe("1"),
    );
  });

  it("offers no agents row under Customize sidebar and marks Inbox and Chat as fixed", async () => {
    renderV1Sidebar();
    await screen.findByText("Multica 1.0");
    fireEvent.click(screen.getByTestId("open-customize-sidebar"));
    await screen.findByText("Customize sidebar");
    expect(screen.getAllByText("Always shown")).toHaveLength(2);
    expect(screen.queryByRole("switch", { name: "Toggle Agents" })).toBeNull();
    expect(screen.getByRole("switch", { name: "Toggle Projects" })).toBeInTheDocument();
  });

  it("assigns every section + button strictly to creation (New agent / New project / New issue)", async () => {
    navState.agentsSection = true;
    renderV1Sidebar();
    await screen.findByText("Lambda");

    fireEvent.click(screen.getByRole("button", { name: "New agent" }));
    expect(navState.push).toHaveBeenCalledWith("/acme/agents/new");

    fireEvent.click(screen.getByRole("button", { name: "New project" }));
    expect(navState.openModal).toHaveBeenCalledWith("create-project");

    fireEvent.click(screen.getByRole("button", { name: "New issue" }));
    expect(navState.openModal).toHaveBeenCalledWith("create-issue");
  });

  it("removes an agent or squad via context menu immediately even while active, with no pin/unpin or hover × controls", async () => {
    navState.agentsSection = true;
    navState.pathname = "/acme/chat";
    navState.searchParams = new URLSearchParams("session=sess-ag-1");
    const { qc } = renderV1Sidebar();
    const lambdaLink = (await screen.findByText("Lambda")).closest("a")!;
    await waitFor(() => expect(lambdaLink).toHaveAttribute("aria-current", "page"));
    await waitFor(() =>
      expect(qc.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar"])?.status).toBe("success"),
    );
    const jsquadLink = (await screen.findByText("JSquad")).closest("a")!;

    // No hover × button on agent/squad rows (consistent with Projects)
    expect(screen.queryByRole("button", { name: "Remove from list" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Remove from sidebar" })).toBeNull();

    // Right-click menu offers Open chat, Open profile, and Remove from sidebar — no Pin/Unpin
    fireEvent.contextMenu(lambdaLink);
    expect(await screen.findByRole("menuitem", { name: "Open chat" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Open profile" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: /Pin|Unpin/i })).toBeNull();

    // Removing the actively viewed agent takes effect immediately
    fireEvent.click(screen.getByRole("menuitem", { name: "Remove from sidebar" }));
    await waitFor(() => expect(screen.queryByText("Lambda")).toBeNull());

    // Squad row also removes cleanly via context menu
    fireEvent.contextMenu(jsquadLink);
    expect(await screen.findByRole("menuitem", { name: "Open squad" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: /Pin|Unpin/i })).toBeNull();
    fireEvent.click(screen.getByRole("menuitem", { name: "Remove from sidebar" }));
    await waitFor(() => expect(screen.queryByText("JSquad")).toBeNull());
  });

  it("collapses Issues section cleanly without rendering a redundant working count badge", async () => {
    navState.activeTasks = [{ id: "t-1", issue_id: "iss-running", status: "running" }];
    const { container, qc } = renderV1Sidebar();
    await screen.findByText("Working");
    await waitFor(() =>
      expect(qc.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar"])?.status).toBe("success"),
    );

    const issuesButton = screen.getByRole("button", { name: "Issues" });
    fireEvent.click(issuesButton);
    await waitFor(() => expect(issuesButton).toHaveAttribute("aria-expanded", "false"));

    expect(container.querySelector('[data-slot="v1-issues-collapsed-working-count"]')).toBeNull();
    expect(container.querySelector('[data-slot="v1-working-count"]')).toBeNull();
    const newIssueActionWrap = screen.getByRole("button", { name: "New issue" }).parentElement!;
    expect(newIssueActionWrap.className).toContain("group-has-[:focus-visible]/section:opacity-100");
  });

  it("shows distinct empty states for cold-start empty workspace vs populated workspace with empty personal lists", async () => {
    navState.agentsSection = true;
    // 1. Cold start: workspace truly empty (0 agents, 0 projects)
    navState.agents = [];
    navState.squads = [];
    navState.sessions = [];
    navState.projects = [];
    const first = renderV1Sidebar();

    expect(await screen.findByText("No agents yet")).toBeInTheDocument();
    expect(screen.getByText("Create first agent")).toBeInTheDocument();
    expect(screen.getByText("No projects yet")).toBeInTheDocument();
    expect(screen.getByText("Create first project")).toBeInTheDocument();
    // Redundant "All agents" / "All projects" rows are hidden when workspace is empty
    expect(screen.queryByText("All agents")).toBeNull();
    expect(screen.queryByText("All projects")).toBeNull();
    first.unmount();

    // 2. Populated workspace, empty personal lists
    navState.agents = [
      { id: "ag-other", name: "ColleagueBot", owner_id: "u-2", avatar_url: null, created_at: "2026-06-01T00:00:00Z", updated_at: "2026-06-01T00:00:00Z", archived_at: null },
    ];
    navState.projects = [
      {
        id: "p-other",
        title: "Team Project",
        icon: null,
        creator_id: "u-2",
        lead_type: "member",
        lead_id: "u-2",
        created_at: "2026-06-01T00:00:00Z",
        updated_at: "2026-06-01T00:00:00Z",
        archived_at: null,
      },
    ];
    renderV1Sidebar();

    expect(await screen.findByText("No agents in sidebar yet")).toBeInTheDocument();
    expect(screen.getByText("Browse all agents (1)")).toBeInTheDocument();
    expect(await screen.findByText("No projects in sidebar yet")).toBeInTheDocument();
    expect(screen.getByText("Browse all projects (1)")).toBeInTheDocument();
  });

  it("mirrors 3 core issue icons in collapsed 52px rail when expanded, collapsing to 1 icon without working badges when Issues is collapsed", async () => {
    navState.activeTasks = [{ id: "t-1", issue_id: "iss-running", status: "running" }];
    const first = renderV1Sidebar(false);
    await waitFor(() =>
      expect(first.qc.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar"])?.status).toBe(
        "success",
      ),
    );
    const rail = first.container.querySelector('[data-slot="v1-sidebar-rail"]')!;
    const workingLink = rail.querySelector('a[aria-label="Working"]')!;
    expect(workingLink).not.toBeNull();
    expect(workingLink.querySelector(".bg-warning")).toBeNull();
    expect(rail.querySelector('a[aria-label="My work"]')).not.toBeNull();
    expect(rail.querySelector('a[aria-label="All issues"]')).not.toBeNull();
    first.unmount();

    navState.v1Prefs = { issuesCollapsed: true };
    const second = renderV1Sidebar(false);
    await waitFor(() =>
      expect(second.qc.getQueryState(["issue-view-prefs", "ws-1", "v1_sidebar"])?.status).toBe(
        "success",
      ),
    );
    const railCollapsed = second.container.querySelector('[data-slot="v1-sidebar-rail"]')!;
    const issuesLink = railCollapsed.querySelector('a[aria-label="Issues"]')!;
    expect(issuesLink).not.toBeNull();
    expect(issuesLink.querySelector(".bg-warning")).toBeNull();
    expect(railCollapsed.querySelector('a[aria-label="My work"]')).toBeNull();
  });

  it("does not duplicate active highlight in Projects or Issues when the active route is already lit in Pinned", async () => {
    navState.pathname = "/acme/projects/p-1";
    navState.globalPins = [{ id: "pin-p1", item_type: "project", item_id: "p-1" }];
    navState.isActivePinnedRoute = true;
    const { unmount } = renderV1Sidebar();
    await screen.findByText("All issues");
    expect(screen.queryByText("Multica 1.0")).toBeNull();
    unmount();

    navState.pathname = "/acme/issues/ACM-1";
    navState.globalPins = [{ id: "pin-i1", item_type: "issue", item_id: "iss-1" }];
    navState.isActivePinnedRoute = true;
    renderV1Sidebar();
    await screen.findByText("All issues");
    const allIssuesLink = screen.getByText("All issues").closest("a");
    expect(allIssuesLink).not.toHaveAttribute("aria-current", "page");
  });

  it("renders global Pinned section above Agents when pins exist and hides it when empty", async () => {
    navState.agentsSection = true;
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
    expect(scrollSections).toEqual(["Pinned", "Agents", "Projects", "Issues"]);
    expect(container.querySelector("[data-pinned-section]")).toHaveAttribute("data-variant", "v1");
  });

  it.each(["side", "main"])("keeps the same agent selected in both sidebar modes on a %s link", async (intent) => {
    navState.agentsSection = true;
    navState.pathname = "/acme/chat";
    navState.searchParams = new URLSearchParams(`${intent}=ag-1`);
    navState.sessions.push({
      id: "newer-side",
      agent_id: "ag-1",
      status: "active",
      last_message: { created_at: "2026-06-02T01:00:00Z" },
    });
    const { container } = renderV1Sidebar();
    // The agent can appear before the session query resolves.
    await waitFor(() => {
      const expanded = screen.getByText("Lambda").closest("a");
      const rail = container.querySelector('[data-slot="v1-sidebar-rail"] a[aria-label="Lambda"]');
      for (const link of [expanded, rail]) {
        expect(link).toHaveAttribute("href", "/acme/chat?session=sess-ag-1");
        expect(link).toHaveAttribute("aria-current", "page");
      }
    });
  });

  it("keeps squads sharing a leader strictly separate from the leader agent in links and active highlights", async () => {
    navState.agentsSection = true;
    navState.pathname = "/acme/chat";
    navState.searchParams = new URLSearchParams("session=sess-ag-1");

    renderV1Sidebar();

    const jsquadLink = (await screen.findByText("JSquad")).closest("a");
    const opsSquadLink = screen.getByText("OpsSquad").closest("a");
    const leaderLink = screen.getByText("Lambda").closest("a");

    expect(jsquadLink).toHaveAttribute("href", "/acme/squads/sq-1");
    expect(opsSquadLink).toHaveAttribute("href", "/acme/squads/sq-2");
    expect(leaderLink).toHaveAttribute("href", "/acme/chat?session=sess-ag-1");

    expect(leaderLink).toHaveAttribute("aria-current", "page");
    expect(jsquadLink).not.toHaveAttribute("aria-current", "page");
    expect(opsSquadLink).not.toHaveAttribute("aria-current", "page");
  });

  it("surfaces a dismissible pill naming and linking to the offline machine", async () => {
    navState.stuckCount = 2;
    const { container } = renderV1Sidebar();

    const pill = await screen.findByText("Studio offline · 2 runs waiting");
    expect(pill.closest("a")).toHaveAttribute("href", "/acme/runtimes/m1");
    expect(container.querySelector('[data-slot="v1-runtime-anomaly"]')).not.toBeNull();

    const dismissBtn = container.querySelector('[data-slot="v1-runtime-anomaly-dismiss"]') as HTMLButtonElement;
    fireEvent.click(dismissBtn);
    expect(container.querySelector('[data-slot="v1-runtime-anomaly"]')).toBeNull();
  });

  it.each([false, true])("opens project actions and keeps removal available when Pinned is hidden (%s)", async (hidden) => {
    if (hidden) {
      navState.globalPins = [{ id: "pin-1", item_type: "project", item_id: "p-1" }];
      navState.v1Prefs = { hiddenSections: ["pinned"] };
    }
    renderV1Sidebar();
    fireEvent.contextMenu(await screen.findByText("Multica 1.0"));
    expect(await screen.findByRole("menuitem", { name: "New issue in this project" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: hidden ? "Unpin" : "Pin" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Open project" })).toBeNull();
    expect(await screen.findByRole("menuitem", { name: "Delete" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("menuitem", { name: "Remove from sidebar" }));
    await waitFor(() => expect(screen.queryByText("Multica 1.0")).toBeNull());
  });

  it("keeps the project order when dragging text inside the delete dialog", async () => {
    navState.v1Prefs = { addedProjectIds: ["p-other"] };
    const { qc } = renderV1Sidebar();
    const row = await screen.findByText("Other Team Project");
    const list = row.closest("ul")!;
    const order = () => Array.from(list.querySelectorAll("a"), (link) => link.textContent);
    const before = order();
    const key = ["issue-view-prefs", "ws-1", "v1_projects"];
    const saved = qc.getQueryData(key);

    fireEvent.contextMenu(row);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete" }));
    const description = await screen.findByText(/This will delete the project/);
    const pointer = { isPrimary: true, button: 0, clientX: 420, clientY: 300 };
    fireEvent.pointerDown(description, pointer);
    fireEvent.pointerMove(description, { ...pointer, clientX: 435 });
    fireEvent.pointerMove(description, { ...pointer, clientX: 500 });
    const dragging = document.documentElement.hasAttribute("data-dnd-dragging");
    fireEvent.pointerUp(description, { ...pointer, clientX: 500 });

    expect(dragging).toBe(false);
    expect(order()).toEqual(before);
    expect(qc.getQueryData(key)).toBe(saved);
    fireEvent.contextMenu(description);
    expect(screen.queryByRole("menuitem", { name: "Customize sidebar...", hidden: true })).toBeNull();
  });

  it("restricts guests to Inbox, Shared Projects (without destructive remove), core Issues views, and Personal Settings", async () => {
    navState.isGuest = true;
    navState.role = "guest";
    navState.stuckCount = 3;
    navState.v1Prefs = { removedProjectIds: ["p-1"] };
    const { container } = renderV1Sidebar();

    const projectLink = (await screen.findByText("Multica 1.0")).closest("a")!;
    expect(screen.queryByText("JSquad")).toBeNull();
    expect(screen.queryByText("Automation")).toBeNull();
    expect(screen.queryByText("Docs")).toBeNull();
    expect(screen.queryByText("Needs Review")).toBeNull();
    expect(screen.queryByText("All views")).toBeNull();
    expect(screen.getByText("All issues")).toBeInTheDocument();
    expect(container.querySelector('[data-slot="v1-runtime-anomaly"]')).toBeNull();

    // Right-clicking a shared project as a guest opens Open project only — never Remove from sidebar
    fireEvent.contextMenu(projectLink);
    expect(await screen.findByRole("menuitem", { name: "Open project" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Remove from sidebar" })).toBeNull();
  });

  it("transforms in place into the Settings sidebar on consolidated infrastructure routes (3A)", async () => {
    navState.pathname = "/acme/runtimes";
    useV1SidebarStore.setState({
      lastWorkspacePath: { "ws-1": "/acme/projects/p-1" },
    });

    const { container } = renderV1Sidebar();
    expect(container.querySelector('[data-slot="v1-settings-sidebar"]')).not.toBeNull();

    const backLink = container.querySelector('[data-slot="v1-settings-back"]');
    expect(backLink).toHaveAttribute("href", "/acme/projects/p-1");
    expect(screen.getByText("Runtimes").closest("a")).toHaveAttribute("aria-current", "page");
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
    drawer.open();
    rerender(tree());
    expect(drawer.isOpen).toBe(true);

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

    fireEvent.click(screen.getByRole("tab", { name: "Back to workspace" }));
    expect(screen.queryByTestId("compact-doc-tree")).toBeNull();
    expect(screen.getByTestId("workspace-switcher")).toBeInTheDocument();

    Object.defineProperty(window, "innerWidth", { configurable: true, writable: true, value: 1280 });
  });

  it("shows working inbox issue count beside the Needs me unread badge and hides it for guests", async () => {
    navState.inboxItems = [
      { id: "n-1", issue_id: "iss-running", read: false, archived: false },
      { id: "n-2", issue_id: "iss-idle", type: "mentioned", read: false, archived: false },
      { id: "n-3", issue_id: null, type: "doc_mentioned", read: false, archived: false },
      { id: "n-4", issue_id: "iss-news", type: "new_comment", read: false, archived: false },
    ];
    navState.activeTasks = [{ id: "t-1", issue_id: "iss-running", status: "running" }];
    navState.inboxUnread = 4;

    const { unmount } = renderV1Sidebar();
    await screen.findByText("Multica 1.0");

    const workingBadge = document.querySelector('[data-slot="v1-inbox-working-badge"]');
    expect(workingBadge).not.toBeNull();
    expect(workingBadge?.textContent).toBe("1");
    expect(workingBadge?.className).toContain("text-muted-foreground");
    expect(workingBadge?.className).not.toContain("text-info");
    expect(workingBadge?.className).not.toContain("px-1");
    expect(workingBadge?.querySelector("svg")).toBeNull();
    const workingDot = workingBadge?.querySelector("span.rounded-full");
    expect(workingDot?.className).toContain("bg-faint-foreground");
    expect(workingDot?.className).not.toContain("bg-info");

    const unreadBadge = document.querySelector('[data-slot="v1-inbox-unread-badge"]');
    expect(unreadBadge).not.toBeNull();
    expect(unreadBadge?.textContent).toBe("2");
    expect(unreadBadge).toHaveClass("bg-brand/12", "text-brand", "font-medium");
    expect(unreadBadge).not.toHaveClass("bg-brand");
    expect(unreadBadge).not.toHaveClass("text-brand-foreground");

    const inboxLink = workingBadge?.closest("a");
    expect(inboxLink?.textContent).toContain("2");
    // The number is only what needs the viewer; news waits for a quieter moment.
    expect(document.querySelector('[data-slot="v1-inbox-updates-dot"]')).toBeNull();

    unmount();
    navState.isGuest = true;
    renderV1Sidebar();
    expect(document.querySelector('[data-slot="v1-inbox-working-badge"]')).toBeNull();
  });

  it("shows a dot instead of a number when only updates are unread", async () => {
    navState.inboxItems = [
      { id: "n-1", issue_id: "iss-1", type: "new_comment", read: false, archived: false },
      { id: "n-2", issue_id: "iss-2", type: "mentioned", read: true, archived: false },
    ];
    navState.inboxUnread = 1;

    const expanded = renderV1Sidebar();
    await screen.findByText("Multica 1.0");
    expect(document.querySelector('[data-slot="v1-inbox-unread-badge"]')).toBeNull();
    expect(document.querySelector('[data-slot="v1-inbox-updates-dot"]')?.getAttribute("aria-label")).toBe("Updates 1");
    expanded.unmount();

    const collapsed = renderV1Sidebar(false);
    await screen.findByText("Inbox");
    const railInbox = collapsed.container.querySelector('[data-slot="v1-sidebar-rail"] a[href="/acme/inbox"]');
    expect(railInbox?.getAttribute("aria-label")).toBe("Inbox · Updates 1");
    expect(railInbox?.querySelector('[data-slot="v1-inbox-rail-unread-dot"]')).not.toBeNull();
  });

  it("leaves running issues out of the collapsed 52px rail Inbox dot and summarizes counts in its label", async () => {
    // 1. Only a running issue has an unread notification -> Needs me=0, Working=1 -> no rail unread dot
    navState.inboxItems = [
      { id: "n-running", issue_id: "iss-running", read: false, archived: false },
    ];
    navState.activeTasks = [{ id: "t-1", issue_id: "iss-running", status: "running" }];
    navState.inboxUnread = 1;

    const workingOnly = renderV1Sidebar(false);
    await screen.findByText("Inbox");
    const rail1 = workingOnly.container.querySelector('[data-slot="v1-sidebar-rail"]')!;
    const railInbox1 = rail1.querySelector('a[href="/acme/inbox"]');
    expect(railInbox1?.getAttribute("aria-label")).toBe("Inbox · 1 run in progress");
    expect(railInbox1?.querySelector('[data-slot="v1-inbox-rail-unread-dot"]')).toBeNull();
    workingOnly.unmount();

    // 2. Both Needs me (2) and Working (1) -> lights brand dot and summarizes both
    navState.inboxItems = [
      { id: "n-running", issue_id: "iss-running", read: false, archived: false },
      { id: "n-idle-1", issue_id: "iss-idle-1", type: "mentioned", read: false, archived: false },
      { id: "n-idle-2", issue_id: "iss-idle-2", type: "mentioned", read: false, archived: false },
    ];
    navState.inboxUnread = 3;

    const both = renderV1Sidebar(false);
    await screen.findByText("Inbox");
    const rail2 = both.container.querySelector('[data-slot="v1-sidebar-rail"]')!;
    const railInbox2 = rail2.querySelector('a[href="/acme/inbox"]');
    expect(railInbox2?.getAttribute("aria-label")).toBe(
      "Inbox · Needs me 2 · 1 run in progress",
    );
    expect(railInbox2?.querySelector('[data-slot="v1-inbox-rail-unread-dot"]')).not.toBeNull();
    both.unmount();

    // 3. Guest never sees working summary in collapsed rail label
    navState.isGuest = true;
    const guestRail = renderV1Sidebar(false);
    await screen.findByText("Inbox");
    const rail3 = guestRail.container.querySelector('[data-slot="v1-sidebar-rail"]')!;
    const railInbox3 = rail3.querySelector('a[href="/acme/inbox"]');
    expect(railInbox3?.getAttribute("aria-label")).toBe("Inbox · Needs me 2 · Updates 1");
    expect(railInbox3?.querySelector('[data-slot="v1-inbox-rail-unread-dot"]')).not.toBeNull();
    guestRail.unmount();
  });

  it("hides expanded Inbox working badge and collapsed rail working summary when inboxWorkingShowInSidebar is false", async () => {
    navState.inboxItems = [
      { id: "n-running", issue_id: "iss-running", read: false, archived: false },
      { id: "n-idle-1", issue_id: "iss-idle-1", type: "mentioned", read: false, archived: false },
      { id: "n-idle-2", issue_id: "iss-idle-2", type: "mentioned", read: false, archived: false },
    ];
    navState.activeTasks = [{ id: "t-1", issue_id: "iss-running", status: "running" }];
    navState.inboxUnread = 3;
    navState.v1Prefs = { ...navState.v1Prefs, inboxWorkingShowInSidebar: false };

    const expanded = renderV1Sidebar(true);
    await screen.findByText("Multica 1.0");
    await waitFor(() =>
      expect(document.querySelector('[data-slot="v1-inbox-working-badge"]')).toBeNull(),
    );
    const unreadBadge = document.querySelector('[data-slot="v1-inbox-unread-badge"]');
    expect(unreadBadge?.textContent).toBe("2");
    expanded.unmount();

    const collapsed = renderV1Sidebar(false);
    await screen.findByText("Inbox");
    const rail = collapsed.container.querySelector('[data-slot="v1-sidebar-rail"]')!;
    const railInbox = rail.querySelector('a[href="/acme/inbox"]');
    await waitFor(() =>
      expect(railInbox?.getAttribute("aria-label")).toBe("Inbox · Needs me 2"),
    );
    expect(railInbox?.querySelector('[data-slot="v1-inbox-rail-unread-dot"]')).not.toBeNull();
    collapsed.unmount();
  });

  it("excludes cancelled and completed projects from the sidebar by default while allowing explicit star override", async () => {
    navState.projects = [
      {
        id: "p-active",
        title: "Active Project",
        status: "in_progress",
        icon: null,
        creator_id: "u-1",
        lead_type: "member",
        lead_id: "u-1",
        created_at: "2026-06-01T00:00:00Z",
        updated_at: "2026-06-01T00:00:00Z",
        archived_at: null,
      },
      {
        id: "p-cancelled",
        title: "Cancelled Project",
        status: "cancelled",
        icon: null,
        creator_id: "u-1",
        lead_type: "member",
        lead_id: "u-1",
        created_at: "2026-06-02T00:00:00Z",
        updated_at: "2026-06-02T00:00:00Z",
        archived_at: null,
      },
      {
        id: "p-completed",
        title: "Completed Project",
        status: "completed",
        icon: null,
        creator_id: "u-1",
        lead_type: "member",
        lead_id: "u-1",
        created_at: "2026-06-03T00:00:00Z",
        updated_at: "2026-06-03T00:00:00Z",
        archived_at: null,
      },
    ];

    const first = renderV1Sidebar();
    expect(await screen.findByText("Active Project")).toBeInTheDocument();
    expect(screen.queryByText("Cancelled Project")).toBeNull();
    expect(screen.queryByText("Completed Project")).toBeNull();
    first.unmount();

    // Explicitly starring a closed project brings it into the sidebar
    navState.v1Prefs = { addedProjectIds: ["p-cancelled"] };
    renderV1Sidebar();
    expect(await screen.findByText("Active Project")).toBeInTheDocument();
    expect(screen.getByText("Cancelled Project")).toBeInTheDocument();
    expect(screen.queryByText("Completed Project")).toBeNull();
  });

  it("syncs the outer sidebar Inbox working badge with inboxWorkingScope (mine vs workspace)", async () => {
    navState.inboxItems = [
      { id: "n-1", issue_id: "iss-mine", read: false, archived: false },
    ];
    navState.activeTasks = [
      { id: "t-1", issue_id: "iss-mine", status: "running" },
      { id: "t-2", issue_id: "iss-team-1", status: "running" },
      { id: "t-3", issue_id: "iss-team-2", status: "queued" },
    ];
    navState.inboxUnread = 1;

    // Default scope ("mine") counts only personal active issues (1)
    const first = renderV1Sidebar();
    await screen.findByText("Multica 1.0");
    expect(
      document.querySelector('[data-slot="v1-inbox-working-badge"]')?.textContent,
    ).toBe("1");
    first.unmount();

    // Workspace scope counts all active non-snoozed workspace issues (3)
    navState.v1Prefs = { ...navState.v1Prefs, inboxWorkingScope: "workspace" };
    const second = renderV1Sidebar();
    await screen.findByText("Inbox");
    await waitFor(() =>
      expect(
        document.querySelector('[data-slot="v1-inbox-working-badge"]')?.textContent,
      ).toBe("3"),
    );
    second.unmount();
  });

  it("counts an active agent_question toward Needs me unread and excludes it from the Working badge in both scopes", async () => {
    navState.inboxItems = [
      { id: "n-q", issue_id: "iss-question", type: "agent_question", read: false, archived: false },
      { id: "n-w", issue_id: "iss-working", type: "status_changed", read: false, archived: false },
    ];
    navState.activeTasks = [
      { id: "t-q", issue_id: "iss-question", status: "running" },
      { id: "t-w", issue_id: "iss-working", status: "running" },
    ];
    navState.inboxUnread = 2;

    const first = renderV1Sidebar();
    await screen.findByText("Multica 1.0");
    const workingBadge = document.querySelector('[data-slot="v1-inbox-working-badge"]');
    expect(workingBadge?.textContent).toBe("1");
    const inboxLink = workingBadge?.closest("a");
    // Unread Needs me badge counts iss-question (1), not iss-working.
    expect(inboxLink?.textContent).toContain("1");
    first.unmount();

    // Workspace scope still excludes iss-question because it is held in Needs me.
    navState.v1Prefs = { ...navState.v1Prefs, inboxWorkingScope: "workspace" };
    const second = renderV1Sidebar();
    await screen.findByText("Inbox");
    await waitFor(() =>
      expect(
        document.querySelector('[data-slot="v1-inbox-working-badge"]')?.textContent,
      ).toBe("1"),
    );
    second.unmount();
  });

  it("keeps sidebar Needs me unread and Working counts synced across question -> newer update -> question archived", async () => {
    navState.activeTasks = [
      { id: "t-q", issue_id: "iss-question", status: "running" },
    ];
    navState.subscribedIssueIds = ["iss-question"];
    navState.inboxUnread = 1;
    navState.v1Prefs = { ...navState.v1Prefs, inboxWorkingScope: "workspace" };

    // 1. Older unarchived agent_question + newer update on the same active issue -> Needs me=1, Working=0.
    navState.inboxItems = [
      {
        id: "n-q",
        issue_id: "iss-question",
        type: "agent_question",
        read: false,
        archived: false,
        created_at: "2026-12-23T10:00:00Z",
      },
      {
        id: "n-c",
        issue_id: "iss-question",
        type: "status_changed",
        read: false,
        archived: false,
        created_at: "2026-12-23T10:05:00Z",
      },
    ];
    const first = renderV1Sidebar();
    await screen.findByText("Multica 1.0");
    expect(document.querySelector('[data-slot="v1-inbox-working-badge"]')).toBeNull();
    const inboxLink1 = document.querySelector('a[data-mc="nav-item"][href="/acme/inbox"]');
    expect(inboxLink1?.textContent).toContain("1");
    first.unmount();

    // 2. Question is archived while the newer update & running task remain -> Needs me=0, Working=1.
    navState.inboxItems = [
      {
        id: "n-q",
        issue_id: "iss-question",
        type: "agent_question",
        read: false,
        archived: true,
        created_at: "2026-12-23T10:00:00Z",
      },
      {
        id: "n-c",
        issue_id: "iss-question",
        type: "status_changed",
        read: false,
        archived: false,
        created_at: "2026-12-23T10:05:00Z",
      },
    ];
    const second = renderV1Sidebar();
    await screen.findByText("Inbox");
    await waitFor(() =>
      expect(
        document.querySelector('[data-slot="v1-inbox-working-badge"]')?.textContent,
      ).toBe("1"),
    );
    const inboxLink2 = document.querySelector('a[data-mc="nav-item"][href="/acme/inbox"]');
    expect(inboxLink2?.querySelectorAll("span.tabular-nums").length).toBeLessThanOrEqual(1);
    second.unmount();
  });

  it("syncs sidebar Needs me and Working badges with myPendingAppRequests when old app notifications stay unarchived", async () => {
    const prevFlags = configStore.getState().featureFlags;
    configStore.setState({
      featureFlags: { ...prevFlags, [COMPOSIO_MCP_APPS_FLAG]: true },
    });
    navState.activeTasks = [{ id: "t-app", issue_id: "iss-app", status: "running" }];
    navState.subscribedIssueIds = ["iss-app"];
    navState.inboxUnread = 1;
    navState.v1Prefs = { ...navState.v1Prefs, inboxWorkingScope: "workspace" };
    navState.inboxItems = [
      {
        id: "n-app-1",
        issue_id: "iss-app",
        type: "app_action_requested",
        read: false,
        archived: false,
        created_at: "2026-12-23T10:00:00Z",
      },
      {
        id: "n-app-2",
        issue_id: "iss-app",
        type: "app_connect_requested",
        read: false,
        archived: false,
        created_at: "2026-12-23T10:02:00Z",
      },
    ];

    try {
      // 1. One pending request remains -> Needs me=1, Working=0.
      navState.pendingAppRequests = [
        { id: "req-2", issue_id: "iss-app", status: "pending", can_decide: true },
      ];
      const first = renderV1Sidebar();
      await screen.findByText("Multica 1.0");
      expect(document.querySelector('[data-slot="v1-inbox-working-badge"]')).toBeNull();
      expect(
        document.querySelector('a[data-mc="nav-item"][href="/acme/inbox"]')?.textContent,
      ).toContain("1");
      first.unmount();

      // 2. Last pending request decided while BOTH old app notifications remain unarchived -> Needs me=0, Working=1.
      navState.pendingAppRequests = [];
      const second = renderV1Sidebar();
      await screen.findByText("Inbox");
      await waitFor(() =>
        expect(
          document.querySelector('[data-slot="v1-inbox-working-badge"]')?.textContent,
        ).toBe("1"),
      );
      const inboxLink2 = document.querySelector('a[data-mc="nav-item"][href="/acme/inbox"]');
      expect(inboxLink2?.querySelectorAll("span.tabular-nums").length).toBeLessThanOrEqual(1);
      second.unmount();
    } finally {
      configStore.setState({ featureFlags: prevFlags });
    }
  });

  it("counts only running tasks beside Inbox, names waiting ones in the label, and keeps waiting mentions in Needs me", async () => {
    const makeWaiting = (issueId: string, overrides: Partial<IssueWaitingSummaryRow> = {}): IssueWaitingSummaryRow => ({
      id: `w-${issueId}`,
      issue_id: issueId,
      waiting_source: "self",
      agent_id: "ag-1",
      agent_name: "Lambda",
      kind: "event",
      mode: "once",
      event_types: [],
      filter_task_id: null,
      filter_agent_name: null,
      filter_actor_type: null,
      filter_actor_id: null,
      filter_actor_name: null,
      interval_seconds: null,
      cron_expression: null,
      timezone: "UTC",
      next_fire_at: null,
      expires_at: null,
      condition: { type: "pull_request", event: "checks_finished" },
      created_by_agent: true,
      created_at: "2026-12-23T10:06:00Z",
      waiting_until: null,
      ...overrides,
    });

    // The whole workspace's runs count here; a teammate's wait still does not.
    navState.v1Prefs = { ...navState.v1Prefs, inboxWorkingScope: "workspace" };
    navState.activeTasks = [{ id: "t-1", issue_id: "iss-run", status: "running" }];
    navState.subscribedIssueIds = ["iss-pr-wait", "iss-at-wait", "iss-mention-wait"];
    navState.inboxUnread = 2;
    navState.inboxItems = [
      {
        id: "n-status-wait",
        issue_id: "iss-pr-wait",
        type: "status_changed",
        actor_type: "agent",
        read: false,
        archived: false,
        created_at: "2026-12-23T10:04:00Z",
      },
      {
        id: "n-mention",
        issue_id: "iss-mention-wait",
        type: "mentioned",
        actor_type: "member",
        read: false,
        archived: false,
        created_at: "2026-12-23T10:05:00Z",
      },
    ];
    navState.waitingSummaries = [
      makeWaiting("iss-pr-wait"),
      makeWaiting("iss-at-wait", {
        kind: "at",
        condition: null,
        next_fire_at: "2099-12-23T18:30:00Z",
        waiting_until: "2099-12-23T18:30:00Z",
      }),
      makeWaiting("iss-mention-wait"),
      makeWaiting("iss-other-wait"),
    ];

    // 1. Expanded sidebar: 1 running (2 more waiting), Needs me unread = 1 (iss-mention-wait only; iss-pr-wait status_changed excluded).
    const expanded = renderV1Sidebar(true);
    await screen.findByText("Multica 1.0");
    await waitFor(() =>
      expect(
        document.querySelector('[data-slot="v1-inbox-working-badge"]')?.textContent,
      ).toBe("1"),
    );
    expect(
      document.querySelector('[data-slot="v1-inbox-unread-badge"]')?.textContent,
    ).toBe("1");
    expanded.unmount();

    // 2. Collapsed 52px rail says both ("1 running · 2 waiting") beside the Needs me count.
    const collapsed = renderV1Sidebar(false);
    await screen.findByText("Inbox");
    const rail = collapsed.container.querySelector('[data-slot="v1-sidebar-rail"]')!;
    const railInbox = rail.querySelector('a[href="/acme/inbox"]');
    await waitFor(() =>
      expect(railInbox?.getAttribute("aria-label")).toBe(
        "Inbox · Needs me 1 · 1 running · 2 waiting",
      ),
    );
    expect(railInbox?.querySelector('[data-slot="v1-inbox-rail-unread-dot"]')).not.toBeNull();
    collapsed.unmount();

    // 3. Nothing running: tasks that only wait raise no count, label or unread dot.
    navState.activeTasks = [];
    navState.inboxUnread = 1;
    navState.inboxItems = [
      {
        id: "n-status-wait",
        issue_id: "iss-pr-wait",
        type: "status_changed",
        actor_type: "agent",
        read: false,
        archived: false,
        created_at: "2026-12-23T10:04:00Z",
      },
    ];
    navState.waitingSummaries = [
      makeWaiting("iss-pr-wait"),
      makeWaiting("iss-at-wait", {
        kind: "at",
        condition: null,
        next_fire_at: "2099-12-23T18:30:00Z",
        waiting_until: "2099-12-23T18:30:00Z",
      }),
    ];

    const waitingOnly = renderV1Sidebar(false);
    await screen.findByText("Inbox");
    const railWaitingOnly = waitingOnly.container.querySelector('[data-slot="v1-sidebar-rail"]')!;
    const railInboxWaitingOnly = railWaitingOnly.querySelector('a[href="/acme/inbox"]');
    expect(railInboxWaitingOnly?.getAttribute("aria-label")).toBe("Inbox");
    expect(
      railInboxWaitingOnly?.querySelector('[data-slot="v1-inbox-rail-unread-dot"]'),
    ).toBeNull();
    waitingOnly.unmount();
  });
});

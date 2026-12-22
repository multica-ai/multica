import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { SidebarProvider } from "@multica/ui/components/ui/sidebar";
import { RESOURCES } from "../locales";
import { V1Sidebar } from "./v1-sidebar";
import { useV1SidebarStore } from "@multica/core/navigation";

const navState = vi.hoisted(() => ({
  pathname: "/acme/issues",
  searchParams: new URLSearchParams(),
  push: vi.fn(),
  isGuest: false,
  role: "admin" as "owner" | "admin" | "member" | "guest",
  stuckCount: 0,
  inboxUnread: 0,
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
    skills: () => "/acme/skills",
    apps: () => "/acme/apps",
    usage: () => "/acme/usage",
  }),
}));

vi.mock("@multica/core/permissions", () => ({
  useIsGuest: () => navState.isGuest,
  useCurrentMember: () => ({ role: navState.role, isLoading: false }),
}));

vi.mock("@multica/core/inbox/queries", () => ({
  useInboxUnreadCount: () => navState.inboxUnread,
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

vi.mock("@multica/core/shortcuts", () => ({
  useShortcut: () => null,
}));

vi.mock("@multica/core/chat/queries", () => ({
  chatSessionsOptions: () => ({
    queryKey: ["chat-sessions"],
    queryFn: async () => [],
  }),
}));

vi.mock("@multica/core/projects/queries", () => ({
  projectListOptions: () => ({
    queryKey: ["projects"],
    queryFn: async () => [
      { id: "p-1", title: "Multica 1.0", icon: null, updated_at: "2026-06-01T00:00:00Z", archived_at: null },
    ],
  }),
}));

vi.mock("@multica/core/workspace/avatar-url", () => ({
  resolvePublicFileUrl: (url: string | null | undefined) => url ?? null,
}));

vi.mock("@multica/core/workspace/queries", () => ({
  squadListOptions: () => ({
    queryKey: ["squads"],
    queryFn: async () => [
      { id: "sq-1", name: "JSquad", leader_id: "ag-1", avatar_url: null, updated_at: "2026-06-01T00:00:00Z", archived_at: null },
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

vi.mock("@multica/core/runtimes/queries", () => ({
  runtimeListOptions: () => ({
    queryKey: ["runtimes"],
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
  useVisibleSettingsTabs: ({ isGuest }: { isGuest: boolean }) => ({
    groups: [
      {
        key: "personal",
        label: "Personal",
        subgroups: [{ key: "personal", entries: [{ value: "profile", label: "Profile", icon: () => null }] }],
      },
      ...(!isGuest
        ? [
            {
              key: "workspace",
              label: "Acme",
              navLabel: "Workspace",
              subgroups: [
                {
                  key: "workspace",
                  entries: [
                    { value: "workspace", label: "General", icon: () => null },
                    { value: "members", label: "Members", icon: () => null },
                  ],
                },
                { key: "issues", entries: [] },
                { key: "connections", entries: [] },
              ],
            },
          ]
        : []),
    ],
    tabs: [],
    tabByValue: new Map(),
  }),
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
    useV1SidebarStore.setState({ byWorkspace: {}, lastWorkspacePath: {} });
  });

  it("renders Agents (with Squads merged) above Projects above Workbench base (2B)", async () => {
    const { container } = renderV1Sidebar();

    expect(await screen.findByText("JSquad")).toBeInTheDocument();
    expect(screen.getByText("Squad")).toBeInTheDocument();
    expect(screen.getByText("Lambda")).toBeInTheDocument();
    expect(screen.getByText("Multica 1.0")).toBeInTheDocument();

    // Verify 2B section ordering in DOM: Agents -> Projects -> Workbench
    const sections = Array.from(container.querySelectorAll("nav section")).map((el) =>
      el.getAttribute("aria-label"),
    );
    expect(sections).toEqual(["Agents", "Projects", "Workbench"]);

    // Healthy state renders zero runtime anomaly banner
    expect(container.querySelector('[data-slot="v1-runtime-anomaly"]')).toBeNull();
  });

  it("surfaces on-demand runtime anomaly pill linking to Runtimes only when tasks are stuck", async () => {
    navState.stuckCount = 2;
    const { container } = renderV1Sidebar();

    const pill = await screen.findByText(/2 runs waiting on an offline runtime/i);
    expect(pill.closest("a")).toHaveAttribute("href", "/acme/runtimes");
    expect(container.querySelector('[data-slot="v1-runtime-anomaly"]')).not.toBeNull();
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

    expect(screen.getByText("Capabilities & infra")).toBeInTheDocument();
    expect(screen.getByText("Runtimes").closest("a")).toHaveAttribute("aria-current", "page");
    expect(screen.getByText("Skills").closest("a")).toHaveAttribute("href", "/acme/skills");
    expect(screen.getByText("Apps").closest("a")).toHaveAttribute("href", "/acme/apps");
    expect(screen.getByText("Analytics").closest("a")).toHaveAttribute("href", "/acme/usage");
    expect(screen.getByText("Members").closest("a")).toHaveAttribute("href", "/acme/settings?tab=members");
  });
});

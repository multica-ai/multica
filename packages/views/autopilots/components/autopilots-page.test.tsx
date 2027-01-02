import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { autopilotDetailOptions } from "@multica/core/autopilots/queries";
import {
  EMPTY_AUTOPILOT_FILTERS,
  useAutopilotsViewStore,
} from "@multica/core/autopilots/stores";
import { configStore } from "@multica/core/config";
import { BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG } from "@multica/core/feature-flags";
import { projectListOptions } from "@multica/core/projects/queries";
import { memberListOptions, workspaceKeys, workspaceListOptions } from "@multica/core/workspace/queries";
import type { Autopilot, MemberWithUser, Workspace } from "@multica/core/types";
import { NavigationProvider } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { AutopilotsPage } from "./autopilots-page";

const mockV1Enabled = vi.hoisted(() => ({ current: false }));

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    listAutopilots: vi.fn(),
    getAutopilotQuotaUsage: vi.fn(),
    getWorkspaceSubscriptionSummary: vi.fn(),
    getAutopilot: vi.fn(),
    updateWorkspace: vi.fn(),
    listProjects: vi.fn(async () => []),
    listMembers: vi.fn(async () => []),
    listWorkspaces: vi.fn(async () => []),
  },
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string; chinese_holiday_calendar: boolean } | null }) => unknown) =>
    selector({ user: { id: "user-admin", chinese_holiday_calendar: false } }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => {
    const { data } = useQuery({ ...workspaceListOptions(), enabled: false });
    return data?.find((w) => w.id === "ws");
  },
  useWorkspacePaths: () => ({
    autopilots: () => "/ws/autopilots",
    settings: () => "/ws/settings",
    autopilotDetail: (id: string) => `/ws/autopilots/${id}`,
    projectDetail: (id: string) => `/ws/projects/${id}`,
  }),
}));
vi.mock("../../layout/app-shell-context", () => ({
  useAppShell: () => ({ v1Enabled: mockV1Enabled.current }),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Lambda" }),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("./autopilot-list-actions", () => ({
  AutopilotBatchToolbar: () => null,
  AutopilotRowActions: () => null,
}));
vi.mock("./workspace-wakeups", () => ({
  WorkspaceWakeups: () => <div>Wakeup inventory</div>,
}));
vi.mock("./autopilot-dialog", () => ({
  AutopilotDialog: ({ initial }: { initial?: { title: string } }) => (
    <div role="dialog">{initial?.title ?? "Blank autopilot"}</div>
  ),
}));
// jsdom has no layout, so the virtualizer would otherwise render no rows.
vi.mock("@tanstack/react-virtual", () => ({
  useVirtualizer: ({ count }: { count: number }) => ({
    getVirtualItems: () =>
      Array.from({ length: count }, (_, index) => ({
        index,
        key: index,
        start: index * 44,
        end: (index + 1) * 44,
        size: 44,
      })),
    getTotalSize: () => count * 44,
  }),
}));

function autopilot(id: string, title: string, status: Autopilot["status"]): Autopilot {
  return {
    id,
    title,
    status,
    workspace_id: "ws",
    description: "",
    assignee_type: "agent",
    assignee_id: "agent-1",
    execution_mode: "create_issue",
    created_by_type: "member",
    created_by_id: "member-1",
    trigger_kinds: ["schedule"],
    last_run_at: null,
    next_run_at: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  } as unknown as Autopilot;
}

let currentPath = "";

function Harness({ initialPath }: { initialPath: string }) {
  const [path, setPath] = useState(initialPath);
  currentPath = path;
  const url = new URL(path, "https://example.test");
  return (
    <NavigationProvider
      value={{
        pathname: url.pathname,
        searchParams: url.searchParams,
        hash: "",
        push: setPath,
        replace: setPath,
        back: () => {},
        getShareableUrl: (v) => v,
      }}
    >
      <AutopilotsPage />
    </NavigationProvider>
  );
}

function mount(initialPath = "/ws/autopilots") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <Harness initialPath={initialPath} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  configStore.getState().setFeatureFlags({});
  vi.mocked(api.getAutopilotQuotaUsage).mockReset().mockRejectedValue(new Error("offline"));
  useAutopilotsViewStore.setState({ scope: "all", filters: EMPTY_AUTOPILOT_FILTERS });
  vi.mocked(api.listAutopilots).mockReset().mockResolvedValue({
    autopilots: [
      autopilot("a1", "Daily sync", "active"),
      autopilot("a2", "Bug triage", "active"),
      autopilot("a3", "Weekly report", "paused"),
      autopilot("a4", "Old digest", "archived"),
    ],
    total: 4,
  });
  vi.mocked(api.getAutopilot).mockReset().mockResolvedValue({
    autopilot: autopilot("a1", "Daily sync", "active"),
    triggers: [],
    collaborators: [],
  } as unknown as Awaited<ReturnType<typeof api.getAutopilot>>);
});

describe("AutopilotsPage", () => {
  describe("with this month's runs used up", () => {
    const reset = "2126-10-01T12:00:00Z";

    beforeEach(() => {
      configStore.getState().setFeatureFlags({ [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true });
      vi.mocked(api.getAutopilotQuotaUsage).mockResolvedValue({
        action: "enforce",
        used: 10,
        reserved: 0,
        total: 10,
        limit: 10,
        reached: true,
        period_start: null,
        period_end: reset,
        reset_at: reset,
        blocked_counts: null,
      });
      vi.mocked(api.getWorkspaceSubscriptionSummary).mockResolvedValue({
        entitlement: { plan: "free", limits: { autopilotRuns: { mode: "limited", limit: 10 } } },
        humanMembers: 1,
        availableActions: { checkout: true, startTrial: false },
        trial: null,
      } as never);
      vi.mocked(api.listAutopilots).mockResolvedValue({
        autopilots: [
          { ...autopilot("a1", "Daily sync", "active"), next_run_at: "2126-09-12T12:00:00Z" },
          { ...autopilot("a2", "Quarterly", "active"), next_run_at: "2126-10-05T12:00:00Z" },
        ],
        total: 2,
      });
    });

    it("says so above the list and leads to the upgrade", async () => {
      const user = userEvent.setup();
      mount();

      expect(await screen.findByText(/All 10 autopilot runs for this month are used/)).toBeVisible();
      expect(screen.getByText(/They resume on Oct 1/)).toBeVisible();
      await user.click(await screen.findByRole("button", { name: "Upgrade to Pro" }));
      expect(currentPath).toBe("/ws/settings?tab=billing&from=autopilot_limit&upgrade=pro");
    });

    it("sends a member to an admin without claiming anyone was notified", async () => {
      vi.mocked(api.getWorkspaceSubscriptionSummary).mockResolvedValue({
        entitlement: { plan: "free", limits: { autopilotRuns: { mode: "limited", limit: 10 } } },
        humanMembers: 2,
        availableActions: { checkout: false, startTrial: false },
        trial: null,
      } as never);
      mount();

      expect(await screen.findByText("Ask a workspace admin for more runs.")).toBeVisible();
      expect(screen.queryByText(/have been notified/)).toBeNull();
    });

    it("shows no limit once a trial lifted it, even while the usage lags", async () => {
      vi.mocked(api.getWorkspaceSubscriptionSummary).mockResolvedValue({
        entitlement: { plan: "business", limits: { autopilotRuns: { mode: "limited", limit: 50 } } },
        humanMembers: 1,
        availableActions: { checkout: true, startTrial: false },
        trial: { state: "active", endsAt: "2126-10-01T00:00:00Z" },
      } as never);
      mount();

      expect(await screen.findByText(/Sep 12/)).toBeVisible();
      await waitFor(() => expect(screen.queryByText(/autopilot runs for this month/)).toBeNull());
      expect(screen.queryByText("After Oct 1")).toBeNull();
    });

    it("does not promise a next run that will be skipped", async () => {
      mount();

      expect(await screen.findByText("After Oct 1")).toBeVisible();
      expect(screen.queryByText(/Sep 12/)).toBeNull();
      expect(screen.getByText(/Oct 5/)).toBeVisible();
    });
  });

  it("shows no limit banner while runs are left or the usage cannot be read", async () => {
    mount();
    await screen.findByText("Daily sync");
    await waitFor(() => expect(api.getAutopilotQuotaUsage).toHaveBeenCalled());
    expect(screen.queryByText(/autopilot runs for this month/)).toBeNull();
  });

  it("shows the workspace's issue wakeups on ?tab=wakeups instead of the list", async () => {
    mount("/ws/autopilots?tab=wakeups");

    expect(await screen.findByText("Wakeup inventory")).toBeVisible();
    expect(screen.queryByRole("button", { name: "New autopilot" })).toBeNull();
    expect(api.listAutopilots).not.toHaveBeenCalled();
  });

  it("titles the list with its scope and switches scope from the title menu", async () => {
    const user = userEvent.setup();
    mount();
    await screen.findByText("Weekly report");
    expect(screen.getByText("Daily sync")).toBeVisible();
    expect(screen.queryByText("Old digest")).toBeNull();

    await user.click(screen.getByRole("button", { name: "All autopilots" }));
    expect(await screen.findByRole("menuitemradio", { name: /All autopilots\s*3/ })).toBeChecked();
    expect(screen.getByRole("menuitemradio", { name: /Active\s*2/ })).toBeInTheDocument();
    await user.click(screen.getByRole("menuitemradio", { name: /Paused\s*1/ }));

    expect(await screen.findByRole("button", { name: "Paused" })).toBeVisible();
    expect(screen.getByText("Weekly report")).toBeVisible();
    expect(screen.queryByText("Daily sync")).toBeNull();
    expect(useAutopilotsViewStore.getState().scope).toBe("paused");
  });

  it("has no search, and Reset clears the filters", async () => {
    const user = userEvent.setup();
    useAutopilotsViewStore.setState({
      filters: { ...EMPTY_AUTOPILOT_FILTERS, triggerKinds: ["webhook"] },
    });
    mount();
    await screen.findByRole("button", { name: "Reset" });
    expect(screen.queryByRole("button", { name: /search/i })).toBeNull();
    expect(screen.queryByText("Daily sync")).toBeNull();

    await user.click(screen.getByRole("button", { name: "Reset" }));
    expect(await screen.findByText("Daily sync")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Reset" })).toBeNull();
  });

  it("opens the create dialog from the header", async () => {
    const user = userEvent.setup();
    mount();
    await screen.findByText("Daily sync");

    await user.click(screen.getByRole("button", { name: "New autopilot" }));
    expect(await screen.findByRole("dialog")).toHaveTextContent("Blank autopilot");
  });

  it("consumes ?template once and keeps the other params", async () => {
    mount("/ws/autopilots?template=bug_triage&keep=yes");

    expect(await screen.findByRole("dialog")).toHaveTextContent("Bug triage");
    await waitFor(() => expect(currentPath).toBe("/ws/autopilots?keep=yes"));
  });

  it("introduces autopilots with templates when there are none", async () => {
    const user = userEvent.setup();
    vi.mocked(api.listAutopilots).mockResolvedValue({ autopilots: [], total: 0 });
    mount();

    const templates = await screen.findByRole("list", { name: "Start from a template" });
    expect(screen.getByRole("heading", { name: "Let agents start work on their own" })).toBeVisible();
    expect(within(templates).getAllByRole("button")).toHaveLength(6);
    expect(within(templates).getByRole("button", { name: /Bug triage/ })).toHaveTextContent(
      /Mon–Fri/,
    );

    await user.click(within(templates).getByRole("button", { name: /Bug triage/ }));
    expect(await screen.findByRole("dialog")).toHaveTextContent("Bug triage");
  });

  it("keeps create reachable when the list fails to load", async () => {
    vi.mocked(api.listAutopilots).mockRejectedValue(new Error("Autopilots unavailable"));
    mount();

    expect(await screen.findByText("Autopilots unavailable")).toBeVisible();
    expect(screen.getByRole("button", { name: "New autopilot" })).toBeVisible();
  });

  it("surfaces failed, skipped, running and paused states with explicit visible labels without hover (MUL-12329)", async () => {
    const recent = new Date(Date.now() - 30 * 60_000).toISOString();
    vi.mocked(api.listAutopilots).mockResolvedValue({
      autopilots: [
        { ...autopilot("a1", "Healthy sync", "active"), last_run_at: recent, last_run_status: "completed" },
        { ...autopilot("a2", "Broken reminder", "active"), last_run_at: recent, last_run_status: "failed" },
        { ...autopilot("a3", "Skipped scan", "active"), last_run_at: recent, last_run_status: "skipped" },
        { ...autopilot("a4", "Active sweep", "active"), last_run_at: recent, last_run_status: "running" },
        { ...autopilot("a5", "Manual pause", "paused"), pause_reason: null, last_run_at: recent, last_run_status: "completed" },
        { ...autopilot("a6", "Unbound pause", "paused"), pause_reason: "agent_runtime_required" },
        { ...autopilot("a7", "Failure pause", "paused"), pause_reason: null, last_run_at: recent, last_run_status: "failed" },
        { ...autopilot("a8", "Creator left pause", "paused"), pause_reason: "member_removed", last_run_at: recent, last_run_status: "completed" },
      ],
      total: 8,
    });
    mount();

    const rowFor = async (title: string) =>
      (await screen.findByText(title)).closest('[role="row"]') as HTMLElement;

    const healthyRow = await rowFor("Healthy sync");
    expect(healthyRow.querySelector('[data-slot="badge"]')).toBeNull();

    const failedRow = await rowFor("Broken reminder");
    expect(within(failedRow).getAllByText("Failed").length).toBeGreaterThan(0);
    expect(failedRow.querySelector('[data-slot="badge"][data-variant="destructive"]')).not.toBeNull();

    const skippedRow = await rowFor("Skipped scan");
    expect(within(skippedRow).getAllByText("Skipped").length).toBeGreaterThan(0);
    expect(skippedRow.querySelector('[data-slot="badge"][data-variant="warning"]')).not.toBeNull();

    const runningRow = await rowFor("Active sweep");
    expect(within(runningRow).getAllByText("Running").length).toBeGreaterThan(0);
    expect(runningRow.querySelector('[data-slot="badge"][data-variant="info"]')).not.toBeNull();

    const manualPauseRow = await rowFor("Manual pause");
    expect(within(manualPauseRow).getByText("Paused")).toBeVisible();
    expect(manualPauseRow.querySelector('[data-slot="badge"]')).toBeNull();

    const autoPauseRow = await rowFor("Unbound pause");
    const pauseBadge = autoPauseRow.querySelector('[data-slot="badge"][data-variant="warning"]');
    expect(pauseBadge).not.toBeNull();
    expect(pauseBadge).toHaveTextContent("Paused");
    expect(pauseBadge).toHaveAttribute("title", "Paused — the assignee needs a runtime");

    const failurePauseRow = await rowFor("Failure pause");
    const failurePauseBadge = failurePauseRow.querySelector('[data-slot="badge"][data-variant="warning"]');
    expect(failurePauseBadge).not.toBeNull();
    expect(failurePauseBadge).toHaveTextContent("Paused");
    expect(failurePauseBadge).toHaveAttribute("title", "Paused");

    const creatorLeftRow = await rowFor("Creator left pause");
    const creatorLeftBadge = creatorLeftRow.querySelector('[data-slot="badge"][data-variant="warning"]');
    expect(creatorLeftBadge).not.toBeNull();
    expect(creatorLeftBadge).toHaveTextContent("Paused");
    expect(creatorLeftBadge).toHaveAttribute("title", "Paused");
  });

  it("refreshes routine list and detail caches without reload when enabling workspace default quiet hours", async () => {
    const user = userEvent.setup();
    mockV1Enabled.current = true;
    try {
      const initialWs: Workspace = {
        id: "ws",
        name: "Acme",
        slug: "ws",
        description: null,
        context: null,
        settings: {},
        repos: [],
        issue_prefix: "ACM",
        avatar_url: null,
        created_at: "2026-01-01T00:00:00Z",
        updated_at: "2026-01-01T00:00:00Z",
      };
      const members: MemberWithUser[] = [
        {
          id: "m-1",
          workspace_id: "ws",
          user_id: "user-admin",
          role: "admin",
          created_at: "2026-01-01T00:00:00Z",
          name: "Admin",
          email: "admin@acme.test",
          avatar_url: null,
        },
      ];
      // Use local-timezone-safe timestamps so the formatted wall-clock hours
      // shift deterministically from 02:00 to 08:00 regardless of runner TZ.
      const at02 = new Date(2099, 11, 24, 2, 0, 0).toISOString();
      const at08 = new Date(2099, 11, 24, 8, 0, 0).toISOString();
      let currentNextRun = at02;

      vi.mocked(api.listMembers).mockResolvedValue(members);
      vi.mocked(api.listProjects).mockResolvedValue({ projects: [], total: 0 });
      vi.mocked(api.listAutopilots).mockImplementation(async () => ({
        autopilots: [
          {
            ...autopilot("a1", "Nightly sync", "active"),
            quiet_hours: null,
            next_run_at: currentNextRun,
          },
        ],
        total: 1,
      }));
      vi.mocked(api.updateWorkspace).mockImplementation(async (_id, data) => {
        currentNextRun = at08;
        return {
          ...initialWs,
          settings: (data.settings as Record<string, unknown>) ?? {},
        };
      });

      const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      client.setQueryData(workspaceKeys.list(), [initialWs]);
      client.setQueryData(memberListOptions("ws").queryKey, members);
      client.setQueryData(projectListOptions("ws").queryKey, { projects: [], total: 0 });
      client.setQueryData(autopilotDetailOptions("ws", "a1").queryKey, {
        autopilot: { ...autopilot("a1", "Nightly sync", "active"), next_run_at: at02 },
        triggers: [],
      });

      renderWithI18n(
        <QueryClientProvider client={client}>
          <Harness initialPath="/ws/autopilots" />
        </QueryClientProvider>,
      );

      expect(await screen.findByText("Nightly sync")).toBeVisible();
      expect(await screen.findByText("Dec 24, 2099 02:00")).toBeVisible();
      expect(api.listAutopilots).toHaveBeenCalledTimes(1);

      // Enable workspace default quiet hours (23:00–08:00) from the header popover.
      await user.click(await screen.findByTestId("automation-quiet-hours-trigger"));
      await user.click(await screen.findByRole("switch", { name: "Default quiet hours" }));

      // Without reloading the page, list refetches and updates from 02:00 to 08:00,
      // and the cached detail query is invalidated as well.
      await waitFor(() => expect(api.listAutopilots).toHaveBeenCalledTimes(2));
      expect(await screen.findByText(/Quiet 23:00–08:00/)).toBeVisible();
      expect(await screen.findByText("Dec 24, 2099 08:00")).toBeVisible();
      expect(screen.queryByText("Dec 24, 2099 02:00")).toBeNull();
      expect(client.getQueryState(autopilotDetailOptions("ws", "a1").queryKey)?.isInvalidated).toBe(true);
    } finally {
      mockV1Enabled.current = false;
    }
  });

  it("keeps schedule summary and date-exclusions badge visible when preference is off", async () => {
    vi.mocked(api.listAutopilots).mockResolvedValue({
      autopilots: [autopilot("a1", "Holiday aware sync", "active")],
      total: 1,
    });
    vi.mocked(api.getAutopilot).mockResolvedValue({
      autopilot: autopilot("a1", "Holiday aware sync", "active"),
      triggers: [
        {
          id: "t1",
          kind: "schedule",
          enabled: true,
          cron_expression: "0 9 * * 1,3,5",
          timezone: "Asia/Shanghai",
          calendar: "none",
          exclude_holidays: true,
          exclude_swap_workdays: true,
        },
        {
          id: "t2",
          kind: "schedule",
          enabled: true,
          cron_expression: "0 9 * * 1-5",
          timezone: "Asia/Shanghai",
          calendar: "workday",
          exclude_holidays: false,
          exclude_swap_workdays: false,
        },
      ],
      collaborators: [],
    } as unknown as Awaited<ReturnType<typeof api.getAutopilot>>);

    mount();

    expect(await screen.findByText("Date exclusions")).toBeVisible();
    const triggerCell = screen.getByText("Schedule").closest("[title]");
    expect(triggerCell).toHaveAttribute(
      "title",
      expect.stringContaining("Exclude holidays"),
    );
    expect(triggerCell).toHaveAttribute(
      "title",
      expect.stringContaining("Workdays"),
    );
  });
});

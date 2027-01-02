import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { toast, Toaster } from "sonner";
import { api } from "@multica/core/api";
import { configStore } from "@multica/core/config";
import { BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG } from "@multica/core/feature-flags";
import { metadataToken } from "@multica/core/metadata";
import { EMPTY_AUTOPILOT_FILTERS, useAutopilotsViewStore } from "@multica/core/autopilots/stores";
import type {
  Autopilot,
  ChatWakeup,
  CheckinQuietHours,
  MemberWithUser,
  Project,
  WorkspaceWakeup,
  WorkspaceWakeupFilters,
} from "@multica/core/types";
import { NavigationProvider } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { V1AutomationPage } from "./v1-automation-page";

const nights: CheckinQuietHours = { enabled: true, start: "23:00", end: "08:00", timezone: "UTC" };
const workspace = vi.hoisted(() => ({ current: { id: "ws", settings: {} as Record<string, unknown> } }));
const role = vi.hoisted(() => ({ current: "admin" }));

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    getAutopilotQuotaUsage: vi.fn(),
    getWorkspaceSubscriptionSummary: vi.fn(),
    listAutopilots: vi.fn(),
    updateAutopilot: vi.fn(async () => ({})),
    triggerAutopilot: vi.fn(async () => ({ id: "run-1", status: "running" })),
    listProjects: vi.fn(),
    updateProject: vi.fn(async () => ({})),
    runProjectCheckin: vi.fn(async () => ({ status: "running", manual: true, at: null })),
    listMembers: vi.fn(),
    listWorkspaceWakeups: vi.fn(),
    disableIssueWakeup: vi.fn(async () => {}),
    enableIssueWakeup: vi.fn(async () => {}),
    restoreIssueWakeup: vi.fn(async () => {}),
    triggerIssueWakeup: vi.fn(async () => {}),
    updateIssueSystemWakeup: vi.fn(async () => {}),
    listWorkspaceSystemWakeups: vi.fn(),
    updateWorkspaceSystemWakeup: vi.fn(async () => {}),
    listMyChatWakeups: vi.fn(),
    cancelChatWakeup: vi.fn(async () => {}),
    restoreChatWakeup: vi.fn(async () => {}),
    fireChatWakeup: vi.fn(async () => {}),
  },
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } }) => unknown) => selector({ user: { id: "user-1" } }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/permissions", () => ({ useCurrentMember: () => ({ role: role.current }) }));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const original = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...original,
    useCurrentWorkspace: () => workspace.current,
    useWorkspacePaths: () => original.paths.workspace("ws"),
  };
});
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (_type: string, id: string) => `Name of ${id}` }),
}));
vi.mock("../../layout/app-shell-context", () => ({ useAppShell: () => ({ v1Enabled: true }) }));
vi.mock("../../common/use-viewing-timezone", () => ({ useViewingTimezone: () => "UTC" }));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("../../issues/components/wakeup-condition-names", () => ({
  useConditionNames: () => ({
    status: (key: string) => key,
    label: () => undefined,
    property: () => undefined,
    actor: (_type: string, id: string) => id,
  }),
}));
vi.mock("./autopilot-dialog", () => ({ AutopilotDialog: () => <div role="dialog">Create routine</div> }));
vi.mock("./automation-silence-sheet", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./automation-silence-sheet")>()),
  WorkspaceQuietHoursPopover: () => null,
}));

function routine(id: string, fields: Partial<Autopilot> = {}): Autopilot {
  return {
    id,
    title: id,
    status: "active",
    workspace_id: "ws",
    assignee_type: "agent",
    assignee_id: "agent-1",
    execution_mode: "run_only",
    created_by_type: "member",
    created_by_id: "user-1",
    trigger_kinds: ["schedule"],
    schedules: [{ cron_expression: "0 2 * * *", timezone: "UTC" }],
    quiet_hours: null,
    next_run_at: null,
    can_write: true,
    ...fields,
  } as unknown as Autopilot;
}

function project(fields: Partial<Project> = {}): Project {
  return {
    id: "project-1",
    title: "Launch",
    archived_at: null,
    lead_agent_id: "agent-1",
    chat_session_id: "session-p",
    chat_session_owner_id: "user-1",
    checkin_enabled: true,
    checkin_interval_seconds: 14400,
    checkin_next_at: null,
    checkin_quiet_hours: null,
    ...fields,
  } as unknown as Project;
}

function chat(id: string, fields: Partial<ChatWakeup> = {}): ChatWakeup {
  return {
    id,
    chat_session_id: `session-${id}`,
    agent_id: "agent-1",
    title: id,
    kind: "at",
    fire_at: "2099-01-02T09:00:00Z",
    next_eval_at: "2099-01-02T09:00:00Z",
    expires_at: "2099-01-02T09:00:00Z",
    status: "active",
    end_reason: null,
    ended_at: null,
    last_check_note: null,
    created_at: "2026-12-23T08:00:00Z",
    updated_at: "2026-12-23T08:00:00Z",
    ...fields,
  } as unknown as ChatWakeup;
}

function issue(id: string, fields: Partial<WorkspaceWakeup> = {}): WorkspaceWakeup {
  return {
    id,
    issue_id: `issue-${id}`,
    issue_identifier: `DEV-${id}`,
    issue_title: `Issue ${id}`,
    issue_closed: false,
    agent_id: "agent-2",
    agent_name: "Nova",
    can_manage: true,
    active_runs: 0,
    task: null,
    kind: "at",
    mode: "once",
    event_types: [],
    filter_agent_id: null,
    filter_task_id: null,
    interval_seconds: null,
    cron_expression: null,
    timezone: "UTC",
    next_fire_at: "2099-01-01T09:00:00Z",
    enabled: true,
    revision: 4,
    disabled_at: null,
    last_task_id: null,
    last_error: null,
    source: "member",
    runs_7d: 0,
    ...fields,
  } as unknown as WorkspaceWakeup;
}

let issues: WorkspaceWakeup[];
let paused: WorkspaceWakeup[];
let path: string;

function Harness({ initialPath }: { initialPath: string }) {
  const [current, setPath] = useState(initialPath);
  path = current;
  const url = new URL(current, "https://example.test");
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
      <V1AutomationPage />
      <Toaster />
    </NavigationProvider>
  );
}

function mount(initialPath = "/ws/autopilots") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <Harness initialPath={initialPath} />
    </QueryClientProvider>,
  );
}

const FOLLOWUPS = "/ws/autopilots?tab=wakeups";
const row = async (text: string) =>
  (await screen.findByRole("link", { name: text })).closest<HTMLElement>('[data-slot="automation-row"]')!;
const section = (name: string) => screen.getByRole("region", { name });

beforeEach(() => {
  toast.dismiss();
  vi.clearAllMocks();
  role.current = "admin";
  workspace.current = { id: "ws", settings: { automation_quiet_hours: nights } };
  useAutopilotsViewStore.setState({ scope: "all", filters: EMPTY_AUTOPILOT_FILTERS, groupBy: "" });
  issues = [];
  paused = [];
  configStore.getState().setFeatureFlags({});
  vi.mocked(api.getAutopilotQuotaUsage).mockRejectedValue(new Error("offline"));
  vi.mocked(api.listAutopilots).mockResolvedValue({ autopilots: [], total: 0 });
  vi.mocked(api.listProjects).mockResolvedValue({ projects: [], total: 0 });
  vi.mocked(api.listMembers).mockResolvedValue([] as MemberWithUser[]);
  vi.mocked(api.listMyChatWakeups).mockResolvedValue([]);
  vi.mocked(api.listWorkspaceSystemWakeups).mockResolvedValue([
    { rule: "child_done", enabled: true, instruction: "", builtin_instruction: "Built in", customized: 0 },
  ]);
  vi.mocked(api.listWorkspaceWakeups).mockImplementation(async (filters: WorkspaceWakeupFilters) => {
    const items = filters.scope === "paused" ? paused : filters.scope === "active" || filters.scope === "all" ? issues : [];
    return {
      items,
      total: items.length,
      counts: { active: issues.length, paused: paused.length, disabled: 0, ended: 0, all: issues.length + paused.length },
      agents: [{ id: "agent-2", name: "Nova" }],
    };
  });
});

describe("Routines", () => {
  describe("with this month's autopilot runs used up", () => {
    beforeEach(() => {
      configStore.getState().setFeatureFlags({ [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true });
      vi.mocked(api.getAutopilotQuotaUsage).mockResolvedValue({
        action: "enforce", used: 10, reserved: 0, total: 10, limit: 10, reached: true,
        period_start: null, period_end: null, reset_at: "2099-02-01T12:00:00Z", blocked_counts: null,
      });
      vi.mocked(api.getWorkspaceSubscriptionSummary).mockResolvedValue({
        entitlement: { plan: "free", limits: { autopilotRuns: { mode: "limited", limit: 10 } } },
        humanMembers: 1,
        availableActions: { checkout: true, startTrial: false },
        trial: null,
      } as never);
      vi.mocked(api.listProjects).mockResolvedValue({
        projects: [project({ checkin_next_at: "2099-01-01T12:00:00Z" })],
        total: 1,
      });
    });

    it("offers the way out and marks only the autopilot runs that will be skipped", async () => {
      vi.mocked(api.listAutopilots).mockResolvedValue({
        autopilots: [
          routine("Skipped", { next_run_at: "2099-01-02T02:00:00Z" }),
          routine("After the reset", { next_run_at: "2099-02-03T02:00:00Z" }),
        ],
        total: 2,
      });
      mount();

      expect(await screen.findByText(/All 10 autopilot runs for this month are used/)).toBeVisible();
      expect(await row("Skipped")).toHaveTextContent("After Feb 1");
      expect(await row("After the reset")).toHaveTextContent("Feb 3");
      // A project check-in does not count toward the allowance.
      expect(await row("Launch")).toHaveTextContent("Jan 1");
      expect(await row("Launch")).not.toHaveTextContent("After");

      await userEvent.click(await screen.findByRole("button", { name: "Upgrade to Pro" }));
      expect(path).toContain("tab=billing&from=autopilot_limit&upgrade=pro");
    });

    it("says nothing to a workspace that only has project check-ins", async () => {
      mount();

      await row("Launch");
      await waitFor(() => expect(api.getAutopilotQuotaUsage).toHaveBeenCalled());
      expect(screen.queryByText(/autopilot runs for this month/)).toBeNull();
    });
  });

  it("marks only the routine whose quiet hours differ from the default", async () => {
    vi.mocked(api.listAutopilots).mockResolvedValue({
      autopilots: [
        routine("Inherits"),
        routine("Repeats", { quiet_hours: { ...nights } }),
        routine("Own window", { quiet_hours: { ...nights, start: "22:00", end: "07:00" } }),
        routine("Never quiet", { quiet_hours: { ...nights, enabled: false } }),
      ],
      total: 4,
    });
    mount();

    expect(await row("Own window")).toHaveTextContent("22:00–07:00");
    expect(await row("Never quiet")).toHaveTextContent("Always on");
    for (const title of ["Inherits", "Repeats"]) {
      const text = (await row(title)).textContent;
      expect(text).toContain("Every day at 02:00");
      expect(text).not.toMatch(/23:00|Quiet hours|Always on/);
    }
  });

  it("groups routines by a metadata key and filters by its values", async () => {
    vi.mocked(api.listAutopilots).mockResolvedValue({
      autopilots: [
        routine("Payouts", { metadata: { team: "payments" } }),
        routine("Cleanup", { metadata: { team: "platform" } }),
        routine("Refunds", { metadata: { team: "payments" }, status: "paused" }),
        routine("Untagged", { metadata: {} }),
      ],
      total: 4,
    });
    useAutopilotsViewStore.setState({ groupBy: "team" });
    mount();

    await row("Payouts");
    const titles = (name: string) =>
      within(section(name)).getAllByRole("link").map((link) => link.textContent);
    expect(titles("payments 2").sort()).toEqual(["Payouts", "Refunds"]);
    expect(titles("platform 1")).toEqual(["Cleanup"]);
    expect(titles("No value 1")).toEqual(["Untagged"]);

    act(() => useAutopilotsViewStore.getState().toggleFilter("metadata", metadataToken("team", "platform")));
    expect(screen.queryByText("Payouts")).toBeNull();
    expect(titles("platform 1")).toEqual(["Cleanup"]);
  });

  it("falls back to the default sections when nothing uses the grouped key", async () => {
    vi.mocked(api.listAutopilots).mockResolvedValue({ autopilots: [routine("Digest")], total: 1 });
    useAutopilotsViewStore.setState({ groupBy: "team" });
    mount();
    await row("Digest");
    expect(section("Active 1")).toBeInTheDocument();
  });

  it("lists project check-ins with autopilots and sets paused ones apart", async () => {
    vi.mocked(api.listAutopilots).mockResolvedValue({
      autopilots: [
        routine("Later", { next_run_at: "2099-01-02T02:00:00Z" }),
        routine("Sooner", { next_run_at: "2099-01-01T02:00:00Z" }),
        routine("Stopped", { status: "paused" }),
        routine("Gone", { status: "archived" }),
        routine("Hook", { trigger_kinds: ["webhook"], schedules: [] }),
      ],
      total: 5,
    });
    vi.mocked(api.listProjects).mockResolvedValue({
      projects: [project({ checkin_next_at: "2099-01-01T12:00:00Z" })],
      total: 1,
    });
    mount();

    await row("Launch");
    const titles = within(section("Active 4")).getAllByRole("link").map((link) => link.textContent);
    expect(titles).toEqual(["Sooner", "Launch", "Later", "Hook"]);
    expect(within(section("Paused 1")).getByRole("link")).toHaveTextContent("Stopped");
    expect(screen.queryByText("Gone")).toBeNull();
    expect(await row("Launch")).toHaveTextContent("Every 4 hr");
    expect(await row("Hook")).toHaveTextContent("On webhook event");
  });

  it("names the time of a daily project check-in, and its timezone when it is not the viewer's", async () => {
    const daily = { checkin_interval_seconds: 86400 };
    vi.mocked(api.listProjects).mockResolvedValue({
      projects: [
        project({ ...daily, id: "1", title: "Here", checkin_daily_time: { time: "10:00", timezone: "UTC" } }),
        project({ ...daily, id: "2", title: "Away", checkin_daily_time: { time: "07:30", timezone: "Pacific/Apia" } }),
        project({ ...daily, id: "3", title: "Unset" }),
        project({ id: "4", title: "Interval", checkin_daily_time: { time: "10:00", timezone: "UTC" } }),
      ],
      total: 4,
    });
    mount();

    expect(await row("Here")).toHaveTextContent("Every day at 10:00");
    expect(await row("Here")).not.toHaveTextContent("UTC");
    expect(await row("Away")).toHaveTextContent("Every day at 07:30 · Pacific/Apia");
    expect(await row("Unset")).toHaveTextContent("Daily");
    expect(await row("Interval")).toHaveTextContent("Every 4 hr");
    expect(await row("Interval")).not.toHaveTextContent("10:00");
  });

  it("pauses and runs a routine from its row", async () => {
    vi.mocked(api.listAutopilots).mockResolvedValue({ autopilots: [routine("Digest")], total: 1 });
    mount();
    const digest = within(await row("Digest"));

    fireEvent.click(digest.getByRole("button", { name: "Run now" }));
    await waitFor(() => expect(api.triggerAutopilot).toHaveBeenCalledWith("Digest", undefined));
    fireEvent.click(digest.getByRole("switch", { name: "Digest" }));
    await waitFor(() => expect(api.updateAutopilot).toHaveBeenCalledWith("Digest", { status: "paused" }));
  });

  it("keeps controls away from people who cannot use them, and says why", async () => {
    vi.mocked(api.listAutopilots).mockResolvedValue({
      autopilots: [routine("Theirs", { can_write: false })],
      total: 1,
    });
    vi.mocked(api.listProjects).mockResolvedValue({
      projects: [project({ chat_session_owner_id: "user-2" })],
      total: 1,
    });
    mount();

    const theirs = within(await row("Theirs"));
    expect(theirs.queryByRole("button")).toBeNull();
    const locked = theirs.getByRole("switch", { name: "Theirs · You can’t edit this routine" });
    expect(locked).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(locked);
    expect(api.updateAutopilot).not.toHaveBeenCalled();

    const checkin = within(await row("Launch"));
    expect(checkin.queryByRole("button")).toBeNull();
    expect(checkin.getByRole("switch", { name: /Only the owner of the project chat/ })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
  });

  it("surfaces skipped last run status on active routines without hover", async () => {
    vi.mocked(api.listAutopilots).mockResolvedValue({
      autopilots: [
        routine("Skipped job", { last_run_status: "skipped" }),
        routine("Failed job", { last_run_status: "failed" }),
      ],
      total: 2,
    });
    mount();

    expect(await row("Skipped job")).toHaveTextContent("Skipped");
    expect(await row("Failed job")).toHaveTextContent("Last run failed");
  });

  it("offers a way out when the filters match nothing", async () => {
    vi.mocked(api.listAutopilots).mockResolvedValue({ autopilots: [routine("Digest")], total: 1 });
    useAutopilotsViewStore.setState({ filters: { ...EMPTY_AUTOPILOT_FILTERS, triggerKinds: ["webhook"] } });
    mount();

    expect(await screen.findByText("No matching routines")).toBeVisible();
    fireEvent.click(screen.getAllByRole("button", { name: /Reset|Clear/ }).at(-1)!);
    expect(await row("Digest")).toBeVisible();
  });
});

describe("Follow-ups", () => {
  it("shows guidance without a create action when there are no follow-ups", async () => {
    mount(FOLLOWUPS);

    const intro = await screen.findByRole("region", { name: "Bring agents back at the right moment" });
    expect(within(intro).getByRole("link", { name: /Read the docs/ })).toBeVisible();
    expect(screen.queryAllByRole("button", { name: /^New (follow-up|wakeup|routine)$/ })).toHaveLength(0);
  });

  it("draws chat, project and issue follow-ups as one list, soonest first", async () => {
    vi.mocked(api.listMyChatWakeups).mockResolvedValue([
      chat("Check CI"),
      chat("Watch launch", {
        kind: "condition",
        is_project_main: true,
        project_id: "project-1",
        project_title: "Launch",
      } as Partial<ChatWakeup>),
      chat("Done already", { status: "fired", ended_at: "2026-12-23T09:00:00Z" }),
    ]);
    issues = [issue("7")];
    mount(FOLLOWUPS);

    await row("DEV-7 Issue 7");
    expect(screen.queryByRole("button", { name: /^New (follow-up|wakeup|routine)$/ })).toBeNull();
    const waiting = within(section("Waiting 3"));
    expect(waiting.getAllByRole("link").map((link) => link.getAttribute("href"))).toEqual([
      "/ws/issues/DEV-7",
      "/ws/chat?session=session-Check%20CI",
      "/ws/projects/project-1",
    ]);
    expect(await row("Check CI")).toHaveTextContent("Agent chat");
    expect(await row("Watch launch")).toHaveTextContent("Launch project chat");
    expect(await row("Watch launch")).toHaveTextContent("When condition is met");
    expect(await row("DEV-7 Issue 7")).toHaveTextContent("Issue follow-up");
  });

  it("names the condition, not the platform's next check of it, and sorts it after timed ones", async () => {
    issues = [
      issue("cond", { kind: "event", next_fire_at: "2098-01-01T09:00:00Z" }),
      issue("timed"),
    ];
    mount(FOLLOWUPS);

    expect(await row("DEV-cond Issue cond")).toHaveTextContent("When condition is met");
    expect(await row("DEV-cond Issue cond")).not.toHaveTextContent("Jan 1");
    expect(await row("DEV-timed Issue timed")).toHaveTextContent("Jan 1");
    expect(
      within(section("Waiting 2")).getAllByRole("link").map((link) => link.getAttribute("href")),
    ).toEqual(["/ws/issues/DEV-timed", "/ws/issues/DEV-cond"]);
  });

  it("cancels a chat follow-up at once and restores it with Undo", async () => {
    let status: ChatWakeup["status"] = "active";
    vi.mocked(api.listMyChatWakeups).mockImplementation(async () => [chat("Check CI", { status })]);
    vi.mocked(api.cancelChatWakeup).mockImplementation(async () => void (status = "cancelled"));
    vi.mocked(api.restoreChatWakeup).mockImplementation(async () => void (status = "active"));
    mount(FOLLOWUPS);

    fireEvent.click(within(await row("Check CI")).getByRole("button", { name: "Cancel follow-up" }));
    expect(await screen.findByText("Follow-up cancelled")).toBeVisible();
    expect(api.cancelChatWakeup).toHaveBeenCalledWith("session-Check CI", "Check CI");
    await waitFor(() => expect(screen.queryByRole("link", { name: "Check CI" })).toBeNull());
    expect(screen.queryByRole("alertdialog")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Undo" }));
    expect(await row("Check CI")).toBeVisible();
    expect(api.restoreChatWakeup).toHaveBeenCalledWith("session-Check CI", "Check CI");
  });

  it("keeps the follow-up and says so when cancelling fails", async () => {
    vi.mocked(api.listMyChatWakeups).mockResolvedValue([chat("Check CI")]);
    vi.mocked(api.cancelChatWakeup).mockRejectedValueOnce(new Error("offline"));
    mount(FOLLOWUPS);

    fireEvent.click(within(await row("Check CI")).getByRole("button", { name: "Cancel follow-up" }));
    expect(await screen.findByText("Could not cancel this follow-up")).toBeVisible();
    expect(await row("Check CI")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Undo" })).toBeNull();
  });

  it("undoes an issue follow-up at the revision it had, and the sub-issue rule by turning it on", async () => {
    issues = [issue("7"), issue("8", { source: "system", rule: "child_done", id: "issue-8" })];
    mount(FOLLOWUPS);

    fireEvent.click(within(await row("DEV-7 Issue 7")).getByRole("button", { name: "Cancel follow-up" }));
    fireEvent.click(await screen.findByRole("button", { name: "Undo" }));
    await waitFor(() => expect(api.restoreIssueWakeup).toHaveBeenCalledWith("issue-7", "7", { revision: 4 }));
    // Enabling would start the rule over as the person who clicked Undo.
    expect(api.enableIssueWakeup).not.toHaveBeenCalled();
    expect(api.disableIssueWakeup).toHaveBeenCalledWith("issue-7", "7");

    const rule = within(await row("DEV-8 Issue 8"));
    // Waking a parent early makes no sense: its sub-issues have not finished.
    expect(rule.queryByRole("button", { name: /Wake/ })).toBeNull();
    fireEvent.click(rule.getByRole("button", { name: "Cancel follow-up" }));
    await waitFor(() =>
      expect(api.updateIssueSystemWakeup).toHaveBeenCalledWith("issue-8", "child_done", { enabled: false }),
    );
  });

  it("hides the actions on a follow-up the viewer cannot manage", async () => {
    issues = [issue("7", { can_manage: false })];
    mount(FOLLOWUPS);
    expect(within(await row("DEV-7 Issue 7")).queryByRole("button")).toBeNull();
  });

  it("surfaces automatically paused rules and leads to them", async () => {
    issues = [issue("7")];
    paused = [issue("9", { enabled: false, pause_reason: "budget" } as Partial<WorkspaceWakeup>)];
    mount(FOLLOWUPS);

    expect(await screen.findByText(/1 follow-up was paused automatically: DEV-9/)).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "View" }));
    expect(await row("DEV-9 Issue 9")).toBeVisible();
    expect(screen.queryByRole("link", { name: "DEV-7 Issue 7" })).toBeNull();
  });

  it("shows what loaded when one source fails, with Retry", async () => {
    vi.mocked(api.listMyChatWakeups).mockResolvedValue([chat("Check CI")]);
    vi.mocked(api.listWorkspaceWakeups).mockRejectedValue(new Error("down"));
    mount(FOLLOWUPS);

    expect(await row("Check CI")).toBeVisible();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Some follow-ups could not be loaded.");
    expect(within(alert).getByRole("button", { name: "Retry" })).toBeVisible();
  });
});

describe("Default rules", () => {
  it("turns the sub-issue rule off from the header and from the line under the follow-ups", async () => {
    const user = userEvent.setup();
    issues = [issue("7")];
    mount(FOLLOWUPS);

    await user.click(await screen.findByRole("button", { name: "Adjust default rules" }));
    await user.click(await screen.findByRole("combobox", { name: "Wake the parent's assignee" }));
    await user.click(await screen.findByRole("option", { name: "Don't wake" }));
    expect(api.updateWorkspaceSystemWakeup).toHaveBeenCalledWith("child_done", { enabled: false });
  });

  it("leads from Routines to the issues that set their own rule", async () => {
    const user = userEvent.setup();
    vi.mocked(api.listAutopilots).mockResolvedValue({ autopilots: [routine("Digest")], total: 1 });
    vi.mocked(api.listWorkspaceSystemWakeups).mockResolvedValue([
      { rule: "child_done", enabled: true, instruction: "", builtin_instruction: "Built in", customized: 2 },
    ]);
    mount();

    await user.click(await screen.findByRole("button", { name: "Default rules" }));
    await user.click(await screen.findByRole("button", { name: /2 open issues/ }));
    await waitFor(() => expect(path).toBe(FOLLOWUPS));
    await waitFor(() =>
      expect(api.listWorkspaceWakeups).toHaveBeenCalledWith(expect.objectContaining({ scope: "all", source: "system" })),
    );
  });

  it("is read-only for members", async () => {
    role.current = "member";
    issues = [issue("7")];
    const user = userEvent.setup();
    mount(FOLLOWUPS);

    await user.click(await screen.findByRole("button", { name: "View default rules" }));
    expect(await screen.findByRole("combobox", { name: "Wake the parent's assignee" })).toBeDisabled();
  });
});

it("opens the routine creator from Routines", async () => {
  const user = userEvent.setup();
  vi.mocked(api.listAutopilots).mockResolvedValue({ autopilots: [routine("Digest")], total: 1 });
  mount();
  await row("Digest");
  await user.click(screen.getByRole("button", { name: "New routine" }));
  expect(await screen.findByRole("dialog")).toHaveTextContent("Create routine");
});

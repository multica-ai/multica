import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@multica/core/api";
import { configStore } from "@multica/core/config";
import { BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG } from "@multica/core/feature-flags";
import type { InboxItem } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { AutopilotQuotaNotice } from "./autopilot-quota-notice";

const apiMock = vi.hoisted(() => ({
  getConfig: vi.fn(),
  getAutopilotQuotaUsage: vi.fn(),
  getWorkspaceSubscriptionSummary: vi.fn(),
  startWorkspaceTrial: vi.fn(),
  getAutopilot: vi.fn(),
  listAutopilotRuns: vi.fn(),
  triggerAutopilot: vi.fn(),
}));
const push = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: apiMock,
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useWorkspacePaths: () => ({
    settings: () => "/acme/settings",
    autopilotDetail: (id: string) => `/acme/autopilots/${id}`,
  }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ push }),
  useOptionalNavigation: () => ({ push }),
  AppLink: ({ href, children, className }: { href: string; children: React.ReactNode; className?: string }) => (
    <a href={href} className={className}>{children}</a>
  ),
}));
vi.mock("../../billing/autopilot-addon-dialog", () => ({
  AutopilotAddonDialog: ({ triggerSource }: { triggerSource?: string }) => (
    <div role="dialog" aria-label={`Buy runs from ${triggerSource}`} />
  ),
}));
vi.mock("sonner", () => ({
  toast: Object.assign(vi.fn(), { success: vi.fn(), error: vi.fn(), warning: vi.fn() }),
}));

const HOUR = 3_600_000;
const at = (offset: number) => new Date(Date.now() + offset).toISOString();
const RESET = at(240 * HOUR);

function setBilling(enabled: boolean) {
  configStore.getState().setFeatureFlags({ [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: enabled });
}

function usage(total: number, limit: number) {
  return {
    action: "enforce",
    used: total,
    reserved: 0,
    total,
    limit,
    reached: total >= limit,
    period_start: at(-240 * HOUR),
    period_end: RESET,
    reset_at: RESET,
    blocked_counts: null,
  };
}

function summary({
  plan = "free",
  runLimit = 10,
  trialRuns = null,
  trial = null,
  ...actions
}: {
  plan?: string;
  runLimit?: number;
  trialRuns?: number | null;
  trial?: { state: string; endsAt: string } | null;
} & Record<string, unknown> = {}) {
  return {
    entitlement: {
      workspaceId: "ws-1",
      plan,
      limits: { autopilotRuns: { mode: "limited", limit: runLimit } },
    },
    humanMembers: 2,
    availableActions: {
      checkout: false,
      portal: false,
      purchaseSeats: false,
      changePlan: false,
      checkPlanChange: false,
      cancelScheduledPlanChange: false,
      purchaseAutopilotRuns: false,
      startTrial: false,
      ...actions,
    },
    autopilotAddon: null,
    autopilotTrialRuns: trialRuns,
    trial,
  };
}

const canTry = () => summary({ checkout: true, startTrial: true, trialRuns: 50 });

function item(details: Record<string, string> = {}): InboxItem {
  return {
    id: "inbox-1",
    workspace_id: "ws-1",
    recipient_type: "member",
    recipient_id: "member-1",
    actor_type: "system",
    actor_id: null,
    type: "autopilot_quota_exceeded",
    severity: "attention",
    issue_id: null,
    title: "Autopilot run limit reached",
    body: "Fallback body",
    issue_status: null,
    read: false,
    archived: false,
    created_at: at(-HOUR),
    details: {
      limit: "10",
      reset_at: RESET,
      autopilot_id: "ap-1",
      autopilot_title: "Daily digest",
      source: "schedule",
      ...details,
    },
  };
}

const newClient = () =>
  new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });

function renderNotice(notice = item(), client = newClient()) {
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <AutopilotQuotaNotice item={notice} />
    </QueryClientProvider>,
  );
}

const button = (name: string) => screen.findByRole("button", { name });

beforeEach(() => {
  vi.resetAllMocks();
  setBilling(true);
  apiMock.getAutopilotQuotaUsage.mockResolvedValue(usage(10, 10));
  apiMock.getWorkspaceSubscriptionSummary.mockResolvedValue(summary());
  apiMock.getAutopilot.mockResolvedValue({
    autopilot: { id: "ap-1", title: "Daily digest", status: "active", can_write: true },
    triggers: [],
    collaborators: [],
  });
  apiMock.listAutopilotRuns.mockResolvedValue({ runs: [], total: 0 });
  apiMock.triggerAutopilot.mockResolvedValue({ id: "run-1", status: "running" });
});

describe("while the allowance is used up", () => {
  it("names the autopilot, the limit, the reset, and that manual runs still work", async () => {
    renderNotice();

    expect(await screen.findByText(/All 10 autopilot runs for this month are used/)).toBeVisible();
    expect(screen.getByRole("heading", { name: "Autopilot run limit reached" })).toBeVisible();
    expect(screen.getByText(/Daily digest/)).toBeVisible();
    expect(screen.getByText("You can still run autopilots manually.")).toBeVisible();
  });

  it.each([
    ["a Free manager", summary({ checkout: true }), "Upgrade to Pro", "&upgrade=pro"],
    [
      "a manager whose trial ran out of runs",
      summary({ plan: "business", checkout: true, trial: { state: "active", endsAt: RESET } }),
      "Subscribe to Business",
      "&upgrade=business",
    ],
  ])("takes %s straight to checkout", async (_name, value, label, upgrade) => {
    apiMock.getWorkspaceSubscriptionSummary.mockResolvedValue(value);
    renderNotice();

    await userEvent.click(await button(label));
    expect(push).toHaveBeenCalledWith(
      `/acme/settings?tab=billing&from=autopilot_limit${upgrade}`,
    );
  });

  it("buys more runs in place for a Pro manager, with Business as the other way", async () => {
    apiMock.getWorkspaceSubscriptionSummary.mockResolvedValue(
      summary({ plan: "pro", portal: true, changePlan: true, purchaseAutopilotRuns: true }),
    );
    renderNotice();

    await userEvent.click(await button("Buy more runs"));
    expect(screen.getByRole("dialog", { name: "Buy runs from autopilot_limit" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Upgrade to Business", hidden: true })).toBeInTheDocument();
  });

  it("tells a member the admins know, without a button", async () => {
    renderNotice();

    expect(await screen.findByText("Workspace admins have been notified.")).toBeVisible();
    expect(screen.queryByRole("button")).toBeNull();
  });
});

describe("starting the trial", () => {
  it("turns into the recovered state in place and runs the missed autopilot", async () => {
    apiMock.getWorkspaceSubscriptionSummary.mockResolvedValue(canTry());
    apiMock.startWorkspaceTrial.mockImplementation(async () => {
      // The usage read may keep the old limit for a while; the summary does not.
      const started = summary({
        plan: "business",
        runLimit: 50,
        checkout: true,
        trial: { state: "active", endsAt: at(336 * HOUR) },
      });
      apiMock.getWorkspaceSubscriptionSummary.mockResolvedValue(started);
      return started;
    });
    renderNotice(item({ rejection_id: "rejection-1" }));

    await userEvent.click(await button("Try Business free for 14 days"));

    expect(await screen.findByRole("heading", { name: "Autopilots are running again" })).toBeVisible();
    expect(screen.getByText(/Your Business trial has started/)).toBeVisible();
    expect(apiMock.startWorkspaceTrial).toHaveBeenCalledTimes(1);

    await userEvent.click(await button("Run it now"));
    expect(apiMock.triggerAutopilot).toHaveBeenCalledWith("ap-1", "missed-run:rejection-1");
  });

  it("stays recovered when the notice is opened again before the usage catches up", async () => {
    const client = newClient();
    apiMock.getWorkspaceSubscriptionSummary.mockResolvedValue(
      summary({
        plan: "business",
        runLimit: 50,
        checkout: true,
        trial: { state: "active", endsAt: at(336 * HOUR) },
      }),
    );
    const first = renderNotice(item(), client);
    expect(await screen.findByRole("heading", { name: "Autopilots are running again" })).toBeVisible();
    first.unmount();
    renderNotice(item(), client);

    expect(await screen.findByRole("heading", { name: "Autopilots are running again" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Subscribe to Business" })).toBeNull();
  });

  it("stops offering a trial Cloud refused", async () => {
    apiMock.getWorkspaceSubscriptionSummary.mockResolvedValue(canTry());
    apiMock.startWorkspaceTrial.mockRejectedValue(
      new ApiError("conflict", 409, "Conflict", { code: "trial_unavailable" }),
    );
    renderNotice();

    await userEvent.click(await button("Try Business free for 14 days"));

    expect(await button("View plans")).toBeVisible();
    expect(screen.queryByRole("button", { name: /Try Business/ })).toBeNull();
  });

  it("lets a failed start be tried again", async () => {
    apiMock.getWorkspaceSubscriptionSummary.mockResolvedValue(canTry());
    apiMock.startWorkspaceTrial.mockRejectedValue(new Error("offline"));
    renderNotice();

    await userEvent.click(await button("Try Business free for 14 days"));

    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Try Business free for 14 days" })).toBeEnabled(),
    );
  });
});

describe("a window opened before billing was turned on", () => {
  beforeEach(() => setBilling(false));

  it("confirms the switch and offers the way out", async () => {
    apiMock.getConfig.mockResolvedValue({
      feature_flags: { [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true },
    });
    apiMock.getWorkspaceSubscriptionSummary.mockResolvedValue(summary({ checkout: true }));
    renderNotice();

    expect(await button("Upgrade to Pro")).toBeVisible();
  });

  it("offers a retry when the switch cannot be read", async () => {
    apiMock.getConfig.mockRejectedValueOnce(new Error("offline"));
    renderNotice();
    const retry = await button("Retry");

    apiMock.getConfig.mockResolvedValue({
      feature_flags: { [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true },
    });
    apiMock.getWorkspaceSubscriptionSummary.mockResolvedValue(summary({ checkout: true }));
    await userEvent.click(retry);

    expect(await button("Upgrade to Pro")).toBeVisible();
  });

  it("only states the reset where no plans are sold", async () => {
    apiMock.getConfig.mockResolvedValue({
      feature_flags: { [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: false },
    });
    renderNotice();

    expect(await screen.findByText(/have stopped until/)).toBeVisible();
    await waitFor(() => expect(apiMock.getConfig).toHaveBeenCalled());
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.queryByText("Workspace admins have been notified.")).toBeNull();
  });
});

describe("once runs are admitted again", () => {
  beforeEach(() => apiMock.getAutopilotQuotaUsage.mockResolvedValue(usage(10, 50)));

  it("leads a webhook's missed run to the autopilot, which holds the event", async () => {
    renderNotice(item({ source: "webhook" }));

    expect(await screen.findByRole("link", { name: "View autopilot" })).toHaveAttribute(
      "href",
      "/acme/autopilots/ap-1",
    );
    expect(screen.queryByRole("button", { name: "Run it now" })).toBeNull();
  });

  it("does not offer a missed run that has run since", async () => {
    apiMock.listAutopilotRuns.mockResolvedValue({
      runs: [{ id: "run-2", status: "completed", triggered_at: at(-HOUR / 2) }],
      total: 1,
    });
    renderNotice();

    expect(await screen.findByText("Has run again since")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Run it now" })).toBeNull();
  });

  it("does not offer it again after the issue it created was deleted", async () => {
    // Deleting the issue fails the run and clears what it linked to.
    apiMock.listAutopilotRuns.mockResolvedValue({
      runs: [
        {
          id: "run-2",
          source: "manual",
          status: "failed",
          failure_reason: "linked issue was deleted",
          issue_id: null,
          task_id: null,
          triggered_at: at(-HOUR / 2),
        },
      ],
      total: 1,
    });
    renderNotice();

    expect(await screen.findByText("Has run again since")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Run it now" })).toBeNull();
  });

  it.each([
    ["were refused", { status: "skipped" }],
    ["failed to start", { status: "failed", reason_code: "internal_error", issue_id: null, task_id: null }],
  ])("still offers it when later runs %s too", async (_name, run) => {
    apiMock.listAutopilotRuns.mockResolvedValue({
      runs: [{ id: "run-2", triggered_at: at(-HOUR / 2), ...run }],
      total: 1,
    });
    renderNotice();

    expect(await button("Run it now")).toBeVisible();
  });

  it("drops the missed run once the month it belonged to is over", async () => {
    renderNotice(item({ reset_at: at(-HOUR) }));

    expect(await screen.findByRole("heading", { name: "Autopilots are running again" })).toBeVisible();
    expect(apiMock.getAutopilot).not.toHaveBeenCalled();
    expect(screen.queryByText("Daily digest")).toBeNull();
  });

  const started = () => ({ id: "run-1", source: "manual", status: "running", triggered_at: at(0) });

  it("does not offer the run again when its history cannot be read afterwards", async () => {
    apiMock.triggerAutopilot.mockResolvedValue(started());
    renderNotice();
    const run = await button("Run it now");
    apiMock.listAutopilotRuns.mockRejectedValue(new Error("offline"));
    await userEvent.click(run);

    expect(await screen.findByText("Has run again since")).toBeVisible();
    await waitFor(() => expect(apiMock.listAutopilotRuns).toHaveBeenCalledTimes(2));
    expect(screen.queryByRole("button", { name: "Run it now" })).toBeNull();
    expect(apiMock.triggerAutopilot).toHaveBeenCalledTimes(1);
  });

  it("leads to the autopilot when the history was never read", async () => {
    apiMock.listAutopilotRuns.mockRejectedValue(new Error("offline"));
    renderNotice();

    expect(await screen.findByRole("link", { name: "View autopilot" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Run it now" })).toBeNull();
  });

  it("asks for the same run whoever was notified, and however often it was tried", async () => {
    // The key is the refusal's, so neither a lost answer, a refused attempt nor
    // someone else's failed run in the history makes it a different request.
    const refused = { ...started(), id: "run-9", status: "skipped", issue_id: null, task_id: null };
    apiMock.triggerAutopilot
      .mockRejectedValueOnce(new Error("offline"))
      .mockImplementationOnce(async () => {
        apiMock.listAutopilotRuns.mockResolvedValue({ runs: [refused], total: 1 });
        return refused;
      })
      .mockResolvedValue(started());
    const press = async (calls: number) => {
      await waitFor(() => expect(screen.getByRole("button", { name: "Run it now" })).toBeEnabled());
      await userEvent.click(screen.getByRole("button", { name: "Run it now" }));
      await waitFor(() => expect(apiMock.triggerAutopilot).toHaveBeenCalledTimes(calls));
    };
    const admin = renderNotice(item({ rejection_id: "rejection-1" }));
    await press(1);
    await press(2);
    admin.unmount();
    renderNotice({ ...item({ rejection_id: "rejection-1" }), id: "inbox-2", recipient_id: "member-2" });
    await press(3);

    expect(apiMock.triggerAutopilot.mock.calls.map(([, key]) => key)).toEqual(
      Array(3).fill("missed-run:rejection-1"),
    );
  });

  it("shares the key of a notice sent before refusals had an ID", async () => {
    const notice = item();
    const admin = renderNotice(notice);
    await userEvent.click(await button("Run it now"));
    admin.unmount();
    renderNotice({ ...notice, id: "inbox-2", recipient_id: "member-2" });
    await userEvent.click(await button("Run it now"));

    expect(apiMock.triggerAutopilot.mock.calls.map(([, key]) => key)).toEqual(
      Array(2).fill(`missed-run:${notice.created_at}`),
    );
  });
});

describe("after a first payment that keeps the limit", () => {
  const paidAt = at(-60_000);
  const paid = () => ({
    ...summary({ plan: "business", runLimit: 50, portal: true, changePlan: true, purchaseAutopilotRuns: true }),
    autopilotPeriodStart: paidAt,
  });
  const usageReads = () => apiMock.getAutopilotQuotaUsage.mock.calls.length;
  const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    apiMock.getWorkspaceSubscriptionSummary.mockResolvedValue(paid());
  });
  afterEach(() => vi.useRealTimers());

  it("reads the usage again instead of selling more runs, until the new count arrives", async () => {
    apiMock.getAutopilotQuotaUsage.mockResolvedValue(usage(50, 50));
    renderNotice();

    expect(await screen.findByRole("heading", { name: "Autopilots are running again" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Buy more runs" })).toBeNull();

    const before = usageReads();
    await pass(15_500);
    expect(usageReads()).toBeGreaterThan(before);

    apiMock.getAutopilotQuotaUsage.mockResolvedValue({ ...usage(0, 50), period_start: paidAt });
    await pass(15_500);
    const settled = usageReads();
    await pass(60_000);
    expect(usageReads()).toBe(settled);
    expect(screen.getByRole("heading", { name: "Autopilots are running again" })).toBeVisible();
  });

  it("sells more runs once the new count is used up too", async () => {
    apiMock.getAutopilotQuotaUsage.mockResolvedValue({ ...usage(50, 50), period_start: paidAt });
    renderNotice();

    expect(await button("Buy more runs")).toBeVisible();
    const before = usageReads();
    await pass(60_000);
    expect(usageReads()).toBe(before);
  });
});

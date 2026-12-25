import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { WorkspaceTrialView } from "@multica/core/billing";
import { launchOfferNoticeKey, useTrialNoticeStore } from "@multica/core/billing";
import { useModalStore } from "@multica/core/modals";
import { SETUP_DIALOG, useSessionPromptStore } from "@multica/core/session-prompt";
import { ApiError } from "@multica/core/api";
import type {
  AutopilotQuotaUsage,
  WorkspaceLaunchDiscount,
} from "@multica/core/types";
import { renderWithI18n } from "../test/i18n";
import { WorkspaceTrialNotices } from "./trial-notices";

const DAY = 24 * 60 * 60 * 1000;
// Ended trials in these tests ended two days ago, so they have settled.
const ENDS_AT = Date.now() - 2 * DAY;

const h = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const { create } = require("zustand") as typeof import("zustand");
  return {
    trial: { kind: "none" } as WorkspaceTrialView,
    workspace: { id: "ws-1", name: "Acme Labs" } as { id: string; name: string; feature_flags?: Record<string, boolean> },
    guided: undefined as { status: string; chat_session_id: string } | null | undefined,
    turnRunning: false,
    userId: "u1" as string | null,
    role: "owner" as "owner" | "admin" | "member" | null,
    features: { private_projects: "available" } as Record<string, string>,
    usage: null as AutopilotQuotaUsage | null,
    /** The feature read failed after its retries. */
    featuresFailed: false,
    /** A failed feature read is being retried. */
    featuresRetrying: false,
    /** When the mocked feature and usage answers were received. */
    dataUpdatedAt: Date.now(),
    /** The billing_workspace_subscriptions flag. */
    flag: true,
    /** The summary's start-trial action. */
    startTrial: false,
    humanMembers: undefined as number | undefined,
    prices: null as Record<string, unknown> | null,
    launchDiscount: null as WorkspaceLaunchDiscount | null,
    /** The member and storage limit actions; undefined means not answered. */
    limitAction: "observe" as "off" | "observe" | "enforce" | undefined,
    startWorkspaceTrial: vi.fn(),
    claimFirstResultNotice: vi.fn(),
    captureLaunchOfferAction: vi.fn(),
    push: vi.fn(),
    pathname: "/acme/issues",
    search: "",
    toast: vi.fn(),
    toastSuccess: vi.fn(),
    toastError: vi.fn(),
    chat: create<{ isOpen: boolean; floatingChatEnabled: boolean }>(() => ({
      isOpen: false,
      floatingChatEnabled: true,
    })),
  };
});

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: { claimFirstResultNotice: h.claimFirstResultNotice },
}));

vi.mock("@multica/core/billing", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/billing")>("@multica/core/billing");
  return {
    ...actual,
    useWorkspaceTrial: () => h.trial,
    useStartWorkspaceTrial: () => ({ mutateAsync: h.startWorkspaceTrial, isPending: false }),
    captureLaunchOfferAction: (...args: unknown[]) => h.captureLaunchOfferAction(...args),
  };
});
vi.mock("@multica/core/config", () => ({ useFeatureEnabled: () => h.flag }));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => h.workspace,
  useWorkspacePaths: () => ({ settings: () => "/acme/settings", chat: () => "/acme/chat" }),
}));
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ userId: h.userId, role: h.role, member: null, isLoading: false }),
}));
vi.mock("@multica/core/chat", () => ({ useChatStore: h.chat }));
vi.mock("@tanstack/react-query", async () => {
  const actual = await vi.importActual<typeof import("@tanstack/react-query")>("@tanstack/react-query");
  return {
    ...actual,
    useQuery: (options: { queryKey: readonly unknown[] }) => {
      const key = options.queryKey;
      if (key[key.length - 1] === "guided") return { data: h.guided, isPending: h.guided === undefined };
      if (key.includes("pending-task")) {
        return { data: h.turnRunning ? { task_id: "t1" } : {}, isPending: false, isEnabled: true };
      }
      if (key[0] === "workspace-features") {
        if (h.featuresFailed) {
          return { data: undefined, isPending: false, isError: true, isFetching: h.featuresRetrying, dataUpdatedAt: 0 };
        }
        return { data: { features: h.features }, isPending: false, dataUpdatedAt: h.dataUpdatedAt };
      }
      if (key[0] === "workspace-storage-usage" || key[key.length - 1] === "limit") {
        return h.limitAction
          ? { data: { action: h.limitAction }, isPending: false }
          : { data: undefined, isPending: true };
      }
      if (key[key.length - 1] === "usage") {
        return { data: h.usage, isPending: false, dataUpdatedAt: h.dataUpdatedAt };
      }
      if (key[0] === "workspace-subscriptions" && key[2] === "summary") {
        return {
          data: {
            availableActions: { startTrial: h.startTrial },
            ...(h.humanMembers !== undefined ? { humanMembers: h.humanMembers } : {}),
          },
          isPending: false,
        };
      }
      if (key[0] === "workspace-subscriptions" && key[2] === "prices") {
        return {
          data: { launchDiscount: h.launchDiscount, ...(h.prices ?? {}) },
          isPending: false,
        };
      }
      return { data: undefined, isPending: true };
    },
  };
});
vi.mock("sonner", () => ({
  toast: Object.assign((...args: unknown[]) => h.toast(...args), {
    success: (...args: unknown[]) => h.toastSuccess(...args),
    error: (...args: unknown[]) => h.toastError(...args),
  }),
}));
vi.mock("../navigation", () => ({
  useNavigation: () => ({
    pathname: h.pathname,
    searchParams: new URLSearchParams(h.search),
    push: h.push,
  }),
}));

function active(overrides: Partial<Extract<WorkspaceTrialView, { kind: "active" }>> = {}): WorkspaceTrialView {
  return {
    kind: "active",
    plan: "business",
    startedAt: ENDS_AT - 14 * DAY,
    endsAt: ENDS_AT,
    daysLeft: 9,
    day: 6,
    totalDays: 14,
    warning: false,
    reminder: null,
    ...overrides,
  };
}

const ended: WorkspaceTrialView = {
  kind: "ended",
  plan: "business",
  endsAt: ENDS_AT,
  recent: true,
  confirmed: true,
  settledAt: ENDS_AT + 70_000,
  settled: true,
};

beforeEach(() => {
  h.trial = { kind: "none" };
  h.workspace = { id: "ws-1", name: "Acme Labs" };
  h.userId = "u1";
  h.role = "owner";
  h.features = { private_projects: "available" };
  h.usage = null;
  h.dataUpdatedAt = Date.now();
  h.featuresFailed = false;
  h.featuresRetrying = false;
  h.flag = true;
  h.startTrial = false;
  h.humanMembers = undefined;
  h.prices = null;
  h.launchDiscount = null;
  h.limitAction = "observe";
  h.startWorkspaceTrial.mockReset();
  h.captureLaunchOfferAction.mockReset();
  h.push.mockReset();
  h.pathname = "/acme/issues";
  h.search = "";
  h.toast.mockReset();
  h.toastSuccess.mockReset();
  h.toastError.mockReset();
  h.chat.setState({ isOpen: false, floatingChatEnabled: true });
  useTrialNoticeStore.setState({ seen: [] });
  useModalStore.setState({ modal: null, data: null });
  useSessionPromptStore.setState({
    corner: null,
    prompted: false,
    surveyPending: false,
    activeDialogs: [],
  });
});

describe("WorkspaceTrialNotices", () => {
  it("preserves the owner's end notice until membership is known", () => {
    h.role = null;
    h.trial = ended;
    const { rerender } = renderWithI18n(<WorkspaceTrialNotices />);
    h.role = "owner";
    rerender(<WorkspaceTrialNotices />);
    expect.soft(h.toast).not.toHaveBeenCalled();
    expect(screen.queryByRole("dialog")).toBeInTheDocument();
  });

  it("shows nothing outside a trial or between reminders", () => {
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();

    h.trial = active();
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("reminds owners and admins once per milestone", () => {
    h.trial = active({ daysLeft: 3, warning: true, reminder: 3 });
    const { unmount } = renderWithI18n(<WorkspaceTrialNotices />);

    expect(screen.getByRole("status")).toHaveTextContent("3 days left in your Business trial.");
    fireEvent.click(screen.getByRole("button", { name: "Later" }));
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    unmount();

    // Seen on this device: a remount stays quiet until the next milestone.
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("opens Billing from the reminder", () => {
    h.trial = active({ daysLeft: 7, reminder: 7 });
    renderWithI18n(<WorkspaceTrialNotices />);

    expect(screen.getByRole("status")).toHaveTextContent(
      "Your Business trial is halfway through: 7 days left.",
    );
    fireEvent.click(screen.getByRole("button", { name: "Choose a plan" }));
    expect(h.push).toHaveBeenCalledWith("/acme/settings?tab=billing");
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("does not remind members", () => {
    h.role = "member";
    h.trial = active({ daysLeft: 1, warning: true, reminder: 1 });
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("welcomes everyone on the first day, once", () => {
    h.role = "member";
    h.trial = active({ daysLeft: 14, day: 1 });
    const { unmount } = renderWithI18n(<WorkspaceTrialNotices />);

    expect(
      screen.getByRole("heading", { name: "Welcome! This workspace has a free 14-day Business trial" }),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(screen.queryByRole("heading")).not.toBeInTheDocument();
    expect(useSessionPromptStore.getState().corner).toBeNull();
    unmount();

    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("heading")).not.toBeInTheDocument();
  });

  it("steps aside on Billing, where it would cover the plan buttons, and returns afterwards", () => {
    const welcome = { name: "Welcome! This workspace has a free 14-day Business trial" };
    h.trial = active({ daysLeft: 14, day: 1 });
    h.pathname = "/acme/settings";
    h.search = "tab=billing";
    const { rerender } = renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("heading", welcome)).not.toBeInTheDocument();
    // It keeps its place, so the What's new deck does not move in instead.
    expect(useSessionPromptStore.getState().canClaimCorner("whats-new")).toBe(false);

    h.search = "tab=members";
    rerender(<WorkspaceTrialNotices />);
    expect(screen.getByRole("heading", welcome)).toBeInTheDocument();
  });

  it("leaves the corner to a card already showing there", () => {
    useSessionPromptStore.setState({ corner: "whats-new" });
    h.trial = active({ daysLeft: 14, day: 1 });
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("heading")).not.toBeInTheDocument();
  });

  it("shows the welcome once another corner card closes", () => {
    useSessionPromptStore.setState({ corner: "whats-new" });
    h.trial = active({ daysLeft: 14, day: 1 });
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("heading")).not.toBeInTheDocument();

    act(() => useSessionPromptStore.getState().releaseCorner("whats-new"));
    expect(
      screen.getByRole("heading", { name: "Welcome! This workspace has a free 14-day Business trial" }),
    ).toBeInTheDocument();
    expect(useSessionPromptStore.getState().corner).toBe("trial");
  });

  it("waits for the end to settle before telling a manager what changed", () => {
    h.trial = { ...ended, settled: false } as WorkspaceTrialView;
    h.features = { private_projects: "locked" };
    const { unmount } = renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    unmount();

    // Settled, but the cached answers predate it: wait for fresh ones.
    h.trial = ended;
    h.dataUpdatedAt = ENDS_AT;
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(useTrialNoticeStore.getState().seen).toEqual([]);
  });

  it("tells a manager what changed, listing only restrictions in force", () => {
    h.trial = ended;
    h.features = { private_projects: "locked" };
    h.usage = {
      action: "enforce",
      used: 1284,
      reserved: 0,
      total: 1284,
      limit: 200,
      reached: false,
      period_start: null,
      period_end: null,
      reset_at: null,
      blocked_counts: null,
    };
    renderWithI18n(<WorkspaceTrialNotices />);

    const dialog = screen.getByRole("dialog", { name: "Your Business trial has ended" });
    expect(dialog).toHaveTextContent("Acme Labs is now on Free. Nothing was deleted.");
    expect(dialog).toHaveTextContent("Members, projects, and settings you already have stay as they are.");
    expect(dialog).toHaveTextContent("Private projects stay private.");
    expect(dialog).toHaveTextContent("Autopilots get 200 runs a month; 1,284 used this month.");

    fireEvent.click(screen.getByRole("button", { name: "Continue on Free" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("opens on Cloud's confirmation even when a detail read failed", () => {
    h.trial = ended;
    h.featuresFailed = true;
    h.usage = {
      action: "enforce",
      used: 12,
      reserved: 0,
      total: 12,
      limit: 200,
      reached: false,
      period_start: null,
      period_end: null,
      reset_at: null,
      blocked_counts: null,
    };
    renderWithI18n(<WorkspaceTrialNotices />);

    const dialog = screen.getByRole("dialog", { name: "Your Business trial has ended" });
    expect(dialog).toHaveTextContent("Autopilots get 200 runs a month; 12 used this month.");
    expect(dialog).not.toHaveTextContent("Private projects");
  });

  it("stays open while a failed detail read is retried", () => {
    h.trial = ended;
    h.featuresFailed = true;
    const { rerender } = renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.getByRole("dialog")).toBeInTheDocument();

    h.featuresRetrying = true;
    rerender(<WorkspaceTrialNotices />);
    expect(screen.getByRole("dialog")).toBeInTheDocument();

    h.featuresFailed = false;
    h.features = { private_projects: "locked" };
    rerender(<WorkspaceTrialNotices />);
    expect(screen.getByRole("dialog")).toHaveTextContent("Private projects stay private.");
  });

  it("claims no restriction while limits are only observed", () => {
    h.trial = ended;
    h.usage = {
      action: "observe",
      used: 10,
      reserved: 0,
      total: 10,
      limit: 200,
      reached: false,
      period_start: null,
      period_end: null,
      reset_at: null,
      blocked_counts: null,
    };
    renderWithI18n(<WorkspaceTrialNotices />);

    const dialog = screen.getByRole("dialog");
    expect(dialog).not.toHaveTextContent("Private projects");
    expect(dialog).not.toHaveTextContent("Automations");
  });

  it("tells members once with a toast", () => {
    h.role = "member";
    h.trial = ended;
    const { unmount } = renderWithI18n(<WorkspaceTrialNotices />);
    expect(h.toast).toHaveBeenCalledTimes(1);
    expect(h.toast).toHaveBeenCalledWith("This workspace is now on Free", {
      description: "Existing settings keep working. Ask a workspace admin if you need more.",
    });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    unmount();

    act(() => {
      renderWithI18n(<WorkspaceTrialNotices />);
    });
    expect(h.toast).toHaveBeenCalledTimes(1);
  });

  it("tells a member about each workspace that ended, across a workspace switch", () => {
    h.role = "member";
    h.trial = ended;
    const { rerender } = renderWithI18n(<WorkspaceTrialNotices />);
    expect(h.toast).toHaveBeenCalledTimes(1);

    h.workspace = { id: "ws-2", name: "Pixel Forge" };
    rerender(<WorkspaceTrialNotices />);
    expect(h.toast).toHaveBeenCalledTimes(2);
  });

  it("announces nothing while only this clock says the trial ended", () => {
    h.trial = { ...ended, confirmed: false } as WorkspaceTrialView;
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    h.role = "member";
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(h.toast).not.toHaveBeenCalled();
    expect(useTrialNoticeStore.getState().seen).toEqual([]);
  });

  it("stays quiet once the week after the end has passed", () => {
    h.trial = { ...ended, recent: false } as WorkspaceTrialView;
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(h.toast).not.toHaveBeenCalled();
  });

  it("remounts the ended dialog on workspace switch so unsettled detail reads are waited on", () => {
    h.trial = ended;
    const { rerender } = renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.getByRole("dialog")).toHaveTextContent("Acme Labs is now on Free.");

    // Switch to another ended workspace whose detail queries have not settled yet.
    h.workspace = { id: "ws-2", name: "Pixel Forge" };
    h.dataUpdatedAt = ENDS_AT;
    rerender(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    h.dataUpdatedAt = Date.now();
    rerender(<WorkspaceTrialNotices />);
    expect(screen.getByRole("dialog")).toHaveTextContent("Pixel Forge is now on Free.");
  });

  it("recommends Scale in the trial-ended dialog when cheaper than Business and routes to Scale yearly checkout", () => {
    h.trial = ended;
    h.humanMembers = 10;
    h.prices = {
      pro: {
        month: { currency: "usd", unitAmount: 1500, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 14400, interval: "year", intervalCount: 1 },
      },
      business: {
        month: { currency: "usd", unitAmount: 3000, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 28800, interval: "year", intervalCount: 1 },
      },
      scale: {
        month: { currency: "usd", unitAmount: 18000, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 144000, interval: "year", intervalCount: 1 },
      },
    };
    renderWithI18n(<WorkspaceTrialNotices />);

    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveTextContent("Recommended for 10 members: Scale · $120.00 / month, billed yearly");
    expect(dialog).toHaveTextContent("$240.00 / month, billed yearly");
    fireEvent.click(screen.getByRole("button", { name: "Upgrade to Scale" }));
    expect(h.push).toHaveBeenCalledWith("/acme/settings?tab=billing&upgrade=scale&interval=year");
  });

  it("shows team totals and keeps Business recommended when Business is cheaper than Scale", () => {
    h.trial = ended;
    h.humanMembers = 3;
    h.prices = {
      pro: {
        month: { currency: "usd", unitAmount: 1500, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 14400, interval: "year", intervalCount: 1 },
      },
      business: {
        month: { currency: "usd", unitAmount: 3000, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 28800, interval: "year", intervalCount: 1 },
      },
      scale: {
        month: { currency: "usd", unitAmount: 18000, interval: "month", intervalCount: 1 },
        year: { currency: "usd", unitAmount: 144000, interval: "year", intervalCount: 1 },
      },
    };
    renderWithI18n(<WorkspaceTrialNotices />);

    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveTextContent("For 3 members: Business $72.00 / month, billed yearly · Pro $36.00 / month, billed yearly · Scale $120.00 / month, billed yearly");
    fireEvent.click(screen.getByRole("button", { name: "Upgrade to Business" }));
    expect(h.push).toHaveBeenCalledWith("/acme/settings?tab=billing&interval=year");
  });
});

describe("LaunchOfferDialog", () => {
  const discount: WorkspaceLaunchDiscount = {
    interval: "year",
    percentOff: 20,
    duration: "once",
    durationInMonths: null,
    endsAt: new Date(Date.now() + 60 * DAY).toISOString(),
  };

  const observedUsage: AutopilotQuotaUsage = {
    action: "observe",
    used: 0,
    reserved: 0,
    total: 0,
    limit: 200,
    reached: false,
    period_start: null,
    period_end: null,
    reset_at: null,
    blocked_counts: null,
  };

  beforeEach(() => {
    h.startTrial = true;
    h.usage = observedUsage;
  });

  it("offers an owner the trial, the unchanged limits and the launch discount once", () => {
    h.launchDiscount = discount;
    const { unmount } = renderWithI18n(<WorkspaceTrialNotices />);

    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveTextContent("Introducing Multica plans");
    expect(dialog).toHaveTextContent("Your workspace is on Free — agents and runtimes stay unlimited.");
    expect(dialog).toHaveTextContent("Free · Pro · Business");
    expect(dialog).toHaveTextContent("Try Business free for 14 days");
    expect(dialog).toHaveAccessibleDescription(
      "No card needed. Includes private projects and member-level access.",
    );
    expect(dialog).toHaveTextContent("No limits enforced yet");
    expect(dialog).toHaveTextContent("20% off the first year");
    // Workspace-scoped: does not spend the account-level survey/star prompt budget.
    expect(useSessionPromptStore.getState().prompted).toBe(false);

    fireEvent.click(screen.getByRole("button", { name: "Later" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(h.captureLaunchOfferAction).toHaveBeenCalledWith(
      expect.objectContaining({ action: "shown", workspaceId: "ws-1" }),
    );
    expect(h.captureLaunchOfferAction).toHaveBeenCalledWith(
      expect.objectContaining({ action: "dismiss", workspaceId: "ws-1" }),
    );
    unmount();

    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("says Free's limits apply once one of them blocks", () => {
    h.usage = { ...observedUsage, action: "enforce" };
    renderWithI18n(<WorkspaceTrialNotices />);

    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveTextContent("Free limits apply");
    expect(dialog).not.toHaveTextContent("No limits enforced yet");
  });

  it("promises nothing about the limits until every one has answered", () => {
    h.limitAction = undefined;
    renderWithI18n(<WorkspaceTrialNotices />);

    const dialog = screen.getByRole("dialog");
    expect(dialog).not.toHaveTextContent("No limits enforced yet");
    expect(dialog).not.toHaveTextContent("Free limits apply");
  });

  it("leaves the discount out when there is none or it has ended", () => {
    h.launchDiscount = { ...discount, endsAt: new Date(Date.now() - DAY).toISOString() };
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.getByRole("dialog")).not.toHaveTextContent("off the first year");
  });

  it("is for owners and admins of a workspace Cloud lets start a trial", () => {
    h.role = "member";
    const { unmount } = renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    unmount();

    h.role = "admin";
    h.startTrial = false;
    const second = renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    second.unmount();

    // A workspace in or after a trial has its own notices instead.
    h.startTrial = true;
    h.trial = active();
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("shows nothing while workspace subscriptions are off", () => {
    h.flag = false;
    h.launchDiscount = discount;
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(useSessionPromptStore.getState().prompted).toBe(false);
  });

  it("offers each eligible workspace independently across workspace switches in the same session", () => {
    const { rerender } = renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.getByRole("dialog")).toHaveTextContent("Introducing Multica plans");

    fireEvent.click(screen.getByRole("button", { name: "Later" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    // Switching to another eligible workspace in the same SPA / desktop session shows its offer.
    h.workspace = { id: "ws-2", name: "Pixel Forge" };
    rerender(<WorkspaceTrialNotices />);
    expect(screen.getByRole("dialog")).toHaveTextContent("Introducing Multica plans");
    expect(h.captureLaunchOfferAction).toHaveBeenCalledWith(
      expect.objectContaining({ action: "shown", workspaceId: "ws-2" }),
    );

    // Switching back to ws-1 stays quiet.
    h.workspace = { id: "ws-1", name: "Acme Labs" };
    rerender(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("is not blocked by account-level prompts having shown earlier this session", () => {
    useSessionPromptStore.setState({ prompted: true });
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.getByRole("dialog")).toHaveTextContent("Introducing Multica plans");
  });

  it("waits while the source survey or another app modal is active, then opens cleanly", () => {
    useSessionPromptStore.setState({ surveyPending: true });
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    act(() => {
      useModalStore.getState().open("create-issue");
      useSessionPromptStore.setState({ surveyPending: false });
    });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    act(() => useModalStore.getState().close());
    expect(screen.getByRole("dialog")).toHaveTextContent("Introducing Multica plans");
  });

  it("scopes dismissals per user while respecting legacy unscoped dismissals", () => {
    const { rerender } = renderWithI18n(<WorkspaceTrialNotices />);
    fireEvent.click(screen.getByRole("button", { name: "Later" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    // Another user signing in on the same device still sees the offer for ws-1.
    h.userId = "u2";
    rerender(<WorkspaceTrialNotices />);
    expect(screen.getByRole("dialog")).toHaveTextContent("Introducing Multica plans");

    // Pre-user-scoping legacy keys remain honored so existing users are not re-prompted.
    useTrialNoticeStore.setState({ seen: [launchOfferNoticeKey("ws-3")] });
    h.workspace = { id: "ws-3", name: "Legacy Co" };
    rerender(<WorkspaceTrialNotices />);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("starts the trial and closes", async () => {
    h.startWorkspaceTrial.mockResolvedValue({});
    renderWithI18n(<WorkspaceTrialNotices />);

    fireEvent.click(screen.getByRole("button", { name: "Start Business trial" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(h.startWorkspaceTrial).toHaveBeenCalledTimes(1);
    expect(h.captureLaunchOfferAction).toHaveBeenCalledWith(
      expect.objectContaining({ action: "start_trial", workspaceId: "ws-1" }),
    );
    expect(h.toastSuccess).toHaveBeenCalledWith("Your 14-day Business trial has started");
  });

  it("closes when Cloud says the offer is out of date, and stays open to retry other failures", async () => {
    h.startWorkspaceTrial.mockRejectedValueOnce(new Error("network"));
    renderWithI18n(<WorkspaceTrialNotices />);

    fireEvent.click(screen.getByRole("button", { name: "Start Business trial" }));
    await waitFor(() => expect(h.toastError).toHaveBeenCalledWith("Couldn't start the trial. Try again."));
    expect(screen.getByRole("dialog")).toBeInTheDocument();

    h.startWorkspaceTrial.mockRejectedValueOnce(
      new ApiError("conflict", 409, "Conflict", { code: "trial_unavailable" }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Start Business trial" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(h.toast).toHaveBeenCalledWith("This workspace can't start a trial", expect.anything());
  });

  it("opens Billing from View plans", () => {
    renderWithI18n(<WorkspaceTrialNotices />);
    fireEvent.click(screen.getByRole("button", { name: "View plans" }));
    expect(h.push).toHaveBeenCalledWith("/acme/settings?tab=billing&from=launch_offer");
    expect(h.captureLaunchOfferAction).toHaveBeenCalledWith(
      expect.objectContaining({ action: "view_plans", workspaceId: "ws-1" }),
    );
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});

describe("after the first result (MUL-11767)", () => {
  const readReply = async () => {
    await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
  };
  const prices = {
    pro: { month: null, year: null },
    business: { month: null, year: null },
    scale: null,
  };
  beforeEach(() => {
    vi.useFakeTimers();
    h.claimFirstResultNotice.mockReset().mockResolvedValueOnce(true).mockResolvedValue(false);
    useTrialNoticeStore.setState({ seen: [] });
    h.workspace = { id: "ws-1", name: "Acme Labs", feature_flags: { multica_v1: true } };
    h.trial = active({ day: 1 });
    h.role = "owner";
    h.prices = prices;
    h.launchDiscount = null;
    h.turnRunning = false;
    h.push.mockClear();
    return () => {
      vi.useRealTimers();
      h.workspace = { id: "ws-1", name: "Acme Labs" };
      h.guided = undefined;
    };
  });
  const dialog = () => document.querySelector("[data-slot=first-result]");
  const welcome = () => document.querySelector("[data-slot=trial-welcome]");

  it("stays quiet while the guided project is being worked on", () => {
    h.guided = { status: "in_progress", chat_session_id: "s1" };
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(dialog()).toBeNull();
    expect(welcome()).toBeNull();
  });

  it("waits for the closing reply and opens only on the device granted the claim", async () => {
    h.guided = { status: "completed", chat_session_id: "s1" };
    h.turnRunning = true;
    const first = renderWithI18n(<WorkspaceTrialNotices />);
    await readReply();
    expect(h.claimFirstResultNotice).not.toHaveBeenCalled();
    expect(dialog()).toBeNull();
    first.unmount();

    h.turnRunning = false;
    const second = renderWithI18n(<WorkspaceTrialNotices />);
    expect(dialog()).toBeNull();
    await readReply();
    expect(h.claimFirstResultNotice).toHaveBeenCalledWith("ws-1");
    expect(dialog()).toBeTruthy();
    expect(screen.queryByText(/launch offer/)).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Continue free trial" }));
    expect(dialog()).toBeNull();
    second.unmount();
    useTrialNoticeStore.setState({ seen: [] });
    renderWithI18n(<WorkspaceTrialNotices />);
    await readReply();
    expect(h.claimFirstResultNotice).toHaveBeenCalledTimes(2);
    expect(dialog()).toBeNull();
  });

  it("does not consume the claim in a background tab", async () => {
    h.guided = { status: "completed", chat_session_id: "s1" };
    const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
    try {
      renderWithI18n(<WorkspaceTrialNotices />);
      await readReply();
      expect(h.claimFirstResultNotice).not.toHaveBeenCalled();
      hidden.mockReturnValue(false);
      document.dispatchEvent(new Event("visibilitychange"));
      await readReply();
      expect(dialog()).toBeTruthy();
    } finally {
      hidden.mockRestore();
    }
  });

  it("stays closed if the claim fails", async () => {
    h.guided = { status: "completed", chat_session_id: "s1" };
    h.claimFirstResultNotice.mockReset().mockRejectedValue(new Error("offline"));
    renderWithI18n(<WorkspaceTrialNotices />);
    await readReply();
    expect(h.claimFirstResultNotice).toHaveBeenCalledOnce();
    expect(dialog()).toBeNull();
  });

  it("waits behind the full-window setup of another workspace", async () => {
    h.guided = { status: "completed", chat_session_id: "s1" };
    useSessionPromptStore.getState().setDialogOpen(SETUP_DIALOG, true);
    renderWithI18n(<WorkspaceTrialNotices />);
    await readReply();
    expect(h.claimFirstResultNotice).not.toHaveBeenCalled();
    expect(dialog()).toBeNull();
    act(() => useSessionPromptStore.getState().setDialogOpen(SETUP_DIALOG, false));
    await readReply();
    expect(dialog()).not.toBeNull();
  });

  it("is for owners and admins", () => {
    h.guided = { status: "completed", chat_session_id: "s1" };
    h.role = "member";
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(dialog()).toBeNull();
  });

  it("does not greet an invited member with a plan, except in the classic layout as before", () => {
    h.guided = null;
    h.role = "member";
    const v1 = renderWithI18n(<WorkspaceTrialNotices />);
    expect(welcome()).toBeNull();
    v1.unmount();
    h.workspace = { ...h.workspace, feature_flags: {} };
    renderWithI18n(<WorkspaceTrialNotices />);
    expect(welcome()).not.toBeNull();
  });
});

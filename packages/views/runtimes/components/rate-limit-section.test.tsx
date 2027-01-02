// @vitest-environment jsdom

import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Toaster } from "sonner";
import type { AgentRuntime, RuntimeRateLimitsResponse } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enRuntimes from "../../locales/en/runtimes.json";

const TEST_RESOURCES = { en: { common: enCommon, runtimes: enRuntimes } };

const getRuntimeRateLimits = vi.hoisted(() => vi.fn());
const getIssueViewPreference = vi.hoisted(() => vi.fn());
const putIssueViewPreference = vi.hoisted(() => vi.fn());
const memberState = vi.hoisted(() => ({
  role: "member" as "owner" | "admin" | "member" | "guest" | null,
}));
vi.mock("@multica/core/api", () => ({
  api: {
    getRuntimeRateLimits,
    getIssueViewPreference,
    putIssueViewPreference,
  },
}));

vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({
    userId: "user-1",
    role: memberState.role,
    member: memberState.role ? { user_id: "user-1", role: memberState.role } : null,
    isLoading: memberState.role === null,
  }),
}));

vi.mock("../../common/use-viewing-timezone", () => ({
  useViewingTimezone: () => "UTC",
}));

import { RateLimitCell, RateLimitSection } from "./rate-limit-section";

// Mon 2026-11-16 11:46 UTC: 2h46m into the 09:00-14:00 session window.
const NOW = Date.parse("2026-11-16T11:46:00Z");

const RUNTIME: AgentRuntime = {
  id: "r-1",
  workspace_id: "ws-1",
  daemon_id: null,
  name: "Claude Code",
  runtime_mode: "local",
  provider: "claude",
  launch_header: "",
  status: "online",
  device_info: "",
  metadata: {},
  owner_id: null,
  visibility: "private",
  last_seen_at: null,
  created_at: "2026-05-01T00:00:00Z",
  updated_at: "2026-05-01T00:00:00Z",
};

const SNAPSHOT: RuntimeRateLimitsResponse = {
  rate_limits: {
    plan_type: "pro",
    status: "warning",
    windows: [
      { kind: "session", used_percent: 72, window_minutes: 300, resets_at: "2026-11-16T14:00:00Z", status: "warning" },
      { kind: "weekly", used_percent: 41, window_minutes: 10080, resets_at: "2026-11-19T09:00:00Z", status: "allowed" },
    ],
    credits: { has_credits: true, unlimited: false, balance: "240" },
    observed_at: "2026-11-16T11:44:00Z",
  },
};

function Wrapper({ children }: { children: ReactNode }) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return (
    <QueryClientProvider client={client}>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        {children}
        <Toaster />
      </I18nProvider>
    </QueryClientProvider>
  );
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  memberState.role = "member";
  getRuntimeRateLimits.mockReset();
  let storedPref = {
    scope_type: "runtime_quota",
    scope_id: "user-1",
    prefs: { hidden: [], order: [], hidden_runtime_ids: [] as string[] },
    updated_at: "2026-11-16T11:00:00Z",
  };
  getIssueViewPreference.mockReset().mockImplementation(async () => storedPref);
  putIssueViewPreference.mockReset().mockImplementation(async (data: { prefs: Record<string, unknown> }) => {
    storedPref = {
      scope_type: "runtime_quota",
      scope_id: "user-1",
      prefs: { hidden: [], order: [], hidden_runtime_ids: [], ...data.prefs },
      updated_at: "2026-11-16T11:46:00Z",
    };
    return storedPref;
  });
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe("RateLimitSection", () => {
  it("shows each window's usage, pace and reset", async () => {
    getRuntimeRateLimits.mockResolvedValue(SNAPSHOT);
    render(<RateLimitSection runtime={RUNTIME} />, { wrapper: Wrapper });

    expect(await screen.findByText("5-hour session")).toBeInTheDocument();
    expect(getRuntimeRateLimits).toHaveBeenCalledWith("r-1");
    expect(screen.getByText("Pro")).toBeInTheDocument();
    expect(screen.getByText("Updated 2m ago")).toBeInTheDocument();

    // 72% used -> 28% left at 54.7% elapsed (reported 11:44): ahead of pace, out ~12:48.
    expect(screen.getByText("28% left")).toBeInTheDocument();
    expect(screen.getByText("17% ahead of pace · runs out in about 1h 2m")).toBeInTheDocument();
    expect(screen.getByText("Resets in 2h 14m")).toBeInTheDocument();

    // The weekly window is behind pace and resets more than a day out.
    expect(screen.getByText("Weekly")).toBeInTheDocument();
    expect(screen.getByText("59% left")).toBeInTheDocument();
    expect(screen.getByText("On pace to last until reset")).toBeInTheDocument();
    expect(screen.getByText("Resets Thu 09:00")).toBeInTheDocument();

    expect(screen.getByText("240 left")).toBeInTheDocument();
    const meters = screen.getAllByRole("meter");
    expect(meters.map((m) => m.getAttribute("aria-valuenow"))).toEqual(["28", "59"]);
  });

  it.each([
    ["62500.0000000000", "62,500 left"],
    ["12.3456", "12.35 left"],
  ])("trims the reported credit balance %s", async (balance, shown) => {
    getRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        ...SNAPSHOT.rate_limits!,
        credits: { has_credits: true, unlimited: false, balance },
      },
    });
    render(<RateLimitSection runtime={RUNTIME} />, { wrapper: Wrapper });
    expect(await screen.findByText(shown)).toBeInTheDocument();
  });

  it("hides empty/none credits row", async () => {
    getRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        ...SNAPSHOT.rate_limits!,
        credits: { has_credits: false, unlimited: false, balance: "" },
      },
    });
    render(<RateLimitSection runtime={RUNTIME} />, { wrapper: Wrapper });
    expect(await screen.findByText("5-hour session")).toBeInTheDocument();
    expect(screen.queryByText("Credits")).not.toBeInTheDocument();
    expect(screen.queryByText("None")).not.toBeInTheDocument();
  });

  it("explains an empty runtime instead of showing zeros", async () => {
    getRuntimeRateLimits.mockResolvedValue({ rate_limits: null });
    render(<RateLimitSection runtime={RUNTIME} />, { wrapper: Wrapper });
    expect(await screen.findByText("No limit data yet")).toBeInTheDocument();
    expect(screen.queryByRole("meter")).not.toBeInTheDocument();
  });

  it("marks a reached limit without redundant subtitle or pace projection", async () => {
    getRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        ...SNAPSHOT.rate_limits!,
        credits: undefined,
        windows: [{ kind: "session", used_percent: 100, window_minutes: 300, resets_at: "2026-11-16T14:20:00Z", status: "rejected" }],
      },
    });
    render(<RateLimitSection runtime={RUNTIME} />, { wrapper: Wrapper });
    expect(await screen.findByText("Limit reached")).toBeInTheDocument();
    expect(screen.getByText("Resets in 2h 34m")).toBeInTheDocument();
    expect(screen.queryByText(/ahead of pace/)).not.toBeInTheDocument();
    expect(screen.queryByText(/Resumes after/)).not.toBeInTheDocument();
  });

  it("groups and normalizes multi-pool Antigravity windows consistently", async () => {
    getRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        plan_type: "",
        status: "rejected",
        windows: [
          { kind: "session", label: "Gemini Models · Five Hour", used_percent: 3, window_minutes: 300, resets_at: "2026-11-16T14:00:00Z", status: "allowed" },
          { kind: "other", label: "Claude and GPT models", used_percent: 100, window_minutes: 10080, resets_at: "2026-11-20T11:33:00Z", status: "rejected" },
          { kind: "weekly", label: "Gemini Models · Weekly Limit", used_percent: 71, window_minutes: 10080, resets_at: "2026-11-17T16:00:00Z", status: "warning" },
        ],
        observed_at: "2026-11-16T11:44:00Z",
      },
    });
    render(<RateLimitSection runtime={{ ...RUNTIME, provider: "antigravity" }} />, { wrapper: Wrapper });
    expect(await screen.findByText("Gemini · 5h")).toBeInTheDocument();
    const meters = screen.getAllByRole("meter");
    expect(meters.map((m) => m.getAttribute("aria-label"))).toEqual([
      "Gemini · 5h",
      "Gemini · Week",
      "Claude / GPT",
    ]);
    // 29% remaining with ~17% of week left stays calm (not warning).
    expect(screen.getByText("29% left")).not.toHaveClass("text-warning");
  });

  it("drops the usage of a window that has reset since the report", async () => {
    getRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        ...SNAPSHOT.rate_limits!,
        credits: undefined,
        windows: [{ kind: "session", used_percent: 95, window_minutes: 300, resets_at: "2026-11-16T09:00:00Z", status: "warning" }],
        observed_at: "2026-11-16T08:30:00Z",
      },
    });
    render(<RateLimitSection runtime={RUNTIME} />, { wrapper: Wrapper });
    expect(await screen.findByText("Reset since last report")).toBeInTheDocument();
    expect(screen.queryByText("5% left")).not.toBeInTheDocument();
  });

  it("renders provider-supplied bucket labels and monthly windows", async () => {
    getRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        plan_type: "individual_pro",
        status: "allowed",
        windows: [
          { kind: "monthly", label: "Premium", used_percent: 25, window_minutes: 43200, resets_at: "2026-12-01T00:00:00Z", status: "allowed" },
        ],
        observed_at: "2026-11-16T11:44:00Z",
      },
    });
    render(<RateLimitSection runtime={{ ...RUNTIME, provider: "copilot" }} />, { wrapper: Wrapper });
    expect(await screen.findByText("Premium")).toBeInTheDocument();
    expect(screen.getByText("75% left")).toBeInTheDocument();
  });

  it("toggles hiding a shared runtime in the quota panel using personal preferences", async () => {
    getRuntimeRateLimits.mockResolvedValue(SNAPSHOT);
    render(
      <RateLimitSection runtime={{ ...RUNTIME, id: "rt-shared", owner_id: "other-user", visibility: "public" }} />,
      { wrapper: Wrapper },
    );

    const hideBtn = await screen.findByRole("button", { name: "Hide from quota panel" });
    fireEvent.click(hideBtn);

    expect(await screen.findByRole("button", { name: "Show in quota panel" })).toBeInTheDocument();
    expect(putIssueViewPreference).toHaveBeenCalledWith(
      expect.objectContaining({
        scope_type: "runtime_quota",
        prefs: { hidden_runtime_ids: ["rt-shared"] },
        changed_keys: ["hidden_runtime_ids"],
      }),
      undefined,
    );

    fireEvent.click(screen.getByRole("button", { name: "Show in quota panel" }));
    expect(await screen.findByRole("button", { name: "Hide from quota panel" })).toBeInTheDocument();
    expect(putIssueViewPreference).toHaveBeenLastCalledWith(
      expect.objectContaining({
        scope_type: "runtime_quota",
        prefs: { hidden_runtime_ids: [] },
        changed_keys: ["hidden_runtime_ids"],
      }),
      undefined,
    );
  });

  it("rolls back the detail toggle and shows an error toast when saving fails", async () => {
    getRuntimeRateLimits.mockResolvedValue(SNAPSHOT);
    putIssueViewPreference.mockRejectedValueOnce(new Error("boom"));
    render(<RateLimitSection runtime={RUNTIME} />, { wrapper: Wrapper });

    fireEvent.click(await screen.findByRole("button", { name: "Hide from quota panel" }));
    expect(await screen.findByText("Couldn't save. Please try again.")).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Hide from quota panel" })).toBeInTheDocument(),
    );
  });

  it("hides the toggle when there is no quota data and not hidden, but keeps show when already hidden", async () => {
    getRuntimeRateLimits.mockResolvedValue({ rate_limits: null });
    const { unmount } = render(<RateLimitSection runtime={RUNTIME} />, { wrapper: Wrapper });
    expect(await screen.findByText("No limit data yet")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /quota panel/i })).not.toBeInTheDocument();
    unmount();

    getIssueViewPreference.mockResolvedValue({
      scope_type: "runtime_quota",
      scope_id: "user-1",
      prefs: { hidden: [], order: [], hidden_runtime_ids: [RUNTIME.id] },
      updated_at: "2026-11-16T11:00:00Z",
    });
    render(<RateLimitSection runtime={RUNTIME} />, { wrapper: Wrapper });
    expect(await screen.findByRole("button", { name: "Show in quota panel" })).toBeInTheDocument();
  });

  it("does not query quota prefs or show the toggle for guests", async () => {
    memberState.role = "guest";
    getRuntimeRateLimits.mockResolvedValue(SNAPSHOT);
    render(<RateLimitSection runtime={RUNTIME} />, { wrapper: Wrapper });
    expect(await screen.findByText("5-hour session")).toBeInTheDocument();
    expect(getIssueViewPreference).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: /quota panel/i })).not.toBeInTheDocument();
  });
});

describe("RateLimitCell", () => {
  it("summarizes the window closest to its limit using remaining %", async () => {
    getRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        ...SNAPSHOT.rate_limits!,
        windows: [
          { kind: "session", used_percent: 18, window_minutes: 300, resets_at: "2026-11-16T15:32:00Z", status: "" },
          { kind: "weekly", used_percent: 93, window_minutes: 10080, resets_at: "2026-11-18T08:00:00Z", status: "" },
        ],
      },
    });
    render(<RateLimitCell runtime={RUNTIME} enabled />, { wrapper: Wrapper });
    expect(await screen.findByText("7%")).toBeInTheDocument();
  });

  it("shows Partial limit instead of 0% when only one pool of a multi-pool runtime is capped", async () => {
    render(
      <RateLimitCell
        runtime={{ ...RUNTIME, provider: "antigravity" }}
        enabled
        rateLimits={{
          plan_type: "",
          status: "rejected",
          windows: [
            { kind: "session", label: "Gemini Models · Five Hour", used_percent: 3, window_minutes: 300, resets_at: "2026-11-16T14:00:00Z", status: "allowed" },
            { kind: "other", label: "Claude and GPT models", used_percent: 100, window_minutes: 10080, resets_at: "2026-11-20T11:33:00Z", status: "rejected" },
            { kind: "weekly", label: "Gemini Models · Weekly Limit", used_percent: 71, window_minutes: 10080, resets_at: "2026-11-17T16:00:00Z", status: "warning" },
          ],
          observed_at: "2026-11-16T11:44:00Z",
        }}
      />,
      { wrapper: Wrapper },
    );
    const label = await screen.findByText("Partial limit");
    expect(label).toHaveClass("text-warning");
    expect(screen.queryByText("0%")).not.toBeInTheDocument();
  });

  it("shows 0% critical when an account-wide window is rejected even if a sub-pool has quota left", async () => {
    render(
      <RateLimitCell
        runtime={RUNTIME}
        enabled
        rateLimits={{
          plan_type: "max",
          status: "rejected",
          windows: [
            { kind: "session", used_percent: 100, window_minutes: 300, resets_at: "2026-11-16T14:20:00Z", status: "rejected" },
            { kind: "weekly_sonnet", used_percent: 20, window_minutes: 10080, resets_at: "2026-11-19T09:00:00Z", status: "allowed" },
          ],
          observed_at: "2026-11-16T11:44:00Z",
        }}
      />,
      { wrapper: Wrapper },
    );
    expect(await screen.findByText("0%")).toHaveClass("text-destructive");
    expect(screen.queryByText("Partial limit")).not.toBeInTheDocument();
  });

  it("shows Partial limit when account-wide windows stay healthy and only a sub-pool is capped", async () => {
    render(
      <RateLimitCell
        runtime={RUNTIME}
        enabled
        rateLimits={{
          plan_type: "max",
          status: "rejected",
          windows: [
            { kind: "session", used_percent: 28, window_minutes: 300, resets_at: "2026-11-16T14:20:00Z", status: "allowed" },
            { kind: "weekly_opus", used_percent: 100, window_minutes: 10080, resets_at: "2026-11-19T09:00:00Z", status: "rejected" },
          ],
          observed_at: "2026-11-16T11:44:00Z",
        }}
      />,
      { wrapper: Wrapper },
    );
    expect(await screen.findByText("Partial limit")).toHaveClass("text-warning");
    expect(screen.queryByText("0%")).not.toBeInTheDocument();
  });

  it("shows a rejected window as 0% remaining even without a reported share", async () => {
    getRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        ...SNAPSHOT.rate_limits!,
        windows: [{ kind: "session", window_minutes: 300, resets_at: "2026-11-16T14:20:00Z", status: "rejected" }],
      },
    });
    render(<RateLimitCell runtime={RUNTIME} enabled />, { wrapper: Wrapper });
    expect(await screen.findByText("0%")).toHaveClass("text-destructive");
  });

  it("does not fetch for a runtime whose CLI reports no limits", () => {
    render(<RateLimitCell runtime={{ ...RUNTIME, provider: "cursor" }} enabled />, { wrapper: Wrapper });
    expect(getRuntimeRateLimits).not.toHaveBeenCalled();
  });

  it("does not fetch for a viewer who cannot read the runtime", () => {
    render(<RateLimitCell runtime={RUNTIME} enabled={false} />, { wrapper: Wrapper });
    expect(getRuntimeRateLimits).not.toHaveBeenCalled();
  });

  it("relies solely on batch results when rateLimits={null} is passed (no per-row fallback fetch)", () => {
    render(<RateLimitCell runtime={RUNTIME} enabled rateLimits={null} />, { wrapper: Wrapper });
    expect(getRuntimeRateLimits).not.toHaveBeenCalled();
  });

  it("hides prefetched quota when enabled={false}", () => {
    render(<RateLimitCell runtime={RUNTIME} enabled={false} rateLimits={SNAPSHOT.rate_limits!} />, {
      wrapper: Wrapper,
    });
    expect(getRuntimeRateLimits).not.toHaveBeenCalled();
    expect(screen.queryByText(/%/)).not.toBeInTheDocument();
  });
});

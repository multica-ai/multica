// @vitest-environment jsdom

import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { AgentRuntime, RuntimeRateLimitsResponse } from "@multica/core/types";
import type { SupportedLocale } from "@multica/core/i18n";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enRuntimes from "../../locales/en/runtimes.json";
import zhHansCommon from "../../locales/zh-Hans/common.json";
import zhHansRuntimes from "../../locales/zh-Hans/runtimes.json";
import frCommon from "../../locales/fr/common.json";
import frRuntimes from "../../locales/fr/runtimes.json";

const TEST_RESOURCES = {
  en: { common: enCommon, runtimes: enRuntimes },
  "zh-Hans": { common: zhHansCommon, runtimes: zhHansRuntimes },
  fr: { common: frCommon, runtimes: frRuntimes },
};

const getRuntimeRateLimits = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", () => ({
  api: { getRuntimeRateLimits },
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

function Wrapper({ children, locale = "en" }: { children: ReactNode; locale?: SupportedLocale }) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return (
    <QueryClientProvider client={client}>
      <I18nProvider locale={locale} resources={TEST_RESOURCES}>
        {children}
      </I18nProvider>
    </QueryClientProvider>
  );
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  getRuntimeRateLimits.mockReset();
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

  it("explains an empty runtime instead of showing zeros", async () => {
    getRuntimeRateLimits.mockResolvedValue({ rate_limits: null });
    render(<RateLimitSection runtime={RUNTIME} />, { wrapper: Wrapper });
    expect(await screen.findByText("No limit data yet")).toBeInTheDocument();
    expect(screen.queryByRole("meter")).not.toBeInTheDocument();
  });

  it("marks a reached limit and does not project a pace", async () => {
    getRuntimeRateLimits.mockResolvedValue({
      rate_limits: {
        ...SNAPSHOT.rate_limits!,
        credits: undefined,
        windows: [{ kind: "session", used_percent: 100, window_minutes: 300, resets_at: "2026-11-16T14:20:00Z", status: "rejected" }],
      },
    });
    render(<RateLimitSection runtime={RUNTIME} />, { wrapper: Wrapper });
    expect(await screen.findByText("Limit reached")).toBeInTheDocument();
    expect(screen.getByText("Resumes after the reset")).toBeInTheDocument();
    expect(screen.queryByText(/ahead of pace/)).not.toBeInTheDocument();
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

  it("sorts structured and legacy Antigravity snapshots Gemini-first and localizes without truncation", async () => {
    const antigravity: AgentRuntime = { ...RUNTIME, name: "Antigravity", provider: "antigravity" };
    const structured: RuntimeRateLimitsResponse = {
      rate_limits: {
        plan_type: "",
        status: "",
        windows: [
          { kind: "session", label: "Claude and GPT models · Five Hour Limit Remaining", pool: "Claude and GPT models", used_percent: 0, window_minutes: 300, status: "" },
          { kind: "weekly", label: "Gemini Models · Weekly Limit Remaining", pool: "Gemini Models", used_percent: 41, window_minutes: 10080, resets_at: "2026-11-19T09:00:00Z", status: "" },
          { kind: "weekly", label: "Claude and GPT models · Weekly Limit Remaining", pool: "Claude and GPT models", used_percent: 0, window_minutes: 10080, status: "" },
          { kind: "session", label: "Gemini Models · Five Hour Limit Remaining", pool: "Gemini Models", used_percent: 10, window_minutes: 300, resets_at: "2026-11-16T14:00:00Z", status: "" },
        ],
        observed_at: "2026-11-16T11:44:00Z",
      },
    };
    const legacy: RuntimeRateLimitsResponse = {
      rate_limits: {
        plan_type: "",
        status: "",
        windows: structured.rate_limits!.windows.map(({ pool: _pool, ...w }) => w),
        observed_at: "2026-11-16T11:44:00Z",
      },
    };

    for (const payload of [structured, legacy]) {
      getRuntimeRateLimits.mockResolvedValue(payload);
      const { unmount } = render(
        <Wrapper locale="zh-Hans">
          <RateLimitSection runtime={antigravity} />
        </Wrapper>,
      );
      const meters = await screen.findAllByRole("meter");
      expect(meters.map((m) => m.getAttribute("aria-label"))).toEqual([
        "5 小时额度 · Gemini Models",
        "每周额度 · Gemini Models",
        "5 小时额度 · Claude and GPT models",
        "每周额度 · Claude and GPT models",
      ]);
      expect(screen.getAllByText("5 小时额度")).toHaveLength(2);
      expect(screen.getAllByText("每周额度")).toHaveLength(2);
      expect(screen.getAllByText("Gemini Models")).toHaveLength(2);
      expect(screen.getAllByText("Claude and GPT models")).toHaveLength(2);
      expect(screen.queryByText(/Five Hour Limit Remaining|Weekly Limit Remaining/)).not.toBeInTheDocument();
      for (const el of [...screen.getAllByText("5 小时额度"), ...screen.getAllByText("Claude and GPT models")]) {
        expect(el).not.toHaveClass("truncate");
      }
      unmount();
    }

    getRuntimeRateLimits.mockResolvedValue(legacy);
    render(
      <Wrapper locale="fr">
        <RateLimitSection runtime={antigravity} />
      </Wrapper>,
    );
    const frMeters = await screen.findAllByRole("meter");
    expect(frMeters.map((m) => m.getAttribute("aria-label"))).toEqual([
      "Limite de 5 heures · Gemini Models",
      "Limite hebdomadaire · Gemini Models",
      "Limite de 5 heures · Claude and GPT models",
      "Limite hebdomadaire · Claude and GPT models",
    ]);
    for (const el of [
      ...screen.getAllByText("Limite de 5 heures"),
      ...screen.getAllByText("Limite hebdomadaire"),
      ...screen.getAllByText("Claude and GPT models"),
    ]) {
      expect(el).not.toHaveClass("truncate");
    }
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

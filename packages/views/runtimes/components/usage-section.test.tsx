// @vitest-environment jsdom

import type { ReactNode } from "react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, fireEvent, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { AgentRuntime } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enRuntimes from "../../locales/en/runtimes.json";
import enUsage from "../../locales/en/usage.json";

const TEST_RESOURCES = {
  en: { common: enCommon, runtimes: enRuntimes, usage: enUsage },
};

// The viewer's tz (Viewing layer) drives both the trend and the heatmap.
const VIEWER_TZ = "Asia/Tokyo";

// runtimeUsageOptions is the trend-fetch query. Capture its args so the
// test can assert which tz the trend was wired with.
const runtimeUsageOptions = vi.hoisted(() =>
  vi.fn((..._args: unknown[]) => ({ kind: "usage" as const })),
);
const runtimeUsageByAgentOptions = vi.hoisted(() =>
  vi.fn((..._args: unknown[]) => ({ kind: "by-agent" as const })),
);

vi.mock("../../common/use-viewing-timezone", () => ({
  useViewingTimezone: () => VIEWER_TZ,
}));

vi.mock("@multica/core/runtimes/queries", () => ({
  runtimeUsageOptions,
  runtimeUsageByAgentOptions,
}));

vi.mock("@multica/core/workspace/queries", () => ({
  agentListOptions: () => ({ kind: "agents" as const }),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

// custom-pricing-store is consumed two ways: usage-section reads the store
// hook, and runtimes/utils reads getCustomPricing(). The hook must be both
// callable and expose getState(), mirroring a real Zustand store. Backed by
// a mutable holder so a test can seed saved overrides — with a hard-coded
// empty store, `collectUnmappedModels` can never see an override and the
// "saved rates stay editable" path below would be untestable.
const pricingState = vi.hoisted(() => ({
  pricings: {} as Record<string, unknown>,
}));

vi.mock("@multica/core/runtimes/custom-pricing-store", () => {
  const useCustomPricingStore = Object.assign(
    (sel?: (s: typeof pricingState) => unknown) =>
      sel ? sel(pricingState) : pricingState,
    { getState: () => pricingState },
  );
  return {
    useCustomPricingStore,
    getCustomPricing: (model: string) => pricingState.pricings[model],
  };
});

// Lets a test swap in its own usage rows (e.g. an unpriced model) without
// re-mocking the whole query layer. `null` keeps the default fixture.
const usageOverride = vi.hoisted(() => ({
  rows: null as unknown[] | null,
  byAgent: [] as unknown[],
}));

vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));

// useQuery is mocked so the component renders synchronously with canned
// data — the `kind` tag on each query-options object routes the response.
vi.mock("@tanstack/react-query", async () => {
  const actual =
    await vi.importActual<typeof import("@tanstack/react-query")>(
      "@tanstack/react-query",
    );
  const dateDaysAgo = (days: number) => {
    const date = new Date();
    date.setUTCDate(date.getUTCDate() - days);
    return date.toISOString().slice(0, 10);
  };
  const usageRows = [
    {
      runtime_id: "r-1",
      date: dateDaysAgo(0),
      provider: "anthropic",
      model: "claude-sonnet-4-6",
      input_tokens: 1_000,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
    },
    {
      runtime_id: "r-1",
      date: dateDaysAgo(15),
      provider: "anthropic",
      model: "claude-sonnet-4-6",
      input_tokens: 2_000,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
    },
  ];
  return {
    ...actual,
    useQuery: (opts: { kind?: string }) => ({
      data: opts?.kind === "usage"
        ? (usageOverride.rows ?? usageRows)
        : opts.kind === "by-agent"
          ? usageOverride.byAgent
          : [],
      isLoading: false,
    }),
  };
});

// Charts are recharts-heavy; stub them. ActivityHeatmap echoes its `tz`
// prop so the test can read which tz the heatmap was wired with.
vi.mock("./charts", () => ({
  CostChart: ({ data }: { data: object[] }) => (
    <div
      data-testid={data[0] && "weekStart" in data[0] ? "weekly-cost-chart" : "daily-cost-chart"}
    />
  ),
  TokensChart: ({ data, mode }: { data: object[]; mode: string }) => (
    <div
      data-testid={data[0] && "weekStart" in data[0] ? "weekly-tokens-chart" : "daily-tokens-chart"}
      data-mode={mode}
    />
  ),
  ActivityHeatmap: ({ tz }: { tz: string }) => (
    <div data-testid="heatmap-tz">{tz}</div>
  ),
}));

vi.mock("./custom-pricing-dialog", () => ({
  CustomPricingDialog: () => null,
}));

import { UsageSection } from "./usage-section";

const RUNTIME: AgentRuntime = {
  id: "r-1",
  workspace_id: "ws-1",
  daemon_id: null,
  name: "test-runtime",
  runtime_mode: "cloud",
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

function Wrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      {children}
    </I18nProvider>
  );
}

describe("UsageSection — Viewing timezone wiring", () => {
  beforeEach(() => {
    runtimeUsageOptions.mockClear();
    runtimeUsageByAgentOptions.mockClear();
  });

  it("fetches the trend in the viewer's tz", () => {
    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });

    expect(runtimeUsageOptions).toHaveBeenCalled();
    const [, days, tz] = runtimeUsageOptions.mock.calls[0]!;
    expect(days).toBe(180);
    expect(tz).toBe(VIEWER_TZ);
  });

  it("renders KPI values with NumberFlow and updates them when the period changes", () => {
    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });

    const flows = Array.from(document.querySelectorAll("number-flow-react"));
    expect(flows).toHaveLength(3);
    expect(flows.at(-1)).toHaveAttribute("aria-label", "3K");
    expect(
      flows.every(
        (flow) =>
          (flow as HTMLElement & { respectMotionPreference?: boolean })
            .respectMotionPreference === true,
      ),
    ).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: "7d" }));

    expect(flows.at(-1)).toHaveAttribute("aria-label", "1K");
  });
});

describe("UsageSection — period and grain", () => {
  beforeEach(() => {
    usageOverride.rows = null;
  });

  const periodGroup = () => screen.getByRole("group", { name: "Period" });
  const dimGroup = () => screen.queryByRole("group", { name: "Interval" });

  it("keeps the chart type across metric, interval, period and heatmap changes", async () => {
    const user = userEvent.setup();
    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });
    const button = (name: string) => screen.getByRole("button", { name });

    expect(button("Bar")).toHaveAttribute("aria-pressed", "true");
    button("Bar").focus();
    await user.tab();
    expect(button("Line")).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(button("Line")).toHaveAttribute("aria-pressed", "true");
    await user.click(button("Tokens"));
    await user.click(button("Weekly"));
    await user.click(button("Heatmap"));
    expect(screen.queryByRole("group", { name: "Chart type" })).toBeNull();
    expect(screen.getByTestId("heatmap-tz")).toHaveTextContent(VIEWER_TZ);
    await user.click(button("Heatmap"));
    expect(screen.getByTestId("weekly-tokens-chart")).toHaveAttribute("data-mode", "line");
    await user.click(button("7d"));
    expect(screen.getByTestId("daily-tokens-chart")).toHaveAttribute("data-mode", "line");
    expect(runtimeUsageByAgentOptions).toHaveBeenCalledWith("r-1", 7, VIEWER_TZ);
    await user.click(button("Bar"));
    expect(screen.getByTestId("daily-tokens-chart")).toHaveAttribute("data-mode", "bar");
  });

  it("offers every period up front, so 180d is one click", () => {
    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });

    for (const label of ["7d", "30d", "90d", "180d"]) {
      expect(
        within(periodGroup()).getByRole("button", { name: label }),
      ).toBeInTheDocument();
    }

    fireEvent.click(within(periodGroup()).getByRole("button", { name: "180d" }));

    expect(screen.getByText("Cost · 180D")).toBeInTheDocument();
    expect(screen.getByTestId("weekly-cost-chart")).toBeInTheDocument();
    // 180d allows only the weekly grain — a one-option toggle is not shown.
    expect(dimGroup()).toBeNull();
  });

  it("switching the grain never changes the period", () => {
    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });

    fireEvent.click(within(dimGroup()!).getByRole("button", { name: "Weekly" }));

    expect(screen.getByTestId("weekly-cost-chart")).toBeInTheDocument();
    expect(screen.getByText("Cost · 30D")).toBeInTheDocument();
    expect(
      within(periodGroup()).getByRole("button", { name: "30d" }),
    ).toHaveAttribute("aria-pressed", "true");
  });

  it("draws 7d daily without forgetting the reader's weekly choice", () => {
    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });

    // Tokens, because the 7d fixture's cost rounds to $0 and would render
    // the empty state instead of a chart.
    fireEvent.click(screen.getByRole("button", { name: "Tokens" }));
    fireEvent.click(within(dimGroup()!).getByRole("button", { name: "Weekly" }));
    fireEvent.click(within(periodGroup()).getByRole("button", { name: "7d" }));

    expect(screen.getByTestId("daily-tokens-chart")).toBeInTheDocument();
    expect(dimGroup()).toBeNull();

    fireEvent.click(within(periodGroup()).getByRole("button", { name: "30d" }));

    expect(screen.getByTestId("weekly-tokens-chart")).toBeInTheDocument();
  });

  it("shows the heatmap in the viewer's timezone without the grain toggle", () => {
    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });

    fireEvent.click(screen.getByRole("button", { name: "Heatmap" }));

    expect(screen.getByTestId("heatmap-tz").textContent).toBe(VIEWER_TZ);
    expect(dimGroup()).toBeNull();
  });
});

describe("UsageSection — cache hit rate", () => {
  beforeEach(() => {
    usageOverride.rows = null;
  });

  it("includes cache writes in the denominator", () => {
    usageOverride.rows = [
      {
        runtime_id: "r-1",
        date: new Date().toISOString().slice(0, 10),
        provider: "anthropic",
        model: "claude-sonnet-4-6",
        input_tokens: 0,
        output_tokens: 0,
        cache_read_tokens: 72_000,
        cache_write_tokens: 28_000,
      },
    ];

    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });

    expect(screen.getByText(/72% hit/)).toBeInTheDocument();
  });

  it("shows an unavailable rate when no input-side tokens were reported", () => {
    usageOverride.rows = [
      {
        runtime_id: "r-1",
        date: new Date().toISOString().slice(0, 10),
        provider: "anthropic",
        model: "claude-sonnet-4-6",
        input_tokens: 0,
        output_tokens: 1_000,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
      },
    ];

    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });

    expect(screen.getByText("—")).toBeInTheDocument();
    expect(screen.queryByText(/0% hit/)).not.toBeInTheDocument();
  });
});

describe("UsageSection — custom-pricing entry point", () => {
  // A model that no maintained row prices, so it lands in the unmapped
  // diagnostic. `collectUnmappedModels` keys it by provider, so the saved
  // override below must use the same `acme/…` key the dialog would store.
  const UNPRICED_KEY = "acme/made-up-model-9";
  const unpricedRows = [
    {
      runtime_id: "r-1",
      date: new Date().toISOString().slice(0, 10),
      provider: "acme",
      model: "made-up-model-9",
      input_tokens: 1_000,
      output_tokens: 500,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
    },
  ];

  beforeEach(() => {
    usageOverride.rows = null;
    pricingState.pricings = {};
  });

  it("stays hidden when every model resolves and nothing is overridden", () => {
    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });

    expect(
      screen.queryByRole("button", { name: "Set custom prices" }),
    ).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Edit custom prices" }),
    ).toBeNull();
  });

  it("warns and offers the dialog while a model is unpriced", () => {
    usageOverride.rows = unpricedRows;

    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });

    expect(screen.getByRole("alert")).toHaveTextContent(UNPRICED_KEY);
    expect(
      screen.getByRole("button", { name: "Set custom prices" }),
    ).toBeInTheDocument();
  });

  it("keeps the dialog reachable after the last override is saved", () => {
    // Regression: a saved override makes the model resolve, so the window
    // has nothing unmapped left. Gating the bar on "something is unmapped"
    // used to remove the only entry point here, stranding the user with
    // rates they could no longer edit or delete.
    usageOverride.rows = unpricedRows;
    pricingState.pricings = {
      [UNPRICED_KEY]: { input: 1, output: 2, cacheRead: 0.1, cacheWrite: 1 },
    };

    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });

    expect(screen.queryByRole("alert")).toBeNull();
    expect(
      screen.getByRole("button", { name: "Edit custom prices" }),
    ).toBeInTheDocument();
  });
});

describe("UsageSection — KPI row layout", () => {
  // Regression (#7836): the KPI row was a hard `grid-cols-3`. At a 390px
  // viewport each column is ~110px, and `KpiCard`'s p-5 leaves ~70px for a
  // 36px `text-display` value. A compact token total ("960.1M") is a single
  // unbreakable token, so it painted past the card's right edge rather than
  // wrapping. The Analytics Usage/Errors tabs already stack their identical
  // KPI rows below `sm`; this row is the one that never got it.
  it("stacks below sm instead of forcing three columns", () => {
    const { container } = render(<UsageSection runtime={RUNTIME} />, {
      wrapper: Wrapper,
    });

    // Walk up from a KPI value to the row that lays the three cards out.
    const row = container
      .querySelector("number-flow-react")
      ?.closest("div.grid");
    expect(row).not.toBeNull();

    const classes = row!.className;
    expect(classes).toContain("grid-cols-1");
    expect(classes).toContain("sm:grid-cols-3");
    // The unprefixed `grid-cols-3` is the defect itself: it applies at every
    // width. `sm:grid-cols-3` must not be mistaken for it.
    expect(classes.split(/\s+/)).not.toContain("grid-cols-3");
    // The separator has to follow the orientation, or the stacked cards run
    // together with a vertical rule floating between columns that no longer
    // exist.
    expect(classes).toContain("divide-y");
    expect(classes).toContain("sm:divide-x");
    expect(classes).toContain("sm:divide-y-0");
  });
});

describe("UsageSection — breakdowns", () => {
  function usageRow(inputTokens: number, costTicks: number) {
    return {
      runtime_id: "r-1",
      date: new Date().toISOString().slice(0, 10),
      provider: "anthropic",
      model: "claude-sonnet-4-6",
      input_tokens: inputTokens,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
      cost_usd_ticks: costTicks,
    };
  }

  afterEach(() => {
    usageOverride.rows = null;
    usageOverride.byAgent = [];
    vi.restoreAllMocks();
  });

  it("plots both cost dimensions on a dollar axis with shares and exact values", () => {
    vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(
      function (this: Element) {
        return this.classList.contains("recharts-responsive-container")
          ? new DOMRect(0, 0, 640, 260)
          : new DOMRect();
      },
    );
    const row = usageRow(1_234_567, 32_100_000_000);
    const rows = [
      row,
      { ...row, model: "claude-opus-4-6", cost_usd_ticks: 10_700_000_000 },
    ];
    usageOverride.rows = rows;
    usageOverride.byAgent = rows.map((usage) => ({
      ...usage,
      agent_id: "agent-1",
      task_count: 1,
    }));
    const { container } = render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });
    expect(screen.getByText("agent-1")).toBeInTheDocument();
    expect(screen.getByText("100%")).toBeInTheDocument();
    expect(screen.getByText("Tokens 2,469,134")).toBeInTheDocument();
    expect(within(screen.getByRole("list")).getByText("$4.28")).toBeInTheDocument();
    expect(container.querySelectorAll(".recharts-bar-rectangle")).toHaveLength(1);

    fireEvent.click(screen.getByRole("button", { name: "By model" }));
    expect(container.querySelector(".recharts-xAxis-tick-labels")).toHaveTextContent("$");
    expect(container.querySelectorAll(".recharts-bar-rectangle")).toHaveLength(2);
    expect(screen.getByText("75%")).toBeInTheDocument();
    expect(screen.getByText("25%")).toBeInTheDocument();
    expect(screen.getByText("$3.21")).toBeInTheDocument();
    expect(screen.getByText("$1.07")).toBeInTheDocument();
  });

  it("displays sub-cent costs without rounding them to zero", () => {
    usageOverride.rows = [usageRow(1_000, 25_000_000)];
    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });
    fireEvent.click(screen.getByRole("button", { name: "By model" }));
    expect(screen.getByText("$0.0025")).toBeInTheDocument();
  });

  it("keeps empty windows and all-zero groups finite in line mode", () => {
    usageOverride.rows = [usageRow(0, 0)];
    const { container } = render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });
    fireEvent.click(screen.getByRole("button", { name: "Line" }));
    expect(screen.getAllByText(enRuntimes.usage.empty_no_usage)).toHaveLength(2);
    fireEvent.click(screen.getByRole("button", { name: "By model" }));
    expect(screen.getByText("0%")).toBeInTheDocument();
    expect(within(screen.getByRole("list")).getByText("$0.00")).toBeInTheDocument();
    expect(container).not.toHaveTextContent(/NaN|Infinity/);
    expect(container.querySelector('[data-slot="chart"]')).toBeNull();
  });

  it("leaves the no-data state free of chart controls", () => {
    usageOverride.rows = [];
    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });
    expect(screen.getByText(enRuntimes.usage.no_data)).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "Chart type" })).toBeNull();
  });

  it("renders model keys as block elements so long provider-qualified ids truncate before the spend bar", () => {
    usageOverride.rows = [
      {
        runtime_id: "r-1",
        date: new Date().toISOString().slice(0, 10),
        provider: "antigravity",
        model: "claude-opus-5-5-high",
        input_tokens: 1_000,
        output_tokens: 500,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
      },
    ];

    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });
    fireEvent.click(screen.getByRole("button", { name: "By model" }));

    const label = screen.getByText("antigravity/claude-opus-5-5-high");
    expect(label).toHaveAttribute("title", "antigravity/claude-opus-5-5-high");
    expect(label.className.split(/\s+/)).toEqual(
      expect.arrayContaining(["block", "truncate"]),
    );
  });

  it("expands and collapses the daily breakdown table through Collapsible", () => {
    render(<UsageSection runtime={RUNTIME} />, { wrapper: Wrapper });

    const toggle = screen.getByRole("button", {
      name: enRuntimes.usage.daily_breakdown_toggle,
    });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText(enRuntimes.usage.table_date)).toBeNull();

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText(enRuntimes.usage.table_date)).toBeInTheDocument();

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "false");
  });
});

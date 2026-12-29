import type { ReactElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";
import { setServerPriceResolverForTest } from "@multica/core/runtimes/server-pricing-store";
import type { DashboardUsageDaily, RuntimeUsage } from "@multica/core/types";
import { installDefaultServerPriceResolver } from "../../../test/setup";
import { aggregateDailyCost } from "../../../dashboard/utils";
import { aggregateByDate, aggregateByWeek, todayIso } from "../../utils";
import { DailyCostChart } from "./daily-cost-chart";
import { WeeklyCostChart } from "./weekly-cost-chart";

vi.mock("../../../i18n", () => ({
  useT: () => ({ t: () => "Total" }),
}));

afterEach(() => {
  installDefaultServerPriceResolver();
});

const tier = { input: 3, output: 15, cacheRead: 0.3, cacheWrite: 3.75 };

type TooltipContentElement = ReactElement<{
  formatter: (
    value: number,
    name: string,
    item: { payload: unknown; value: number },
  ) => string;
  footer: (payload: Array<{ payload: unknown; value: number }>) => ReactElement;
}>;

function extractTooltipContent(chartEl: ReactElement): TooltipContentElement {
  const barChart = (chartEl.props as { children: ReactElement }).children;
  const children = (barChart.props as { children: Array<ReactElement<{ content?: TooltipContentElement }> | null> }).children;
  const tooltip = children.find((child) => child?.props?.content);
  if (!tooltip?.props.content) throw new Error("ChartTooltip content not found");
  return tooltip.props.content;
}

describe("DailyCostChart and WeeklyCostChart per-bucket cost completeness", () => {
  const today = todayIso("UTC");
  const runtimeBase: RuntimeUsage = {
    runtime_id: "rt-1",
    date: today,
    provider: "acme",
    model: "local",
    input_tokens: 1_000_000,
    output_tokens: 0,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
  };
  const dashboardBase: DashboardUsageDaily = {
    date: today,
    provider: "acme",
    model: "local",
    input_tokens: 1_000_000,
    output_tokens: 0,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
    task_count: 1,
  };

  it("formats partial bucket segments and totals with ≥ across runtime day, dashboard day, and week charts", () => {
    setServerPriceResolverForTest((_p, m) => (m === "local" ? tier : null));

    const runtimeDaily = aggregateByDate([runtimeBase, { ...runtimeBase, model: "unknown" }]).dailyCostStack;
    const dashboardDaily = aggregateDailyCost([dashboardBase, { ...dashboardBase, model: "unknown" }]);
    const weekly = aggregateByWeek([runtimeBase, { ...runtimeBase, model: "unknown" }], "UTC", 1).weeklyCostStack;

    const cases = [
      { row: runtimeDaily[0]!, el: DailyCostChart({ data: runtimeDaily }) },
      { row: dashboardDaily[0]!, el: DailyCostChart({ data: dashboardDaily }) },
      { row: weekly[0]!, el: WeeklyCostChart({ data: weekly }) },
    ];

    for (const { row, el } of cases) {
      expect(row.costStatus).toBe("partial");
      const content = extractTooltipContent(el);
      const payload = (["input", "output", "cacheRead", "cacheWrite"] as const).map((k) => ({
        payload: row,
        value: row[k],
      }));
      expect(content.props.formatter(row.input, "Input", payload[0]!)).toBe("≥$3.00 Input");
      const footerHtml = renderToStaticMarkup(content.props.footer(payload));
      expect(footerHtml).toContain("≥$3.00");
    }
  });

  it("formats unavailable bucket segments and totals as — when rates are missing or loading", () => {
    setServerPriceResolverForTest(() => ({ state: "pending" }));

    const runtimeDaily = aggregateByDate([runtimeBase]).dailyCostStack;
    const dashboardDaily = aggregateDailyCost([dashboardBase]);
    const weekly = aggregateByWeek([runtimeBase], "UTC", 1).weeklyCostStack;

    const cases = [
      { row: runtimeDaily[0]!, el: DailyCostChart({ data: runtimeDaily }) },
      { row: dashboardDaily[0]!, el: DailyCostChart({ data: dashboardDaily }) },
      { row: weekly[0]!, el: WeeklyCostChart({ data: weekly }) },
    ];

    for (const { row, el } of cases) {
      expect(row.costStatus).toBe("unavailable");
      const content = extractTooltipContent(el);
      const payload = (["input", "output", "cacheRead", "cacheWrite"] as const).map((k) => ({
        payload: row,
        value: row[k],
      }));
      expect(content.props.formatter(row.input, "Input", payload[0]!)).toBe("— Input");
      const footerHtml = renderToStaticMarkup(content.props.footer(payload));
      expect(footerHtml).toContain("—");
      expect(footerHtml).not.toContain("$0.00");
    }
  });
});

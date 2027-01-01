import { useLocale, useT } from "../../../i18n";
import {
  formatTokens,
  type DailyCostStackData,
  type DailyTokenData,
  type WeeklyCostStackData,
  type WeeklyTokenData,
} from "../../utils";
import { TrendChart, type ChartMode } from "./trend-chart";

// Keep all four billed categories, including cache reads, in the same order
// and colours for cost and tokens. Cache savings are a separate KPI.
export function useSpendConfig() {
  const { t } = useT("runtimes");
  return {
    input: { label: t(($) => $.usage.legend_input), color: "var(--chart-1)" },
    output: { label: t(($) => $.usage.legend_output), color: "var(--chart-2)" },
    cacheRead: { label: t(($) => $.usage.legend_cache_read), color: "var(--chart-4)" },
    cacheWrite: { label: t(($) => $.usage.legend_cache_write), color: "var(--chart-3)" },
  };
}

export function CostChart({
  data,
  mode,
}: {
  data: DailyCostStackData[] | WeeklyCostStackData[];
  mode: ChartMode;
}) {
  const { t } = useT("runtimes");
  const config = useSpendConfig();
  return (
    <TrendChart<DailyCostStackData | WeeklyCostStackData>
      data={data}
      mode={mode}
      config={config}
      formatY={(value) => `$${value}`}
      formatValue={(value) => `$${value.toFixed(2)}`}
      footer={(row) => ({
        label: t(($) => $.charts.tooltip_total),
        value: `$${row.total.toFixed(2)}`,
      })}
    />
  );
}

export function TokensChart({
  data,
  mode,
}: {
  data: DailyTokenData[] | WeeklyTokenData[];
  mode: ChartMode;
}) {
  const { t } = useT("runtimes");
  const locale = useLocale();
  const config = useSpendConfig();
  return (
    <TrendChart<DailyTokenData | WeeklyTokenData>
      data={data}
      mode={mode}
      config={config}
      formatY={formatTokens}
      formatValue={formatTokens}
      footer={(row) => ({
        label: t(($) => $.charts.tooltip_total),
        value: (row.input + row.output + row.cacheRead + row.cacheWrite).toLocaleString(locale),
      })}
    />
  );
}

"use client";

import { useMemo } from "react";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import type { DashboardUsageByAgent, DashboardUsageBySquad, DashboardUsageDaily } from "@multica/core/types";
import { useCustomPricingStore } from "@multica/core/runtimes/custom-pricing-store";
import { Bar, BarChart, CartesianGrid, Cell, XAxis, YAxis } from "recharts";
import { ChartContainer, ChartTooltip, ChartTooltipContent } from "@multica/ui/components/ui/chart";
import { useT } from "../../i18n";
import { formatTokens, formatUsd } from "../../runtimes/utils";
import { cacheRateFormat, displayCacheRate, efficiency, efficiencyTrends, formatCacheRate, formatTokensPerSecond, formatTtft, leaderboardEfficiency, type Efficiency } from "../efficiency";
import type { UsageColumn } from "./leaderboard";
import type { TrendMetric } from "./usage-trend-card";

type Metric = "hit" | "speed";

export function useUsageEfficiency(params: {
  days: number;
  weeks: number;
  viewTZ: string;
  earliestDay: string | null;
  dailyUsage: DashboardUsageDaily[];
  dailyUsageInWindow: DashboardUsageDaily[];
  byAgentUsage: DashboardUsageByAgent[];
  bySquadUsage: DashboardUsageBySquad[];
  knownAgentIds: ReadonlySet<string> | null;
  knownSquadIds: ReadonlySet<string> | null;
}) {
  const { days, weeks, viewTZ, earliestDay, dailyUsage, dailyUsageInWindow,
    byAgentUsage, bySquadUsage, knownAgentIds, knownSquadIds } = params;
  const { t, i18n } = useT("usage");
  const locale = i18n.resolvedLanguage ?? i18n.language;
  const prices = useCustomPricingStore(state => state.pricings);

  return useMemo(() => {
    const summary = efficiency(dailyUsageInWindow);
    const series = efficiencyTrends(dailyUsageInWindow, dailyUsage, viewTZ, weeks, earliestDay);
    const { agents, squads, members } = leaderboardEfficiency(byAgentUsage, bySquadUsage, knownAgentIds, knownSquadIds);

    const hint = (key: Metric, row?: Efficiency) => {
      if (key === "hit") {
        if (row?.hit == null) return t($ => $.efficiency.no_input);
        const reads = formatTokens(row.read);
        return row.savings > 0
          ? t($ => $.efficiency.savings, { reads, savings: formatUsd(row.savings) })
          : t($ => $.efficiency.read, { reads });
      }
      if (row?.speed == null) return t($ => $.efficiency.no_samples);
      return row.ttft == null
        ? t($ => $.efficiency.timed, { count: row.count })
        : t($ => $.efficiency.ttft, { count: row.count, wait: formatTtft(row.ttft) });
    };
    const keys: Metric[] = ["hit", "speed"];
    const label = (key: Metric) => key === "hit" ? t($ => $.efficiency.cache) : t($ => $.efficiency.speed);
    const format = (key: Metric, value?: number | null) => key === "hit"
      ? formatCacheRate(value, locale)
      : formatTokensPerSecond(value ?? null);
    const columns = keys.map((key): UsageColumn => ({
      key, label: label(key), width: key === "hit" ? "5rem" : "6.5rem",
      agentValue: id => agents.get(id)?.[key] ?? -1,
      agentCell: id => format(key, agents.get(id)?.[key]),
      agentTitle: id => hint(key, agents.get(id)),
      squadValue: id => squads.get(id)?.[key] ?? -1,
      squadCell: id => format(key, squads.get(id)?.[key]),
      squadTitle: id => hint(key, squads.get(id)),
      squadMemberValue: (s, a) => members.get(s + "/" + a)?.[key] ?? -1,
      squadMemberCell: (s, a) => format(key, members.get(s + "/" + a)?.[key]),
      squadMemberTitle: (s, a) => hint(key, members.get(s + "/" + a)),
    }));
    const trends = keys.map((key): TrendMetric => ({
      key, label: label(key),
      dailyTitle: key === "hit" ? t($ => $.efficiency.cache_daily) : t($ => $.efficiency.speed_daily),
      weeklyTitle: key === "hit" ? t($ => $.efficiency.cache_weekly) : t($ => $.efficiency.speed_weekly),
      isEmpty: weekly => !(weekly ? series.weekly : series.daily).some(row => row[key] != null),
      emptyMessage: hint(key),
      renderChart: weekly => {
        const data = weekly ? series.weekly : series.daily;
        const color = key === "hit" ? "var(--chart-4)" : "var(--chart-2)";
        return (
          <ChartContainer config={{ [key]: { label: label(key), color } }} className="aspect-[3/1] w-full">
            <BarChart data={data} margin={{ left: 0, right: 0, top: 4, bottom: 0 }}>
              <CartesianGrid vertical={false} />
              <XAxis dataKey="label" tickLine={false} axisLine={false} tickMargin={8} interval="preserveStartEnd" />
              <YAxis domain={key === "hit" ? [0, 100] : [0, "auto"]} tickLine={false} axisLine={false} tickMargin={8}
                tickFormatter={v => key === "hit" ? v + "%" : v + " tok/s"} width="auto" />
              <ChartTooltip content={<ChartTooltipContent
                formatter={value => format(key, Number(value))}
                footer={payload => {
                  const row = payload[0]?.payload;
                  return row ? hint(key, row) : null;
                }}
              />} />
              <Bar dataKey={key} fill={color} radius={[3,3,0,0]} isAnimationActive={false}>
                {data.map(row => <Cell key={row.label} fillOpacity={"partial" in row && row.partial ? 0.6 : 1} />)}
              </Bar>
            </BarChart>
          </ChartContainer>
        );
      },
    }));
    const tiles = keys.map(key => ({
      key, label: key === "hit" ? t($ => $.efficiency.cache_label, { days }) : t($ => $.efficiency.speed_label, { days }),
      value: key === "hit"
        ? summary.hit == null ? "—" : (
            <NumberFlow value={displayCacheRate(summary.hit)} locales={locale} suffix="%"
              format={cacheRateFormat} aria-label={formatCacheRate(summary.hit, locale)} />
          )
        : summary.speed == null ? "—" : (
            <NumberFlow value={summary.speed} locales={locale} suffix=" tok/s"
              format={summary.speed >= 100 ? { maximumFractionDigits: 0 } : cacheRateFormat}
              aria-label={formatTokensPerSecond(summary.speed)} />
          ),
      hint: hint(key, summary),
    }));
    return { columns, trends, tiles };
    // estimateCacheSavings reads a snapshot of the current price store.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [days, weeks, viewTZ, earliestDay, dailyUsage, dailyUsageInWindow, byAgentUsage, bySquadUsage, knownAgentIds, knownSquadIds, prices, t, locale]);
}

import {
  Bar,
  BarChart,
  CartesianGrid,
  Cell,
  Line,
  LineChart,
  XAxis,
  YAxis,
} from "recharts";
import {
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
  type ChartConfig,
} from "@multica/ui/components/ui/chart";
import { useLocale, useT } from "../../../i18n";
import type { DailyTokenData, WeeklyTokenData } from "../../utils";
import { labelOf } from "./failure-class-visuals";

export type ChartMode = "bar" | "line";

type Week = Pick<
  WeeklyTokenData,
  "weekStart" | "label" | "rangeLabel" | "partial" | "daysCovered"
>;
type Bucket = Pick<DailyTokenData, "date" | "label"> | Week;

// Both modes use the same series order, colours, units and tooltip. Only bars
// stack: a line tracks the named value itself, never a running stack total.
export function TrendChart<T extends Bucket>({
  data,
  mode,
  config,
  series = Object.keys(config),
  formatY,
  formatValue,
  footer,
}: {
  data: T[];
  mode: ChartMode;
  config: ChartConfig;
  series?: string[];
  formatY?: (value: number) => string;
  formatValue?: (value: number) => string;
  footer?: (row: T) => { label: string; value: string };
}) {
  const { t } = useT("usage");
  const locale = useLocale();
  const Chart = mode === "bar" ? BarChart : LineChart;
  const weeks = data.filter((row): row is T & Week => "weekStart" in row);
  // Keep a single bucket visible. Dense ranges only need the partial-week
  // marker, plus Recharts' active dot on hover or keyboard focus.
  const showDots = data.length <= 14;

  return (
    <ChartContainer config={config} className="aspect-[3/1] min-h-[260px] w-full">
      <Chart data={data} margin={{ left: 0, right: 8, top: 8, bottom: 0 }}>
        <CartesianGrid vertical={false} />
        <XAxis
          dataKey="label"
          tickLine={false}
          axisLine={false}
          tickMargin={8}
          interval="preserveStartEnd"
          minTickGap={12}
        />
        <YAxis
          tickLine={false}
          axisLine={false}
          tickMargin={8}
          tickFormatter={formatY}
          allowDecimals={!!formatY}
          width="auto"
        />
        <ChartTooltip
          isAnimationActive={false}
          content={
            <ChartTooltipContent
              className="max-w-52 gap-1 [&>div]:gap-1"
              labelFormatter={(label, payload) => {
                const row: T | undefined = payload[0]?.payload;
                if (!row || !("weekStart" in row)) return label;
                return row.partial
                  ? t(($) => $.weekly.partial_label, {
                      range: row.rangeLabel,
                      covered: row.daysCovered,
                    })
                  : row.rangeLabel;
              }}
              formatter={(value, name, item) => (
                <>
                  <span
                    className="size-2 rounded-sm"
                    style={{ background: item.color }}
                  />
                  <span className="text-muted-foreground">{labelOf(config, name)}</span>
                  <span className="ml-auto font-mono tabular-nums">
                    {typeof value === "number"
                      ? formatValue?.(value) ?? value.toLocaleString(locale)
                      : String(value)}
                  </span>
                </>
              )}
              footer={footer && ((payload) => {
                const row: T | undefined = payload[0]?.payload;
                if (!row) return null;
                const { label, value } = footer(row);
                return (
                  <div className="flex items-center justify-between gap-2 font-medium">
                    <span>{label}</span>
                    <span className="font-mono tabular-nums">{value}</span>
                  </div>
                );
              })}
            />
          }
        />
        {series.map((key, i) => {
          const color = `var(--color-${key})`;
          return mode === "line" ? (
            <Line
              key={key}
              dataKey={key}
              stroke={color}
              strokeWidth={2}
              isAnimationActive={false}
              dot={
                (showDots || weeks.length > 0) &&
                (({ cx, cy, index, payload }) => (
                  <circle
                    key={index}
                    cx={cx}
                    cy={cy}
                    r={payload.partial || data.length === 1 ? 3 : showDots ? 2 : 0}
                    fill={payload.partial ? "var(--card)" : color}
                    stroke={color}
                    strokeOpacity={payload.partial ? 0.5 : 1}
                    strokeWidth={2}
                  />
                ))
              }
            />
          ) : (
            <Bar
              key={key}
              dataKey={key}
              stackId="usage"
              fill={color}
              radius={i === series.length - 1 ? [3, 3, 0, 0] : 0}
              isAnimationActive={false}
            >
              {weeks.map((row) => (
                <Cell key={row.weekStart} fillOpacity={row.partial ? 0.5 : 1} />
              ))}
            </Bar>
          );
        })}
      </Chart>
    </ChartContainer>
  );
}

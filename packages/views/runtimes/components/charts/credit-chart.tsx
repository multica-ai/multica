import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from "recharts";
import { ChartContainer, ChartTooltip, ChartTooltipContent } from "@multica/ui/components/ui/chart";
import { useLocale } from "../../../i18n";
import { formatShortDate, weekStartIso } from "../../utils";
import type { RuntimeUsage } from "@multica/core/types";

type CreditRow = Pick<RuntimeUsage, "date" | "credits_micros">;

export function creditSeries(rows: readonly CreditRow[], weekly: boolean) {
  const buckets = new Map<string, number>();
  for (const row of rows) {
    if (row.credits_micros == null) continue;
    const date = weekly ? weekStartIso(row.date) : row.date;
    buckets.set(date, (buckets.get(date) ?? 0) + row.credits_micros);
  }
  return [...buckets.entries()]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([date, micros]) => ({ date, credits: micros / 1_000_000 }));
}

const config = { credits: { label: "Credit", color: "var(--chart-1)" } };

export function CreditChart({ rows, weekly }: { rows: readonly CreditRow[]; weekly: boolean }) {
  const locale = useLocale();
  const data = creditSeries(rows, weekly);
  if (!data.length) return <div className="py-12 text-center text-muted-foreground">—</div>;
  return (
    <ChartContainer className="aspect-[3/1] w-full" config={config}>
      <BarChart data={data}>
        <CartesianGrid vertical={false} />
        <XAxis dataKey="date" tickFormatter={formatShortDate} tickLine={false} axisLine={false} />
        <YAxis width="auto" tickLine={false} axisLine={false} />
        <ChartTooltip content={<ChartTooltipContent formatter={(value) =>
          `${Number(value).toLocaleString(locale, { maximumFractionDigits: 6 })} Credit`
        } />} />
        <Bar dataKey="credits" fill="var(--color-credits)" isAnimationActive={false} radius={[3, 3, 0, 0]} />
      </BarChart>
    </ChartContainer>
  );
}

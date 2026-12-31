import type { ReactNode } from "react";
import { Bar, BarChart, XAxis, YAxis } from "recharts";
import { ChartContainer } from "@multica/ui/components/ui/chart";
import { useLocale, useT } from "../../../i18n";
import type { CostByKey } from "../../utils";

// Align one label row with each category band. Keeping the labels in HTML
// preserves avatar interactions and lets the figures wrap below long names.
// The space below the list covers the x-axis and the chart's top offset.
const AXIS_HEIGHT = 28;

export function CostByChart({
  rows,
  renderKey,
}: {
  rows: CostByKey[];
  renderKey: (key: string) => ReactNode;
}) {
  const { t } = useT("runtimes");
  const locale = useLocale();
  if (!rows.length) {
    return (
      <p className="py-4 text-center text-caption text-muted-foreground">
        {t(($) => $.usage.empty_no_usage)}
      </p>
    );
  }
  const total = rows.reduce((sum, row) => sum + row.cost, 0);
  // Match the runtime's cent display, but keep sub-cent charges visible
  // and expose the full amount down to the provider's USD tick.
  const currency = { style: "currency", currency: "USD" } as const;
  const dollars = new Intl.NumberFormat(locale, currency);
  const exact = new Intl.NumberFormat(locale, {
    ...currency,
    maximumFractionDigits: 10,
  });
  const tokensLabel = t(($) => $.usage.daily_metric_tokens);
  const percent = new Intl.NumberFormat(locale, {
    style: "percent",
    maximumFractionDigits: 1,
  });
  return (
    <div className="@container relative">
      <ul className={total > 0 ? "pb-12 @md:pb-8" : "space-y-3"}>
        {rows.map((row) => (
          <li key={row.key} className={total > 0 ? "h-[68px] @md:h-14" : undefined}>
            <div className="grid grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-x-3 gap-y-0.5 text-caption tabular-nums text-muted-foreground @md:grid-cols-[minmax(0,1fr)_auto_4rem_auto]">
              <div className="col-span-3 min-w-0 text-foreground @md:col-span-1">
                {renderKey(row.key)}
              </div>
              <span className="truncate" title={row.tokens.toLocaleString(locale)}>
                {tokensLabel} {row.tokens.toLocaleString(locale)}
              </span>
              <span className="text-right">
                {percent.format(total > 0 ? row.cost / total : 0)}
              </span>
              <span
                className="text-right text-body font-medium text-foreground"
                title={exact.format(row.cost)}
              >
                {row.cost > 0 && row.cost < 0.01
                  ? exact.format(row.cost)
                  : dollars.format(row.cost)}
              </span>
            </div>
          </li>
        ))}
      </ul>
      {total > 0 && (
        <ChartContainer
          aria-hidden="true"
          config={{ cost: { color: "var(--chart-1)" } }}
          className="pointer-events-none absolute inset-0 top-5 aspect-auto @md:top-1"
        >
          <BarChart
            layout="vertical"
            data={rows}
            margin={{ top: 0, bottom: 0, left: 0, right: 0 }}
            accessibilityLayer={false}
          >
            <XAxis
              type="number"
              tickFormatter={(value: number) => `$${value}`}
              tickCount={5}
              height={AXIS_HEIGHT}
              tickLine={false}
              axisLine={false}
              interval="preserveStartEnd"
            />
            <YAxis type="category" dataKey="key" hide />
            <Bar
              dataKey="cost"
              fill="var(--color-cost)"
              background={{ fill: "var(--muted)", radius: 4 }}
              barSize={8}
              radius={4}
              isAnimationActive={false}
            />
          </BarChart>
        </ChartContainer>
      )}
    </div>
  );
}

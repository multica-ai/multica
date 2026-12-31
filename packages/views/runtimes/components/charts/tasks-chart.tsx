import { TrendChart, type ChartMode } from "./trend-chart";
import { useLocale, useT } from "../../../i18n";

export interface WeeklyTasksData {
  weekStart: string;
  weekEnd: string;
  label: string;
  rangeLabel: string;
  partial: boolean;
  daysCovered: number;
  completed: number;
  failed: number;
  cancelled: number;
}

export interface DailyTasksData {
  date: string;
  label: string;
  completed: number;
  failed: number;
  cancelled: number;
}

export function TasksChart({
  data,
  mode,
}: {
  data: DailyTasksData[] | WeeklyTasksData[];
  mode: ChartMode;
}) {
  const { t } = useT("usage");
  const { t: tRuntimes } = useT("runtimes");
  const locale = useLocale();
  return (
    <TrendChart<DailyTasksData | WeeklyTasksData>
      data={data}
      mode={mode}
      config={{
        completed: { label: t(($) => $.chart.completed), color: "var(--chart-1)" },
        cancelled: { label: t(($) => $.chart.cancelled), color: "var(--chart-3)" },
        failed: { label: t(($) => $.errors.header_failed), color: "var(--chart-5)" },
      }}
      footer={(row) => ({
        label: tRuntimes(($) => $.charts.tooltip_total),
        value: (row.completed + row.cancelled + row.failed).toLocaleString(locale),
      })}
    />
  );
}

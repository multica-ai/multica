import { TrendChart, type ChartMode } from "./trend-chart";
import { useT } from "../../../i18n";

export interface WeeklyTimeData {
  weekStart: string;
  weekEnd: string;
  label: string;
  rangeLabel: string;
  partial: boolean;
  daysCovered: number;
  totalSeconds: number;
}

export interface DailyTimeData {
  date: string;
  label: string;
  totalSeconds: number;
}

export function TimeChart({
  data,
  mode,
  formatDuration,
}: {
  data: DailyTimeData[] | WeeklyTimeData[];
  mode: ChartMode;
  formatDuration: (seconds: number) => string;
}) {
  const { t } = useT("usage");
  return (
    <TrendChart<DailyTimeData | WeeklyTimeData>
      data={data}
      mode={mode}
      config={{
        totalSeconds: { label: t(($) => $.daily.metric_time), color: "var(--chart-1)" },
      }}
      formatY={formatDuration}
      formatValue={formatDuration}
    />
  );
}

import { TrendChart, type ChartMode } from "./trend-chart";
import { useT } from "../../../i18n";
import {
  activeFailureClasses,
  formatRate,
  useFailureClassConfig,
  type FailureBucketTotals,
  type FailureClassCounts,
} from "./failure-class-visuals";

export interface WeeklyErrorsData extends FailureClassCounts, FailureBucketTotals {
  weekStart: string;
  weekEnd: string;
  label: string;
  rangeLabel: string;
  partial: boolean;
  daysCovered: number;
}

export interface DailyErrorsData extends FailureClassCounts, FailureBucketTotals {
  date: string;
  label: string;
}

export function ErrorsChart({
  data,
  mode,
}: {
  data: DailyErrorsData[] | WeeklyErrorsData[];
  mode: ChartMode;
}) {
  const { t } = useT("usage");
  const config = useFailureClassConfig();
  // Plot counts. The rate belongs in the tooltip, where a single failed
  // run in a quiet bucket cannot dwarf a spike in absolute failures.
  return (
    <TrendChart<DailyErrorsData | WeeklyErrorsData>
      data={data}
      mode={mode}
      config={config}
      series={activeFailureClasses(data)}
      footer={(row) => ({
        label: t(($) => $.errors.tooltip_rate),
        value: formatRate(row.failed, row.total),
      })}
    />
  );
}

"use client";

import { useT } from "../../i18n";
import type { ChartMode } from "../../runtimes/components/charts";
import { Segmented } from "./dashboard-shared";

export function ChartModeSegmented({
  value,
  onChange,
}: {
  value: ChartMode;
  onChange: (mode: ChartMode) => void;
}) {
  const { t } = useT("usage");
  return (
    <Segmented<ChartMode>
      label={t(($) => $.chart.type)}
      value={value}
      onChange={onChange}
      options={[
        { label: t(($) => $.chart.bar), value: "bar" },
        { label: t(($) => $.chart.line), value: "line" },
      ]}
    />
  );
}

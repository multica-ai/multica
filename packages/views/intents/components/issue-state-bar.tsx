"use client";

import { barSegments, type BarSegmentKey } from "@multica/core/intents";
import type { IntentCounts } from "@multica/core/types";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";

/**
 * Fill per state, from the app's semantic tokens: the order in
 * BAR_SEGMENT_ORDER keeps red and yellow apart, and every part is named with
 * its count in the legend, so no state is told by color alone.
 */
export const SEGMENT_FILL: Record<BarSegmentKey, string> = {
  done_7d: "bg-success",
  in_review: "bg-info",
  in_progress: "bg-warning",
  todo: "bg-muted-foreground/40",
  blocked: "bg-destructive",
};

/**
 * A thin segmented bar of an intent's issues by state, with its legend. Parts
 * at zero draw nothing and leave the legend; with no issues at all the bar is
 * not drawn (no empty tiles).
 */
export function IssueStateBar({ counts, className }: { counts: IntentCounts; className?: string }) {
  const { t } = useT("intents");
  const segments = barSegments(counts);
  if (segments.length === 0) return null;
  const labelOf = (key: BarSegmentKey) => t(($) => $.bar.segments[key]);
  const description = segments
    .map((segment) => t(($) => $.bar.aria, { label: labelOf(segment.key), n: segment.value }))
    .join(", ");
  return (
    <div className={cn("flex flex-col gap-1.5", className)}>
      <div
        role="img"
        aria-label={`${t(($) => $.bar.label)}: ${description}`}
        className="flex h-2 w-full gap-0.5 overflow-hidden rounded-full"
      >
        {segments.map((segment) => (
          <span
            key={segment.key}
            className={cn("h-full min-w-1 first:rounded-l-full last:rounded-r-full", SEGMENT_FILL[segment.key])}
            style={{ flexGrow: segment.value, flexBasis: 0 }}
          />
        ))}
      </div>
      <ul className="flex flex-wrap gap-x-3 gap-y-1 text-caption text-muted-foreground" aria-hidden="true">
        {segments.map((segment) => (
          <li key={segment.key} className="flex items-center gap-1.5">
            <span className={cn("size-2 shrink-0 rounded-full", SEGMENT_FILL[segment.key])} />
            <span>{labelOf(segment.key)}</span>
            <span className="tabular-nums text-foreground">{segment.value}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}

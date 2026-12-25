import { createContext, useContext, useMemo } from "react";
import { cn } from "@multica/ui/lib/utils";
import type { InboxItem } from "@multica/core/types";
import { useT } from "../../i18n";
import { workingEntryTime, type V1InboxWorkingEntry } from "./v1-inbox-sections";

export const InboxTimeSamples = createContext("");

export function useTimeAgo(minimumMinutes: 0 | 1 = 0) {
  const { t } = useT("inbox");
  return (dateStr: string): string => {
    const diff = Date.now() - new Date(dateStr).getTime();
    const minutes = Math.max(minimumMinutes, Math.floor(diff / 60_000));
    if (minutes < 1) return t(($) => $.list.time.just_now);
    if (minutes < 60) return t(($) => $.list.time.minutes, { count: minutes });
    const hours = Math.floor(minutes / 60);
    if (hours < 24) return t(($) => $.list.time.hours, { count: hours });
    const days = Math.floor(hours / 24);
    return t(($) => $.list.time.days, { count: days });
  };
}

// Minutes and hours have at most two digits. Only longer day counts
// need to widen the column across the loaded rows.
export function useInboxTimeSamples(
  items: readonly InboxItem[],
  updates?: readonly InboxItem[],
  working?: readonly V1InboxWorkingEntry[],
) {
  const { t } = useT("inbox");
  return useMemo(() => {
    const now = Date.now();
    let days = 99;
    function include(timestamp: string) {
      const age = now - Date.parse(timestamp);
      if (age >= 86_400_000) days = Math.max(days, Math.floor(age / 86_400_000));
    }
    for (const item of items) include(item.created_at);
    for (const item of updates ?? []) include(item.created_at);
    for (const entry of working ?? []) include(workingEntryTime(entry));

    return [
      t(($) => $.list.time.minutes, { count: 59 }),
      t(($) => $.list.time.hours, { count: 23 }),
      t(($) => $.list.time.days, { count: days }),
    ].join("\n");
  }, [items, updates, working, t]);
}

// The zero-height lines let the browser pick the widest localized sample
// in the row's font, without adding text to the accessibility tree.
export function InboxRowTime({
  createdAt,
  className,
}: {
  createdAt: string;
  className?: string;
}) {
  // Keep the column stable on arrival and after the first minute, even
  // in languages where "just now" is wider than any minute label.
  const timeAgo = useTimeAgo(1);
  return (
    <span
      data-time-samples={useContext(InboxTimeSamples)}
      className={cn(
        "shrink-0 whitespace-nowrap text-right text-caption tabular-nums text-muted-foreground after:invisible after:block after:h-0 after:overflow-hidden after:whitespace-pre after:content-[attr(data-time-samples)]",
        className,
      )}
    >
      {timeAgo(createdAt)}
    </span>
  );
}

import { createContext, useContext, useMemo } from "react";
import type { InboxItem } from "@multica/core/types";
import { useT } from "../../i18n";
import { workingEntryTime, type V1InboxWorkingEntry } from "./v1-inbox-sections";

export const InboxTimeSamples = createContext("");

// Minutes and hours have at most two digits. Only reserve extra space for
// "just now" or longer day counts when the list actually contains them.
export function useInboxTimeSamples(
  items: readonly InboxItem[],
  updates?: readonly InboxItem[],
  working?: readonly V1InboxWorkingEntry[],
) {
  const { t } = useT("inbox");
  return useMemo(() => {
    const now = Date.now();
    let justNow = false;
    let days = 99;
    function include(timestamp: string) {
      const age = now - Date.parse(timestamp);
      if (age < 60_000) justNow = true;
      if (age >= 86_400_000) days = Math.max(days, Math.floor(age / 86_400_000));
    }
    for (const item of items) include(item.created_at);
    for (const item of updates ?? []) include(item.created_at);
    for (const entry of working ?? []) include(workingEntryTime(entry));

    return [
      t(($) => $.list.time.minutes, { count: 59 }),
      t(($) => $.list.time.hours, { count: 23 }),
      t(($) => $.list.time.days, { count: days }),
      justNow && t(($) => $.list.time.just_now),
    ].filter(Boolean).join("\n");
  }, [items, updates, working, t]);
}

// The zero-height lines let the browser pick the widest localized sample
// in the row's font, without adding text to the accessibility tree.
export function InboxRowTime({ children }: { children: string }) {
  return (
    <span
      data-time-samples={useContext(InboxTimeSamples)}
      className="shrink-0 whitespace-nowrap text-right text-caption tabular-nums text-muted-foreground after:invisible after:block after:h-0 after:overflow-hidden after:whitespace-pre after:content-[attr(data-time-samples)]"
    >
      {children}
    </span>
  );
}

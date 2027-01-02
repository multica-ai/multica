"use client";

import { useId, type KeyboardEvent } from "react";
import { motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { AlarmClock, Archive, Check, Hourglass, Inbox } from "@multica/ui/icons";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { UI_INDICATOR_SPRING } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { FoldingTabs, type FoldingTabItem } from "../../common/folding-tabs";
import { useT } from "../../i18n";
import type { InboxTab } from "./inbox-view";

const TABS: readonly InboxTab[] = ["inbox", "snoozed", "archived"];
const TABS_WITH_WAITING: readonly InboxTab[] = ["inbox", "waiting", "snoozed", "archived"];

const TAB_ICONS: Record<InboxTab, typeof Inbox> = {
  inbox: Inbox,
  waiting: Hourglass,
  snoozed: AlarmClock,
  archived: Archive,
};

/**
 * The Inbox's lists as tabs: the live Inbox with its unread count, the issues
 * snoozed out of it with theirs, and the archive; Multica 1.0 adds the issues
 * waiting to resume. The Work panel's Inbox section shows them in its header;
 * the Inbox page, in its own.
 *
 * In the section header only the open tab carries its name: the others are
 * icons named by a tooltip, so at the panel's default width no label is cut
 * down to its first letter. The unread and waiting counts stay on their
 * icons; the snoozed count moves into its tooltip. On a switch the highlight
 * slides to the new tab while its name unfolds and the old one folds back
 * into its icon, so the name visibly moves where it went. Four names do not
 * fit a phone's header either, so with Waiting its tabs fold the same way, at
 * a size a finger can hit and with every count shown.
 */
export function InboxTabs({
  tab,
  onSelect,
  onPrefetch,
  unread,
  needsMeCaughtUp,
  waiting,
  snoozed,
  expanded,
  size = "section",
  inboxLabel,
  className,
}: {
  tab: InboxTab;
  onSelect: (tab: InboxTab) => void;
  /** Called when a tab is pointed at or focused, so its list can load before the click. */
  onPrefetch?: (tab: InboxTab) => void;
  /** Left out (or 0) to show no count. */
  unread?: number;
  /** Set only alongside Updates. A read request still needs attention, even with no unread count. */
  needsMeCaughtUp?: boolean;
  /** Left out to have no Waiting tab; 0 shows the tab without a count. */
  waiting?: number;
  snoozed?: number;
  /** Set when selecting the open tab again collapses the list it heads. */
  expanded?: boolean;
  /** `section` for the Work panel's header, `page` for a page header. */
  size?: "section" | "page";
  /** Optional override for the primary Inbox tab label (e.g. "Needs me" in Multica 1.0). */
  inboxLabel?: string;
  className?: string;
}) {
  const { t } = useT("inbox");
  const reduceMotion = useReducedMotion();
  const pageIndicatorId = useId();
  const section = size === "section";
  const tabs = waiting === undefined ? TABS : TABS_WITH_WAITING;
  const folds = section || waiting !== undefined;
  const labels: Record<InboxTab, string> = {
    inbox: inboxLabel ?? t(($) => $.page.title),
    waiting: t(($) => $.list.waiting_title),
    snoozed: t(($) => $.list.snoozed_title),
    archived: t(($) => $.list.archived_title),
  };
  const counts: Partial<Record<InboxTab, number>> = { inbox: unread, waiting, snoozed };

  if (folds) {
    const items: FoldingTabItem<InboxTab>[] = tabs.map((id) => {
      const active = id === tab;
      const count = counts[id] ?? 0;
      const countStays = id === "inbox" || id === "waiting" || !section;
      const countClass = cn(
        "shrink-0 tabular-nums",
        id === "inbox" ? "text-brand" : "text-faint-foreground",
      );
      const reserveCheck = id === "inbox" && active && needsMeCaughtUp !== undefined;
      const caughtUp = reserveCheck && needsMeCaughtUp && count === 0;
      const showCount = !reserveCheck && count > 0;
      return {
        id,
        label: labels[id],
        icon: TAB_ICONS[id],
        tooltip: count > 0 ? `${labels[id]} · ${count}` : labels[id],
        labelSuffix:
          !countStays && showCount ? (
            <span className={cn(countClass, "ml-0.5 pr-0.5")}>{count}</span>
          ) : undefined,
        trailing: reserveCheck ? (
          // One slot for a digit, a read-but-pending request, or the check.
          <span className={cn(countClass, "relative grid min-w-4 place-items-center")}>
            {count > 0 && count}
            <Check
              aria-hidden="true"
              className={cn(
                "absolute size-4 text-success",
                caughtUp ? "opacity-100" : "opacity-0",
                caughtUp && !reduceMotion && "transition-opacity duration-150 ease-ui-out",
              )}
            />
          </span>
        ) : countStays && showCount ? (
          <span className={cn(countClass, active ? "px-0.5" : "ml-1")}>
            {count}
          </span>
        ) : undefined,
        buttonProps: {
          "data-inbox-tab": id,
          "aria-description": caughtUp ? t(($) => $.list.needs_me_caught_up) : undefined,
          "aria-expanded": active ? expanded : undefined,
        },
      };
    });

    return (
      <FoldingTabs
        items={items}
        value={tab}
        onSelect={onSelect}
        onPrefetch={onPrefetch}
        ariaLabel={labels.inbox}
        size={section ? "sm" : "lg"}
        className={cn(section ? "-ml-1.5" : "-ml-2", className)}
      />
    );
  }

  // Arrow keys move between the tabs, as a tab list's do.
  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
    event.preventDefault();
    const at = tabs.indexOf(tab) + (event.key === "ArrowRight" ? 1 : -1);
    const next = tabs[(at + tabs.length) % tabs.length]!;
    onSelect(next);
    event.currentTarget
      .querySelector<HTMLElement>(`[data-inbox-tab="${next}"]`)
      ?.focus();
  };

  return (
    <div
      role="tablist"
      aria-label={labels.inbox}
      onKeyDown={onKeyDown}
      className={cn("relative -ml-2 flex min-w-0 items-center gap-0.5", className)}
    >
      {tabs.map((id) => {
        const active = id === tab;
        const count = counts[id] ?? 0;
        const countClass = cn(
          "shrink-0 tabular-nums",
          id === "inbox" ? "text-brand" : "text-faint-foreground",
        );
        const reserveCheck = id === "inbox" && active && needsMeCaughtUp !== undefined;
        const caughtUp = reserveCheck && needsMeCaughtUp && count === 0;
        const showCount = !reserveCheck && count > 0;
        return (
          <button
            key={id}
            type="button"
            role="tab"
            data-inbox-tab={id}
            aria-selected={active}
            aria-description={caughtUp ? t(($) => $.list.needs_me_caught_up) : undefined}
            aria-expanded={active ? expanded : undefined}
            tabIndex={active ? 0 : -1}
            onClick={() => onSelect(id)}
            onPointerEnter={onPrefetch && !active ? () => onPrefetch(id) : undefined}
            onFocus={onPrefetch && !active ? () => onPrefetch(id) : undefined}
            className={cn(
              "relative flex h-7 items-center gap-1 rounded-md px-2 outline-none transition-colors focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
              active ? "min-w-0" : "shrink-0",
              active
                ? "text-foreground"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            {active && (
              <motion.span
                layoutId={pageIndicatorId}
                transition={reduceMotion ? { duration: 0 } : UI_INDICATOR_SPRING}
                aria-hidden="true"
                data-slot="inbox-tab-indicator"
                className="pointer-events-none absolute inset-0 rounded-md bg-surface-selected"
              />
            )}
            <span className="relative z-10 truncate">{labels[id]}</span>
            {showCount && (
              <NumberFlow
                value={count}
                format={{ maximumFractionDigits: 0 }}
                className={cn("relative z-10", countClass)}
              />
            )}
            {reserveCheck && (
              // One slot for a digit, a read-but-pending request, or the check.
              <span className={cn(countClass, "relative grid min-w-4 place-items-center")}>
                {count > 0 && count}
                <Check
                  aria-hidden="true"
                  className={cn(
                    "absolute size-4 text-success",
                    caughtUp ? "opacity-100" : "opacity-0",
                    caughtUp && !reduceMotion && "transition-opacity duration-150 ease-ui-out",
                  )}
                />
              </span>
            )}
          </button>
        );
      })}
    </div>
  );
}

"use client";

import { useId, type KeyboardEvent } from "react";
import { motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { AlarmClock, Archive, Inbox } from "@multica/ui/icons";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { UI_INDICATOR_SPRING } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { FoldingTabs, type FoldingTabItem } from "../../common/folding-tabs";
import { useT } from "../../i18n";
import type { InboxTab } from "./inbox-view";

const TABS: readonly InboxTab[] = ["inbox", "snoozed", "archived"];

const TAB_ICONS: Record<InboxTab, typeof Inbox> = {
  inbox: Inbox,
  snoozed: AlarmClock,
  archived: Archive,
};

/**
 * The Inbox's three lists as tabs: the live Inbox with its unread count, the
 * issues snoozed out of it with theirs, and the archive. The Work panel's
 * Inbox section shows them in its header; a phone's Inbox page, in its own.
 *
 * In the section header only the open tab carries its name: the other two are
 * icons named by a tooltip, so at the panel's default width no label is cut
 * down to its first letter. The unread count stays on the Inbox
 * icon; the snoozed count moves into its tooltip. On a switch the highlight
 * slides to the new tab while its name unfolds and the old one folds back
 * into its icon, so the name visibly moves where it went.
 */
export function InboxTabs({
  tab,
  onSelect,
  onPrefetch,
  unread,
  snoozed,
  expanded,
  size = "section",
  className,
}: {
  tab: InboxTab;
  onSelect: (tab: InboxTab) => void;
  /** Called when a tab is pointed at or focused, so its list can load before the click. */
  onPrefetch?: (tab: InboxTab) => void;
  /** Left out (or 0) to show no count. */
  unread?: number;
  snoozed?: number;
  /** Set when selecting the open tab again collapses the list it heads. */
  expanded?: boolean;
  /** `section` for the Work panel's header, `page` for a page header. */
  size?: "section" | "page";
  className?: string;
}) {
  const { t } = useT("inbox");
  const reduceMotion = useReducedMotion();
  const pageIndicatorId = useId();
  const labels: Record<InboxTab, string> = {
    inbox: t(($) => $.page.title),
    snoozed: t(($) => $.list.snoozed_title),
    archived: t(($) => $.list.archived_title),
  };
  const counts: Partial<Record<InboxTab, number>> = { inbox: unread, snoozed };

  if (size === "section") {
    const items: FoldingTabItem<InboxTab>[] = TABS.map((id) => {
      const active = id === tab;
      const count = counts[id] ?? 0;
      const countClass = cn(
        "shrink-0 tabular-nums",
        id === "inbox" ? "text-brand" : "text-faint-foreground",
      );
      return {
        id,
        label: labels[id],
        icon: TAB_ICONS[id],
        tooltip: count > 0 ? `${labels[id]} · ${count}` : labels[id],
        labelSuffix:
          id !== "inbox" && count > 0 ? (
            <span className={cn(countClass, "ml-0.5 pr-0.5")}>{count}</span>
          ) : undefined,
        trailing:
          id === "inbox" && count > 0 ? (
            <span className={cn(countClass, active ? "px-0.5" : "ml-1")}>
              {count}
            </span>
          ) : undefined,
        buttonProps: {
          "data-inbox-tab": id,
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
        size="sm"
        className={cn("-ml-1.5", className)}
      />
    );
  }

  // Arrow keys move between the tabs, as a tab list's do.
  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
    event.preventDefault();
    const at = TABS.indexOf(tab) + (event.key === "ArrowRight" ? 1 : -1);
    const next = TABS[(at + TABS.length) % TABS.length]!;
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
      {TABS.map((id) => {
        const active = id === tab;
        const count = counts[id] ?? 0;
        const countClass = cn(
          "shrink-0 tabular-nums",
          id === "inbox" ? "text-brand" : "text-faint-foreground",
        );
        return (
          <button
            key={id}
            type="button"
            role="tab"
            data-inbox-tab={id}
            aria-selected={active}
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
            {count > 0 && (
              <NumberFlow
                value={count}
                format={{ maximumFractionDigits: 0 }}
                className={cn("relative z-10", countClass)}
              />
            )}
          </button>
        );
      })}
    </div>
  );
}

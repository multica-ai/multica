import { isScaleCheaperThan } from "@multica/core/billing";
import type {
  WorkspacePlanLimits,
  WorkspaceSubscriptionPrices,
} from "@multica/core/types";
import { TIME_RANGES, type TimeRange, type TimeRangeOption } from "./components/dashboard-shared";

/**
 * Plan-limited dashboard ranges (MUL-9490).
 *
 * `maxDays` is the enforced history limit, null for none. A range longer than
 * it is locked in the menu, and the page reads the longest range that fits.
 */

/** Whether the plan covers a range. */
export function isRangeAllowed(days: TimeRange, maxDays: number | null): boolean {
  return maxDays === null || days <= maxDays;
}

/**
 * The range the page reads: the selection when it is offered and the plan
 * covers it, otherwise the longest offered range that fits. Derived on every render and never written back,
 * so a plan change moves the page and an upgrade restores the selection.
 */
export function effectiveRange(
  selected: TimeRange,
  maxDays: number | null,
  ranges: readonly TimeRangeOption[] = TIME_RANGES,
): TimeRange {
  const offered = ranges.some((r) => r.days === selected);
  if (offered && isRangeAllowed(selected, maxDays)) return selected;
  let best: TimeRange = TIME_RANGES[0].days;
  for (const range of ranges) {
    if (range.days <= (maxDays ?? Infinity) && range.days > best) best = range.days;
  }
  return best;
}

export type UpgradePlan = "pro" | "business" | "scale";

/**
 * The cheapest paid plan whose history covers a range, from the limits Cloud
 * enforces. Null when the limits are unknown or no plan covers it, so the menu
 * shows only the lock rather than pointing at a plan that may be wrong.
 */
export function planForRange(
  days: TimeRange,
  planLimits: WorkspacePlanLimits | null | undefined,
  options?: {
    prices?: WorkspaceSubscriptionPrices | null;
    humanMembers?: number | null;
  },
): UpgradePlan | null {
  if (!planLimits) return null;
  const proLimit = planLimits.pro.dashboardHistoryDays;
  if (proLimit !== null && proLimit >= days) return "pro";
  const businessLimit = planLimits.business.dashboardHistoryDays;
  const scaleLimit = planLimits.scale?.dashboardHistoryDays ?? null;
  const businessCovers = businessLimit !== null && businessLimit >= days;
  const scaleCovers = scaleLimit !== null && scaleLimit >= days;
  if (businessCovers) {
    if (
      scaleCovers &&
      options?.prices &&
      typeof options.humanMembers === "number" &&
      options.humanMembers > 0 &&
      isScaleCheaperThan("business", options.prices, "year", options.humanMembers)
    ) {
      return "scale";
    }
    return "business";
  }
  if (scaleCovers) return "scale";
  return null;
}

/**
 * The first calendar day the plan lets the page read, as an ISO date, or null
 * when nothing is enforced. `today` is today's ISO date in the viewing zone.
 */
export function earliestReadableDay(
  today: string,
  maxDays: number | null,
  addDays: (iso: string, delta: number) => string,
): string | null {
  return maxDays === null ? null : addDays(today, -(maxDays - 1));
}

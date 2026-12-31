import type {
  WorkspaceSubscriptionInterval,
  WorkspaceSubscriptionPaidPlan,
  WorkspaceSubscriptionPrice,
  WorkspaceSubscriptionPrices,
} from "../types";

export const PAID_PLAN_RANK: Record<WorkspaceSubscriptionPaidPlan, number> = {
  pro: 1,
  business: 2,
  scale: 3,
};

export function isPaidPlan(plan: string): plan is WorkspaceSubscriptionPaidPlan {
  return plan === "pro" || plan === "business" || plan === "scale";
}

/** Scale bills a flat workspace price (quantity 1), never per seat. */
export function isFlatRatePlan(plan: string): boolean {
  return plan === "scale";
}

/** Paid plans currently priced by Cloud, in display order. */
export function availablePaidPlans(
  prices: WorkspaceSubscriptionPrices | null | undefined,
): readonly WorkspaceSubscriptionPaidPlan[] {
  return prices?.scale ? ["pro", "business", "scale"] : ["pro", "business"];
}

export function planPriceFor(
  plan: WorkspaceSubscriptionPaidPlan,
  prices: WorkspaceSubscriptionPrices | null | undefined,
  interval: WorkspaceSubscriptionInterval,
): WorkspaceSubscriptionPrice | null {
  if (!prices) return null;
  if (plan === "scale") return prices.scale?.[interval] ?? null;
  return prices[plan][interval];
}

/**
 * Total recurring price in minor currency units for `seats` people at `interval`.
 * Per-seat plans multiply by `max(seats, 1)`; Scale is flat regardless of headcount.
 */
export function planTotalMinorAmount(
  plan: WorkspaceSubscriptionPaidPlan,
  prices: WorkspaceSubscriptionPrices | null | undefined,
  interval: WorkspaceSubscriptionInterval,
  seats: number,
): { amount: number; currency: string } | null {
  const price = planPriceFor(plan, prices, interval);
  if (!price) return null;
  const multiplier = isFlatRatePlan(plan) ? 1 : Math.max(1, Math.floor(seats));
  return {
    amount: price.unitAmount * multiplier,
    currency: price.currency,
  };
}

/**
 * Total price expressed per month in minor currency units. For yearly prices
 * that divide cleanly by 12, returns the monthly equivalent total; otherwise
 * returns null so callers display the yearly total without rounding drift.
 */
export function planMonthlyTotalMinorAmount(
  plan: WorkspaceSubscriptionPaidPlan,
  prices: WorkspaceSubscriptionPrices | null | undefined,
  interval: WorkspaceSubscriptionInterval,
  seats: number,
): { amount: number; currency: string } | null {
  const price = planPriceFor(plan, prices, interval);
  if (!price || price.intervalCount !== 1) return null;
  const perPeriod =
    interval === "year"
      ? price.unitAmount % 12 === 0
        ? price.unitAmount / 12
        : null
      : price.unitAmount;
  if (perPeriod === null) return null;
  const multiplier = isFlatRatePlan(plan) ? 1 : Math.max(1, Math.floor(seats));
  return {
    amount: perPeriod * multiplier,
    currency: price.currency,
  };
}

/**
 * Compares computed totals from Cloud's live prices rather than hardcoding
 * seat thresholds: returns true strictly when Scale costs less than `plan`
 * for `seats` members at `interval`.
 */
export function isScaleCheaperThan(
  plan: "pro" | "business",
  prices: WorkspaceSubscriptionPrices | null | undefined,
  interval: WorkspaceSubscriptionInterval,
  seats: number,
): boolean {
  const scaleTotal = planTotalMinorAmount("scale", prices, interval, seats);
  const otherTotal = planTotalMinorAmount(plan, prices, interval, seats);
  if (!scaleTotal || !otherTotal || scaleTotal.currency !== otherTotal.currency) {
    return false;
  }
  return scaleTotal.amount < otherTotal.amount;
}

/**
 * Recommended tier for checkout and trial-ended prompts (MUL-11754):
 * compares Business vs Scale only (identical features). Defaults to Business;
 * switches to Scale as soon as Scale's flat total is cheaper than Business.
 */
export function recommendedFeaturedPlan(
  prices: WorkspaceSubscriptionPrices | null | undefined,
  interval: WorkspaceSubscriptionInterval,
  seats: number,
): "business" | "scale" {
  return isScaleCheaperThan("business", prices, interval, seats)
    ? "scale"
    : "business";
}

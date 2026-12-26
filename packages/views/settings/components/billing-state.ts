import {
  PAID_PLAN_RANK,
  availablePaidPlans,
  isPaidPlan,
} from "@multica/core/billing";
import type {
  AutopilotQuotaUsage,
  WorkspaceSubscriptionEntitlements,
  WorkspaceSubscriptionPaidPlan,
  WorkspaceSubscriptionPrice,
  WorkspaceSubscriptionPrices,
  WorkspaceSubscriptionSummary,
} from "@multica/core/types";

export type AutopilotUsageView =
  | { kind: "unlimited" }
  | { kind: "unavailable" }
  | {
      kind: "metered";
      used: number;
      reserved: number;
      total: number;
      limit: number;
      progress: number;
      reached: boolean;
      resetAt: string;
    };

/**
 * Quota admission counts completed and reserved runs. Keep reserved work
 * visible so the progress bar matches the server's blocking decision for a
 * limited workspace. Observe never blocks a run, so the server sends no
 * reached decision and the limit never reads as hit.
 *
 * The limit is the entitlement's, as for storage and app calls: Cloud just
 * computed it for the current plan, add-on runs included, while the usage read
 * can still carry a policy cached before an upgrade.
 */
export function resolveAutopilotUsage(
  entitlements: WorkspaceSubscriptionEntitlements,
  usage: AutopilotQuotaUsage | undefined,
  failed: boolean,
): AutopilotUsageView {
  const { mode, limit } = entitlements.limits.autopilotRuns;
  if (mode === "unlimited") return { kind: "unlimited" };

  if (!failed && usage !== undefined && usage.action !== "off") {
    const { used, reserved, total, reset_at: resetAt } = usage;
    if (
      used !== null &&
      reserved !== null &&
      total !== null &&
      (usage.action === "observe" || usage.reached !== null) &&
      resetAt !== null &&
      used >= 0 &&
      reserved >= 0 &&
      limit >= 0 &&
      Number.isFinite(used) &&
      Number.isFinite(reserved) &&
      Number.isFinite(total) &&
      Number.isFinite(limit)
    ) {
      const progress =
        limit === 0
          ? 100
          : Math.min(100, Math.max(0, (total / limit) * 100));

      return {
        kind: "metered",
        used,
        reserved,
        total,
        limit,
        progress,
        reached: usage.action !== "observe" && total >= limit,
        resetAt,
      };
    }
  }

  return { kind: "unavailable" };
}

export function hasActiveWorkspaceSeatCapacity(
  summary: WorkspaceSubscriptionSummary | null | undefined,
): boolean {
  return summary?.seatCapacity != null;
}

/**
 * All paid plans an active subscription can switch to, or empty when Cloud
 * does not offer a switch. The plan already scheduled for the next period is
 * left out. Scale is included once Cloud prices it (or when
 * the workspace is already on Scale).
 */
export function resolvePlanChangeTargets(
  summary: WorkspaceSubscriptionSummary | null | undefined,
  prices?: WorkspaceSubscriptionPrices | null,
): WorkspaceSubscriptionPaidPlan[] {
  if (summary?.availableActions.changePlan !== true) return [];
  const current = summary.entitlement.plan;
  if (!isPaidPlan(current)) return [];
  const pool: readonly WorkspaceSubscriptionPaidPlan[] =
    current === "scale"
      ? ["pro", "business", "scale"]
      : availablePaidPlans(prices);
  return pool.filter(
    (plan) =>
      plan !== current && plan !== summary.scheduledPlanChange?.targetPlan,
  );
}

/**
 * Primary direct-switch target for the summary header button, or null when
 * Cloud does not offer a switch. On Scale (two lower tiers), users pick the
 * target via Compare plans.
 */
export function resolvePlanChangeTarget(
  summary: WorkspaceSubscriptionSummary | null | undefined,
): WorkspaceSubscriptionPaidPlan | null {
  if (summary?.availableActions.changePlan !== true) return null;
  switch (summary.entitlement.plan) {
    case "pro":
      return "business";
    case "business":
      // Already scheduled: the card offers to keep Business instead.
      return summary.scheduledPlanChange?.targetPlan === "pro" ? null : "pro";
    default:
      return null;
  }
}

export function isPlanUpgrade(
  currentPlan: string,
  targetPlan: WorkspaceSubscriptionPaidPlan,
): boolean {
  if (!isPaidPlan(currentPlan)) return true;
  return PAID_PLAN_RANK[targetPlan] > PAID_PLAN_RANK[currentPlan];
}

/**
 * A yearly per-seat price expressed per month, in minor units. Returns null
 * when the yearly amount does not divide evenly into twelve minor-unit
 * months, so the caller shows the yearly amount instead of a rounded one.
 */
export function yearlyPriceMonthlyEquivalent(
  price: WorkspaceSubscriptionPrice,
): number | null {
  if (price.interval !== "year" || price.intervalCount !== 1) return null;
  return price.unitAmount % 12 === 0 ? price.unitAmount / 12 : null;
}

/**
 * Applies a percent-off coupon to a minor-unit price. Returns null when the
 * discount is out of range or would not reduce the amount.
 */
export function discountedMinorAmount(
  amount: number,
  percentOff: number,
): number | null {
  if (
    !Number.isFinite(amount) ||
    !Number.isFinite(percentOff) ||
    percentOff <= 0 ||
    percentOff >= 100
  ) {
    return null;
  }
  const discounted = Math.round((amount * (100 - percentOff)) / 100);
  return discounted > 0 && discounted < amount ? discounted : null;
}

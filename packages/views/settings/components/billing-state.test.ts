// @vitest-environment node

import { describe, expect, it } from "vitest";
import type {
  AutopilotQuotaUsage,
  WorkspaceSubscriptionEntitlements,
  WorkspaceSubscriptionSummary,
} from "@multica/core/types";
import {
  discountedMinorAmount,
  hasActiveWorkspaceSeatCapacity,
  isPlanUpgrade,
  resolveAutopilotUsage,
  resolvePlanChangeTarget,
  resolvePlanChangeTargets,
  yearlyPriceMonthlyEquivalent,
} from "./billing-state";
import { formatLaunchDiscountLabel } from "../../billing/launch-offer";

const freeEntitlements: WorkspaceSubscriptionEntitlements = {
  workspaceId: "workspace-1",
  plan: "free",
  status: "inactive",
  seats: 3,
  limits: {
    autopilotRuns: { mode: "limited", limit: 7 },
  },
  currentPeriodEnd: null,
  snapshotExpiresAt: null,
  version: 1,
};

const quotaUsage: AutopilotQuotaUsage = {
  action: "enforce",
  used: 3,
  reserved: 2,
  total: 5,
  limit: 7,
  reached: false,
  period_start: "2030-01-01T00:00:00Z",
  period_end: "2030-02-01T00:00:00Z",
  reset_at: "2030-02-01T00:00:00Z",
  blocked_counts: {},
};

describe("resolveAutopilotUsage", () => {
  it("counts reserved runs toward progress and the reached decision", () => {
    expect(
      resolveAutopilotUsage(freeEntitlements, quotaUsage, false),
    ).toEqual({
      kind: "metered",
      used: 3,
      reserved: 2,
      total: 5,
      limit: 7,
      progress: 500 / 7,
      reached: false,
      resetAt: "2030-02-01T00:00:00Z",
    });

    expect(
      resolveAutopilotUsage(
        freeEntitlements,
        { ...quotaUsage, used: 5, total: 7, reached: true },
        false,
      ),
    ).toMatchObject({ total: 7, reached: true, progress: 100 });
  });

  it("renders the server's explicit unlimited mode", () => {
    expect(
      resolveAutopilotUsage(
        {
          ...freeEntitlements,
          limits: {
            ...freeEntitlements.limits,
            autopilotRuns: { mode: "unlimited", limit: null },
          },
        },
        undefined,
        true,
      ),
    ).toEqual({ kind: "unlimited" });
  });

  it("does not turn missing or disabled limited usage into zero or unlimited", () => {
    expect(
      resolveAutopilotUsage(freeEntitlements, undefined, true),
    ).toEqual({ kind: "unavailable" });
    expect(
      resolveAutopilotUsage(
        freeEntitlements,
        {
          ...quotaUsage,
          action: "off",
          used: null,
          reserved: null,
          total: null,
          limit: null,
          reached: null,
          reset_at: null,
        },
        false,
      ),
    ).toEqual({ kind: "unavailable" });
  });

  it("shows observed usage without ever reading the limit as reached", () => {
    expect(
      resolveAutopilotUsage(
        freeEntitlements,
        {
          ...quotaUsage,
          action: "observe",
          used: 9,
          reserved: 0,
          total: 9,
          reached: null,
        },
        false,
      ),
    ).toEqual({
      kind: "metered",
      used: 9,
      reserved: 0,
      total: 9,
      limit: 7,
      progress: 100,
      reached: false,
      resetAt: "2030-02-01T00:00:00Z",
    });
  });

  it("treats an enforced usage without a reached decision as unavailable", () => {
    expect(
      resolveAutopilotUsage(
        freeEntitlements,
        { ...quotaUsage, reached: null },
        false,
      ),
    ).toEqual({ kind: "unavailable" });
  });

  // Right after an upgrade the usage read can still carry the old plan's limit
  // from a cached policy (MUL-12016).
  it("measures usage against the entitlement's limit, not the usage read's", () => {
    expect(
      resolveAutopilotUsage(
        {
          ...freeEntitlements,
          plan: "scale",
          status: "active",
          limits: { autopilotRuns: { mode: "limited", limit: 50 } },
        },
        { ...quotaUsage, used: 7, reserved: 0, total: 7, limit: 7, reached: true },
        false,
      ),
    ).toMatchObject({ kind: "metered", total: 7, limit: 50, reached: false });
  });

  it("uses the explicit limited mode even when plan and status say Pro", () => {
    expect(
      resolveAutopilotUsage(
        {
          ...freeEntitlements,
          plan: "pro",
          status: "active",
        },
        quotaUsage,
        false,
      ),
    ).toMatchObject({ kind: "metered", limit: 7 });
  });
});

describe("billing subscription state", () => {
  it("keeps billing history separate from current seat capacity", () => {
    const canceledSummary = {
      entitlement: freeEntitlements,
      billingInterval: null,
      humanMembers: 3,
      seatCapacity: null,
      cancelAtPeriodEnd: false,
      graceUntil: null,
      hasStripeCustomer: true,
      availableActions: {
        checkout: true,
        portal: true,
        purchaseSeats: false,
        changePlan: false,
        checkPlanChange: false,
        cancelScheduledPlanChange: false,
        purchaseAutopilotRuns: false,
        startTrial: false,
      },
      autopilotAddon: null,
      planChange: null,
      scheduledPlanChange: null,
      trial: null,
    } satisfies WorkspaceSubscriptionSummary;

    expect(hasActiveWorkspaceSeatCapacity(canceledSummary)).toBe(false);

    const activeSummary = {
      ...canceledSummary,
      seatCapacity: {
        purchased: 5,
        used: 3,
        reserved: 1,
        available: 1,
        overcommitted: false,
        version: 2,
        pendingQuantity: null,
        activePurchase: null,
      },
    } satisfies WorkspaceSubscriptionSummary;
    expect(hasActiveWorkspaceSeatCapacity(activeSummary)).toBe(true);
  });
});

describe("resolvePlanChangeTarget", () => {
  const summary = (
    plan: string,
    changePlan: boolean,
  ): WorkspaceSubscriptionSummary => ({
    entitlement: { ...freeEntitlements, plan, status: "active" },
    billingInterval: "month",
    humanMembers: 3,
    seatCapacity: null,
    cancelAtPeriodEnd: false,
    graceUntil: null,
    hasStripeCustomer: true,
    availableActions: {
      checkout: false,
      portal: true,
      purchaseSeats: true,
      changePlan,
      checkPlanChange: false,
      cancelScheduledPlanChange: false,
      purchaseAutopilotRuns: false,
      startTrial: false,
    },
    autopilotAddon: null,
    planChange: null,
    scheduledPlanChange: null,
    trial: null,
  });

  it("switches between Pro and Business only when Cloud offers it", () => {
    expect(resolvePlanChangeTarget(summary("pro", true))).toBe("business");
    expect(resolvePlanChangeTarget(summary("business", true))).toBe("pro");
    expect(resolvePlanChangeTarget(summary("pro", false))).toBeNull();
  });

  it("does not offer the plan already scheduled for the next period", () => {
    const scheduled = (plan: string) => ({
      ...summary(plan, true),
      scheduledPlanChange: { targetPlan: "pro", effectiveAt: "2030-02-01T00:00:00Z", seats: null },
    });
    expect(resolvePlanChangeTarget(scheduled("business"))).toBeNull();
    expect(resolvePlanChangeTargets(scheduled("scale"), null)).toEqual(["business"]);
  });

  it("offers no switch for Free, an unknown plan, or a missing summary", () => {
    expect(resolvePlanChangeTarget(summary("free", true))).toBeNull();
    expect(resolvePlanChangeTarget(summary("enterprise", true))).toBeNull();
    expect(resolvePlanChangeTarget(null)).toBeNull();
  });

  it("lists all valid switch targets across Pro, Business, and Scale", () => {
    const pricesWithScale = {
      pro: {
        month: { currency: "usd", unitAmount: 1500, interval: "month" as const, intervalCount: 1 },
        year: { currency: "usd", unitAmount: 14400, interval: "year" as const, intervalCount: 1 },
      },
      business: {
        month: { currency: "usd", unitAmount: 3000, interval: "month" as const, intervalCount: 1 },
        year: { currency: "usd", unitAmount: 28800, interval: "year" as const, intervalCount: 1 },
      },
      scale: {
        month: { currency: "usd", unitAmount: 18000, interval: "month" as const, intervalCount: 1 },
        year: { currency: "usd", unitAmount: 144000, interval: "year" as const, intervalCount: 1 },
      },
      autopilotAddon: null,
    };

    expect(resolvePlanChangeTargets(summary("pro", true), pricesWithScale)).toEqual([
      "business",
      "scale",
    ]);
    expect(resolvePlanChangeTargets(summary("business", true), pricesWithScale)).toEqual([
      "pro",
      "scale",
    ]);
    expect(resolvePlanChangeTargets(summary("scale", true), pricesWithScale)).toEqual([
      "pro",
      "business",
    ]);
    // Without Scale configured on Cloud, Pro/Business only switch between each other.
    expect(
      resolvePlanChangeTargets(summary("pro", true), { ...pricesWithScale, scale: null }),
    ).toEqual(["business"]);
    expect(resolvePlanChangeTargets(summary("scale", true), null)).toEqual([
      "pro",
      "business",
    ]);
    expect(isPlanUpgrade("pro", "scale")).toBe(true);
    expect(isPlanUpgrade("business", "scale")).toBe(true);
    expect(isPlanUpgrade("scale", "business")).toBe(false);
    expect(isPlanUpgrade("scale", "pro")).toBe(false);
  });
});

describe("yearlyPriceMonthlyEquivalent", () => {
  it("divides a yearly price that splits evenly into months", () => {
    expect(
      yearlyPriceMonthlyEquivalent({
        currency: "usd",
        unitAmount: 14400,
        interval: "year",
        intervalCount: 1,
      }),
    ).toBe(1200);
  });

  it("returns null instead of rounding or converting a monthly price", () => {
    expect(
      yearlyPriceMonthlyEquivalent({
        currency: "usd",
        unitAmount: 10000,
        interval: "year",
        intervalCount: 1,
      }),
    ).toBeNull();
    expect(
      yearlyPriceMonthlyEquivalent({
        currency: "usd",
        unitAmount: 1500,
        interval: "month",
        intervalCount: 1,
      }),
    ).toBeNull();
  });
});

describe("discountedMinorAmount", () => {
  it("computes minor-unit discounted amounts for valid percentages", () => {
    expect(discountedMinorAmount(1200, 30)).toBe(840);
    expect(discountedMinorAmount(2400, 30)).toBe(1680);
    expect(discountedMinorAmount(1200, 20)).toBe(960);
  });

  it("returns null for out-of-range discounts", () => {
    expect(discountedMinorAmount(1200, 0)).toBeNull();
    expect(discountedMinorAmount(1200, 100)).toBeNull();
    expect(discountedMinorAmount(1200, -10)).toBeNull();
  });
});

describe("formatLaunchDiscountLabel", () => {
  it("uses Chinese zhe notation for clean discounts and falls back otherwise", () => {
    expect(formatLaunchDiscountLabel(30, "zh-Hans", "优惠 30%")).toBe("7 折");
    expect(formatLaunchDiscountLabel(25, "zh-Hant", "優惠 25%")).toBe("7.5 折");
    expect(formatLaunchDiscountLabel(33.33, "zh-Hans", "优惠 33.33%")).toBe("优惠 33.33%");
    expect(formatLaunchDiscountLabel(30, "en", "30% off")).toBe("30% off");
  });
});

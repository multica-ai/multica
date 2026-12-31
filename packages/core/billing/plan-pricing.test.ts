import { describe, expect, it } from "vitest";
import type { WorkspaceSubscriptionPrices } from "../types";
import {
  availablePaidPlans,
  isFlatRatePlan,
  isPaidPlan,
  isScaleCheaperThan,
  planMonthlyTotalMinorAmount,
  planTotalMinorAmount,
  recommendedFeaturedPlan,
} from "./plan-pricing";

// Synthetic example prices used purely to exercise the comparison math:
// Pro: $10/mo ($120/yr), Business: $20/mo ($240/yr), Scale: $100/mo ($1,200/yr) flat.
const examplePricesWithScale: WorkspaceSubscriptionPrices = {
  pro: {
    month: { currency: "usd", unitAmount: 1000, interval: "month", intervalCount: 1 },
    year: { currency: "usd", unitAmount: 12000, interval: "year", intervalCount: 1 },
  },
  business: {
    month: { currency: "usd", unitAmount: 2000, interval: "month", intervalCount: 1 },
    year: { currency: "usd", unitAmount: 24000, interval: "year", intervalCount: 1 },
  },
  scale: {
    month: { currency: "usd", unitAmount: 10000, interval: "month", intervalCount: 1 },
    year: { currency: "usd", unitAmount: 120000, interval: "year", intervalCount: 1 },
  },
  autopilotAddon: null,
  launchDiscount: null,
  planLimits: null,
};

const examplePricesWithoutScale: WorkspaceSubscriptionPrices = {
  ...examplePricesWithScale,
  scale: null,
};

describe("plan-pricing", () => {
  it("identifies paid and flat-rate plans", () => {
    expect(isPaidPlan("pro")).toBe(true);
    expect(isPaidPlan("business")).toBe(true);
    expect(isPaidPlan("scale")).toBe(true);
    expect(isPaidPlan("free")).toBe(false);
    expect(isFlatRatePlan("scale")).toBe(true);
    expect(isFlatRatePlan("business")).toBe(false);
    expect(availablePaidPlans(examplePricesWithScale)).toEqual(["pro", "business", "scale"]);
    expect(availablePaidPlans(examplePricesWithoutScale)).toEqual(["pro", "business"]);
  });

  it("computes per-seat totals and flat Scale totals", () => {
    expect(planMonthlyTotalMinorAmount("pro", examplePricesWithScale, "year", 8)).toEqual({
      amount: 8000,
      currency: "usd",
    });
    expect(planMonthlyTotalMinorAmount("business", examplePricesWithScale, "year", 8)).toEqual({
      amount: 16000,
      currency: "usd",
    });
    expect(planMonthlyTotalMinorAmount("scale", examplePricesWithScale, "year", 8)).toEqual({
      amount: 10000,
      currency: "usd",
    });
    expect(planTotalMinorAmount("scale", examplePricesWithScale, "year", 100)).toEqual({
      amount: 120000,
      currency: "usd",
    });
  });

  it("compares computed totals strictly without hardcoded seat cutoffs", () => {
    // At 5 seats Business ties Scale ($100 == $100 -> not strictly cheaper); at 6 seats ($120 > $100) Scale is cheaper.
    expect(isScaleCheaperThan("business", examplePricesWithScale, "year", 5)).toBe(false);
    expect(isScaleCheaperThan("business", examplePricesWithScale, "year", 6)).toBe(true);
    expect(isScaleCheaperThan("business", examplePricesWithScale, "month", 5)).toBe(false);
    expect(isScaleCheaperThan("business", examplePricesWithScale, "month", 6)).toBe(true);

    // At 10 seats Pro ties Scale ($100 == $100); at 11 seats ($110 > $100) Scale is cheaper.
    expect(isScaleCheaperThan("pro", examplePricesWithScale, "year", 10)).toBe(false);
    expect(isScaleCheaperThan("pro", examplePricesWithScale, "year", 11)).toBe(true);
    expect(isScaleCheaperThan("pro", examplePricesWithScale, "month", 10)).toBe(false);
    expect(isScaleCheaperThan("pro", examplePricesWithScale, "month", 11)).toBe(true);

    // Without Scale configured, never recommends Scale.
    expect(isScaleCheaperThan("business", examplePricesWithoutScale, "year", 50)).toBe(false);
    expect(recommendedFeaturedPlan(examplePricesWithoutScale, "year", 50)).toBe("business");
  });

  it("recommends Business by default and switches to Scale when cheaper than Business", () => {
    expect(recommendedFeaturedPlan(examplePricesWithScale, "year", 1)).toBe("business");
    expect(recommendedFeaturedPlan(examplePricesWithScale, "year", 5)).toBe("business");
    expect(recommendedFeaturedPlan(examplePricesWithScale, "year", 6)).toBe("scale");
    expect(recommendedFeaturedPlan(examplePricesWithScale, "year", 20)).toBe("scale");
    expect(recommendedFeaturedPlan(examplePricesWithScale, "month", 5)).toBe("business");
    expect(recommendedFeaturedPlan(examplePricesWithScale, "month", 6)).toBe("scale");
  });
});

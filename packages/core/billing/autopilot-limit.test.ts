// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AutopilotQuotaUsage, WorkspaceSubscriptionSummary } from "../types";
import {
  autopilotLimitStatus,
  autopilotRunsResumeAt,
  isRunSkippedByLimit,
  resolveAutopilotLimitOffer,
} from "./autopilot-limit";

const RESET = "2026-10-01T00:00:00Z";

function usage(overrides: Partial<AutopilotQuotaUsage> = {}): AutopilotQuotaUsage {
  return {
    action: "enforce",
    used: 10,
    reserved: 0,
    total: 10,
    limit: 10,
    reached: true,
    period_start: "2026-09-01T00:00:00Z",
    period_end: RESET,
    reset_at: RESET,
    blocked_counts: null,
    ...overrides,
  };
}

function summary({
  plan = "free",
  trial = null,
  trialRuns = null,
  ...actions
}: Partial<WorkspaceSubscriptionSummary["availableActions"]> & {
  plan?: string;
  trial?: "active" | "ended" | null;
  trialRuns?: number | null;
} = {}): WorkspaceSubscriptionSummary {
  return {
    entitlement: { plan },
    availableActions: {
      checkout: false,
      portal: false,
      purchaseSeats: false,
      changePlan: false,
      checkPlanChange: false,
      cancelScheduledPlanChange: false,
      purchaseAutopilotRuns: false,
      startTrial: false,
      ...actions,
    },
    autopilotTrialRuns: trialRuns,
    trial: trial ? { state: trial } : null,
  } as unknown as WorkspaceSubscriptionSummary;
}

describe("autopilotLimitStatus", () => {
  it.each([
    ["an enforced, used-up allowance", usage(), "reached"],
    ["an enforced allowance with room", usage({ reached: false }), "available"],
    ["an allowance that is only observed", usage({ action: "observe" }), "available"],
    ["an unreadable count", usage({ reached: null }), "unknown"],
    ["no limit, which a malformed answer also reads as", usage({ action: "off", reached: false }), "unknown"],
    ["no answer", undefined, "unknown"],
  ])("reads %s", (_name, value, expected) => {
    expect(autopilotLimitStatus(value)).toBe(expected);
  });
});

describe("a usage that still carries the previous limit", () => {
  const plan = (limit: number | null, endsAt: string | null = null) =>
    ({
      entitlement: {
        plan: "business",
        limits: { autopilotRuns: { mode: limit === null ? "unlimited" : "limited", limit } },
      },
      trial: endsAt ? { state: "active", endsAt } : null,
    }) as unknown as WorkspaceSubscriptionSummary;

  it.each([
    ["the plan now allows more", plan(50), "available"],
    ["the plan is unlimited", plan(null), "available"],
    ["a running trial allows more", plan(50, "2999-01-01T00:00:00Z"), "available"],
    ["the plan agrees", plan(10), "reached"],
    ["the trial that allowed more has ended", plan(50, "2026-01-01T00:00:00Z"), "reached"],
    ["the plan is not known", null, "reached"],
  ])("follows the plan when %s", (_name, summary, expected) => {
    expect(autopilotLimitStatus(usage(), summary)).toBe(expected);
    expect(autopilotRunsResumeAt(usage(), summary)).toBe(expected === "reached" ? RESET : null);
  });

  it("does not overrule a server that says runs are admitted", () => {
    expect(autopilotLimitStatus(usage({ reached: false }), plan(5))).toBe("available");
  });
});

describe("a usage from before the workspace's first payment", () => {
  // Paid mid-month at the limit it already had, which restarts the count.
  const paid = (autopilotPeriodStart: string | null) =>
    ({
      entitlement: {
        plan: "business",
        limits: { autopilotRuns: { mode: "limited", limit: 10 } },
      },
      trial: null,
      autopilotPeriodStart,
    }) as unknown as WorkspaceSubscriptionSummary;

  it.each([
    ["began before the payment", "2026-09-01T00:00:00Z", "2026-09-10T12:30:00.5Z", "available"],
    ["began at the payment, in whole seconds", "2026-09-10T12:30:00Z", "2026-09-10T12:30:00.5Z", "reached"],
    ["is newer than the summary", "2026-09-10T12:30:00Z", "2026-09-01T00:00:00Z", "reached"],
    ["cannot be compared on an older cloud", "2026-09-01T00:00:00Z", null, "reached"],
    ["does not say when it began", null, "2026-09-10T12:30:00Z", "reached"],
  ])("when it %s", (_name, period_start, planStart, expected) => {
    expect(autopilotLimitStatus(usage({ period_start }), paid(planStart))).toBe(expected);
  });
});

describe("resolveAutopilotLimitOffer", () => {
  it.each([
    [
      "a Free manager who can start a trial",
      summary({ checkout: true, startTrial: true, trialRuns: 50 }),
      { primary: "start_trial", secondary: "upgrade_pro" },
    ],
    [
      "a Free manager without a trial",
      summary({ checkout: true }),
      { primary: "upgrade_pro", secondary: "view_plans" },
    ],
    [
      "a Free manager whose trial has ended",
      summary({ checkout: true, trial: "ended" }),
      { primary: "upgrade_pro", secondary: "view_plans" },
    ],
    [
      "a manager who used up the trial's runs",
      summary({ plan: "business", checkout: true, trial: "active" }),
      { primary: "subscribe_business", secondary: "view_plans" },
    ],
    [
      "a Pro manager",
      summary({ plan: "pro", portal: true, changePlan: true, purchaseAutopilotRuns: true }),
      { primary: "buy_runs", secondary: "upgrade_business" },
    ],
    [
      "a Pro manager who cannot buy runs",
      summary({ plan: "pro", portal: true, changePlan: true }),
      { primary: "upgrade_business", secondary: "manage_billing" },
    ],
    [
      "a Business manager",
      summary({ plan: "business", portal: true, changePlan: true, purchaseAutopilotRuns: true }),
      { primary: "buy_runs", secondary: null },
    ],
    [
      "a paying manager with only the portal",
      summary({ plan: "business", portal: true }),
      { primary: "manage_billing", secondary: null },
    ],
    ["a member", summary(), null],
  ])("offers %s the right next step", (_name, value, expected) => {
    expect(resolveAutopilotLimitOffer(value, 10)).toEqual(expected);
  });

  it.each([
    ["usage already at the trial's limit", 50, 50],
    ["usage beyond the trial's limit", 60, 50],
    ["a Cloud that does not report the trial's limit", 10, null],
    ["usage that could not be read", null, 50],
  ])("does not spend the trial on %s", (_name, used, trialRuns) => {
    expect(
      resolveAutopilotLimitOffer(summary({ checkout: true, startTrial: true, trialRuns }), used),
    ).toEqual({ primary: "upgrade_pro", secondary: "view_plans" });
  });
});

describe("skipped runs", () => {
  it("resumes at the reset only while the allowance is used up", () => {
    expect(autopilotRunsResumeAt(usage())).toBe(RESET);
    expect(autopilotRunsResumeAt(usage({ reached: false }))).toBeNull();
    expect(autopilotRunsResumeAt(usage({ reset_at: "soon" }))).toBeNull();
    expect(autopilotRunsResumeAt(undefined)).toBeNull();
  });

  it("skips runs due before the reset, not the ones at or after it", () => {
    expect(isRunSkippedByLimit("2026-09-30T23:59:00Z", RESET)).toBe(true);
    expect(isRunSkippedByLimit(RESET, RESET)).toBe(false);
    expect(isRunSkippedByLimit("2026-09-30T23:59:00Z", null)).toBe(false);
  });
});

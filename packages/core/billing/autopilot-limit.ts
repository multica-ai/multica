import type { AutopilotQuotaUsage, WorkspaceSubscriptionSummary } from "../types";
import { canUpgradeToBusinessFromAddon } from "./recovery";

/** Names the autopilot run limit in funnel events, wherever it is shown. */
export const AUTOPILOT_LIMIT_TRIGGER_SOURCE = "autopilot_limit";

/**
 * - `reached`: scheduled and webhook runs are being refused.
 * - `available`: runs are admitted.
 * - `unknown`: the usage could not be read, or no limit was reported.
 */
export type AutopilotLimitStatus = "reached" | "available" | "unknown";

export function autopilotLimitStatus(
  usage: AutopilotQuotaUsage | null | undefined,
  summary?: WorkspaceSubscriptionSummary | null,
): AutopilotLimitStatus {
  // `off` is also what a malformed answer reads as, so it proves nothing.
  if (!usage || usage.action === "off") return "unknown";
  if (usage.action === "observe") return "available";
  if (usage.reached === null) return "unknown";
  if (!usage.reached) return "available";
  return autopilotUsageLagsPlan(usage, summary) ? "available" : "reached";
}

/** Whole seconds, which is all the usage's timestamps carry. */
const toSeconds = (value: string | null | undefined) => Math.floor(Date.parse(value ?? "") / 1000);

/**
 * Whether the usage is from before a trial, upgrade, purchase or first payment:
 * it says the runs are used up while the plan allows more, or counts a period
 * that has ended since. A first payment restarts the count, so the limit alone
 * would not show it. The usage catches up within a minute, and runs are
 * admitted in the meantime because the server re-reads the plan before it
 * refuses one.
 */
export function autopilotUsageLagsPlan(
  usage: AutopilotQuotaUsage | null | undefined,
  summary: WorkspaceSubscriptionSummary | null | undefined,
  now = Date.now(),
): boolean {
  if (usage?.action !== "enforce" || !usage.reached || usage.total === null || !summary) return false;
  if (toSeconds(usage.period_start) < toSeconds(summary.autopilotPeriodStart)) return true;
  // A summary read before the trial ended still promises the trial's limit.
  if (summary.trial?.state === "active" && !(Date.parse(summary.trial.endsAt) > now)) return false;
  const limit = summary.entitlement.limits.autopilotRuns;
  return limit.mode === "unlimited" || (limit.limit !== null && usage.total < limit.limit);
}

export type AutopilotLimitAction =
  | "start_trial"
  | "upgrade_pro"
  | "upgrade_business"
  | "subscribe_business"
  | "buy_runs"
  | "view_plans"
  | "manage_billing";

export interface AutopilotLimitOffer {
  primary: AutopilotLimitAction;
  secondary: AutopilotLimitAction | null;
}

/**
 * What this reader can do about a used-up autopilot allowance, or null when
 * only an owner or admin can act. Cloud's available actions decide what is
 * offered; the plan only orders it.
 *
 * Usage carries over into a trial, so the trial is offered only when its limit
 * is known to exceed what was used: starting one that leaves autopilots
 * stopped would spend the workspace's only trial on nothing.
 */
export function resolveAutopilotLimitOffer(
  summary: WorkspaceSubscriptionSummary,
  usedRuns: number | null,
): AutopilotLimitOffer | null {
  const actions = summary.availableActions;
  if (actions.checkout) {
    // On a trial, Pro is a lower limit than the one just used up.
    if (summary.trial?.state === "active") {
      return { primary: "subscribe_business", secondary: "view_plans" };
    }
    const trialRuns = summary.autopilotTrialRuns ?? null;
    if (actions.startTrial && trialRuns !== null && usedRuns !== null && usedRuns < trialRuns) {
      return { primary: "start_trial", secondary: "upgrade_pro" };
    }
    return { primary: "upgrade_pro", secondary: "view_plans" };
  }
  const canMoveToBusiness = canUpgradeToBusinessFromAddon(summary);
  if (actions.purchaseAutopilotRuns) {
    return { primary: "buy_runs", secondary: canMoveToBusiness ? "upgrade_business" : null };
  }
  if (canMoveToBusiness) return { primary: "upgrade_business", secondary: "manage_billing" };
  if (actions.portal || actions.purchaseSeats || actions.changePlan) {
    return { primary: "manage_billing", secondary: null };
  }
  return null;
}

/**
 * When scheduled and webhook runs start again, or null while they are running.
 * Runs due before then are skipped.
 */
export function autopilotRunsResumeAt(
  usage: AutopilotQuotaUsage | null | undefined,
  summary?: WorkspaceSubscriptionSummary | null,
): string | null {
  if (autopilotLimitStatus(usage, summary) !== "reached") return null;
  const resetAt = usage?.reset_at ?? null;
  return resetAt && !Number.isNaN(Date.parse(resetAt)) ? resetAt : null;
}

/** Whether a run due at `nextRunAt` will be skipped for the allowance. */
export function isRunSkippedByLimit(nextRunAt: string, resumeAt: string | null): boolean {
  return resumeAt !== null && Date.parse(nextRunAt) < Date.parse(resumeAt);
}

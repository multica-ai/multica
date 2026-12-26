import { captureEvent } from "../analytics";

export type HumanMemberBucket = "1" | "2-4" | "5+";

export type BillingPaywallGate =
  | "members"
  | "guest_count"
  | "storage_bytes"
  | "autopilot_runs"
  | "app_tool_calls"
  | "dashboard_history_days"
  | "private_projects"
  | "guests"
  | "agent_invocation_members"
  | "runtime_member_sharing"
  | "skill_access_members"
  | "secret_scanning"
  | "team_app_accounts"
  | "paid_feature";

export type LaunchOfferAction = "shown" | "start_trial" | "view_plans" | "dismiss";

/**
 * Groups active human members (excluding guests) into coarse segmentation
 * buckets matching the server-side `analytics.HumanMemberBucket` helper.
 */
export function humanMemberBucket(
  count: number | null | undefined,
): HumanMemberBucket | undefined {
  if (typeof count !== "number" || !Number.isFinite(count) || count <= 0) {
    return undefined;
  }
  if (count === 1) return "1";
  if (count <= 4) return "2-4";
  return "5+";
}

export function capturePricingViewed(params: {
  surface: "pricing_page" | "billing_tab";
  workspaceId?: string;
  plan?: string;
  trialState?: string;
  humanMembers?: number | null;
  locale?: string;
  triggerSource?: string;
}): void {
  const bucket = humanMemberBucket(params.humanMembers);
  const props: Record<string, unknown> = {
    surface: params.surface,
    trigger_source: params.triggerSource || params.surface,
  };
  if (params.workspaceId) props.workspace_id = params.workspaceId;
  if (params.plan) props.plan = params.plan;
  if (params.trialState) props.trial_state = params.trialState;
  if (bucket) props.human_member_bucket = bucket;
  if (params.locale) props.locale = params.locale;
  captureEvent("pricing_viewed", props);
}

export function captureLaunchOfferAction(params: {
  workspaceId: string;
  action: LaunchOfferAction;
  limitsMode?: "counted" | "enforced" | "unknown";
  hasLaunchDiscount?: boolean;
  humanMembers?: number | null;
}): void {
  const bucket = humanMemberBucket(params.humanMembers);
  const props: Record<string, unknown> = {
    workspace_id: params.workspaceId,
    action: params.action,
    plan: "free",
    trigger_source: "launch_offer",
  };
  if (params.limitsMode) props.limits_mode = params.limitsMode;
  if (params.hasLaunchDiscount !== undefined) {
    props.has_launch_discount = params.hasLaunchDiscount;
  }
  if (bucket) props.human_member_bucket = bucket;
  captureEvent("launch_offer_action", props);
}

export function capturePaywallSeen(params: {
  workspaceId?: string;
  gate: BillingPaywallGate;
  mode?: "observe" | "enforce";
  state?: "unavailable" | "read_only" | "reached" | "locked";
  plan?: string;
  humanMembers?: number | null;
  triggerSource?: string;
}): void {
  const bucket = humanMemberBucket(params.humanMembers);
  const props: Record<string, unknown> = {
    gate: params.gate,
    mode: params.mode ?? "enforce",
    trigger_source: params.triggerSource || params.gate,
  };
  if (params.workspaceId) props.workspace_id = params.workspaceId;
  if (params.state) props.state = params.state;
  if (params.plan) props.plan = params.plan;
  if (bucket) props.human_member_bucket = bucket;
  captureEvent("paywall_seen", props);
}

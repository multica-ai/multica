import { beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  captureEvent: vi.fn(),
}));

vi.mock("../analytics", () => ({
  captureEvent: mocks.captureEvent,
}));

import {
  captureLaunchOfferAction,
  capturePaywallSeen,
  capturePricingViewed,
  humanMemberBucket,
} from "./analytics";

describe("billing analytics helpers", () => {
  beforeEach(() => {
    mocks.captureEvent.mockReset();
  });

  it("buckets human member counts into 1, 2-4, and 5+", () => {
    expect(humanMemberBucket(undefined)).toBeUndefined();
    expect(humanMemberBucket(null)).toBeUndefined();
    expect(humanMemberBucket(0)).toBeUndefined();
    expect(humanMemberBucket(1)).toBe("1");
    expect(humanMemberBucket(2)).toBe("2-4");
    expect(humanMemberBucket(4)).toBe("2-4");
    expect(humanMemberBucket(5)).toBe("5+");
    expect(humanMemberBucket(42)).toBe("5+");
  });

  it("emits pricing_viewed with normalized optional properties", () => {
    capturePricingViewed({
      surface: "billing_tab",
      workspaceId: "ws-1",
      plan: "free",
      humanMembers: 3,
      triggerSource: "storage_limit",
    });

    expect(mocks.captureEvent).toHaveBeenCalledWith("pricing_viewed", {
      surface: "billing_tab",
      workspace_id: "ws-1",
      plan: "free",
      human_member_bucket: "2-4",
      trigger_source: "storage_limit",
    });
  });

  it("emits launch_offer_action with dialog metadata", () => {
    captureLaunchOfferAction({
      workspaceId: "ws-1",
      action: "start_trial",
      limitsMode: "counted",
      hasLaunchDiscount: true,
      humanMembers: 6,
    });

    expect(mocks.captureEvent).toHaveBeenCalledWith("launch_offer_action", {
      workspace_id: "ws-1",
      action: "start_trial",
      plan: "free",
      limits_mode: "counted",
      has_launch_discount: true,
      human_member_bucket: "5+",
      trigger_source: "launch_offer",
    });
  });

  it("emits paywall_seen with gate and default enforce mode", () => {
    capturePaywallSeen({
      workspaceId: "ws-1",
      gate: "private_projects",
      state: "unavailable",
      plan: "pro",
      humanMembers: 1,
    });

    expect(mocks.captureEvent).toHaveBeenCalledWith("paywall_seen", {
      workspace_id: "ws-1",
      gate: "private_projects",
      mode: "enforce",
      state: "unavailable",
      plan: "pro",
      human_member_bucket: "1",
      trigger_source: "private_projects",
    });
  });
});

// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  hasSeenLaunchOffer,
  hasSeenTrialNotice,
  launchOfferNoticeKey,
  trialNoticeKey,
} from "./trial-notice-store";

describe("trial-notice-store keys", () => {
  it("scopes keys by user when userId is provided, and falls back to unscoped without it", () => {
    expect(launchOfferNoticeKey("ws-1", "u1")).toBe("u1:ws-1:launch-offer");
    expect(launchOfferNoticeKey("ws-1")).toBe("ws-1:launch-offer");
    expect(launchOfferNoticeKey("ws-1", null)).toBe("ws-1:launch-offer");

    expect(trialNoticeKey("ws-1", 1000, "welcome", "u1")).toBe("u1:ws-1:1000:welcome");
    expect(trialNoticeKey("ws-1", 1000, "reminder:3")).toBe("ws-1:1000:reminder:3");
  });

  it("isolates seen launch-offer state across workspaces and users while respecting legacy keys", () => {
    const seen = [launchOfferNoticeKey("ws-1", "u1")];
    expect(hasSeenLaunchOffer(seen, "ws-1", "u1")).toBe(true);
    expect(hasSeenLaunchOffer(seen, "ws-2", "u1")).toBe(false);
    expect(hasSeenLaunchOffer(seen, "ws-1", "u2")).toBe(false);

    // Pre-user-scoping key written before this change still suppresses re-prompts.
    const legacySeen = [launchOfferNoticeKey("ws-1")];
    expect(hasSeenLaunchOffer(legacySeen, "ws-1", "u1")).toBe(true);
    expect(hasSeenLaunchOffer(legacySeen, "ws-2", "u1")).toBe(false);
  });

  it("isolates seen trial notices across workspaces, trial periods, and users while respecting legacy keys", () => {
    const seen = [trialNoticeKey("ws-1", 1000, "ended", "u1")];
    expect(hasSeenTrialNotice(seen, "ws-1", 1000, "ended", "u1")).toBe(true);
    expect(hasSeenTrialNotice(seen, "ws-2", 1000, "ended", "u1")).toBe(false);
    expect(hasSeenTrialNotice(seen, "ws-1", 2000, "ended", "u1")).toBe(false);
    expect(hasSeenTrialNotice(seen, "ws-1", 1000, "ended", "u2")).toBe(false);

    const legacySeen = [trialNoticeKey("ws-1", 1000, "welcome")];
    expect(hasSeenTrialNotice(legacySeen, "ws-1", 1000, "welcome", "u1")).toBe(true);
    expect(hasSeenTrialNotice(legacySeen, "ws-1", 1000, "ended", "u1")).toBe(false);
  });
});

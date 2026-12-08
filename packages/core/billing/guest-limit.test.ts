// @vitest-environment node
import { describe, expect, it } from "vitest";

import { ApiError } from "../api";
import { GuestLimitSchema } from "../api/schemas";
import type { GuestLimit } from "../types";
import { guestLimitKeys, isGuestLimitFull, isGuestLimitReachedError } from "./guest-limit";
import { memberLimitKeys } from "./member-limit";
import { workspaceKeys } from "../workspace/queries";

const OFF: GuestLimit = { action: "off", limit: null, guests: null, pendingInvitations: null };

describe("GuestLimitSchema", () => {
  it("reads an active limit with its counts", () => {
    expect(
      GuestLimitSchema.parse({ action: "enforce", limit: 10, guests: 7, pending_invitations: 2 }),
    ).toEqual({ action: "enforce", limit: 10, guests: 7, pendingInvitations: 2 });
  });

  it("reads off, an unknown action, or a limit without a value as no limit", () => {
    expect(GuestLimitSchema.parse({ action: "off" })).toEqual(OFF);
    expect(GuestLimitSchema.parse({ action: "block", limit: 10 })).toEqual(OFF);
    expect(GuestLimitSchema.parse({ action: "enforce", limit: "10" })).toEqual(OFF);
    expect(GuestLimitSchema.parse({})).toEqual(OFF);
  });

  it("treats missing counts of an active limit as zero", () => {
    expect(GuestLimitSchema.parse({ action: "observe", limit: 10 })).toEqual({
      action: "observe",
      limit: 10,
      guests: 0,
      pendingInvitations: 0,
    });
  });
});

describe("isGuestLimitFull", () => {
  const enforced = (guests: number, pendingInvitations: number): GuestLimit => ({
    action: "enforce",
    limit: 10,
    guests,
    pendingInvitations,
  });

  it("is full when guests and pending guest invitations fill an enforced limit", () => {
    expect(isGuestLimitFull(enforced(7, 2))).toBe(false);
    expect(isGuestLimitFull(enforced(8, 2))).toBe(true);
    expect(isGuestLimitFull(enforced(12, 0))).toBe(true);
    expect(isGuestLimitFull({ ...enforced(0, 0), limit: 0 })).toBe(true);
  });

  it("is never full while the limit is only observed, off, or unknown", () => {
    expect(isGuestLimitFull({ ...enforced(12, 0), action: "observe" })).toBe(false);
    expect(isGuestLimitFull(OFF)).toBe(false);
    expect(isGuestLimitFull(undefined)).toBe(false);
    expect(isGuestLimitFull(null)).toBe(false);
  });
});

describe("isGuestLimitReachedError", () => {
  it("matches only the guest limit refusal", () => {
    expect(isGuestLimitReachedError(new ApiError("full", 403, "Forbidden", { code: "guest_limit_reached" }))).toBe(true);
    expect(isGuestLimitReachedError(new ApiError("full", 403, "Forbidden", { code: "member_limit_reached" }))).toBe(false);
    expect(isGuestLimitReachedError(new ApiError("full", 409, "Conflict", { code: "guest_limit_reached" }))).toBe(false);
    expect(isGuestLimitReachedError(new Error("guest_limit_reached"))).toBe(false);
  });
});

describe("guestLimitKeys", () => {
  it("lives under the member list so a member change refetches it", () => {
    expect(guestLimitKeys.all("ws-1").slice(0, 3)).toEqual([...workspaceKeys.members("ws-1")]);
  });

  it("does not collide with the member limit", () => {
    expect(guestLimitKeys.all("ws-1")).not.toEqual(memberLimitKeys.all("ws-1"));
  });
});

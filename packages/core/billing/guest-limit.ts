import { queryOptions } from "@tanstack/react-query";
import { api, ApiError } from "../api";
import type { GuestLimit } from "../types";
import { workspaceKeys } from "../workspace/queries";

/**
 * Guest limit (MUL-10513).
 *
 * Business allows a flat number of guests, whatever its seat count. Guests
 * and pending guest invitations both take a guest slot. The server checks
 * every guest invitation, guest invitation acceptance and change of a member
 * to guest; this module only renders the limit ahead of that check. Guests
 * already over the limit stay; removing a guest or making one a member is
 * always allowed.
 */
export const GUEST_LIMIT_REACHED_CODE = "guest_limit_reached";

export const guestLimitKeys = {
  /** Under `members`, so every member change also refetches the limit. */
  all: (wsId: string) => [...workspaceKeys.members(wsId), "guest-limit"] as const,
};

/** Refetched on focus: seats are bought outside this tab, in Stripe. */
export function guestLimitOptions(wsId: string) {
  return queryOptions({
    queryKey: guestLimitKeys.all(wsId),
    queryFn: () => api.getGuestLimit(wsId),
    enabled: wsId.length > 0,
    staleTime: 30 * 1000,
    refetchOnWindowFocus: true,
  });
}

/**
 * Whether the next guest would be refused. Only an enforced limit refuses;
 * an observed one admits everyone and stays invisible.
 */
export function isGuestLimitFull(limit: GuestLimit | null | undefined): boolean {
  if (!limit || limit.action !== "enforce" || limit.limit === null) return false;
  return (limit.guests ?? 0) + (limit.pendingInvitations ?? 0) >= limit.limit;
}

/** The server refused a new guest because the workspace's guest slots are used up. */
export function isGuestLimitReachedError(error: unknown): boolean {
  if (!(error instanceof ApiError) || error.status !== 403) return false;
  const body = error.body;
  return (
    typeof body === "object" &&
    body !== null &&
    (body as { code?: unknown }).code === GUEST_LIMIT_REACHED_CODE
  );
}

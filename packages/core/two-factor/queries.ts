import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";

// Account-scoped, and keyed by the account it describes: an answer that
// arrives for one account must never show as another's.
export const twoFactorKeys = {
  all: () => ["two-factor"] as const,
  status: (userId: string) => ["two-factor", "status", userId] as const,
};

/**
 * Whether two-step verification is offered and on, and how many recovery
 * codes are left. Read again on every visit: another device can turn it on or
 * off, and signing in elsewhere with a recovery code uses one up.
 */
export function twoFactorStatusOptions(userId: string) {
  return queryOptions({
    queryKey: twoFactorKeys.status(userId),
    queryFn: () => api.getTwoFactorStatus(),
    staleTime: 0,
  });
}

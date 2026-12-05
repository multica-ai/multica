import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";

// Account-scoped, and keyed by the account it describes: an answer that
// arrives for one account must never land in another's preflight.
export const accountDeletionKeys = {
  all: () => ["account-deletion"] as const,
  preflight: (userId: string) => ["account-deletion", "preflight", userId] as const,
};

/**
 * What blocks deleting the account and which workspaces go with it. Always
 * read fresh: the person confirms exactly this list, so a cached answer from
 * an earlier visit (before an ownership transfer, say) must not be shown as
 * current. Nothing keeps it once the confirmation screen is gone.
 */
export function accountDeletionPreflightOptions(userId: string) {
  return queryOptions({
    queryKey: accountDeletionKeys.preflight(userId),
    queryFn: () => api.getAccountDeletionPreflight(),
    staleTime: 0,
    gcTime: 0,
  });
}

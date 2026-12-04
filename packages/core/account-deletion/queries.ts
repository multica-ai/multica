import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";

// Account-scoped: deleting an account is not tied to the current workspace.
export const accountDeletionKeys = {
  all: () => ["account-deletion"] as const,
  preflight: () => ["account-deletion", "preflight"] as const,
};

/**
 * What blocks deleting the account and which workspaces go with it. Always
 * read fresh: the person confirms exactly this list, so a cached answer from
 * an earlier visit (before an ownership transfer, say) must not be shown as
 * current. Nothing keeps it once the confirmation screen is gone.
 */
export function accountDeletionPreflightOptions() {
  return queryOptions({
    queryKey: accountDeletionKeys.preflight(),
    queryFn: () => api.getAccountDeletionPreflight(),
    staleTime: 0,
    gcTime: 0,
  });
}

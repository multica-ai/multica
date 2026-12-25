import { QueryClient } from "@tanstack/react-query";
import { inboxQueryRetry, inboxQueryRetryDelay } from "./inbox/retry";
import { trackOutdatedIssueQueries } from "./issues/outdated-child-lists";
import { isProjectRefused } from "./projects/retry";
import { setBulkRouteLookup } from "./api/bulk-route";
import { BULK_API_ROUTE_FLAG } from "./feature-flags";
import { setWorkspaceSlugLookup } from "./paths/workspace-slugs";
import { workspaceKeys } from "./workspace/queries";
import type { Workspace } from "./types";

/**
 * One retry for a failed read, except a 429: the server said when to come back
 * (Retry-After), and asking again at once only spends more of the same rate
 * limit. The cached data stays on screen either way.
 */
export function defaultQueryRetry(failureCount: number, error: unknown): boolean {
  return failureCount < 1 && (error as { status?: unknown } | null)?.status !== 429;
}

export function createQueryClient(): QueryClient {
  const client = new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: Infinity,
        gcTime: 10 * 60 * 1000, // 10 minutes
        refetchOnWindowFocus: false,
        refetchOnReconnect: true,
        retry: defaultQueryRetry,
      },
      mutations: {
        retry: false,
      },
    },
  });
  // Keep the policy on the app client so custom clients and explicit query
  // overrides retain their retry settings. A busy server (503 + Retry-After)
  // is tried again a few times with backoff instead of leaving the Inbox
  // looking empty (MUL-9635); see ./inbox/retry.
  client.setQueryDefaults(["inbox"], {
    retry: inboxQueryRetry,
    retryDelay: (failureCount, error) => inboxQueryRetryDelay(failureCount, error),
  });
  // A refused project stays refused a second later. Asking again only delays
  // the "not found" page, and a retry failing for another reason would hide
  // the refusal behind an error that looks temporary.
  client.setQueryDefaults(["projects"], {
    retry: (failureCount, error) => !isProjectRefused(error) && defaultQueryRetry(failureCount, error),
  });
  trackOutdatedIssueQueries(client);
  return client;
}

/**
 * Point path resolution at `client`'s workspace list. Reading the cache on
 * every lookup covers fetches, hydration, mutations and logout/clear. Owned by
 * the mounted provider rather than the constructor: StrictMode builds and
 * discards an extra client, which must never become the bound one.
 */
export function bindWorkspaceSlugLookup(client: QueryClient): () => void {
  return setWorkspaceSlugLookup(
    (slug) =>
      client
        .getQueryData<Workspace[]>(workspaceKeys.list())
        ?.some((workspace) => workspace.slug === slug) ?? false,
  );
}

/** Point the bulk API route at the flag on `client`'s workspace list; see above. */
export function bindBulkRouteLookup(client: QueryClient): () => void {
  return setBulkRouteLookup(
    (slug) =>
      client
        .getQueryData<Workspace[]>(workspaceKeys.list())
        ?.find((workspace) => workspace.slug === slug)?.feature_flags?.[BULK_API_ROUTE_FLAG] === true,
  );
}

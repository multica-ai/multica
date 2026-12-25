import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";
import { configStore, featureFlagEnabled } from "../config";
import { BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG } from "../feature-flags";

/**
 * Whether this deployment sells plans, read again while the app stays open.
 *
 * The app config is otherwise loaded once at startup, so a window opened
 * before billing was turned on kept hiding every upgrade path while the server
 * already enforced the plan's limits. Of the flags, only the billing switch is
 * re-read: others choose layouts and editors, which must not change under
 * someone mid-session. The bulk API address is re-read too, so that removing
 * it on the server moves open windows back to the normal address.
 */
export function billingAvailabilityOptions() {
  return queryOptions({
    queryKey: ["app-config", "billing-available"] as const,
    queryFn: async () => {
      const config = await api.getConfig();
      const published = config.feature_flags?.[BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG];
      const store = configStore.getState();
      store.setBulkApiUrl(config.bulk_api_url);
      // An answer without the switch says nothing about it: keep what is known.
      if (published === undefined) {
        return featureFlagEnabled(store.featureFlags, BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG);
      }
      store.setFeatureFlag(BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG, published);
      return published;
    },
    staleTime: 60 * 1000,
  });
}

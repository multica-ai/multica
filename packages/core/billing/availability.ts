import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";
import { configStore, featureFlagEnabled } from "../config";
import { BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG } from "../feature-flags";

/**
 * Whether this deployment sells plans, read again while the app stays open.
 *
 * The app config is otherwise loaded once at startup, so a window opened
 * before billing was turned on kept hiding every upgrade path while the server
 * already enforced the plan's limits. Only the billing switch is re-read:
 * other flags choose layouts and editors, which must not change under someone
 * mid-session.
 */
export function billingAvailabilityOptions() {
  return queryOptions({
    queryKey: ["app-config", "billing-available"] as const,
    queryFn: async () => {
      const published = (await api.getConfig()).feature_flags?.[
        BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG
      ];
      const store = configStore.getState();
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

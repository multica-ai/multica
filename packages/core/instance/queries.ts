import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";

export const instanceKeys = {
  sso: () => ["instance", "sso"] as const,
};

/** Instance admins only: the server refuses everyone else. */
export function instanceSSOOptions(enabled = true) {
  return queryOptions({
    queryKey: instanceKeys.sso(),
    queryFn: () => api.getInstanceSSO(),
    enabled,
  });
}

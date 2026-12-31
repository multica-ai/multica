import type { QueryClient } from "@tanstack/react-query";
import { autopilotKeys } from "../autopilots/queries";
import { appCallUsageKeys } from "./app-call-limit";
import { guestLimitKeys } from "./guest-limit";
import { memberLimitKeys } from "./member-limit";
import { workspaceFeatureKeys } from "./paid-features";
import { storageUsageKeys } from "./storage-limit";

/**
 * Refetch everything the workspace's plan decides besides the subscription
 * itself: paid features, metered usage and the member and guest limits. Every
 * path that learns the plan or its limits changed calls this, so a new
 * plan-backed read only has to be added here.
 */
export function invalidatePlanReads(queryClient: QueryClient, wsId: string): void {
  for (const queryKey of [
    workspaceFeatureKeys.all(wsId),
    autopilotKeys.usage(wsId),
    appCallUsageKeys.all(wsId),
    storageUsageKeys.all(wsId),
    memberLimitKeys.all(wsId),
    guestLimitKeys.all(wsId),
  ]) {
    void queryClient.invalidateQueries({ queryKey });
  }
}

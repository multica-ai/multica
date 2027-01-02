import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";

export const runtimeKeys = {
  all: (wsId: string) => ["runtimes", wsId] as const,
  list: (wsId: string) => [...runtimeKeys.all(wsId), "list"] as const,
  listMine: (wsId: string) => [...runtimeKeys.all(wsId), "list", "mine"] as const,
  restart: (wsId: string, ownerId: string, machine: string) =>
    [...runtimeKeys.all(wsId), "restart", ownerId, machine] as const,
  preference: (wsId: string) =>
    [...runtimeKeys.all(wsId), "preference"] as const,
  usage: (rid: string, days: number, tz: string) =>
    ["runtimes", "usage", rid, days, tz] as const,
  usageByAgent: (rid: string, days: number, tz: string) =>
    ["runtimes", "usage", "by-agent", rid, days, tz] as const,
  rateLimits: (rid: string) => ["runtimes", "rate-limits", rid] as const,
  rateLimitsAll: (wsId: string) => [...runtimeKeys.all(wsId), "rate-limits"] as const,
};

// The daemon posts a runtime's rate limits while its tasks run and on periodic
// probes, and the server pushes `runtime:rate_limits_updated`. A slow poll is
// kept as a fallback for missed events or older servers.
export function runtimeRateLimitsOptions(runtimeId: string) {
  return queryOptions({
    queryKey: runtimeKeys.rateLimits(runtimeId),
    queryFn: () => api.getRuntimeRateLimits(runtimeId),
    staleTime: 30 * 1000,
    refetchInterval: 60 * 1000,
  });
}

// Workspace-wide batch read for the bottom-bar quota popover and runtime list.
// Kept fresh by `runtime:rate_limits_updated` realtime events, with a slow
// safety-net poll.
export function workspaceRuntimeRateLimitsOptions(wsId: string) {
  return queryOptions({
    queryKey: runtimeKeys.rateLimitsAll(wsId),
    queryFn: () => api.listRuntimeRateLimits(),
    staleTime: 60 * 1000,
    refetchInterval: 5 * 60 * 1000,
  });
}

// `tz` is the viewer's IANA name — all reports follow the viewer's tz.
export function runtimeUsageOptions(
  runtimeId: string,
  days: number,
  tz: string,
) {
  return queryOptions({
    queryKey: runtimeKeys.usage(runtimeId, days, tz),
    queryFn: () => api.getRuntimeUsage(runtimeId, { days, tz }),
    staleTime: 60 * 1000,
  });
}

export function runtimeUsageByAgentOptions(
  runtimeId: string,
  days: number,
  tz: string,
) {
  return queryOptions({
    queryKey: runtimeKeys.usageByAgent(runtimeId, days, tz),
    queryFn: () => api.getRuntimeUsageByAgent(runtimeId, { days, tz }),
    staleTime: 60 * 1000,
  });
}

/**
 * `wsSlug` targets a workspace other than the active one. The server resolves
 * the workspace from the slug header before the `workspace_id` param, so the
 * param alone cannot reach a workspace the app has not navigated to — which is
 * exactly the create-workspace flow's situation.
 */
export function runtimeListOptions(wsId: string, owner?: "me", wsSlug?: string) {
  return queryOptions({
    queryKey: owner === "me" ? runtimeKeys.listMine(wsId) : runtimeKeys.list(wsId),
    queryFn: () => api.listRuntimes({ workspace_id: wsId, owner }, wsSlug),
  });
}

export function userRuntimePreferenceOptions(wsId: string) {
  return queryOptions({
    queryKey: runtimeKeys.preference(wsId),
    queryFn: () => api.getUserRuntimePreference(),
  });
}

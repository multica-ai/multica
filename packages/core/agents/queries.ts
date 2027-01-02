import { focusManager, infiniteQueryOptions, queryOptions } from "@tanstack/react-query";
import { api } from "../api";
import type {
  WorkspaceWorkingAgentMineRelation,
  WorkspaceWorkingAgentType,
} from "../types";

export const agentTaskSnapshotKeys = {
  all: (wsId: string) => ["workspaces", wsId, "agent-task-snapshot"] as const,
  list: (wsId: string) => [...agentTaskSnapshotKeys.all(wsId), "list"] as const,
};

export const recentAgentSelectionKeys = {
  all: (userId: string, wsId: string) =>
    ["users", userId, "workspaces", wsId, "recent-agents"] as const,
  current: (userId: string, wsId: string) =>
    [...recentAgentSelectionKeys.all(userId, wsId), "current"] as const,
};

export function recentAgentSelectionOptions(userId: string, wsId: string) {
  return queryOptions({
    queryKey: recentAgentSelectionKeys.current(userId, wsId),
    queryFn: () => api.getRecentAgentSelections(wsId),
    staleTime: 0,
  });
}

export const workspaceWorkingAgentsKeys = {
  all: (wsId: string) => ["workspaces", wsId, "working-agents"] as const,
  list: (
    wsId: string,
    type?: WorkspaceWorkingAgentType,
    mineRelation?: WorkspaceWorkingAgentMineRelation,
    parentIssueId?: string,
    projectId?: string,
  ) =>
    [
      ...workspaceWorkingAgentsKeys.all(wsId),
      "list",
      type ?? "all",
      mineRelation
        ? `mine:${mineRelation}`
        : parentIssueId
          ? `parent:${parentIssueId}`
          : projectId
            ? `project:${projectId}`
            : "workspace",
    ] as const,
};

export const agentActivityKeys = {
  all: (wsId: string) => ["workspaces", wsId, "agent-activity"] as const,
  last30d: (wsId: string) => [...agentActivityKeys.all(wsId), "30d"] as const,
};

export const agentEnvBatchPreviewKeys = {
  all: (wsId: string) => ["workspaces", wsId, "agent-env-batch-preview"] as const,
  preview: (wsId: string, agentIds: string[], setKeys: string[], unsetKeys: string[]) =>
    [...agentEnvBatchPreviewKeys.all(wsId), { agentIds, setKeys, unsetKeys }] as const,
};

export const agentRunCountsKeys = {
  all: (wsId: string) => ["workspaces", wsId, "agent-run-counts"] as const,
  last30d: (wsId: string) => [...agentRunCountsKeys.all(wsId), "30d"] as const,
};

// Dry run of a bulk env change, for the dialog's preview. Only key names are
// sent: what happens to each agent depends on which keys it already has, never
// on the values, so no secret enters the request or this cache.
export function agentEnvBatchPreviewOptions(
  wsId: string,
  agentIds: string[],
  setKeys: string[],
  unsetKeys: string[],
) {
  return queryOptions({
    queryKey: agentEnvBatchPreviewKeys.preview(wsId, agentIds, setKeys, unsetKeys),
    queryFn: () =>
      api.batchUpdateAgentEnv({
        agent_ids: agentIds,
        ...(setKeys.length > 0 ? { set: Object.fromEntries(setKeys.map((key) => [key, ""])) } : {}),
        ...(unsetKeys.length > 0 ? { unset: unsetKeys } : {}),
        dry_run: true,
      }),
    staleTime: 0,
    // A dry run describes env as it was when asked. Keep none once the dialog
    // that asked is gone, so reopening it after an apply never shows a stale
    // preview while the new one loads.
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
}

export const agentRuntimeConfigKeys = {
  agent: (wsId: string, agentId: string) =>
    ["workspaces", wsId, "agent-runtime-config", agentId] as const,
  current: (wsId: string, agentId: string, userId: string) =>
    [...agentRuntimeConfigKeys.agent(wsId, agentId), "current", userId] as const,
};

export function agentRuntimeCurrentConfigOptions(
  wsId: string,
  agentId: string,
  userId: string,
) {
  return queryOptions({
    queryKey: agentRuntimeConfigKeys.current(wsId, agentId, userId),
    queryFn: () => api.getAgentRuntimeCurrentConfig(agentId),
    enabled: !!wsId && !!agentId && !!userId,
  });
}

// Workspace-scoped agent task snapshot — every active task plus each agent's
// most recent terminal task. This is the single shared source of truth that
// powers per-agent presence derivation across the app. One fetch per
// workspace; all agent dots / hover cards / list rows derive presence from
// this cache with zero additional network traffic.
//
// Presence itself is derived from the active tasks only (see derive-presence.ts
// and #1823). The one terminal row per agent is used solely for the Squad hover
// card's "last activity" line; MUL-5436 tracks moving it to a dedicated lazy
// endpoint so this hot query stops carrying history at all.
//
// The 30s staleTime is a safety net only; the primary freshness signal is
// WS task events, which invalidate this query immediately. Without WS,
// presence still updates within 30s on focus / mount.
export function agentTaskSnapshotOptions(wsId: string) {
  return queryOptions({
    queryKey: agentTaskSnapshotKeys.list(wsId),
    queryFn: () => api.getAgentTaskSnapshot(),
    staleTime: 30 * 1000,
    gcTime: 5 * 60 * 1000,
    refetchOnWindowFocus: true,
    refetchOnReconnect: refetchOnReconnectWhileShown,
  });
}

// The presence projections stay mounted for the whole workspace session, so
// every open tab answers a browser `online` event. A hidden tab skips it and
// catches up through `refetchOnWindowFocus` when it is shown.
function refetchOnReconnectWhileShown(): boolean {
  return focusManager.isFocused();
}

// Working-agent summaries, optionally narrowed to a My Issues relation, to
// one issue's direct children, or to one project's issues. Task lifecycle
// WebSocket events invalidate every narrowing immediately; the short stale
// time is the reconnect / missed-event safety net.
export function workspaceWorkingAgentsOptions(
  wsId: string,
  type?: WorkspaceWorkingAgentType,
  mineRelation?: WorkspaceWorkingAgentMineRelation,
  parentIssueId?: string,
  projectId?: string,
) {
  return queryOptions({
    queryKey: workspaceWorkingAgentsKeys.list(
      wsId,
      type,
      mineRelation,
      parentIssueId,
      projectId,
    ),
    queryFn: () =>
      projectId
        ? api.getWorkspaceWorkingAgents(type, mineRelation, parentIssueId, projectId)
        : api.getWorkspaceWorkingAgents(type, mineRelation, parentIssueId),
    staleTime: 30 * 1000,
    gcTime: 5 * 60 * 1000,
    refetchOnWindowFocus: true,
    refetchOnReconnect: refetchOnReconnectWhileShown,
  });
}

// Workspace-wide daily task activity for the last 30 days, anchored on
// completed_at. One fetch backs both the Agents-list sparkline (which
// only uses the trailing 7 buckets via `summarizeActivityWindow`) and
// the agent detail "Last 30 days" panel. WS task lifecycle events
// invalidate this query in useRealtimeSync; the staleTime is a
// tab-focus safety net.
export function agentActivity30dOptions(wsId: string, originatorUserId?: string | null) {
  return queryOptions({
    queryKey: originatorUserId
      ? [...agentActivityKeys.last30d(wsId), "caller", originatorUserId]
      : agentActivityKeys.last30d(wsId),
    queryFn: () => api.getWorkspaceAgentActivity30d(originatorUserId),
    staleTime: 60 * 1000,
    gcTime: 5 * 60 * 1000,
    refetchOnWindowFocus: true,
  });
}

// Workspace-wide 30-day run counts for the Agents-list RUNS column. Same
// single-fetch / WS-invalidate pattern as activity24hOptions.
export function agentRunCounts30dOptions(wsId: string) {
  return queryOptions({
    queryKey: agentRunCountsKeys.last30d(wsId),
    queryFn: () => api.getWorkspaceAgentRunCounts(),
    staleTime: 60 * 1000,
    gcTime: 5 * 60 * 1000,
    refetchOnWindowFocus: true,
  });
}

export const agentTasksKeys = {
  all: (wsId: string) => ["workspaces", wsId, "agent-tasks"] as const,
  detail: (wsId: string, agentId: string) =>
    [...agentTasksKeys.all(wsId), agentId] as const,
};

// History is fetched one bounded page at a time. Aggregate metrics use
// agentActivity30dOptions so they do not depend on how many pages were opened.
// The Activity tab first shows 10 rows and reveals 20 more per click, so a
// page of 50 covers the first view; every task event refetches each loaded
// page, which keeps the page small.
export function agentTasksOptions(wsId: string, agentId: string) {
  return infiniteQueryOptions({
    queryKey: [...agentTasksKeys.detail(wsId, agentId), "pages"],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      api.listAgentTasksPage(agentId, { limit: 50, before: pageParam, signal }),
    getNextPageParam: (lastPage) => lastPage.nextCursor ?? undefined,
    staleTime: 30 * 1000,
    gcTime: 5 * 60 * 1000,
    refetchOnWindowFocus: true,
  });
}

/** Unfinished agent-creation conversations, scoped to the caller. */
export const agentBuilderSessionKeys = {
  all: (wsId: string) => ["workspace", wsId, "agent-builder-sessions"] as const,
  list: (wsId: string) => [...agentBuilderSessionKeys.all(wsId), "list"] as const,
};

export function agentBuilderSessionListOptions(wsId: string) {
  return queryOptions({
    queryKey: agentBuilderSessionKeys.list(wsId),
    queryFn: () => api.listAgentBuilderSessions(),
    enabled: wsId.length > 0,
    // Overrides the client-wide `staleTime: Infinity`. This list changes
    // through work done on another screen — starting a conversation, sending a
    // turn, an agent finally being created — and the surfaces that render it
    // mount on demand. Cached forever it would show the state of the first
    // visit: a user who just held a conversation comes back to "no drafts".
    staleTime: 0,
  });
}

export const taskContextReceiptKeys = {
  all: (wsId: string) => ["workspaces", wsId, "task-context-receipt"] as const,
  detail: (wsId: string, taskId: string) =>
    [...taskContextReceiptKeys.all(wsId), taskId] as const,
};

/**
 * A run's context receipt (MUL-9013). The daemon writes it once before the
 * agent starts (and again for a fresh-session retry), so a finished run's
 * receipt never changes; a live run's is refetched whenever the dialog opens.
 */
export function taskContextReceiptOptions(wsId: string, taskId: string) {
  return queryOptions({
    queryKey: taskContextReceiptKeys.detail(wsId, taskId),
    queryFn: () => api.getTaskContextReceipt(taskId),
    enabled: !!wsId && !!taskId,
    staleTime: 60_000,
  });
}

export const taskUsageKeys = {
  all: (wsId: string) => ["workspaces", wsId, "task-usage"] as const,
  detail: (wsId: string, taskId: string) =>
    [...taskUsageKeys.all(wsId), taskId] as const,
};

/**
 * One run's token usage, for the transcript dialog opened from a surface whose
 * task list does not carry usage. A live run's figure moves with every
 * task:usage snapshot, which invalidates this key for that task.
 */
export function taskUsageOptions(wsId: string, taskId: string) {
  return queryOptions({
    queryKey: taskUsageKeys.detail(wsId, taskId),
    queryFn: () => api.getTaskUsage(taskId),
    enabled: !!wsId && !!taskId,
  });
}

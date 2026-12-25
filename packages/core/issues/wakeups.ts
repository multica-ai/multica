import {
  infiniteQueryOptions,
  queryOptions,
  useMutation,
  useQueryClient,
  type QueryFilters,
} from "@tanstack/react-query";
import type { IssueWakeupInput, SystemWakeup, WorkspaceSystemWakeup, WorkspaceWakeupFilters } from "../types";
import { api } from "../api";
import { issueKeys } from "./queries";

/**
 * The workspace-wide lists and summaries of wakeup rules. They do not poll:
 * realtime sync refreshes them (realtime/use-realtime-sync.ts).
 */
export function wakeupOverviewFilters(workspaceId: string): QueryFilters[] {
  return [
    { queryKey: ["issue-wakeup-summaries", workspaceId] },
    { queryKey: ["issue-waiting-summaries", workspaceId] },
    { queryKey: ["issue-wakeup-paused", workspaceId] },
    { queryKey: ["workspace-wakeups", workspaceId] },
  ];
}

/** Everything read from the workspace's rules, for a change that names no issue. */
export function allWakeupFilters(workspaceId: string): QueryFilters[] {
  return [
    ...wakeupOverviewFilters(workspaceId),
    { queryKey: ["issue-wakeups", workspaceId] },
    { queryKey: ["issue-system-wakeups", workspaceId] },
    { queryKey: ["workspace-system-wakeups", workspaceId] },
  ];
}

export function workspaceWakeupSummariesOptions(workspaceId: string) {
  return queryOptions({
    queryKey: ["issue-wakeup-summaries", workspaceId],
    queryFn: () => api.listIssueWakeupSummaries(),
    enabled: !!workspaceId,
  });
}

export function workspaceWaitingSummariesOptions(workspaceId: string) {
  return queryOptions({
    queryKey: ["issue-waiting-summaries", workspaceId],
    queryFn: () => api.listIssueWaitingSummaries(),
    enabled: !!workspaceId,
  });
}

export function issueWakeupsOptions(workspaceId: string, issueId: string) {
  return queryOptions({
    queryKey: ["issue-wakeups", workspaceId, issueId],
    queryFn: () => api.listIssueWakeups(issueId),
    enabled: !!workspaceId && !!issueId,
  });
}

export function issueSystemWakeupsOptions(workspaceId: string, issueId: string) {
  return queryOptions({
    queryKey: ["issue-system-wakeups", workspaceId, issueId],
    queryFn: () => api.listIssueSystemWakeups(issueId),
    enabled: !!workspaceId && !!issueId,
  });
}

export function useCreateIssueWakeup(workspaceId: string, issueId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: IssueWakeupInput) => api.createIssueWakeup(issueId, input),
    onSettled: () => invalidateIssueWakeups(client, workspaceId, issueId),
  });
}

export function useUpdateIssueSystemWakeup(workspaceId: string, issueId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ rule, ...input }: { rule: SystemWakeup["rule"]; enabled?: boolean; instruction?: string }) =>
      api.updateIssueSystemWakeup(issueId, rule, input),
    onSettled: () =>
      Promise.all([
        client.invalidateQueries({ queryKey: issueSystemWakeupsOptions(workspaceId, issueId).queryKey }),
        client.invalidateQueries({ queryKey: ["workspace-wakeups", workspaceId] }),
        client.invalidateQueries({ queryKey: workspaceWaitingSummariesOptions(workspaceId).queryKey }),
        // The workspace default counts the issues that set their own rule.
        client.invalidateQueries({ queryKey: workspaceSystemWakeupsOptions(workspaceId).queryKey }),
      ]),
  });
}

/** Workspace defaults of the platform's rules, for Settings. */
export function workspaceSystemWakeupsOptions(workspaceId: string) {
  return queryOptions({
    queryKey: ["workspace-system-wakeups", workspaceId],
    queryFn: () => api.listWorkspaceSystemWakeups(),
    enabled: !!workspaceId,
  });
}

/** Changing a default reaches every issue that did not set its own. */
export function useUpdateWorkspaceSystemWakeup(workspaceId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ rule, ...input }: { rule: WorkspaceSystemWakeup["rule"]; enabled?: boolean; instruction?: string }) =>
      api.updateWorkspaceSystemWakeup(rule, input),
    onSettled: () =>
      Promise.all([
        client.invalidateQueries({ queryKey: workspaceSystemWakeupsOptions(workspaceId).queryKey }),
        client.invalidateQueries({ queryKey: ["issue-system-wakeups", workspaceId] }),
        client.invalidateQueries({ queryKey: ["workspace-wakeups", workspaceId] }),
        client.invalidateQueries({ queryKey: workspaceWaitingSummariesOptions(workspaceId).queryKey }),
      ]),
  });
}

/** The latest runs a rule started, for its trigger history. */
export function issueWakeupRunsOptions(workspaceId: string, issueId: string, wakeupId: string) {
  return queryOptions({
    queryKey: ["issue-wakeup-runs", workspaceId, issueId, wakeupId],
    queryFn: () => api.listIssueWakeupRuns(issueId, wakeupId),
    enabled: !!workspaceId && !!issueId && !!wakeupId,
    staleTime: 10_000,
  });
}

/** Rules the platform paused on open issues, for board cues. */
export function pausedWakeupsOptions(workspaceId: string) {
  return queryOptions({
    queryKey: ["issue-wakeup-paused", workspaceId],
    queryFn: () => api.listPausedWakeups(),
    enabled: !!workspaceId,
  });
}

function invalidateIssueWakeups(client: ReturnType<typeof useQueryClient>, workspaceId: string, issueId: string) {
  return Promise.all([
    client.invalidateQueries({ queryKey: ["workspace-wakeups", workspaceId] }),
    client.invalidateQueries({ queryKey: issueWakeupsOptions(workspaceId, issueId).queryKey }),
    client.invalidateQueries({ queryKey: workspaceWakeupSummariesOptions(workspaceId).queryKey }),
    client.invalidateQueries({ queryKey: workspaceWaitingSummariesOptions(workspaceId).queryKey }),
    client.invalidateQueries({ queryKey: pausedWakeupsOptions(workspaceId).queryKey }),
    client.invalidateQueries({ queryKey: ["issue-wakeup-runs", workspaceId, issueId] }),
    client.invalidateQueries({ queryKey: issueKeys.tasks(issueId) }),
  ]);
}

/** "Wake now": one run of the rule, as if it fired. */
export function useTriggerIssueWakeup(workspaceId: string, issueId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.triggerIssueWakeup(issueId, id),
    onSettled: () => invalidateIssueWakeups(client, workspaceId, issueId),
  });
}

export function useDeleteIssueWakeup(workspaceId: string, issueId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.deleteIssueWakeup(issueId, id),
    onSettled: () => invalidateIssueWakeups(client, workspaceId, issueId),
  });
}

export function useDisableIssueWakeup(workspaceId: string, issueId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.disableIssueWakeup(issueId, id),
    onSettled: () => invalidateIssueWakeups(client, workspaceId, issueId),
  });
}

export function useEnableIssueWakeup(workspaceId: string, issueId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({
      id,
      ...input
    }: {
      id: string;
      revision: number;
      at?: string;
      rearm?: boolean;
    }) => api.enableIssueWakeup(issueId, id, input),
    onSettled: () => invalidateIssueWakeups(client, workspaceId, issueId),
  });
}

/** Undoes a cancel and keeps the rule as it was. Enabling starts it over as the caller's. */
export function useRestoreIssueWakeup(workspaceId: string, issueId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ id, revision }: { id: string; revision: number }) =>
      api.restoreIssueWakeup(issueId, id, { revision }),
    onSettled: () => invalidateIssueWakeups(client, workspaceId, issueId),
  });
}

export function useEditWakeupInstruction(workspaceId: string, issueId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ id, ...input }: { id: string; instruction: string; expected_instruction: string; revision: number }) =>
      api.editIssueWakeupInstruction(issueId, id, input),
    onSettled: async () => {
      await Promise.all([
        client.invalidateQueries({ queryKey: ["workspace-wakeups", workspaceId] }),
        client.invalidateQueries({ queryKey: issueWakeupsOptions(workspaceId, issueId).queryKey }),
      ]);
    },
  });
}

export function workspaceWakeupsOptions(
  workspaceId: string,
  filters: WorkspaceWakeupFilters,
) {
  return queryOptions({
    queryKey: ["workspace-wakeups", workspaceId, filters],
    queryFn: () => api.listWorkspaceWakeups(filters),
    enabled: !!workspaceId,
  });
}

/** The workspace list, one `limit`-sized page per "Load more". */
export function workspaceWakeupsInfiniteOptions(
  workspaceId: string,
  filters: Omit<WorkspaceWakeupFilters, "offset">,
) {
  return infiniteQueryOptions({
    queryKey: ["workspace-wakeups", workspaceId, "pages", filters],
    initialPageParam: 0,
    queryFn: ({ pageParam }) => api.listWorkspaceWakeups({ ...filters, offset: pageParam }),
    getNextPageParam: (lastPage, pages) => {
      const loaded = pages.reduce((sum, page) => sum + page.items.length, 0);
      return lastPage.items.length > 0 && loaded < lastPage.total ? loaded : undefined;
    },
    enabled: !!workspaceId,
  });
}

export function useDisableWorkspaceWakeups(workspaceId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async (rows: { id: string; issue_id: string }[]) => {
      const failed: string[] = [];
      // Sequential requests bound load and retain precise partial-failure results.
      for (const row of rows) {
        try {
          await api.disableIssueWakeup(row.issue_id, row.id);
        } catch {
          failed.push(row.id);
        }
      }
      return { failed, succeeded: rows.length - failed.length };
    },
    onSettled: async (_data, _error, rows) => {
      await Promise.all([
        client.invalidateQueries({
          queryKey: ["workspace-wakeups", workspaceId],
        }),
        client.invalidateQueries({ queryKey: ["issue-wakeups", workspaceId] }),
        client.invalidateQueries({
          queryKey: ["issue-wakeup-summaries", workspaceId],
        }),
        client.invalidateQueries({
          queryKey: ["issue-waiting-summaries", workspaceId],
        }),
        client.invalidateQueries({ queryKey: ["issue-wakeup-paused", workspaceId] }),
        ...Array.from(new Set(rows.map((r) => r.issue_id))).map((id) =>
          client.invalidateQueries({ queryKey: issueKeys.tasks(id) }),
        ),
      ]);
    },
  });
}

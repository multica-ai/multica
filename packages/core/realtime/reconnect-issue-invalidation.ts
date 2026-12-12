import { useEffect } from "react";
import type { QueryClient } from "@tanstack/react-query";
import { issueKeys } from "../issues/queries";

// Reference-counted registry of canonical issue detail views currently visible
// per workspace (Issue detail page, Inbox right pane, Side Peek). Reference
// counting prevents React StrictMode double-mount or an overlapping Page +
// Side Peek unmount from clearing a still-mounted view.
const primaryIssueDetailsByWorkspace = new Map<string, Map<string, number>>();

export function registerPrimaryIssueDetail(
  wsId: string,
  issueId: string,
): () => void {
  if (!wsId || !issueId) return () => {};

  let workspaceEntries = primaryIssueDetailsByWorkspace.get(wsId);
  if (!workspaceEntries) {
    workspaceEntries = new Map<string, number>();
    primaryIssueDetailsByWorkspace.set(wsId, workspaceEntries);
  }
  workspaceEntries.set(issueId, (workspaceEntries.get(issueId) ?? 0) + 1);

  let released = false;
  return () => {
    if (released) return;
    released = true;
    const entries = primaryIssueDetailsByWorkspace.get(wsId);
    if (!entries) return;
    const nextCount = (entries.get(issueId) ?? 0) - 1;
    if (nextCount > 0) {
      entries.set(issueId, nextCount);
    } else {
      entries.delete(issueId);
      if (entries.size === 0) {
        primaryIssueDetailsByWorkspace.delete(wsId);
      }
    }
  };
}

export function useRegisterPrimaryIssueDetail(
  wsId: string | null | undefined,
  issueId: string | null | undefined,
): void {
  useEffect(() => {
    if (!wsId || !issueId) return;
    return registerPrimaryIssueDetail(wsId, issueId);
  }, [wsId, issueId]);
}

export function getActivePrimaryIssueDetailIds(wsId: string): ReadonlySet<string> {
  const entries = primaryIssueDetailsByWorkspace.get(wsId);
  if (!entries || entries.size === 0) return new Set<string>();
  return new Set<string>(entries.keys());
}

export function resetPrimaryIssueDetailRegistryForTests(): void {
  primaryIssueDetailsByWorkspace.clear();
}

/**
 * Splits workspace issue cache invalidation on WS reconnect / WSClient switch:
 * 1. Keep immediate refetch for lists, boards, sidebars, and issue sub-resources,
 *    while excluding `detail` and `identifier`.
 * 2. Immediately refetch only the canonical `detail` queries registered as active
 *    primary views on screen.
 * 3. Mark all remaining `detail` caches (Pinned, IssueChip, ChatContext, route
 *    aliases like `ENG-123`, inactive tabs) stale without firing immediate fetches.
 *
 * Each `invalidateQueries` call uses a distinct `queryKey` prefix/entry so
 * duplicate-invalidation assertions remain valid.
 */
export function invalidateWorkspaceIssueQueriesOnReconnect(
  qc: QueryClient,
  wsId: string,
): void {
  void qc.invalidateQueries({
    queryKey: issueKeys.all(wsId),
    predicate: (query) => {
      const scope = query.queryKey[2];
      return scope !== "detail" && scope !== "identifier";
    },
  });

  const primaryIds = getActivePrimaryIssueDetailIds(wsId);
  for (const issueId of primaryIds) {
    void qc.invalidateQueries({
      queryKey: issueKeys.detail(wsId, issueId),
      exact: true,
    });
  }

  void qc.invalidateQueries({
    queryKey: [...issueKeys.all(wsId), "detail"],
    predicate: (query) =>
      typeof query.queryKey[3] !== "string" || !primaryIds.has(query.queryKey[3]),
    refetchType: "none",
  });
}

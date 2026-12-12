import { hashKey, type QueryClient, type QueryKey } from "@tanstack/react-query";
import type { Issue, IssueSummary } from "../types";
import { issueKeys } from "./queries";

export interface IssueSummaryProjectionSnapshot {
  entries: [QueryKey, IssueSummary | null][];
}

export interface BatchSummaryProjectionCollector {
  capture: (snapshot: unknown) => void;
  finish: () => IssueSummaryProjectionSnapshot;
}

function patchIssueSummary(
  current: IssueSummary,
  patch: Partial<Issue>,
): IssueSummary {
  const next: IssueSummary = { ...current };
  if (patch.number !== undefined) next.number = patch.number;
  if (patch.identifier !== undefined) next.identifier = patch.identifier;
  if (patch.title !== undefined) next.title = patch.title;
  if (patch.status !== undefined) next.status = patch.status;
  if (Object.prototype.hasOwnProperty.call(patch, "status_category")) {
    next.status_category = patch.status_category;
  }
  if (Object.prototype.hasOwnProperty.call(patch, "status_name")) {
    next.status_name = patch.status_name;
  }
  if (patch.priority !== undefined) next.priority = patch.priority;
  if (patch.assignee_type !== undefined) next.assignee_type = patch.assignee_type;
  if (patch.assignee_id !== undefined) next.assignee_id = patch.assignee_id;
  if (patch.project_id !== undefined) next.project_id = patch.project_id;
  if (patch.revision !== undefined) next.revision = patch.revision;
  return next;
}

function isProjectionSnapshot(value: unknown): value is IssueSummaryProjectionSnapshot {
  return (
    !!value &&
    typeof value === "object" &&
    Array.isArray((value as IssueSummaryProjectionSnapshot).entries)
  );
}

/** Patch summary and cached identifier projections for `id` and return an
 *  opaque pre-change snapshot for rollback. */
export function applyIssueSummaryProjections(
  qc: QueryClient,
  wsId: string,
  id: string,
  patch: Partial<Issue>,
  acceptCurrent: (current: Pick<Issue, "revision">) => boolean,
): IssueSummaryProjectionSnapshot {
  const entries: [QueryKey, IssueSummary | null][] = [];

  const summaryKey = issueKeys.summary(wsId, id);
  const prevSummary = qc.getQueryData<IssueSummary | null>(summaryKey);
  if (prevSummary && acceptCurrent(prevSummary)) {
    entries.push([summaryKey, prevSummary]);
    qc.setQueryData<IssueSummary | null>(
      summaryKey,
      patchIssueSummary(prevSummary, patch),
    );
  }

  for (const [key, data] of qc.getQueriesData<IssueSummary | null>({
    queryKey: issueKeys.identifierAll(wsId),
  })) {
    if (!data || data.id !== id) continue;
    if (!acceptCurrent(data)) continue;
    entries.push([key, data]);
    qc.setQueryData<IssueSummary | null>(key, patchIssueSummary(data, patch));
  }

  return { entries };
}

/** Restore an opaque projection snapshot captured by `applyIssueSummaryProjections`
 *  or `createBatchSummaryProjectionCollector`. */
export function rollbackIssueSummaryProjections(
  qc: QueryClient,
  snapshot: unknown,
): void {
  if (!isProjectionSnapshot(snapshot)) return;
  for (const [key, prev] of snapshot.entries) {
    qc.setQueryData(key, prev);
  }
}

/** Merge per-issue projection snapshots across a batch update using first-wins
 *  per query key so repeated IDs preserve the pristine pre-batch state. */
export function createBatchSummaryProjectionCollector(): BatchSummaryProjectionCollector {
  const byHash = new Map<string, [QueryKey, IssueSummary | null]>();
  return {
    capture(snapshot: unknown) {
      if (!isProjectionSnapshot(snapshot)) return;
      for (const [key, prev] of snapshot.entries) {
        const hash = hashKey(key);
        if (!byHash.has(hash)) byHash.set(hash, [key, prev]);
      }
    },
    finish() {
      return { entries: [...byHash.values()] };
    },
  };
}

/** Invalidate summary and matching identifier caches for one or more issue IDs
 *  after failed optimistic writes or partial batch skips. */
export function invalidateIssueSummaryProjections(
  qc: QueryClient,
  wsId: string,
  issueIds: string | readonly string[],
): void {
  const ids = typeof issueIds === "string" ? [issueIds] : issueIds;
  if (ids.length === 0) return;
  const idSet = new Set(ids);
  for (const id of idSet) {
    qc.invalidateQueries({ queryKey: issueKeys.summary(wsId, id) });
  }
  qc.invalidateQueries({
    queryKey: issueKeys.identifierAll(wsId),
    predicate: (query) => {
      const data = query.state.data as IssueSummary | null | undefined;
      return !!data && idSet.has(data.id);
    },
  });
}

/** Remove summary and matching identifier caches when an issue is deleted. */
export function removeIssueSummaryProjections(
  qc: QueryClient,
  wsId: string,
  issueId: string,
): void {
  qc.removeQueries({ queryKey: issueKeys.summary(wsId, issueId) });
  for (const [key, data] of qc.getQueriesData<IssueSummary | null>({
    queryKey: issueKeys.identifierAll(wsId),
  })) {
    if (data?.id === issueId) {
      qc.removeQueries({ queryKey: key, exact: true });
    }
  }
}

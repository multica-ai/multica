import { hashKey, type QueryClient, type QueryFilters, type QueryKey } from "@tanstack/react-query";
import { markForCoalescedRefresh } from "../realtime/coalesced-refresh";
import { projectKeys } from "../projects/queries";
import type { Issue, IssueBlocker, IssueDuplicates, IssueUpdatedPayload, Project } from "../types";
import {
  bucketedListEntries,
  flatListEntries,
  issueArrayEntries,
  sidebarListEntries,
  tableRowEntries,
} from "./cache-coordinator";
import { issueKeys } from "./queries";

/**
 * Blocker and stage relations are computed by the server from other issues:
 * `blocked_by`, `blocked_count` and `blocking` carry the status and title of
 * the issues at the other end of each edge, `duplicate_of` those of the
 * original, and a staged sub-issue waits on its siblings in earlier stages. A
 * write to one issue therefore changes how a few other issues read. The
 * written issue itself is patched from its event
 * (`ws-updaters.ts`); these helpers refetch only the loaded snapshots whose
 * relations moved, through the coalesced window, so a hidden page waits until
 * it is shown. Invalidating every issue query of the workspace instead made
 * each open client refetch every mounted issue on any status change
 * (MUL-11678).
 */
interface RelationChange {
  /** Issues whose own blockers or stage changed. */
  issueIds?: readonly (string | null | undefined)[];
  /** Issues whose `blocking` list changed. Only the detail read carries it. */
  blockingIds?: readonly (string | null | undefined)[];
  /** Issues whose status or title changed or that are gone: snapshots that name
   *  them under `blocked_by`, `blocking` or `duplicate_of` are out of date. */
  citedIds?: readonly (string | null | undefined)[];
  /** Parents whose staged sub-issues gained, lost or reordered a stage. */
  stageParentIds?: readonly (string | null | undefined)[];
}

function idSet(ids: readonly (string | null | undefined)[] = []): Set<string> {
  return new Set(ids.filter((id): id is string => !!id));
}

/** Every loaded query that holds issue snapshots, with those snapshots. */
function issueSnapshotQueries(qc: QueryClient, wsId: string): [QueryKey, readonly Issue[]][] {
  const entries: [QueryKey, readonly Issue[]][] = [];
  for (const [key, issue] of qc.getQueriesData<Issue>({ queryKey: [...issueKeys.all(wsId), "detail"] })) {
    // An identifier-keyed entry only resolves the UUID (useCanonicalIssue).
    if (issue && key[3] === issue.id) entries.push([key, [issue]]);
  }
  for (const [key, data] of bucketedListEntries(qc, wsId)) {
    entries.push([key, Object.values(data.byStatus).flatMap((bucket) => bucket?.issues ?? [])]);
  }
  for (const [key, data] of flatListEntries(qc, wsId)) {
    entries.push([key, data.pages.flatMap((page) => page.issues)]);
  }
  for (const [key, data] of tableRowEntries(qc, wsId)) {
    entries.push([key, data.rows.map((row) => row.issue)]);
  }
  for (const [key, data] of sidebarListEntries(qc, wsId)) entries.push([key, data.issues]);
  entries.push(
    ...issueArrayEntries(qc, issueKeys.childrenAll(wsId)),
    ...issueArrayEntries(qc, issueKeys.projectGanttAll(wsId)),
  );
  return entries;
}

/** Refetch, in the coalesced window, the loaded snapshots a change made stale. */
function refreshIssueRelations(qc: QueryClient, wsId: string, change: RelationChange) {
  const own = idSet(change.issueIds);
  const blocking = idSet(change.blockingIds);
  const cited = idSet(change.citedIds);
  const stageParents = idSet(change.stageParentIds);
  if (own.size + blocking.size + cited.size + stageParents.size === 0) return;

  const cites = (refs: readonly IssueBlocker[] | undefined) => !!refs?.some((ref) => cited.has(ref.id));
  const isStale = (issue: Issue) =>
    own.has(issue.id) ||
    (issue.stage != null && !!issue.parent_issue_id && stageParents.has(issue.parent_issue_id)) ||
    cites(issue.blocked_by) ||
    cites(issue.blocking) ||
    (!!issue.duplicate_of && cited.has(issue.duplicate_of.id));
  const stale = new Set<string>();
  for (const [key, issues] of issueSnapshotQueries(qc, wsId)) {
    if (issues.some(isStale)) stale.add(hashKey(key));
  }
  for (const id of blocking) stale.add(hashKey(issueKeys.detail(wsId, id)));

  const filters: QueryFilters[] = [];
  if (stale.size > 0) {
    filters.push({ queryKey: issueKeys.all(wsId), predicate: (query) => stale.has(query.queryHash) });
  }
  if (cited.size > 0) {
    // The sidebar lists an issue's duplicates with their titles and statuses.
    filters.push({
      queryKey: issueKeys.duplicatesAll(wsId),
      predicate: (query) => {
        const data = query.state.data as IssueDuplicates | undefined;
        return !!data && [data.duplicate_of, ...data.duplicates].some((issue) => !!issue && cited.has(issue.id));
      },
    });
  }
  markForCoalescedRefresh(qc, wsId, filters);
}

/**
 * Loaded details of issues in private projects other than `issue`'s. A
 * broadcast leaves those out of `issue.blocked_by` (publicBlockerResponse),
 * so any of them may be a blocker the write added. Without a loaded project
 * list, every other project counts.
 */
function hiddenBlockerDetails(qc: QueryClient, wsId: string, issue: Partial<Issue>): string[] {
  const projects = qc.getQueryData<{ projects?: Project[] }>(projectKeys.list(wsId))?.projects;
  const isPrivate = (projectId: string) =>
    !projects || projects.some((project) => project.id === projectId && project.visibility === "private");
  return qc
    .getQueriesData<Issue>({ queryKey: [...issueKeys.all(wsId), "detail"] })
    .flatMap(([key, cached]) =>
      cached && key[3] === cached.id && cached.project_id && cached.project_id !== issue.project_id && isPrivate(cached.project_id)
        ? [cached.id]
        : [],
    );
}

/**
 * Run before `onIssueUpdated` patches the cache: the snapshots still hold the
 * relations from before the write.
 */
export function refreshRelationsAfterIssueUpdated(
  qc: QueryClient,
  wsId: string,
  payload: IssueUpdatedPayload,
) {
  const { issue } = payload;
  if (!issue?.id) return;
  const hierarchyChanged = !!(payload.parent_changed || payload.stage_changed);
  const blockersChanged = !!payload.blockers_changed;
  if (!payload.status_changed && !payload.title_changed && !hierarchyChanged && !blockersChanged) return;
  refreshIssueRelations(qc, wsId, {
    // The event's blocked_by is not applied (it is the writer's view), so the
    // issue's own snapshots refetch when its blockers or stage moved.
    issueIds: hierarchyChanged || blockersChanged ? [issue.id] : [],
    // Blockers it now waits on list it under `blocking`; the ones it stopped
    // waiting on still cite it, which `citedIds` finds.
    blockingIds: blockersChanged
      ? [...(issue.blocked_by ?? []).map((ref) => ref.id), ...hiddenBlockerDetails(qc, wsId, issue)]
      : [],
    citedIds: [issue.id],
    stageParentIds: hierarchyChanged ? [issue.parent_issue_id, payload.prev_parent_issue_id] : [],
  });
  if (payload.parent_changed) {
    // onIssueUpdated finds the old parent only when this issue is cached.
    const parents = [...idSet([issue.parent_issue_id, payload.prev_parent_issue_id])];
    markForCoalescedRefresh(qc, wsId, [
      ...parents.map((id) => ({ queryKey: issueKeys.children(wsId, id) })),
      { queryKey: issueKeys.childProgress(wsId) },
      { queryKey: issueKeys.childrenByParentsAll(wsId) },
    ]);
  }
}

/** Run before `onIssueCreated` adds the issue to the loaded lists. */
export function refreshRelationsAfterIssueCreated(qc: QueryClient, wsId: string, issue: Issue) {
  refreshIssueRelations(qc, wsId, {
    blockingIds: (issue.blocked_by ?? []).map((ref) => ref.id),
    stageParentIds: issue.stage != null ? [issue.parent_issue_id] : [],
  });
}

/** Run before `onIssueDeleted` drops the issue's caches. */
export function refreshRelationsAfterIssueDeleted(qc: QueryClient, wsId: string, issueId: string) {
  refreshIssueRelations(qc, wsId, {
    // Its blocker edges went with it.
    citedIds: [issueId],
    // Its sub-issues were detached, leaving their stages.
    stageParentIds: [issueId],
  });
}

import type { QueryClient } from "@tanstack/react-query";
import type { Issue } from "../types";

/**
 * Revisions of auxiliary issue writes (labels, metadata, properties, ...)
 * already applied to the caches. These events patch one field without
 * carrying a full snapshot, so `Issue.revision` keeps ordering full snapshots
 * and the newest auxiliary write per field is kept here.
 */
export const auxiliaryIssueRevisions = new WeakMap<QueryClient, Map<string, number>>();

export type AuxiliaryIssueProjection =
  | "generic"
  | "labels"
  | "metadata"
  | "properties"
  | "reactions";

export function auxiliaryIssueRevisionPrefix(wsId: string, issueId: string) {
  return `${wsId}:${issueId}:`;
}

function auxiliaryIssueRevisionKey(
  wsId: string,
  issueId: string,
  projection: AuxiliaryIssueProjection,
) {
  return `${auxiliaryIssueRevisionPrefix(wsId, issueId)}${projection}`;
}

export function recordAuxiliaryIssueRevision(
  qc: QueryClient,
  wsId: string,
  issueId: string,
  revision: number,
  projection: AuxiliaryIssueProjection,
) {
  let revisions = auxiliaryIssueRevisions.get(qc);
  if (!revisions) {
    revisions = new Map();
    auxiliaryIssueRevisions.set(qc, revisions);
  }
  const key = auxiliaryIssueRevisionKey(wsId, issueId, projection);
  if ((revisions.get(key) ?? 0) < revision) revisions.set(key, revision);
}

export function isOlderThanRecordedAuxiliaryProjection(
  qc: QueryClient,
  wsId: string,
  issueId: string,
  revision: number | undefined,
  projection: AuxiliaryIssueProjection,
) {
  if (revision === undefined) return false;
  const recorded = auxiliaryIssueRevisions
    .get(qc)
    ?.get(auxiliaryIssueRevisionKey(wsId, issueId, projection));
  return recorded !== undefined && revision < recorded;
}

const ROW_FIELDS = [
  ["labels", "labels"],
  ["metadata", "metadata"],
  ["properties", "properties"],
] as const satisfies readonly (readonly [AuxiliaryIssueProjection, keyof Issue])[];

/**
 * The snapshot to keep when a fetched row replaces a cached one. A response
 * read before a realtime write the cache already applied (a fetch in flight
 * while writes arrive, or a lagging read) must not roll that write back: keep
 * the cached snapshot when it is a newer full revision, and the cached field
 * when an auxiliary write newer than the response touched it.
 */
export function newerIssueSnapshot(
  qc: QueryClient,
  wsId: string,
  cached: Issue | undefined,
  incoming: Issue,
): Issue {
  if (!cached) return incoming;
  if (
    cached.revision !== undefined &&
    incoming.revision !== undefined &&
    cached.revision > incoming.revision
  ) {
    return cached;
  }
  let snapshot = incoming;
  for (const [projection, field] of ROW_FIELDS) {
    if (isOlderThanRecordedAuxiliaryProjection(qc, wsId, incoming.id, incoming.revision, projection)) {
      snapshot = { ...snapshot, [field]: cached[field] };
    }
  }
  return snapshot;
}

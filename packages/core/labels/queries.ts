import { queryOptions, type QueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type { Issue, IssueLabelsResponse, LabelResourceType } from "../types";

export const labelKeys = {
  all: (wsId: string) => ["labels", wsId] as const,
  list: (wsId: string, resourceType: LabelResourceType = "issue") =>
    [...labelKeys.all(wsId), "list", resourceType] as const,
  detail: (wsId: string, id: string) =>
    [...labelKeys.all(wsId), "detail", id] as const,
  byIssue: (wsId: string, issueId: string) =>
    [...labelKeys.all(wsId), "issue", issueId] as const,
  byResource: (wsId: string, resourceType: "agent" | "skill", resourceId: string) =>
    [...labelKeys.all(wsId), resourceType, resourceId] as const,
};

export function labelListOptions(wsId: string, resourceType: LabelResourceType = "issue") {
  return queryOptions({
    queryKey: labelKeys.list(wsId, resourceType),
    queryFn: () => api.listLabels(resourceType),
    select: (data) => data.labels,
  });
}

export function resourceLabelsOptions(
  wsId: string,
  resourceType: "agent" | "skill",
  resourceId: string,
) {
  return queryOptions({
    queryKey: labelKeys.byResource(wsId, resourceType, resourceId),
    queryFn: () => api.listLabelsForResource(resourceType, resourceId),
    select: (data) => data.labels,
    enabled: Boolean(resourceId),
  });
}

/** The part of an issue payload that answers its labels query. */
export type IssueLabelsSource = Pick<Issue, "labels" | "revision">;

function labelsFromIssue(issue: IssueLabelsSource | undefined): IssueLabelsResponse | undefined {
  return issue?.labels && { labels: issue.labels, issue_revision: issue.revision };
}

/** Pass a loaded `issue` to seed an empty cache entry from it instead of requesting its labels. */
export function issueLabelsOptions(wsId: string, issueId: string, issue?: IssueLabelsSource) {
  return queryOptions({
    queryKey: labelKeys.byIssue(wsId, issueId),
    queryFn: () => api.listLabelsForIssue(issueId),
    initialData: labelsFromIssue(issue),
    select: (data) => data.labels,
    enabled: Boolean(issueId),
  });
}

/** Store a fetched issue's labels as the answer to its labels query, unless the cached answer is at least as new. */
export function cacheIssueLabels(
  qc: QueryClient,
  wsId: string,
  issue: IssueLabelsSource & Pick<Issue, "id">,
) {
  qc.setQueryData<IssueLabelsResponse>(labelKeys.byIssue(wsId, issue.id), (old) =>
    // Skip with undefined: writing `old` back would clear its stale mark.
    old?.issue_revision !== undefined && (issue.revision ?? 0) <= old.issue_revision
      ? undefined
      : labelsFromIssue(issue),
  );
}

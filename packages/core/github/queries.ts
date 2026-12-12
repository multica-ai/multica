import { infiniteQueryOptions, queryOptions } from "@tanstack/react-query";
import { api } from "../api";
import type { IssuePullRequestSummary, MergedPullRequestBranch } from "../types";

export const githubKeys = {
  all: (wsId: string) => ["github", wsId] as const,
  installations: (wsId: string) => [...githubKeys.all(wsId), "installations"] as const,
  repositories: (wsId: string, installationId: string) =>
    [...githubKeys.all(wsId), "installations", installationId, "repositories"] as const,
  pullRequests: (issueId: string) => ["github", "pull-requests", issueId] as const,
  /** Under the same prefix as `pullRequests`, so every `pull_request` realtime
   *  event and link/unlink refreshes the issue views' PR chips too. */
  pullRequestSummaries: (wsId: string) => ["github", "pull-requests", "summaries", wsId] as const,
  /** Keyed by the branch names asked about, so two folders never share an
   *  answer. The list is sorted and joined: the same set is one cache entry. */
  mergedBranches: (wsId: string, branches: readonly string[]) =>
    ["github", "pull-requests", "merged-branches", wsId, [...branches].sort().join("\n")] as const,
};

export const githubInstallationsOptions = (wsId: string) =>
  queryOptions({
    queryKey: githubKeys.installations(wsId),
    queryFn: () => api.listGitHubInstallations(wsId),
    enabled: !!wsId,
  });

export const githubInstallationRepositoriesOptions = (
  wsId: string,
  installationId: string,
) =>
  infiniteQueryOptions({
    queryKey: githubKeys.repositories(wsId, installationId),
    queryFn: ({ pageParam }) =>
      api.listGitHubInstallationRepositories(wsId, installationId, {
        page: pageParam,
        per_page: 100,
      }),
    initialPageParam: 1,
    getNextPageParam: (lastPage) => lastPage.next_page ?? undefined,
    enabled: !!wsId && !!installationId,
  });

export type IssuePullRequestSummariesByIssue = Readonly<
  Record<string, readonly IssuePullRequestSummary[]>
>;

/**
 * Every linked PR in the workspace, grouped by issue id (newest first). One
 * workspace-wide read backs the PR chips on board cards, list rows and table
 * cells; enable it only while one of those surfaces shows PRs.
 */
export const issuePullRequestSummariesOptions = (wsId: string) =>
  queryOptions({
    queryKey: githubKeys.pullRequestSummaries(wsId),
    queryFn: async (): Promise<IssuePullRequestSummariesByIssue> => {
      const { pull_requests } = await api.listIssuePullRequestSummaries();
      const byIssue: Record<string, IssuePullRequestSummary[]> = {};
      for (const pr of pull_requests) {
        (byIssue[pr.issue_id] ??= []).push(pr);
      }
      return byIssue;
    },
    enabled: !!wsId,
  });

/**
 * How many branch names one merged-PR lookup may carry. The server refuses more,
 * and a folder (or an issue) with more unmerged branches has a different problem.
 */
export const MERGED_BRANCH_LOOKUP_MAX = 100;

/** Branch name -> the merged PR that carried it, newest merge winning. */
export type MergedPullRequestBranchesByBranch = Readonly<
  Record<string, MergedPullRequestBranch>
>;

/**
 * The merged PR that carried each of these branch names, if any.
 *
 * A folder asks with the branches it still has unmerged, so work that already
 * landed upstream can be labelled instead of looking forgotten. The answer is a
 * lookup by name — the repository itself is on the member's machine and never
 * travels — which is why it cannot say whether the branch is merged locally.
 * Empty `branches` disables the query: there is nothing to ask.
 */
export const mergedPullRequestBranchesOptions = (wsId: string, branches: readonly string[]) =>
  queryOptions({
    queryKey: githubKeys.mergedBranches(wsId, branches),
    queryFn: async (): Promise<MergedPullRequestBranchesByBranch> => {
      const { branches: rows } = await api.listMergedPullRequestBranches(branches);
      const byBranch: Record<string, MergedPullRequestBranch> = {};
      // Newest merge first, so the first row per branch is the one to keep.
      for (const row of rows) byBranch[row.branch] ??= row;
      return byBranch;
    },
    enabled: !!wsId && branches.length > 0,
    // A merge that just happened upstream is not urgent to show, and the folder's
    // own state only changes on delivery or a local merge.
    staleTime: 60_000,
  });

export const issuePullRequestsOptions = (issueId: string) =>
  queryOptions({
    queryKey: githubKeys.pullRequests(issueId),
    queryFn: () => api.listIssuePullRequests(issueId),
    enabled: !!issueId,
  });

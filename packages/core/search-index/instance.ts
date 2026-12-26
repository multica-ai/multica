import { api } from "../api";
import type {
  Issue,
  IssueStatus,
  ProjectStatus,
  SearchChatsResponse,
  SearchDocsResponse,
  SearchIssuesResponse,
  SearchProjectsResponse,
} from "../types";
import { LocalSearchIndexClient, startSearchIndexWorker } from "./client";
import type {
  SearchIssueLite,
  SearchIssuesLiteResponse,
  SearchProjectsLiteResponse,
  SearchScope,
} from "./engine";

let client: LocalSearchIndexClient | null = null;
const fullIssueByLite = new WeakMap<SearchIssueLite, Issue>();

/** The tab-wide local search index (MUL-7754). */
export function getLocalSearchIndex(): LocalSearchIndexClient {
  client ??= new LocalSearchIndexClient(() => api, startSearchIndexWorker);
  return client;
}

type SearchParams = Parameters<typeof api.searchIssues>[0] & { scope?: SearchScope };
type ProjectSearchParams = Parameters<typeof api.searchProjects>[0] & { scope?: SearchScope };

/**
 * Issue search that answers from the local index when it can and asks the
 * server otherwise. Results have the server's shape and order either way.
 */
export async function searchIssues(params: SearchParams): Promise<SearchIssuesResponse> {
  const local = await getLocalSearchIndex().searchIssues(params);
  if (local) return local;
  if (params.signal?.aborted) return { issues: [] };
  const { scope: _scope, ...apiParams } = params;
  return api.searchIssues(apiParams);
}

/** Project search with the same local-first behavior as `searchIssues`. */
export async function searchProjects(params: ProjectSearchParams): Promise<SearchProjectsResponse> {
  const local = await getLocalSearchIndex().searchProjects(params);
  if (local) return local;
  if (params.signal?.aborted) return { projects: [] };
  const { scope: _scope, ...apiParams } = params;
  return api.searchProjects(apiParams);
}

/**
 * RAM-only title/identifier issue search for inline `@` / `#` pickers.
 * Skips comments, descriptions, and IndexedDB reads when the local index is
 * serving; falls back cleanly to `api.searchIssues` otherwise.
 */
export async function searchIssuesLite(params: SearchParams): Promise<SearchIssuesLiteResponse> {
  const local = await getLocalSearchIndex().searchIssuesLite(params);
  if (local) return local;
  if (params.signal?.aborted) return { issues: [] };
  const { scope: _scope, ...apiParams } = params;
  // The local answer above matches titles only, so callers do not count on
  // comment matches and have nothing to report when they are missing.
  const remote = await api.searchIssues({ ...apiParams, allow_partial: true });
  return {
    issues: remote.issues.map((issue) => {
      const lite: SearchIssueLite = {
        id: issue.id,
        identifier: issue.identifier,
        number: issue.number,
        title: issue.title,
        status: issue.status as IssueStatus,
        ...(issue.status_category ? { status_category: issue.status_category } : {}),
        project_id: issue.project_id ?? null,
        parent_issue_id: issue.parent_issue_id ?? null,
        duplicate_of: issue.duplicate_of ?? null,
        ...(issue.match_source ? { match_source: issue.match_source } : {}),
      };
      fullIssueByLite.set(lite, issue);
      return lite;
    }),
  };
}

/**
 * Resolves a full `Issue` for a `SearchIssueLite` candidate on demand (e.g.
 * when the user confirms a row in `IssuePickerModal`).
 * - Server fallback rows already carry their full `Issue` via WeakMap (0 I/O).
 * - Local RAM hits perform a single targeted IndexedDB read in the worker (0 network).
 * - Falls back to `api.getIssue(id)` if the record is missing from the local store.
 */
export async function resolveSearchIssue(candidate: SearchIssueLite): Promise<Issue | null> {
  const cached = fullIssueByLite.get(candidate);
  if (cached) return cached;
  const local = await getLocalSearchIndex().getIssue(candidate.id);
  if (local) return local;
  if (typeof api.getIssue === "function") {
    try {
      return await api.getIssue(candidate.id);
    } catch {
      return null;
    }
  }
  return null;
}

/**
 * RAM-only project title search for inline `@` pickers.
 * Skips descriptions and IndexedDB reads when the local index is serving;
 * falls back cleanly to `api.searchProjects` otherwise.
 */
export async function searchProjectsLite(params: ProjectSearchParams): Promise<SearchProjectsLiteResponse> {
  const local = await getLocalSearchIndex().searchProjectsLite(params);
  if (local) return local;
  if (params.signal?.aborted) return { projects: [] };
  const { scope: _scope, ...apiParams } = params;
  const remote = await api.searchProjects(apiParams);
  return {
    projects: remote.projects.map((project) => ({
      id: project.id,
      title: project.title,
      icon: project.icon ?? null,
      status: project.status as ProjectStatus,
      archived_at: project.archived_at ?? null,
      ...(project.match_source ? { match_source: project.match_source } : {}),
    })),
  };
}

/**
 * Doc search. The local index does not hold docs yet, so the server always
 * answers; callers go through here so docs join the local-first path in one
 * place when it does.
 */
export async function searchDocs(params: Parameters<typeof api.searchDocs>[0]): Promise<SearchDocsResponse> {
  return api.searchDocs(params);
}

/** Chat messages stay on the server, outside the workspace index. */
export async function searchChats(params: Parameters<typeof api.searchChatSessions>[0]): Promise<SearchChatsResponse> {
  return api.searchChatSessions(params);
}

/** Whether searches in this tab are currently answered locally. */
export function isLocalSearchReady(): boolean {
  return getLocalSearchIndex().isServing();
}

/** Destroys this device's local copies of a workspace the user can no longer read. */
export function forgetLocalSearchIndex(workspaceId: string): Promise<void> {
  return getLocalSearchIndex().forget(workspaceId);
}

/** Deletes every local search index on this device. */
export function wipeLocalSearchIndex(): Promise<void> {
  return getLocalSearchIndex().wipe();
}

import type { SearchIndexIssue, SearchIssuesResponse, SearchProjectsResponse } from "../types";
import type {
  IssueSearchParams,
  SearchIssuesLiteResponse,
  SearchProjectsLiteResponse,
} from "./engine";

export type SearchKind = "issues" | "projects" | "issues-lite" | "projects-lite";

export type SearchResultPayload =
  | SearchIssuesResponse
  | SearchProjectsResponse
  | SearchIssuesLiteResponse
  | SearchProjectsLiteResponse
  | null;

/** Messages between a tab and the search index worker (MUL-7754). */

export interface IndexTarget {
  userId: string;
  workspaceId: string;
  /** Sent with every request the tab makes on the worker's behalf. */
  workspaceSlug: string;
  /** The workspace's current issue prefix; search results are named with it. */
  issuePrefix?: string;
}

export function indexTargetKey(target: Pick<IndexTarget, "userId" | "workspaceId">): string {
  return `${target.userId}:${target.workspaceId}`;
}

/** What the worker cannot see for itself about a tab. */
export interface PageState {
  visible: boolean;
  /** The tab's realtime connection is up, so changes arrive as events. */
  live: boolean;
}

export type FetchOp = "manifest" | "snapshot" | "changes";

export type TabMessage =
  | { type: "attach"; target: IndexTarget }
  | { type: "detach" }
  /** The tab is going away (pagehide); forget its port. */
  | { type: "close" }
  | { type: "page-state"; state: PageState }
  /** Something changed; `now` syncs at once, even while no tab is visible. */
  | { type: "poke"; now?: boolean }
  | { type: "ping" }
  | { type: "search"; id: number; kind: SearchKind; params: IssueSearchParams }
  | { type: "get-issue"; id: number; issueId: string }
  | { type: "fetch-result"; id: number; ok: true; data: unknown }
  | { type: "fetch-result"; id: number; ok: false; status?: number; code?: string; message: string }
  | { type: "wipe"; id: number }
  /** Access to the workspace ended (deleted, removed, left): destroy its copies. */
  | { type: "forget"; workspaceId: string }
  /** The user's current workspaces: destroy copies of any other workspace or user. */
  | { type: "prune"; userId: string; workspaceIds: string[] };

export type WorkerMessage =
  | { type: "hello" }
  | { type: "serving"; key: string; serving: boolean }
  | {
      type: "fetch";
      id: number;
      op: FetchOp;
      workspaceSlug: string;
      params: { afterNumber?: number; cursor?: string; limit?: number };
    }
  | { type: "search-result"; id: number; result: SearchResultPayload }
  | { type: "issue-result"; id: number; issue: SearchIndexIssue | null }
  | { type: "wiped"; id: number };

import type { SearchIssuesResponse, SearchProjectsResponse } from "../types";
import type { IssueSearchParams } from "./engine";
import type { IssueTableContext, IssueTableRequest, IssueTableResponse } from "./table-engine";

/** Messages between a tab and the search index worker (MUL-7754). */

export interface IndexTarget {
  userId: string;
  workspaceId: string;
  /** Sent with every request the tab makes on the worker's behalf. */
  workspaceSlug: string;
}

export function indexTargetKey(target: Pick<IndexTarget, "userId" | "workspaceId">): string {
  return `${target.userId}:${target.workspaceId}`;
}

export type FetchOp = "manifest" | "snapshot" | "changes";

export type TabMessage =
  | { type: "attach"; target: IndexTarget }
  | { type: "detach" }
  /** The tab is going away (pagehide); forget its port. */
  | { type: "close" }
  | { type: "poke" }
  | { type: "ping" }
  | { type: "search"; id: number; kind: "issues" | "projects"; params: IssueSearchParams }
  /** An issue table request; `continuation` pages a local cursor. */
  | { type: "table"; id: number; request: IssueTableRequest; context: IssueTableContext; continuation: boolean }
  /** Catch up now, and say when a catch-up that started after this is done. */
  | { type: "sync"; id: number }
  | { type: "fetch-result"; id: number; ok: true; data: unknown }
  | { type: "fetch-result"; id: number; ok: false; status?: number; message: string }
  | { type: "wipe"; id: number }
  /** Access to the workspace ended (deleted, removed, left): destroy its copies. */
  | { type: "forget"; workspaceId: string }
  /** The user's current workspaces: destroy copies of any other workspace or user. */
  | { type: "prune"; userId: string; workspaceIds: string[] };

export type WorkerMessage =
  | { type: "hello" }
  /** `table`: whether the issue table can be answered locally too. */
  | { type: "serving"; key: string; serving: boolean; table: boolean }
  | {
      type: "fetch";
      id: number;
      op: FetchOp;
      workspaceSlug: string;
      params: { afterNumber?: number; cursor?: string; limit?: number };
    }
  | { type: "search-result"; id: number; result: SearchIssuesResponse | SearchProjectsResponse | null }
  | { type: "table-result"; id: number; result: IssueTableResponse | null }
  /** The catch-up a `sync` asked for finished; `table` as in `serving`. */
  | { type: "synced"; id: number; table: boolean }
  /**
   * A catch-up this tab did not ask for changed issues or projects, so its
   * issue table answers may be out of date.
   */
  | { type: "changed"; key: string }
  | { type: "wiped"; id: number };

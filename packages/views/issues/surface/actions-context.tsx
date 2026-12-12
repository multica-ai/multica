"use client";

import { createContext, useContext, type ReactNode } from "react";
import type {
  BatchIssueLabelOps,
  BatchIssuePropertyOps,
  BatchUpdateIssuesResponse,
  Issue,
  UpdateIssueRequest,
} from "@multica/core/types";
import type { IssueCreateDefaults } from "./types";

export type IssueSurfaceMutationOptions = {
  errorMessage?: string;
  onSuccess?: (issue: Issue) => void;
  onError?: (err: unknown) => void;
  onSettled?: () => void;
};

export interface IssueSurfaceActions {
  isPending: boolean;
  createIssue: (defaults?: IssueCreateDefaults) => void;
  /**
   * Resolves once the write is saved and rejects when it fails, so a caller
   * can act on the outcome after its own view is gone. `options` callbacks
   * stay observer-scoped and are skipped once the calling view unmounts.
   */
  updateIssue: (
    issueId: string,
    updates: Partial<UpdateIssueRequest>,
    options?: IssueSurfaceMutationOptions,
  ) => Promise<void>;
  moveIssue: (
    issueId: string,
    updates: Partial<UpdateIssueRequest>,
    options?: IssueSurfaceMutationOptions,
  ) => void;
  /** Resolves with the server's per-issue results; it skips the ones its per-issue guards refuse. */
  batchUpdate: (
    issueIds: string[],
    updates: Partial<UpdateIssueRequest>,
    ops?: { labels?: BatchIssueLabelOps; properties?: BatchIssuePropertyOps },
  ) => Promise<BatchUpdateIssuesResponse>;
  batchDelete: (issueIds: string[]) => Promise<void>;
}

const IssueSurfaceActionsContext = createContext<IssueSurfaceActions | null>(
  null,
);

export function IssueSurfaceActionsProvider({
  actions,
  children,
}: {
  actions: IssueSurfaceActions;
  children: ReactNode;
}) {
  return (
    <IssueSurfaceActionsContext.Provider value={actions}>
      {children}
    </IssueSurfaceActionsContext.Provider>
  );
}

export function useIssueSurfaceActionsOptional() {
  return useContext(IssueSurfaceActionsContext);
}

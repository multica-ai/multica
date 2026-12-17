"use client";

import { createContext, useContext } from "react";
import type { IssueStatus, UpdateIssueRequest } from "@multica/core/types";

/**
 * Keyboard-flow `/` actions provided by IssueDetail to its comment and reply
 * composers (`/status`, `/wakeup`). Composers rendered standalone (tests or
 * non-issue surfaces) receive `null` and omit those entries from `/` cleanly.
 */
export interface IssueSlashActions {
  status: IssueStatus;
  projectId: string | null;
  issue: { id: string; identifier: string };
  canOpenWakeup: boolean;
  onUpdateStatus: (updates: Partial<UpdateIssueRequest>) => void;
  onOpenWakeup: () => void;
}

export const IssueSlashActionsContext = createContext<IssueSlashActions | null>(null);

export function useIssueSlashActions(): IssueSlashActions | null {
  return useContext(IssueSlashActionsContext);
}

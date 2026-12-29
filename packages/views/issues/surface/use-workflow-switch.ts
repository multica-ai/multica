"use client";

import { useMemo } from "react";
import {
  defaultWorkflow,
  resolveSelectedWorkflow,
  useIssueWorkflows,
  useProjectWorkflowBindings,
  workspaceWorkflowOptions,
} from "@multica/core/issue-workflows";
import type { IssueWorkflow } from "@multica/core/types";

/**
 * The workflow switch of an issue surface (MUL-12100).
 *
 * A project surface offers the project's bound workflows in binding order;
 * every other surface offers the whole workspace, Default included, in name
 * order. The user's choice lives in the view store (persisted per user per
 * view, outside the saved-view query); a choice that is no longer an option —
 * unbound, deleted, another workspace — falls back to the context default: a
 * project's first binding, or the workspace Default.
 */
export interface WorkflowSwitch {
  /** The switch options in display order; empty until loaded. */
  options: IssueWorkflow[];
  /** The workflow the surface narrows to; null while no option is known. */
  selected: IssueWorkflow | null;
  /** The remembered selection, honored only while it is still an option. */
  storedId: string | null;
  select: (workflowId: string | null) => void;
}

export function useWorkflowSwitch(
  wsId: string,
  projectId: string | undefined,
  storedId: string | null,
  select: (workflowId: string | null) => void,
): WorkflowSwitch {
  const { workflows: workspaceWorkflows } = useIssueWorkflows(wsId);
  const { workflows: boundWorkflows } = useProjectWorkflowBindings(wsId, projectId);
  return useMemo(() => {
    if (projectId) {
      const options = boundWorkflows;
      return {
        options,
        selected: resolveSelectedWorkflow(options, storedId, options[0]?.id ?? null),
        storedId,
        select,
      };
    }
    const options = workspaceWorkflowOptions(workspaceWorkflows);
    return {
      options,
      selected: resolveSelectedWorkflow(options, storedId, defaultWorkflow(workspaceWorkflows)?.id ?? null),
      storedId,
      select,
    };
  }, [boundWorkflows, projectId, select, storedId, workspaceWorkflows]);
}

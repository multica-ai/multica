import { defaultWorkflow, useIssueWorkflows, useProjectWorkflow } from "@multica/core/issue-workflows";
import type { IssueStatus, IssueWorkflow } from "@multica/core/types";

/**
 * The status columns of a surface whose columns follow a workflow (MUL-7420):
 * the workflow's steps, in workflow order, narrowed to `visible` (hidden-column
 * preferences and status filters). Without a workflow the catalog-ordered
 * `visible` list passes through unchanged. `visible === null` returns every
 * step.
 */
export function workflowColumns(
  visible: readonly IssueStatus[] | null,
  workflow: IssueWorkflow | null,
): IssueStatus[] {
  if (!workflow) return visible ? [...visible] : [];
  const keys = workflow.steps.map((s) => s.status_key as IssueStatus);
  if (!visible) return keys;
  const allowed = new Set(visible);
  return keys.filter((key) => allowed.has(key));
}

/**
 * A view may pick its column order without changing any issue's workflow.
 * Keep the preference while the workspace list is loading or stale. Explicit
 * status filters can still reach a status outside the chosen workflow.
 */
export function useColumnWorkflow(
  wsId: string,
  projectId: string | null | undefined,
  hasStatusFilter: boolean,
  columnWorkflowId?: string | null,
) {
  const { workflows } = useIssueWorkflows(wsId);
  const projectWorkflow = useProjectWorkflow(wsId, projectId);
  const available = workflows.filter((w) => w.workspace_id === wsId && w.steps.length > 0);
  const selected = available.find((w) => w.id === columnWorkflowId);
  const scopeWorkflow = selected ?? (projectId ? projectWorkflow : defaultWorkflow(available));
  return {
    workflow: hasStatusFilter ? null : scopeWorkflow,
    scopeWorkflow,
    workflows: available,
    preserveWorkflowOrder: !!selected && !hasStatusFilter,
  };
}

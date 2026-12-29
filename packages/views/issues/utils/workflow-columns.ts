import { defaultWorkflow, resolveProjectWorkflow, useIssueWorkflows, useProjectWorkflow } from "@multica/core/issue-workflows";
import type { IssueStatus, IssueWorkflow } from "@multica/core/types";
import type { Issue, Project } from "@multica/core/types";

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
 * The workflow a surface's columns follow (MUL-7420). A project surface shows
 * its project's columns. Elsewhere, columns follow Default.
 * A status outside the workflow is never a column; a status filter
 * that picks keys explicitly shows exactly those — on a project too, which is
 * how an issue left in a status its workflow no longer lists is found.
 */
export function useColumnWorkflow(
  wsId: string,
  projectId: string | null | undefined,
  hasStatusFilter: boolean,
): { workflow: IssueWorkflow | null } {
  const { workflows } = useIssueWorkflows(wsId);
  const projectWorkflow = useProjectWorkflow(wsId, projectId);
  if (hasStatusFilter) return { workflow: null };
  if (projectId) return { workflow: projectWorkflow };
  return { workflow: defaultWorkflow(workflows) };
}

/**
 * Whether `issue` belongs to workflow `workflowId` (MUL-12100): created
 * inside it, or — for the legacy NULL rows — following a project whose
 * default resolves to it, or following no project's Default. The client-side
 * twin of the server's table-query membership predicate, used by the surfaces
 * that filter rows themselves (Gantt's scheduled window).
 */
export function issueBelongsToWorkflow(
  issue: Pick<Issue, "workflow_id" | "project_id">,
  workflowId: string,
  workflows: readonly IssueWorkflow[],
  projects: readonly Pick<Project, "id" | "workflow_id">[],
): boolean {
  if (issue.workflow_id) return issue.workflow_id === workflowId;
  if (!issue.project_id) return defaultWorkflow(workflows)?.id === workflowId;
  const project = projects.find((p) => p.id === issue.project_id);
  return resolveProjectWorkflow(workflows, project)?.id === workflowId;
}

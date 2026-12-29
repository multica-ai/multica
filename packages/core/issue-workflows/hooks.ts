import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { projectListOptions } from "../projects/queries";
import type { IssueWorkflow, Project } from "../types";
import {
  defaultWorkflow,
  issueWorkflowListOptions,
  projectWorkflowBindingsOptions,
  projectBoundWorkflows,
  resolveProjectWorkflow,
} from "./queries";

const EMPTY: IssueWorkflow[] = [];

/** The workspace's workflows, in name order. Empty until loaded. */
export function useIssueWorkflows(wsId: string): { workflows: IssueWorkflow[]; isLoaded: boolean } {
  const { data } = useQuery({ ...issueWorkflowListOptions(wsId), enabled: Boolean(wsId) });
  return useMemo(() => ({ workflows: data ?? EMPTY, isLoaded: data !== undefined }), [data]);
}

/**
 * A project's bound workflows, in binding order (MUL-12100). Empty while
 * loading; the server folds a legacy binding-less project down to its alias,
 * or the workspace Default, so a loaded list is never empty.
 */
export function useProjectWorkflowBindings(
  wsId: string,
  projectId: string | null | undefined,
): { workflows: IssueWorkflow[]; bindingIds: string[]; isLoaded: boolean } {
  const { workflows: workspaceWorkflows } = useIssueWorkflows(wsId);
  const enabled = Boolean(wsId) && Boolean(projectId);
  const { data: bindingIds, isSuccess } = useQuery({
    ...projectWorkflowBindingsOptions(wsId, projectId ?? ""),
    enabled,
  });
  return useMemo(() => {
    const ids = bindingIds ?? [];
    return {
      workflows: projectBoundWorkflows(workspaceWorkflows, ids),
      bindingIds: ids,
      isLoaded: !enabled || isSuccess,
    };
  }, [bindingIds, enabled, isSuccess, workspaceWorkflows]);
}

/**
 * A project and the workflow it uses. `workflow` is null for the Default
 * workflow — including while either list is still loading, which renders the
 * Default behavior rather than an empty board.
 *
 * `defaultWorkflow` is the workspace Default itself, null until loaded or on a
 * server without workflows. An issue outside any project offers its statuses.
 * (MUL-8121)
 */
export function useProjectWithWorkflow(
  wsId: string,
  projectId: string | null | undefined,
): { project: Project | null; workflow: IssueWorkflow | null; defaultWorkflow: IssueWorkflow | null } {
  const { workflows } = useIssueWorkflows(wsId);
  const { data: projects } = useQuery({
    ...projectListOptions(wsId),
    enabled: Boolean(wsId) && Boolean(projectId),
  });
  return useMemo(() => {
    const project = projectId ? projects?.find((p) => p.id === projectId) ?? null : null;
    return {
      project,
      workflow: resolveProjectWorkflow(workflows, project),
      defaultWorkflow: defaultWorkflow(workflows),
    };
  }, [projectId, projects, workflows]);
}

/** The workflow a project uses, or null for the Default workflow. */
export function useProjectWorkflow(
  wsId: string,
  projectId: string | null | undefined,
): IssueWorkflow | null {
  return useProjectWithWorkflow(wsId, projectId).workflow;
}

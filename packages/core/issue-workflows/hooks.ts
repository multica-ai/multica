import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { projectListOptions } from "../projects/queries";
import type { IssueWorkflow, Project } from "../types";
import {
  defaultWorkflow,
  issueWorkflowExistenceOptions,
  issueWorkflowListOptions,
  resolveProjectWorkflow,
} from "./queries";

const EMPTY: IssueWorkflow[] = [];

/** The workspace's workflows, in name order. Empty until loaded. */
export function useIssueWorkflows(wsId: string): { workflows: IssueWorkflow[]; isLoaded: boolean } {
  const { data } = useQuery({ ...issueWorkflowListOptions(wsId), enabled: Boolean(wsId) });
  return useMemo(() => ({ workflows: data ?? EMPTY, isLoaded: data !== undefined }), [data]);
}

/**
 * - `present`: in the list, or no workflow was asked for
 * - `checking`: still loading the list, or asking the server about a workflow it lacks
 * - `gone`: the server's current list lacks it, so it was deleted
 * - `unverified`: the server could not be asked, or its answer was unusable
 */
export type IssueWorkflowPresence = "present" | "checking" | "gone" | "unverified";

/**
 * Whether a workflow still exists. The cached list cannot tell on its own: it
 * lacks a workflow created moments ago until its realtime event refreshes it.
 */
export function useIssueWorkflowPresence(wsId: string, workflowId: string | null): IssueWorkflowPresence {
  const list = useQuery({ ...issueWorkflowListOptions(wsId), enabled: Boolean(wsId) });
  const listed = list.data?.some((w) => w.id === workflowId);
  const existence = useQuery({
    ...issueWorkflowExistenceOptions(wsId, workflowId ?? ""),
    enabled: Boolean(wsId) && Boolean(workflowId) && listed === false,
  });
  if (!workflowId || listed) return "present";
  if (listed === false) {
    if (existence.data === false) return "gone";
    return existence.isFetching ? "checking" : "unverified";
  }
  return list.isPaused || list.isError ? "unverified" : "checking";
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

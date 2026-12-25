import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";
import { projectListOptions } from "../projects/queries";
import type { IssueWorkflow, Project } from "../types";
import { defaultWorkflow, issueWorkflowListOptions, resolveProjectWorkflow } from "./queries";

const EMPTY: IssueWorkflow[] = [];

/** The workspace's workflows, in name order. Empty until loaded. */
export function useIssueWorkflows(wsId: string): { workflows: IssueWorkflow[]; isLoaded: boolean } {
  const { data } = useQuery({ ...issueWorkflowListOptions(wsId), enabled: Boolean(wsId) });
  return useMemo(() => ({ workflows: data ?? EMPTY, isLoaded: data !== undefined }), [data]);
}

/**
 * - `present`: in the list, not yet loaded, or no workflow asked for
 * - `checking`: not in the cached list; asking the server for a fresh one
 * - `gone`: not in a list fetched since, so it was deleted
 * - `unverified`: not in the cached list, and the server could not be asked
 */
export type IssueWorkflowPresence = "present" | "checking" | "gone" | "unverified";

/**
 * Whether a workflow still exists. The cached list alone cannot tell: it lacks
 * a workflow created moments ago until its realtime event refreshes the list.
 */
export function useIssueWorkflowPresence(wsId: string, workflowId: string | null): IssueWorkflowPresence {
  const { data, dataUpdatedAt, isError, isFetching, isPaused, refetch } = useQuery({
    ...issueWorkflowListOptions(wsId),
    enabled: Boolean(wsId),
  });
  const absent = Boolean(workflowId) && data !== undefined && !data.some((w) => w.id === workflowId);
  const [asked, setAsked] = useState<{ workflowId: string | null; dataUpdatedAt: number } | null>(null);
  useEffect(() => {
    if (!absent) return;
    setAsked({ workflowId, dataUpdatedAt });
    void refetch();
    return () => setAsked(null);
    // Asks once per absence; the list this fetches changes `dataUpdatedAt`.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [absent, workflowId, refetch]);

  if (!absent) return "present";
  if (asked?.workflowId !== workflowId) return "checking";
  if (dataUpdatedAt !== asked.dataUpdatedAt) return "gone";
  return !isFetching && (isError || isPaused) ? "unverified" : "checking";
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

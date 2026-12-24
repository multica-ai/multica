"use client";

import { useState, type ComponentProps } from "react";
import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useFeatureEnabled } from "@multica/core/config";
import { issueAppCallsOptions } from "@multica/core/connected-apps";
import { COMPOSIO_MCP_APPS_FLAG, PLUGINS_V1_FLAG } from "@multica/core/feature-flags";
import { issuePullRequestsOptions } from "@multica/core/github";
import { useWorkspaceId } from "@multica/core/hooks";
import { issueWakeupsOptions } from "@multica/core/issues";
import { childIssuesOptions, issueDuplicatesOptions, issueEnvironmentsOptions, issueTasksOptions } from "@multica/core/issues/queries";
import { useExecutionLogStore, type IssueSidebarSection } from "@multica/core/issues/stores";
import { pluginInstallationsOptions } from "@multica/core/plugins";
import { quickActionListOptions } from "@multica/core/quick-actions";
import { IssueSidebarSections } from "./issue-sidebar-settings";

/**
 * Whether a query still has a first answer to wait for. One failed attempt is
 * an answer: retries take seconds, and nothing below should wait for them.
 */
export const awaitingFirstAnswer = (query: Pick<UseQueryResult, "isPending" | "fetchStatus" | "failureCount">) =>
  query.isPending && query.fetchStatus === "fetching" && query.failureCount === 0;

/**
 * The issue sidebar's sections, revealed from the top down: one that is still
 * loading keeps the sections below it hidden, so nothing on screen moves when
 * it arrives. Sections share their queries with this component, so they all
 * load at once however they are ordered.
 */
export function IssueSidebarSectionsInOrder({
  issueId,
  loading,
  ...props
}: Omit<ComponentProps<typeof IssueSidebarSections>, "loading"> & {
  issueId: string;
  /** Sections whose data the page itself loads. */
  loading: Partial<Record<IssueSidebarSection, boolean>>;
}) {
  const wsId = useWorkspaceId();
  const shown = (section: IssueSidebarSection) => props.available.includes(section);
  const pluginsEnabled = useFeatureEnabled(PLUGINS_V1_FLAG, false);
  const appsEnabled = useFeatureEnabled(COMPOSIO_MCP_APPS_FLAG, false);
  const quickActions = useQuery({ ...quickActionListOptions(wsId), enabled: shown("quick_actions") });
  const wakeups = useQuery({ ...issueWakeupsOptions(wsId, issueId), enabled: shown("wakeups") });
  const plugins = useQuery({ ...pluginInstallationsOptions(wsId), enabled: pluginsEnabled && shown("plugins") });
  const duplicates = useQuery({ ...issueDuplicatesOptions(wsId, issueId), enabled: shown("relations") });
  const pullRequests = useQuery({ ...issuePullRequestsOptions(issueId), enabled: shown("pull_requests") });
  const environments = useQuery({ ...issueEnvironmentsOptions(wsId, issueId), enabled: shown("environments") });
  const apps = useQuery({ ...issueAppCallsOptions(wsId, issueId), enabled: appsEnabled && shown("apps") });
  const runs = useQuery({ ...issueTasksOptions(issueId), enabled: shown("execution_log") });
  // Whether there are sub-issues decides the execution log's scope. Their runs
  // load beside that list, and only for as long as the log would show them.
  const subIssues = useQuery({ ...childIssuesOptions(wsId, issueId), enabled: shown("execution_log") });
  const includeSubIssues = useExecutionLogStore((s) => s.includeSubIssues);
  const needsSubIssueRuns =
    shown("execution_log") && includeSubIssues && (subIssues.isPending || !!subIssues.data?.length);
  const subIssueRuns = useQuery({ ...issueTasksOptions(issueId, true), enabled: needsSubIssueRuns });
  const executionLogLoading =
    awaitingFirstAnswer(runs) ||
    awaitingFirstAnswer(subIssues) ||
    (needsSubIssueRuns && awaitingFirstAnswer(subIssueRuns));
  // Once revealed, a new scope (a ticked box, a first sub-issue) loads inside
  // the section instead of hiding it again.
  const [executionLogRevealed, setExecutionLogRevealed] = useState(false);
  if (!executionLogRevealed && !executionLogLoading) setExecutionLogRevealed(true);
  return (
    <IssueSidebarSections
      {...props}
      loading={{
        ...loading,
        quick_actions: awaitingFirstAnswer(quickActions),
        wakeups: awaitingFirstAnswer(wakeups),
        plugins: awaitingFirstAnswer(plugins),
        relations: loading.relations || awaitingFirstAnswer(duplicates),
        pull_requests: awaitingFirstAnswer(pullRequests),
        environments: awaitingFirstAnswer(environments),
        apps: awaitingFirstAnswer(apps),
        execution_log: !executionLogRevealed && executionLogLoading,
      }}
    />
  );
}

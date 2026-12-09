"use client";

import { useCallback } from "react";
import { useQuery } from "@tanstack/react-query";
import { RotateCcw } from "@multica/ui/icons";
import { issueTasksOptions } from "@multica/core/issues";
import type { AgentTask, DelegatedFailureContext } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { useT } from "../../i18n";

interface RecoverySourceInfo {
  delegatedFailure?: DelegatedFailureContext;
  fallbackFailedAgentId?: string;
}

/**
 * Lightweight recovery source chip ("Recovered Lambda failure" / "Recovered
 * MUL-10855 failure") on a coordinator reply produced by a delegated-failure
 * recovery run (MUL-10854). Mirrors WakeupSourceChip styling and renders
 * nothing for ordinary replies.
 */
export function DelegatedFailureSourceChip({
  issueId,
  taskId,
}: {
  issueId: string;
  taskId: string;
}) {
  const select = useCallback(
    (tasks: AgentTask[]): RecoverySourceInfo | null => {
      const task = tasks.find((t) => t.id === taskId);
      if (!task) return null;
      const isRecovery =
        Boolean(task.delegated_failure) ||
        task.attribution?.evidence?.kind === "delegated_failure";
      if (!isRecovery) return null;
      if (task.delegated_failure) {
        return { delegatedFailure: task.delegated_failure };
      }
      const failedTaskId = task.attribution?.evidence?.ref_id;
      const failedTask = failedTaskId
        ? tasks.find((t) => t.id === failedTaskId)
        : undefined;
      return { fallbackFailedAgentId: failedTask?.agent_id };
    },
    [taskId],
  );
  const { data } = useQuery({ ...issueTasksOptions(issueId), select });
  if (!data) return null;
  return <DelegatedFailureSourceChipLabel info={data} />;
}

function DelegatedFailureSourceChipLabel({ info }: { info: RecoverySourceInfo }) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const df = info.delegatedFailure;

  let label: string;
  if (df && !df.same_issue && df.failed_issue_identifier) {
    label = t(($) => $.delegated_failure.recovered_chip_issue, {
      target: df.failed_issue_identifier,
    });
  } else {
    const agentName =
      df?.failed_agent_name ||
      (df?.failed_agent_id ? getActorName("agent", df.failed_agent_id) : "") ||
      (info.fallbackFailedAgentId ? getActorName("agent", info.fallbackFailedAgentId) : "");
    label = agentName
      ? t(($) => $.delegated_failure.recovered_chip_agent, { name: agentName })
      : t(($) => $.delegated_failure.recovered_chip_generic);
  }

  return (
    <span
      className="inline-flex min-w-0 max-w-64 items-center gap-1 rounded-sm bg-muted px-1.5 py-0.5 text-micro text-muted-foreground"
      title={label}
    >
      <RotateCcw className="size-3 shrink-0" aria-hidden="true" />
      <span className="truncate">{label}</span>
    </span>
  );
}

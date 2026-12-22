"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeftRight, Loader2, Lock } from "@multica/ui/icons";
import { toast } from "sonner";
import { dispatchReasonCode, errorCode } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  agentTaskSnapshotOptions,
  isAgentRuntimeBound,
  useWorkspacePresenceMap,
} from "@multica/core/agents";
import { useReassignQueuedIssueRun } from "@multica/core/issues/mutations";
import { issueDetailOptions, issueTasksOptions } from "@multica/core/issues/queries";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import { useActorName } from "@multica/core/workspace/hooks";
import type { AgentTask } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { ActorAvatar } from "../../common/actor-avatar";
import { matchesPinyin } from "../../editor/extensions/pinyin-match";
import { useT } from "../../i18n";
import { canAssignAgent } from "./pickers/assignee-picker";
import {
  PickerEmpty,
  PickerSection,
  PropertyPicker,
} from "./pickers/property-picker";
import {
  canSwitchQueuedTask,
  classifySwitchCandidates,
  willSwitchUpdateIssueAssignee,
  type SwitchAgentCandidate,
} from "./queued-agent-switch";

interface SwitchQueuedAgentPickerProps {
  task: AgentTask;
  issueId: string;
  /**
   * "button" renders the compact inline button on comment run rows;
   * "icon" renders a quiet icon trigger for sidebar / header-popover rows.
   */
  variant?: "button" | "icon";
  /** Collapses the button label to icon-only inside narrow `@container/run` cards. */
  compactOnNarrow?: boolean;
  align?: "start" | "center" | "end";
  onSwitched?: () => void;
}

export function SwitchQueuedAgentPicker({
  task,
  issueId,
  variant = "button",
  compactOnNarrow = false,
  align = "end",
  onSwitched,
}: SwitchQueuedAgentPickerProps) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const [open, setOpen] = useState(false);
  const [filter, setFilter] = useState("");
  const reassign = useReassignQueuedIssueRun(issueId);

  if (!canSwitchQueuedTask(task)) return null;

  const currentAgentName = getActorName("agent", task.agent_id);
  const switching = reassign.isPending;

  const handleSelect = (candidate: SwitchAgentCandidate) => {
    if (switching) return;
    setOpen(false);
    setFilter("");
    // Use mutateAsync().then(...) rather than per-call mutate({ onSuccess, onError }):
    // React Query skips per-call callbacks if this picker unmounts mid-flight (e.g.
    // a WS task:cancelled event hides the superseded queued row or the daemon claims
    // the run right before a 409 response arrives).
    void reassign.mutateAsync({ taskId: task.id, agentId: candidate.agent.id }).then(
      (res) => {
        toast.success(
          res.coalesced
            ? t(($) => $.inline_run.switch_coalesced, { name: candidate.agent.name })
            : t(($) => $.inline_run.switch_success, { name: candidate.agent.name }),
        );
        onSwitched?.();
      },
      (err: unknown) => {
        const code = typeof errorCode === "function" ? errorCode(err) : undefined;
        const reason = typeof dispatchReasonCode === "function" ? dispatchReasonCode(err) : undefined;
        if (code === "task_no_longer_queued") {
          toast.info(t(($) => $.inline_run.switch_already_started, { name: currentAgentName }));
        } else if (code === "target_already_pending") {
          toast.info(t(($) => $.inline_run.switch_target_pending, { name: candidate.agent.name }));
        } else if (reason === "invocation_not_allowed") {
          toast.error(t(($) => $.inline_run.switch_forbidden));
        } else {
          toast.error(t(($) => $.inline_run.switch_failed));
        }
      },
    );
  };

  const triggerLabel = switching
    ? t(($) => $.inline_run.switching_agent)
    : t(($) => $.inline_run.switch_agent);

  const triggerRender =
    variant === "icon" ? (
      <button
        type="button"
        disabled={switching}
        aria-label={triggerLabel}
        onClick={(e) => e.stopPropagation()}
        className="flex items-center justify-center rounded-xs p-1 text-muted-foreground transition-colors hover:bg-accent/50 hover:text-foreground disabled:cursor-not-allowed disabled:opacity-50"
      />
    ) : (
      <Button
        type="button"
        size="xs"
        variant="outline"
        disabled={switching}
        aria-label={triggerLabel}
        className={cn(
          "shrink-0",
          compactOnNarrow && "@max-[32rem]/run:size-6 @max-[32rem]/run:p-0",
        )}
      />
    );

  const triggerContent =
    variant === "icon" ? (
      switching ? (
        <Loader2 className="h-3.5 w-3.5 animate-spin motion-reduce:animate-none" />
      ) : (
        <ArrowLeftRight className="h-3.5 w-3.5" />
      )
    ) : (
      <>
        {switching ? (
          <Loader2 className="size-3 animate-spin motion-reduce:animate-none" />
        ) : (
          <ArrowLeftRight className="size-3" />
        )}
        <span className={cn(compactOnNarrow && "@max-[32rem]/run:sr-only")}>
          {t(($) => $.inline_run.switch_agent_short)}
        </span>
      </>
    );

  return (
    <PropertyPicker
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) setFilter("");
      }}
      width="w-72"
      align={align}
      searchable
      searchPlaceholder={t(($) => $.inline_run.switch_search_placeholder)}
      onSearchChange={setFilter}
      triggerRender={triggerRender}
      trigger={triggerContent}
      tooltip={variant === "icon" ? triggerLabel : undefined}
      footer={open ? <SwitchFooterNote task={task} issueId={issueId} /> : undefined}
    >
      {open ? (
        <SwitchAgentOptions
          task={task}
          issueId={issueId}
          filter={filter}
          onSelect={handleSelect}
        />
      ) : null}
    </PropertyPicker>
  );
}

function SwitchFooterNote({ task, issueId }: { task: AgentTask; issueId: string }) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const { data: issue } = useQuery({
    ...issueDetailOptions(wsId, issueId),
    enabled: Boolean(wsId && issueId),
  });
  const updatesAssignee = willSwitchUpdateIssueAssignee(task, issue);
  return (
    <p className="px-2 py-1 text-micro leading-snug text-muted-foreground">
      {updatesAssignee
        ? t(($) => $.inline_run.switch_footer_updates_assignee)
        : t(($) => $.inline_run.switch_footer_run_only)}
    </p>
  );
}

function SwitchAgentOptions({
  task,
  issueId,
  filter,
  onSelect,
}: {
  task: AgentTask;
  issueId: string;
  filter: string;
  onSelect: (candidate: SwitchAgentCandidate) => void;
}) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const user = useAuthStore((s) => s.user);
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const { data: runtimes = [] } = useQuery(runtimeListOptions(wsId));
  const { data: snapshot = [] } = useQuery(agentTaskSnapshotOptions(wsId));
  const { data: issueTasks = [] } = useQuery(issueTasksOptions(issueId));
  const { byAgent } = useWorkspacePresenceMap(wsId);

  const memberRole = members.find((m) => m.user_id === user?.id)?.role;
  const query = filter.trim().toLowerCase();

  const grouped = useMemo(() => {
    const eligible = agents.filter(
      (a) =>
        !a.archived_at &&
        isAgentRuntimeBound(a) &&
        canAssignAgent(a, user?.id, memberRole) &&
        (!query || a.name.toLowerCase().includes(query) || matchesPinyin(a.name, query)),
    );
    return classifySwitchCandidates({
      agents: eligible,
      runtimes,
      snapshot,
      issueTasks,
      currentAgentId: task.agent_id,
      issueId,
      presenceByAgent: byAgent,
    });
  }, [agents, user?.id, memberRole, query, runtimes, snapshot, issueTasks, task.agent_id, issueId, byAgent]);

  const totalCount = grouped.available.length + grouped.busy.length + grouped.offline.length;
  if (totalCount === 0) {
    if (query) return <PickerEmpty />;
    return (
      <div className="px-2 py-3 text-center text-body text-muted-foreground">
        {t(($) => $.inline_run.switch_no_other_agents)}
      </div>
    );
  }

  const renderCandidate = (candidate: SwitchAgentCandidate) => {
    const { agent, presence, bucket, busyReason } = candidate;
    const isAvailable = bucket === "available";
    const metaLabel = isAvailable
      ? presence.capacity > 0
        ? t(($) => $.inline_run.switch_meta_available_slots, {
            running: presence.runningCount,
            capacity: presence.capacity,
          })
        : t(($) => $.inline_run.switch_meta_available)
      : bucket === "offline"
        ? t(($) => $.inline_run.switch_meta_offline)
        : busyReason === "runtime_full"
          ? t(($) => $.inline_run.switch_meta_runtime_full)
          : busyReason === "busy_on_issue"
            ? t(($) => $.inline_run.switch_meta_busy_on_issue)
            : t(($) => $.inline_run.switch_meta_busy_slots, {
                running: presence.runningCount,
                capacity: presence.capacity,
              });

    return (
      <button
        key={agent.id}
        type="button"
        data-picker-item
        onClick={() => onSelect(candidate)}
        className="relative flex w-full items-center gap-2 rounded-menu-item px-2 py-1.5 text-left text-body transition-colors hover:bg-accent in-data-[menu-gliding]:bg-transparent in-data-[menu-gliding]:hover:bg-transparent"
      >
        <ActorAvatar actorType="agent" actorId={agent.id} size="sm" showStatusDot profileLink={false} />
        <span className={cn("min-w-0 flex-1 truncate", !isAvailable && "text-muted-foreground")}>
          {agent.name}
        </span>
        {agent.visibility === "private" && (
          <Lock className="size-3 shrink-0 text-muted-foreground" />
        )}
        <span
          className={cn(
            "shrink-0 whitespace-nowrap text-micro tabular-nums",
            isAvailable
              ? "font-medium text-success"
              : bucket === "offline"
                ? "text-faint-foreground"
                : "text-muted-foreground",
          )}
        >
          {metaLabel}
        </span>
      </button>
    );
  };

  return (
    <>
      {grouped.available.length > 0 && (
        <PickerSection label={t(($) => $.inline_run.switch_group_available)}>
          {grouped.available.map(renderCandidate)}
        </PickerSection>
      )}
      {grouped.busy.length > 0 && (
        <PickerSection label={t(($) => $.inline_run.switch_group_busy)}>
          {grouped.busy.map(renderCandidate)}
        </PickerSection>
      )}
      {grouped.offline.length > 0 && (
        <PickerSection label={t(($) => $.inline_run.switch_group_offline)}>
          {grouped.offline.map(renderCandidate)}
        </PickerSection>
      )}
    </>
  );
}

"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Check, CheckCircle2, CircleEqual, Loader2, UserMinus } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { cn } from "@multica/ui/lib/utils";
import { errorCode } from "@multica/core/api";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { useUpdateIssue } from "@multica/core/issues/mutations";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { stepHandsOff, workflowStep } from "@multica/core/issue-workflows";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import { useModalStore } from "@multica/core/modals";
import { useActorName } from "@multica/core/workspace/hooks";
import type {
  CommentReplyAction,
  IssueAssigneeType,
  IssuePriority,
  TimelineEntry,
  UpdateIssueRequest,
} from "@multica/core/types";
import { ActorAvatar } from "../../common/actor-avatar";
import { useT } from "../../i18n";
import { useStatusLabel } from "../utils/status-label";
import { useIssueStatusOptions } from "../utils/status-options";
import { StatusIcon } from "./status-icon";
import { PriorityIcon } from "./priority-icon";

export interface CommentReplyActionsProps {
  issueId: string;
  entry: TimelineEntry;
  /** Whether the thread containing this comment is already resolved. */
  threadResolved?: boolean;
  onUpdateIssue?: (
    updates: Partial<UpdateIssueRequest>,
    options?: { skipRunConfirm?: boolean },
  ) => void;
  onResolveToggle?: (commentId: string, resolved: boolean) => void;
  className?: string;
}

/**
 * Built-in one-click issue actions attached by an agent run (MUL-11939).
 *
 * Each button executes a deterministic Multica mutation directly through the
 * existing issue/comment paths (reusing permissions, workflow handoff
 * confirmations, undo toasts, and realtime sync) without waking another agent
 * run. Applied state is derived live from the current issue and thread so
 * buttons never drift out of sync with reality.
 */
export function CommentReplyActions(props: CommentReplyActionsProps) {
  const { entry } = props;
  const actions = !isDeletedComment(entry) ? entry.reply_actions : null;
  if (!actions || actions.length === 0) return null;
  return <CommentReplyActionsInner {...props} actions={actions} />;
}

function CommentReplyActionsInner({
  issueId,
  entry,
  actions,
  threadResolved = false,
  onUpdateIssue,
  onResolveToggle,
  className,
}: CommentReplyActionsProps & { actions: CommentReplyAction[] }) {
  const wsId = useCurrentWorkspace()?.id ?? "";
  const guest = useIsGuest(wsId || undefined);
  if (!wsId || guest) return null;
  return (
    <CommentReplyActionsBar
      wsId={wsId}
      issueId={issueId}
      entry={entry}
      actions={actions}
      threadResolved={threadResolved}
      onUpdateIssue={onUpdateIssue}
      onResolveToggle={onResolveToggle}
      className={className}
    />
  );
}

function CommentReplyActionsBar({
  wsId,
  issueId,
  entry,
  actions,
  threadResolved = false,
  onUpdateIssue,
  onResolveToggle,
  className,
}: CommentReplyActionsProps & { wsId: string; actions: CommentReplyAction[] }) {
  const { t } = useT("issues");
  const { t: tModals } = useT("modals");

  const { data: issue } = useQuery({
    ...issueDetailOptions(wsId, issueId),
    enabled: wsId !== "" && issueId !== "",
  });

  const { categoryOf, colorOf, iconOf } = useIssueStatuses(wsId);
  const statusLabelOf = useStatusLabel(wsId);
  const { options: statusOptions, workflow } = useIssueStatusOptions(
    wsId,
    issue?.project_id,
    issue?.status ?? null,
  );
  const { getActorName } = useActorName();
  const openModal = useModalStore((s) => s.open);
  const updateIssue = useUpdateIssue();
  const [busyIndex, setBusyIndex] = useState<number | null>(null);

  if (!issue) return null;

  const hasNonResolveAction = actions.some((a) => a.type !== "resolve_thread");

  const priorityLabel = (priority: IssuePriority) => {
    switch (priority) {
      case "urgent":
        return t(($) => $.priority.urgent);
      case "high":
        return t(($) => $.priority.high);
      case "medium":
        return t(($) => $.priority.medium);
      case "low":
        return t(($) => $.priority.low);
      case "none":
        return t(($) => $.priority.none);
    }
  };

  const runMarkDuplicate = async (
    index: number,
    targetId: string,
    targetIdentifier: string,
  ) => {
    if (busyIndex !== null) return;
    setBusyIndex(index);
    try {
      await updateIssue.mutateAsync({
        id: issue.id,
        status: "cancelled",
        duplicate_of_issue_id: targetId,
      });
      toast.success(
        tModals(($) => $.mark_duplicate.toast_success, {
          identifier: targetIdentifier,
        }),
      );
    } catch (err) {
      switch (errorCode(err)) {
        case "duplicate_target_is_duplicate":
          toast.error(
            tModals(($) => $.mark_duplicate.error_target_is_duplicate, {
              identifier: targetIdentifier,
            }),
          );
          break;
        case "issue_has_duplicates":
          toast.error(tModals(($) => $.mark_duplicate.error_has_duplicates));
          break;
        default:
          toast.error(
            err instanceof Error && err.message
              ? err.message
              : t(($) => $.detail.update_failed),
          );
      }
    } finally {
      setBusyIndex(null);
    }
  };

  const renderAppliedPill = (key: string, label: string) => (
    <span
      key={key}
      aria-disabled="true"
      data-reply-action-applied="true"
      className="inline-flex h-7 items-center gap-1.5 rounded-button-sm border border-border/60 bg-muted/45 px-2.5 text-label text-muted-foreground select-none"
    >
      <Check className="size-3.5 shrink-0 text-success" />
      <span className="truncate">{label}</span>
    </span>
  );

  const renderUnavailablePill = (key: string, label: string, reason: string) => (
    <TooltipHint key={key} label={reason}>
      <span
        aria-disabled="true"
        data-reply-action-unavailable="true"
        className="inline-flex h-7 items-center gap-1.5 rounded-button-sm border border-border/60 bg-muted/35 px-2.5 text-label text-muted-foreground select-none"
      >
        <span className="truncate">{label}</span>
      </span>
    </TooltipHint>
  );

  const renderAction = (action: CommentReplyAction, index: number) => {
    const busy = busyIndex === index;
    const anyBusy = busyIndex !== null;

    switch (action.type) {
      case "set_status": {
        const label = statusLabelOf(action.status);
        if (issue.status === action.status) {
          return renderAppliedPill(
            `status-${action.status}`,
            t(($) => $.comment.reply_actions.already_status, { status: label }),
          );
        }
        const allowed = statusOptions.some((o) => o.key === action.status);
        if (!allowed) {
          return renderUnavailablePill(
            `status-${action.status}`,
            t(($) => $.comment.reply_actions.set_status, { status: label }),
            t(($) => $.comment.reply_actions.status_unavailable),
          );
        }
        if (!onUpdateIssue) return null;
        return (
          <Button
            key={`status-${action.status}`}
            type="button"
            size="sm"
            variant="outline"
            disabled={anyBusy}
            data-reply-action="set_status"
            className="h-7 gap-1.5 px-2.5 text-label font-medium text-foreground shadow-surface"
            onClick={() => {
              if (workflow && stepHandsOff(workflowStep(workflow, action.status))) {
                openModal("issue-workflow-handoff", {
                  issueId: issue.id,
                  identifier: issue.identifier,
                  status: action.status,
                });
                return;
              }
              onUpdateIssue({ status: action.status });
            }}
          >
            <StatusIcon
              status={action.status}
              category={categoryOf(action.status)}
              color={colorOf(action.status)}
              icon={iconOf(action.status)}
              className="size-3.5 shrink-0"
            />
            <span>{t(($) => $.comment.reply_actions.set_status, { status: label })}</span>
          </Button>
        );
      }

      case "mark_duplicate": {
        const identifier = action.duplicate_of_identifier || action.duplicate_of_issue_id.slice(0, 8);
        if (
          issue.status === "cancelled" &&
          issue.duplicate_of?.id === action.duplicate_of_issue_id
        ) {
          return renderAppliedPill(
            `dup-${action.duplicate_of_issue_id}`,
            t(($) => $.comment.reply_actions.already_duplicate, { identifier }),
          );
        }
        return (
          <Button
            key={`dup-${action.duplicate_of_issue_id}`}
            type="button"
            size="sm"
            variant="outline"
            disabled={anyBusy}
            data-reply-action="mark_duplicate"
            className="h-7 gap-1.5 px-2.5 text-label font-medium text-foreground shadow-surface"
            onClick={() => {
              void runMarkDuplicate(index, action.duplicate_of_issue_id, identifier);
            }}
          >
            {busy ? (
              <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
            ) : (
              <CircleEqual className="size-3.5 shrink-0 text-muted-foreground" />
            )}
            <span>{t(($) => $.comment.reply_actions.mark_duplicate, { identifier })}</span>
          </Button>
        );
      }

      case "assign": {
        const isUnassign = !action.assignee_type || !action.assignee_id;
        if (isUnassign) {
          if (!issue.assignee_id) {
            return renderAppliedPill(
              "assign-none",
              t(($) => $.comment.reply_actions.already_unassigned),
            );
          }
          if (!onUpdateIssue) return null;
          return (
            <Button
              key="assign-none"
              type="button"
              size="sm"
              variant="outline"
              disabled={anyBusy}
              data-reply-action="assign"
              className="h-7 gap-1.5 px-2.5 text-label font-medium text-foreground shadow-surface"
              onClick={() => {
                onUpdateIssue({ assignee_type: null, assignee_id: null });
              }}
            >
              <UserMinus className="size-3.5 shrink-0 text-muted-foreground" />
              <span>{t(($) => $.comment.reply_actions.unassign)}</span>
            </Button>
          );
        }

        const actorType = action.assignee_type as IssueAssigneeType;
        const actorId = action.assignee_id!;
        const actorName = getActorName(actorType, actorId);
        if (issue.assignee_type === actorType && issue.assignee_id === actorId) {
          return renderAppliedPill(
            `assign-${actorType}-${actorId}`,
            t(($) => $.comment.reply_actions.already_assigned, { name: actorName }),
          );
        }
        if (!onUpdateIssue) return null;
        return (
          <Button
            key={`assign-${actorType}-${actorId}`}
            type="button"
            size="sm"
            variant="outline"
            disabled={anyBusy}
            data-reply-action="assign"
            className="h-7 gap-1.5 px-2.5 text-label font-medium text-foreground shadow-surface"
            onClick={() => {
              onUpdateIssue({ assignee_type: actorType, assignee_id: actorId });
            }}
          >
            <ActorAvatar actorType={actorType} actorId={actorId} size="xs" />
            <span>{t(($) => $.comment.reply_actions.assign_to, { name: actorName })}</span>
          </Button>
        );
      }

      case "set_priority": {
        const label = priorityLabel(action.priority);
        if (issue.priority === action.priority) {
          return renderAppliedPill(
            `priority-${action.priority}`,
            t(($) => $.comment.reply_actions.already_priority, { priority: label }),
          );
        }
        if (!onUpdateIssue) return null;
        return (
          <Button
            key={`priority-${action.priority}`}
            type="button"
            size="sm"
            variant="outline"
            disabled={anyBusy}
            data-reply-action="set_priority"
            className="h-7 gap-1.5 px-2.5 text-label font-medium text-foreground shadow-surface"
            onClick={() => {
              onUpdateIssue({ priority: action.priority });
            }}
          >
            <PriorityIcon priority={action.priority} className="size-3.5 shrink-0" />
            <span>{t(($) => $.comment.reply_actions.set_priority, { priority: label })}</span>
          </Button>
        );
      }

      case "resolve_thread": {
        if (threadResolved || !!entry.resolved_at) {
          return renderAppliedPill(
            "resolve-thread",
            t(($) => $.comment.reply_actions.already_resolved),
          );
        }
        if (!onResolveToggle) return null;
        return (
          <Button
            key="resolve-thread"
            type="button"
            size="sm"
            variant={hasNonResolveAction ? "ghost" : "outline"}
            disabled={anyBusy}
            data-reply-action="resolve_thread"
            className={cn(
              "h-7 gap-1.5 text-label",
              hasNonResolveAction
                ? "px-2 text-muted-foreground"
                : "px-2.5 font-medium text-foreground shadow-surface",
            )}
            onClick={() => {
              onResolveToggle(entry.id, true);
            }}
          >
            <CheckCircle2 className="size-3.5 shrink-0" />
            <span>{t(($) => $.comment.reply_actions.resolve_thread)}</span>
          </Button>
        );
      }

      default:
        return null;
    }
  };

  const rendered = actions.map(renderAction).filter(Boolean);
  if (rendered.length === 0) return null;

  return (
    <div
      data-testid="comment-reply-actions"
      role="group"
      aria-label={t(($) => $.comment.reply_actions.group_label)}
      className={cn("mt-2.5 flex flex-wrap items-center gap-1.5", className)}
    >
      {rendered}
    </div>
  );
}

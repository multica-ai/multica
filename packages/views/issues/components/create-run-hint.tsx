"use client";

import { CirclePause } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import type { IssueAssigneeType, IssueStatus } from "@multica/core/types";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { useActorName } from "@multica/core/workspace/hooks";
import { ActorAvatar } from "../../common/actor-avatar";
import { useT } from "../../i18n";
import { useStatusLabel } from "../utils/status-label";
import { useIssueTriggerPreview } from "../hooks/use-issue-trigger-preview";

/**
 * Passive pre-trigger label for issue creation surfaces (MUL-3375 §4):
 * shows whether saving will start a run, driven by the unified backend
 * predicate (`useIssueTriggerPreview`, `isCreate: true`) — never a frontend
 * guess. When the chosen status is parked, renders a restrained pause strip
 * with a one-click "Switch to Todo" shortcut so users never silently park an
 * agent assignment.
 *
 * Lives in its own leaf module so both `modals/create-issue.tsx` and
 * `editor/inline-create-issue-popover.tsx` can reuse it without creating a
 * circular import between `editor/` and `modals/`.
 */
export function CreateRunHint({
  assigneeType,
  assigneeId,
  status,
  onSwitchToTodo,
  className,
}: {
  assigneeType?: IssueAssigneeType;
  assigneeId?: string;
  status: IssueStatus;
  onSwitchToTodo?: () => void;
  className?: string;
}) {
  const { t } = useT("modals");
  const wsId = useWorkspaceId();
  const { isParked } = useIssueStatuses(wsId);
  const labelOf = useStatusLabel(wsId);
  const { getActorName } = useActorName();
  const isAgentLike = assigneeType === "agent" || assigneeType === "squad";
  const preview = useIssueTriggerPreview({
    isCreate: true,
    assigneeType: assigneeType ?? null,
    assigneeId: assigneeId ?? null,
    status,
    enabled: isAgentLike && !!assigneeId,
  });

  // Reveal only after the predicate resolves so the band animates to the final
  // copy instead of flashing "parked" before the run preview lands.
  const ready = isAgentLike && !!assigneeId && !preview.isLoading;
  const willStart = preview.totalCount > 0;
  const isSquad = assigneeType === "squad";
  const triggerAgentId = preview.triggers[0]?.agent_id ?? assigneeId;
  const parked = !willStart && isParked(status);

  // Avatar + copy mirror the flow. A squad doesn't "work" — its leader
  // evaluates and delegates — so the squad path keeps the squad as the subject
  // (avatar + name) and uses the leader-delegates copy. A single agent picks
  // the issue up directly; a parked issue shows a restrained warning + action.
  let avatarType: string;
  let avatarId: string | undefined;
  let text: string;
  if (!willStart) {
    avatarType = assigneeType ?? "agent";
    avatarId = assigneeId;
    text = parked
      ? t(($) => $.run_confirm.create_parked_status, {
          name: getActorName(assigneeType ?? "agent", assigneeId ?? ""),
          status: labelOf(status),
        })
      : t(($) => $.run_confirm.create_parked);
  } else if (isSquad) {
    avatarType = "squad";
    avatarId = assigneeId;
    text = t(($) => $.run_confirm.create_will_start_squad, {
      name: getActorName("squad", assigneeId ?? ""),
    });
  } else {
    avatarType = "agent";
    avatarId = triggerAgentId;
    text = t(($) => $.run_confirm.create_will_start, {
      name: getActorName("agent", triggerAgentId ?? assigneeId ?? ""),
    });
  }

  return (
    <div
      className={cn(
        "grid shrink-0 transition-[grid-template-rows,opacity] duration-200 ease-ui-out motion-reduce:transition-none",
        ready ? "grid-rows-[1fr] opacity-100" : "grid-rows-[0fr] opacity-0",
      )}
      aria-hidden={!ready}
    >
      <div className="overflow-hidden">
        <div
          aria-live="polite"
          className={cn(
            parked
              ? "mx-4 mb-1 flex items-center justify-between gap-2 rounded-md border border-warning/25 bg-warning/5 px-2.5 py-1.5 text-caption text-foreground"
              : "flex items-center gap-1.5 px-4 pb-1 pt-0.5 text-micro text-muted-foreground",
            className,
          )}
        >
          <div className="flex min-w-0 items-center gap-1.5">
            {parked ? (
              <CirclePause className="size-3.5 shrink-0 text-warning" aria-hidden="true" />
            ) : (
              avatarId && (
                <ActorAvatar
                  actorType={avatarType}
                  actorId={avatarId}
                  size="sm"
                  profileLink={false}
                />
              )
            )}
            <span className="truncate">{text}</span>
          </div>
          {parked && onSwitchToTodo && (
            <button
              type="button"
              onClick={onSwitchToTodo}
              className="shrink-0 cursor-pointer rounded-xs px-1.5 py-0.5 text-caption font-medium text-primary hover:bg-warning/10 focus-visible:outline-2 focus-visible:outline-ring"
            >
              {t(($) => $.run_confirm.switch_to_todo)}
            </button>
          )}
        </div>
      </div>
    </div>
  );
}

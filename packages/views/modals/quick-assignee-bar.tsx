"use client";

import { ChevronDown, X as XIcon } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import type { IssueAssigneeType } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { ActorAvatar } from "../common/actor-avatar";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { AssigneePicker } from "../issues/components/pickers/assignee-picker";
import { useT } from "../i18n";

type ActorChoice = {
  type: IssueAssigneeType;
  id: string;
};

/**
 * "Assign to" row for the unified Create Issue dialog (MUL-11737). Shows only
 * the currently selected assignee — earlier revisions also rendered
 * frequent-assignee quick-switch chips, which read as "several people are
 * assigned" and could not be individually dismissed — plus the full
 * searchable AssigneePicker behind the trailing chevron/label.
 */
export function QuickAssigneeBar({
  assigneeType,
  assigneeId,
  onChange,
}: {
  assigneeType?: IssueAssigneeType;
  assigneeId?: string;
  onChange: (type?: IssueAssigneeType, id?: string) => void;
}) {
  const { t } = useT("modals");
  const { getActorName } = useActorName();

  const selected: ActorChoice | null =
    assigneeType && assigneeId ? { type: assigneeType, id: assigneeId } : null;
  const clearLabel = t(($) => $.create_issue.clear_assignee_aria);
  const allActorsLabel = t(($) => $.create_issue.all_assignees_tooltip);

  return (
    <div data-mc="assignee-bar" className="flex min-w-0 items-center gap-2 text-caption">
      <span className="shrink-0 whitespace-nowrap text-muted-foreground">{t(($) => $.create_issue.assign_to)}</span>
      <div className="flex min-w-0 items-center gap-0.5">
        {selected && (
          <AssigneeChip
            actor={selected}
            name={getActorName(selected.type, selected.id)}
            clearLabel={clearLabel}
            onSelect={() => onChange(selected.type, selected.id)}
            onClear={() => onChange(undefined, undefined)}
          />
        )}
        <AssigneePicker
          assigneeType={assigneeType ?? null}
          assigneeId={assigneeId ?? null}
          onUpdate={(u) =>
            onChange(u.assignee_type ?? undefined, u.assignee_id ?? undefined)
          }
          recordPicks={false}
          align="start"
          tooltip={selected ? allActorsLabel : undefined}
          triggerRender={
            <button
              type="button"
              aria-label={selected ? allActorsLabel : undefined}
              className={cn(
                "flex h-6 shrink-0 max-sm:h-8 items-center justify-center rounded-md text-muted-foreground hover:bg-accent/60 hover:text-foreground data-popup-open:bg-accent data-popup-open:text-accent-foreground transition-colors cursor-pointer",
                selected ? "w-6" : "px-1.5",
              )}
            />
          }
          trigger={
            selected ? (
              <ChevronDown className="size-3.5" />
            ) : (
              <span>{t(($) => $.create_issue.pick_assignee)}</span>
            )
          }
        />
      </div>
    </div>
  );
}

function AssigneeChip({
  actor,
  name,
  clearLabel,
  onSelect,
  onClear,
}: {
  actor: ActorChoice;
  name: string;
  clearLabel: string;
  onSelect: () => void;
  onClear: () => void;
}) {
  return (
    <span
      data-mc="assignee-chip"
      data-selected="true"
      className="inline-flex h-6 max-sm:h-8 shrink-0 max-w-40 items-center rounded-md bg-surface-selected text-surface-selected-foreground transition-colors"
    >
      <TooltipHint label={name}>
        <button
          type="button"
          aria-pressed={true}
          onClick={onSelect}
          className="inline-flex h-full min-w-0 items-center gap-1.5 pl-1 pr-1 cursor-pointer"
        >
          <ActorAvatar
            actorType={actor.type}
            actorId={actor.id}
            size="xs"
            profileLink={false}
          />
          <span className="truncate">{name}</span>
        </button>
      </TooltipHint>
      <TooltipHint label={clearLabel}>
        <button
          type="button"
          aria-label={clearLabel}
          onClick={(e) => {
            e.stopPropagation();
            onClear();
          }}
          className="inline-flex h-full shrink-0 items-center pl-0.5 pr-1.5 text-muted-foreground hover:text-foreground cursor-pointer"
        >
          <XIcon className="size-3" />
        </button>
      </TooltipHint>
    </span>
  );
}

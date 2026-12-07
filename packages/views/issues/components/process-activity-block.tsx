"use client";

import type { ReactNode } from "react";
import { Calendar, CalendarClock, ChevronRight } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import type { IssuePriority, IssueStatus, IssueStatusCategory, TimelineEntry } from "@multica/core/types";
import { useIssueRouteRef } from "@multica/core/issues/canonical-id";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { AppLink } from "../../navigation";
import { ActorAvatar } from "../../common/actor-avatar";
import { TimelineHandoff } from "../../workflows/timeline-handoff";
import {
  formatActivity,
  squadHandoffNote,
  statusLabel,
  type ActivityT,
} from "./activity-text";
import { StatusIcon } from "./status-icon";
import { PriorityIcon } from "./priority-icon";
import {
  WAKEUP_ACTIVITY_ACTIONS,
  WakeupActivityIcon,
  formatWakeupActivity,
  wakeupActivityChip,
} from "./wakeup-activity";
import { useWakeupText } from "./wakeup-presentation";
import { InlineCommentRun } from "./inline-comment-run";
import {
  resolveProcessGroupDisplay,
  summarizeProcessGroup,
  type ProcessEvent,
  type ProcessGroupActor,
} from "../utils/process-timeline";

const MAX_SUMMARY_AVATARS = 3;

function duplicateActivityLink(entry: TimelineEntry): { id: string; identifier: string } | null {
  const details = (entry.details ?? {}) as Record<string, string>;
  switch (entry.action) {
    case "duplicate_marked":
    case "duplicate_unmarked":
      if (details.reason === "original_deleted") return null;
      return details.original_id && details.original_identifier
        ? { id: details.original_id, identifier: details.original_identifier }
        : null;
    case "duplicate_added":
    case "duplicate_removed":
      return details.duplicate_id && details.duplicate_identifier
        ? { id: details.duplicate_id, identifier: details.duplicate_identifier }
        : null;
    default:
      return null;
  }
}

function ActivityText({ entry, text }: { entry: TimelineEntry; text: string }) {
  const paths = useWorkspacePaths();
  const link = duplicateActivityLink(entry);
  const linkRef = useIssueRouteRef(useWorkspaceId(), link?.id ?? "");
  const at = link ? text.indexOf(link.identifier) : -1;
  if (!link || at < 0) return <>{text}</>;
  return (
    <>
      {text.slice(0, at)}
      <AppLink
        href={paths.issueDetail(linkRef)}
        newTabTitle={link.identifier}
        className="font-medium text-foreground underline-offset-4 hover:underline"
      >
        {link.identifier}
      </AppLink>
      {text.slice(at + link.identifier.length)}
    </>
  );
}

function SummaryActorStack({ actors }: { actors: readonly ProcessGroupActor[] }) {
  if (actors.length === 0) return null;
  return (
    <span className="inline-flex shrink-0 items-center -space-x-1">
      {actors.slice(0, MAX_SUMMARY_AVATARS).map((actor) => (
        <span
          key={`${actor.type}:${actor.id}`}
          className="inline-flex rounded-full ring-[1.5px] ring-background"
        >
          <ActorAvatar
            actorType={actor.type}
            actorId={actor.id}
            name={actor.name}
            avatarUrl={actor.avatarUrl}
            profileRequiresDirectoryEntry
            size="xs"
          />
        </span>
      ))}
    </span>
  );
}

export interface ProcessActivityBlockProps {
  events: readonly ProcessEvent[];
  isTrailing: boolean;
  manuallyExpanded: boolean;
  manuallyCollapsed: boolean;
  showOlder: boolean;
  onToggle: (currentlyExpanded: boolean) => void;
  onToggleShowOlder: () => void;
  highlightedId?: string | null;
  getActorName: (type: string, id: string) => string;
  resolveStatusLabel: (statusKey: string) => string;
  resolveStatusCategory: (statusKey: string) => IssueStatusCategory;
  resolveStatusColor: (statusKey: string) => string | null;
  resolveStatusIcon: (statusKey: string) => string | null;
  t: ActivityT;
  timeAgo: (dateStr: string) => string;
  locale: string;
  requesterName?: string;
}

/**
 * Unified process-event block for consecutive activities and quiet runs
 * (MUL-10723). Renders 1–2 events directly with no header; folds 3+ older
 * events (or 2+ quiet-only runs) behind one semantic summary row; truncates
 * long trailing blocks to the 4 most recent events on a vertical timeline spine.
 */
export function ProcessActivityBlock({
  events,
  isTrailing,
  manuallyExpanded,
  manuallyCollapsed,
  showOlder,
  onToggle,
  onToggleShowOlder,
  highlightedId,
  getActorName,
  resolveStatusLabel,
  resolveStatusCategory,
  resolveStatusColor,
  resolveStatusIcon,
  t,
  timeAgo,
  locale,
  requesterName,
}: ProcessActivityBlockProps) {
  const wakeupText = useWakeupText();
  const display = resolveProcessGroupDisplay({
    events,
    isTrailing,
    manuallyExpanded,
    manuallyCollapsed,
    showOlder,
  });
  const summary = summarizeProcessGroup(events);

  const from = summary.firstAt ? timeAgo(summary.firstAt) : "";
  const to = summary.lastAt ? timeAgo(summary.lastAt) : "";
  const timeSpan = from && to ? (from === to ? from : `${from} – ${to}`) : "";

  const renderSummaryLabel = (): ReactNode => {
    if (summary.allQuietRuns) {
      const agentIds = [...new Set(summary.quietRuns.map((run) => run.task.agent_id))];
      const single = agentIds.length === 1;
      return (
        <>
          {single && (
            <span className="font-medium text-foreground">
              {getActorName("agent", agentIds[0]!)}{" "}
            </span>
          )}
          {single
            ? t(($) => $.timeline.quiet_runs, { count: summary.quietRuns.length })
            : t(($) => $.timeline.quiet_runs_mixed, { count: summary.quietRuns.length })}
        </>
      );
    }

    const parts: ReactNode[] = [];
    if (summary.highlight) {
      if (summary.highlight.kind === "status") {
        const label = statusLabel(summary.highlight.status, t, resolveStatusLabel);
        parts.push(
          <span key="hl">
            {t(($) => $.activity.summary_status_to, { status: label })}
          </span>,
        );
      } else if (summary.highlight.kind === "handoff") {
        const name = getActorName(summary.highlight.actorType, summary.highlight.actorId);
        parts.push(
          <span key="hl">
            {t(($) => $.activity.summary_handed_off, { name })}
          </span>,
        );
      } else {
        const name = getActorName(summary.highlight.actorType, summary.highlight.actorId);
        parts.push(
          <span key="hl">
            {t(($) => $.activity.summary_assigned_to, { name })}
          </span>,
        );
      }
    }

    if (summary.quietRuns.length > 0) {
      parts.push(
        <span key="qr">
          {t(($) => $.timeline.quiet_runs_summary, { count: summary.quietRuns.length })}
        </span>,
      );
    }

    parts.push(
      <span key="total">
        {t(($) => $.activity.activity_count, { count: summary.count })}
      </span>,
    );

    return parts.map((part, idx) => (
      <span key={idx}>
        {idx > 0 && " · "}
        {part}
      </span>
    ));
  };

  const showSpine = display.visibleEvents.length >= 2;
  const indentList = display.showHeader && display.expanded;

  return (
    <div
      className={cn("pb-3 px-4 max-md:px-3", display.expanded && "flex flex-col gap-2")}
      data-process-group
      data-quiet-run-fold={summary.allQuietRuns ? "" : undefined}
    >
      {display.showHeader && (
        <button
          type="button"
          aria-expanded={display.expanded}
          onClick={() => onToggle(display.expanded)}
          className="-mx-2 flex w-[calc(100%+1rem)] min-w-0 items-center gap-2 rounded-md px-2 py-1 text-left text-label text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <ChevronRight
            className={cn(
              "h-3 w-3 shrink-0 text-faint-foreground transition-transform duration-150 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none",
              display.expanded && "rotate-90",
            )}
          />
          <SummaryActorStack actors={summary.actors} />
          <span className="min-w-0 flex-1 truncate">{renderSummaryLabel()}</span>
          {timeSpan && (
            <span className="shrink-0 whitespace-nowrap text-caption tabular-nums text-muted-foreground">
              {timeSpan}
            </span>
          )}
        </button>
      )}

      {display.expanded && display.hiddenOlderCount > 0 && (
        <button
          type="button"
          onClick={onToggleShowOlder}
          className="-mx-2 flex w-fit max-w-[calc(100%+1rem)] items-center gap-1.5 rounded-md px-2 py-0.5 text-label text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <ChevronRight className="h-3 w-3 shrink-0 text-faint-foreground" />
          <span>{t(($) => $.activity.show_more_activities, { count: display.hiddenOlderCount })}</span>
        </button>
      )}

      {display.expanded && display.visibleEvents.length > 0 && (
        <div
          className={cn(
            "relative flex flex-col gap-2.5",
            indentList && "ml-4",
            showSpine &&
              "before:pointer-events-none before:absolute before:left-[7.5px] before:top-2.5 before:bottom-2.5 before:w-px before:bg-surface-border",
          )}
        >
          {display.visibleEvents.map((event) => {
            if (event.kind === "quiet-run") {
              return (
                <InlineCommentRun
                  key={event.run.task.id}
                  run={event.run}
                  presentation="quiet-row"
                  highlighted={highlightedId === event.run.task.id}
                />
              );
            }

            const { entry } = event;
            const details = (entry.details ?? {}) as Record<string, string>;
            const isStatusChange = entry.action === "status_changed";
            const markedDuplicate = entry.action === "duplicate_marked";
            const unmarkedDuplicate = entry.action === "duplicate_unmarked" && !!details.to;
            const isPriorityChange = entry.action === "priority_changed";
            const isStartDateChange = entry.action === "start_date_changed";
            const isDueDateChange = entry.action === "due_date_changed";

            const isWakeup = WAKEUP_ACTIVITY_ACTIONS.has(entry.action ?? "");
            const chip = isWakeup
              ? wakeupActivityChip(entry, t, wakeupText, getActorName)
              : entry.action === "squad_handoff"
                ? squadHandoffNote(entry, t)
                : null;

            let leadIcon: ReactNode;
            if (isWakeup) {
              leadIcon = <WakeupActivityIcon entry={entry} />;
            } else if ((isStatusChange && details.to) || markedDuplicate || unmarkedDuplicate) {
              const to = markedDuplicate ? "cancelled" : details.to;
              leadIcon = (
                <StatusIcon
                  status={to as IssueStatus}
                  category={resolveStatusCategory(to ?? "")}
                  color={resolveStatusColor(to ?? "")}
                  icon={resolveStatusIcon(to ?? "")}
                  className="h-4 w-4 shrink-0"
                />
              );
            } else if (isPriorityChange && details.to) {
              leadIcon = <PriorityIcon priority={details.to as IssuePriority} className="h-4 w-4 shrink-0" />;
            } else if (isStartDateChange) {
              leadIcon = <CalendarClock className="h-4 w-4 shrink-0 text-muted-foreground" />;
            } else if (isDueDateChange) {
              leadIcon = <Calendar className="h-4 w-4 shrink-0 text-muted-foreground" />;
            } else {
              leadIcon = (
                <ActorAvatar
                  actorType={entry.actor_type}
                  actorId={entry.actor_id}
                  name={entry.actor_name}
                  avatarUrl={entry.actor_avatar_url}
                  profileRequiresDirectoryEntry
                  size="sm"
                />
              );
            }

            const handoff = isStatusChange && !!details.handoff_to_id;
            return (
              <div key={entry.id} className="text-label text-muted-foreground">
                <div className="flex items-center">
                  <div className="relative z-10 mr-2 flex w-4 shrink-0 justify-center bg-background">
                    {leadIcon}
                  </div>
                  <div className="flex min-w-0 flex-1 items-center gap-1">
                    {!(isWakeup && entry.actor_type === "system") && (
                      <span className="shrink-0 font-medium text-foreground">
                        {entry.actor_name || getActorName(entry.actor_type, entry.actor_id)}
                      </span>
                    )}
                    <span className="truncate">
                      <ActivityText
                        entry={entry}
                        text={
                          isWakeup
                            ? formatWakeupActivity(entry, t, wakeupText, getActorName)
                            : formatActivity(
                                entry,
                                t,
                                locale,
                                getActorName,
                                resolveStatusLabel,
                                requesterName,
                              )
                        }
                      />
                    </span>
                    {chip && (
                      <span className="ml-auto inline-flex max-w-48 shrink-0 items-center gap-1 truncate rounded-xs bg-muted px-1.5 py-0.5 text-micro text-muted-foreground">
                        {chip}
                      </span>
                    )}
                    {(entry.coalesced_count ?? 1) > 1 &&
                      entry.action !== "task_completed" &&
                      entry.action !== "task_failed" && (
                        <span className="shrink-0 rounded-xs bg-muted px-1.5 py-0.5 text-caption font-medium tabular-nums text-muted-foreground">
                          {t(($) => $.activity.coalesced_badge, { count: entry.coalesced_count ?? 1 })}
                        </span>
                      )}
                    <Tooltip>
                      <TooltipTrigger
                        render={
                          <span className={cn("shrink-0 cursor-default text-caption tabular-nums", !chip && "ml-auto")}>
                            {timeAgo(entry.created_at)}
                          </span>
                        }
                      />
                      <TooltipContent side="top">
                        {new Date(entry.created_at).toLocaleString(locale)}
                      </TooltipContent>
                    </Tooltip>
                  </div>
                </div>
                {handoff && (
                  <div className="ml-6">
                    <TimelineHandoff details={details} />
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

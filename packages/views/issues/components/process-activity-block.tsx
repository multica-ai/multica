"use client";

import type { ReactNode } from "react";
import {
  ArrowLeftRight,
  Ban,
  Calendar,
  CalendarClock,
  ChevronRight,
  Folder,
  GitBranch,
  GitPullRequest,
  MessageSquare,
  RotateCcw,
  SlidersHorizontal,
  Square,
  Tag,
} from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import type { IssuePriority, IssueStatus, IssueStatusCategory, TimelineEntry } from "@multica/core/types";
import { useIssueRouteRef } from "@multica/core/issues/canonical-id";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { AppLink } from "../../navigation";
import { ActorAvatar } from "../../common/actor-avatar";
import { PanelDisclosure } from "../../layout/panel-nav";
import { TimelineHandoff } from "../../workflows/timeline-handoff";
import {
  activityLabels,
  activityPRRef,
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
import { commentPreview } from "./thread-minimap";
import {
  resolveProcessGroupDisplay,
  sliceActivityStream,
  summarizeProcessGroup,
  type ActivityStreamRow,
  type ProcessEvent,
  type ProcessGroupActor,
} from "../utils/process-timeline";

const MAX_SUMMARY_AVATARS = 3;

function activityIssueLink(entry: TimelineEntry): { id: string; identifier: string } | null {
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
    case "parent_changed":
      if (details.to_id && details.to_identifier) {
        return { id: details.to_id, identifier: details.to_identifier };
      }
      if (!details.to_id && details.from_id && details.from_identifier) {
        return { id: details.from_id, identifier: details.from_identifier };
      }
      return null;
    case "blocker_added":
    case "blocker_removed":
      return details.blocker_id && details.blocker_identifier
        ? { id: details.blocker_id, identifier: details.blocker_identifier }
        : null;
    default:
      return null;
  }
}

function activityProjectLink(entry: TimelineEntry): { id: string; name: string } | null {
  if (entry.action !== "project_changed") return null;
  const details = (entry.details ?? {}) as Record<string, string>;
  if (details.to_id && details.to_name) return { id: details.to_id, name: details.to_name };
  if (!details.to_id && details.from_id && details.from_name) {
    return { id: details.from_id, name: details.from_name };
  }
  return null;
}

function isSafeExternalUrl(url: string | undefined): url is string {
  if (!url) return false;
  try {
    const parsed = new URL(url);
    return parsed.protocol === "https:" || parsed.protocol === "http:";
  } catch {
    return false;
  }
}

function ActivityText({ entry, text }: { entry: TimelineEntry; text: string }) {
  const paths = useWorkspacePaths();
  const issueLink = activityIssueLink(entry);
  const linkRef = useIssueRouteRef(useWorkspaceId(), issueLink?.id ?? "");

  if (entry.action === "label_added" || entry.action === "label_removed") {
    const labels = activityLabels(entry);
    const namesStr = labels.map((l) => l.name).join(", ");
    const at = namesStr ? text.indexOf(namesStr) : -1;
    if (labels.length > 0 && at >= 0) {
      return (
        <>
          {text.slice(0, at)}
          <span className="inline-flex items-center gap-1 align-middle">
            {labels.map((label, idx) => (
              <span
                key={label.id ?? `${label.name}-${idx}`}
                className="inline-flex h-4.5 items-center gap-1 rounded-full border border-surface-border bg-surface px-1.5 text-caption font-medium leading-none text-foreground"
              >
                <span
                  className="h-1.5 w-1.5 shrink-0 rounded-full bg-muted-foreground"
                  style={label.color ? { backgroundColor: label.color } : undefined}
                />
                <span>{label.name}</span>
              </span>
            ))}
          </span>
          {text.slice(at + namesStr.length)}
        </>
      );
    }
  }

  if (entry.action === "pr_linked" || entry.action === "pr_unlinked") {
    const details = (entry.details ?? {}) as Record<string, unknown>;
    const prRef = activityPRRef(details);
    const prUrl = typeof details.url === "string" ? details.url : undefined;
    const at = prRef !== "?" ? text.indexOf(prRef) : -1;
    if (at >= 0) {
      return (
        <>
          {text.slice(0, at)}
          {isSafeExternalUrl(prUrl) ? (
            <a
              href={prUrl}
              target="_blank"
              rel="noopener noreferrer"
              className="font-medium text-foreground underline-offset-4 hover:underline"
            >
              {prRef}
            </a>
          ) : (
            <span className="font-medium text-foreground">{prRef}</span>
          )}
          {text.slice(at + prRef.length)}
        </>
      );
    }
  }

  const projectLink = activityProjectLink(entry);
  if (projectLink) {
    const at = text.indexOf(projectLink.name);
    if (at >= 0) {
      return (
        <>
          {text.slice(0, at)}
          <AppLink
            href={paths.projectDetail(projectLink.id)}
            newTabTitle={projectLink.name}
            className="font-medium text-foreground underline-offset-4 hover:underline"
          >
            {projectLink.name}
          </AppLink>
          {text.slice(at + projectLink.name.length)}
        </>
      );
    }
  }

  const at = issueLink ? text.indexOf(issueLink.identifier) : -1;
  if (!issueLink || at < 0) return <>{text}</>;
  return (
    <>
      {text.slice(0, at)}
      <AppLink
        href={paths.issueDetail(linkRef)}
        newTabTitle={issueLink.identifier}
        className="font-medium text-foreground underline-offset-4 hover:underline"
      >
        {issueLink.identifier}
      </AppLink>
      {text.slice(at + issueLink.identifier.length)}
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

interface ProcessRowRenderContext {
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

function ProcessEventRow({
  event,
  wakeupText,
  ctx,
}: {
  event: ProcessEvent;
  wakeupText: ReturnType<typeof useWakeupText>;
  ctx: ProcessRowRenderContext;
}) {
  if (event.kind === "quiet-run") {
    return (
      <InlineCommentRun
        run={event.run}
        presentation="quiet-row"
        highlighted={ctx.highlightedId === event.run.task.id}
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
    ? wakeupActivityChip(entry, ctx.t, wakeupText, ctx.getActorName)
    : entry.action === "squad_handoff"
      ? squadHandoffNote(entry, ctx.t)
      : null;

  let leadIcon: ReactNode;
  if (isWakeup) {
    leadIcon = <WakeupActivityIcon entry={entry} />;
  } else if ((isStatusChange && details.to) || markedDuplicate || unmarkedDuplicate) {
    const to = markedDuplicate ? "cancelled" : details.to;
    leadIcon = (
      <StatusIcon
        status={to as IssueStatus}
        category={ctx.resolveStatusCategory(to ?? "")}
        color={ctx.resolveStatusColor(to ?? "")}
        icon={ctx.resolveStatusIcon(to ?? "")}
        className="h-4 w-4 shrink-0"
      />
    );
  } else if (isPriorityChange && details.to) {
    leadIcon = <PriorityIcon priority={details.to as IssuePriority} className="h-4 w-4 shrink-0" />;
  } else if (isStartDateChange) {
    leadIcon = <CalendarClock className="h-4 w-4 shrink-0 text-muted-foreground" />;
  } else if (isDueDateChange) {
    leadIcon = <Calendar className="h-4 w-4 shrink-0 text-muted-foreground" />;
  } else if (entry.action === "project_changed") {
    leadIcon = <Folder className="h-4 w-4 shrink-0 text-muted-foreground" />;
  } else if (entry.action === "label_added" || entry.action === "label_removed") {
    leadIcon = <Tag className="h-4 w-4 shrink-0 text-muted-foreground" />;
  } else if (entry.action === "parent_changed" || entry.action === "stage_changed") {
    leadIcon = <GitBranch className="h-4 w-4 shrink-0 text-muted-foreground" />;
  } else if (entry.action === "blocker_added" || entry.action === "blocker_removed") {
    leadIcon = <Ban className="h-4 w-4 shrink-0 text-muted-foreground" />;
  } else if (entry.action === "pr_linked" || entry.action === "pr_unlinked") {
    leadIcon = <GitPullRequest className="h-4 w-4 shrink-0 text-muted-foreground" />;
  } else if (entry.action === "property_changed") {
    leadIcon = <SlidersHorizontal className="h-4 w-4 shrink-0 text-muted-foreground" />;
  } else if (entry.action === "task_cancelled") {
    leadIcon = <Square className="h-3.5 w-3.5 shrink-0 text-destructive" />;
  } else if (entry.action === "task_rerun") {
    leadIcon = <RotateCcw className="h-4 w-4 shrink-0 text-muted-foreground" />;
  } else if (entry.action === "task_reassigned") {
    leadIcon = <ArrowLeftRight className="h-4 w-4 shrink-0 text-muted-foreground" />;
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
    <div className="text-label text-muted-foreground">
      <div className="flex items-center">
        <div className="relative z-10 mr-2 flex w-4 shrink-0 justify-center bg-background">
          {leadIcon}
        </div>
        <div className="flex min-w-0 flex-1 items-center gap-1">
          {!(isWakeup && entry.actor_type === "system") && (
            <span className="shrink-0 font-medium text-foreground">
              {entry.actor_name || ctx.getActorName(entry.actor_type, entry.actor_id)}
            </span>
          )}
          <span className="truncate">
            <ActivityText
              entry={entry}
              text={
                isWakeup
                  ? formatWakeupActivity(entry, ctx.t, wakeupText, ctx.getActorName)
                  : formatActivity(
                      entry,
                      ctx.t,
                      ctx.locale,
                      ctx.getActorName,
                      ctx.resolveStatusLabel,
                      ctx.requesterName,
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
            entry.action !== "task_failed" &&
            entry.action !== "label_added" &&
            entry.action !== "label_removed" && (
              <span className="shrink-0 rounded-xs bg-muted px-1.5 py-0.5 text-caption font-medium tabular-nums text-muted-foreground">
                {ctx.t(($) => $.activity.coalesced_badge, { count: entry.coalesced_count ?? 1 })}
              </span>
            )}
          <Tooltip>
            <TooltipTrigger
              render={
                <span className={cn("shrink-0 cursor-default text-caption tabular-nums", !chip && "ml-auto")}>
                  {ctx.timeAgo(entry.created_at)}
                </span>
              }
            />
            <TooltipContent side="top">
              {new Date(entry.created_at).toLocaleString(ctx.locale)}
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
}

export interface ProcessActivityBlockProps extends ProcessRowRenderContext {
  events: readonly ProcessEvent[];
  isTrailing: boolean;
  manuallyExpanded: boolean;
  manuallyCollapsed: boolean;
  showOlder: boolean;
  onToggle: (currentlyExpanded: boolean) => void;
  onToggleShowOlder: () => void;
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
              "h-3 w-3 shrink-0 text-faint-foreground transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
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
          {display.visibleEvents.map((event) => (
            <ProcessEventRow
              key={event.kind === "quiet-run" ? event.run.task.id : event.entry.id}
              event={event}
              wakeupText={wakeupText}
              ctx={{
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
              }}
            />
          ))}
        </div>
      )}
    </div>
  );
}

export interface ActivityStreamBlockProps extends ProcessRowRenderContext {
  rows: readonly ActivityStreamRow[];
  showOlder: boolean;
  onShowOlder: () => void;
  expandedQuietStretches: ReadonlySet<string>;
  onToggleQuietStretch: (id: string, currentlyExpanded: boolean) => void;
  onJumpToComment?: (commentId: string) => void;
}

function commentActivityExcerpt(entry: TimelineEntry): string {
  const { title, body } = commentPreview(entry.content ?? "");
  const combined = [title, body].filter(Boolean).join(" ").trim();
  if (combined) return combined;
  return entry.attachments?.[0]?.filename ?? "";
}

function CommentActivityRow({
  entry,
  ctx,
  onJumpToComment,
}: {
  entry: TimelineEntry;
  ctx: ProcessRowRenderContext;
  onJumpToComment?: (commentId: string) => void;
}) {
  const actorName = entry.actor_name || ctx.getActorName(entry.actor_type, entry.actor_id);
  const preview = commentActivityExcerpt(entry);
  const isReply = Boolean(entry.parent_id);
  const summaryText = preview
    ? isReply
      ? ctx.t(($) => $.activity.replied_preview, { preview })
      : ctx.t(($) => $.activity.commented_preview, { preview })
    : isReply
      ? ctx.t(($) => $.activity.replied)
      : ctx.t(($) => $.activity.commented);

  return (
    <button
      type="button"
      data-activity-comment-id={entry.id}
      onClick={() => onJumpToComment?.(entry.id)}
      className="group relative -mx-2 flex w-[calc(100%+1rem)] min-w-0 items-center rounded-md px-2 py-0.5 text-left text-label text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
    >
      <div className="relative z-10 mr-2 flex h-4 w-4 shrink-0 items-center justify-center rounded-xs bg-background transition-colors group-hover:bg-surface-hover">
        <MessageSquare className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
      </div>
      <div className="flex min-w-0 flex-1 items-center gap-1">
        <span className="shrink-0 font-medium text-foreground">{actorName}</span>
        <span className="min-w-0 truncate">{summaryText}</span>
        <span
          className="ml-auto shrink-0 whitespace-nowrap text-caption tabular-nums text-muted-foreground"
          title={new Date(entry.created_at).toLocaleString(ctx.locale)}
        >
          {ctx.timeAgo(entry.created_at)}
        </span>
      </div>
    </button>
  );
}

/**
 * Flattened continuous process timeline for the Activity-only filter
 * (MUL-10723): removes comment-driven secondary folds, projects comments and
 * replies as compact clickable timeline rows, keeps 2+ consecutive quiet-only
 * runs aggregated, and caps initial display to the 20 most recent rows with a
 * single top "Show N more" control.
 */
export function ActivityStreamBlock({
  rows,
  showOlder,
  onShowOlder,
  expandedQuietStretches,
  onToggleQuietStretch,
  onJumpToComment,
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
}: ActivityStreamBlockProps) {
  const wakeupText = useWakeupText();
  const { hiddenOlderCount, visibleRows } = sliceActivityStream(rows, showOlder);
  const rowCtx: ProcessRowRenderContext = {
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
  };
  const showSpine = visibleRows.length >= 2;

  return (
    <div className="flex flex-col gap-2 pb-3 px-4 max-md:px-3" data-activity-stream>
      {hiddenOlderCount > 0 && (
        <button
          type="button"
          onClick={onShowOlder}
          className="-mx-2 flex w-fit max-w-[calc(100%+1rem)] items-center gap-1.5 rounded-md px-2 py-0.5 text-label text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <ChevronRight className="h-3 w-3 shrink-0 text-faint-foreground" />
          <span>{t(($) => $.activity.show_more_activities, { count: hiddenOlderCount })}</span>
        </button>
      )}
      {visibleRows.length > 0 && (
        <div
          className={cn(
            "relative flex flex-col gap-2.5",
            showSpine &&
              "before:pointer-events-none before:absolute before:left-[7.5px] before:top-2.5 before:bottom-2.5 before:w-px before:bg-surface-border",
          )}
        >
          {visibleRows.map((row) => {
            if (row.kind === "event") {
              return (
                <ProcessEventRow
                  key={row.id}
                  event={row.event}
                  wakeupText={wakeupText}
                  ctx={rowCtx}
                />
              );
            }
            if (row.kind === "comment") {
              return (
                <CommentActivityRow
                  key={row.id}
                  entry={row.entry}
                  ctx={rowCtx}
                  onJumpToComment={onJumpToComment}
                />
              );
            }

            const expanded = expandedQuietStretches.has(row.id);
            const agentIds = [...new Set(row.runs.map((run) => run.task.agent_id))];
            const single = agentIds.length === 1;
            const actors: ProcessGroupActor[] = agentIds.map((id) => ({ type: "agent", id }));
            const endedAt = (run: (typeof row.runs)[number]) => run.task.completed_at ?? run.task.created_at;
            const from = timeAgo(endedAt(row.runs[0]!));
            const to = timeAgo(endedAt(row.runs[row.runs.length - 1]!));
            const timeSpan = from === to ? from : `${from} – ${to}`;

            return (
              <div key={row.id} className="flex flex-col gap-2" data-quiet-run-fold>
                <button
                  type="button"
                  aria-expanded={expanded}
                  onClick={() => onToggleQuietStretch(row.id, expanded)}
                  className="relative z-10 -mx-2 flex w-[calc(100%+1rem)] min-w-0 items-center gap-2 rounded-md bg-background px-2 py-0.5 text-left text-label text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                  <ChevronRight
                    className={cn(
                      "h-3 w-3 shrink-0 text-faint-foreground transition-[rotate] duration-150 ease-ui-out motion-reduce:transition-none",
                      expanded && "rotate-90",
                    )}
                  />
                  <SummaryActorStack actors={actors} />
                  <span className="min-w-0 flex-1 truncate">
                    {single && (
                      <span className="font-medium text-foreground">
                        {getActorName("agent", agentIds[0]!)}{" "}
                      </span>
                    )}
                    {single
                      ? t(($) => $.timeline.quiet_runs, { count: row.runs.length })
                      : t(($) => $.timeline.quiet_runs_mixed, { count: row.runs.length })}
                  </span>
                  <span className="shrink-0 whitespace-nowrap text-caption tabular-nums text-muted-foreground">
                    {timeSpan}
                  </span>
                </button>
                <PanelDisclosure open={expanded}>
                  <div className="relative ml-4 flex flex-col gap-2.5 before:pointer-events-none before:absolute before:left-[7.5px] before:top-2.5 before:bottom-2.5 before:w-px before:bg-surface-border">
                    {row.runs.map((run) => (
                      <InlineCommentRun
                        key={run.task.id}
                        run={run}
                        presentation="quiet-row"
                        highlighted={highlightedId === run.task.id}
                      />
                    ))}
                  </div>
                </PanelDisclosure>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

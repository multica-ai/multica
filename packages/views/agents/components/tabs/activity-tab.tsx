"use client";

import type { ReactNode } from "react";
import { forwardRef, memo, useCallback, useMemo, useState } from "react";
import {
  ArrowUpRight,
  CircleHelp,
  FileText,
  Hash,
  MessageSquare,
  UserMinus,
  Workflow,
  X,
} from "@multica/ui/icons";
import { toast } from "sonner";
import { Virtuoso, type ListProps } from "react-virtuoso";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import type { Agent, AgentTask } from "@multica/core/types";
import {
  agentActivity30dOptions,
  agentTaskSnapshotOptions,
  agentTasksOptions,
  deriveAgentActivity,
  summarizeActivityWindow,
  useWorkspaceActivityMap,
} from "@multica/core/agents";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths, issueRouteRef } from "@multica/core/paths";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { isHeldRun } from "@multica/core/run-verification";
import { memberListOptions } from "@multica/core/workspace/queries";
import { AppLink } from "../../../navigation";
import { TranscriptButton, type TimelineItem } from "../../../common/task-transcript";
import { useIsCoarsePointer } from "@multica/ui/hooks/use-mobile";
import { VirtuosoSeed } from "../../../common/virtuoso-seed";
import { ActorAvatar } from "../../../common/actor-avatar";
import { AttributionBadge } from "../../../issues/components/attribution-badge";
import {
  PropertyPicker,
  PickerEmpty,
  PickerItem,
  PickerSection,
} from "../../../issues/components/pickers/property-picker";
import { matchesPinyin } from "../../../editor/extensions/pinyin-match";
import {
  ObjectSection,
  ObjectSectionAction,
  ObjectSectionCard,
} from "../../../layout/object-page";
import { HeldRunVerifyButton, useHeldRun } from "../../../run-verification/held-run";
import { taskStatusConfig } from "../../config";
import { cancellationActorLabel, cancelReasonLabel, failureReasonLabel } from "./task-failure";
import { Sparkline } from "../sparkline";
import { useT, useTimeAgo } from "../../../i18n";
import { Loader2 } from "@multica/ui/icons";

// Reveal cached rows in small batches and fetch another page only on demand.
const RECENT_INITIAL = 10;
const RECENT_PAGE = 20;
const RECENT_ROW_HEIGHT = 41;
const RECENT_SCROLL_SEEK = {
  enter: (velocity: number) => Math.abs(velocity) > 2000,
  exit: (velocity: number) => Math.abs(velocity) < 300,
};
/**
 * The caller id a caller-scoped surface resolves to: the filter defaults to
 * the signed-in user ("my runs") and may be switched to a specific member or
 * to anyone (`"all"` — no filter).
 */
export function resolveAgentCallerId(
  callerOverride: string | "all" | undefined,
  currentUserId: string | null,
): string | null {
  if (callerOverride === undefined) return currentUserId;
  return callerOverride === "all" ? null : callerOverride;
}

const RecentWorkList = forwardRef<HTMLDivElement, ListProps>(function RecentWorkList(
  { children, style, "data-testid": testId },
  ref,
) {
  return (
    <div ref={ref} style={style} data-testid={testId} className="divide-y">
      {children}
    </div>
  );
});
const RECENT_LIST_COMPONENTS = {
  List: RecentWorkList,
  ScrollSeekPlaceholder: RecentWorkScrollPlaceholder,
};
const recentTaskKey = (_index: number, task: AgentTask) => task.id;

// Placeholder rows shown while the lazily-loaded per-agent task list is
// still in flight, so first paint is a skeleton rather than the "nothing
// finished yet" empty state (which reads as a wrong answer).
const RECENT_SKELETON_ROWS = 4;
// Row actions are 22px for a pointer; on touch they need a fingertip-sized
// target.
const TOUCH_ACTION_CLASS = "[@media(hover:none)]:p-2";

/**
 * The agent page's two work sections, in scan order: Now (what is it doing
 * this second?) and Recent work (what did it just finish?).
 *
 * "Now" reads the workspace task snapshot. Recent work loads bounded history
 * pages on demand; opening the page never fetches all runs.
 */
export function AgentWorkSections({
  agent,
  onViewAll,
  scrollParent,
  children,
  callerOverride: callerOverrideProp,
  onCallerChange: onCallerChangeProp,
}: {
  children?: ReactNode;
  agent: Agent;
  scrollParent: HTMLElement | null;
  /** Opens every issue assigned to this agent. */
  onViewAll: () => void;
  /** The caller filter, controlled when the page shares it with the
   * properties panel's 30-day summary — both surfaces must follow the same
   * caller. Uncontrolled inside this component otherwise. */
  callerOverride?: string | "all";
  onCallerChange?: (next: string | "all") => void;
}) {
  const wsId = useWorkspaceId();
  const currentUserId = useAuthStore((s) => s.user?.id ?? null);

  const { data: snapshot = [], isLoading: snapshotLoading } = useQuery(agentTaskSnapshotOptions(wsId));
  // `isLoading` (pending + fetching, no cached data) is true only on the
  // very first fetch. Once this cache is hydrated the section opens
  // straight into data with no skeleton flash.
  const {
    data,
    isLoading: isLoadingRecent,
    hasNextPage,
    fetchNextPage,
    isFetchingNextPage,
    isFetchNextPageError,
  } = useInfiniteQuery(agentTasksOptions(wsId, agent.id));
  const agentTasks = useMemo(() => {
    const tasks = new Map<string, AgentTask>();
    for (const page of data?.pages ?? []) {
      for (const task of page.tasks) tasks.set(task.id, task);
    }
    return [...tasks.values()];
  }, [data]);
  const { byAgent: activityMap, loading: activityLoading } =
    useWorkspaceActivityMap(wsId);
  const weekRuns = summarizeActivityWindow(activityMap.get(agent.id), 7).totalRuns;

  const [recentDisplayLimit, setRecentDisplayLimit] = useState(RECENT_INITIAL);

  // The Recent work list is caller-filtered, defaulting to the signed-in
  // user. The page may own the state so the properties panel's 30-day
  // summary follows the same caller.
  const [localCallerOverride, setLocalCallerOverride] = useState<string | "all">();
  const callerOverride = callerOverrideProp ?? localCallerOverride;
  const setCallerOverride = onCallerChangeProp ?? setLocalCallerOverride;
  const callerId = resolveAgentCallerId(callerOverride, currentUserId);
  const handleCallerChange = (next: string | "all") => {
    setRecentDisplayLimit(RECENT_INITIAL);
    setCallerOverride(next);
  };

  // Chat tasks are intentionally hidden across every Agent-scoped surface
  // (list / detail / activity). They have their own UI in the chat
  // experience; mixing them in here muddies "what is this agent doing
  // for the team" with "what is this agent doing in private chat".
  const isWorkflowTask = (t: AgentTask) => !t.chat_session_id;

  const activeTasks = useMemo(() => {
    const statusRank: Partial<Record<AgentTask["status"], number>> = {
      running: 0,
      dispatched: 1,
      waiting_local_directory: 2,
      queued: 3,
    };
    return snapshot
      .filter(
        (t) =>
          t.agent_id === agent.id &&
          isWorkflowTask(t) &&
          (t.status === "running" ||
            t.status === "queued" ||
            t.status === "dispatched" ||
            t.status === "waiting_local_directory" ||
            isHeldRun(t)),
      )
      .sort(
        (a, b) =>
          (statusRank[a.status] ?? 99) - (statusRank[b.status] ?? 99) ||
          new Date(a.created_at).getTime() - new Date(b.created_at).getTime(),
      );
  }, [snapshot, agent.id]);

  // Most recent terminal tasks. Includes cancelled — users searching
  // "what just happened" want to see cancellations alongside completions
  // and failures. Chat sessions filtered out for the same reason as above.
  const recentTasksAll = useMemo(() => {
    return [...agentTasks]
      .filter(
        (t) =>
          isWorkflowTask(t) &&
          !!t.completed_at &&
          (t.status === "completed" ||
            t.status === "failed" ||
            t.status === "cancelled") &&
          matchesCallerFilter(t, callerId),
      )
      .sort(
        (a, b) =>
          new Date(b.completed_at!).getTime() -
          new Date(a.completed_at!).getTime(),
      );
  }, [agentTasks, callerId]);

  const recentTasks = useMemo(
    () => recentTasksAll.slice(0, recentDisplayLimit),
    [recentTasksAll, recentDisplayLimit],
  );
  const hasMoreRecent = recentTasksAll.length > recentTasks.length || hasNextPage;

  return (
    <>
      {snapshotLoading ? (
        <Skeleton className="h-14 w-full rounded-lg" />
      ) : (
        <NowSection tasks={activeTasks} agent={agent} />
      )}
      <RecentWorkSection
        tasks={recentTasks}
        weekRuns={activityLoading ? null : weekRuns}
        hasMore={hasMoreRecent}
        loading={isLoadingRecent || snapshotLoading}
        fetchingMore={isFetchingNextPage}
        fetchMoreFailed={isFetchNextPageError}
        callerId={callerId}
        onCallerChange={handleCallerChange}
        onShowMore={() => {
          if (recentDisplayLimit < recentTasksAll.length) {
            setRecentDisplayLimit((n) => n + RECENT_PAGE);
          } else if (hasNextPage && !isFetchingNextPage) {
            void fetchNextPage({ cancelRefetch: false }).then((result) => {
              if (!result.isFetchNextPageError) {
                setRecentDisplayLimit((n) => n + RECENT_PAGE);
              }
            });
          }
        }}
        onViewAll={onViewAll}
        scrollParent={scrollParent}
        agent={agent}
      />
      {!snapshotLoading && !isLoadingRecent && children}
    </>
  );
}

/** The 30-day performance numbers for the properties panel. Kept apart from
 * the work sections so metrics never outrank current tasks or failures. */
export function AgentPerformanceSummary({
  agent,
  callerId = null,
}: {
  agent: Agent;
  /** Scope the 30-day roll-up to one caller (`null` = anyone). */
  callerId?: string | null;
}) {
  const { t } = useT("agents");
  const { t: tCommon } = useT("common");
  const wsId = useWorkspaceId();
  const { byAgent: activityMap } = useWorkspaceActivityMap(wsId);
  // A caller-scoped summary reads the server's activity aggregate filtered
  // to that caller — the same complete 30-day roll-up the unfiltered panel
  // shows, not a count over whatever history pages have loaded.
  const {
    data: callerBuckets,
    isPending: callerPending,
    isError: callerError,
    refetch: refetchCaller,
  } = useQuery({
    ...agentActivity30dOptions(wsId, callerId ?? undefined),
    enabled: !!callerId && !!wsId,
  });
  const callerActivity = useMemo(
    () =>
      callerId && callerBuckets
        ? // The buckets span the whole workspace; keep this agent's own series.
          deriveAgentActivity(
            callerBuckets.filter((b) => b.agent_id === agent.id),
            agent.created_at,
            Date.now(),
          )
        : null,
    [callerId, callerBuckets, agent.id, agent.created_at],
  );
  // A caller-scoped panel never falls back to the workspace-wide numbers:
  // while its query loads or after it fails there is no honest figure to
  // show, and showing every caller's totals would read as the member's own.
  if (callerId && callerPending) {
    return (
      <p className="flex items-center gap-1.5 text-caption text-muted-foreground">
        <Loader2 aria-hidden="true" className="size-3.5 animate-spin motion-reduce:animate-none" />
        {tCommon(($) => $.loading)}
      </p>
    );
  }
  if (callerId && callerError) {
    return (
      <div role="alert" className="flex items-center justify-between gap-2 text-caption text-muted-foreground">
        <span>{t(($) => $.tab_body.activity.summary_load_failed)}</span>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="shrink-0"
          onClick={() => void refetchCaller()}
        >
          {t(($) => $.tab_body.activity.retry)}
        </Button>
      </div>
    );
  }
  const activity = callerActivity ?? activityMap.get(agent.id);
  const summary = summarizeActivityWindow(activity, 30);
  const avgDurationMs = activity?.avgDurationMs ?? 0;

  if (summary.totalRuns === 0) {
    return (
      <p className="text-caption text-muted-foreground">
        {t(($) => $.tab_body.activity.empty_30d)}
      </p>
    );
  }

  return (
    <div>
      <div className="grid grid-cols-2 gap-x-4 gap-y-3">
        <Metric
          value={String(summary.totalRuns)}
          label={t(($) => $.tab_body.activity.runs, {
            count: summary.totalRuns,
          })}
        />
        <Metric
          value={<SuccessRate rate={summary.successRate} />}
          label={t(($) => $.tab_body.activity.success_label)}
        />
        <Metric
          value={avgDurationMs > 0 ? formatDurationMs(avgDurationMs) : "—"}
          label={t(($) => $.tab_body.activity.avg_duration_label)}
        />
        <Metric
          value={String(summary.totalFailed)}
          label={t(($) => $.tab_body.activity.failed_label)}
          destructive={summary.totalFailed > 0}
        />
      </div>
      {summary.totalCancelled > 0 && (
        <p className="mt-2 text-caption text-muted-foreground">
          {t(($) => $.tab_body.activity.cancelled_count, {
            count: summary.totalCancelled,
          })}
        </p>
      )}
      <Sparkline
        buckets={summary.buckets}
        width={250}
        height={36}
        className="mt-4 h-9 w-full"
      />
    </div>
  );
}

function Metric({
  value,
  label,
  destructive = false,
}: {
  value: ReactNode;
  label: string;
  destructive?: boolean;
}) {
  return (
    <div className="min-w-0">
      <div
        className={`text-title font-semibold tabular-nums ${
          destructive ? "text-destructive" : "text-foreground"
        }`}
      >
        {value}
      </div>
      <div className="truncate text-micro text-muted-foreground">{label}</div>
    </div>
  );
}

/** A success rate with the tooltip that says what it counts. */
export function SuccessRate({
  rate,
  labelled = false,
}: {
  rate: number | null;
  labelled?: boolean;
}) {
  const { t } = useT("agents");
  return (
    <Tooltip>
      <TooltipTrigger render={<span tabIndex={0} />}>
        {rate === null
          ? "—"
          : labelled
            ? t(($) => $.tab_body.activity.success_pct, { percent: rate })
            : `${rate}%`}
      </TooltipTrigger>
      <TooltipContent>
        {rate === null
          ? t(($) => $.tab_body.activity.success_unavailable)
          : t(($) => $.tab_body.activity.success_hint)}
      </TooltipContent>
    </Tooltip>
  );
}

function NowSection({
  tasks,
  agent,
}: {
  tasks: AgentTask[];
  agent: Agent;
}) {
  const { t } = useT("agents");
  return (
    <ObjectSection
      title={t(($) => $.tab_body.activity.section_now)}
      count={
        tasks.length > 0
          ? t(($) => $.sections.runs_count, { count: tasks.length })
          : undefined
      }
    >
      {tasks.length === 0 ? (
        <p className="text-body text-muted-foreground">
          {t(($) => $.tab_body.activity.empty_now)}
        </p>
      ) : (
        <ObjectSectionCard>
          {tasks.map((task) => (
            <LiveTaskRow key={task.id} task={task} agent={agent} />
          ))}
        </ObjectSectionCard>
      )}
    </ObjectSection>
  );
}

function RecentWorkSection({
  tasks,
  weekRuns,
  hasMore,
  loading,
  callerId,
  onCallerChange,
  onShowMore,
  fetchingMore,
  fetchMoreFailed,
  onViewAll,
  agent,
  scrollParent,
}: {
  scrollParent: HTMLElement | null;
  tasks: AgentTask[];
  /** Runs in the last 7 days; `null` until the activity window has loaded. */
  weekRuns: number | null;
  hasMore: boolean;
  loading: boolean;
  /** Resolved caller id, or `null` for "anyone". */
  callerId: string | null;
  onCallerChange: (next: string | "all") => void;
  onShowMore: () => void;
  fetchingMore: boolean;
  fetchMoreFailed: boolean;
  onViewAll: () => void;
  agent: Agent;
}) {
  const { t } = useT("agents");
  const [transcript, setTranscript] = useState<{
    task: AgentTask;
    items: TimelineItem[];
    fromKeyboard: boolean;
  } | null>(null);
  const openTranscript = useCallback((task: AgentTask, items: TimelineItem[], fromKeyboard: boolean) => {
    setTranscript({ task, items, fromKeyboard });
  }, []);
  const closeTranscript = useCallback((open: boolean) => {
    if (!open) setTranscript(null);
  }, []);
  // The larger touch targets make the actual row 30px + 16px padding.
  const rowHeight = useIsCoarsePointer() ? 46 : RECENT_ROW_HEIGHT;
  const renderRow = useCallback((_index: number, task: AgentTask) => (
    <RecentTaskRow task={task} agentName={agent.name} onOpenTranscript={openTranscript} />
  ), [agent.name, openTranscript]);
  return (
    <ObjectSection
      title={t(($) => $.tab_body.activity.section_recent)}
      count={
        weekRuns === null
          ? undefined
          : t(($) => $.sections.recent_this_week, { count: weekRuns })
      }
      action={
        <>
          <CallerFilterPicker value={callerId} onChange={onCallerChange} />
          <ObjectSectionAction icon={ArrowUpRight} onClick={onViewAll}>
            {t(($) => $.sections.view_all)}
          </ObjectSectionAction>
        </>
      }
    >
      {loading ? (
        <RecentWorkSkeleton />
      ) : tasks.length === 0 ? (
        hasMore ? null : (
          <p className="text-body text-muted-foreground">
            {t(($) => $.tab_body.activity.empty_recent)}
          </p>
        )
      ) : (
        <ObjectSectionCard>
          {scrollParent ? (
            <Virtuoso
              data={tasks}
              customScrollParent={scrollParent}
              defaultItemHeight={rowHeight}
              initialItemCount={Math.min(RECENT_INITIAL, tasks.length)}
              increaseViewportBy={200}
              components={RECENT_LIST_COMPONENTS}
              scrollSeekConfiguration={RECENT_SCROLL_SEEK}
              computeItemKey={recentTaskKey}
              itemContent={renderRow}
            />
          ) : (
            <VirtuosoSeed
              data={tasks}
              count={RECENT_INITIAL}
              estimatedItemHeight={rowHeight}
              computeItemKey={recentTaskKey}
              itemContent={renderRow}
            />
          )}
        </ObjectSectionCard>
      )}
      {transcript && (
        <TranscriptButton
          task={transcript.task}
          agentName={agent.name}
          items={transcript.items}
          renderButton={false}
          open
          finalFocus={transcript.fromKeyboard}
          onOpenChange={closeTranscript}
        />
      )}
      {!loading && hasMore && (
        <Button
          type="button"
          variant="ghost"
          size="sm"
          onClick={onShowMore}
          disabled={fetchingMore}
          aria-busy={fetchingMore}
          className="text-muted-foreground"
        >
          {fetchMoreFailed ? t(($) => $.detail.try_again) : t(($) => $.tab_body.activity.show_more)}
        </Button>
      )}
    </ObjectSection>
  );
}

function RecentWorkScrollPlaceholder({ height }: { height: number }) {
  return (
    <div style={{ height }} aria-hidden="true" className="flex items-center gap-3 px-3">
      <div className="size-4 shrink-0 rounded-full bg-muted" />
      <div className="h-3 w-3/5 rounded-xs bg-muted" />
      <div className="ml-auto h-3 w-24 rounded-xs bg-muted" />
    </div>
  );
}

/**
 * Loading placeholder for the Recent work list. Mirrors the card and the
 * one-line row rhythm so the skeleton settles into the real rows without a
 * layout jump. Widths are staggered per row so it reads as content rather
 * than a solid block.
 */
function RecentWorkSkeleton() {
  const titleWidths = ["w-3/5", "w-4/5", "w-1/2", "w-2/3"];
  return (
    <ObjectSectionCard className="bg-transparent">
      <div aria-hidden="true" className="divide-y">
        {Array.from({ length: RECENT_SKELETON_ROWS }).map((_, i) => (
          <div key={i} className="flex h-10 items-center gap-3 px-3">
            <Skeleton className="size-4 shrink-0 rounded-full" />
            <Skeleton className={`h-3.5 ${titleWidths[i % titleWidths.length]}`} />
            <Skeleton className="ml-auto h-3 w-20" />
          </div>
        ))}
      </div>
    </ObjectSectionCard>
  );
}

type AgentsT = ReturnType<typeof useT<"agents">>["t"];
type TimeAgoFn = (dateStr: string) => string;

/** What every task row shows, whichever section it sits in. */
function useTaskRowModel(task: AgentTask) {
  const { t } = useT("agents");
  const cfg = taskStatusConfig[task.status] ?? taskStatusConfig.queued!;
  const paths = useWorkspacePaths();
  const hasIssue = task.issue_id !== "";
  const wsId = useWorkspaceId();
  const { data: issue, isLoading: issueLoading } = useQuery({
    ...issueDetailOptions(wsId, task.issue_id),
    enabled: hasIssue,
  });
  const isTerminalStatus =
    task.status === "completed" ||
    task.status === "failed" ||
    task.status === "cancelled";
  const sourceFallback = !hasIssue
    ? task.kind === "quick_create"
      ? isTerminalStatus
        ? t(($) => $.tab_body.activity.source_quick_create)
        : t(($) => $.tab_body.activity.source_creating_issue)
      : task.chat_session_id
        ? t(($) => $.tab_body.activity.source_chat_session)
        : task.autopilot_run_id
          ? t(($) => $.tab_body.activity.source_autopilot_run)
          : task.doc_id
            ? t(($) => $.tab_body.activity.source_doc_comment)
            : t(($) => $.tab_body.activity.source_untracked)
    : null;
  const SourceIcon = hasIssue
    ? Hash
    : task.chat_session_id
      ? MessageSquare
      : task.autopilot_run_id
        ? Workflow
        : task.doc_id
          ? FileText
          : CircleHelp;
  const sourceLabel = hasIssue
    ? t(($) => $.tab_body.activity.source_issue)
    : task.chat_session_id
      ? t(($) => $.tab_body.activity.source_chat)
      : task.autopilot_run_id
        ? t(($) => $.tab_body.activity.source_autopilot)
        : task.doc_id
          ? t(($) => $.tab_body.activity.source_doc)
          : t(($) => $.tab_body.activity.source_untracked);
  const title =
    issue?.title ??
    (hasIssue
      ? t(($) => $.tab_body.activity.issue_short_fallback, { prefix: task.issue_id.slice(0, 8) })
      : (sourceFallback ?? t(($) => $.tab_body.activity.source_untracked)));
  // Failure reason. The back-end emits "" on non-failed tasks (omitempty
  // strips it on the wire) so the truthy guard is the right shape.
  // failureReasonLabel takes the raw open string because the taxonomy grows,
  // so there is no enum to cast to. Cancelled rows get a label only when the
  // SERVER cancelled them for a persisted reason (worktree claim gate,
  // preserved-work delivery); a user's own cancel stays a plain "Cancelled".
  const failureLabel =
    task.status === "failed"
      ? failureReasonLabel(task.failure_reason, t)
      : cancelReasonLabel(task, t);
  const held = useHeldRun(task);
  const statusLabel = cancellationActorLabel(task, t) ?? held?.label ?? taskStatusLabel(task.status, t);
  const issuePath = paths.issueDetail(issueRouteRef({ id: task.issue_id, identifier: issue?.identifier || task.issue_identifier }));
  // A wakeup run carries the thread its reply belongs in as
  // `trigger_comment_id`; that comment did not start the run, so open the issue.
  const triggerCommentId = task.wakeup_id ? undefined : task.trigger_comment_id;
  return {
    cfg,
    hasIssue,
    issue,
    issueLoading,
    issueHref: triggerCommentId ? `${issuePath}#comment-${triggerCommentId}` : issuePath,
    title,
    SourceIcon,
    sourceLabel,
    sourceFallback,
    failureLabel,
    statusLabel,
    held,
  };
}

/** The task title; hovering it says why the task ran. */
function TaskTitle({ task, title }: { task: AgentTask; title: string }) {
  const { t } = useT("agents");
  if (!task.trigger_summary) {
    return <span className="min-w-0 truncate text-body">{title}</span>;
  }
  // The snapshot lets the row stay anchored on issue.title while the user
  // can still dwell to see the trigger context — the same pattern as GitHub
  // Actions surfacing the commit message on hover.
  return (
    <Tooltip>
      <TooltipTrigger
        render={<span className="min-w-0 truncate text-body">{title}</span>}
      />
      <TooltipContent className="max-w-md">
        <div className="text-micro font-medium uppercase tracking-wider text-muted-foreground">
          {t(($) => $.tab_body.activity.triggered_by)}
        </div>
        <div className="mt-0.5 whitespace-pre-wrap text-caption">
          {task.trigger_summary}
        </div>
      </TooltipContent>
    </Tooltip>
  );
}

function OpenIssueIconLink({ href }: { href: string }) {
  const { t } = useT("agents");
  return (
    <Tooltip>
      <TooltipTrigger
        render={<AppLink href={href} />}
        aria-label={t(($) => $.tab_body.activity.open_issue_aria)}
        className={`flex items-center justify-center rounded-xs p-1 text-muted-foreground transition-colors hover:bg-accent/50 hover:text-foreground ${TOUCH_ACTION_CLASS}`}
      >
        <ArrowUpRight className="h-3.5 w-3.5" aria-hidden="true" />
      </TooltipTrigger>
      <TooltipContent>{t(($) => $.tab_body.activity.open_issue_tooltip)}</TooltipContent>
    </Tooltip>
  );
}

// The rows are intentionally non-clickable so neither destination is
// privileged — issue detail and transcript are equally valid follow-ups.
// focus-within keeps the action slot reachable for keyboard users; touch
// screens have no hover, so there the slot stays visible.
const HOVER_ACTIONS_CLASS =
  "flex shrink-0 items-center gap-0.5 opacity-0 transition-opacity duration-100 group-hover:opacity-100 group-focus-within:opacity-100 [@media(hover:none)]:opacity-100";

/** A run in progress: what it is working on, for how long, and a way in. */
function LiveTaskRow({
  task,
  agent,
}: {
  task: AgentTask;
  agent: Agent;
}) {
  const { t } = useT("agents");
  const timeAgo = useTimeAgo();
  const [cancelling, setCancelling] = useState(false);
  const { cfg, hasIssue, issue, issueHref, title, SourceIcon, sourceLabel, sourceFallback, statusLabel, held } =
    useTaskRowModel(task);
  const Icon = cfg.icon;
  const isRunning = task.status === "running";
  // Queued tasks have no messages yet — hiding the transcript button avoids
  // a guaranteed "No execution data recorded." dialog open.
  const showTranscript = task.status !== "queued" && !held;
  const showCancel =
    !!held ||
    task.status === "queued" ||
    task.status === "dispatched" ||
    task.status === "running";

  const handleCancel = async () => {
    if (cancelling) return;
    setCancelling(true);
    try {
      await api.cancelTaskById(task.id);
      // No manual invalidate needed — the task:cancelled WS event flows
      // through useRealtimeSync's `task:` prefix path which already
      // invalidates snapshot + per-agent + per-issue task lists.
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t(($) => $.tab_body.activity.cancel_failed_toast));
      setCancelling(false);
    }
  };

  return (
    <div className="group flex items-center gap-3 p-3">
      <span
        className={cn(
          "flex size-8 shrink-0 items-center justify-center rounded-md",
          isRunning ? "bg-brand/10" : "bg-muted",
        )}
      >
        {isRunning ? (
          <Spinner
            icon={Icon}
            aria-hidden="true"
            className={cn("size-4 motion-reduce:animate-none", cfg.color)}
          />
        ) : (
          <Icon className={cn("size-4", cfg.color)} aria-hidden="true" />
        )}
      </span>
      <div className="min-w-0 flex-1">
        <div className="flex min-w-0 items-center gap-1.5 text-caption text-muted-foreground">
          <SourceIcon className="size-3 shrink-0 text-faint-foreground" aria-label={sourceLabel} />
          <span className={cn("shrink-0", (issue || task.issue_identifier) && "font-mono")}>
            {issue?.identifier ?? (task.issue_identifier || sourceFallback) ?? sourceLabel}
          </span>
          <span aria-hidden="true">·</span>
          <span className={cn("truncate", cfg.color)}>{statusLabel}</span>
        </div>
        <div className="flex min-w-0">
          <TaskTitle task={task} title={title} />
        </div>
      </div>
      <span className="hidden shrink-0 text-caption text-muted-foreground sm:inline">
        {activeTaskTimeText(task, t, timeAgo)}
      </span>
      <div className={HOVER_ACTIONS_CLASS}>
        {showTranscript && (
          <TranscriptButton
            task={task}
            agentName={agent.name}
            isLive={isRunning}
            title={t(($) => $.tab_body.activity.transcript_tooltip)}
            className={TOUCH_ACTION_CLASS}
          />
        )}
        {showCancel && (
          <Tooltip>
            <TooltipTrigger
              render={
                <button
                  type="button"
                  onClick={handleCancel}
                  disabled={cancelling}
                  aria-label={t(($) => $.tab_body.activity.cancel_task_aria)}
                />
              }
              className={`flex items-center justify-center rounded-xs p-1 text-muted-foreground transition-colors hover:bg-destructive/10 hover:text-destructive disabled:cursor-not-allowed disabled:opacity-50 ${TOUCH_ACTION_CLASS}`}
            >
              <X className="h-3.5 w-3.5" aria-hidden="true" />
            </TooltipTrigger>
            <TooltipContent>
              {cancelling ? t(($) => $.tab_body.activity.cancelling_tooltip) : t(($) => $.tab_body.activity.cancel_task_tooltip)}
            </TooltipContent>
          </Tooltip>
        )}
      </div>
      {held?.mine && <HeldRunVerifyButton taskId={task.id} />}
      {hasIssue && (
        <Button
          variant="outline"
          size="sm"
          render={<AppLink href={issueHref} />}
          nativeButton={false}
        >
          {t(($) => $.sections.open)}
        </Button>
      )}
    </div>
  );
}

/** A finished run on one line: outcome, what it was, and when. */
const RecentTaskRow = memo(function RecentTaskRow({
  task,
  agentName,
  onOpenTranscript,
}: {
  task: AgentTask;
  agentName: string;
  onOpenTranscript: (task: AgentTask, items: TimelineItem[], fromKeyboard: boolean) => void;
}) {
  const { t } = useT("agents");
  const timeAgo = useTimeAgo();
  const { cfg, hasIssue, issue, issueLoading, issueHref, title, SourceIcon, sourceLabel, failureLabel, statusLabel } =
    useTaskRowModel(task);
  const Icon = cfg.icon;

  let durationText: string | null = null;
  if (task.started_at && task.completed_at) {
    const dur =
      new Date(task.completed_at).getTime() -
      new Date(task.started_at).getTime();
    if (dur > 0) durationText = formatDurationMs(dur);
  }

  return (
    <div className="group flex min-h-10 items-center gap-2 px-3 py-2 transition-colors sm:gap-3 hover:bg-accent/40">
      <Icon className={cn("size-4 shrink-0", cfg.color)} aria-hidden="true" />
      {issue || task.issue_identifier ? (
        <span className="shrink-0 font-mono text-caption text-muted-foreground">
          {issue?.identifier ?? task.issue_identifier}
        </span>
      ) : (
        <SourceIcon className="size-3 shrink-0 text-faint-foreground" aria-label={sourceLabel} />
      )}
      <div className="flex min-w-0 flex-1 items-center gap-2">
        {issueLoading ? (
          <Skeleton className="h-3.5 w-3/5" />
        ) : (
          <TaskTitle task={task} title={title} />
        )}
        {/* The localized reason is the whole user-facing explanation here;
            the raw `task.error` (untranslated, with absolute paths, #7411)
            lives in the transcript's Run details instead. */}
        {failureLabel && (
          <span
            className="hidden min-w-0 max-w-[50%] truncate text-caption text-destructive sm:inline"
            title={failureLabel}
          >
            {failureLabel}
          </span>
        )}
      </div>
      {/* Accountable member (MUL-4302 §9): whose behalf this run is on. */}
      {task.attribution?.initiator && (
        <AttributionBadge attribution={task.attribution} variant="avatar" />
      )}
      <span className="shrink-0 text-caption text-muted-foreground">
        <span className={cfg.color}>{statusLabel}</span>
        <Sep />
        {task.completed_at ? timeAgo(task.completed_at) : "—"}
        {durationText && (
          <span className="hidden sm:inline">
            <Sep />
            {durationText}
          </span>
        )}
      </span>
      <div className={HOVER_ACTIONS_CLASS}>
        {hasIssue && <OpenIssueIconLink href={issueHref} />}
        <TranscriptButton
          task={task}
          agentName={agentName}
          isLive={false}
          onOpenTranscript={(items, fromKeyboard) => onOpenTranscript(task, items, fromKeyboard)}
          title={t(($) => $.tab_body.activity.transcript_tooltip)}
          className={TOUCH_ACTION_CLASS}
        />
      </div>
    </div>
  );
});

function Sep() {
  // mx-1 puts visible whitespace around the dot; without it inline JSX
  // collapses neighbouring tokens into one word at a glance.
  return <span className="mx-1 text-faint-foreground">·</span>;
}

function taskStatusLabel(status: AgentTask["status"], t: AgentsT): string {
  switch (status) {
    case "queued":
    case "deferred":
      return t(($) => $.tab_body.activity.status.queued);
    case "dispatched":
      return t(($) => $.tab_body.activity.status.dispatched);
    case "waiting_local_directory":
      return t(($) => $.tab_body.activity.status.waiting_local_directory);
    case "running":
      return t(($) => $.tab_body.activity.status.running);
    case "completed":
      return t(($) => $.tab_body.activity.status.completed);
    case "failed":
      return t(($) => $.tab_body.activity.status.failed);
    case "cancelled":
      return t(($) => $.tab_body.activity.status.cancelled);
  }
}

function activeTaskTimeText(task: AgentTask, t: AgentsT, timeAgo: TimeAgoFn): string {
  if (task.status === "running" && task.started_at) {
    return t(($) => $.tab_body.activity.started_prefix, { when: timeAgo(task.started_at) });
  }
  if (task.status === "dispatched" && task.dispatched_at) {
    return t(($) => $.tab_body.activity.dispatched_prefix, { when: timeAgo(task.dispatched_at) });
  }
  return t(($) => $.tab_body.activity.queued_prefix, { when: timeAgo(task.created_at) });
}

/**
 * Compact human-readable duration ("12s", "2m 04s", "1h 30m"). Pads the
 * seconds inside the minute formatter so the column stays visually
 * aligned across rows.
 */
export function formatDurationMs(ms: number): string {
  if (ms <= 0) return "—";
  if (ms < 60_000) {
    return `${Math.max(1, Math.round(ms / 1000))}s`;
  }
  if (ms < 60 * 60_000) {
    const m = Math.floor(ms / 60_000);
    const s = Math.round((ms % 60_000) / 1000);
    return `${m}m ${String(s).padStart(2, "0")}s`;
  }
  const h = Math.floor(ms / (60 * 60_000));
  const m = Math.floor((ms % (60 * 60_000)) / 60_000);
  return `${h}h ${m}m`;
}

export function taskCallerUserId(task: AgentTask): string | null {
  // The queue's originator_user_id is the caller the server filters on;
  // attribution.originator is the same human's richer form.
  return task.attribution?.originator?.id ?? task.originator_user_id ?? null;
}

export function matchesCallerFilter(
  task: AgentTask,
  callerId: string | null,
): boolean {
  if (!callerId) return true;
  return taskCallerUserId(task) === callerId;
}

/** Caller filter for the Recent work section. */
function CallerFilterPicker({
  value,
  onChange,
}: {
  value: string | null;
  onChange: (next: string | "all") => void;
}) {
  const { t } = useT("agents");
  const wsId = useWorkspaceId();
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const [open, setOpen] = useState(false);
  const [filter, setFilter] = useState("");
  const query = filter.trim().toLowerCase();
  const selected = value ? members.find((member) => member.user_id === value) : null;
  const filteredMembers = members.filter(
    (member) =>
      member.name.toLowerCase().includes(query) ||
      matchesPinyin(member.name, query),
  );

  return (
    <PropertyPicker
      open={open}
      onOpenChange={(next: boolean) => {
        setOpen(next);
        if (!next) setFilter("");
      }}
      width="w-64"
      align="end"
      searchable
      searchPlaceholder={t(($) => $.tab_body.activity.caller_filter_search)}
      onSearchChange={setFilter}
      trigger={
        <span className="flex max-w-48 items-center gap-1.5 text-caption">
          <span className="text-muted-foreground">
            {t(($) => $.tab_body.activity.caller_filter_label)}
          </span>
          {selected ? (
            <>
              <ActorAvatar actorType="member" actorId={selected.user_id} size="sm" />
              <span className="truncate">{selected.name}</span>
            </>
          ) : (
            <span>{t(($) => $.tab_body.activity.caller_filter_all)}</span>
          )}
        </span>
      }
    >
      <PickerItem
        emptyValue
        selected={value === null}
        onClick={() => {
          onChange("all");
          setOpen(false);
        }}
      >
        <UserMinus className="h-3.5 w-3.5 text-muted-foreground" />
        <span className="text-muted-foreground">
          {t(($) => $.tab_body.activity.caller_filter_all)}
        </span>
      </PickerItem>
      {filteredMembers.length > 0 ? (
        <PickerSection label={t(($) => $.tab_body.activity.caller_filter_members)}>
          {filteredMembers.map((member) => (
            <PickerItem
              key={member.user_id}
              selected={value === member.user_id}
              onClick={() => {
                onChange(member.user_id);
                setOpen(false);
              }}
            >
              <ActorAvatar actorType="member" actorId={member.user_id} size="sm" />
              <span className="truncate">{member.name}</span>
            </PickerItem>
          ))}
        </PickerSection>
      ) : (
        <PickerEmpty />
      )}
    </PropertyPicker>
  );
}

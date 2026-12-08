"use client";

import { useEffect, useId, useMemo, useState, type ReactNode } from "react";
import { Check, ChevronRight, CirclePause, Clock3, CornerDownRight, Loader2, RotateCcw, ScrollText, Square } from "@multica/ui/icons";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { useWorkspaceId } from "@multica/core/hooks";
import { useTraceIssueLabels } from "../../common/task-transcript/use-trace-issue-labels";
import { useActorName } from "@multica/core/workspace/hooks";
import { useTaskMessages } from "@multica/core/chat/queries";
import { useCancelIssueRun, useRetryIssueRun } from "@multica/core/issues/mutations";
import { issueTasksOptions, issueTimelineOptions } from "@multica/core/issues/queries";
import { agentTaskSnapshotOptions, deriveAgentPresenceDetail } from "@multica/core/agents";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import { agentListOptions } from "@multica/core/workspace/queries";
import { commentSupplementReceipts } from "@multica/core/issues/run-steering";
import { dispatchReasonCode } from "@multica/core/api";
import type { AgentTask, TimelineEntry } from "@multica/core/types";
import { ActorAvatar } from "../../common/actor-avatar";
import { Button } from "@multica/ui/components/ui/button";
import { Collapsible, CollapsibleContent } from "@multica/ui/components/ui/collapsible";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Tooltip, TooltipTrigger, TooltipContent } from "@multica/ui/components/ui/tooltip";
import { cn } from "@multica/ui/lib/utils";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { AgentTranscriptDialog, StepBody } from "../../common/task-transcript/agent-transcript-dialog";
import { buildTimeline } from "../../common/task-transcript/build-timeline";
import { buildSteps, groupSteps, isCallStep, isGroupRow, type TraceCallStep, type TraceRow, type TraceStep } from "../../common/task-transcript/build-steps";
import { buildRunOutcome } from "../../common/task-transcript/run-outcome";
import { RunWorkDigest, WorkDigestTriggerPill } from "../../common/task-transcript/run-work-digest";
import { SemanticStepRow } from "../../common/task-transcript/semantic-step-list";
import { traceEventSummary, traceToolArgSummary } from "../../common/task-transcript/trace-event-presenter";
import { redactSecrets } from "../../common/task-transcript/redact";
import { runOutputKey } from "../utils/timeline-row-content";
import { ReadonlyContent } from "../../editor";
import { useLocale, useT, useTimeAgo } from "../../i18n";
import { formatDuration } from "../../agents/components/agent-activity-hover-content";
import { failureNeedsAction, isCancelledOutcome, runOutcomeLabel } from "../../agents/components/tabs/task-failure";
import { TerminateTaskConfirmDialog } from "./terminate-task-confirm-dialog";
import { SwitchQueuedAgentPicker } from "./switch-queued-agent-picker";
import { countActiveRuntimeTasks, deriveQueuedWaitKind } from "./queued-agent-switch";
import { TaskStatusIcon } from "./task-status-icon";
import { useStatusLabel } from "./task-run-labels";
import { commentRunOutput, isActiveCommentRun, showCommentRunInHeader, type CommentRun } from "./comment-runs";

import { useRunAnimationVisibility, useRunDisclosureMotion } from "./use-run-comment-motion";

function thinkingPreview(content: string | undefined, formatText: (text: string) => string): string {
  // Redact the complete content before clipping so a split credential cannot leak.
  return traceEventSummary({ type: "thinking", content: redactSecrets(formatText(content ?? "")) });
}

export function useInlineCommentRunState() {
  const [expanded, setExpanded] = useState(false);
  const [digestOpen, setDigestOpen] = useState(false);
  const [digestStepsOpen, setDigestStepsOpen] = useState(false);
  const [fullLogOpen, setFullLogOpen] = useState(false);
  const digestRegionId = useId();
  // A click carrying no detail count came from Enter/Space. Only that reader
  // needs focus handed back when the log closes; giving it back after a
  // pointer open is what leaves this trigger ringed and tooltipped on Esc.
  const [logFromKeyboard, setLogFromKeyboard] = useState(false);
  const disclosure = useRunDisclosureMotion(expanded);
  const openFullLog = (event: React.MouseEvent<HTMLElement>) => {
    setLogFromKeyboard(event.detail === 0);
    setFullLogOpen(true);
  };
  return {
    expanded,
    setExpanded,
    digestOpen,
    setDigestOpen,
    digestStepsOpen,
    setDigestStepsOpen,
    digestRegionId,
    fullLogOpen,
    setFullLogOpen,
    openFullLog,
    logFromKeyboard,
    disclosure,
  };
}

export type InlineCommentRunState = ReturnType<typeof useInlineCommentRunState>;

export function PlacedInlineCommentRun({ presentation = "inline", ...props }: Parameters<typeof InlineCommentRun>[0]) {
  // A live or settled reply compacts its run controls into the comment header
  // and expands its Work Digest inline below the comment body on demand.
  const inHeader = showCommentRunInHeader(props.run);
  if (presentation === "inline" && inHeader) {
    return (
      <>
        {props.run.task.status === "running" && <ReplyRunPendingCall task={props.run.task} />}
        {props.viewState && (
          <ReplyRunDigestPanel run={props.run} viewState={props.viewState} />
        )}
      </>
    );
  }
  if ((presentation === "header") !== inHeader) return null;
  return <InlineCommentRun {...props} presentation={presentation} />;
}

/**
 * Inline Work Digest drawer rendered under a published agent reply when the
 * reader toggles the compact pill in the comment header. Closed by default
 * (zero vertical bloat, zero extra transcript fetches on initial page load).
 */
function ReplyRunDigestPanel({
  run,
  viewState,
}: {
  run: CommentRun;
  viewState: InlineCommentRunState;
}) {
  const { task } = run;
  const { t } = useT("issues");
  const active = isActiveCommentRun(task);
  const [visibleCount, setVisibleCount] = useState(12);
  const { digestOpen, setDigestOpen, digestStepsOpen, setDigestStepsOpen, digestRegionId, openFullLog } = viewState;
  const { data, isPending, isError, refetch } = useTaskMessages(task.id, active, digestOpen);
  const items = useMemo(() => buildTimeline(data ?? []), [data]);
  const formatText = useTraceIssueLabels(useWorkspaceId(), task.issue_id, items, digestOpen);
  const steps = useMemo(() => buildSteps(items), [items]);
  const rows = useMemo(() => groupSteps(steps), [steps]);
  const outcome = useMemo(() => buildRunOutcome(steps, { formatText }), [steps, formatText]);

  const showStepList = !outcome || digestStepsOpen;

  return (
    <Collapsible open={digestOpen} onOpenChange={setDigestOpen}>
      <CollapsibleContent>
        <div id={digestRegionId} className="mt-2 min-w-0 space-y-2 pb-1">
          {isPending && (
            <p className="text-caption text-muted-foreground">{t(($) => $.inline_run.loading)}</p>
          )}
          {isError && (
            <div role="alert" className="text-caption text-destructive">
              {t(($) => $.inline_run.load_failed)}
              <button className="ml-2 underline" type="button" onClick={() => void refetch()}>
                {t(($) => $.inline_run.try_again)}
              </button>
            </div>
          )}
          {!isPending && !isError && outcome && (
            <RunWorkDigest
              outcome={outcome}
              branch={task.branch_name}
              stepCount={steps.length}
              stepsOpen={digestStepsOpen}
              onToggleSteps={() => setDigestStepsOpen(!digestStepsOpen)}
              onOpenFullLog={openFullLog}
            />
          )}
          {!isPending && !isError && (
            <Collapsible open={showStepList} onOpenChange={setDigestStepsOpen}>
              <CollapsibleContent>
                {rows.length === 0 ? (
                  <p className="text-caption text-muted-foreground">{t(($) => $.inline_run.empty)}</p>
                ) : (
                  <div className="min-w-0 space-y-0.5 rounded-lg border border-border/70 bg-surface px-2.5 py-1.5">
                    {rows.length > visibleCount && (
                      <button
                        type="button"
                        className="py-1 text-caption text-muted-foreground transition-colors hover:text-foreground"
                        onClick={() => setVisibleCount((count) => count + 12)}
                      >
                        {t(($) => $.inline_run.show_earlier, { count: rows.length - visibleCount })}
                      </button>
                    )}
                    {rows.slice(-visibleCount).map((row) => (
                      <SemanticStepRow
                        key={row.seq}
                        row={row}
                        live={active}
                        formatText={formatText}
                        compact
                        renderStepBody={(item) => <StepBody item={item} />}
                      />
                    ))}
                  </div>
                )}
              </CollapsibleContent>
            </Collapsible>
          )}
        </div>
      </CollapsibleContent>
    </Collapsible>
  );
}

/**
 * How long a published reply's run must sit on one unfinished tool call before
 * the reply says so. Runs normally exit seconds after posting their reply, so
 * this keeps the usual tail settled and only explains a wait that lasts.
 */
export const REPLY_PENDING_CALL_NOTICE_MS = 60_000;

/**
 * A reply can be published while its run is still waiting on a tool call, for
 * example a command stuck behind a local permission prompt. The
 * header shows only the log button, so without this line the answer looks
 * finished while the run stays Running with no visible reason.
 */
function ReplyRunPendingCall({ task }: { task: AgentTask }) {
  const { t } = useT("issues");
  const [now, setNow] = useState(Date.now);
  const { data } = useTaskMessages(task.id, true);
  const items = useMemo(() => buildTimeline(data ?? []), [data]);
  const formatText = useTraceIssueLabels(useWorkspaceId(), task.issue_id, items, true);
  const pending = useMemo(() => lastPendingCall(buildSteps(items)), [items]);
  const waiting = pending !== undefined;
  // Only a pending call has a wait to count; a settled run stays idle.
  useEffect(() => {
    if (!waiting) return;
    setNow(Date.now());
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [waiting]);
  const startedAt = pending?.startedAt ? Date.parse(pending.startedAt) : Number.NaN;
  if (!pending || !Number.isFinite(startedAt) || now - startedAt < REPLY_PENDING_CALL_NOTICE_MS) return null;
  const step = redactSecrets(traceToolArgSummary(pending.call?.input, { formatText }) || pending.tool);
  const text = t(($) => $.inline_run.reply_pending_call, { step });
  return <div className="flex min-h-7 min-w-0 items-center gap-2 py-1 text-label text-muted-foreground" data-reply-pending-call={task.id}>
    <Loader2 aria-hidden className="size-3.5 shrink-0 text-info motion-safe:animate-spin motion-safe:[animation-duration:900ms]" />
    <span role="status" className="min-w-0 flex-1 truncate" title={text}>{text}</span>
    <span className="shrink-0 whitespace-nowrap tabular-nums">{formatDuration(pending.startedAt!, now)}</span>
    <RunStopControl task={task} />
  </div>;
}

/** The call a live run is blocked on: the latest one still without a result. */
function lastPendingCall(steps: TraceStep[]): TraceCallStep | undefined {
  return steps.findLast((step): step is TraceCallStep => isCallStep(step) && !step.result);
}

/** Stop button and its confirmation, shared by the live run row and the reply's pending-call line. */
function RunStopControl({ task }: { task: AgentTask }) {
  const { t } = useT("issues");
  const [confirmStop, setConfirmStop] = useState(false);
  const cancel = useCancelIssueRun(task.issue_id);
  const stopping = cancel.isPending || cancel.isSuccess;
  return <>
    <IconButton size="icon-sm" variant="ghost" className="text-muted-foreground"
      label={stopping ? t(($) => $.inline_run.stopping) : t(($) => $.inline_run.stop)} disabled={stopping}
      onClick={() => setConfirmStop(true)}>
      {stopping ? <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" /> : <Square className="size-3.5" />}
    </IconButton>
    <TerminateTaskConfirmDialog open={confirmStop} onOpenChange={setConfirmStop}
      showRunningNote={task.status !== "queued"}
      onConfirm={() => cancel.mutate(task.id, { onError: () => toast.error(t(($) => $.execution_log.cancel_failed)) })} />
  </>;
}

export function InlineCommentRun({ run, className, viewState, showIdentity = false, presentation = "inline", showDigest = true, replyTo, replacesFailureNotice = false, highlighted = false }: {
  run: CommentRun;
  className?: string;
  viewState?: InlineCommentRunState;
  showIdentity?: boolean;
  presentation?: "inline" | "header" | "quiet-row";
  /** Hide the Work Digest trigger pill when the surrounding thread body is collapsed. */
  showDigest?: boolean;
  /** The input this run answers, under its identity like a reply's. */
  replyTo?: ReactNode;
  /** The run's reply is only its failure notice, which this block stands in for. */
  replacesFailureNotice?: boolean;
  /** Highlight flash when a deep link lands on this quiet run row. */
  highlighted?: boolean;
}) {
  const { task, hasReply } = run;
  const { t } = useT("issues");
  const { t: tAgents } = useT("agents");
  const { getActorName } = useActorName();
  const locale = useLocale();
  const timeAgo = useTimeAgo();
  const name = getActorName("agent", task.agent_id);
  const status = useStatusLabel(task.status);
  const ended = task.status === "failed" || task.status === "cancelled";
  const cancelled = isCancelledOutcome(task);
  // One label says how the run ended (MUL-7692). The raw error stays
  // reachable: on hover, or in view when someone has to fix a setting.
  const statusText = (ended ? runOutcomeLabel(task, tAgents) : null) ?? status;
  const rawError = ended && task.error?.trim() ? redactSecrets(task.error.trim()) : "";
  const needsAction = failureNeedsAction(task);
  // Without a reply, how the run ended is the block's content, not metadata.
  const outcomeIsContent = showIdentity && ended;
  const active = isActiveCommentRun(task);
  const localViewState = useInlineCommentRunState();
  const state = viewState ?? localViewState;
  const { expanded, setExpanded, fullLogOpen, setFullLogOpen, openFullLog, logFromKeyboard } = state;
  const [now, setNow] = useState(Date.now);
  const [visibleCount, setVisibleCount] = useState(12);
  const animationVisibility = useRunAnimationVisibility<HTMLDivElement>();
  const retry = useRetryIssueRun(task.issue_id);
  const regionId = useId();
  // Keep one disclosure button mounted across queued, live, and historical states.
  // Historical, collapsed runs still don't fetch transcripts.
  const loadTranscript = task.status === "running"
    || ((presentation === "inline" || presentation === "quiet-row") && expanded)
    || state.digestOpen
    || fullLogOpen;
  const { data, isPending, isError, refetch } = useTaskMessages(task.id, active, loadTranscript);
  const items = useMemo(() => buildTimeline(data ?? []), [data]);
  const formatText = useTraceIssueLabels(useWorkspaceId(), task.issue_id, items, loadTranscript);
  const steps = useMemo(() => buildSteps(items), [items]);
  const rows = useMemo(() => groupSteps(steps), [steps]);
  const outcome = useMemo(() => buildRunOutcome(steps, { formatText }), [steps, formatText]);
  // Messages that steered this turn, placed in its step list where it read them.
  const { data: steers = NO_STEERS } = useQuery({
    ...issueTimelineOptions(task.issue_id),
    enabled: false,
    select: (entries: TimelineEntry[]) => deliveredSteers(entries, task.id),
  });
  useEffect(() => {
    if (!active) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [active]);
  const start = task.started_at ?? task.dispatched_at ?? task.created_at;
  const end = active ? now : task.completed_at ? Date.parse(task.completed_at) : undefined;
  const elapsed = end !== undefined && Number.isFinite(Date.parse(start)) && Number.isFinite(end)
    ? formatDuration(start, end) : "";
  const output = !hasReply ? commentRunOutput(task) : null;
  const latest = steps.findLast((step) => step.kind !== "text" || step.item.content?.trim());
  const pendingCall = lastPendingCall(steps);
  const current = pendingCall ?? latest;
  // Keep the last activity visible after a tool returns, until new progress arrives.
  const activitySummary = current && isCallStep(current)
    ? redactSecrets(traceToolArgSummary(current.call?.input, { formatText }) || current.tool)
    : current?.kind === "text" ? redactSecrets(formatText(current.item.content ?? ""))
    : current?.kind === "thinking" ? thinkingPreview(current.item.content, formatText) || t(($) => $.inline_run.thinking)
    : current?.kind === "error" ? t(($) => $.inline_run.error)
    : t(($) => $.inline_run.waiting_response);
  const wsId = useWorkspaceId();
  const queuedSummary = useQueuedWaitSummary(wsId, task, name);
  const summary = task.status === "queued" ? queuedSummary
    : task.status === "dispatched" ? t(($) => $.inline_run.starting)
    : task.status === "waiting_local_directory" ? t(($) => $.inline_run.waiting_directory)
    : activitySummary;
  const showProgress = active && !hasReply;
  const activityLabel = t(($) => $.inline_run.view_activity);
  const stepLabel = steps.length > 0 ? t(($) => $.inline_run.steps, { count: steps.length }) : "";
  const transcript = fullLogOpen && <AgentTranscriptDialog open onOpenChange={setFullLogOpen}
    task={task} items={items} agentName={name} isLive={active} finalFocus={logFromKeyboard}
    contentState={isPending ? <p role="status" className="text-body text-muted-foreground">{t(($) => $.inline_run.loading)}</p>
      : isError ? <div role="alert" className="text-body text-destructive">{t(($) => $.inline_run.load_failed)}
        <button className="ml-2 underline" type="button" onClick={() => void refetch()}>{t(($) => $.inline_run.try_again)}</button>
      </div> : undefined} />;
  const stopButton = active && <RunStopControl task={task} />;
  const fullLogButton = <Tooltip>
    <TooltipTrigger render={<Button type="button" size="icon-sm" variant="ghost"
      className="text-muted-foreground aria-expanded:bg-transparent aria-expanded:hover:bg-muted dark:aria-expanded:hover:bg-muted/50"
      aria-label={t(($) => $.inline_run.full_log)} aria-haspopup="dialog" aria-expanded={fullLogOpen}
      onClick={openFullLog}>
      <ScrollText aria-hidden className="size-3.5" />
    </Button>} />
    <TooltipContent>{t(($) => $.inline_run.full_log)}</TooltipContent>
  </Tooltip>;
  // Before the agent session starts there is no transcript to open.
  const hasTranscript = !PRE_RUN_STATUSES.includes(task.status);
  if (presentation === "header" && showCommentRunInHeader(run)) {
    return <span className="inline-flex shrink-0 items-center gap-1" data-run-id={task.id}>
      {hasTranscript && showDigest && viewState && (
        <WorkDigestTriggerPill
          outcome={outcome}
          open={state.digestOpen}
          controlsId={state.digestRegionId}
          onClick={() => state.setDigestOpen(!state.digestOpen)}
        />
      )}
      <span className="inline-flex shrink-0" data-comment-actions>
        {fullLogButton}
      </span>
      {transcript}
    </span>;
  }
  const expandedSteps = (
    <Collapsible open={expanded} onOpenChange={setExpanded}>
      <CollapsibleContent>
        <div id={regionId} className={cn("min-w-0 space-y-1", presentation === "quiet-row" ? "mt-1.5 ml-6" : "mt-2")}>
          {isPending && <p className="text-caption text-muted-foreground">{t(($) => $.inline_run.loading)}</p>}
          {isError && <div role="alert" className="text-caption text-destructive">{t(($) => $.inline_run.load_failed)}
            <button className="ml-2 underline" type="button" onClick={() => void refetch()}>{t(($) => $.inline_run.try_again)}</button></div>}
          {!isPending && !isError && outcome && (
            <RunWorkDigest
              outcome={outcome}
              branch={task.branch_name}
              onOpenFullLog={hasTranscript ? openFullLog : undefined}
              className="mb-1.5"
            />
          )}
          {!isPending && !isError && rows.length === 0 && <p className="text-caption text-muted-foreground">{t(($) => $.inline_run.empty)}</p>}
          {rows.length > visibleCount && <button type="button" className="py-1 text-caption text-muted-foreground transition-colors hover:text-foreground"
            onClick={() => setVisibleCount((count) => count + 12)}>{t(($) => $.inline_run.show_earlier, { count: rows.length - visibleCount })}</button>}
          {interleaveSteers(rows.slice(-visibleCount), steers, rows.length > visibleCount).map((item) => "steer" in item
            ? <InlineSteer key={`steer:${item.steer.id}`} steer={item.steer} />
            : <SemanticStepRow
                key={item.row.seq}
                row={item.row}
                live={active}
                formatText={formatText}
                renderStepBody={(stepItem) => <StepBody item={stepItem} />}
              />)}
        </div>
      </CollapsibleContent>
    </Collapsible>
  );
  if (presentation === "quiet-row") {
    const completedAt = task.completed_at ?? task.created_at;
    return (
      <div
        id={`comment-${task.id}`}
        data-run-slot-id={task.id}
        data-run-id={task.id}
        data-quiet-run-row
        className={cn(
          "min-w-0 text-label text-muted-foreground transition-colors duration-700",
          highlighted && "rounded-md bg-[color-mix(in_srgb,var(--card)_95%,var(--brand)_5%)]",
          className,
        )}
      >
        <div className="flex min-w-0 items-center">
          <div className="relative z-10 mr-2 flex w-4 shrink-0 justify-center bg-background">
            <ActorAvatar actorType="agent" actorId={task.agent_id} size="sm" enableHoverCard />
          </div>
          <div className="flex min-w-0 flex-1 items-center gap-1">
            <span className="shrink-0 font-medium text-foreground">{name}</span>
            <span className="min-w-0 truncate">{t(($) => $.timeline.quiet_run_single)}</span>
            <div className="ml-auto flex shrink-0 items-center gap-1.5">
              <button
                type="button"
                className="inline-flex items-center gap-1 rounded-xs bg-muted/70 px-1.5 py-0.5 text-micro text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                aria-label={stepLabel ? `${activityLabel} · ${stepLabel}` : activityLabel}
                aria-expanded={expanded}
                aria-controls={expanded ? regionId : undefined}
                onClick={(event) => { state.disclosure.onTrigger(event); setExpanded(!expanded); }}
              >
                <span>{activityLabel}</span>
                {stepLabel && <span className="max-sm:hidden">· {stepLabel}</span>}
                <ChevronRight ref={state.disclosure.chevronRef} aria-hidden className={cn("size-3 shrink-0", expanded && "rotate-90")} />
              </button>
              {elapsed && <span className="shrink-0 whitespace-nowrap text-caption tabular-nums text-muted-foreground max-sm:hidden">{elapsed}</span>}
              {hasTranscript && fullLogButton}
              <Tooltip>
                <TooltipTrigger render={
                  <span className="shrink-0 cursor-default whitespace-nowrap text-caption text-muted-foreground">
                    {timeAgo(completedAt)}
                  </span>
                } />
                <TooltipContent side="top">{new Date(completedAt).toLocaleString(locale)}</TooltipContent>
              </Tooltip>
            </div>
          </div>
        </div>
        {expandedSteps}
        {transcript}
      </div>
    );
  }
  return (
    <section aria-label={t(($) => $.inline_run.label, { name })}
      className={cn("@container/run min-w-0 py-2", className)} data-run-id={task.id}>
      <div ref={animationVisibility.ref} className="flex min-h-7 min-w-0 items-center gap-2" data-run-summary-row>
        {showIdentity && <>
          <ActorAvatar actorType="agent" actorId={task.agent_id} size="md" enableHoverCard showStatusDot />
          <TruncatedTooltip content={name} focusable>
            <span className="max-w-[30%] shrink-0 truncate text-body font-medium">{name}</span>
          </TruncatedTooltip>
          {!active && task.completed_at && <Tooltip>
            <TooltipTrigger render={<span className="shrink-0 cursor-default text-label text-muted-foreground @max-[32rem]/run:hidden">
              {timeAgo(task.completed_at)}
            </span>} />
            <TooltipContent side="top">{new Date(task.completed_at).toLocaleString(locale)}</TooltipContent>
          </Tooltip>}
        </>}
        <span className={cn("flex min-w-0 items-center gap-1.5 whitespace-nowrap",
          outcomeIsContent ? "text-body text-foreground" : "max-w-[50%] shrink-0 text-label text-muted-foreground",
          showProgress && "sr-only")}
          role="status" data-run-status>
          <TaskStatusIcon status={cancelled ? "cancelled" : task.status} />
          {rawError && rawError !== statusText && !needsAction ? <Tooltip>
            <TooltipTrigger render={<span className="truncate">{statusText}</span>} />
            <TooltipContent side="top" className="flex-col items-start">
              <span>{statusText}</span>
              <span className="break-all font-mono text-muted-foreground">{rawError}</span>
            </TooltipContent>
          </Tooltip> : <TruncatedTooltip content={statusText} focusable={!showProgress}>
            <span className="truncate">{statusText}</span>
          </TruncatedTooltip>}
        </span>
        <button type="button"
          className={cn("flex min-w-0 items-center gap-1.5 rounded-xs py-1 text-left text-label text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
            showProgress ? "flex-1 text-body" : "ml-auto shrink-0",
            showIdentity && !showProgress && "@max-[32rem]/run:min-w-7 @max-[32rem]/run:justify-center")}
          aria-label={stepLabel ? `${activityLabel} · ${stepLabel}` : activityLabel}
          aria-expanded={expanded} aria-controls={expanded ? regionId : undefined}
          onClick={(event) => { state.disclosure.onTrigger(event); setExpanded(!expanded); }}>
          {showProgress
            ? <><RunActivityIndicator status={task.status} animate={animationVisibility.visible} />
                <RunActivitySummary summary={summary} /></>
            : <span className={cn(showIdentity && "@max-[32rem]/run:sr-only")}>{activityLabel}</span>}
          {!showProgress && stepLabel && <span className="text-faint-foreground @max-[32rem]/run:hidden">· {stepLabel}</span>}
          <ChevronRight ref={state.disclosure.chevronRef} aria-hidden className={cn("size-3.5 shrink-0", expanded && "rotate-90")} />
        </button>
        <span className={cn("shrink-0 whitespace-nowrap text-label tabular-nums text-muted-foreground", showIdentity && !active && "@max-[32rem]/run:hidden")}>{elapsed}</span>
        {task.status === "queued" && <SwitchQueuedAgentPicker task={task} issueId={task.issue_id} variant="button" compactOnNarrow={showIdentity} />}
        {hasTranscript && fullLogButton}
        {stopButton}
        {(!hasReply || replacesFailureNotice) && ended && <Button
          size="xs" variant="outline" className={cn(showIdentity && "@max-[32rem]/run:size-6 @max-[32rem]/run:p-0")} disabled={retry.isPending || retry.isSuccess}
          onClick={() => retry.mutate(task.id, { onError: (error) => toast.error(
            dispatchReasonCode(error) === "invocation_not_allowed" ? t(($) => $.execution_log.retry_blocked) : t(($) => $.execution_log.retry_failed),
          ) })}>
          <RotateCcw /><span className={cn(showIdentity && "@max-[32rem]/run:sr-only")}>{t(($) => $.execution_log.retry_task_tooltip)}</span>
        </Button>}
      </div>
      <div className={cn(showIdentity && "pl-8")}>
        {replyTo}
        {output && <div className="mt-2 text-body" data-find-unit={runOutputKey(task.id)}><ReadonlyContent content={redactSecrets(output)} /></div>}
        {needsAction && rawError && <TruncatedTooltip content={rawError} focusable>
          <p
            className="mt-1.5 line-clamp-4 whitespace-pre-wrap break-words rounded-md border bg-muted/50 px-2.5 py-1.5 font-mono text-caption text-muted-foreground">
            {rawError}
          </p>
        </TruncatedTooltip>}
        {expandedSteps}
      </div>
      {transcript}
    </section>
  );
}

const PRE_RUN_STATUSES: AgentTask["status"][] = ["queued", "dispatched", "waiting_local_directory"];

/**
 * Reads already-cached workspace presence / runtime / issue-task data so a
 * queued run row can explain WHY it is waiting without issuing extra fetches.
 */
function useQueuedWaitSummary(wsId: string, task: AgentTask, name: string): string {
  const { t } = useT("issues");
  const isQueued = task.status === "queued";
  const { data: agents } = useQuery({ ...agentListOptions(wsId), enabled: false });
  const { data: runtimes } = useQuery({ ...runtimeListOptions(wsId), enabled: false });
  const { data: snapshot } = useQuery({ ...agentTaskSnapshotOptions(wsId), enabled: false });
  const { data: issueTasks } = useQuery({ ...issueTasksOptions(task.issue_id), enabled: false });

  return useMemo(() => {
    if (!isQueued) return t(($) => $.inline_run.queued);
    const agent = agents?.find((a) => a.id === task.agent_id);
    const runtime = agent ? (runtimes?.find((r) => r.id === agent.runtime_id) ?? null) : null;
    const presence =
      agent && snapshot
        ? deriveAgentPresenceDetail({
            agent,
            runtime,
            tasks: snapshot.filter((entry) => entry.agent_id === agent.id),
            now: Date.now(),
          })
        : null;
    const runtimeActiveCount =
      runtime && snapshot ? (countActiveRuntimeTasks(snapshot).get(runtime.id) ?? 0) : 0;
    const waitKind = deriveQueuedWaitKind({
      task,
      presence,
      issueTasks,
      runtime,
      runtimeActiveCount,
    });
    switch (waitKind) {
      case "offline":
        return t(($) => $.inline_run.queued_offline, { name });
      case "busy_same_issue":
        return t(($) => $.inline_run.queued_busy_same_issue, { name });
      case "runtime_full":
        return t(($) => $.inline_run.queued_runtime_full, { name });
      case "agent_busy":
        return t(($) => $.inline_run.queued_agent_busy, { name });
      default:
        return t(($) => $.inline_run.queued);
    }
  }, [isQueued, agents, runtimes, snapshot, issueTasks, task, name, t]);
}

interface DeliveredSteer {
  id: string;
  actorType: string;
  actorId: string;
  content: string;
  deliveredAt: string;
}

const NO_STEERS: DeliveredSteer[] = [];

function deliveredSteers(entries: TimelineEntry[], taskId: string): DeliveredSteer[] {
  const out: DeliveredSteer[] = [];
  for (const entry of entries) {
    if (entry.type !== "comment") continue;
    const receipt = commentSupplementReceipts(entry)
      .find((r) => r.task_id === taskId && r.status === "delivered" && r.delivered_at);
    if (!receipt) continue;
    out.push({ id: entry.id, actorType: entry.actor_type, actorId: entry.actor_id, content: entry.content ?? "", deliveredAt: receipt.delivered_at! });
  }
  return out.length ? out : NO_STEERS;
}

function rowStartedAt(row: TraceRow): number {
  const at = isGroupRow(row) ? row.steps[0]?.startedAt : row.startedAt;
  return at ? Date.parse(at) : Number.NaN;
}

// A steer sits right before the first step that started after the turn read
// it. With earlier steps folded away, a steer read before the first visible
// step folds away with them.
function interleaveSteers(rows: TraceRow[], steers: DeliveredSteer[], hasEarlier: boolean): ({ row: TraceRow } | { steer: DeliveredSteer })[] {
  if (steers.length === 0) return rows.map((row) => ({ row }));
  const pending = [...steers].sort((a, b) => Date.parse(a.deliveredAt) - Date.parse(b.deliveredAt));
  const firstVisible = rows.length ? rowStartedAt(rows[0]!) : Number.NaN;
  const out: ({ row: TraceRow } | { steer: DeliveredSteer })[] = [];
  let next = 0;
  if (hasEarlier && Number.isFinite(firstVisible)) {
    while (next < pending.length && Date.parse(pending[next]!.deliveredAt) < firstVisible) next++;
  }
  for (const row of rows) {
    const started = rowStartedAt(row);
    while (next < pending.length && Number.isFinite(started) && Date.parse(pending[next]!.deliveredAt) < started) {
      out.push({ steer: pending[next++]! });
    }
    out.push({ row });
  }
  while (next < pending.length) out.push({ steer: pending[next++]! });
  return out;
}

function InlineSteer({ steer }: { steer: DeliveredSteer }) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const name = getActorName(steer.actorType, steer.actorId);
  const summary = traceEventSummary({ type: "text", content: steer.content });
  return <div className="flex min-w-0 items-center gap-2 rounded-xs bg-brand/7 px-1 py-1.5 text-caption dark:bg-brand/12" data-steer-comment={steer.id}>
    <CornerDownRight aria-hidden className="size-3.5 shrink-0 text-brand" />
    <span className="min-w-0 flex-1 truncate" title={steer.content}>
      <span className="font-medium">{t(($) => $.inline_run.steer_step, { name })}</span>
      <span className="text-muted-foreground"> · {summary}</span>
    </span>
    <span className="inline-flex shrink-0 items-center gap-0.5 text-micro text-success">
      <Check aria-hidden className="size-3" />{t(($) => $.inline_run.steer_step_read)}
    </span>
  </div>;
}

function RunActivityIndicator({ status, animate }: { status: AgentTask["status"]; animate: boolean }) {
  if (status === "running" || status === "dispatched") {
    return <Loader2 aria-hidden data-run-loading-indicator className={cn(
      "size-3.5 shrink-0 stroke-[2.25] text-info",
      animate && "motion-safe:animate-spin motion-safe:[animation-duration:900ms]",
    )} />;
  }
  if (status === "waiting_local_directory") {
    return <CirclePause aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />;
  }
  return <Clock3 aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />;
}

function RunActivitySummary({ summary }: { summary: string }) {
  // Update the existing text node. Replacing it for every streamed message
  // invalidates ancestor :has() styles across the entire issue page.
  return <span data-run-summary className="grid h-[1lh] min-w-0 flex-1 overflow-hidden" title={summary}>
    <span className="col-start-1 row-start-1 block min-w-0 max-w-full truncate">{summary}</span>
  </span>;
}

"use client";

import { memo, useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { AnimatePresence, motion } from "motion/react";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { useReducedMotion } from "@multica/core/appearance";
import { useTaskMessages } from "@multica/core/chat/queries";
import { useWorkspaceId } from "@multica/core/hooks";
import { issueTasksOptions } from "@multica/core/issues/queries";
import type { AgentTask } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { ActorAvatar as ActorAvatarBase } from "@multica/ui/components/common/actor-avatar";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { Spinner } from "@multica/ui/components/ui/spinner";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import {
  AlertCircle,
  Brain,
  Check,
  Clock3,
  CornerDownRight,
  FileText,
  Loader2,
  MessageSquare,
  Pencil,
  ScrollText,
  Search,
  Square,
  Terminal,
  Wrench,
} from "@multica/ui/icons";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { AgentAvatarStack } from "../../agents/components/agent-avatar-stack";
import { TranscriptButton } from "../../common/task-transcript";
import { buildTimeline } from "../../common/task-transcript/build-timeline";
import { useTraceIssueLabels } from "../../common/task-transcript/use-trace-issue-labels";
import { useT } from "../../i18n";
import { groupExecutionTasksByActor, type GroupedExecutionActor } from "../surface/execution-actors";
import { compareActiveIssueTasks } from "./active-task-order";
import {
  deriveHeaderLiveSteps,
  formatCompactClock,
  type HeaderLiveStep,
  type HeaderStepKind,
} from "./issue-agent-header-steps";
import { SwitchQueuedAgentPicker } from "./switch-queued-agent-picker";
import { useStatusLabel, useTriggerText } from "./task-run-labels";
import { TerminateTaskConfirmDialog } from "./terminate-task-confirm-dialog";

// Per-issue live agent status pill in the issue detail header.
//
// Reads the same per-issue task list as the right-panel Execution log
// (`issueKeys.tasks(issueId)`), so the header and the log always agree.
//
// Collapsed pill (right-anchored, fixed max width so step updates never shift
// the breadcrumb or neighboring header buttons):
//   - single running run → avatar + live step ticker + compact clock + spinner ring
//   - queued / waiting   → half-opacity avatar + "{name} is queued" + static clock icon
//   - multi-agent/squad  → avatar stack + "{squad} is working" / "N active agents" + spinner ring
//   - just completed     → transient 4s green check ("{name} finished"), clickable to jump
//
// Expanded panel (hover or click, right-aligned):
//   - single run         → recent 3 real steps + Jump / Full log / Stop (with confirm)
//   - multi-agent/squad  → grouped by squad/agent, each running row showing its live current step

export const COMPLETED_LINGER_MS = 4000;

interface IssueAgentHeaderChipProps {
  issueId: string;
  onJumpToRun?: (taskId: string) => void;
  /** Squad handoff round of the agent the issue was last handed to. */
  handoffRound?: { agentId: string; round: number } | null;
}

/** Crisp indeterminate ring rendered inside `Spinner`'s compositor-rotated wrapper. */
function RingArcIcon({ className }: { className?: string }) {
  const r = 5.5;
  const c = 2 * Math.PI * r;
  return (
    <svg className={className} viewBox="0 0 16 16" aria-hidden="true">
      <circle
        cx="8"
        cy="8"
        r={r}
        fill="none"
        stroke="currentColor"
        strokeOpacity="0.2"
        strokeWidth="1.8"
      />
      <circle
        cx="8"
        cy="8"
        r={r}
        fill="none"
        stroke="currentColor"
        strokeWidth="1.8"
        strokeLinecap="round"
        strokeDasharray={`${0.32 * c} ${c}`}
        transform="rotate(-90 8 8)"
      />
    </svg>
  );
}

function StatusGlyph({ mode }: { mode: "working" | "queued" | "done" }) {
  if (mode === "queued") {
    return <Clock3 aria-hidden="true" className="size-3.5 shrink-0 text-warning" />;
  }
  if (mode === "done") {
    return (
      <svg
        className="size-4 shrink-0 text-success"
        viewBox="0 0 16 16"
        aria-hidden="true"
      >
        <circle cx="8" cy="8" r="7.5" fill="currentColor" fillOpacity="0.16" />
        <path
          d="M5 8.3l2 2 4-4.4"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.6"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </svg>
    );
  }
  return (
    <Spinner
      icon={RingArcIcon}
      aria-hidden="true"
      role={undefined}
      aria-label={undefined}
      className="size-4 text-brand [animation-duration:900ms]"
    />
  );
}

function StepKindIcon({ kind, className }: { kind: HeaderStepKind; className?: string }) {
  switch (kind) {
    case "think":
      return <Brain aria-hidden="true" className={className} />;
    case "search":
      return <Search aria-hidden="true" className={className} />;
    case "read":
      return <FileText aria-hidden="true" className={className} />;
    case "edit":
      return <Pencil aria-hidden="true" className={className} />;
    case "run":
      return <Terminal aria-hidden="true" className={className} />;
    case "write":
      return <MessageSquare aria-hidden="true" className={className} />;
    case "error":
      return <AlertCircle aria-hidden="true" className={className} />;
    default:
      return <Wrench aria-hidden="true" className={className} />;
  }
}

/**
 * Remembers a task that was actively running on the current issue and briefly
 * surfaces a settled "finished" pill when it transitions to `completed` with no
 * other active work left. Resets immediately on issue change or new active work.
 */
function useTransientCompletedTask(
  issueId: string,
  tasks: readonly AgentTask[],
  running: readonly AgentTask[],
  queued: readonly AgentTask[],
): { completedTask: AgentTask | null; dismiss: () => void } {
  const [completedTask, setCompletedTask] = useState<AgentTask | null>(null);
  const trackedIssueRef = useRef(issueId);
  const runningIdsRef = useRef<Set<string>>(new Set());
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const clearTimer = () => {
    if (timerRef.current !== null) {
      clearTimeout(timerRef.current);
      timerRef.current = null;
    }
  };

  useEffect(() => {
    if (trackedIssueRef.current !== issueId) {
      trackedIssueRef.current = issueId;
      runningIdsRef.current = new Set(running.map((task) => task.id));
      clearTimer();
      setCompletedTask(null);
      return;
    }

    if (running.length > 0 || queued.length > 0) {
      clearTimer();
      setCompletedTask(null);
      runningIdsRef.current = new Set(running.map((task) => task.id));
      return;
    }

    if (runningIdsRef.current.size > 0) {
      const justFinished = tasks.find(
        (task) => task.status === "completed" && runningIdsRef.current.has(task.id),
      );
      runningIdsRef.current = new Set();
      if (justFinished) {
        clearTimer();
        setCompletedTask(justFinished);
        timerRef.current = setTimeout(() => {
          timerRef.current = null;
          setCompletedTask(null);
        }, COMPLETED_LINGER_MS);
      }
    }
  }, [issueId, tasks, running, queued]);

  useEffect(() => clearTimer, []);

  return {
    completedTask: trackedIssueRef.current === issueId ? completedTask : null,
    dismiss: () => {
      clearTimer();
      setCompletedTask(null);
    },
  };
}

/** Ticks every second while `active` so running clocks advance smoothly. */
function useLiveNow(active: boolean): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return;
    setNow(Date.now());
    const id = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(id);
  }, [active]);
  return now;
}

/** Subscribes to live task messages and derives compact steps for header UI. */
function useTaskHeaderSteps(task: AgentTask | null, enabled: boolean) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const isLive = task?.status === "running";
  const active = Boolean(task) && enabled;
  const { data: messages } = useTaskMessages(task?.id ?? "", Boolean(isLive), active);
  const items = useMemo(() => buildTimeline(messages ?? []), [messages]);
  const formatText = useTraceIssueLabels(wsId, task?.issue_id ?? "", items, active);

  const thinkingLabel = t(($) => $.inline_run.thinking);
  const errorLabel = t(($) => $.inline_run.error);

  return useMemo(
    () =>
      deriveHeaderLiveSteps(messages, {
        thinking: thinkingLabel,
        error: errorLabel,
        formatText,
      }),
    [messages, thinkingLabel, errorLabel, formatText],
  );
}

export const IssueAgentHeaderChip = memo(function IssueAgentHeaderChip({
  issueId,
  onJumpToRun,
  handoffRound,
}: IssueAgentHeaderChipProps) {
  const { t } = useT("issues");
  // Same query options as ExecutionLogSection so both observe one cache entry.
  const { data: tasks = [] } = useQuery(issueTasksOptions(issueId));

  const { running, queued } = useMemo(() => {
    const running: AgentTask[] = [];
    const queued: AgentTask[] = [];
    for (const task of tasks.toSorted(compareActiveIssueTasks)) {
      if (task.status === "running") running.push(task);
      else if (
        task.status === "queued" ||
        task.status === "dispatched" ||
        // Daemon-parked on a busy local_directory — still active, waiting on a path lock.
        task.status === "waiting_local_directory"
      ) {
        queued.push(task);
      }
    }
    return { running, queued };
  }, [tasks]);

  const { completedTask, dismiss: dismissCompleted } = useTransientCompletedTask(
    issueId,
    tasks,
    running,
    queued,
  );

  // Transcript dialog and cancel confirmation live here (outside the popover)
  // so closing the popover never tears down an open modal or loses focus return.
  const [openedTranscript, setOpenedTranscript] = useState<
    { task: AgentTask; fromKeyboard: boolean } | null
  >(null);
  const openedTranscriptTask = openedTranscript
    ? tasks.find((task) => task.id === openedTranscript.task.id) ??
      openedTranscript.task
    : null;

  const [confirmCancelTask, setConfirmCancelTask] = useState<AgentTask | null>(null);
  const [cancellingIds, setCancellingIds] = useState<Set<string>>(() => new Set());

  const handleConfirmCancel = async (task: AgentTask) => {
    setCancellingIds((prev) => new Set(prev).add(task.id));
    try {
      await api.cancelTask(issueId, task.id);
    } catch (e) {
      toast.error(
        e instanceof Error ? e.message : t(($) => $.execution_log.cancel_failed),
      );
      setCancellingIds((prev) => {
        const next = new Set(prev);
        next.delete(task.id);
        return next;
      });
    }
  };

  const hasActive = running.length > 0 || queued.length > 0;
  if (!hasActive && !completedTask && !openedTranscriptTask && !confirmCancelTask) {
    return null;
  }

  return (
    <>
      {hasActive ? (
        <ActiveChip
          issueId={issueId}
          running={running}
          queued={queued}
          onJumpToRun={onJumpToRun}
          handoffRound={handoffRound}
          cancellingIds={cancellingIds}
          onRequestCancel={setConfirmCancelTask}
          onTranscriptOpenChange={(task, open, fromKeyboard) => {
            setOpenedTranscript(open ? { task, fromKeyboard } : null);
          }}
        />
      ) : completedTask ? (
        <CompletedTransientChip
          task={completedTask}
          onClick={() => {
            dismissCompleted();
            onJumpToRun?.(completedTask.id);
          }}
        />
      ) : null}

      {openedTranscriptTask ? (
        <TranscriptButton
          task={openedTranscriptTask}
          agentName=""
          isLive={openedTranscriptTask.status === "running"}
          title={t(($) => $.execution_log.transcript_tooltip)}
          renderButton={false}
          open
          finalFocus={openedTranscript?.fromKeyboard === true}
          onOpenChange={(open) => {
            if (!open) setOpenedTranscript(null);
          }}
        />
      ) : null}

      <TerminateTaskConfirmDialog
        open={confirmCancelTask !== null}
        onOpenChange={(open) => {
          if (!open) setConfirmCancelTask(null);
        }}
        showRunningNote={
          confirmCancelTask?.status === "running" ||
          confirmCancelTask?.status === "dispatched" ||
          confirmCancelTask?.status === "waiting_local_directory"
        }
        onConfirm={() => {
          if (confirmCancelTask) void handleConfirmCancel(confirmCancelTask);
        }}
      />
    </>
  );
});

function CompletedTransientChip({
  task,
  onClick,
}: {
  task: AgentTask;
  onClick: () => void;
}) {
  const { t } = useT("issues");
  const reduceMotion = useReducedMotion();
  const { getActorName, getActorInitials, getActorAvatarUrl } = useActorName();
  const name = getActorName("agent", task.agent_id);
  const label = t(($) => $.agent_live.is_finished, { name });

  return (
    <motion.button
      type="button"
      onClick={onClick}
      aria-label={label}
      data-testid="agent-completed-chip"
      initial={reduceMotion ? false : { opacity: 0, scale: 0.96 }}
      animate={{ opacity: 1, scale: 1 }}
      transition={{ duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT }}
      className="flex h-9 min-w-9 max-w-[14rem] items-center justify-center gap-1.5 rounded-md border border-success/30 bg-success/8 px-2 text-foreground outline-none transition-colors hover:bg-success/12 focus-visible:ring-2 focus-visible:ring-ring motion-reduce:transition-none md:h-7 md:min-w-0 md:justify-start md:px-2"
    >
      <ActorAvatarBase
        name={name}
        initials={getActorInitials("agent", task.agent_id)}
        avatarUrl={getActorAvatarUrl("agent", task.agent_id)}
        isAgent
        size="sm"
      />
      <span className="hidden min-w-0 truncate text-caption font-medium md:inline">
        {label}
      </span>
      <StatusGlyph mode="done" />
    </motion.button>
  );
}

interface ActiveChipProps {
  issueId: string;
  running: AgentTask[];
  queued: AgentTask[];
  onJumpToRun?: (taskId: string) => void;
  handoffRound?: { agentId: string; round: number } | null;
  cancellingIds: ReadonlySet<string>;
  onRequestCancel: (task: AgentTask) => void;
  onTranscriptOpenChange: (
    task: AgentTask,
    open: boolean,
    fromKeyboard: boolean,
  ) => void;
}

function ActiveChip({
  issueId,
  running,
  queued,
  onJumpToRun,
  handoffRound,
  cancellingIds,
  onRequestCancel,
  onTranscriptOpenChange,
}: ActiveChipProps) {
  const { t } = useT("issues");
  const reduceMotion = useReducedMotion();
  const { getActorName, hasActor } = useActorName();
  const isKnownSquad = useMemo(
    () => (hasActor ? (id: string) => hasActor("squad", id) !== false : null),
    [hasActor],
  );
  const [open, setOpen] = useState(false);

  const activeTasks = useMemo(() => [...running, ...queued], [running, queued]);
  const agentIds = useMemo(
    () => [...new Set(activeTasks.map((task) => task.agent_id))],
    [activeTasks],
  );
  const groupedActors = useMemo(
    () => groupExecutionTasksByActor(activeTasks, isKnownSquad),
    [activeTasks, isKnownSquad],
  );
  const actors = groupedActors.map(({ type, id }) => ({ type, id }));
  const anyRunning = running.length > 0;
  const isSingleActor = groupedActors.length === 1;
  const singleActor = groupedActors[0];
  const isSingleTask = activeTasks.length === 1;
  const singleTask = isSingleTask ? activeTasks[0]! : null;
  const isSingleRunning = isSingleTask && singleTask?.status === "running";

  // Live step stream only for a single running task (or when that single task is
  // dispatched and the panel is open). Multi-task rows subscribe lazily on open.
  const subscribeSingle =
    isSingleRunning || (open && singleTask !== null && singleTask.status === "dispatched");
  const singleSteps = useTaskHeaderSteps(singleTask, subscribeSingle);

  const now = useLiveNow(anyRunning);
  const singleClock = isSingleRunning
    ? formatCompactClock(
        singleTask.started_at ?? singleTask.dispatched_at ?? singleTask.created_at,
        now,
      )
    : "";

  const baseSingleLabel =
    isSingleActor && singleActor
      ? t(
          ($) => (anyRunning ? $.agent_live.is_working : $.agent_live.is_queued),
          { name: getActorName(singleActor.type, singleActor.id) },
        )
      : null;

  const round =
    isSingleActor &&
    anyRunning &&
    handoffRound &&
    agentIds.length === 1 &&
    handoffRound.agentId === agentIds[0]
      ? handoffRound.round
      : null;

  const fallbackLabel =
    baseSingleLabel !== null
      ? round !== null
        ? t(($) => $.agent_live.is_working_round, { label: baseSingleLabel, round })
        : baseSingleLabel
      : t(
          ($) =>
            anyRunning
              ? $.agent_activity.hover_header
              : $.agent_activity.hover_header_queued,
          { count: groupedActors.length },
        );

  const liveHeadline = isSingleRunning ? singleSteps.current?.label ?? null : null;
  const visibleLabel = liveHeadline ?? fallbackLabel;
  const ariaLabel = liveHeadline ? `${fallbackLabel}: ${liveHeadline}` : fallbackLabel;

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        openOnHover
        delay={150}
        closeDelay={200}
        render={
          <button
            type="button"
            aria-label={ariaLabel}
            className={cn(
              "flex h-9 min-w-9 items-center justify-center gap-1.5 rounded-md border px-2 outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring motion-reduce:transition-none md:h-7 md:min-w-0 md:justify-start md:px-2",
              isSingleRunning
                ? "md:max-w-[16rem]"
                : round !== null
                  ? "md:max-w-[15rem]"
                  : "md:max-w-[13.5rem]",
              anyRunning
                ? "border-border bg-surface text-foreground shadow-surface hover:bg-surface-hover aria-expanded:bg-surface-hover"
                : "border-border/75 bg-muted/35 text-muted-foreground hover:bg-accent/60 aria-expanded:bg-accent/60",
            )}
          />
        }
      >
        <AgentAvatarStack
          agentIds={agentIds}
          actors={actors}
          size="sm"
          max={3}
          opacity={anyRunning ? "full" : "half"}
        />
        <span className="hidden min-w-0 flex-1 overflow-hidden md:inline-flex md:items-center">
          {isSingleRunning ? (
            <AnimatePresence mode="popLayout" initial={false}>
              <motion.span
                key={visibleLabel}
                initial={reduceMotion ? false : { opacity: 0, y: 5 }}
                animate={{ opacity: 1, y: 0 }}
                exit={reduceMotion ? { opacity: 0 } : { opacity: 0, y: -5 }}
                transition={{
                  duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast,
                  ease: UI_EASE_OUT,
                }}
                className="block min-w-0 truncate text-caption font-medium text-foreground"
              >
                {visibleLabel}
              </motion.span>
            </AnimatePresence>
          ) : (
            <span
              className={cn(
                "block min-w-0 truncate text-caption",
                anyRunning ? "font-medium text-foreground" : "text-muted-foreground",
              )}
            >
              {visibleLabel}
            </span>
          )}
        </span>
        {singleClock && (
          <span
            data-testid="agent-chip-clock"
            className="hidden shrink-0 text-micro tabular-nums text-muted-foreground md:inline"
          >
            {singleClock}
          </span>
        )}
        <StatusGlyph mode={anyRunning ? "working" : "queued"} />
        <span className="sr-only" aria-live="polite">
          {liveHeadline ? ariaLabel : ""}
        </span>
      </PopoverTrigger>

      <PopoverContent
        align="end"
        keepMounted
        className="w-[min(22rem,calc(100vw-2rem))] rounded-2xl p-3.5 shadow-floating"
      >
        {isSingleTask && singleTask ? (
          <SingleRunPanel
            issueId={issueId}
            task={singleTask}
            actor={singleActor}
            round={round}
            clock={singleClock}
            recentSteps={singleSteps.recent}
            cancelling={cancellingIds.has(singleTask.id)}
            onJump={
              onJumpToRun
                ? () => {
                    setOpen(false);
                    onJumpToRun(singleTask.id);
                  }
                : undefined
            }
            onOpenTranscript={(fromKeyboard) => {
              if (!fromKeyboard) setOpen(false);
              onTranscriptOpenChange(singleTask, true, fromKeyboard);
            }}
            onRequestCancel={() => onRequestCancel(singleTask)}
          />
        ) : (
          <MultiRunPanel
            issueId={issueId}
            open={open}
            running={running}
            queued={queued}
            groupedActors={groupedActors}
            round={round}
            now={now}
            cancellingIds={cancellingIds}
            onJump={
              onJumpToRun
                ? (taskId) => {
                    setOpen(false);
                    onJumpToRun(taskId);
                  }
                : undefined
            }
            onOpenTranscript={(task, fromKeyboard) => {
              if (!fromKeyboard) setOpen(false);
              onTranscriptOpenChange(task, true, fromKeyboard);
            }}
            onRequestCancel={onRequestCancel}
          />
        )}
      </PopoverContent>
    </Popover>
  );
}

/* ─── Single-run expanded panel ───────────────────────────────────────────── */

function SingleRunPanel({
  issueId,
  task,
  actor,
  round,
  clock,
  recentSteps,
  cancelling,
  onJump,
  onOpenTranscript,
  onRequestCancel,
}: {
  issueId: string;
  task: AgentTask;
  actor: GroupedExecutionActor | undefined;
  round: number | null;
  clock: string;
  recentSteps: readonly HeaderLiveStep[];
  cancelling: boolean;
  onJump?: () => void;
  onOpenTranscript: (fromKeyboard: boolean) => void;
  onRequestCancel: () => void;
}) {
  const { t } = useT("issues");
  const { getActorName, getActorInitials, getActorAvatarUrl } = useActorName();
  const statusLabel = useStatusLabel(task.status);
  const triggerText = useTriggerText(task);
  const isRunning = task.status === "running";
  const isQueued = task.status === "queued";
  const showTranscript =
    task.status !== "queued" && task.status !== "waiting_local_directory";

  const actorType = actor?.type === "squad" ? "squad" : "agent";
  const actorId = actor?.type === "squad" ? actor.id : task.agent_id;
  const agentName = getActorName("agent", task.agent_id);
  const squadName = actorType === "squad" ? getActorName("squad", actorId) : null;

  return (
    <div className="flex flex-col" data-testid="single-run-island-panel">
      {/* Header */}
      <div className="flex items-center gap-2">
        <ActorAvatarBase
          name={agentName}
          initials={getActorInitials("agent", task.agent_id)}
          avatarUrl={getActorAvatarUrl("agent", task.agent_id)}
          isAgent
          size="sm"
          className={isRunning ? undefined : "opacity-60"}
        />
        <span className="min-w-0 truncate text-label font-medium text-foreground">
          {agentName}
        </span>
        <span className="shrink-0 text-caption text-muted-foreground">
          {squadName ? `${squadName} · ${statusLabel}` : statusLabel}
        </span>
        {round !== null && (
          <span className="shrink-0 text-micro text-muted-foreground">
            · {t(($) => $.agent_live.round_badge, { round })}
          </span>
        )}
        <span className="ml-auto shrink-0 text-caption tabular-nums text-muted-foreground">
          {clock}
        </span>
        <StatusGlyph mode={isRunning ? "working" : "queued"} />
      </div>

      {/* Body: recent 3 real steps for running tasks, or wait context for queued/parked */}
      <div className="mt-3 border-t border-border/60 pt-2.5">
        {isRunning ? (
          recentSteps.length > 0 ? (
            <ol className="space-y-1" data-testid="island-steps-list">
              {recentSteps.map((step, index) => {
                const isActive = index === recentSteps.length - 1;
                const detail = isActive
                  ? step.detail ?? t(($) => $.agent_live.live_step)
                  : step.detail;
                return (
                  <li
                    key={step.id}
                    data-active-step={isActive ? "true" : undefined}
                    className={cn(
                      "flex h-7 items-center gap-2 rounded-md px-1.5 text-caption",
                      isActive
                        ? "bg-muted/45 font-medium text-foreground"
                        : "text-muted-foreground",
                    )}
                  >
                    {isActive ? (
                      <StepKindIcon
                        kind={step.kind}
                        className={cn(
                          "size-3.5 shrink-0",
                          step.kind === "error" ? "text-destructive" : "text-brand",
                        )}
                      />
                    ) : (
                      <Check
                        aria-hidden="true"
                        className="size-3.5 shrink-0 text-faint-foreground"
                      />
                    )}
                    <span className="min-w-0 flex-1 truncate" title={step.label}>
                      {step.label}
                    </span>
                    {detail && (
                      <span className="shrink-0 text-micro tabular-nums text-muted-foreground">
                        {detail}
                      </span>
                    )}
                  </li>
                );
              })}
            </ol>
          ) : (
            <div className="flex h-7 items-center gap-2 rounded-md px-1.5 text-caption text-muted-foreground">
              <StatusGlyph mode="working" />
              <span className="min-w-0 flex-1 truncate">
                {t(($) => $.inline_run.waiting_response)}
              </span>
            </div>
          )
        ) : (
          <div className="space-y-1 px-1 text-caption">
            <p className="truncate font-medium text-foreground">{triggerText}</p>
            <p className="text-micro text-muted-foreground">
              {task.status === "waiting_local_directory"
                ? t(($) => $.inline_run.waiting_directory)
                : task.status === "dispatched"
                  ? t(($) => $.inline_run.starting)
                  : t(($) => $.inline_run.queued)}
            </p>
          </div>
        )}
      </div>

      {/* Footer actions — real Multica capabilities only (no fake Pause) */}
      <div className="mt-3 flex items-center gap-1.5 border-t border-border/60 pt-2.5">
        {onJump && (
          <button
            type="button"
            onClick={onJump}
            className="inline-flex h-7 min-w-0 flex-1 items-center justify-center gap-1.5 rounded-lg bg-muted/70 px-2 text-caption font-medium text-foreground outline-none transition-colors hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring motion-reduce:transition-none"
          >
            <CornerDownRight aria-hidden="true" className="size-3 shrink-0 text-muted-foreground" />
            <span className="truncate">{t(($) => $.agent_live.jump_to_thread)}</span>
          </button>
        )}
        {showTranscript && (
          <button
            type="button"
            aria-label={t(($) => $.execution_log.transcript_tooltip)}
            onClick={(event) => {
              event.preventDefault();
              event.stopPropagation();
              onOpenTranscript(event.detail === 0);
            }}
            className="inline-flex h-7 min-w-0 flex-1 items-center justify-center gap-1.5 rounded-lg bg-muted/70 px-2 text-caption font-medium text-foreground outline-none transition-colors hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring motion-reduce:transition-none"
          >
            <ScrollText aria-hidden="true" className="size-3 shrink-0 text-muted-foreground" />
            <span className="truncate">{t(($) => $.agent_live.full_log_short)}</span>
          </button>
        )}
        {isQueued && (
          <SwitchQueuedAgentPicker task={task} issueId={issueId} variant="button" />
        )}
        <button
          type="button"
          disabled={cancelling}
          onClick={onRequestCancel}
          className="inline-flex h-7 shrink-0 items-center justify-center gap-1.5 rounded-lg bg-destructive/10 px-2.5 text-caption font-medium text-destructive outline-none transition-colors hover:bg-destructive/15 focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50 motion-reduce:transition-none"
        >
          {cancelling ? (
            <Loader2 aria-hidden="true" className="size-3 animate-spin motion-reduce:animate-none" />
          ) : (
            <Square aria-hidden="true" className="size-2.5 fill-current" />
          )}
          <span>{t(($) => $.inline_run.stop)}</span>
        </button>
      </div>
    </div>
  );
}

/* ─── Multi-agent / Squad expanded panel ──────────────────────────────────── */

function MultiRunPanel({
  issueId,
  open,
  running,
  queued,
  groupedActors,
  round,
  now,
  cancellingIds,
  onJump,
  onOpenTranscript,
  onRequestCancel,
}: {
  issueId: string;
  open: boolean;
  running: readonly AgentTask[];
  queued: readonly AgentTask[];
  groupedActors: readonly GroupedExecutionActor[];
  round: number | null;
  now: number;
  cancellingIds: ReadonlySet<string>;
  onJump?: (taskId: string) => void;
  onOpenTranscript: (task: AgentTask, fromKeyboard: boolean) => void;
  onRequestCancel: (task: AgentTask) => void;
}) {
  const { t } = useT("issues");
  const { getActorName, getActorInitials, getActorAvatarUrl } = useActorName();
  const anyRunning = running.length > 0;
  const hasSquadGroup = groupedActors.some((group) => group.type === "squad");

  const headerText =
    running.length > 0 && queued.length > 0
      ? t(($) => $.agent_live.running_and_queued, {
          running: running.length,
          queued: queued.length,
        })
      : hasSquadGroup
        ? t(($) => $.agent_activity.hover_header_tasks, {
            count: running.length + queued.length,
          })
        : t(
            ($) =>
              anyRunning
                ? $.agent_activity.hover_header
                : $.agent_activity.hover_header_queued,
            { count: groupedActors.length },
          );

  const renderRow = (task: AgentTask) => (
    <MultiRunRow
      key={task.id}
      issueId={issueId}
      task={task}
      open={open}
      now={now}
      cancelling={cancellingIds.has(task.id)}
      onJump={onJump ? () => onJump(task.id) : undefined}
      onOpenTranscript={(fromKeyboard) => onOpenTranscript(task, fromKeyboard)}
      onRequestCancel={() => onRequestCancel(task)}
    />
  );

  return (
    <div className="flex flex-col" data-testid="multi-run-island-panel">
      <div className="flex items-center justify-between gap-2">
        <span className="truncate text-caption font-medium text-muted-foreground">
          {headerText}
        </span>
        <StatusGlyph mode={anyRunning ? "working" : "queued"} />
      </div>

      <div className="mt-2.5 flex max-h-72 flex-col gap-2 overflow-y-auto overscroll-contain">
        {groupedActors.map((group) =>
          group.type === "squad" ? (
            <div
              key={`squad:${group.id}`}
              className="overflow-hidden rounded-xl border border-border/80 bg-surface"
            >
              <div className="flex items-center gap-2 border-b border-border/60 bg-muted/35 px-2.5 py-1.5">
                <ActorAvatarBase
                  name={getActorName("squad", group.id)}
                  initials={getActorInitials("squad", group.id)}
                  avatarUrl={getActorAvatarUrl("squad", group.id)}
                  isSquad
                  size="xs"
                />
                <span className="min-w-0 flex-1 truncate text-caption font-medium text-foreground">
                  {getActorName("squad", group.id)}
                </span>
                <span className="shrink-0 text-micro tabular-nums text-muted-foreground">
                  {round !== null
                    ? t(($) => $.agent_live.round_badge, { round })
                    : t(($) => $.agent_activity.tasks_count, {
                        count: group.tasks.length,
                      })}
                </span>
              </div>
              <div className="divide-y divide-border/50">
                {group.tasks.map(renderRow)}
              </div>
            </div>
          ) : (
            <div
              key={`agent:${group.id}`}
              className="divide-y divide-border/50 rounded-xl border border-border/70 bg-surface/60"
            >
              {group.tasks.map(renderRow)}
            </div>
          ),
        )}
      </div>
    </div>
  );
}

function MultiRunRow({
  issueId,
  task,
  open,
  now,
  cancelling,
  onJump,
  onOpenTranscript,
  onRequestCancel,
}: {
  issueId: string;
  task: AgentTask;
  open: boolean;
  now: number;
  cancelling: boolean;
  onJump?: () => void;
  onOpenTranscript: (fromKeyboard: boolean) => void;
  onRequestCancel: () => void;
}) {
  const { t } = useT("issues");
  const { getActorName, getActorInitials, getActorAvatarUrl } = useActorName();
  const isRunning = task.status === "running";
  const isQueued = task.status === "queued";
  const showTranscript =
    task.status !== "queued" && task.status !== "waiting_local_directory";
  const name = getActorName("agent", task.agent_id);
  const statusLabel = useStatusLabel(task.status);
  const triggerText = useTriggerText(task);

  // Lazy-subscribe only while the popover is actually open and the task is running.
  const steps = useTaskHeaderSteps(task, open && isRunning);
  const clock = isRunning
    ? formatCompactClock(
        task.started_at ?? task.dispatched_at ?? task.created_at,
        now,
      )
    : "";

  const subtitle = isRunning
    ? steps.current?.label ?? triggerText
    : task.status === "waiting_local_directory"
      ? t(($) => $.inline_run.waiting_directory)
      : triggerText;

  return (
    <div
      data-testid="active-task-row"
      data-task-id={task.id}
      className="flex items-center gap-2 px-2.5 py-2 text-caption"
    >
      <ActorAvatarBase
        name={name}
        initials={getActorInitials("agent", task.agent_id)}
        avatarUrl={getActorAvatarUrl("agent", task.agent_id)}
        isAgent
        size="sm"
        className={isRunning ? undefined : "opacity-55"}
      />
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-1.5">
          <span className="truncate font-medium text-foreground">{name}</span>
          {isRunning ? (
            <span className="shrink-0 text-micro tabular-nums text-brand">
              {clock}
            </span>
          ) : (
            <span className="shrink-0 text-micro text-warning">
              {statusLabel}
            </span>
          )}
        </div>
        <div className="mt-0.5 flex items-center gap-1 text-micro text-muted-foreground">
          {isRunning && steps.current ? (
            <StepKindIcon
              kind={steps.current.kind}
              className="size-3 shrink-0 text-brand"
            />
          ) : null}
          <span className="min-w-0 truncate" title={subtitle}>
            {subtitle}
          </span>
        </div>
      </div>

      <div className="flex shrink-0 items-center gap-1">
        {onJump && (
          <Tooltip>
            <TooltipTrigger
              render={
                <button
                  type="button"
                  onClick={onJump}
                  aria-label={t(($) => $.execution_log.jump_to_run)}
                  className="inline-flex size-6 items-center justify-center rounded-md bg-muted/60 text-muted-foreground outline-none transition-colors hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring motion-reduce:transition-none"
                >
                  <CornerDownRight aria-hidden="true" className="size-3" />
                </button>
              }
            />
            <TooltipContent>{t(($) => $.execution_log.jump_to_run)}</TooltipContent>
          </Tooltip>
        )}
        {showTranscript && (
          <Tooltip>
            <TooltipTrigger
              render={
                <button
                  type="button"
                  onClick={(event) => {
              event.preventDefault();
              event.stopPropagation();
              onOpenTranscript(event.detail === 0);
            }}
                  aria-label={t(($) => $.execution_log.transcript_tooltip)}
                  className="inline-flex size-6 items-center justify-center rounded-md bg-muted/60 text-muted-foreground outline-none transition-colors hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring motion-reduce:transition-none"
                >
                  <ScrollText aria-hidden="true" className="size-3" />
                </button>
              }
            />
            <TooltipContent>{t(($) => $.execution_log.transcript_tooltip)}</TooltipContent>
          </Tooltip>
        )}
        {isQueued && (
          <SwitchQueuedAgentPicker task={task} issueId={issueId} variant="icon" />
        )}
        <Tooltip>
          <TooltipTrigger
            render={
              <button
                type="button"
                disabled={cancelling}
                onClick={onRequestCancel}
                aria-label={t(($) => $.execution_log.cancel_task_aria)}
                className="inline-flex size-6 items-center justify-center rounded-md bg-destructive/10 text-destructive outline-none transition-colors hover:bg-destructive/15 focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50 motion-reduce:transition-none"
              >
                {cancelling ? (
                  <Loader2 aria-hidden="true" className="size-3 animate-spin motion-reduce:animate-none" />
                ) : (
                  <Square aria-hidden="true" className="size-2.5 fill-current" />
                )}
              </button>
            }
          />
          <TooltipContent>{t(($) => $.execution_log.cancel_task_tooltip)}</TooltipContent>
        </Tooltip>
      </div>
    </div>
  );
}

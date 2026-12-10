import { useEffect, useLayoutEffect, useRef, useState } from "react";
import {
  AlertCircle,
  AppWindow,
  CheckCircle2,
  ChevronRight,
  Download,
  Ellipsis,
  FileText,
  Hash,
  Inbox,
  MessageSquare,
  Play,
  Plus,
  RotateCw,
  ScrollText,
  Settings,
  Sparkles,
  Square,
  Workflow,
  X,
} from "@multica/ui/icons";
import { starPath } from "@multica/ui/lib/multica-brand";
import { cn } from "@multica/ui/lib/utils";
import {
  DAEMON_STATE_COLORS,
  type DaemonStatus,
} from "../../../shared/daemon-types";
import {
  MAX_TRAY_ACTIVE_TASKS,
  type TrayActiveTaskSummary,
  type TrayPopoverAction,
  type TrayPopoverState,
} from "../../../shared/daemon-tray";
import {
  formatElapsedSeconds,
  formatRelativeTime,
  getTrayPopoverCopy,
  type TrayPopoverCopy,
} from "./tray-popover-i18n";

const BRAND_STAR_PATH = starPath(14);

function resolveTaskTitle(task: TrayActiveTaskSummary, copy: TrayPopoverCopy): string {
  if (task.title) return task.title;
  switch (task.kind) {
    case "chat":
      return copy.fallbackChatTitle;
    case "doc":
      return copy.fallbackDocTitle;
    case "autopilot":
      return copy.fallbackAutopilotTitle;
    case "quick_create":
      return copy.fallbackQuickCreateTitle;
    default:
      return task.identifier || copy.fallbackAgentTitle;
  }
}

function TaskKindIcon({ kind }: { kind?: TrayActiveTaskSummary["kind"] }) {
  const cls = "size-3.5 shrink-0 text-muted-foreground";
  switch (kind) {
    case "chat":
      return <MessageSquare className={cls} aria-hidden="true" />;
    case "doc":
      return <FileText className={cls} aria-hidden="true" />;
    case "autopilot":
      return <Workflow className={cls} aria-hidden="true" />;
    case "quick_create":
      return <Sparkles className={cls} aria-hidden="true" />;
    default:
      return <Hash className={cls} aria-hidden="true" />;
  }
}

function statusSubtitle(
  status: DaemonStatus,
  activeCount: number,
  copy: TrayPopoverCopy,
): string {
  const runtimes = status.agents?.length ?? 0;
  switch (status.state) {
    case "running":
      return activeCount > 0
        ? copy.statusRunningActive(activeCount, runtimes)
        : copy.statusRunningIdle(runtimes);
    case "stopped":
      return copy.statusStopped;
    case "starting":
      return copy.statusStarting;
    case "stopping":
      return copy.statusStopping;
    case "installing_cli":
      return copy.statusInstallingCli;
    case "cli_not_found":
      return copy.statusCliNotFound;
    case "recovery_paused":
      return copy.statusRecoveryPaused;
    case "auth_expired":
      return copy.statusAuthExpired;
  }
}

export interface TrayPopoverViewProps {
  state: TrayPopoverState;
  nowMs?: number;
  onAction: (action: TrayPopoverAction) => Promise<boolean | void> | boolean | void;
  onDismiss?: () => void;
}

/**
 * Pure presentation component for the Menu Bar Popover (Option B).
 * Exported separately from `TrayPopoverApp` so tests and screenshots can render
 * any state deterministically without Electron IPC.
 */
export function TrayPopoverView({
  state,
  nowMs: controlledNowMs,
  onAction,
  onDismiss,
}: TrayPopoverViewProps) {
  const copy = getTrayPopoverCopy(state.locale);
  const [confirmStopDaemon, setConfirmStopDaemon] = useState(false);
  const [moreOpen, setMoreOpen] = useState(false);
  const [stoppingTaskIds, setStoppingTaskIds] = useState<Set<string>>(() => new Set());
  const [tickMs, setTickMs] = useState(() => controlledNowMs ?? Date.now());
  const nowMs = controlledNowMs ?? tickMs;

  const hasActiveTasks = state.status.state === "running" && state.activeCount > 0;
  const isRunning = state.status.state === "running";
  const isAuthExpired = state.status.state === "auth_expired";
  const isStoppedLike =
    state.status.state === "stopped" ||
    state.status.state === "recovery_paused" ||
    state.status.state === "cli_not_found";
  const externallyManaged = state.status.externallyManaged === true;

  // Reset confirmation and completed stopping markers when daemon status shifts.
  useEffect(() => {
    if (!hasActiveTasks) setConfirmStopDaemon(false);
  }, [hasActiveTasks]);

  useEffect(() => {
    if (stoppingTaskIds.size === 0) return;
    const liveIds = new Set(state.activeTasks.map((t) => t.taskId));
    let changed = false;
    const next = new Set<string>();
    for (const id of stoppingTaskIds) {
      if (liveIds.has(id)) next.add(id);
      else changed = true;
    }
    if (changed) setStoppingTaskIds(next);
  }, [state.activeTasks, stoppingTaskIds]);

  // Tick elapsed timers once per second only when live tasks are displayed.
  useEffect(() => {
    if (controlledNowMs !== undefined) return;
    if (!hasActiveTasks && state.recentTasks.length === 0) return;
    const timer = window.setInterval(() => setTickMs(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [controlledNowMs, hasActiveTasks, state.recentTasks.length]);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      if (moreOpen) {
        setMoreOpen(false);
      } else if (confirmStopDaemon) {
        setConfirmStopDaemon(false);
      } else {
        onDismiss?.();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [moreOpen, confirmStopDaemon, onDismiss]);

  const handleStopDaemonClick = () => {
    setMoreOpen(false);
    if (hasActiveTasks) {
      setConfirmStopDaemon((prev) => !prev);
      return;
    }
    onAction({ type: "stop-daemon" });
  };

  const clearStoppingTask = (taskId: string) => {
    setStoppingTaskIds((prev) => {
      if (!prev.has(taskId)) return prev;
      const next = new Set(prev);
      next.delete(taskId);
      return next;
    });
  };

  const handleStopTask = (task: TrayActiveTaskSummary) => {
    setStoppingTaskIds((prev) => {
      const next = new Set(prev);
      next.add(task.taskId);
      return next;
    });
    void Promise.resolve(
      onAction({
        type: "stop-task",
        taskId: task.taskId,
        workspaceSlug: task.workspaceSlug || undefined,
      }),
    )
      .then((result) => {
        if (result === false) clearStoppingTask(task.taskId);
      })
      .catch(() => {
        clearStoppingTask(task.taskId);
      });
  };

  const visibleActive = state.activeTasks.slice(0, MAX_TRAY_ACTIVE_TASKS);
  const hiddenActiveCount = Math.max(
    state.activeTasks.length - visibleActive.length,
    state.activeCount - visibleActive.length,
  );
  const visibleRecent = state.recentTasks.slice(0, 3);

  return (
    <div
      data-slot="tray-popover"
      className={cn(
        "flex w-full select-none flex-col bg-popover text-popover-foreground",
        state.isDark && "dark",
      )}
    >
      {/* Header */}
      <div className="flex items-center justify-between gap-2 border-b border-border px-3 py-2.5">
        <div className="flex min-w-0 items-center gap-2">
          <svg
            xmlns="http://www.w3.org/2000/svg"
            viewBox="0 0 100 100"
            fill="currentColor"
            className="size-4 shrink-0 text-foreground"
            aria-hidden="true"
          >
            <path d={BRAND_STAR_PATH} />
          </svg>
          <div className="min-w-0">
            <div className="truncate text-label font-semibold leading-4 tracking-[-0.01em] text-foreground">
              {state.appName}
            </div>
            <div className="mt-0.5 flex items-center gap-1.5 text-micro leading-[15px] text-muted-foreground">
              <span
                className={cn(
                  "size-1.5 shrink-0 rounded-full",
                  DAEMON_STATE_COLORS[state.status.state],
                )}
              />
              <span className="truncate">
                {statusSubtitle(state.status, state.activeCount, copy)}
              </span>
            </div>
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-0.5">
          <button
            type="button"
            title={copy.newIssueTooltip}
            aria-label={copy.newIssueTooltip}
            onClick={() => onAction({ type: "new-issue" })}
            className="inline-flex size-[26px] items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
          >
            <Plus className="size-3.5" aria-hidden="true" />
          </button>
          <button
            type="button"
            title={copy.focusAppTooltip}
            aria-label={copy.focusAppTooltip}
            onClick={() => onAction({ type: "focus-app" })}
            className="inline-flex size-[26px] items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
          >
            <AppWindow className="size-3.5" aria-hidden="true" />
          </button>
          <button
            type="button"
            title={copy.settingsTooltip}
            aria-label={copy.settingsTooltip}
            onClick={() => onAction({ type: "open-daemon-settings" })}
            className="inline-flex size-[26px] items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
          >
            <Settings className="size-3.5" aria-hidden="true" />
          </button>
        </div>
      </div>

      {/* Main Body */}
      <div className="min-h-0 max-h-[340px] overflow-y-auto">
        {isAuthExpired ? (
          <div className="m-3 rounded-lg border border-destructive/35 bg-destructive/8 p-3">
            <div className="flex items-start gap-2">
              <AlertCircle className="mt-0.5 size-4 shrink-0 text-destructive" aria-hidden="true" />
              <div className="min-w-0 flex-1">
                <div className="text-caption font-semibold text-destructive">
                  {copy.authExpiredTitle}
                </div>
                <p className="mt-0.5 text-micro leading-[15px] text-muted-foreground">
                  {copy.authExpiredDesc}
                </p>
              </div>
            </div>
            <div className="mt-2.5 flex justify-end">
              <button
                type="button"
                onClick={() => onAction({ type: "focus-app" })}
                className="inline-flex h-7 items-center rounded-md bg-primary px-2.5 text-caption font-medium text-primary-foreground transition-opacity hover:opacity-90"
              >
                {copy.signInToReconnect}
              </button>
            </div>
          </div>
        ) : isStoppedLike ? (
          <div className="m-3 rounded-lg border border-border bg-muted/40 p-3">
            <div className="text-caption font-medium text-foreground">
              {state.status.state === "recovery_paused"
                ? copy.recoveryPausedTitle
                : state.status.state === "cli_not_found"
                  ? copy.cliNotFoundTitle
                  : copy.stoppedTitle}
            </div>
            <p className="mt-0.5 text-micro leading-[15px] text-muted-foreground">
              {state.status.state === "recovery_paused"
                ? copy.recoveryPausedDesc
                : state.status.state === "cli_not_found"
                  ? copy.cliNotFoundDesc
                  : copy.stoppedDesc}
            </p>
            {!externallyManaged && (
              <div className="mt-2.5 flex justify-end">
                <button
                  type="button"
                  onClick={() => onAction({ type: "start-daemon" })}
                  className="inline-flex h-7 items-center gap-1.5 rounded-md bg-primary px-2.5 text-caption font-medium text-primary-foreground transition-opacity hover:opacity-90"
                >
                  <Play className="size-3" aria-hidden="true" />
                  <span>{copy.startDaemon}</span>
                </button>
              </div>
            )}
          </div>
        ) : hasActiveTasks ? (
          <div>
            <div className="flex items-center justify-between px-3 pt-2 pb-1 text-micro font-medium text-muted-foreground">
              <span>{copy.activeTasksHeading}</span>
              <span className="tabular-nums">{state.activeCount}</span>
            </div>
            {visibleActive.length > 0 ? (
              <div className="flex flex-col gap-0.5 px-1.5 pb-1.5">
                {visibleActive.map((task) => {
                  const isWaiting = task.phase === "waiting_local_directory";
                  const isStopping = stoppingTaskIds.has(task.taskId);
                  const startedMs = task.startedAt ? Date.parse(task.startedAt) : NaN;
                  const elapsedLabel = Number.isFinite(startedMs)
                    ? formatElapsedSeconds((nowMs - startedMs) / 1000)
                    : "";
                  const title = resolveTaskTitle(task, copy);

                  return (
                    <div
                      key={task.taskId}
                      className="group flex items-start gap-2 rounded-md px-2 py-[7px] transition-colors hover:bg-surface-hover"
                    >
                      <button
                        type="button"
                        onClick={() => onAction({ type: "open-task", task })}
                        className="flex min-w-0 flex-1 items-start gap-2 text-left"
                      >
                        <span className="mt-[2px]">
                          <TaskKindIcon kind={task.kind} />
                        </span>
                        <span className="min-w-0 flex-1">
                          <span className="flex min-w-0 items-baseline gap-1.5">
                            {task.identifier && title !== task.identifier && (
                              <span className="shrink-0 font-mono text-micro text-muted-foreground">
                                {task.identifier}
                              </span>
                            )}
                            <span className="min-w-0 flex-1 truncate text-label font-medium leading-[17px] text-foreground">
                              {title}
                            </span>
                            {elapsedLabel && (
                              <span
                                className={cn(
                                  "ml-1 shrink-0 text-micro tabular-nums text-muted-foreground",
                                  state.canStopTask && "group-hover:hidden",
                                )}
                              >
                                {elapsedLabel}
                              </span>
                            )}
                          </span>
                          <span className="mt-0.5 flex items-center gap-1.5 text-micro leading-[15px] text-muted-foreground">
                            <span
                              className={cn(
                                "size-1.5 shrink-0 rounded-full",
                                isWaiting ? "bg-warning" : "bg-success",
                              )}
                            />
                            <span className="truncate">{task.agentName}</span>
                            {task.provider && (
                              <>
                                <span className="opacity-45">·</span>
                                <span className="shrink-0">{task.provider}</span>
                              </>
                            )}
                            {isWaiting && (
                              <>
                                <span className="opacity-45">·</span>
                                <span className="shrink-0 font-medium text-warning">
                                  {copy.waitingLocalDir}
                                </span>
                              </>
                            )}
                            {!isWaiting && elapsedLabel && state.canStopTask && (
                              <span className="hidden items-center gap-1.5 group-hover:inline-flex">
                                <span className="opacity-45">·</span>
                                <span className="tabular-nums">{elapsedLabel}</span>
                              </span>
                            )}
                          </span>
                        </span>
                      </button>
                      {state.canStopTask && (
                        <button
                          type="button"
                          disabled={isStopping}
                          onClick={(e) => {
                            e.stopPropagation();
                            handleStopTask(task);
                          }}
                          className={cn(
                            "mt-1 hidden h-[22px] shrink-0 items-center gap-1 rounded-sm border border-surface-border bg-surface px-1.5 text-micro font-medium text-muted-foreground transition-colors hover:border-destructive/40 hover:text-destructive disabled:opacity-60 group-hover:inline-flex",
                            isStopping && "inline-flex",
                          )}
                        >
                          <Square className="size-2.5" aria-hidden="true" />
                          <span>{isStopping ? copy.stoppingTask : copy.stopTask}</span>
                        </button>
                      )}
                    </div>
                  );
                })}
                {hiddenActiveCount > 0 && (
                  <button
                    type="button"
                    onClick={() => onAction({ type: "focus-app" })}
                    className="rounded-md px-2 py-1.5 text-left text-caption text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
                  >
                    +{hiddenActiveCount} …
                  </button>
                )}
              </div>
            ) : (
              <div className="px-1.5 pb-1.5">
                <button
                  type="button"
                  onClick={() => onAction({ type: "focus-app" })}
                  className="w-full rounded-md px-2 py-2 text-left text-caption text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
                >
                  {copy.openToViewActive(state.activeCount)}
                </button>
              </div>
            )}
          </div>
        ) : (
          <div>
            <div className="px-3 py-2.5 text-caption text-muted-foreground">
              {isRunning ? copy.idleMessage : statusSubtitle(state.status, 0, copy)}
            </div>
            {visibleRecent.length > 0 && (
              <div className="border-t border-border">
                <div className="flex items-center justify-between px-3 pt-2 pb-1 text-micro font-medium text-muted-foreground">
                  <span>{copy.recentTasksHeading}</span>
                  <span>{copy.localBadge}</span>
                </div>
                <div className="flex flex-col gap-0.5 px-1.5 pb-1.5">
                  {visibleRecent.map((task) => {
                    const isFailed = task.phase === "failed";
                    const isCancelled = task.phase === "cancelled";
                    const rel = formatRelativeTime(task.completedAt, nowMs, copy);
                    const duration =
                      typeof task.durationMs === "number" && task.durationMs > 0
                        ? formatElapsedSeconds(task.durationMs / 1000)
                        : "";
                    const title = resolveTaskTitle(task, copy);

                    return (
                      <button
                        key={task.taskId}
                        type="button"
                        onClick={() => onAction({ type: "open-task", task })}
                        className="flex w-full items-start gap-2 rounded-md px-2 py-[7px] text-left transition-colors hover:bg-surface-hover"
                      >
                        <span className="mt-[2px] shrink-0">
                          {isFailed ? (
                            <AlertCircle className="size-3.5 text-destructive" aria-hidden="true" />
                          ) : isCancelled ? (
                            <X className="size-3.5 text-muted-foreground" aria-hidden="true" />
                          ) : (
                            <CheckCircle2 className="size-3.5 text-success" aria-hidden="true" />
                          )}
                        </span>
                        <span className="min-w-0 flex-1">
                          <span className="flex min-w-0 items-baseline gap-1.5">
                            {task.identifier && title !== task.identifier && (
                              <span className="shrink-0 font-mono text-micro text-muted-foreground">
                                {task.identifier}
                              </span>
                            )}
                            <span className="min-w-0 flex-1 truncate text-label font-medium leading-[17px] text-foreground">
                              {title}
                            </span>
                            {rel && (
                              <span className="ml-1 shrink-0 text-micro tabular-nums text-muted-foreground">
                                {rel}
                              </span>
                            )}
                          </span>
                          <span className="mt-0.5 flex items-center gap-1.5 text-micro leading-[15px] text-muted-foreground">
                            <span className="truncate">{task.agentName}</span>
                            {task.provider && (
                              <>
                                <span className="opacity-45">·</span>
                                <span className="shrink-0">{task.provider}</span>
                              </>
                            )}
                            {isFailed ? (
                              <>
                                <span className="opacity-45">·</span>
                                <span className="shrink-0 font-medium text-destructive">
                                  {copy.taskFailed}
                                </span>
                              </>
                            ) : isCancelled ? (
                              <>
                                <span className="opacity-45">·</span>
                                <span className="shrink-0">{copy.taskCancelled}</span>
                              </>
                            ) : duration ? (
                              <>
                                <span className="opacity-45">·</span>
                                <span className="shrink-0 tabular-nums">
                                  {copy.taskDuration(duration)}
                                </span>
                              </>
                            ) : null}
                          </span>
                        </span>
                      </button>
                    );
                  })}
                </div>
              </div>
            )}
          </div>
        )}
      </div>

      {/* Conditional Inbox Strip (only shown when unread > 0 and not auth-expired) */}
      {!isAuthExpired && state.unreadInboxCount > 0 && (
        <button
          type="button"
          onClick={() => onAction({ type: "open-inbox" })}
          className="flex w-full items-center justify-between border-t border-border px-3 py-2 text-caption text-foreground transition-colors hover:bg-surface-hover"
        >
          <span className="flex items-center gap-2">
            <Inbox className="size-3.5 text-muted-foreground" aria-hidden="true" />
            <span>{copy.inbox}</span>
          </span>
          <span className="flex items-center gap-1 tabular-nums text-muted-foreground">
            <span>{copy.unreadCount(state.unreadInboxCount)}</span>
            <ChevronRight className="size-3.5 text-faint-foreground" aria-hidden="true" />
          </span>
        </button>
      )}

      {/* Conditional Update Ready Strip */}
      {state.updateState.status === "downloaded" && (
        <button
          type="button"
          onClick={() => onAction({ type: "install-update" })}
          className="flex w-full items-center justify-between border-t border-border bg-brand/8 px-3 py-2 text-caption transition-colors hover:bg-brand/12"
        >
          <span className="flex items-center gap-2 text-foreground">
            <Download className="size-3.5 text-brand" aria-hidden="true" />
            <span>{copy.updateReady(state.updateState.version)}</span>
          </span>
          <span className="text-micro font-medium text-brand">
            {copy.restartToUpdate}
          </span>
        </button>
      )}

      {/* Inline Stop Confirmation Guard when active tasks are running */}
      {confirmStopDaemon && hasActiveTasks && (
        <div
          role="alert"
          className="flex flex-col gap-2 border-t border-warning/30 bg-warning/8 px-3 py-2.5"
        >
          <p className="text-caption leading-4 text-foreground">
            {copy.confirmStopDaemon(state.activeCount)}
          </p>
          <div className="flex justify-end gap-1.5">
            <button
              type="button"
              onClick={() => setConfirmStopDaemon(false)}
              className="inline-flex h-6 items-center rounded-md border border-surface-border bg-surface px-2.5 text-caption font-medium text-foreground transition-colors hover:bg-surface-hover"
            >
              {copy.cancel}
            </button>
            <button
              type="button"
              onClick={() => {
                setConfirmStopDaemon(false);
                onAction({ type: "stop-daemon" });
              }}
              className="inline-flex h-6 items-center rounded-md bg-destructive px-2.5 text-caption font-medium text-white transition-opacity hover:opacity-90"
            >
              {copy.confirmStopAction}
            </button>
          </div>
        </div>
      )}

      {/* Overflow Menu (Check for Updates / New Window / Quit) */}
      {moreOpen && (
        <div className="flex flex-col border-t border-border bg-surface p-1">
          <button
            type="button"
            onClick={() => {
              setMoreOpen(false);
              onAction({ type: "new-workspace-window" });
            }}
            className="flex items-center rounded-md px-2.5 py-1.5 text-left text-caption text-foreground transition-colors hover:bg-surface-hover"
          >
            {copy.newWorkspaceWindow}
          </button>
          <button
            type="button"
            onClick={() => {
              setMoreOpen(false);
              onAction({ type: "check-for-updates" });
            }}
            className="flex items-center rounded-md px-2.5 py-1.5 text-left text-caption text-foreground transition-colors hover:bg-surface-hover"
          >
            {copy.checkForUpdates}
          </button>
          <div className="my-0.5 h-px bg-border" />
          <button
            type="button"
            onClick={() => {
              setMoreOpen(false);
              onAction({ type: "quit" });
            }}
            className="flex items-center rounded-md px-2.5 py-1.5 text-left text-caption text-destructive transition-colors hover:bg-surface-hover"
          >
            {copy.quit(state.appName)}
          </button>
        </div>
      )}

      {/* Footer */}
      <div className="flex items-center justify-between gap-2 border-t border-border bg-muted/45 px-2.5 py-1.5 pl-3">
        <span
          className="min-w-0 truncate text-micro text-muted-foreground"
          title={state.status.deviceName || (externallyManaged ? copy.managedExternally : undefined)}
        >
          {externallyManaged
            ? copy.managedExternally
            : state.status.deviceName || "Local Daemon"}
        </span>
        <div className="flex shrink-0 items-center gap-0.5">
          <button
            type="button"
            onClick={() => onAction({ type: "open-daemon-logs" })}
            className="inline-flex h-[22px] items-center gap-1 rounded-sm px-1.5 text-micro font-medium text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
          >
            <ScrollText className="size-3" aria-hidden="true" />
            <span>{copy.logs}</span>
          </button>
          {isRunning && !externallyManaged && (
            <>
              <button
                type="button"
                onClick={() => {
                  setConfirmStopDaemon(false);
                  setMoreOpen(false);
                  onAction({ type: "restart-daemon" });
                }}
                className="inline-flex h-[22px] items-center gap-1 rounded-sm px-1.5 text-micro font-medium text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
              >
                <RotateCw className="size-3" aria-hidden="true" />
                <span>{copy.restart}</span>
              </button>
              <button
                type="button"
                onClick={handleStopDaemonClick}
                className={cn(
                  "inline-flex h-[22px] items-center gap-1 rounded-sm px-1.5 text-micro font-medium transition-colors hover:bg-surface-hover hover:text-foreground",
                  confirmStopDaemon
                    ? "bg-surface-hover text-foreground"
                    : "text-muted-foreground",
                )}
              >
                <Square className="size-3" aria-hidden="true" />
                <span>{copy.stop}</span>
              </button>
            </>
          )}
          <button
            type="button"
            title={copy.moreTooltip}
            aria-label={copy.moreTooltip}
            aria-expanded={moreOpen}
            onClick={() => {
              setConfirmStopDaemon(false);
              setMoreOpen((prev) => !prev);
            }}
            className={cn(
              "inline-flex h-[22px] w-[22px] items-center justify-center rounded-sm transition-colors hover:bg-surface-hover hover:text-foreground",
              moreOpen
                ? "bg-surface-hover text-foreground"
                : "text-muted-foreground",
            )}
          >
            <Ellipsis className="size-3.5" aria-hidden="true" />
          </button>
        </div>
      </div>
    </div>
  );
}

export function TrayPopoverApp() {
  const [state, setState] = useState<TrayPopoverState | null>(null);
  const containerRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    let mounted = true;
    void window.trayPopoverAPI?.getState().then((initial) => {
      if (mounted && initial) setState(initial);
    });
    const unsubscribe = window.trayPopoverAPI?.onStateChange((next) => {
      setState(next);
    });
    return () => {
      mounted = false;
      unsubscribe?.();
    };
  }, []);

  useLayoutEffect(() => {
    if (!state) return;
    document.documentElement.classList.toggle("dark", state.isDark);
  }, [state]);

  useLayoutEffect(() => {
    const el = containerRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const report = () => {
      const h = Math.ceil(el.getBoundingClientRect().height);
      if (h > 0) window.trayPopoverAPI?.resize(h);
    };
    report();
    const observer = new ResizeObserver(report);
    observer.observe(el);
    return () => observer.disconnect();
  }, [state]);

  if (!state) return null;

  return (
    <div ref={containerRef} className="w-full overflow-hidden">
      <TrayPopoverView
        state={state}
        onAction={(action) => window.trayPopoverAPI?.dispatch(action)}
        onDismiss={() => window.trayPopoverAPI?.hide()}
      />
    </div>
  );
}

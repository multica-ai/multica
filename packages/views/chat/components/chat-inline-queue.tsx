"use client";

import { useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import { CornerDownRight, Loader2, Pencil, Trash2 } from "@multica/ui/icons";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import type { ChatQueuedTask, ChatWakeup } from "@multica/core/types";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { useT } from "../../i18n";

export interface InlineChatQueueProps {
  tasks: ChatQueuedTask[];
  wakeups?: ChatWakeup[];
  headStatus: string | undefined;
  editingTaskId?: string | null;
  restoring?: boolean;
  sendNowDisabled?: boolean;
  onSendNow: (taskId: string) => Promise<void> | void;
  onEdit: (taskId: string) => Promise<void> | void;
  onRemove: (taskId: string) => Promise<void> | void;
  onClear: () => Promise<void> | void;
}

/**
 * Inline dashed-border queued bubbles rendered at the tail of the message
 * timeline, matching user bubble geometry and calm tucked footer actions.
 * Uses a synchronous ref lock so rapid multi-button clicks cannot fire
 * overlapping edit / steer / remove / clear mutations.
 */
const INLINE_QUEUE_COLLAPSE_LIMIT = 3;

export function InlineChatQueue({
  tasks,
  wakeups,
  headStatus,
  editingTaskId = null,
  restoring = false,
  sendNowDisabled = false,
  onSendNow,
  onEdit,
  onRemove,
  onClear,
}: InlineChatQueueProps) {
  const { t } = useT("chat");
  const reduceMotion = useReducedMotion();
  const [busyAction, setBusyAction] = useState<string | null>(null);
  const [expanded, setExpanded] = useState(false);
  const busyRef = useRef(false);

  if (tasks.length === 0) return null;

  const hasOverflow = tasks.length > INLINE_QUEUE_COLLAPSE_LIMIT;
  const editingInOverflow = Boolean(
    editingTaskId &&
      tasks
        .slice(INLINE_QUEUE_COLLAPSE_LIMIT)
        .some((task) => task.task_id === editingTaskId),
  );
  const isCollapsed = hasOverflow && !expanded && !editingInOverflow;
  const visibleTasks = isCollapsed
    ? tasks.slice(0, INLINE_QUEUE_COLLAPSE_LIMIT)
    : tasks;
  const hiddenCount = tasks.length - visibleTasks.length;

  const dispatchableHead =
    headStatus === "dispatched" ||
    headStatus === "running" ||
    headStatus === "waiting_local_directory";
  const canSendNow = !sendNowDisabled && dispatchableHead;
  const sendNowLabel = t(($) =>
    canSendNow
      ? $.queue.steer
      : sendNowDisabled
        ? $.queue.steer_no_permission
        : $.queue.steer_unavailable,
  );

  const queuedLabel = (task: ChatQueuedTask) => {
    if (task.wakeup_id) {
      const title = wakeups?.find((w) => w.id === task.wakeup_id)?.title;
      return title
        ? t(($) => $.wakeup.queue_label, { title })
        : t(($) => $.wakeup.queue_fallback);
    }
    return task.content?.trim() || t(($) => $.queue.fallback);
  };

  const run = async (key: string, action: () => Promise<void> | void) => {
    if (busyRef.current || restoring) return;
    busyRef.current = true;
    setBusyAction(key);
    try {
      await action();
    } finally {
      busyRef.current = false;
      setBusyAction((current) => (current === key ? null : current));
    }
  };

  return (
    <section
      data-slot="chat-inline-queue"
      aria-label={t(($) => $.queue.title, { count: tasks.length })}
      aria-live="polite"
      aria-busy={busyAction !== null || restoring}
      className="space-y-2.5 pt-2"
    >
      <AnimatePresence initial={false}>
        {visibleTasks.map((task, idx) => {
          const isOptimistic = task.task_id.startsWith("optimistic:");
          const isEditing = editingTaskId === task.task_id;
          const sendNowKey = `send-now:${task.task_id}`;
          const editKey = `edit:${task.task_id}`;
          const removeKey = `remove:${task.task_id}`;
          const actionsDisabled = busyAction !== null || restoring || isOptimistic;

          return (
            <motion.div
              key={task.task_id}
              data-slot="chat-queue-bubble"
              data-editing={isEditing ? "true" : undefined}
              initial={reduceMotion ? false : { opacity: 0, y: 6 }}
              animate={{
                opacity: 1,
                y: 0,
                transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
              }}
              exit={
                reduceMotion
                  ? { opacity: 0, transition: { duration: 0 } }
                  : {
                      opacity: 0,
                      y: -4,
                      transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
                    }
              }
              className="group/queue-msg flex flex-col items-end gap-1"
            >
              <div
                className={cn(
                  "max-w-[82%] rounded-2xl border border-dashed px-3.5 py-2 text-body break-words whitespace-pre-wrap transition-colors duration-150 motion-reduce:transition-none",
                  isEditing
                    ? "border-brand/55 bg-brand/5 text-foreground"
                    : "border-surface-border bg-surface/60 text-foreground",
                )}
              >
                {queuedLabel(task)}
              </div>

              <div className="flex items-center gap-1.5 pr-1 text-micro text-muted-foreground">
                <span>
                  {isEditing
                    ? t(($) => $.queue.editing_badge)
                    : tasks.length > 1
                      ? `${t(($) => $.queue.queued_badge)} · #${idx + 1}`
                      : t(($) => $.queue.queued_badge)}
                </span>
                {!isOptimistic && (
                  <div className="flex items-center gap-0.5">
                    <TooltipHint label={sendNowLabel} side="top">
                      <button
                        type="button"
                        disabled={actionsDisabled || !canSendNow}
                        aria-label={sendNowLabel}
                        onClick={() => void run(sendNowKey, () => onSendNow(task.task_id))}
                        className="inline-flex h-5 items-center gap-1 rounded-xs px-1.5 text-micro text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground disabled:pointer-events-none disabled:opacity-45"
                      >
                        {busyAction === sendNowKey ? (
                          <Loader2 className="size-3 animate-spin motion-reduce:animate-none" aria-hidden="true" />
                        ) : (
                          <CornerDownRight className="size-3" aria-hidden="true" />
                        )}
                        <span>{t(($) => $.queue.send_now_short)}</span>
                      </button>
                    </TooltipHint>
                    {!task.wakeup_id && (
                      <TooltipHint label={t(($) => $.queue.edit)} side="top">
                        <button
                          type="button"
                          disabled={actionsDisabled}
                          aria-label={t(($) => $.queue.edit)}
                          onClick={() => void run(editKey, () => onEdit(task.task_id))}
                          className="inline-flex size-5 items-center justify-center rounded-xs text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground disabled:pointer-events-none disabled:opacity-45"
                        >
                          {busyAction === editKey ? (
                            <Loader2 className="size-3 animate-spin motion-reduce:animate-none" aria-hidden="true" />
                          ) : (
                            <Pencil className="size-3" aria-hidden="true" />
                          )}
                        </button>
                      </TooltipHint>
                    )}
                    <TooltipHint label={t(($) => $.queue.remove)} side="top">
                      <button
                        type="button"
                        disabled={actionsDisabled}
                        aria-label={t(($) => $.queue.remove)}
                        onClick={() => void run(removeKey, () => onRemove(task.task_id))}
                        className="inline-flex size-5 items-center justify-center rounded-xs text-muted-foreground transition-colors hover:bg-destructive/10 hover:text-destructive disabled:pointer-events-none disabled:opacity-45"
                      >
                        {busyAction === removeKey ? (
                          <Loader2 className="size-3 animate-spin motion-reduce:animate-none" aria-hidden="true" />
                        ) : (
                          <Trash2 className="size-3" aria-hidden="true" />
                        )}
                      </button>
                    </TooltipHint>
                  </div>
                )}
              </div>
            </motion.div>
          );
        })}
      </AnimatePresence>

      {(hasOverflow || tasks.length > 1) && (
        <div className="flex items-center justify-end gap-2 pr-1">
          {hasOverflow && (
            <button
              type="button"
              data-slot="chat-queue-toggle"
              onClick={() => setExpanded((v) => !v)}
              className="rounded-xs px-1.5 py-0.5 text-micro text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
            >
              {isCollapsed
                ? t(($) => $.queue.show_more, { count: hiddenCount })
                : t(($) => $.queue.show_less)}
            </button>
          )}
          {tasks.length > 1 && (
            <button
              type="button"
              disabled={busyAction !== null || restoring}
              onClick={() => void run("clear-all", onClear)}
              className="rounded-xs px-1.5 py-0.5 text-micro text-muted-foreground transition-colors hover:bg-destructive/10 hover:text-destructive disabled:pointer-events-none disabled:opacity-45"
            >
              {t(($) => $.queue.clear)}
            </button>
          )}
        </div>
      )}
    </section>
  );
}

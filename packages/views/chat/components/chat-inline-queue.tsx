"use client";

import { useEffect, useRef, useState } from "react";
import { AnimatePresence, motion } from "motion/react";
import { ArrowDown, ArrowUp, Check, CornerDownRight, Loader2, Pencil, Trash2, X } from "@multica/ui/icons";
import { useReducedMotion } from "@multica/core/appearance";
import { isImeComposing } from "@multica/core/utils";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import type { ChatQueuedTask, ChatWakeup } from "@multica/core/types";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { useT } from "../../i18n";
import { QuotedMessageLine } from "./chat-quote";
import { sentRowId } from "./chat-view-memory";

export interface InlineChatQueueProps {
  tasks: ChatQueuedTask[];
  wakeups?: ChatWakeup[];
  headStatus: string | undefined;
  /** Queued pending head, which the server excludes from the follow-up list. */
  queuedHeadId?: string;
  editingTaskId?: string | null;
  restoring?: boolean;
  sendNowDisabled?: boolean;
  /** External request (e.g. Alt+ArrowUp) to open in-place editing on a queued task. */
  inlineEditRequest?: { taskId: string; nonce: number } | null;
  onSendNow: (taskId: string) => Promise<void> | void;
  onEdit: (taskId: string) => Promise<void> | void;
  /** Server-authoritative in-place content edit; preserves active composer draft. */
  onUpdate?: (taskId: string, content: string) => Promise<boolean> | boolean;
  /** Server-authoritative adjacent reorder (move up / move down). */
  onMove?: (taskId: string, direction: "up" | "down") => Promise<void> | void;
  onRemove: (taskId: string) => Promise<void> | void;
  onClear: () => Promise<void> | void;
}

/**
 * Inline dashed-border queued bubbles rendered at the tail of the message
 * timeline, matching user bubble geometry and calm tucked footer actions.
 * Uses a synchronous ref lock so rapid multi-button clicks cannot fire
 * overlapping edit / steer / reorder / remove / clear mutations.
 */
const INLINE_QUEUE_COLLAPSE_LIMIT = 3;

export function InlineChatQueue({
  tasks,
  wakeups,
  headStatus,
  queuedHeadId,
  editingTaskId = null,
  restoring = false,
  sendNowDisabled = false,
  inlineEditRequest = null,
  onSendNow,
  onEdit,
  onUpdate,
  onMove,
  onRemove,
  onClear,
}: InlineChatQueueProps) {
  const { t } = useT("chat");
  const reduceMotion = useReducedMotion();
  const [busyAction, setBusyAction] = useState<string | null>(null);
  const [expanded, setExpanded] = useState(false);
  const [inlineEditing, setInlineEditing] = useState<{
    taskId: string;
    draft: string;
  } | null>(null);
  const busyRef = useRef(false);
  const editTextareaRef = useRef<HTMLTextAreaElement>(null);
  const lastEditRequestNonceRef = useRef(0);

  // Drop stale inline edit state cleanly if the edited task was claimed or removed.
  const activeInlineEdit =
    inlineEditing && tasks.some((task) => task.task_id === inlineEditing.taskId)
      ? inlineEditing
      : null;

  useEffect(() => {
    if (!inlineEditRequest || !onUpdate) return;
    if (inlineEditRequest.nonce === lastEditRequestNonceRef.current) return;
    lastEditRequestNonceRef.current = inlineEditRequest.nonce;
    setInlineEditing((current) => {
      // Never reset unsaved edits or switch away from an already-open inline editor.
      if (current && tasks.some((task) => task.task_id === current.taskId)) {
        editTextareaRef.current?.focus();
        return current;
      }
      const target = tasks.find(
        (task) =>
          task.task_id === inlineEditRequest.taskId &&
          !task.wakeup_id &&
          !task.task_id.startsWith("optimistic:"),
      );
      if (!target) return current;
      return { taskId: target.task_id, draft: target.content ?? "" };
    });
  }, [inlineEditRequest, onUpdate, tasks]);

  const activeInlineEditTaskId = activeInlineEdit?.taskId ?? null;
  useEffect(() => {
    if (!activeInlineEditTaskId) return;
    const el = editTextareaRef.current;
    if (!el) return;
    el.focus();
    const len = el.value.length;
    el.setSelectionRange(len, len);
  }, [activeInlineEditTaskId]);

  if (tasks.length === 0 && !queuedHeadId) return null;

  const activeEditingId = activeInlineEdit?.taskId ?? editingTaskId;
  const hasOverflow = tasks.length > INLINE_QUEUE_COLLAPSE_LIMIT;
  const editingInOverflow = Boolean(
    activeEditingId &&
      tasks
        .slice(INLINE_QUEUE_COLLAPSE_LIMIT)
        .some((task) => task.task_id === activeEditingId),
  );
  const isCollapsed = hasOverflow && !expanded && !editingInOverflow;
  const visibleTasks = isCollapsed
    ? tasks.slice(0, INLINE_QUEUE_COLLAPSE_LIMIT)
    : tasks;
  const hiddenCount = tasks.length - visibleTasks.length;
  const persistedTaskCount = tasks.filter(
    (task) => !task.task_id.startsWith("optimistic:"),
  ).length;
  const showReorderControls = Boolean(onMove && persistedTaskCount > 1);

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

  const commitInlineEdit = async (task: ChatQueuedTask) => {
    if (!onUpdate || !activeInlineEdit || activeInlineEdit.taskId !== task.task_id) return;
    const nextContent = activeInlineEdit.draft;
    if (!nextContent.trim()) return;
    if (nextContent === (task.content ?? "")) {
      setInlineEditing(null);
      return;
    }
    await run(`save:${task.task_id}`, async () => {
      const ok = await onUpdate(task.task_id, nextContent);
      if (ok) setInlineEditing(null);
    });
  };

  return (
    <section
      data-slot="chat-inline-queue"
      aria-label={t(($) => $.queue.title, { count: tasks.length + (queuedHeadId ? 1 : 0) })}
      aria-live="polite"
      aria-busy={busyAction !== null || restoring}
      className="space-y-2.5 pt-2"
    >
      {queuedHeadId && (
        <div data-slot="chat-queued-head-actions" className="flex items-center gap-1 text-micro text-muted-foreground">
          <span>{t(($) => $.queue.queued_badge)}</span>
          {(["edit", "remove"] as const).map((action) => {
            const key = `${action}:${queuedHeadId}`;
            const label = t(($) => action === "edit" ? $.queue.edit : $.queue.remove);
            const Icon = action === "edit" ? Pencil : Trash2;
            return (
              <TooltipHint key={action} label={label} side="top">
                <button
                  type="button"
                  disabled={busyAction !== null || restoring || Boolean(activeEditingId)}
                  aria-label={label}
                  onClick={() => void run(key, () => (action === "edit" ? onEdit : onRemove)(queuedHeadId))}
                  className="inline-flex size-5 items-center justify-center rounded-xs text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground disabled:pointer-events-none disabled:opacity-45"
                >
                  {busyAction === key ? (
                    <Loader2 className="size-3 animate-spin motion-reduce:animate-none" aria-hidden="true" />
                  ) : (
                    <Icon className="size-3" aria-hidden="true" />
                  )}
                </button>
              </TooltipHint>
            );
          })}
        </div>
      )}
      <AnimatePresence initial={false}>
        {visibleTasks.map((task, idx) => {
          const isOptimistic = task.task_id.startsWith("optimistic:");
          const isInlineEditing = activeInlineEdit?.taskId === task.task_id;
          const isLegacyEditing = editingTaskId === task.task_id;
          const isEditing = isInlineEditing || isLegacyEditing;
          const sendNowKey = `send-now:${task.task_id}`;
          const moveUpKey = `move-up:${task.task_id}`;
          const moveDownKey = `move-down:${task.task_id}`;
          const editKey = `edit:${task.task_id}`;
          const saveKey = `save:${task.task_id}`;
          const removeKey = `remove:${task.task_id}`;
          const otherInlineEditing = Boolean(activeInlineEdit && !isInlineEditing);
          const actionsDisabled =
            busyAction !== null || restoring || isOptimistic || otherInlineEditing;
          const prevTask = idx > 0 ? tasks[idx - 1] : undefined;
          const nextTask = idx < tasks.length - 1 ? tasks[idx + 1] : undefined;
          const canMoveUp =
            !actionsDisabled && Boolean(prevTask && !prevTask.task_id.startsWith("optimistic:"));
          const canMoveDown =
            !actionsDisabled && Boolean(nextTask && !nextTask.task_id.startsWith("optimistic:"));

          return (
            <motion.div
              key={sentRowId(task.task_id)}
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
              {task.quoted_message && (
                <div className="flex max-w-[82%] justify-end">
                  <QuotedMessageLine quoted={task.quoted_message} />
                </div>
              )}
              {isInlineEditing ? (
                <div className="w-full max-w-[82%] rounded-2xl border border-dashed border-brand/60 bg-surface px-3 py-2 text-body text-foreground">
                  <textarea
                    ref={editTextareaRef}
                    rows={2}
                    aria-label={t(($) => $.queue.edit)}
                    value={activeInlineEdit.draft}
                    disabled={busyAction === saveKey}
                    onChange={(e) =>
                      setInlineEditing({ taskId: task.task_id, draft: e.target.value })
                    }
                    onKeyDown={(e) => {
                      if (isImeComposing(e)) return;
                      if (
                        e.altKey &&
                        !e.metaKey &&
                        !e.ctrlKey &&
                        !e.shiftKey &&
                        e.key === "ArrowUp"
                      ) {
                        e.preventDefault();
                        e.stopPropagation();
                        return;
                      }
                      if (e.key === "Escape") {
                        e.preventDefault();
                        e.stopPropagation();
                        setInlineEditing(null);
                      } else if (e.key === "Enter" && !e.shiftKey) {
                        e.preventDefault();
                        e.stopPropagation();
                        void commitInlineEdit(task);
                      }
                    }}
                    className="w-full resize-none bg-transparent text-body text-foreground outline-none placeholder:text-muted-foreground"
                  />
                </div>
              ) : (
                <div
                  className={cn(
                    "max-w-[82%] rounded-2xl border border-dashed px-4 py-2 text-body break-words whitespace-pre-wrap transition-colors duration-150 motion-reduce:transition-none",
                    isEditing
                      ? "border-brand/55 bg-brand/5 text-foreground"
                      : "border-surface-border bg-surface/60 text-foreground",
                  )}
                >
                  {queuedLabel(task)}
                </div>
              )}

              <div className="flex items-center gap-1.5 pr-1 text-micro text-muted-foreground">
                <span>
                  {isInlineEditing
                    ? t(($) => $.queue.editing_inline_badge)
                    : isLegacyEditing
                      ? t(($) => $.queue.editing_badge)
                      : tasks.length > 1
                        ? `${t(($) => $.queue.queued_badge)} · #${idx + 1}`
                        : t(($) => $.queue.queued_badge)}
                </span>
                {isInlineEditing ? (
                  <div className="flex items-center gap-1">
                    <button
                      type="button"
                      disabled={busyAction !== null}
                      onClick={() => setInlineEditing(null)}
                      className="inline-flex h-5 items-center gap-1 rounded-xs px-1.5 text-micro text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground disabled:pointer-events-none disabled:opacity-45"
                    >
                      <X className="size-3" aria-hidden="true" />
                      <span>{t(($) => $.queue.cancel_edit)}</span>
                    </button>
                    <button
                      type="button"
                      disabled={
                        busyAction !== null || activeInlineEdit.draft.trim().length === 0
                      }
                      onClick={() => void commitInlineEdit(task)}
                      className="inline-flex h-5 items-center gap-1 rounded-xs px-1.5 text-micro font-medium text-foreground transition-colors hover:bg-surface-hover disabled:pointer-events-none disabled:opacity-45"
                    >
                      {busyAction === saveKey ? (
                        <Loader2 className="size-3 animate-spin motion-reduce:animate-none" aria-hidden="true" />
                      ) : (
                        <Check className="size-3" aria-hidden="true" />
                      )}
                      <span>{t(($) => $.queue.save_edit)}</span>
                    </button>
                  </div>
                ) : !isOptimistic ? (
                  <div className="flex items-center gap-0.5">
                    {showReorderControls && (
                      <>
                        <TooltipHint label={t(($) => $.queue.move_up)} side="top">
                          <button
                            type="button"
                            disabled={!canMoveUp}
                            aria-label={t(($) => $.queue.move_up)}
                            onClick={() => void run(moveUpKey, () => onMove?.(task.task_id, "up"))}
                            className="inline-flex size-5 items-center justify-center rounded-xs text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground disabled:pointer-events-none disabled:opacity-45"
                          >
                            {busyAction === moveUpKey ? (
                              <Loader2 className="size-3 animate-spin motion-reduce:animate-none" aria-hidden="true" />
                            ) : (
                              <ArrowUp className="size-3" aria-hidden="true" />
                            )}
                          </button>
                        </TooltipHint>
                        <TooltipHint label={t(($) => $.queue.move_down)} side="top">
                          <button
                            type="button"
                            disabled={!canMoveDown}
                            aria-label={t(($) => $.queue.move_down)}
                            onClick={() => void run(moveDownKey, () => onMove?.(task.task_id, "down"))}
                            className="inline-flex size-5 items-center justify-center rounded-xs text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground disabled:pointer-events-none disabled:opacity-45"
                          >
                            {busyAction === moveDownKey ? (
                              <Loader2 className="size-3 animate-spin motion-reduce:animate-none" aria-hidden="true" />
                            ) : (
                              <ArrowDown className="size-3" aria-hidden="true" />
                            )}
                          </button>
                        </TooltipHint>
                      </>
                    )}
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
                          onClick={() => {
                            if (onUpdate) {
                              setInlineEditing({
                                taskId: task.task_id,
                                draft: task.content ?? "",
                              });
                            } else {
                              void run(editKey, () => onEdit(task.task_id));
                            }
                          }}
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
                ) : null}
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
              disabled={busyAction !== null || restoring || Boolean(activeInlineEdit)}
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

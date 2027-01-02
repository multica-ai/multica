"use client";

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentProps,
  type MutableRefObject,
  type ReactNode,
} from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Loader2, MessageSquare, X } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { cn } from "@multica/ui/lib/utils";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentMember } from "@multica/core/permissions";
import { issueCommentThreadOptions } from "@multica/core/issues/queries";
import { useCreateComment } from "@multica/core/issues/mutations";
import { useCommentDraftStore, type CommentDraftKey } from "@multica/core/issues/stores";
import { useIssueRouteRef } from "@multica/core/issues/canonical-id";
import { paths, useWorkspaceSlug } from "@multica/core/paths";
import {
  composeAnnotatedReply,
  EMPTY_REPLY_ANNOTATIONS,
  hasReplyIntent,
  MAX_REPLY_ANNOTATIONS,
  type ReplyAnnotation,
} from "@multica/core/drafts/reply-annotation";
import { contentReferencesAttachment, type AgentTask } from "@multica/core/types";
// The module, not the barrel: suites that stub the barrel still render this dialog.
import { useOptionalNavigation } from "../../navigation/context";
import { useT } from "../../i18n";
import { CommentTriggerChips } from "../../issues/components/comment-trigger-chips";
import { annotationsWithPending, type AnnotationSendControls } from "../../issues/components/annotation-composer";
import {
  commentTriggerPreviewSignature,
  useCommentTriggerPreview,
} from "../../issues/hooks/use-comment-trigger-preview";
import { useRecipientActions } from "../../issues/hooks/use-recipient-actions";
import { useStopRunsBeforeSend } from "../../issues/components/use-stop-runs-before-send";
import { useDiffLinesLabel } from "../../issues/components/diff-lines-label";

/** Where notes on a run's changed lines go: the reply draft of the run's thread. */
export interface RunAnnotationTarget {
  issueId: string;
  taskId: string;
  draftKey: CommentDraftKey;
  /** The comment the reply answers; absent for a run with no thread. */
  replyCommentId?: string;
  agentName: string;
  /** The thread's opening line, for the "Reply to … in …" label. */
  threadLabel?: string;
  /** The viewer, shown as the author of their pending notes. */
  viewerId?: string;
}

/** The run's own result comment if it posted one, otherwise the comment that triggered it. */
export function runReplyCommentId(task: Pick<AgentTask, "result" | "trigger_comment_id">): string | undefined {
  const result = task.result;
  const comment = result && typeof result === "object" ? (result as { comment?: unknown }).comment : undefined;
  if (typeof comment === "string" && comment) return comment;
  return task.trigger_comment_id || undefined;
}

function threadLabelOf(content: string): string {
  const line = content
    .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/[`*_>#~]/g, "")
    .split("\n")
    .map((part) => part.trim())
    .find(Boolean) ?? "";
  return line.length > 60 ? `${line.slice(0, 59)}…` : line;
}

/**
 * Resolves the reply draft a run's notes join, or null when the run cannot
 * take notes: no issue, a viewer who cannot comment, or a thread that could
 * not be read (fail closed — never guess a reply target).
 */
export function useRunAnnotationTarget(task: AgentTask, agentName: string, enabled: boolean): RunAnnotationTarget | null {
  const wsId = useWorkspaceId();
  const { userId, role } = useCurrentMember(wsId);
  const issueId = task.issue_id;
  const replyCommentId = runReplyCommentId(task);
  const canComment = !!userId && !!role;
  const active = enabled && canComment && !!issueId;
  const thread = useQuery({
    ...issueCommentThreadOptions(issueId, replyCommentId ?? ""),
    enabled: active && !!replyCommentId,
    staleTime: 60_000,
    retry: false,
  });
  const root = thread.data?.find((comment) => !comment.parent_id);
  return useMemo(() => {
    if (!active) return null;
    const viewerId = userId ?? undefined;
    if (!replyCommentId) {
      return { issueId, taskId: task.id, draftKey: `new:${issueId}` as const, agentName, viewerId };
    }
    if (!root) return null;
    return {
      issueId,
      taskId: task.id,
      draftKey: `reply:${issueId}:${root.id}` as const,
      replyCommentId,
      agentName,
      threadLabel: threadLabelOf(root.content),
      viewerId,
    };
  }, [active, issueId, task.id, replyCommentId, root, agentName, userId]);
}

export interface RunAnnotationsValue {
  target: RunAnnotationTarget;
  /** Every annotation in the draft, numbered together. */
  annotations: readonly ReplyAnnotation[];
  /** True once the draft holds the most annotations a reply may carry. */
  atLimit: boolean;
  /** More than one root: locations name the root too. */
  multiRoot: boolean;
  send: RunAnnotationSend;
  /** Asks a file card to scroll to and edit one of its notes. */
  editRequest: { id: string; seq: number } | null;
  requestEdit: (id: string) => void;
  /** Asks a file card to expand and return focus to one of its notes' lines. */
  focusRequest: { id: string; seq: number } | null;
  requestFocus: (id: string) => void;
  /** Registers an open inline composer so dialog-level Escape can dismiss it first. */
  registerComposerDismiss: (fn: () => void) => () => void;
  /** The note being written, so the recipient preview counts it before it is added. */
  setPendingNote: (annotation: ReplyAnnotation | null) => void;
}

const RunAnnotationsContext = createContext<RunAnnotationsValue | null>(null);

export function useRunAnnotations(): RunAnnotationsValue | null {
  return useContext(RunAnnotationsContext);
}

export interface RunAnnotationSend {
  controls: AnnotationSendControls;
  submitting: boolean;
  submit: () => Promise<void>;
}

const NEVER_STEER = () => false;

/**
 * Sends the draft as one normal issue comment through the same rules the
 * issue's reply box uses: the trigger preview decides who receives it, the
 * recipient chips decide what happens to a running agent, and only an
 * explicit "Stop and send" stops one. On success the draft's text and
 * annotations clear together; on failure the draft stays and the toast offers
 * a retry.
 */
export function useRunAnnotationSend(
  target: RunAnnotationTarget,
  onViewReply?: (commentId: string) => void,
  pending?: ReplyAnnotation | null,
): RunAnnotationSend {
  const { t } = useT("issues");
  const key = target?.draftKey ?? ("new:" as CommentDraftKey);
  const issueId = target?.issueId ?? "";
  const content = useCommentDraftStore((s) => (target ? s.drafts[key]?.content ?? "" : ""));
  const annotations = useCommentDraftStore((s) => (target ? s.getAnnotations(key) : EMPTY_REPLY_ANNOTATIONS));
  const draftTarget = useCommentDraftStore((s) => (target ? s.drafts[key]?.replyTarget?.commentId : undefined));
  const parentId = draftTarget ?? target?.replyCommentId;
  // Preview what will be sent, including a note still being written.
  const composed = useMemo(() => {
    const all = annotationsWithPending(annotations, pending ?? undefined);
    return hasReplyIntent(content, all) ? composeAnnotatedReply(content, all) : "";
  }, [content, annotations, pending]);
  const preview = useCommentTriggerPreview({ issueId, parentId, content: composed });
  const { recipients, routing, setAction, reset } = useRecipientActions({
    issueId,
    agents: preview.agents,
    allowSteer: true,
    steerByDefault: NEVER_STEER,
    resetKey: `${issueId}:${parentId ?? ""}`,
  });
  const stopRunsBeforeSend = useStopRunsBeforeSend(issueId);
  const createComment = useCreateComment(issueId);
  const [submitting, setSubmitting] = useState(false);
  const inFlight = useRef(false);
  const latest = useRef({ routing, preview, composed, parentId });
  latest.current = { routing, preview, composed, parentId };

  const submit = useCallback(async (): Promise<void> => {
    if (!target || inFlight.current) return;
    const store = useCommentDraftStore.getState();
    const entry = store.drafts[target.draftKey];
    const body = entry?.content ?? "";
    const current = store.getAnnotations(target.draftKey);
    if (!hasReplyIntent(body, current)) return;
    const message = composeAnnotatedReply(body, current);
    const { routing: route, preview: trigger, composed: shown, parentId: parent } = latest.current;
    inFlight.current = true;
    setSubmitting(true);
    // A preview still catching up with an edit must never stop a run.
    const previewMatches = trigger.isCurrent &&
      commentTriggerPreviewSignature(message) === commentTriggerPreviewSignature(shown);
    const fail = () => {
      toast.error(t(($) => $.reply.annotations.send_failed), {
        action: { label: t(($) => $.reply.annotations.retry), onClick: () => void submit() },
      });
    };
    try {
      if (!(await stopRunsBeforeSend(previewMatches ? route.restartTaskIds : []))) return;
      const attachmentIds = store.getAttachments(target.draftKey)
        .filter((attachment) => contentReferencesAttachment(body, attachment))
        .map((attachment) => attachment.id);
      await createComment.mutateAsync({
        content: message,
        parentId: parent,
        attachmentIds: attachmentIds.length ? attachmentIds : undefined,
        suppressAgentIds: route.suppressAgentIds.length ? route.suppressAgentIds : undefined,
        steerTaskIds: route.steerTaskIds.length ? route.steerTaskIds : undefined,
      }).then(
        (comment) => {
          // Only clear the entry this send consumed; an edit made meanwhile stays.
          const live = useCommentDraftStore.getState().drafts[target.draftKey];
          if (live === entry) useCommentDraftStore.getState().clearDraft(target.draftKey);
          reset();
          toast.success(t(($) => $.reply.annotations.sent, { agent: target.agentName }), onViewReply
            ? { action: { label: t(($) => $.reply.annotations.view_reply), onClick: () => onViewReply(comment.id) } }
            : undefined);
        },
        fail,
      );
    } catch {
      fail();
    } finally {
      inFlight.current = false;
      setSubmitting(false);
    }
  }, [target, t, stopRunsBeforeSend, createComment, reset, onViewReply]);

  const controls: AnnotationSendControls = {
    submit,
    submitting,
    uploading: false,
    restart: routing.restartTaskIds.length > 0,
    draftContent: content,
    annotations,
    recipients: (
      <CommentTriggerChips
        recipients={recipients}
        blocked={preview.blocked}
        hasAllMembersMention={preview.hasAllMembersMention}
        draftContent={composed}
        onActionChange={setAction}
      />
    ),
  };
  return { controls, submitting, submit };
}

/**
 * Provides the annotation context to the file panel. The send machinery
 * (trigger preview, recipients) mounts only for a run that can take notes.
 */
export function RunAnnotationsScope({
  target,
  multiRoot,
  onViewReply,
  dismissComposerRef,
  children,
}: {
  target: RunAnnotationTarget | null;
  multiRoot: boolean;
  onViewReply?: (commentId: string) => void;
  dismissComposerRef?: MutableRefObject<(() => boolean) | null>;
  children: (value: RunAnnotationsValue | null) => ReactNode;
}) {
  if (!target) return <>{children(null)}</>;
  return (
    <ActiveRunAnnotations
      target={target}
      multiRoot={multiRoot}
      onViewReply={onViewReply}
      dismissComposerRef={dismissComposerRef}
    >
      {children}
    </ActiveRunAnnotations>
  );
}

function ActiveRunAnnotations({
  target,
  multiRoot,
  onViewReply,
  dismissComposerRef,
  children,
}: {
  target: RunAnnotationTarget;
  multiRoot: boolean;
  onViewReply?: (commentId: string) => void;
  dismissComposerRef?: MutableRefObject<(() => boolean) | null>;
  children: (value: RunAnnotationsValue | null) => ReactNode;
}) {
  const value = useRunAnnotationsValue(target, multiRoot, onViewReply, dismissComposerRef);
  return <RunAnnotationsContext.Provider value={value}>{children(value)}</RunAnnotationsContext.Provider>;
}

/** Builds the context value the file panel reads. */
function useRunAnnotationsValue(
  target: RunAnnotationTarget,
  multiRoot: boolean,
  onViewReply?: (commentId: string) => void,
  dismissComposerRef?: MutableRefObject<(() => boolean) | null>,
): RunAnnotationsValue {
  const annotations = useCommentDraftStore((s) => s.getAnnotations(target.draftKey));
  const [pendingNote, setPendingNote] = useState<ReplyAnnotation | null>(null);
  const send = useRunAnnotationSend(target, onViewReply, pendingNote);
  const [editRequest, setEditRequest] = useState<{ id: string; seq: number } | null>(null);
  const requestEdit = useCallback((id: string) => setEditRequest((current) => ({ id, seq: (current?.seq ?? 0) + 1 })), []);
  const [focusRequest, setFocusRequest] = useState<{ id: string; seq: number } | null>(null);
  const requestFocus = useCallback((id: string) => setFocusRequest((current) => ({ id, seq: (current?.seq ?? 0) + 1 })), []);
  const dismissersRef = useRef(new Set<() => void>());
  const registerComposerDismiss = useCallback((fn: () => void) => {
    const set = dismissersRef.current;
    set.add(fn);
    return () => {
      set.delete(fn);
    };
  }, []);
  useEffect(() => {
    if (!dismissComposerRef) return;
    dismissComposerRef.current = () => {
      const active = [...dismissersRef.current];
      if (active.length === 0) return false;
      for (const dismiss of active) dismiss();
      return true;
    };
    return () => {
      dismissComposerRef.current = null;
    };
  }, [dismissComposerRef]);
  return useMemo(
    () => ({
      target,
      annotations,
      atLimit: annotations.length >= MAX_REPLY_ANNOTATIONS,
      multiRoot,
      send,
      editRequest,
      requestEdit,
      focusRequest,
      requestFocus,
      registerComposerDismiss,
      setPendingNote,
    }),
    [target, annotations, multiRoot, send, editRequest, requestEdit, focusRequest, requestFocus, registerComposerDismiss],
  );
}

/** Opens the reply this send posted on the issue page. */
export function useViewReply(issueId: string, onBeforeNavigate: () => void) {
  const wsId = useWorkspaceId();
  const ref = useIssueRouteRef(wsId, issueId);
  // The dialog also opens outside workspace routes (and in tests); there is
  // simply no link to follow then.
  const slug = useWorkspaceSlug();
  const navigation = useOptionalNavigation();
  return useMemo(() => slug && issueId && navigation ? (commentId: string) => {
    onBeforeNavigate();
    navigation.push(`${paths.workspace(slug).issueDetail(ref)}#comment-${commentId}`);
  } : undefined, [slug, issueId, onBeforeNavigate, navigation, ref]);
}

/**
 * The bar under the file panel while the draft holds annotations: the
 * numbered list, who the reply goes to, a way back to the issue's reply box,
 * and Send all.
 */
export function RunAnnotationBar({
  value,
  narrow,
  sourceChanged,
  onGoToReply,
}: {
  value: RunAnnotationsValue;
  narrow: boolean;
  /** Whether a diff annotation's file can no longer show its lines. */
  sourceChanged: (annotation: ReplyAnnotation) => boolean;
  onGoToReply: () => void;
}) {
  const { t } = useT("issues");
  const [open, setOpen] = useState(false);
  const skipFinalFocusRef = useRef(false);
  const linesLabel = useDiffLinesLabel();
  const { annotations, target, send } = value;
  if (annotations.length === 0) return null;
  const label = t(($) => $.reply.annotations.count, { count: annotations.length });
  const canSend = annotations.some((annotation) => annotation.note.trim());
  const handleOpenChange: NonNullable<ComponentProps<typeof Popover>["onOpenChange"]> = (nextOpen, details) => {
    if (nextOpen) {
      skipFinalFocusRef.current = false;
      setOpen(true);
      return;
    }
    if (details?.reason === "escape-key") {
      const activeEl = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      const focusedId = activeEl?.closest<HTMLElement>("[data-annotation-id]")?.dataset.annotationId;
      const diffAnnotations = annotations.filter((a) => a.diff && !sourceChanged(a));
      const focusTarget = focusedId
        ? diffAnnotations.find((a) => a.id === focusedId)
        : diffAnnotations.length === 1
          ? diffAnnotations[0]
          : undefined;
      if (focusTarget) {
        skipFinalFocusRef.current = true;
        value.requestFocus(focusTarget.id);
      }
    }
    setOpen(false);
  };
  return (
    <div
      data-testid="run-annotation-bar"
      className="flex shrink-0 flex-wrap items-center gap-x-2 gap-y-1.5 border-t bg-surface px-3 py-2 sm:flex-nowrap sm:px-4"
    >
      <Popover open={open} onOpenChange={handleOpenChange}>
        <PopoverTrigger render={<Button variant="outline" size="sm" className="shrink-0 whitespace-nowrap" />}>
          <MessageSquare />
          {label}
        </PopoverTrigger>
        <PopoverContent
          side="top"
          align="start"
          aria-label={label}
          className="w-96 max-w-[calc(100vw-16px)]"
          finalFocus={() => {
            const skip = skipFinalFocusRef.current;
            skipFinalFocusRef.current = false;
            return !skip;
          }}
        >
          <ol className="flex max-h-72 flex-col gap-1 overflow-y-auto">
            {annotations.map((annotation, index) => {
              const changed = annotation.diff ? sourceChanged(annotation) : false;
              const source = annotation.diff
                ? `${annotation.diff.path} · ${linesLabel(annotation.diff)}`
                : t(($) => $.reply.annotations.source_label, { name: annotation.sourceActorName });
              return (
                <li key={annotation.id} data-annotation-id={annotation.id} className="flex items-start gap-1">
                  <span aria-hidden className="mt-1 flex size-6 shrink-0 items-center justify-center rounded-md bg-muted text-caption tabular-nums">
                    {index + 1}
                  </span>
                  <button
                    type="button"
                    disabled={!annotation.diff || changed || send.submitting}
                    aria-label={t(($) => $.reply.annotations.edit, { number: index + 1 })}
                    className="min-w-0 flex-1 rounded-sm p-1 text-left hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring disabled:hover:bg-transparent"
                    onClick={() => {
                      skipFinalFocusRef.current = true;
                      setOpen(false);
                      value.requestEdit(annotation.id);
                    }}
                  >
                    <span className="block truncate font-mono text-micro text-muted-foreground">{source}</span>
                    <span className="block truncate font-mono text-caption text-muted-foreground">
                      {annotation.quote.split("\n")[0]}
                    </span>
                    <span className="block truncate text-caption">{annotation.note}</span>
                    {changed ? (
                      <span role="status" className="block text-micro text-muted-foreground">
                        {t(($) => $.reply.annotations.source_changed)}
                      </span>
                    ) : null}
                  </button>
                  <IconButton
                    variant="ghost"
                    size="icon-sm"
                    disabled={send.submitting}
                    label={t(($) => $.reply.annotations.remove, { number: index + 1 })}
                    onClick={() => useCommentDraftStore.getState().removeAnnotation(target.draftKey, annotation.id)}
                  >
                    <X />
                  </IconButton>
                </li>
              );
            })}
          </ol>
        </PopoverContent>
      </Popover>
      {!narrow ? (
        <span className="min-w-0 flex-1 truncate text-caption text-muted-foreground">
          {target.threadLabel
            ? t(($) => $.reply.annotations.reply_target, { agent: target.agentName, thread: target.threadLabel })
            : t(($) => $.reply.annotations.reply_target_issue, { agent: target.agentName })}
        </span>
      ) : null}
      <div className="ml-auto flex shrink-0 flex-wrap items-center justify-end gap-1.5 sm:gap-2">
        <Button
          variant="ghost"
          size="sm"
          className="shrink-0 whitespace-nowrap"
          onClick={onGoToReply}
          disabled={send.submitting}
        >
          {t(($) => $.reply.annotations.go_to_reply)}
        </Button>
        <Button
          size="sm"
          className="shrink-0 whitespace-nowrap"
          disabled={!canSend || send.submitting}
          aria-busy={send.submitting || undefined}
          onClick={() => void send.submit()}
        >
          {send.submitting ? <Loader2 className={cn("animate-spin motion-reduce:animate-none")} /> : null}
          {send.submitting ? t(($) => $.reply.annotations.sending) : t(($) => $.reply.annotations.send_all)}
        </Button>
      </div>
    </div>
  );
}

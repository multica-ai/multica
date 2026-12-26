"use client";

import { useCommentRuntimeOriginator } from "./comment-runtime-originator";
import { composeAnnotatedReply, EMPTY_REPLY_ANNOTATIONS, hasReplyIntent } from "@multica/core/drafts/reply-annotation";
import { annotationsWithPending, type AnnotationComposerSlot } from "./annotation-composer";
import { ReplyAnnotations } from "./reply-annotations";
import { useCallback, useRef, useState, useEffect, useImperativeHandle, useMemo, type Ref } from "react";
import { toast } from "sonner";
import { StorageLimitNotice } from "../../billing/storage-limit-notice";
import { ContentEditor, type ContentEditorRef, useFileDropZone, FileDropOverlay, useLazyEditor, useUploadGate, useComposerSubmit } from "../../editor";
import { SubmitButton } from "@multica/ui/components/common/submit-button";
import { Button } from "@multica/ui/components/ui/button";
import { ActorAvatar } from "../../common/actor-avatar";
import { contentReferencesAttachment, type AgentTask, type Attachment } from "@multica/core/types";
import { useShortcut } from "@multica/core/shortcuts";
import { ShortcutKeycaps } from "../../common/shortcut-keycaps";
import { useCommentDraftFlush } from "../hooks/use-comment-draft-flush";
import { useCommentDraftStore, type CommentDraftKey } from "@multica/core/issues/stores";
import { usePendingCommentsStore } from "@multica/core/issues/stores/pending-comments-store";
import { registerReplyComposerFocus } from "./composer-focus";
import { cn } from "@multica/ui/lib/utils";
import type { AvatarSize } from "@multica/ui/lib/avatar-size";
import { useT } from "../../i18n";
import {
  useComposerVoice,
  VoiceErrorRow,
  VoiceHud,
  VoiceSetupDialog,
} from "../../voice";
import { CommentTriggerChips } from "./comment-trigger-chips";
import {
  ComposerIdleTools,
  ComposerToolbar,
  ComposerTools,
  QUIET_SEND_CLASS,
  useComposerExpanded,
  useComposerFocus,
} from "./composer-frame";
import { commentTriggerPreviewSignature, useCommentTriggerPreview } from "../hooks/use-comment-trigger-preview";
import { useRecipientActions } from "../hooks/use-recipient-actions";
import { useStopRunsBeforeSend } from "./use-stop-runs-before-send";
import { useCommentUploads } from "./use-comment-uploads";
import { useIsGuest } from "@multica/core/permissions";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useQuickActionMenu } from "../hooks/use-quick-action-menu";

// Types

/** Lets the thread around the box move the caret into it, e.g. from a menu. */
interface ReplyInputHandle {
  focus: () => void;
}

interface ReplyInputProps {
  handleRef?: Ref<ReplyInputHandle>;
  issueId: string;
  parentId: string;
  placeholder?: string;
  avatarType: string;
  avatarId: string;
  /** Resolves true on success, false on failure — the reply box keeps its text
   *  (locked + spinning) until then, clearing only on success. */
  onSubmit: (
    content: string,
    attachmentIds?: string[],
    suppressAgentIds?: string[],
    steerTaskIds?: string[],
    attachments?: Attachment[],
    ...routingArgs: import("./comment-runtime-originator").CommentRoutingArgs
  ) => Promise<string | boolean>;
  /** Called after the server accepts the reply and the composer is cleared. */
  onAccepted?: (commentId: string) => void;
  /** Enable 0ms optimistic handoff to the timeline's pending reply bubble. */
  optimistic?: boolean;
  /** Called immediately when an optimistic send hands off to the timeline. */
  onOptimisticSend?: () => void;
  size?: "sm" | "default";
  /** When set, hydrates/persists the in-progress reply via the draft store.
   *  Required for replies inside virtualized timeline threads, where the
   *  enclosing CommentCard may unmount on scroll-out. */
  draftKey?: CommentDraftKey;
  targetMissing?: boolean;
  onEditAnnotation?: (id: string) => boolean;
  annotationComposer?: AnnotationComposerSlot;
  /** An open question card holds the draft's annotations. This box then sends
   *  only its own text; the quote popup can still send them as a reply. */
  annotationsHeld?: boolean;
  /** Whether a running turn takes this reply by default: true for the turn
   *  that belongs to this thread. Other recipients' turns can still be chosen. */
  steerByDefault?: (task: AgentTask) => boolean;
}

const NEVER_STEER_BY_DEFAULT = () => false;

// ReplyInput

function ReplyInput({
  handleRef,
  issueId,
  parentId,
  placeholder,
  avatarType,
  avatarId,
  onSubmit,
  onAccepted,
  optimistic = false,
  onOptimisticSend,
  size = "default",
  draftKey,
  onEditAnnotation,
  annotationComposer,
  annotationsHeld = false,
  targetMissing = false,
  steerByDefault = NEVER_STEER_BY_DEFAULT,
}: ReplyInputProps) {
  const { t } = useT("issues");
  const { t: tEditor } = useT("editor");
  const guest = useIsGuest(useCurrentWorkspace()?.id);
  const sendShortcut = useShortcut("send");
  const placeholderText = placeholder ?? t(($) => $.reply.placeholder);
  const runtimeOriginator = useCommentRuntimeOriginator(draftKey);
  const editorRef = useRef<ContentEditorRef>(null);
  const composerRef = useRef<HTMLDivElement>(null);
  // See CommentInput — replying mid-upload posts without the file.
  const uploadGate = useUploadGate(editorRef);
  // If a draft key is provided, hydrate from store on mount and subscribe to
  // external updates (e.g. restoring a failed pending reply via "Edit").
  const [initialDraft] = useState(() =>
    draftKey ? useCommentDraftStore.getState().getDraft(draftKey) : undefined,
  );
  const persistedDraft = useCommentDraftStore((store) =>
    draftKey ? store.getDraft(draftKey) : undefined,
  );
  const [content, setContent] = useState(initialDraft ?? "");
  const setDraft = useCommentDraftStore((s) => s.setDraft);
  const [isEmpty, setIsEmpty] = useState(!initialDraft?.trim());
  // The popup sends through this composer, so held annotations count while it is open.
  const withoutAnnotations = !draftKey || (annotationsHeld && !annotationComposer);
  const annotations = useCommentDraftStore((s) => withoutAnnotations ? EMPTY_REPLY_ANNOTATIONS : s.getAnnotations(draftKey));
  const previewAnnotations = useMemo(() => annotationsWithPending(annotations, annotationComposer?.pending), [annotations, annotationComposer?.pending]);
  const composedContent = useMemo(() => composeAnnotatedReply(content, previewAnnotations), [content, previewAnnotations]);
  const canSend = !targetMissing && (annotations.length && !annotationsHeld ? hasReplyIntent(content, annotations) : !isEmpty);
  // Saving the first pending annotation will fix the target before submission.
  const previewParentId = annotations.length === 0 ? annotationComposer?.pending.sourceCommentId ?? parentId : parentId;
  const previewContent = !targetMissing && (canSend || annotationComposer?.pending.note.trim()) ? composedContent : "";
  const triggerPreview = useCommentTriggerPreview({ issueId, parentId: previewParentId, content: previewContent });
  // Uploads for this reply session (MUL-5181) — owned by the coordinator. With
  // a draftKey they persist in the draft store so scroll-out/close no longer
  // drops an in-flight upload; without one (no persistence context) they fall
  // back to session-local state inside the hook.
  // `gate` widens the editor gate with coordinator-owned placeholders — see
  // CommentInput.
  const { uploads, attachments: pendingAttachments, handleUpload, removeUpload, gate, storageRefusal, dismissStorageRefusal } =
    useCommentUploads(draftKey, { issueId }, uploadGate, editorRef);
  const { recipients, routing, setAction, reset: resetRecipients } = useRecipientActions({
    issueId,
    agents: triggerPreview.agents,
    allowSteer: true,
    steerByDefault,
    resetKey: `${issueId}:${previewParentId}`,
  });
  const stopRunsBeforeSend = useStopRunsBeforeSend(issueId);
  // A pending annotation note previews recipients while the reply itself is
  // still empty, so the chip row can render under the one-line placeholder.
  // With the annotations held by a card, the popup alone shows who its send reaches.
  const showsTriggerChips = !(annotationsHeld && isEmpty) &&
    (recipients.length > 0 || triggerPreview.blocked.length > 0 || triggerPreview.hasAllMembersMention);

  // Readonly-first: static shell until intent; an unsent draft mounts the
  // real editor immediately (see CommentInput). This is also what keeps the
  // reply box working across Virtuoso scroll-out — a typed draft rehydrates
  // into a live editor when the card remounts, an untouched box folds back
  // to the shell.
  const lazy = useLazyEditor({
    initialActive:
      !!initialDraft?.trim() ||
      (draftKey ? useCommentDraftStore.getState().getUploads(draftKey).length > 0 : false),
    editorRef,
  });
  const activateRef = useRef(lazy.activate);
  activateRef.current = lazy.activate;
  useEffect(
    () => (draftKey ? registerReplyComposerFocus(draftKey, () => activateRef.current()) : undefined),
    [draftKey],
  );
  useEffect(() => {
    if (!draftKey || persistedDraft === undefined) return;
    if (persistedDraft === content) return;
    setContent(persistedDraft);
    setIsEmpty(!persistedDraft.trim());
    if (persistedDraft.trim()) lazy.activate();
    if (!editorRef.current?.hasActiveUploads?.()) {
      editorRef.current?.adoptContent?.(persistedDraft);
    }
  }, [content, draftKey, lazy, persistedDraft]);
  const quickActionMenu = useQuickActionMenu(issueId, {
    enabled: lazy.active,
    parentId: previewParentId,
    targetMissing,
    triggerPreview,
    previewContent,
  });
  useImperativeHandle(handleRef, () => ({ focus: () => lazy.activate() }), [lazy]);
  const { isDragOver, dropZoneProps } = useFileDropZone({
    onDrop: lazy.uploadOrQueue,
  });

  useCommentDraftFlush(draftKey, editorRef);

  // Await-then-render send (see CommentInput): the shared hook keeps the text,
  // locks + spins, and clears only once the server accepts it.
  // Stale-submit guard — see CommentInput.
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);
  const submittedEntryRef = useRef<unknown>(null);
  // See CommentInput: bound to the branch that actually wiped the editor, so a
  // draft the stale-submit guard kept is never disturbed.
  const editorScrubbedRef = useRef(false);
  const acceptedCommentIdRef = useRef<string | null>(null);

  const { submitting, submit } = useComposerSubmit({
    editorRef,
    uploadGate: gate,
    normalize: (raw) => {
      const current = withoutAnnotations ? EMPTY_REPLY_ANNOTATIONS : useCommentDraftStore.getState().getAnnotations(draftKey);
      return !targetMissing && hasReplyIntent(raw, current) ? composeAnnotatedReply(raw, current) : "";
    },
    // Drop the caret once the reply is posted, same as a top-level comment: a
    // focused editor swallows the page's keyboard shortcuts, so keeping it here
    // would trap the user until they click away. Bound to `editorScrubbedRef`
    // so a draft the stale-submit guard kept stays focused.
    afterAccepted: () => (editorScrubbedRef.current ? "blur" : "none"),
    onSubmit: async (content) => {
      editorScrubbedRef.current = false;
      const currentParentId = (!withoutAnnotations ? useCommentDraftStore.getState().drafts[draftKey]?.replyTarget?.commentId : undefined) ?? parentId;
      if (currentParentId !== previewParentId) {
        toast.error(t(($) => $.reply.recipients_changed));
        return false;
      }
      const { suppressAgentIds, steerTaskIds } = routing;
      // A preview still catching up with an edited @mention can name a
      // recipient this comment no longer addresses: never stop a run on it.
      const previewMatches = triggerPreview.isCurrent && commentTriggerPreviewSignature(content) === commentTriggerPreviewSignature(composedContent);
      const restartTaskIds = previewMatches ? routing.restartTaskIds : [];
      if (!(await stopRunsBeforeSend(restartTaskIds))) return false;
      if (draftKey) {
        // Flush pending debounce before snapshotting — see CommentInput.
        const pending = editorRef.current?.flushPendingUpdate?.();
        if (pending != null) setDraft(draftKey, pending);
        submittedEntryRef.current = useCommentDraftStore.getState().drafts[draftKey];
      }
      // Bind only uploads the body still references (see CommentInput):
      // deleting an inline image really unbinds it; close-surviving uploads
      // are written back into the body by the settle handler.
      const activeAttachments = pendingAttachments.filter((a) =>
        contentReferencesAttachment(content, a),
      );
      const activeIds = activeAttachments.map((a) => a.id);
      const pendingBefore = optimistic
        ? usePendingCommentsStore.getState().byIssue[issueId]?.at(-1)?.clientId
        : undefined;
      const runtimeArgs = runtimeOriginator.requestArgs(content);
      const request =
        optimistic && activeAttachments.length > 0
          ? onSubmit(
              content,
              activeIds.length > 0 ? activeIds : undefined,
              suppressAgentIds.length > 0 ? suppressAgentIds : undefined,
              steerTaskIds.length > 0 ? steerTaskIds : undefined,
              activeAttachments,
              ...runtimeArgs,
            )
          : runtimeArgs.length > 0
            ? onSubmit(
                content,
                activeIds.length > 0 ? activeIds : undefined,
                suppressAgentIds.length > 0 ? suppressAgentIds : undefined,
                steerTaskIds.length > 0 ? steerTaskIds : undefined,
                undefined,
                ...runtimeArgs,
              )
            : onSubmit(
                content,
                activeIds.length > 0 ? activeIds : undefined,
                suppressAgentIds.length > 0 ? suppressAgentIds : undefined,
                steerTaskIds.length > 0 ? steerTaskIds : undefined,
              );
      if (optimistic) {
        const pendingAfter = usePendingCommentsStore.getState().byIssue[issueId]?.at(-1)?.clientId;
        const enqueuedPending = pendingAfter !== undefined && pendingAfter !== pendingBefore;
        if (!enqueuedPending) {
          // Pre-send guards (e.g. deleted reply target, missing user) return
          // an already-resolved `false` without enqueueing a pending bubble.
          // Never clear the user's draft when nothing was enqueued.
          const STILL_PENDING = Symbol("still-pending");
          try {
            const immediate = await Promise.race([request, Promise.resolve(STILL_PENDING)]);
            if (immediate === false) return false;
          } catch {
            return false;
          }
        }
        acceptedCommentIdRef.current = null;
        void request.then((commentId) => {
          if (typeof commentId === "string" && mountedRef.current) {
            onAccepted?.(commentId);
          }
        });
        return true;
      }
      return request.then((commentId) => {
        acceptedCommentIdRef.current = typeof commentId === "string" ? commentId : null;
        return !!commentId;
      });
    },
    onAccepted: () => {
      runtimeOriginator.clear();
      // Success may only consume the entry it submitted — see CommentInput.
      if (draftKey) {
        const lateMd = editorRef.current?.flushPendingUpdate?.();
        if (lateMd != null) setDraft(draftKey, lateMd);
        const store = useCommentDraftStore.getState();
        const live = store.drafts[draftKey];
        const untouched = live === undefined || live === submittedEntryRef.current;
        if (untouched) {
          if (withoutAnnotations) {
            // The question card still holds the annotations.
            store.setDraft(draftKey, "");
            store.setAttachments(draftKey, []);
          } else store.clearDraft(draftKey);
        }
        if (!mountedRef.current || !untouched) return;
      } else {
        if (!mountedRef.current) return;
        uploads.forEach((u) => removeUpload(u.clientUploadId));
      }
      editorRef.current?.clearContent();
      setContent("");
      setIsEmpty(true);
      resetRecipients();
      editorScrubbedRef.current = true;
      if (optimistic) {
        onOptimisticSend?.();
      } else if (acceptedCommentIdRef.current) {
        onAccepted?.(acceptedCommentIdRef.current);
      }
    },
  });

  const avatarSize: AvatarSize = size === "sm" ? "sm" : "md";
  const voice = useComposerVoice({
    insert: (text) => editorRef.current?.insertText(text) ?? false,
    // A send that would restart a run stays an explicit click — see CommentInput.
    submit: routing.restartTaskIds.length === 0 ? () => void submit() : undefined,
    activate: () => lazy.activate(),
    scope: `${issueId}:${parentId}`,
  });
  const { focused, focusProps } = useComposerFocus();
  // One line at rest, like the comment box — see CommentInput.
  const expanded = useComposerExpanded(
    focused || !isEmpty || (!annotationsHeld && annotations.length > 0) || showsTriggerChips || voice.showStrip || submitting || gate.uploading,
    voice,
  );
  const voiceRootRef = voice.rootRef;
  const bindComposer = useCallback((element: HTMLDivElement | null) => {
    composerRef.current = element;
    voiceRootRef(element);
  }, [voiceRootRef]);

  return (<>
    {annotationComposer?.render({
      submit, submitting, uploading: gate.uploading, targetMissing, restart: routing.restartTaskIds.length > 0,
      draftContent: content, annotations,
      recipients: <CommentTriggerChips recipients={recipients} blocked={triggerPreview.blocked}
        hasAllMembersMention={triggerPreview.hasAllMembersMention} draftContent={composedContent} onActionChange={setAction} />,
    })}
    <div className="group/editor flex items-start gap-2">
      <ActorAvatar
        actorType={avatarType}
        actorId={avatarId}
        size={avatarSize}
        className="mt-0.5 shrink-0"
      />
      <div
        {...dropZoneProps}
        {...focusProps}
        ref={bindComposer}
        className="relative flex min-w-0 flex-1 flex-col"
        onFocusCapture={voice.onFocusCapture}
      >
        {draftKey && !annotationsHeld && annotations.length > 0 && <>
          {targetMissing && <p role="alert" className="mb-2 text-caption text-destructive">{t(($) => $.reply.annotations.target_deleted)}</p>}
          <ReplyAnnotations draftKey={draftKey} annotations={annotations}
            disabled={submitting} onEditAnnotation={onEditAnnotation} />
        </>}
        <div className="flex min-h-0 flex-1 items-center">
        {/* Lock the editor while the reply is in flight — see CommentInput. */}
        {lazy.active && (
        <div
          className={cn(
            "min-w-0 flex-1 min-h-0 overflow-y-auto",
            submitting && "pointer-events-none opacity-60",
            !lazy.ready && "hidden",
          )}
          aria-busy={submitting || undefined}
        >
          <ContentEditor
            ref={editorRef}
            {...(draftKey ? { value: persistedDraft ?? content } : { defaultValue: initialDraft })}
            onReady={lazy.onReady}
            placeholder={placeholderText}
            onUpdate={(md) => {
            runtimeOriginator.prune(md);
              setContent(md);
              setIsEmpty(!md.trim());
              // setDraft keeps any pending attachments and drops the entry only
              // when text AND attachments are both empty.
              if (draftKey) setDraft(draftKey, md);
            }}
            onSubmit={submit}
            onUploadFile={handleUpload}
            onUploadingChange={uploadGate.onUploadingChange}
            debounceMs={100}
            currentIssueId={issueId}
            enableRuntimeAgentMentions
          onMentionSelect={runtimeOriginator.select}
            attachments={pendingAttachments}
            enableSlashCommands={!guest}
            slashCommandMode="command"
            skillPickerMode="execute"
            quickActionMenu={quickActionMenu}
          />
        </div>
        )}
        {/* Static shell — clones the empty single-line reply box (see
            CommentInput for the pattern). */}
        {!lazy.ready && (
          <div
            data-testid="reply-composer-shell"
            role="button"
            tabIndex={0}
            aria-label={placeholderText}
            className="min-w-0 flex-1 cursor-text rich-text-editor text-body"
            onClick={() => lazy.activate()}
            onKeyDown={(e) => {
              if (e.key === "Enter" || e.key === " ") {
                e.preventDefault();
                lazy.activate();
              }
            }}
          >
            {/* <p> under rich-text-editor: same type metrics as the real
                editor's empty paragraph — no height jump on swap. */}
            <p className="text-muted-foreground">{placeholderText}</p>
          </div>
        )}
        {!expanded && <ComposerIdleTools className="-my-1" voice={voice} onAttach={(file) => lazy.uploadOrQueue([file])} />}
        </div>
        <VoiceHud voice={voice} />
        <VoiceSetupDialog voice={voice} />
        <VoiceErrorRow voice={voice} className="mt-1" />
        {storageRefusal && (
          <StorageLimitNotice
            refusal={storageRefusal}
            onDismiss={dismissStorageRefusal}
            onRetry={(file) => lazy.uploadOrQueue([file])}
            className="mt-1"
          />
        )}
        {expanded && <ComposerToolbar
          className="mt-1 animate-in fade-in slide-in-from-top-1 duration-150"
          voice={voice}
          hasRecipients={showsTriggerChips}
          recipients={<CommentTriggerChips
            recipients={recipients}
            blocked={triggerPreview.blocked}
            hasAllMembersMention={triggerPreview.hasAllMembersMention}
            draftContent={composedContent}
            onActionChange={setAction}
          />}
          tools={<ComposerTools voice={voice} onAttach={(file) => lazy.uploadOrQueue([file])} />}
          send={routing.restartTaskIds.length > 0 ? (
            <Button
              size="sm"
              variant="destructive"
              // eslint-disable-next-line no-restricted-syntax -- composer send button, the one round button
              className="rounded-full px-3"
              onClick={submit}
              disabled={!canSend || submitting || gate.uploading}
            >
              {t(($) => $.comment.restart_send)}
            </Button>
          ) : <SubmitButton
            className={QUIET_SEND_CLASS}
            onClick={submit}
            disabled={!canSend}
            loading={submitting}
            busy={gate.uploading}
            disabledReason={gate.uploading
              ? tEditor(($) => $.upload.in_progress)
              : !canSend && annotations.length > 0 && !targetMissing
                ? t(($) => $.reply.annotations.intent_hint)
                : undefined}
            tooltip={sendShortcut
              ? (
                <>
                  {t(($) => $.comment.send_tooltip)}
                  <ShortcutKeycaps shortcut={sendShortcut} decorative />
                </>
              )
              : t(($) => $.comment.send_tooltip)}
            ariaLabel={gate.uploading
              ? tEditor(($) => $.upload.in_progress)
              : t(($) => $.comment.send_tooltip)}
          />}
        />}
        {isDragOver && <FileDropOverlay />}
      </div>
    </div>
  </>);
}

export { ReplyInput, type ReplyInputHandle, type ReplyInputProps };

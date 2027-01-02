"use client";

import { Fragment, memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { revealElement } from "./use-run-comment-motion";
import { useCommentRuntimeOriginator } from "./comment-runtime-originator";
import { CheckCircle2, ChevronRight, ChevronUp, CornerUpLeft, ListChevronsDownUp, Copy, Link2, Loader2, MessageSquare, MessageSquarePlus, MoreHorizontal, Pencil, Pin, Plus, RotateCcw, SmilePlus, Trash2 } from "@multica/ui/icons";
import { PinToggleIcon } from "@multica/ui/components/common/toggle-icons";
import { toast } from "sonner";
import { Card } from "@multica/ui/components/ui/card";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
} from "@multica/ui/components/ui/dropdown-menu";
import { Tooltip, TooltipTrigger, TooltipContent } from "@multica/ui/components/ui/tooltip";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { ActorAvatar } from "../../common/actor-avatar";
import { shouldOpenRowMenu, useRowMenu } from "../../common/point-menu";
import { MenuActionGroups, useContextMenuScope } from "../../common/context-menu-scope";
import { dropdownPrimitives } from "../../common/menu-primitives";
import type { RowActionItem } from "../../common/row-actions-menu";
import { DeferredTooltip } from "../../common/deferred-tooltip";
import { ReactionBar } from "@multica/ui/components/common/reaction-bar";
import { QuickEmojiPicker } from "@multica/ui/components/common/quick-emoji-picker";
import { cn } from "@multica/ui/lib/utils";
import { copyText } from "@multica/ui/lib/clipboard";
import { useActorName } from "@multica/core/workspace/hooks";
import { useLocale, useTimeAgo } from "../../i18n";
import { StorageLimitNotice } from "../../billing/storage-limit-notice";
import { ContentEditor, type ContentEditorRef, useFileDropZone, FileDropOverlay, Attachment as AttachmentRenderer, AttachmentDownloadProvider, useUploadGate, useComposerSubmit } from "../../editor";
import { useCommentUploads } from "./use-comment-uploads";
import { FileUploadButton } from "@multica/ui/components/common/file-upload-button";
import { api, dispatchReasonCode, errorCode } from "@multica/core/api";
import { ReplyInput, type ReplyInputHandle } from "./reply-input";
import { VirtualThreadRow, shouldVirtualizeThreadRows } from "./virtual-thread-row";
import { CommentTriggerChips } from "./comment-trigger-chips";
import { AppCallChips } from "./app-call-chips";
import { useCommentTriggerPreview } from "../hooks/use-comment-trigger-preview";
import { useRecipientActions } from "../hooks/use-recipient-actions";
import { SteerBadge, SteerReceipts } from "./steer-receipts";
import type { AgentTask, TimelineEntry, Attachment, UpdateIssueRequest } from "@multica/core/types";
import { contentReferencesAttachment } from "@multica/core/types";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import { usePendingAnnotatedAnswerIds } from "@multica/core/issues/mutations";
import {
  partitionThreadHandoffRows,
  resolveHandoffDisplayUnits,
  type HandoffTaskRef,
  type SquadHandoffMeta,
} from "@multica/core/issues/agent-handoff-fold";
import { commentSupplementReceipts, isSupplementInFlight } from "@multica/core/issues/run-steering";
import { useConfigStore } from "@multica/core/config";
import {
  orderStandaloneAttachments,
  selectStandaloneAttachments,
  standaloneAttachmentGroup,
} from "@multica/core/attachments/image-sequence";
import {
  useCommentBodyFoldStore,
  useCommentCollapseStore,
  useCommentComposerStore,
  useCommentDraftStore,
} from "@multica/core/issues/stores";
import {
  isLocallyCommittedComment,
  stableCommentKey,
  usePendingCommentsStore,
} from "@multica/core/issues/stores/pending-comments-store";
import { isImeComposing } from "@multica/core/utils";
import { useT } from "../../i18n";
import { commentWriteErrorMessage } from "../comment-write-error";
import { CommentsFoldBar } from "./resolved-thread-bar";
import { HandoffFoldGroup } from "./handoff-fold-bar";
import { deriveThreadResolution } from "./thread-utils";
import { RevisionConflictCompare } from "./revision-conflict-compare";
import { CommentRunLogButton, InlineCommentRun, PlacedInlineCommentRun, useInlineCommentRunState, type InlineCommentRunState } from "./inline-comment-run";
import { EMPTY_COMMENT_RUNS, isRunFailureNotice, orderVisibleThreadRows, type CommentRun, type CommentRunLog, type ThreadRunSlot } from "./comment-runs";
import { descriptionPreview } from "./description-preview";
import { useCommentAnnotations } from "./use-comment-annotations";
import { anchorCommentTopOnCollapse, CollapsibleCommentBody } from "./collapsible-comment-body";
import {
  commentHighlightBlockClass,
  commentHighlightCardClass,
  commentHighlightClass,
  commentHighlightStandaloneClass,
} from "./comment-highlight";
import { useAttachmentVersions } from "./deliverables/attachment-versions";
import { VersionBadge } from "./deliverables/version-badge";
import { useRunCommentMotion } from "./use-run-comment-motion";
import { WakeupSourceChip } from "./wakeup-source-chip";
import { CommentMcpBadge } from "./comment-mcp-badge";
import { CommentBodyContent, commentVisibleText, isOpenQuestion } from "./agent-question-card";
import { QuestionAnnotationsProvider } from "./question-annotations";
import { CommentReplyActions } from "./comment-reply-actions";
import { getSecretScanningExtension } from "../../extensions";

function SecretNotice({ issueId, commentId, className }: { issueId: string; commentId: string; className: string }) {
  const Notice = getSecretScanningExtension()?.CommentNotice;
  if (!Notice) return null;
  return (
    <div className={className}>
      <Notice issueId={issueId} commentId={commentId} />
    </div>
  );
}

function SecretBadge({ issueId, commentId }: { issueId: string; commentId: string }) {
  const Badge = getSecretScanningExtension()?.CommentBadge;
  if (!Badge) return null;
  return <Badge issueId={issueId} commentId={commentId} />;
}

const commentActionClassName =
  "text-muted-foreground aria-expanded:bg-transparent aria-expanded:hover:bg-muted dark:aria-expanded:hover:bg-muted/50";

/** Container- and density-responsive horizontal padding for comment card chrome. */
const COMMENT_CARD_PX = "px-3 @[48rem]:px-[var(--comment-card-padding-x,1rem)]";
/** Root comment body indent: flush under avatar on narrow panes (<48rem) or compact density. */
const ROOT_BODY_INDENT = "pl-0 @[48rem]:pl-[var(--comment-body-indent,2rem)]";
/** Reply body horizontal inset: flush under avatar on narrow panes (<48rem) or compact density. */
const REPLY_BODY_INSET =
  "px-3 @[48rem]:pl-[calc(var(--comment-card-padding-x,1rem)+var(--comment-body-indent,2rem))] @[48rem]:pr-[var(--comment-card-padding-x,1rem)]";

const stickyHeaderFadeClass =
  "after:pointer-events-none after:absolute after:inset-x-0 after:top-full after:h-1 after:bg-[inherit] after:[mask-image:linear-gradient(to_bottom,#000,transparent)] after:[-webkit-mask-image:linear-gradient(to_bottom,#000,transparent)]";

function StickyHeaderShell({
  className,
  sticky = true,
  children,
}: {
  className?: string;
  sticky?: boolean;
  children: ReactNode;
}) {
  if (!sticky) {
    return <div className={className}>{children}</div>;
  }

  // `mb-1` reserves room for the fade's `h-1` below the header, so at rest the
  // fade covers empty space instead of the first line of the body. Callers
  // take the same 4px out of their bottom padding.
  return (
    <div
      data-comment-sticky-header=""
      className={cn(
        "sticky top-0 z-10 mb-1 bg-card",
        stickyHeaderFadeClass,
        className,
      )}
    >
      {children}
    </div>
  );
}

// Types

interface CommentCardProps {
  issueId: string;
  replyScrollParent?: HTMLElement | null;
  runs?: CommentRun[];
  earlierLogs?: ReadonlyMap<string, CommentRunLog>;
  runViewState?: InlineCommentRunState;
  enteringRunIds?: ReadonlySet<string>;
  entry: TimelineEntry;
  /**
   * Flat list of every nested reply under this thread root, in render order.
   * Computed once in `issue-detail.tsx`'s `timelineView` and stabilized so
   * the array reference only changes when *this* thread's replies change —
   * an unrelated thread receiving a new reply must NOT bust this card's
   * memo. Passing the full Map here used to do exactly that.
   */
  replies: TimelineEntry[];
  currentUserId?: string;
  /**
   * True when the current user is a workspace owner/admin and can therefore
   * delete comments authored by anyone. Editing stays with the author: an
   * edit keeps the author's name and re-runs its mentions (MUL-11708).
   * Computed once in `issue-detail.tsx` and threaded down so neither this
   * component nor `CommentRow` has to rerun the rule per row.
   */
  canModerate?: boolean;
  onReply: (
    parentId: string,
    content: string,
    attachmentIds?: string[],
    suppressAgentIds?: string[],
    steerTaskIds?: string[],
    attachments?: Attachment[],
    ...routingArgs: import("./comment-runtime-originator").CommentRoutingArgs
  ) => Promise<string | boolean>;
  onReplyAccepted?: (commentId: string, rootId?: string) => void;
  onRetryPendingComment?: (clientId: string) => void;
  onEditPendingComment?: (clientId: string) => void;
  onDiscardPendingComment?: (clientId: string) => void;
  onEdit: (
    commentId: string,
    content: string,
    attachmentIds: string[],
    suppressAgentIds: string[] | undefined,
    contentBase: string | undefined,
    ...routingArgs: import("./comment-runtime-originator").CommentRoutingArgs
  ) => Promise<void>;
  onDelete: (commentId: string) => void;
  onToggleReaction: (commentId: string, emoji: string) => void;
  onCreateSubIssue?: (commentId: string, prompt?: string) => void;
  /** Resolve/unresolve any comment in this thread (commentId = the target row). */
  onResolveToggle?: (commentId: string, resolved: boolean) => void;
  /** Update fields on the parent issue (used by built-in reply action buttons). */
  onUpdateIssue?: (
    updates: Partial<UpdateIssueRequest>,
    options?: { skipRunConfirm?: boolean },
  ) => void;
  /** Pin/unpin any comment in this thread; absent for viewers who cannot pin. */
  onPinToggle?: (commentId: string, pinned: boolean) => void;
  /** Copy a deep link (`#comment-…`) to a single comment in this thread. */
  onCopyLink?: (commentId: string) => void;
  /** Scroll to and flash a comment in this thread. */
  onJumpToComment?: (commentId: string) => void;
  /**
   * When non-null, the thread root is currently rendered as a resolved-but-
   * expanded card. Pass a "Collapse" affordance into the header so the user
   * can fold the thread back to the bar; the parent owns the session state.
   */
  onCollapseResolved?: () => void;
  /**
   * Per-session set of thread ROOT ids whose reply-resolution fold is expanded.
   * Used only when a REPLY is the resolution (root-resolution folding is handled
   * one level up in issue-detail's resolved-bar). Keyed on root id.
   */
  expandedResolvedIds?: ReadonlySet<string>;
  onResolvedExpandChange?: (rootId: string, expand: boolean) => void;
  /** Indexed `squad_handoff` activity metadata keyed by comment ID (MUL-11552). */
  handoffsByComment?: ReadonlyMap<string, SquadHandoffMeta>;
  /** Issue tasks for real routing verification when server flag is absent. */
  handoffTasks?: readonly HandoffTaskRef[];
  /** Shared handoff exempt comment IDs (e.g. draft annotations / editing). */
  handoffExemptIds?: ReadonlySet<string>;
  /** Per-session expanded agent-handoff comment IDs on this issue. */
  expandedHandoffIds?: ReadonlySet<string>;
  onHandoffExpandChange?: (commentIds: readonly string[], expand: boolean) => void;
  /** ID of the comment to highlight (flash animation). */
  highlightedCommentId?: string | null;
  /** ID of the latest comment in this issue (only passed when inside this thread). */
  latestCommentId?: string;
  /** IDs in this thread kept exempt from auto-folding for the current session after a local send. */
  preservedExemptIds?: ReadonlySet<string>;
  /** ID of the deep-link / Inbox target comment (only passed when inside this thread). */
  deepLinkTargetId?: string;
}

// Shared delete confirmation dialog

function DeleteCommentDialog({
  onClose,
  onConfirm,
  hasReplies,
}: {
  onClose: () => void;
  onConfirm: () => void;
  hasReplies?: boolean;
}) {
  const { t } = useT("issues");
  const [open, setOpen] = useState(true);
  // Only a server that declares it keeps the replies (#8296); an older one
  // deletes them with the comment, and the copy must say so.
  const keepsReplies = useConfigStore((s) => s.commentDeleteKeepRepliesSupported);
  return (
    <AlertDialog
      open={open}
      onOpenChange={setOpen}
      onOpenChangeComplete={(isOpen) => { if (!isOpen) onClose(); }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t(($) => $.comment.delete_title)}</AlertDialogTitle>
          <AlertDialogDescription>
            {!hasReplies
              ? t(($) => $.comment.delete_desc)
              : keepsReplies
                ? t(($) => $.comment.delete_desc_replies_kept)
                : t(($) => $.comment.delete_desc_with_replies)}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t(($) => $.comment.cancel_action)}</AlertDialogCancel>
          <AlertDialogAction variant="destructive" onClick={onConfirm}>
            {t(($) => $.comment.delete_action)}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

// Standalone attachment list — renders attachments not already in the markdown

export function AttachmentList({
  attachments,
  content,
  className,
  onRemove,
}: {
  attachments?: Attachment[];
  content?: string;
  className?: string;
  onRemove?: (attachmentId: string) => void;
}) {
  const versions = useAttachmentVersions();
  if (!attachments?.length) return null;
  // Skip attachments whose URL (stable or legacy) is already referenced in the
  // markdown content, and duplicates of the same file that are referenced.
  // Shared with the image-sequence builder (MUL-5752) so the cards rendered
  // here and the images the viewer pages through can't disagree — as is the
  // grouping below, so paging follows the screen (MUL-7649).
  const standalone = orderStandaloneAttachments(
    selectStandaloneAttachments(content, attachments),
  );
  if (!standalone.length) return null;

  const images = standalone.filter((a) => standaloneAttachmentGroup(a) === "image");
  const files = standalone.filter((a) => standaloneAttachmentGroup(a) === "file");
  const render = (a: Attachment) => {
    const version = versions?.get(a.id);
    return (
      <AttachmentRenderer
        key={a.id}
        attachment={{ kind: "record", attachment: a }}
        layout="card"
        badge={version ? <VersionBadge version={version} /> : undefined}
        editable={!!onRemove}
        onDelete={onRemove ? () => onRemove(a.id) : undefined}
      />
    );
  };

  // Images stack at full size so they read without opening (MUL-7736), or —
  // under the timeline's "thumbnails" image preference — sit in a row of
  // thumbnails (editor/styles/attachment.css, MUL-9037). Every other file —
  // HTML too: an uploaded file is a deliverable to open, not part of the
  // text — is a card in a grid, not a full-width row each.
  return (
    <AttachmentDownloadProvider attachments={attachments}>
      <div className={cn("flex flex-col gap-2", className)}>
        {images.length > 0 && (
          <div data-comment-image-list className="flex flex-col items-start gap-2">{images.map(render)}</div>
        )}
        {files.length > 0 && (
          <div className="grid grid-cols-[repeat(auto-fill,minmax(min(15rem,100%),1fr))] gap-2">
            {files.map(render)}
          </div>
        )}
      </div>
    </AttachmentDownloadProvider>
  );
}

function collectActiveAttachmentIds(
  content: string,
  attachments: Attachment[],
  retainedStandaloneIds?: Set<string> | null,
): string[] {
  const ids = new Set<string>();
  for (const attachment of attachments) {
    if (contentReferencesAttachment(content, attachment)) ids.add(attachment.id);
  }
  for (const id of retainedStandaloneIds ?? []) ids.add(id);
  return [...ids];
}

function sameIdSet(a: string[], b: string[]): boolean {
  if (a.length !== b.length) return false;
  const set = new Set(a);
  return b.every((id) => set.has(id));
}

function initialStandaloneAttachmentIds(entry: TimelineEntry): Set<string> {
  const content = entry.content ?? "";
  return new Set(
    (entry.attachments ?? [])
      .filter((attachment) => !contentReferencesAttachment(content, attachment))
      .map((attachment) => attachment.id),
  );
}

function retryableAgentFailureComment(entry: TimelineEntry): entry is TimelineEntry & { source_task_id: string } {
  return (
    entry.actor_type === "agent" &&
    entry.comment_type === "system" &&
    typeof entry.source_task_id === "string" &&
    entry.source_task_id.length > 0
  );
}

function TaskCommentRetryButton({
  issueId,
  taskId,
  className,
}: {
  issueId: string;
  taskId: string;
  className?: string;
}) {
  const { t } = useT("issues");
  const [retrying, setRetrying] = useState(false);

  const handleRetry = async () => {
    if (retrying) return;
    setRetrying(true);
    try {
      await api.rerunIssue(issueId, taskId);
    } catch (e) {
      // Rerun re-checks the operator's invoke permission (MUL-4525); a
      // structured 403 is a permission block, not a transient failure.
      toast.error(
        dispatchReasonCode(e) === "invocation_not_allowed"
          ? t(($) => $.execution_log.retry_blocked)
          : e instanceof Error
            ? e.message
            : t(($) => $.execution_log.retry_failed),
      );
    } finally {
      setRetrying(false);
    }
  };

  return (
    <div className={cn("flex", className)}>
      <Button
        type="button"
        size="sm"
        variant="outline"
        onClick={handleRetry}
        disabled={retrying}
        aria-label={t(($) => $.execution_log.retry_task_aria)}
      >
        {retrying ? (
          <Loader2 className="h-3.5 w-3.5 animate-spin motion-reduce:animate-none" />
        ) : (
          <RotateCcw className="h-3.5 w-3.5" />
        )}
        {t(($) => $.execution_log.retry_task_tooltip)}
      </Button>
    </div>
  );
}

// Shared edit-attachment state hook

const NEVER_STEER = () => false;

function useEditAttachmentState(
  issueId: string,
  entry: TimelineEntry,
  onEdit: (
    commentId: string,
    content: string,
    attachmentIds: string[],
    suppressAgentIds?: string[],
    contentBase?: string,
    ...routingArgs: import("./comment-runtime-originator").CommentRoutingArgs
  ) => Promise<void>,
  onDone: () => void,
) {
  const { t } = useT("issues");
  const { t: tEditor } = useT("editor");
  const locale = useLocale();
  // Uploads for this edit session (MUL-5181) — coordinator-owned, persisted in
  // the draft store keyed by the edit draft so scroll-out/close no longer drops
  // an in-flight upload.
  const draftKey = `edit:${issueId}:${entry.id}` as const;
  const [initialValue] = useState(() => useCommentDraftStore.getState().getDraft(draftKey) ?? entry.content ?? "");
  const [initialContentBase, setInitialContentBase] = useState(entry.content ?? "");
  const [revisionConflict, setRevisionConflict] = useState(false);
  const runtimeOriginator = useCommentRuntimeOriginator(`edit:${issueId}:${entry.id}` as const);
  const editorRef = useRef<ContentEditorRef>(null);
  // Saving mid-upload would persist the edit without the file the user just
  // pasted in — same failure as posting a new comment.
  const uploadGate = useUploadGate(editorRef);
  const cancelledRef = useRef(false);
  const [content, setContent] = useState(initialValue);
  // `gate` widens the editor gate with coordinator-owned placeholders — see
  // CommentInput.
  const { uploads, attachments: pendingAttachments, handleUpload, removeUpload, gate, storageRefusal, dismissStorageRefusal } =
    useCommentUploads(draftKey, { issueId }, uploadGate, editorRef);
  const [retainedStandaloneIds, setRetainedStandaloneIds] = useState<Set<string> | null>(() => initialStandaloneAttachmentIds(entry));
  const triggerPreview = useCommentTriggerPreview({
    issueId,
    parentId: entry.parent_id ?? undefined,
    editingCommentId: entry.id,
    content,
  });
  // An edit neither steers nor stops a run: it can only skip a recipient.
  const { recipients, routing, setAction: setRecipientAction, reset: resetRecipients } = useRecipientActions({
    issueId,
    agents: triggerPreview.agents,
    allowSteer: false,
    steerByDefault: NEVER_STEER,
    resetKey: `${issueId}:${entry.id}:${entry.parent_id ?? ""}`,
  });

  const editorAttachments = pendingAttachments.length > 0
    ? [...(entry.attachments ?? []), ...pendingAttachments]
    : entry.attachments;

  useEffect(() => {
    if (revisionConflict) setInitialContentBase(entry.content ?? "");
  }, [entry.content, revisionConflict]);

  const { isDragOver, dropZoneProps } = useFileDropZone({
    onDrop: (files) => files.forEach((f) => editorRef.current?.uploadFile(f)),
    enabled: true,
  });

  const setDraft = useCommentDraftStore((s) => s.setDraft);
  const clearDraft = useCommentDraftStore((s) => s.clearDraft);

  const standaloneEditAttachments = (entry.attachments ?? []).filter((a) =>
    retainedStandaloneIds?.has(a.id),
  );

  const resetState = () => {
    runtimeOriginator.clear();
    setRevisionConflict(false);
    setContent(entry.content ?? "");
    resetRecipients();
    setRetainedStandaloneIds(null);
    // clearDraft drops both the edit text and its pending attachments.
    clearDraft(draftKey);
    onDone();
  };

  const cancelEdit = () => {
    cancelledRef.current = true;
    resetState();
  };

  /**
   * Discard the local draft and continue from the version the server holds.
   * Local-only — the server already stores this content, so nothing is written.
   * The editor is dirty (that is why the conflict exists), so `adoptContent` is
   * the only channel that lands: a plain `defaultValue` change is mount-only.
   */
  const adoptServerVersion = () => {
    const serverContent = entry.content ?? "";
    editorRef.current?.adoptContent(serverContent);
    setContent(serverContent);
    setDraft(draftKey, serverContent);
    setInitialContentBase(serverContent);
    setRevisionConflict(false);
  };

  // Await-then-render save (MUL-5181): shared submit contract, with the edit-
  // only concerns folded into onSubmit — the cancel-race guard, the no-op
  // short-circuit, and the failure toast. The hook owns the empty guard,
  // upload re-check, single-flight, and lock/spin via `submitting`.
  // A pending save can finish after its edit form has left the tree.
  const editMountedRef = useRef(true);
  useEffect(() => {
    editMountedRef.current = true;
    return () => {
      editMountedRef.current = false;
    };
  }, []);
  const submittedEntryRef = useRef<unknown>(null);

  const { submitting: saving, submit: saveEdit } = useComposerSubmit({
    editorRef,
    uploadGate: gate,
    onSubmit: async (trimmed) => {
      // A save racing a just-pressed Cancel must never reach the server.
      if (cancelledRef.current) return false;
      // Flush pending debounce before snapshotting — see CommentInput.
      const pendingMd = editorRef.current?.flushPendingUpdate?.();
      if (pendingMd != null) setDraft(draftKey, pendingMd);
      submittedEntryRef.current = useCommentDraftStore.getState().drafts[draftKey];
      const activeIds = collectActiveAttachmentIds(
        trimmed,
        [...(entry.attachments ?? []), ...pendingAttachments],
        // Body-referenced + retained-standalone only (MUL-5181): an upload the
        // user removed from the body is really unbound. Close-surviving
        // uploads are written back into the body by the settle handler.
        retainedStandaloneIds,
      );
      const attachmentsChanged = !sameIdSet(activeIds, (entry.attachments ?? []).map((a) => a.id));
      // Nothing changed — close the editor without a write. Accepted, so
      // onAccepted resets the edit state.
      if (trimmed === (entry.content ?? "").trim() && !attachmentsChanged && runtimeOriginator.requestArgs(trimmed).length === 0) {
        return true;
      }
      const { suppressAgentIds } = routing;
      try {
        await onEdit(
          entry.id,
          trimmed,
          activeIds,
          suppressAgentIds.length > 0 ? suppressAgentIds : undefined,
          initialContentBase,
          ...runtimeOriginator.requestArgs(trimmed),
        );
        setRevisionConflict(false);
        return true;
      } catch (err) {
        if (errorCode(err) === "revision_conflict") {
          setRevisionConflict(true);
        }
        toast.error(
          errorCode(err) === "revision_conflict"
            ? t(($) => $.revision.conflict)
            : commentWriteErrorMessage(err, t, t(($) => $.comment.update_failed), locale),
        );
        return false;
      }
    },
    onAccepted: () => {
      // Success may only consume the entry it submitted: edits made during the
      // save survive, and the editor then STAYS in edit mode on them.
      const lateMd = editorRef.current?.flushPendingUpdate?.();
      if (lateMd != null) setDraft(draftKey, lateMd);
      const store = useCommentDraftStore.getState();
      const live = store.drafts[draftKey];
      const untouched = live === undefined || live === submittedEntryRef.current;
      if (!editMountedRef.current) {
        if (untouched) store.clearDraft(draftKey);
        return;
      }
      if (!untouched) return;
      resetState();
    },
  });

  return {
    runtimeOriginator,
    saving,
    uploading: gate.uploading,
    onUploadingChange: gate.onUploadingChange,
    uploadingLabel: tEditor(($) => $.upload.in_progress),
    editorRef,
    editorAttachments,
    handleUpload,
    uploads,
    removeUpload,
    storageRefusal,
    dismissStorageRefusal,
    isDragOver,
    dropZoneProps,
    triggerPreview,
    content,
    recipients,
    setRecipientAction,
    draftKey,
    setDraft,
    setContent,
    clearDraft,
    initialValue,
    standaloneEditAttachments,
    retainedStandaloneIds,
    setRetainedStandaloneIds,
    cancelEdit,
    saveEdit,
    revisionConflict,
    adoptServerVersion,
  };
}

/**
 * Isolated edit form mounted strictly while a comment is being edited so
 * read-only rows skip mounting trigger previews, recipient routing, upload
 * gates, drop zones, and draft subscriptions.
 */
function CommentEditForm({
  issueId,
  entry,
  onEdit,
  onDone,
  variant,
}: {
  issueId: string;
  entry: TimelineEntry;
  onEdit: (
    commentId: string,
    content: string,
    attachmentIds: string[],
    suppressAgentIds?: string[],
    contentBase?: string,
    ...routingArgs: import("./comment-runtime-originator").CommentRoutingArgs
  ) => Promise<void>;
  onDone: () => void;
  variant: "reply" | "root";
}) {
  const { t } = useT("issues");
  const edit = useEditAttachmentState(issueId, entry, onEdit, onDone);
  const isReply = variant === "reply";

  return (
    <div
      {...edit.dropZoneProps}
      className={isReply ? cn("relative pt-1", REPLY_BODY_INSET) : cn("relative", ROOT_BODY_INDENT)}
      onKeyDown={(e) => { if (e.key === "Escape" && !isImeComposing(e)) edit.cancelEdit(); }}
    >
      <div className="text-body leading-relaxed">
        <ContentEditor
          ref={edit.editorRef}
          defaultValue={edit.initialValue}
          placeholder={t(($) => $.comment.edit_placeholder)}
          onUpdate={(md) => {
            edit.setContent(md);
            edit.runtimeOriginator.prune(md);
            if (md.trim().length > 0) edit.setDraft(edit.draftKey, md);
            else edit.clearDraft(edit.draftKey);
          }}
          onSubmit={edit.saveEdit}
          onUploadFile={edit.handleUpload}
          onUploadingChange={edit.onUploadingChange}
          debounceMs={100}
          currentIssueId={issueId}
          enableRuntimeAgentMentions
          onMentionSelect={edit.runtimeOriginator.select}
          attachments={edit.editorAttachments}
        />
      </div>
      {edit.storageRefusal && (
        <StorageLimitNotice
          refusal={edit.storageRefusal}
          onDismiss={edit.dismissStorageRefusal}
          onRetry={(file) => edit.editorRef.current?.uploadFile(file)}
          className="mt-2"
        />
      )}
      {edit.revisionConflict ? (
        <CommentRevisionConflict
          serverContent={entry.content ?? ""}
          localContent={edit.content}
          onKeepLocal={() => void edit.saveEdit()}
          onUseServer={edit.adoptServerVersion}
          saving={edit.saving}
        />
      ) : null}
      {isReply ? (
        <>
          {edit.standaloneEditAttachments.length > 0 && (
            <AttachmentList
              attachments={edit.standaloneEditAttachments}
              className="mt-2 max-w-full"
              onRemove={(attachmentId) =>
                edit.setRetainedStandaloneIds((ids) => {
                  const next = new Set(ids ?? []);
                  next.delete(attachmentId);
                  return next;
                })
              }
            />
          )}
          <div className="flex items-center justify-between gap-2 mt-2">
            <div className="min-w-0 flex-1">
              <CommentTriggerChips
                recipients={edit.recipients}
                blocked={edit.triggerPreview.blocked}
                hasAllMembersMention={edit.triggerPreview.hasAllMembersMention}
                draftContent={edit.content}
                onActionChange={edit.setRecipientAction}
              />
            </div>
            <div className="flex shrink-0 items-center gap-2">
              <FileUploadButton
                size="sm"
                multiple
                onSelect={(file) => edit.editorRef.current?.uploadFile(file)}
              />
              <Button size="sm" variant="ghost" onClick={edit.cancelEdit} disabled={edit.saving}>{t(($) => $.comment.cancel_edit)}</Button>
              <Button
                size="sm"
                variant="outline"
                onClick={edit.saveEdit}
                disabled={edit.saving || edit.uploading}
                aria-disabled={edit.uploading || undefined}
                aria-busy={edit.uploading || undefined}
              >
                {edit.saving && <Loader2 className="h-3.5 w-3.5 animate-spin motion-reduce:animate-none" />}
                {edit.uploading ? edit.uploadingLabel : t(($) => $.comment.save_action)}
              </Button>
            </div>
          </div>
        </>
      ) : (
        <div className="flex items-center justify-between mt-2">
          <div className="flex min-w-0 flex-1 flex-col gap-1">
            {edit.standaloneEditAttachments.length > 0 && (
              <AttachmentList
                attachments={edit.standaloneEditAttachments}
                className="max-w-full"
                onRemove={(attachmentId) =>
                  edit.setRetainedStandaloneIds((ids) => {
                    const next = new Set(ids ?? []);
                    next.delete(attachmentId);
                    return next;
                  })
                }
              />
            )}
            <CommentTriggerChips
              recipients={edit.recipients}
              blocked={edit.triggerPreview.blocked}
              hasAllMembersMention={edit.triggerPreview.hasAllMembersMention}
              draftContent={edit.content}
              onActionChange={edit.setRecipientAction}
            />
            <FileUploadButton
              size="sm"
              multiple
              onSelect={(file) => edit.editorRef.current?.uploadFile(file)}
            />
          </div>
          <div className="flex items-center gap-2">
            <Button size="sm" variant="ghost" onClick={edit.cancelEdit} disabled={edit.saving}>{t(($) => $.comment.cancel_edit)}</Button>
            <Button
              size="sm"
              variant="outline"
              onClick={edit.saveEdit}
              disabled={edit.saving || edit.uploading}
              aria-disabled={edit.uploading || undefined}
              aria-busy={edit.uploading || undefined}
            >
              {edit.saving && <Loader2 className="h-3.5 w-3.5 animate-spin motion-reduce:animate-none" />}
              {edit.uploading ? edit.uploadingLabel : t(($) => $.comment.save_action)}
            </Button>
          </div>
        </div>
      )}
      {edit.isDragOver && <FileDropOverlay />}
    </div>
  );
}

function CommentRevisionConflict({
  serverContent,
  localContent,
  onKeepLocal,
  onUseServer,
  saving,
}: {
  serverContent: string;
  localContent: string;
  onKeepLocal: () => void;
  onUseServer: () => void;
  saving?: boolean;
}) {
  const { t } = useT("issues");
  return (
    <RevisionConflictCompare
      className="mt-2"
      title={t(($) => $.revision.compare_comment)}
      serverLabel={t(($) => $.revision.server_version)}
      localLabel={t(($) => $.revision.local_version)}
      serverValue={serverContent}
      localValue={localContent}
      serverAction={(
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={onUseServer}
        >
          {t(($) => $.revision.use_server)}
        </Button>
      )}
      localAction={(
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={saving}
          onClick={onKeepLocal}
        >
          {t(($) => $.revision.keep_local)}
        </Button>
      )}
    />
  );
}

// Single comment row (used for both parent and replies within the same Card)

/**
 * A comment's menu, the same groups on its ⋯ button, on right-click, and as
 * the "Comment actions" submenu of content inside it: answer it, change it,
 * take it elsewhere, then delete alone.
 */
function useCommentMenuGroups({
  entry,
  editing,
  canEdit,
  canDelete,
  resolve,
  onPinToggle,
  onStartEdit,
  onReply,
  onAddReaction,
  onCopyLink,
  onCreateSubIssue,
  onDelete,
}: {
  entry: TimelineEntry;
  editing: boolean;
  canEdit: boolean;
  canDelete: boolean;
  resolve?: Pick<RowActionItem, "icon" | "label" | "onSelect">;
  onPinToggle?: (commentId: string, pinned: boolean) => void;
  onStartEdit: () => void;
  onReply?: () => void;
  onAddReaction: () => void;
  onCopyLink?: (commentId: string) => void;
  onCreateSubIssue?: (commentId: string, prompt?: string) => void;
  onDelete: () => void;
}): RowActionItem[][] {
  const { t } = useT("issues");
  const respond: RowActionItem[] = [];
  if (onReply) {
    respond.push({ key: "reply", icon: <CornerUpLeft className="h-3.5 w-3.5" />, label: t(($) => $.comment.reply_action), onSelect: onReply });
  }
  if (!editing) {
    respond.push({ key: "react", icon: <SmilePlus className="h-3.5 w-3.5" />, label: t(($) => $.comment.add_reaction), onSelect: onAddReaction });
  }
  if (canEdit) {
    respond.push({ key: "edit", icon: <Pencil className="h-3.5 w-3.5" />, label: t(($) => $.comment.edit_action), onSelect: onStartEdit });
  }
  const act: RowActionItem[] = [];
  if (resolve) act.push({ key: "resolve", ...resolve });
  if (onPinToggle) {
    const pinned = !!entry.pinned_at;
    act.push({
      key: "pin",
      icon: <PinToggleIcon pinned={pinned} className="size-3.5" />,
      label: pinned ? t(($) => $.comment.pin.unpin_action) : t(($) => $.comment.pin.pin_action),
      onSelect: () => onPinToggle(entry.id, !pinned),
    });
  }
  if (onCreateSubIssue && entry.comment_type === "comment") {
    act.push({
      key: "sub-issue",
      icon: <MessageSquarePlus className="h-3.5 w-3.5" aria-hidden />,
      label: t(($) => $.source_context.create_action),
      onSelect: () => onCreateSubIssue(entry.id),
    });
  }
  const share: RowActionItem[] = [];
  share.push({
    key: "copy",
    icon: <Copy className="h-3.5 w-3.5" />,
    label: t(($) => $.comment.copy_action),
    onSelect: () => {
      void copyText(entry.content ?? "").then((ok) => {
        if (ok) toast.success(t(($) => $.comment.copied_toast));
      });
    },
  });
  if (onCopyLink) {
    share.push({ key: "copy-link", icon: <Link2 className="h-3.5 w-3.5" />, label: t(($) => $.comment.copy_link_action), onSelect: () => onCopyLink(entry.id) });
  }
  const remove: RowActionItem[] = canDelete
    ? [{ key: "delete", icon: <Trash2 className="h-3.5 w-3.5" />, label: t(($) => $.comment.delete_action), danger: true, onSelect: onDelete }]
    : [];
  return [respond, act, share, remove];
}

/**
 * Registers a comment as the scope of content menus inside it: a link, a
 * mention or selected text there carries the comment's actions in a submenu,
 * and selected text can become a sub-issue.
 */
function useCommentScope(
  entry: TimelineEntry,
  groups: RowActionItem[][] | null,
  onCreateSubIssue?: (commentId: string, prompt?: string) => void,
) {
  const { t } = useT("issues");
  return useContextMenuScope(() => groups && {
    label: t(($) => $.comment.actions_label),
    icon: <MessageSquare className="h-3.5 w-3.5" />,
    groups,
    selectionActions: onCreateSubIssue && entry.comment_type === "comment"
      ? (text) => [{
          key: "create-issue",
          icon: <Plus className="h-3.5 w-3.5" />,
          label: t(($) => $.comment.create_issue_from_selection),
          onSelect: () => onCreateSubIssue(entry.id, quoteMarkdown(text)),
        }]
      : undefined,
  });
}

function quoteMarkdown(text: string) {
  return text.trim().split("\n").map((line) => `> ${line}`).join("\n");
}

/** Runs an action a menu item picked once the menu has closed, so the menu
 *  does not hand focus back to its trigger over whatever the action opened. */
function useAfterMenuClose() {
  const pendingRef = useRef(false);
  const finalFocus = useCallback(() => !pendingRef.current, []);
  const schedule = useCallback((action: () => void) => () => {
    pendingRef.current = true;
    setTimeout(() => {
      action();
      setTimeout(() => { pendingRef.current = false; }, 300);
    }, 0);
  }, []);
  return { finalFocus, schedule };
}

function FailedCommentRecoveryBar({
  entry,
  onRetry,
  onEdit,
  onDiscard,
  className,
}: {
  entry: TimelineEntry;
  onRetry?: (clientId: string) => void;
  onEdit?: (clientId: string) => void;
  onDiscard?: (clientId: string) => void;
  className?: string;
}) {
  const { t } = useT("issues");
  if (entry.optimistic_status !== "failed") return null;
  const fallback = entry.parent_id
    ? t(($) => $.comment.send_reply_failed)
    : t(($) => $.comment.send_failed);
  return (
    <div
      data-testid="pending-comment-failed"
      role="alert"
      className={cn("mt-2 flex flex-wrap items-center gap-2 text-caption text-destructive", className)}
    >
      <span className="min-w-0 truncate">{entry.optimistic_error || fallback}</span>
      <div className="flex shrink-0 items-center gap-1">
        {onRetry && (
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-6 px-2 text-caption"
            onClick={() => onRetry(entry.id)}
          >
            <RotateCcw className="h-3 w-3" aria-hidden />
            {t(($) => $.comment.retry_send)}
          </Button>
        )}
        {onEdit && (
          <Button
            type="button"
            size="sm"
            variant="ghost"
            className="h-6 px-2 text-caption text-muted-foreground hover:text-foreground"
            onClick={() => onEdit(entry.id)}
          >
            <Pencil className="h-3 w-3" aria-hidden />
            {t(($) => $.comment.edit_action)}
          </Button>
        )}
        {onDiscard && (
          <Button
            type="button"
            size="sm"
            variant="ghost"
            className="h-6 px-2 text-caption text-muted-foreground hover:text-destructive"
            onClick={() => onDiscard(entry.id)}
          >
            {t(($) => $.comment.discard_failed)}
          </Button>
        )}
      </div>
    </div>
  );
}

/** "Pinned" after a pinned comment's timestamp; the tooltip names who pinned it. */
function PinnedMarker({ entry }: { entry: TimelineEntry }) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  if (!entry.pinned_at) return null;
  const label = (
    <span className="inline-flex shrink-0 cursor-default items-center gap-1 text-caption font-medium text-muted-foreground">
      <Pin className="h-3 w-3" aria-hidden />
      {t(($) => $.comment.pin.pinned_marker)}
    </span>
  );
  if (!entry.pinned_by_type || !entry.pinned_by_id) return label;
  return (
    <Tooltip>
      <TooltipTrigger render={label} />
      <TooltipContent side="top">
        {t(($) => $.comment.pin.pinned_by, { name: getActorName(entry.pinned_by_type, entry.pinned_by_id) })}
      </TooltipContent>
    </Tooltip>
  );
}

function CommentRowImpl({
  runHeader,
  runMetadata,
  replyTo,
  issueId,
  entry,
  currentUserId,
  canModerate = false,
  isResolution = false,
  threadResolved = false,
  hasReplies = false,
  onEdit,
  onDelete,
  onToggleReaction,
  onCreateSubIssue,
  onResolveToggle,
  onUpdateIssue,
  onPinToggle,
  onCopyLink,
  onFocusReply,
  onRetryPendingComment,
  onEditPendingComment,
  onDiscardPendingComment,
  hasDraftAnnotations = false,
  exemptFromAutoFold = false,
}: {
  runHeader?: ReactNode;
  runMetadata?: ReactNode;
  replyTo?: ReactNode;
  issueId: string;
  entry: TimelineEntry;
  currentUserId?: string;
  canModerate?: boolean;
  /** True when this reply is the thread's resolution (shows the green badge). */
  isResolution?: boolean;
  /** True when the enclosing thread is already resolved. */
  threadResolved?: boolean;
  /** True when other replies answer this one; they are kept when it is deleted. */
  hasReplies?: boolean;
  onEdit: (
    commentId: string,
    content: string,
    attachmentIds: string[],
    suppressAgentIds: string[] | undefined,
    contentBase: string | undefined,
    ...routingArgs: import("./comment-runtime-originator").CommentRoutingArgs
  ) => Promise<void>;
  onDelete: (commentId: string) => void;
  onToggleReaction: (commentId: string, emoji: string) => void;
  onCreateSubIssue?: (commentId: string, prompt?: string) => void;
  onResolveToggle?: (commentId: string, resolved: boolean) => void;
  onUpdateIssue?: (
    updates: Partial<UpdateIssueRequest>,
    options?: { skipRunConfirm?: boolean },
  ) => void;
  onPinToggle?: (commentId: string, pinned: boolean) => void;
  onCopyLink?: (commentId: string) => void;
  /** Moves the caret into the thread's reply box. */
  onFocusReply?: () => void;
  onRetryPendingComment?: (clientId: string) => void;
  onEditPendingComment?: (clientId: string) => void;
  onDiscardPendingComment?: (clientId: string) => void;
  /** True when this comment has unsubmitted draft annotations in the thread reply. */
  hasDraftAnnotations?: boolean;
  /** True when this comment is exempt from automatic folding (latest, deep-link, pinned). */
  exemptFromAutoFold?: boolean;
}) {
  const { t } = useT("issues");
  const locale = useLocale();
  const timeAgo = useTimeAgo();
  const { getActorName } = useActorName();
  const [isFoldableBody, setIsFoldableBody] = useState(false);
  const autoFoldEnabled = useCommentComposerStore((s) => s.autoFoldLongComments);
  const isBodyExpanded = useCommentBodyFoldStore((s) => s.expandedIds.has(entry.id));
  const isBodyManuallyCollapsed = useCommentBodyFoldStore((s) => s.manuallyCollapsedIds.has(entry.id));
  const collapseBody = useCommentBodyFoldStore((s) => s.collapse);
  const rowElRef = useRef<HTMLDivElement | null>(null);

  const [editing, setEditing] = useState(false);
  const showHeaderCollapse =
    autoFoldEnabled &&
    !editing &&
    isFoldableBody &&
    (isBodyExpanded || ((hasDraftAnnotations || exemptFromAutoFold) && !isBodyManuallyCollapsed));

  const isPendingEntry = entry.optimistic_status === "pending";
  const isFailedEntry = entry.optimistic_status === "failed";
  const isOptimisticEntry = isPendingEntry || isFailedEntry;

  const isOwn = entry.actor_type === "member" && entry.actor_id === currentUserId;
  // A message that steered a run is part of that run's input: it cannot be
  // rewritten, and it cannot be removed while a turn is still receiving it.
  const receipts = commentSupplementReceipts(entry);
  // A question and its answer are a recorded exchange the server keeps as posted.
  const canEditEntry = receipts.length === 0 && !entry.question && !entry.question_answer && isOwn;
  const canDeleteEntry = !receipts.some(isSupplementInFlight) && (isOwn || canModerate);
  const [confirmDelete, setConfirmDelete] = useState(false);
  // Right-click on the comment opens its ⋯ menu at the cursor; links, images
  // and selected text inside it keep their own menu.
  const rowMenu = useRowMenu();
  const [reactionOpen, setReactionOpen] = useState(false);
  const afterClose = useAfterMenuClose();
  const menuGroups = useCommentMenuGroups({
    entry,
    editing,
    canEdit: canEditEntry,
    canDelete: canDeleteEntry,
    resolve: onResolveToggle && (isResolution
      ? { icon: <RotateCcw className="h-3.5 w-3.5" />, label: t(($) => $.comment.resolve.unresolve_action), onSelect: () => onResolveToggle(entry.id, false) }
      : { icon: <CheckCircle2 className="h-3.5 w-3.5" />, label: t(($) => $.comment.resolve.resolve_with_comment_action), onSelect: () => onResolveToggle(entry.id, true) }),
    onPinToggle,
    onStartEdit: () => setEditing(true),
    onReply: onFocusReply && afterClose.schedule(onFocusReply),
    onAddReaction: afterClose.schedule(() => setReactionOpen(true)),
    onCopyLink,
    onCreateSubIssue,
    onDelete: () => setConfirmDelete(true),
  });
  const scopeRef = useCommentScope(entry, editing || isOptimisticEntry ? null : menuGroups, onCreateSubIssue);
  const attachRowRef = useCallback((node: HTMLDivElement | null) => {
    rowElRef.current = node;
    scopeRef(node);
  }, [scopeRef]);

  const reactions = entry.reactions ?? [];

  // A deleted reply renders nothing at all. Its row is kept only so the
  // replies to it keep a direct parent (#8296), and the thread renders those
  // replies flat, in its place — a placeholder row would say nothing they do
  // not already say. Callers drop this row's chrome too, so the thread shows
  // no empty divider where it was.
  if (isDeletedComment(entry)) return null;

  return (
    <div
      ref={attachRowRef}
      data-comment-block
      data-optimistic-status={entry.optimistic_status}
      className={cn("pb-[var(--comment-card-padding-y,0.75rem)]", isPendingEntry && "opacity-70")}
      onContextMenu={(e) => {
        if (editing || isOptimisticEntry || !shouldOpenRowMenu(e, { deferToContent: true })) return;
        rowMenu.openAtPointer(e);
      }}
    >
      {/* Header pins to the timeline's scroll parent within this reply's own
          row box, so a LONG reply keeps its author + actions visible while you
          scroll its body, then releases once this reply ends. */}
      <StickyHeaderShell
        className={cn("flex items-center gap-2 pt-[var(--comment-card-padding-y,0.75rem)] pb-1", COMMENT_CARD_PX)}
      >
        <ActorAvatar
          actorType={entry.actor_type}
          actorId={entry.actor_id}
          name={entry.actor_name}
          avatarUrl={entry.actor_avatar_url}
          profileRequiresDirectoryEntry
          size="md"
          enableHoverCard
          showStatusDot
          sourceTaskRuntime={
            entry.actor_type === "agent" ? entry.source_task_runtime : undefined
          }
        />
        <span className="cursor-pointer text-body font-medium">
          {entry.actor_name || getActorName(entry.actor_type, entry.actor_id)}
        </span>
        <CommentMcpBadge entry={entry} currentUserId={currentUserId} />
        {isPendingEntry ? (
          <span className="inline-flex items-center gap-1 text-caption text-muted-foreground">
            <Loader2 className="h-3 w-3 animate-spin motion-reduce:animate-none" aria-hidden />
            {t(($) => $.comment.sending)}
          </span>
        ) : (
          <Tooltip>
            <TooltipTrigger
              render={
                <span className="text-label text-muted-foreground cursor-default">
                  {timeAgo(entry.created_at)}
                </span>
              }
            />
            <TooltipContent side="top">
              {new Date(entry.created_at).toLocaleString(locale)}
            </TooltipContent>
          </Tooltip>
        )}
        <PinnedMarker entry={entry} />
        <SecretBadge issueId={issueId} commentId={entry.id} />

        <SteerBadge issueId={issueId} entry={entry} />
        {runHeader}

        {entry.actor_type === "agent" && entry.source_task_id && (
          <WakeupSourceChip issueId={issueId} taskId={entry.source_task_id} />
        )}

        {isResolution && (
          <span className="text-caption font-medium text-success">
            {t(($) => $.comment.resolve.resolution_badge)}
          </span>
        )}

        {isOptimisticEntry ? (
          <span aria-hidden="true" className="ml-auto h-7 w-0 shrink-0" />
        ) : <div data-comment-actions className="ml-auto flex shrink-0 items-center gap-0.5">
          {showHeaderCollapse && (
            <DeferredTooltip
              content={t(($) => $.comment.fold.collapse_body)}
              trigger={
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  className={cn("h-7 px-2 text-caption", commentActionClassName)}
                  onClick={() => {
                    anchorCommentTopOnCollapse(entry.id, rowElRef.current);
                    collapseBody(entry.id);
                  }}
                >
                  <ChevronUp className="h-3.5 w-3.5" aria-hidden />
                  <span>{t(($) => $.comment.fold.collapse_short)}</span>
                </Button>
              }
            />
          )}
          {!editing && <QuickEmojiPicker
            onSelect={(emoji) => onToggleReaction(entry.id, emoji)}
            ariaLabel={t(($) => $.comment.add_reaction)}
            align="end"
            open={reactionOpen}
            onOpenChange={setReactionOpen}
            className={buttonVariants({ variant: "ghost", size: "icon-sm", className: commentActionClassName })}
          />}
          <DropdownMenu open={rowMenu.menu.open} onOpenChange={rowMenu.onOpenChange}>
            <DeferredTooltip
              content={t(($) => $.comment.more_actions)}
              trigger={
                <DropdownMenuTrigger
                  render={
                    <Button
                      variant="ghost"
                      size="icon-sm"
                      className={commentActionClassName}
                      aria-label={t(($) => $.comment.more_actions)}
                    >
                      <MoreHorizontal className="h-4 w-4" aria-hidden />
                    </Button>
                  }
                />
              }
            />
            <DropdownMenuContent
              align={rowMenu.menu.point ? "start" : "end"}
              anchor={rowMenu.anchor}
              finalFocus={afterClose.finalFocus}
              className="w-auto min-w-44"
            >
              <MenuActionGroups groups={menuGroups} primitives={dropdownPrimitives} />
            </DropdownMenuContent>
          </DropdownMenu>
          {confirmDelete && (
            <DeleteCommentDialog
              onClose={() => setConfirmDelete(false)}
              onConfirm={() => onDelete(entry.id)}
              hasReplies={hasReplies}
            />
          )}
        </div>}
      </StickyHeaderShell>
      {replyTo && <div className={cn(REPLY_BODY_INSET, "pb-1.5")}>{replyTo}</div>}

      {editing ? (
        <CommentEditForm
          issueId={issueId}
          entry={entry}
          onEdit={onEdit}
          onDone={() => setEditing(false)}
          variant="reply"
        />
      ) : (
        <>
          <CollapsibleCommentBody
            commentId={entry.id}
            content={commentVisibleText(entry)}
            hasDraftAnnotations={hasDraftAnnotations}
            exemptFromAutoFold={exemptFromAutoFold || isOpenQuestion(entry)}
            onOverflowChange={setIsFoldableBody}
            className={REPLY_BODY_INSET}
          >
            <div tabIndex={currentUserId ? 0 : undefined} role="group"
              aria-label={t(($) => $.reply.annotations.source_label, { name: entry.actor_name || getActorName(entry.actor_type, entry.actor_id) })}
              data-comment-content={entry.id} data-find-unit={entry.id} className="text-body leading-relaxed text-foreground">
              <CommentBodyContent issueId={issueId} entry={entry} />
            </div>
          </CollapsibleCommentBody>
          <AttachmentList attachments={entry.attachments} content={commentVisibleText(entry)} className={cn("mt-1.5", REPLY_BODY_INSET)} />
          <CommentReplyActions
            issueId={issueId}
            entry={entry}
            threadResolved={threadResolved}
            onUpdateIssue={onUpdateIssue}
            onResolveToggle={onResolveToggle}
            className={REPLY_BODY_INSET}
          />
          <SecretNotice issueId={issueId} commentId={entry.id} className={REPLY_BODY_INSET} />
          <div className={REPLY_BODY_INSET}>
            <SteerReceipts issueId={issueId} entry={entry} />
            {entry.actor_type === "agent" && entry.source_task_id && (
              <AppCallChips issueId={issueId} taskId={entry.source_task_id} />
            )}
          </div>
          {retryableAgentFailureComment(entry) && (
            <TaskCommentRetryButton
              issueId={issueId}
              taskId={entry.source_task_id}
              className={cn("mt-2", REPLY_BODY_INSET)}
            />
          )}
          <FailedCommentRecoveryBar
            entry={entry}
            onRetry={onRetryPendingComment}
            onEdit={onEditPendingComment}
            onDiscard={onDiscardPendingComment}
            className={REPLY_BODY_INSET}
          />
        </>
      )}
      <div className={REPLY_BODY_INSET}>{runMetadata}</div>
      {!editing && !isOptimisticEntry && <ReactionBar
        reactions={reactions}
        showPicker={false}
        currentUserId={currentUserId}
        onToggle={(emoji) => onToggleReaction(entry.id, emoji)}
        getActorName={getActorName}
        className={cn("mt-1.5", REPLY_BODY_INSET)}
      />}
    </div>
  );
}

const CommentRow = memo(CommentRowImpl);

/** Names the input a run answers once other rows separate the two (MUL-7628). */
function ReplyToQuote({ entry, onJump }: { entry: TimelineEntry; onJump?: (commentId: string) => void }) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const label = t(($) => $.comment.replying_to, {
    name: entry.actor_name || getActorName(entry.actor_type, entry.actor_id),
    preview: descriptionPreview(entry.content ?? ""),
  });
  return (
    <button type="button" disabled={!onJump} onClick={() => onJump?.(entry.id)} title={label}
      className="flex max-w-full min-w-0 items-center gap-1.5 rounded-xs text-left text-caption text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:hover:text-muted-foreground">
      <CornerUpLeft aria-hidden className="size-3 shrink-0" />
      <span className="min-w-0 truncate">{label}</span>
    </button>
  );
}

type AgentRunCommentProps = {
  run: CommentRun;
  managedAnchor?: boolean;
  standalone?: boolean;
  entering?: boolean;
  commentProps?: CommentCardProps;
  /** The input this run answers, shown when the thread no longer places the two together. */
  replyTo?: TimelineEntry;
  onJumpToComment?: (commentId: string) => void;
  /** The flashed jump target: the slot's comment id, or the run's task id until it has one. */
  highlightedId?: string | null;
  /** True when the reply inside this run slot has draft annotations. */
  hasDraftAnnotations?: boolean;
  /** True when the reply inside this run slot is exempt from automatic folding. */
  exemptFromAutoFold?: boolean;
  /** True when this inline run slot sits flush against the enclosing Card's bottom border. */
  isCardBottom?: boolean;
};

function shallowEqual<T extends object>(a: T | undefined, b: T | undefined): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  const keys = Object.keys(a) as (keyof T)[];
  if (keys.length !== Object.keys(b).length) return false;
  return keys.every((key) => Object.is(a[key], b[key]));
}

/**
 * The timeline rebuilds `commentProps` on every render, so a plain shallow
 * compare would never match. Its fields are the same stable values
 * `CommentCard` already memoizes on; compare them one level down. Without
 * this every agent reply on screen re-rendered on each Virtuoso range or
 * height update — every frame of a sidebar toggle (MUL-9426).
 */
function agentRunCommentPropsEqual(prev: AgentRunCommentProps, next: AgentRunCommentProps): boolean {
  const { commentProps: prevComment, ...prevRest } = prev;
  const { commentProps: nextComment, ...nextRest } = next;
  return shallowEqual(prevRest, nextRest) && shallowEqual(prevComment, nextComment);
}

/** A run without a persisted reply still belongs to the agent, never its trigger author. */
export const AgentRunComment = memo(AgentRunCommentImpl, agentRunCommentPropsEqual);

function AgentRunCommentImpl({ run, standalone = false, commentProps, entering = false, replyTo, onJumpToComment, highlightedId, managedAnchor = false, hasDraftAnnotations = false, exemptFromAutoFold = false, isCardBottom = false }: AgentRunCommentProps) {
  const viewState = useInlineCommentRunState();
  const replyEntry = commentProps?.entry;
  // A deleted reply renders nothing in a run slot either (see CommentRow), so
  // the slot falls back to the run's own activity block: the run happened, and
  // it still carries `hasReply`, so it never prints the deleted body as its
  // output. A deleted thread ROOT keeps rendering — it heads its own thread.
  const replyHidden = !standalone && !!replyEntry && isDeletedComment(replyEntry);
  // The platform's failure notice only restates how the run ended, so the
  // run's own block takes its slot and says it once (MUL-7692). A standalone
  // notice that people replied to still heads its thread as a card.
  const notice = replyEntry && !replyHidden && isRunFailureNotice(replyEntry, run.task)
    && !(standalone && commentProps?.replies.some((entry) => !isDeletedComment(entry)))
    ? replyEntry : undefined;
  const reply = replyHidden || notice ? undefined : replyEntry;
  // The notice keeps its deep-link target and highlight in the run's slot.
  const slotEntry = reply ?? notice;
  const motionRef = useRunCommentMotion(entering, reply?.id, run.task.status);
  const highlighted = (highlightedId ?? commentProps?.highlightedCommentId) === (slotEntry?.id ?? run.task.id);
  const highlightWrapper = highlighted && !(standalone && reply);
  const replyQuote = replyTo && <ReplyToQuote entry={replyTo} onJump={onJumpToComment} />;
  return (
    <div ref={motionRef} data-run-slot-id={run.task.id}
      data-run-comment-id={!reply ? run.task.id : undefined}
      data-comment-highlighted={highlightWrapper ? "true" : undefined}
      id={!standalone && !managedAnchor ? `comment-${slotEntry?.id ?? run.task.id}` : undefined}
      className={cn(
        standalone
          ? !reply && cn("overflow-clip rounded-xl bg-card", commentHighlightCardClass, commentHighlightStandaloneClass)
          : cn("border-t border-border/50", commentHighlightBlockClass({ hasTopDivider: true, bottomEdge: isCardBottom })),
        !reply && "py-1.5",
      )}>
      {commentProps && reply ? standalone ? (
        <CommentCard {...commentProps} runs={commentProps.runs ?? [run]} runViewState={viewState} />
      ) : (
        <CommentRowImpl {...commentProps}
          isResolution={!!reply?.resolved_at}
          replyTo={replyQuote}
          hasDraftAnnotations={hasDraftAnnotations}
          exemptFromAutoFold={exemptFromAutoFold}
          runHeader={<PlacedInlineCommentRun run={run} viewState={viewState} presentation="header" />}
          runMetadata={<PlacedInlineCommentRun run={run} viewState={viewState} />} />
      ) : <div className={COMMENT_CARD_PX}>
        <InlineCommentRun run={run} viewState={viewState} showIdentity replyTo={replyQuote} replacesFailureNotice={!!notice} />
      </div>}
    </div>
  );
}

// CommentCard — One Card per thread (parent + all replies flat inside)

// A quick action posts an ordinary comment and is rendered as one (MUL-5465).
// It briefly had a collapsed one-line header that expanded to reveal the
// prompt, on the theory that repeated runs would bury the discussion. In
// practice the prompts are short, the header restated what the body already
// said, and the disclosure only added a click between the reader and the text.
// Provenance still lives on `quick_action_id`; it is data, not decoration.

const EMPTY_REPLIES: TimelineEntry[] = [];

function CommentCardImpl({
  issueId,
  replyScrollParent,
  runs = EMPTY_COMMENT_RUNS,
  earlierLogs,
  runViewState,
  enteringRunIds,
  entry,
  replies,
  currentUserId,
  canModerate = false,
  onReply,
  onReplyAccepted,
  onRetryPendingComment,
  onEditPendingComment,
  onDiscardPendingComment,
  onEdit,
  onDelete,
  onToggleReaction,
  onCreateSubIssue,
  onResolveToggle,
  onUpdateIssue,
  onPinToggle,
  onCopyLink,
  onJumpToComment,
  onCollapseResolved,
  expandedResolvedIds,
  onResolvedExpandChange,
  handoffsByComment,
  handoffTasks,
  handoffExemptIds: externalHandoffExemptIds,
  expandedHandoffIds,
  onHandoffExpandChange,
  highlightedCommentId,
  latestCommentId,
  preservedExemptIds,
  deepLinkTargetId,
}: CommentCardProps) {
  const { t } = useT("issues");
  const locale = useLocale();
  const timeAgo = useTimeAgo();
  const { getActorName } = useActorName();
  // A reply marked as the resolution stays visible when other replies fold.
  // Root resolutions are handled above the card in issue detail.
  const resolution = deriveThreadResolution(entry, replies);
  const replyResolutionId = resolution.kind === "reply" ? resolution.resolutionId : null;
  const threadExpanded = !!expandedResolvedIds?.has(entry.id);
  const replyFolded = replyResolutionId != null && !threadExpanded;
  // A reply here goes into the running turn of a run that belongs to this
  // thread by default; another thread's turn is only reached by choice.
  const steerThreadRunByDefault = useCallback(
    (task: AgentTask) => runs.some((run) => run.task.id === task.id),
    [runs],
  );
  const threadDraftKey = `reply:${issueId}:${entry.id}` as const;
  const threadAnnotations = useCommentDraftStore((s) => s.getAnnotations(threadDraftKey));
  const [isRootFoldableBody, setIsRootFoldableBody] = useState(false);
  const autoFoldEnabled = useCommentComposerStore((s) => s.autoFoldLongComments);
  const autoFoldAgentHandoffs = useCommentComposerStore((s) => s.autoFoldAgentHandoffs);
  const isRootBodyExpanded = useCommentBodyFoldStore((s) => s.expandedIds.has(entry.id));
  const isRootBodyManuallyCollapsed = useCommentBodyFoldStore((s) => s.manuallyCollapsedIds.has(entry.id));
  const collapseBody = useCommentBodyFoldStore((s) => s.collapse);
  const expandBody = useCommentBodyFoldStore((s) => s.expand);
  const isExemptFromAutoFold = (target: TimelineEntry) =>
    Boolean(target.pinned_at) ||
    target.id === latestCommentId ||
    Boolean(preservedExemptIds?.has(target.id)) ||
    target.id === deepLinkTargetId;
  const rootExemptFromAutoFold = isExemptFromAutoFold(entry);
  const rootHasDraftAnnotations = threadAnnotations.some((a) => a.sourceCommentId === entry.id);

  // An open question's card holds the thread's annotations (see
  // QuestionAnnotationsProvider). While its answer takes them to the server
  // they stay with that card and cannot be edited, added to or sent again.
  const pendingAnswerIds = usePendingAnnotatedAnswerIds();
  const thread = [entry, ...replies];
  const answering = thread.find((e) => pendingAnswerIds.includes(e.id));
  const questionId = (answering ?? thread.findLast(isOpenQuestion))?.id;
  const canAnnotate = !!currentUserId && !answering;

  const annotation = useCommentAnnotations({
    issueId,
    questionId,
    draftKey: threadDraftKey,
    sources: [entry, ...replies].filter((e) => e.type === "comment" && !isDeletedComment(e))
      .map((e) => ({ id: e.id, name: e.actor_name || getActorName(e.actor_type, e.actor_id), revision: e.revision })),
    enabled: canAnnotate,
    onOpen: () => { if (replyFolded) onResolvedExpandChange?.(entry.id, true); },
    onRevealCollapsed: (commentId) => expandBody(commentId, { instant: true }),
  });
  const annotationRef = useRef(annotation);
  annotationRef.current = annotation;
  const questionAnnotations = useMemo(() => questionId ? {
    questionId,
    draftKey: threadDraftKey,
    onEditAnnotation: (id: string) => annotationRef.current.editAnnotation(id, true),
    isReplying: () => annotationRef.current.isSending(),
  } : null, [questionId, threadDraftKey]);
  // The first annotation picks the reply target, but only for a send that takes
  // the annotations along: the reply box alone, or the popup.
  const draftReplyTarget = useCommentDraftStore((s) => s.drafts[threadDraftKey]?.replyTarget);
  const sendsAnnotations = !questionId || !!annotation.composer;
  const replyTarget = sendsAnnotations ? draftReplyTarget : undefined;
  const replyTargetId = replyTarget?.commentId ?? entry.id;
  // A deleted target's tombstone is as gone as a removed row.
  const isReplyTargetMissing = (id: string) => id !== entry.id
    && !replies.some((r) => r.id === id && !isDeletedComment(r));
  const replyTargetMissing = !!replyTarget && isReplyTargetMissing(replyTargetId);
  const isCollapsed = useCommentCollapseStore((s) => s.isCollapsed(issueId, entry.id));
  const toggleCollapse = useCommentCollapseStore((s) => s.toggle);
  const open = !isCollapsed;
  // One-shot WAAPI reveal on explicit user toggles only — Virtuoso scroll
  // remounts stay completely still.
  const bodyRevealRef = useRef<HTMLDivElement>(null);
  const cardElRef = useRef<HTMLDivElement | null>(null);
  const userToggledOpenRef = useRef(false);
  const userExpandedRepliesRef = useRef(false);
  const handleToggle = useCallback(() => {
    userToggledOpenRef.current = true;
    toggleCollapse(issueId, entry.id);
  }, [toggleCollapse, issueId, entry.id]);
  useLayoutEffect(() => {
    if (!userToggledOpenRef.current) return;
    userToggledOpenRef.current = false;
    if (!open) return;
    const anim = revealElement(bodyRevealRef.current, UI_MOTION_DURATION.fast * 1000, -3);
    return () => { anim?.cancel(); };
  }, [open]);

  const [editing, setEditing] = useState(false);

  const isPendingEntry = entry.optimistic_status === "pending";
  const isFailedEntry = entry.optimistic_status === "failed";
  const isOptimisticEntry = isPendingEntry || isFailedEntry;

  const isOwn = entry.actor_type === "member" && entry.actor_id === currentUserId;
  const receipts = commentSupplementReceipts(entry);
  // A question and its answer are a recorded exchange the server keeps as posted.
  const canEditEntry = receipts.length === 0 && !entry.question && !entry.question_answer && isOwn;
  const canDeleteEntry = !receipts.some(isSupplementInFlight) && (isOwn || canModerate);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const rowMenu = useRowMenu();
  const [reactionOpen, setReactionOpen] = useState(false);
  const afterClose = useAfterMenuClose();
  const replyBoxRef = useRef<ReplyInputHandle>(null);
  const focusReply = useCallback(() => {
    if (replyFolded) onResolvedExpandChange?.(entry.id, true);
    if (!open) toggleCollapse(issueId, entry.id);
    requestAnimationFrame(() => replyBoxRef.current?.focus());
  }, [entry.id, issueId, onResolvedExpandChange, open, replyFolded, toggleCollapse]);
  const menuGroups = useCommentMenuGroups({
    entry,
    editing,
    canEdit: canEditEntry,
    canDelete: canDeleteEntry,
    resolve: onResolveToggle && (entry.resolved_at
      ? { icon: <RotateCcw className="h-3.5 w-3.5" />, label: t(($) => $.comment.resolve.unresolve_thread_action), onSelect: () => onResolveToggle(entry.id, false) }
      : { icon: <CheckCircle2 className="h-3.5 w-3.5" />, label: t(($) => $.comment.resolve.resolve_thread_action), onSelect: () => onResolveToggle(entry.id, true) }),
    onPinToggle,
    onStartEdit: () => setEditing(true),
    onReply: currentUserId ? afterClose.schedule(focusReply) : undefined,
    onAddReaction: afterClose.schedule(() => setReactionOpen(true)),
    onCopyLink,
    onCreateSubIssue,
    onDelete: () => setConfirmDelete(true),
  });
  const rootScopeRef = useCommentScope(entry, !open || isDeletedComment(entry) || editing || isOptimisticEntry ? null : menuGroups, onCreateSubIssue);
  // Selected text gets the same "Add to reply" as the selection bubble.
  const threadScopeRef = useContextMenuScope(() => canAnnotate ? {
    selectionActions: () => [
      {
        key: "annotate",
        icon: <MessageSquarePlus className="h-3.5 w-3.5" />,
        label: t(($) => questionId ? $.reply.annotations.add_answer : $.reply.annotations.add),
        onSelect: () => { annotation.addSelection(); },
      },
    ],
  } : null);
  const annotationCardRef = annotation.cardRef;
  const cardRef = useCallback((node: HTMLDivElement | null) => {
    cardElRef.current = node;
    annotationCardRef(node);
    threadScopeRef(node);
  }, [annotationCardRef, threadScopeRef]);

  const allNestedReplies = replies;
  // What the thread shows. Tombstones are excluded from display and counts but
  // stay in `allNestedReplies`, which run anchoring and "has replies" reason
  // over. Every tombstone has at least one live descendant (the server prunes
  // one that loses its last reply), so no content hides behind this.
  const visibleReplies = allNestedReplies.filter((reply) => !isDeletedComment(reply));
  // A failure notice heading a thread keeps the thread's header; its run line
  // below says how the run ended, so the raw body and its button are dropped.
  const noticeRun = runs.find((run) => run.hasReply && run.commentId === entry.id && isRunFailureNotice(entry, run.task));
  const runsByComment = useMemo(() => {
    const byComment = new Map<string, { header?: ReactNode; inline?: ReactNode[] }>();
    for (const run of runs) {
      const { commentId, anchorCommentId } = run;
      if (commentId == null || !run.hasReply || (anchorCommentId && anchorCommentId !== commentId && !replyFolded)) continue;
      let placed = byComment.get(commentId);
      if (!placed) {
        placed = { header: [], inline: [] };
        byComment.set(commentId, placed);
      }
      const viewState = commentId === entry.id ? runViewState : undefined;
      const replacesFailureNotice = run === noticeRun;
      (placed.header as ReactNode[]).push(<PlacedInlineCommentRun key={run.task.id} run={run} presentation="header"
        viewState={viewState} replacesFailureNotice={replacesFailureNotice} />);
      placed.inline!.push(<PlacedInlineCommentRun key={run.task.id} run={run}
        viewState={viewState} replacesFailureNotice={replacesFailureNotice} />);
    }
    if (earlierLogs) {
      for (const [commentId, log] of earlierLogs) {
        const button = <CommentRunLogButton run={log} earlierOutput />;
        const existing = byComment.get(commentId);
        if (existing) {
          existing.header = button;
        } else {
          byComment.set(commentId, { header: button });
        }
      }
    }
    return byComment;
  }, [earlierLogs, entry.id, noticeRun, replyFolded, runs, runViewState]);

  // A run slot renders the run's latest comment, or its activity until it
  // posts one.
  const renderThreadRow = (row: TimelineEntry | ThreadRunSlot, managedAnchor = false, isCardBottom = false) => "run" in row ? (
    <AgentRunComment key={row.run.task.id} run={row.run} managedAnchor={managedAnchor} entering={enteringRunIds?.has(row.run.task.id)}
      highlightedId={highlightedCommentId}
      isCardBottom={isCardBottom}
      hasDraftAnnotations={!!row.reply && threadAnnotations.some((a) => a.sourceCommentId === row.reply!.id)}
      exemptFromAutoFold={!!row.reply && isExemptFromAutoFold(row.reply)}
      replyTo={row.replyTo}
      onJumpToComment={onJumpToComment}
      commentProps={row.reply ? {
        issueId, entry: row.reply, replies: EMPTY_REPLIES, currentUserId, canModerate, onReply, onEdit, onDelete,
        onToggleReaction, onCreateSubIssue, onResolveToggle, onUpdateIssue, onPinToggle, onCopyLink, highlightedCommentId, enteringRunIds,
      } : undefined} />
  ) : renderReply(row, managedAnchor, isCardBottom);

  const renderReply = (reply: TimelineEntry, managedAnchor: boolean, isCardBottom = false) => (
    <Fragment key={stableCommentKey(reply.id)}>
      {/* A tombstone keeps its place in the thread but contributes no row
          of its own. */}
      {!isDeletedComment(reply) && (
        <div
          data-mc="comment-reply"
          data-author-type={reply.actor_type}
          data-comment-highlighted={highlightedCommentId === reply.id ? "true" : undefined}
          id={managedAnchor ? undefined : `comment-${reply.id}`}
          className={cn(
            "border-t border-border/50",
            isCardBottom ? commentHighlightBlockClass({ hasTopDivider: true, bottomEdge: true }) : commentHighlightClass,
          )}
        >
          <CommentRow
            issueId={issueId}
            entry={reply}
            runHeader={runsByComment.get(reply.id)?.header}
            runMetadata={runsByComment.get(reply.id)?.inline}
            currentUserId={currentUserId}
            canModerate={canModerate}
            isResolution={reply.id === replyResolutionId}
            threadResolved={resolution.kind !== "none"}
            hasReplies={repliedToIds.has(reply.id)}
            onEdit={onEdit}
            onDelete={onDelete}
            onToggleReaction={onToggleReaction}
            onCreateSubIssue={onCreateSubIssue}
            onResolveToggle={onResolveToggle}
            onUpdateIssue={onUpdateIssue}
            onPinToggle={onPinToggle}
            onCopyLink={onCopyLink}
            onFocusReply={currentUserId ? focusReply : undefined}
            onRetryPendingComment={onRetryPendingComment}
            onEditPendingComment={onEditPendingComment}
            onDiscardPendingComment={onDiscardPendingComment}
            hasDraftAnnotations={threadAnnotations.some((a) => a.sourceCommentId === reply.id)}
            exemptFromAutoFold={isExemptFromAutoFold(reply)}
          />
        </div>
      )}
    </Fragment>
  );

  const replyCount = visibleReplies.length;
  const repliedToIds = new Set(allNestedReplies.map((reply) => reply.parent_id));
  const deleted = isDeletedComment(entry);
  const contentPreview = (entry.content ?? "").replace(/\n/g, " ").slice(0, 80);
  const reactions = entry.reactions ?? [];

  const isHighlighted = highlightedCommentId === entry.id;
  const toggleLabel = open ? t(($) => $.comment.collapse_thread) : t(($) => $.comment.expand_thread);

  useLayoutEffect(() => {
    if (!userExpandedRepliesRef.current) return;
    userExpandedRepliesRef.current = false;
    if (replyFolded) return;
    const replies = cardElRef.current?.querySelectorAll<HTMLElement>('[data-mc="comment-reply"]');
    if (!replies || replies.length === 0) return;
    const anims: Animation[] = [];
    for (const el of replies) {
      const anim = revealElement(el, UI_MOTION_DURATION.fast * 1000, -3);
      if (anim) anims.push(anim);
    }
    return () => { for (const anim of anims) anim.cancel(); };
  }, [replyFolded]);
  const foldedReplies = replyResolutionId
    ? visibleReplies.filter((r) => r.id !== replyResolutionId)
    : visibleReplies;
  // Replies and run slots in the order they happened (MUL-7628). Folded, the
  // resolution stays visible along with any run that has not replied yet.
  const threadRows = orderVisibleThreadRows(entry, allNestedReplies, runs, replyFolded ? replyResolutionId : null);

  // Partition middle intermediate agent-to-agent handoffs into A1 inset fold
  // bars (MUL-11552). Root comment always stays visible; reply-resolution
  // folding takes precedence when active. Deep-link targets are NOT put in
  // `exemptIds` — deep-linking expands the enclosing group cleanly instead of
  // splitting it into two collapse bars.
  const handoffExemptIds = (() => {
    const ids = new Set<string>(externalHandoffExemptIds);
    for (const a of threadAnnotations) ids.add(a.sourceCommentId);
    return ids;
  })();
  const handoffDisplayUnits = !replyFolded
    ? resolveHandoffDisplayUnits(
        partitionThreadHandoffRows(
          threadRows,
          (row) => ("run" in row ? { entry: row.reply, task: row.run.task } : { entry: row }),
          {
            enabled: autoFoldAgentHandoffs,
            handoffsByComment,
            exemptIds: handoffExemptIds,
            tasks: handoffTasks,
          },
        ),
        expandedHandoffIds,
        handoffsByComment,
      )
    : threadRows.map((row) => ({ kind: "row" as const, row }));

  // Maximum newly-revealed rows mounted eagerly on user expand so virtualized
  // threads measure real heights on frame 0 instead of flashing 320px blanks.
  const EAGER_REVEAL_ROWS = 8;

  // Long threads mount replies on demand: many rows, or few rows carrying a
  // lot of Markdown (MUL-9409). Short threads render inline, but through the
  // same wrapper, so crossing the threshold never remounts a row (an open
  // reply editor survives a new long report arriving).
  const virtualizeRows = !!replyScrollParent && shouldVirtualizeThreadRows(
    threadRows.map((row) => ("run" in row ? row.reply?.content : row.content)?.length ?? 0),
  );
  const renderSingleRow = (
    row: TimelineEntry | ThreadRunSlot,
    isCardBottom = false,
    forceInitialVisible = false,
  ) => {
    if (!replyScrollParent) return renderThreadRow(row, false, isCardBottom);
    if (!("run" in row) && isDeletedComment(row)) return null;
    const anchorId = "run" in row
      ? (row.reply && !isDeletedComment(row.reply) ? row.reply.id : row.run.task.id)
      : row.id;
    const rowCommentId = "run" in row
      ? (row.reply && !isDeletedComment(row.reply) ? row.reply.id : undefined)
      : row.id;
    const rowEngaged = !!rowCommentId && annotation.activeSourceCommentId === rowCommentId;
    const rowKey = "run" in row ? row.run.task.id : stableCommentKey(row.id);
    const isLocalReply =
      !("run" in row) &&
      (row.optimistic_status === "pending" ||
        row.optimistic_status === "failed" ||
        isLocallyCommittedComment(row.id));
    // Keyed like the inline rows: a run slot keeps its task key when its reply
    // arrives, and an optimistic reply keeps its client key when confirmed, so
    // the row stays mounted without flashing a 320px placeholder.
    return <VirtualThreadRow key={rowKey} id={`comment-${anchorId}`} virtualize={virtualizeRows}
      engaged={rowEngaged} initialVisible={isLocalReply || forceInitialVisible} taskId={"run" in row ? row.run.task.id : undefined} scrollParent={replyScrollParent}>
      {() => renderThreadRow(row, virtualizeRows, isCardBottom)}
    </VirtualThreadRow>;
  };
  const lastVisibleFoldedRow = replyFolded
    ? [...threadRows].reverse().find((row) => "run" in row || !isDeletedComment(row))
    : undefined;
  // Single-comment cards (no visible replies/run slots, or collapsed) light up
  // the entire card's rounded 1px outer border when their root comment is the
  // jump target, rather than slicing a blue horizontal line above an empty
  // reply bar. Multi-reply threads (and cards with a top collapse bar) highlight
  // only the targeted root block so unrelated replies stay neutral.
  const hasVisibleThreadRows =
    open &&
    !isOptimisticEntry &&
    (threadRows.some((row) => "run" in row || !isDeletedComment(row)) ||
      (replyFolded && foldedReplies.length > 0));
  const highlightWholeCard = isHighlighted && !onCollapseResolved && !hasVisibleThreadRows;
  const eagerExpandedReplies = userExpandedRepliesRef.current && !replyFolded;
  const renderRows = () =>
    handoffDisplayUnits.map((unit, unitIndex) => {
      if (unit.kind === "row") {
        return renderSingleRow(
          unit.row,
          unit.row === lastVisibleFoldedRow,
          eagerExpandedReplies && unitIndex < EAGER_REVEAL_ROWS,
        );
      }
      const groupKey = unit.commentIds[0]!;
      return (
        <HandoffFoldGroup
          key={`handoff-group:${groupKey}`}
          expanded={unit.kind === "handoff-expanded"}
          summary={unit.summary}
          scrollParent={replyScrollParent}
          onExpand={() => onHandoffExpandChange?.(unit.commentIds, true)}
          onCollapse={() => onHandoffExpandChange?.(unit.commentIds, false)}
        >
          {({ forceVisible }) =>
            unit.rows.map((row, rowIndex) =>
              renderSingleRow(row, false, forceVisible && rowIndex < EAGER_REVEAL_ROWS),
            )
          }
        </HandoffFoldGroup>
      );
    });

  // Pin the root comment's header to the timeline's scroll parent while the
  // thread is open, so a LONG root comment keeps its author + actions visible
  // as you scroll its body (overflow-clip on the Card anchors this to the
  // timeline, not the card — see below). The root-section wrapper below scopes
  // its containing block to the header + body, so it releases the moment the
  // replies begin — exactly one header is pinned at a time. Each reply pins its
  // header the same way, scoped to its own row (see CommentRow). Skip the root
  // header whenever a resolution collapse bar already owns the top-0 sticky slot
  // (root resolved + expanded, or reply-resolution expanded): two sticky bars at
  // the same offset would stack and hide one.
  const stickyHeader =
    open && !onCollapseResolved && !(replyResolutionId != null && threadExpanded);

  return (
    <QuestionAnnotationsProvider value={questionAnnotations}>
    {/* overflow-clip (not -hidden) clips the rounded corners WITHOUT creating a
        scroll container, so the sticky collapse affordances below resolve to the
        timeline's scroll parent instead of this card. See PR #3623. */}
    <Card
      data-mc="comment"
      data-author-type={entry.actor_type}
      data-optimistic-status={entry.optimistic_status}
      data-comment-highlighted={highlightWholeCard ? "true" : undefined}
      ref={cardRef}
      {...annotation.captureProps}
      className={cn(
        "!py-0 !gap-0 overflow-clip",
        commentHighlightCardClass,
        commentHighlightStandaloneClass,
        // Leave the sticky author row (h-7), pb-1 and its h-1 fade clear
        // when collapsing a preview scrolls its toolbar back into view.
        "[&_[data-dynamic-block-header]]:scroll-mt-[calc(var(--comment-card-padding-y,0.75rem)+2.25rem)]",
        isPendingEntry && "opacity-70",
        isFailedEntry && "ring-1 ring-destructive/40",
      )}
    >
      {annotation.popup}
      {onCollapseResolved && (
        <button
          type="button"
          onClick={onCollapseResolved}
          data-thread-sticky-bar
          className={cn("sticky top-0 z-20 flex w-full items-center gap-2 border-b border-border/50 bg-muted py-2 text-left text-body text-muted-foreground transition-colors cursor-pointer hover:bg-accent hover:text-accent-foreground", COMMENT_CARD_PX)}
          aria-label={t(($) => $.comment.resolve.collapse)}
        >
          <ListChevronsDownUp className="h-3.5 w-3.5" />
          {t(($) => $.comment.resolve.collapse)}
        </button>
      )}
      {/* root-section — the sticky header's containing block. It wraps ONLY
            the header + root body, so the header releases the moment you scroll
            past the body into the replies (which render OUTSIDE this wrapper).
            That is what keeps exactly one header pinned at a time: without this
            wrapper the header's containing block is the whole thread and it
            stays stuck behind every reply. */}
        <div
          ref={rootScopeRef}
          data-comment-block
          data-comment-highlighted={isHighlighted && !highlightWholeCard ? "true" : undefined}
          className={commentHighlightBlockClass({
            topEdge: !onCollapseResolved,
            bottomEdge: !open || (isOptimisticEntry && !isPendingEntry),
          })}
          // Same right-click as a reply's; only while the thread is open, since
          // the menu lives in the open header.
          onContextMenu={(e) => {
            if (!open || deleted || editing || isOptimisticEntry || !shouldOpenRowMenu(e, { deferToContent: true })) return;
            rowMenu.openAtPointer(e);
          }}
        >
          {/* Keep the author aligned with replies; thread controls sit on the right. */}
          <StickyHeaderShell
            sticky={stickyHeader}
            className={cn(
              COMMENT_CARD_PX,
              !open
                ? "py-[var(--comment-card-padding-y,0.75rem)]"
                : stickyHeader
                  ? "pt-[var(--comment-card-padding-y,0.75rem)] pb-1"
                  : "pt-[var(--comment-card-padding-y,0.75rem)] pb-2",
            )}
          >
            <div className="flex min-h-7 items-center gap-2">
              {deleted ? (
                // The thread's root was deleted; its replies still hang off it.
                <span className="min-w-0 truncate text-body italic text-muted-foreground">
                  {t(($) => $.comment.deleted_placeholder)}
                </span>
              ) : (
                <>
                  <ActorAvatar
                    actorType={entry.actor_type}
                    actorId={entry.actor_id}
                    name={entry.actor_name}
                    avatarUrl={entry.actor_avatar_url}
                    profileRequiresDirectoryEntry
                    size="md"
                    enableHoverCard
                    showStatusDot
                    sourceTaskRuntime={
                      entry.actor_type === "agent" ? entry.source_task_runtime : undefined
                    }
                  />
                  <span className="shrink-0 cursor-pointer text-body font-medium">
                    {entry.actor_name || getActorName(entry.actor_type, entry.actor_id)}
                  </span>
                  <CommentMcpBadge entry={entry} currentUserId={currentUserId} />
                  {isPendingEntry ? (
                    <span className="inline-flex shrink-0 items-center gap-1 text-caption text-muted-foreground">
                      <Loader2 className="h-3 w-3 animate-spin motion-reduce:animate-none" aria-hidden />
                      {t(($) => $.comment.sending)}
                    </span>
                  ) : (
                    <Tooltip>
                      <TooltipTrigger
                        render={
                          <span className="shrink-0 text-label text-muted-foreground cursor-default">
                            {timeAgo(entry.created_at)}
                          </span>
                        }
                      />
                      <TooltipContent side="top">
                        {new Date(entry.created_at).toLocaleString(locale)}
                      </TooltipContent>
                    </Tooltip>
                  )}
                  <PinnedMarker entry={entry} />
                  <SecretBadge issueId={issueId} commentId={entry.id} />

                  <SteerBadge issueId={issueId} entry={entry} />
                  {runsByComment.get(entry.id)?.header}
                  {entry.actor_type === "agent" && entry.source_task_id && (
                    <WakeupSourceChip issueId={issueId} taskId={entry.source_task_id} />
                  )}
                </>
              )}

              {!open && contentPreview && (
                <span className="min-w-0 flex-1 truncate text-label text-muted-foreground">
                  {contentPreview}
                </span>
              )}
              {!open && replyCount > 0 && (
                <span className="shrink-0 text-label text-muted-foreground">
                  {t(($) => $.comment.reply_count, { count: replyCount })}
                </span>
              )}

              {isOptimisticEntry ? (
                <span aria-hidden="true" className="ml-auto h-7 w-0 shrink-0" />
              ) : <div data-comment-actions className="ml-auto flex shrink-0 items-center gap-0.5">
                {open && !deleted && <>
                  {autoFoldEnabled && !editing && !noticeRun && isRootFoldableBody && (isRootBodyExpanded || ((rootHasDraftAnnotations || rootExemptFromAutoFold) && !isRootBodyManuallyCollapsed)) && (
                    <DeferredTooltip
                      content={t(($) => $.comment.fold.collapse_body)}
                      trigger={
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          className={cn("h-7 px-2 text-caption", commentActionClassName)}
                          onClick={() => {
                            anchorCommentTopOnCollapse(entry.id, cardElRef.current);
                            collapseBody(entry.id);
                          }}
                        >
                          <ChevronUp className="h-3.5 w-3.5" aria-hidden />
                          <span>{t(($) => $.comment.fold.collapse_short)}</span>
                        </Button>
                      }
                    />
                  )}
                  {!editing && <QuickEmojiPicker
                    onSelect={(emoji) => onToggleReaction(entry.id, emoji)}
                    ariaLabel={t(($) => $.comment.add_reaction)}
                    align="end"
                    open={reactionOpen}
                    onOpenChange={setReactionOpen}
                    className={buttonVariants({ variant: "ghost", size: "icon-sm", className: commentActionClassName })}
                  />}
                  <DropdownMenu open={rowMenu.menu.open} onOpenChange={rowMenu.onOpenChange}>
                    <DeferredTooltip
                      content={t(($) => $.comment.more_actions)}
                      trigger={
                        <DropdownMenuTrigger
                          render={
                            <Button
                              variant="ghost"
                              size="icon-sm"
                              className={commentActionClassName}
                              aria-label={t(($) => $.comment.more_actions)}
                            >
                              <MoreHorizontal className="h-4 w-4" aria-hidden />
                            </Button>
                          }
                        />
                      }
                    />
                    <DropdownMenuContent
                      align={rowMenu.menu.point ? "start" : "end"}
                      anchor={rowMenu.anchor}
                      finalFocus={afterClose.finalFocus}
                      className="w-auto min-w-44"
                    >
                      <MenuActionGroups groups={menuGroups} primitives={dropdownPrimitives} />
                    </DropdownMenuContent>
                  </DropdownMenu>
                  {confirmDelete && (
                    <DeleteCommentDialog
                      onClose={() => setConfirmDelete(false)}
                      onConfirm={() => onDelete(entry.id)}
                      hasReplies={replyCount > 0}
                    />
                  )}
                </>}
                <DeferredTooltip
                  content={toggleLabel}
                  trigger={
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label={toggleLabel}
                      aria-expanded={open}
                      aria-controls={open ? `root-comment-body-${entry.id}` : undefined}
                      onClick={handleToggle}
                      className={commentActionClassName}
                    >
                      <ChevronRight aria-hidden className={cn("h-3.5 w-3.5 transition-transform motion-reduce:transition-none", open && "rotate-90")} />
                    </Button>
                  }
                />
              </div>}
            </div>
          </StickyHeaderShell>

        {/* Root comment body. Avoid Base UI's Panel here: every mounted panel
            probes computed styles to detect animations, forcing a style
            recalculation across long issue-detail documents. Its id must not
            start with "comment-": timeline lookups resolve the nearest
            `[id^="comment-"]` ancestor to a comment id, so a reading anchor
            taken inside the body would name a comment that does not exist. */}
        {/* Keep the active edit session through collapse, including its save
            base, attachment selections, and pending requests. */}
        {!deleted && (open || editing) && (
          <div ref={bodyRevealRef} id={`root-comment-body-${entry.id}`} hidden={!open} className={cn(COMMENT_CARD_PX, "pb-[var(--comment-card-padding-y,0.75rem)]")}>
            {editing ? (
              <CommentEditForm
                issueId={issueId}
                entry={entry}
                onEdit={onEdit}
                onDone={() => setEditing(false)}
                variant="root"
              />
            ) : !noticeRun && (
              <>
                <CollapsibleCommentBody
                  commentId={entry.id}
                  content={commentVisibleText(entry)}
                  hasDraftAnnotations={rootHasDraftAnnotations}
                  exemptFromAutoFold={rootExemptFromAutoFold || isOpenQuestion(entry)}
                  onOverflowChange={setIsRootFoldableBody}
                  className={ROOT_BODY_INDENT}
                >
                  <div tabIndex={currentUserId ? 0 : undefined} role="group"
                    aria-label={t(($) => $.reply.annotations.source_label, { name: entry.actor_name || getActorName(entry.actor_type, entry.actor_id) })}
                    data-comment-content={entry.id} data-find-unit={entry.id} className="text-body leading-relaxed text-foreground">
                    <CommentBodyContent issueId={issueId} entry={entry} />
                  </div>
                </CollapsibleCommentBody>
                <AttachmentList attachments={entry.attachments} content={commentVisibleText(entry)} className={cn("mt-1.5", ROOT_BODY_INDENT)} />
                <CommentReplyActions
                  issueId={issueId}
                  entry={entry}
                  threadResolved={resolution.kind !== "none"}
                  onUpdateIssue={onUpdateIssue}
                  onResolveToggle={onResolveToggle}
                  className={ROOT_BODY_INDENT}
                />
                <SecretNotice issueId={issueId} commentId={entry.id} className={ROOT_BODY_INDENT} />
                <div className={ROOT_BODY_INDENT}>
                  <SteerReceipts issueId={issueId} entry={entry} />
                  {entry.actor_type === "agent" && entry.source_task_id && (
                    <AppCallChips issueId={issueId} taskId={entry.source_task_id} />
                  )}
                </div>
                {retryableAgentFailureComment(entry) && (
                  <TaskCommentRetryButton
                    issueId={issueId}
                    taskId={entry.source_task_id}
                    className={cn("mt-2", ROOT_BODY_INDENT)}
                  />
                )}
                <FailedCommentRecoveryBar
                  entry={entry}
                  onRetry={onRetryPendingComment}
                  onEdit={onEditPendingComment}
                  onDiscard={onDiscardPendingComment}
                  className={ROOT_BODY_INDENT}
                />
              </>
            )}
            {open && <div className={ROOT_BODY_INDENT}>{runsByComment.get(entry.id)?.inline}</div>}
            {!editing && !isOptimisticEntry && <ReactionBar
              reactions={reactions}
              showPicker={false}
              currentUserId={currentUserId}
              onToggle={(emoji) => onToggleReaction(entry.id, emoji)}
              getActorName={getActorName}
              className={cn("mt-1.5", ROOT_BODY_INDENT)}
            />}
          </div>
        )}
        </div>

        {/* Reserve the resting reply row height while a top-level comment is in
            flight so server confirmation activates the row in place with 0px
            height shift. Failed optimistic entries omit this and show recovery
            actions instead. */}
        {open && isPendingEntry && (
          <div
            data-testid="pending-reply-placeholder"
            aria-hidden="true"
            className={cn(
              "pointer-events-none select-none border-t border-border/50 py-2 opacity-50",
              COMMENT_CARD_PX,
            )}
          >
            <div className="flex items-start gap-2">
              <ActorAvatar
                actorType="member"
                actorId={currentUserId ?? ""}
                size="sm"
                className="mt-0.5 shrink-0"
              />
              <div className="flex min-h-0 flex-1 items-center">
                <div className="min-w-0 flex-1 rich-text-editor text-body">
                  <p className="text-muted-foreground">{t(($) => $.reply.placeholder)}</p>
                </div>
                <div className="-my-1 h-7 shrink-0" />
              </div>
            </div>
          </div>
        )}

        {/* Replies + reply input — rendered OUTSIDE root-section so the root
            header's sticky containing block ends with the body. Gated on `open`
            to mirror the body Panel's collapse visibility. Hidden on optimistic
            entries until the server issues a real comment id. */}
        {open && !isOptimisticEntry && (
          <>
          {replyFolded ? (
            <>
              {/* reply-mode folded: other replies behind a bar, resolution pinned below */}
              {foldedReplies.length > 0 && (
                <div className={cn("border-t border-border/50 py-2", COMMENT_CARD_PX)}>
                  <CommentsFoldBar
                    replies={foldedReplies}
                    onExpand={() => {
                      userExpandedRepliesRef.current = true;
                      onResolvedExpandChange?.(entry.id, true);
                    }}
                  />
                </div>
              )}
              {renderRows()}
            </>
          ) : (
            <>
              {/* reply-mode expanded: a Collapse affordance to fold back */}
              {replyResolutionId != null && onResolvedExpandChange && (
                <button
                  type="button"
                  onClick={() => onResolvedExpandChange(entry.id, false)}
                  data-thread-sticky-bar
                  className={cn("sticky top-0 z-20 flex w-full items-center gap-2 border-t border-border/50 bg-muted py-2 text-left text-body text-muted-foreground transition-colors cursor-pointer hover:bg-accent hover:text-accent-foreground", COMMENT_CARD_PX)}
                  aria-label={t(($) => $.comment.resolve.collapse)}
                >
                  <ListChevronsDownUp className="h-3.5 w-3.5" />
                  {t(($) => $.comment.resolve.collapse)}
                </button>
              )}
              {/* Replies — chronological; the resolution keeps its place with a badge */}
              {renderRows()}

              {/* Reply input */}
              <div className={cn("border-t border-border/50 py-2", COMMENT_CARD_PX)}>
                <ReplyInput
                  handleRef={replyBoxRef}
                  issueId={issueId}
                  parentId={replyTargetId}
                  targetMissing={replyTargetMissing}
                  annotationComposer={annotation.composer}
                  annotationsHeld={!!questionId}
                  placeholder={t(($) => $.reply.placeholder)}
                  size="sm"
                  avatarType="member"
                  avatarId={currentUserId ?? ""}
                  draftKey={threadDraftKey}
                  onEditAnnotation={(id) => annotation.editAnnotation(id, true)}
                  steerByDefault={steerThreadRunByDefault}
                  onSubmit={(content, attachmentIds, suppressAgentIds, steerTaskIds, attachments, ...routingArgs) => {
                    // The popup can save the first annotation and submit in the same event.
                    const targetId = (sendsAnnotations && useCommentDraftStore.getState().drafts[threadDraftKey]?.replyTarget?.commentId) || entry.id;
                    if (isReplyTargetMissing(targetId)) return Promise.resolve(false);
                    return attachments?.length || routingArgs.length
                      ? onReply(targetId, content, attachmentIds, suppressAgentIds, steerTaskIds, attachments, ...routingArgs)
                      : onReply(targetId, content, attachmentIds, suppressAgentIds, steerTaskIds);
                  }}
                  optimistic
                  onOptimisticSend={onReplyAccepted ? () => {
                    const latest = usePendingCommentsStore.getState().byIssue[issueId]?.at(-1);
                    onReplyAccepted(latest?.clientId ?? entry.id, entry.id);
                  } : undefined}
                  onAccepted={expandBody}
                />
              </div>
            </>
          )}
          </>
        )}
    </Card>
    </QuestionAnnotationsProvider>
  );
}

// Memoized so a long timeline (e.g. Inbox-embedded IssueDetail with thousands
// of comments) does not re-render every card on each parent state update or
// WS-driven cache refresh. Default shallow comparison is sufficient: the
// timeline grouping is useMemo'd in issue-detail.tsx (stable Map ref), and
// every callback is stabilized via useCallback in use-issue-timeline.ts.
const CommentCard = memo(CommentCardImpl);

export { CommentCard, type CommentCardProps };

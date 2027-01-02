"use client";

import { useEffect, useRef, useCallback, useMemo } from "react";
import type { CommentRoutingArgs } from "../../issues/components/comment-runtime-originator";
import {
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import type { QueryClient } from "@tanstack/react-query";
import type {
  Attachment,
  Comment,
  CommentTriggerPreview,
  TimelineEntry,
  Reaction,
} from "@multica/core/types";
import type {
  CommentCreatedPayload,
  CommentUpdatedPayload,
  CommentDeletedPayload,
  CommentResolvedPayload,
  CommentUnresolvedPayload,
  ActivityCreatedPayload,
  ReactionAddedPayload,
  ReactionRemovedPayload,
} from "@multica/core/types";
import {
  issueTimelineOptions,
  issueCommentThreadOptions,
  issueKeys,
} from "@multica/core/issues/queries";
import {
  useCreateComment,
  useUpdateComment,
  useDeleteComment,
  useResolveComment,
  usePinComment,
  useToggleCommentReaction,
} from "@multica/core/issues/mutations";
import { commentToTimelineEntry, mergeCommentThread } from "@multica/core/issues/comment-thread";
import { sortTimelineEntriesAsc } from "@multica/core/issues/timeline-sort";
import {
  unhandledCommentTriggerOutcomes,
  mentionLabelsByTarget,
} from "@multica/core/issues/comment-trigger-outcomes";
import { useWSEvent } from "@multica/core/realtime";
import { removeCommentSubtree } from "@multica/core/issues/comment-deletion";
import { useCommentBodyFoldStore, useCommentDraftStore } from "@multica/core/issues/stores";
import {
  mergeTimelineWithPendingComments,
  selectPendingComments,
  usePendingCommentsStore,
} from "@multica/core/issues/stores/pending-comments-store";
import { toast } from "sonner";
import { useLocale, useT } from "../../i18n";
import { commentWriteErrorMessage } from "../comment-write-error";
import { blockedShortReasonLabel, implicitRefusalSource, implicitRefusalToast } from "../blocked-trigger-copy";
import { composerFocusFor, replyComposerFocusFor } from "../components/composer-focus";

type TLCache = TimelineEntry[];


function acceptsCommentRevision(
  current: TimelineEntry,
  incoming: Comment,
): boolean {
  return (
    current.revision === undefined ||
    (incoming.revision !== undefined && incoming.revision >= current.revision)
  );
}

function applyCommentSnapshot(
  qc: QueryClient,
  issueId: string,
  comment: Comment,
) {
  let missingRevision = false;
  qc.setQueryData<TLCache>(issueKeys.timeline(issueId), (old) =>
    old?.map((entry) => {
      if (entry.id !== comment.id) return entry;
      if (entry.revision !== undefined && comment.revision === undefined) {
        missingRevision = true;
        return entry;
      }
      return acceptsCommentRevision(entry, comment)
        ? {
            ...commentToTimelineEntry(comment),
            actor_name: entry.actor_name,
            actor_avatar_url: entry.actor_avatar_url,
            source_task_runtime:
              comment.source_task_runtime ?? entry.source_task_runtime,
          }
        : entry;
    }),
  );
  if (missingRevision) {
    // During a rolling deployment, an old server may emit an unversioned
    // snapshot after this cache has already observed a versioned one. Never
    // overwrite the ordered value; refetch from the authoritative API instead.
    qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
  }
}

function appendTimelineEntry(
  qc: QueryClient,
  issueId: string,
  entry: TimelineEntry,
) {
  const queryKey = issueKeys.timeline(issueId);
  const fetching =
    typeof qc.isFetching === "function" &&
    qc.isFetching({ queryKey, exact: true }) > 0;
  let missingCache = false;
  qc.setQueryData<TLCache>(queryKey, (old) => {
    if (!old) {
      missingCache = true;
      return old;
    }
    if (old.some((e) => e.id === entry.id)) return old;
    return sortTimelineEntriesAsc([...old, entry]);
  });
  if (missingCache) {
    // Do not seed a 1-entry stub when the full timeline has not loaded yet:
    // cancel any in-flight initial load (which may predate this event) and
    // refetch the authoritative timeline instead.
    void Promise.resolve(qc.cancelQueries({ queryKey, exact: true })).then(() =>
      qc.invalidateQueries({ queryKey, exact: true }),
    );
    return;
  }
  if (fetching) {
    // An HTTP listTimeline fetch that started before this event committed is
    // still in flight; its older response would overwrite this entry when it
    // resolves. Invalidate so TanStack cancels it and fetches post-event state.
    qc.invalidateQueries({ queryKey, exact: true });
  }
}

export function useIssueTimeline(issueId: string, userId?: string, focusCommentId?: string) {
  const { t } = useT("issues");
  const locale = useLocale();
  const qc = useQueryClient();

  const query = useQuery(issueTimelineOptions(issueId));
  const { data, isLoading: loading, dataUpdatedAt } = query;

  const needsThread = !!focusCommentId && !loading && !data?.some((entry) => entry.id === focusCommentId);
  const threadQuery = useQuery({
    ...issueCommentThreadOptions(issueId, focusCommentId ?? ""),
    enabled: needsThread,
  });
  useEffect(() => {
    if (threadQuery.error && needsThread) toast.error(t(($) => $.detail.load_failed));
  }, [threadQuery.error, needsThread, t]);
  const pendingComments = usePendingCommentsStore(
    useMemo(() => selectPendingComments(issueId), [issueId]),
  );
  const serverTimeline = useMemo<TimelineEntry[]>(
    () => mergeCommentThread(data ?? [], threadQuery.data ?? []),
    [data, threadQuery.data],
  );
  const timeline = useMemo<TimelineEntry[]>(
    () => mergeTimelineWithPendingComments(serverTimeline, pendingComments),
    [serverTimeline, pendingComments],
  );

  // Stable mutation handles. TanStack v5 returns a fresh result wrapper from
  // useMutation per render, but the inner mutateAsync / mutate functions are
  // stable. Pull just those so the useCallback identities downstream don't
  // flip on every parent re-render — listing the whole mutation object would
  // defeat React.memo on CommentCard.
  const { mutateAsync: createComment } = useCreateComment(issueId);
  const { mutateAsync: updateComment } = useUpdateComment(issueId);
  const { mutateAsync: deleteCommentAsync } = useDeleteComment(issueId);
  const { mutateAsync: resolveCommentAsync } = useResolveComment(issueId);
  const { mutateAsync: pinCommentAsync } = usePinComment(issueId);
  const { mutate: toggleCommentReaction } = useToggleCommentReaction(issueId);

  // --- WS event handlers ---
  // Reconnect recovery lives in useRealtimeSync, for every issue at once.

  useWSEvent(
    "comment:created",
    useCallback(
      (payload: unknown) => {
        const { comment } = payload as CommentCreatedPayload;
        if (comment.issue_id !== issueId) return;
        // Reconcile any matching optimistic pending bubble before appending so
        // the server entry replaces it in place with zero duplicate flash.
        const matchedClientId = usePendingCommentsStore.getState().matchIncomingComment(issueId, comment);
        if (matchedClientId) {
          const foldStore = useCommentBodyFoldStore.getState();
          if (foldStore.expandedIds.has(matchedClientId)) {
            foldStore.expand(comment.id, { instant: true });
          }
        }
        appendTimelineEntry(qc, issueId, commentToTimelineEntry(comment));
      },
      [qc, issueId],
    ),
  );

  useWSEvent(
    "comment:updated",
    useCallback(
      (payload: unknown) => {
        const { comment } = payload as CommentUpdatedPayload;
        if (comment.issue_id !== issueId) return;
        applyCommentSnapshot(qc, issueId, comment);
      },
      [qc, issueId],
    ),
  );

  // Granular handlers for comment:resolved / comment:unresolved. The payload
  // carries the full Comment with the new resolved_at/resolved_by_* fields,
  // which `commentToTimelineEntry` already preserves, so the existing
  // entry can simply be replaced in place. Without these handlers the only
  // path that updated the cache was `useRealtimeSync`'s global invalidate,
  // which forces a full timeline refetch and busts every CommentCard memo.
  useWSEvent(
    "comment:resolved",
    useCallback(
      (payload: unknown) => {
        const { comment } = payload as CommentResolvedPayload;
        if (comment.issue_id !== issueId) return;
        applyCommentSnapshot(qc, issueId, comment);
      },
      [qc, issueId],
    ),
  );

  useWSEvent(
    "comment:unresolved",
    useCallback(
      (payload: unknown) => {
        const { comment } = payload as CommentUnresolvedPayload;
        if (comment.issue_id !== issueId) return;
        applyCommentSnapshot(qc, issueId, comment);
      },
      [qc, issueId],
    ),
  );

  useWSEvent(
    "comment:deleted",
    useCallback(
      (payload: unknown) => {
        const { comment_id, issue_id } = payload as CommentDeletedPayload;
        if (issue_id !== issueId) return;
        // A comment with replies is tombstoned (comment:updated), never
        // removed, so any cached reply of a removed comment is stale: older
        // servers cascaded the delete to every descendant.
        qc.setQueryData<TLCache>(issueKeys.timeline(issueId), (old) =>
          old ? removeCommentSubtree(old, comment_id) : old,
        );
      },
      [qc, issueId],
    ),
  );

  useWSEvent(
    "activity:created",
    useCallback(
      (payload: unknown) => {
        const p = payload as ActivityCreatedPayload;
        if (p.issue_id !== issueId) return;
        const entry = p.entry;
        if (!entry || !entry.id) return;
        appendTimelineEntry(qc, issueId, entry);
      },
      [qc, issueId],
    ),
  );

  useWSEvent(
    "reaction:added",
    useCallback(
      (payload: unknown) => {
        const { reaction, issue_id, comment_revision } = payload as ReactionAddedPayload;
        if (issue_id !== issueId) return;
        let missingRevision = false;
        qc.setQueryData<TLCache>(issueKeys.timeline(issueId), (old) =>
          old?.map((e) => {
            if (e.id !== reaction.comment_id) return e;
            if (comment_revision === undefined && e.revision !== undefined) {
              missingRevision = true;
              return e;
            }
            if (
              comment_revision !== undefined &&
              e.revision !== undefined &&
              comment_revision < e.revision
            ) return e;
            const existing = e.reactions ?? [];
            if (existing.some((r) => r.id === reaction.id)) return e;
            const sameActorIdx = existing.findIndex(
              (r) =>
                r.emoji === reaction.emoji &&
                r.actor_type === reaction.actor_type &&
                r.actor_id === reaction.actor_id,
            );
            const nextReactions =
              sameActorIdx !== -1
                ? existing.map((r, i) => (i === sameActorIdx ? reaction : r))
                : [...existing, reaction];
            return {
              ...e,
              revision: comment_revision ?? e.revision,
              reactions: nextReactions,
            };
          }),
        );
        if (missingRevision) {
          qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
        }
      },
      [qc, issueId],
    ),
  );

  useWSEvent(
    "reaction:removed",
    useCallback(
      (payload: unknown) => {
        const p = payload as ReactionRemovedPayload;
        if (p.issue_id !== issueId) return;
        let missingRevision = false;
        qc.setQueryData<TLCache>(issueKeys.timeline(issueId), (old) =>
          old?.map((e) => {
            if (e.id !== p.comment_id) return e;
            if (p.comment_revision === undefined && e.revision !== undefined) {
              missingRevision = true;
              return e;
            }
            if (
              p.comment_revision !== undefined &&
              e.revision !== undefined &&
              p.comment_revision < e.revision
            ) return e;
            return {
              ...e,
              revision: p.comment_revision ?? e.revision,
              reactions: (e.reactions ?? []).filter(
                (r) =>
                  !(
                    r.emoji === p.emoji &&
                    r.actor_type === p.actor_type &&
                    r.actor_id === p.actor_id
                  ),
              ),
            };
          }),
        );
        if (missingRevision) {
          qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
        }
      },
      [qc, issueId],
    ),
  );

  // --- Mutation functions ---

  // The comment saved, but a mention did not clearly trigger (blocked, or an
  // unknown/future status we must not assume succeeded). Warn instead of a
  // silent no-op (MUL-4525 §2): the comment IS posted, but N explicitly-named
  // targets were not triggered.
  const warnUnhandledTriggers = useCallback(
    (triggerOutcomes: unknown, content?: string) => {
      const unhandled = unhandledCommentTriggerOutcomes(triggerOutcomes);
      if (unhandled.length === 0) return;
      // Name the target when a single mention was refused — the posted comment's
      // markup carries the label the user typed (the wire outcome omits it for
      // enumeration-safety). Several refusals fall back to a count.
      if (unhandled.length === 1) {
        const outcome = unhandled[0]!;
        // An implicit refusal repeats on every comment of someone who may only
        // want to talk to people here, so it is told once: by the composer's
        // chip, or by this toast when it was sent before the preview answered.
        const source = implicitRefusalSource(outcome);
        if (source) {
          const previewed = qc
            .getQueriesData<CommentTriggerPreview>({ queryKey: issueKeys.commentTriggerPreview(issueId) })
            .some(([, preview]) =>
              preview?.blocked?.some((b) => b.target_id === outcome.target_id && b.source === source),
            );
          if (!previewed) toast.warning(implicitRefusalToast(source, t));
          return;
        }
        const name = mentionLabelsByTarget(content ?? "").get(
          `${outcome.target_type}:${outcome.target_id}`,
        );
        if (name) {
          toast.warning(
            t(($) => $.comment.posted_partial_trigger_named, {
              name,
              reason: blockedShortReasonLabel(outcome.reason_code, t),
            }),
          );
          return;
        }
      }
      toast.warning(
        t(($) => $.comment.posted_partial_trigger, { count: unhandled.length }),
      );
    },
    [qc, issueId, t],
  );

  const submitComment = useCallback(
    async (
      content: string,
      attachmentIds?: string[],
      suppressAgentIds?: string[],
      steerTaskIds?: string[],
      attachments?: Attachment[],
      ...routingArgs: CommentRoutingArgs
    ): Promise<string | false> => {
      if (!content.trim() || !userId) return false;
      const [requesterRuntimeAgentIds, runtimeSourceTaskIds] = routingArgs;
      try {
        const comment = await createComment({
          content,
          attachmentIds,
          attachments,
          suppressAgentIds,
          steerTaskIds,
          authorId: userId,
          requesterRuntimeAgentIds,
          runtimeSourceTaskIds,
        });
        warnUnhandledTriggers(comment?.trigger_outcomes, comment?.content);
        return comment.id;
      } catch (err) {
        toast.error(commentWriteErrorMessage(err, t, t(($) => $.comment.send_failed), locale));
        return false;
      }
    },
    [userId, createComment, warnUnhandledTriggers, t, locale],
  );

  const submitReply = useCallback(
    async (
      parentId: string,
      content: string,
      attachmentIds?: string[],
      suppressAgentIds?: string[],
      steerTaskIds?: string[],
      attachments?: Attachment[],
      ...routingArgs: CommentRoutingArgs
    ): Promise<string | false> => {
      if (!content.trim() || !userId) return false;
      const [requesterRuntimeAgentIds, runtimeSourceTaskIds] = routingArgs;
      void attachmentIds;
      void suppressAgentIds;
      void steerTaskIds;
      try {
        const comment = await createComment({
          content,
          type: "comment",
          parentId,
          attachmentIds,
          attachments,
          suppressAgentIds,
          steerTaskIds,
          authorId: userId,
          requesterRuntimeAgentIds,
          runtimeSourceTaskIds,
        });
        warnUnhandledTriggers(comment?.trigger_outcomes, comment?.content);
        return comment.id;
      } catch (err) {
        toast.error(commentWriteErrorMessage(err, t, t(($) => $.comment.send_reply_failed), locale));
        return false;
      }
    },
    [userId, createComment, warnUnhandledTriggers, t, locale],
  );

  const retryPendingComment = useCallback(
    async (clientId: string) => {
      if (!userId) return;
      const pending = usePendingCommentsStore.getState().getById(issueId, clientId);
      if (!pending || pending.status !== "failed") return;
      try {
        const comment = await createComment({
          content: pending.content,
          type: pending.type,
          parentId: pending.parentId ?? undefined,
          attachmentIds: pending.attachmentIds,
          attachments: pending.attachments,
          suppressAgentIds: pending.suppressAgentIds,
          steerTaskIds: pending.steerTaskIds,
          clientId,
          idempotencyKey: pending.idempotencyKey,
          authorId: userId,
        });
        warnUnhandledTriggers(comment?.trigger_outcomes, comment?.content);
      } catch (err) {
        toast.error(
          commentWriteErrorMessage(
            err,
            t,
            pending.parentId
              ? t(($) => $.comment.send_reply_failed)
              : t(($) => $.comment.send_failed),
            locale,
          ),
        );
      }
    },
    [issueId, userId, createComment, warnUnhandledTriggers, t, locale],
  );

  const editPendingComment = useCallback(
    (clientId: string) => {
      const pending = usePendingCommentsStore.getState().getById(issueId, clientId);
      if (!pending) return;
      const draftStore = useCommentDraftStore.getState();
      if (pending.parentId) {
        // Resolve the thread root id so the reply draft lands in the right ReplyInput.
        const byId = new Map(timelineRef.current.map((entry) => [entry.id, entry]));
        let rootId = pending.parentId;
        const seen = new Set<string>();
        let cur = byId.get(rootId);
        while (cur?.parent_id && byId.has(cur.parent_id) && !seen.has(cur.id)) {
          seen.add(cur.id);
          rootId = cur.parent_id;
          cur = byId.get(cur.parent_id);
        }
        const draftKey = `reply:${issueId}:${rootId}` as const;
        draftStore.setDraft(draftKey, pending.content);
        if (pending.attachments.length > 0) {
          draftStore.setAttachments(draftKey, pending.attachments);
        }
        replyComposerFocusFor(draftKey)?.();
      } else {
        const draftKey = `new:${issueId}` as const;
        draftStore.setDraft(draftKey, pending.content);
        if (pending.attachments.length > 0) {
          draftStore.setAttachments(draftKey, pending.attachments);
        }
        composerFocusFor(issueId)?.();
      }
      usePendingCommentsStore.getState().remove(issueId, clientId);
    },
    [issueId],
  );

  const discardPendingComment = useCallback(
    (clientId: string) => {
      usePendingCommentsStore.getState().remove(issueId, clientId);
    },
    [issueId],
  );

  const editComment = useCallback(
    async (commentId: string, content: string, attachmentIds: string[], suppressAgentIds?: string[], contentBase?: string, ...routingArgs: CommentRoutingArgs) => {
      const [requesterRuntimeAgentIds, runtimeSourceTaskIds] = routingArgs;
      const comment = await updateComment({
        commentId,
        content,
        attachmentIds,
        suppressAgentIds,
        contentBase,
        requesterRuntimeAgentIds,
        runtimeSourceTaskIds,
      });
      warnUnhandledTriggers(comment?.trigger_outcomes, comment?.content);
    },
    [updateComment, warnUnhandledTriggers],
  );

  const deleteComment = useCallback(
    async (commentId: string) => {
      try {
        await deleteCommentAsync(commentId);
      } catch (err) {
        toast.error(
          err instanceof Error && err.message
            ? err.message
            : t(($) => $.comment.delete_failed),
        );
      }
    },
    [deleteCommentAsync, t],
  );

  const toggleResolveComment = useCallback(
    async (commentId: string, resolved: boolean) => {
      try {
        await resolveCommentAsync({ commentId, resolved });
      } catch (err) {
        toast.error(
          err instanceof Error && err.message
            ? err.message
            : resolved
              ? t(($) => $.comment.resolve.resolve_failed)
              : t(($) => $.comment.resolve.unresolve_failed),
        );
      }
    },
    [resolveCommentAsync, t],
  );

  const togglePinComment = useCallback(
    async (commentId: string, pinned: boolean) => {
      try {
        await pinCommentAsync({ commentId, pinned });
      } catch (err) {
        toast.error(
          err instanceof Error && err.message
            ? err.message
            : pinned
              ? t(($) => $.comment.pin.pin_failed)
              : t(($) => $.comment.pin.unpin_failed),
        );
      }
    },
    [pinCommentAsync, t],
  );

  // toggleReaction reads from refs/cache so its identity does not change with
  // every WS event. Without this every memoized CommentCard down-tree would
  // re-render on each timeline mutation, defeating the React.memo cost
  // savings on long timelines (#1968). Optimistic toggles are written
  // synchronously into the timeline cache by useToggleCommentReaction.
  const timelineRef = useRef(timeline);
  const qcRef = useRef(qc);
  useEffect(() => {
    timelineRef.current = timeline;
  }, [timeline]);
  useEffect(() => {
    qcRef.current = qc;
  }, [qc]);

  const toggleReaction = useCallback(
    async (commentId: string, emoji: string) => {
      if (!userId) return;
      const client = qcRef.current;
      let entry: { reactions?: Reaction[] } | undefined = client
        .getQueryData<TLCache>(issueKeys.timeline(issueId))
        ?.find((e) => e.id === commentId);
      if (!entry && typeof client.getQueriesData === "function") {
        const threadCaches = client.getQueriesData<Comment[]>({
          queryKey: [...issueKeys.timeline(issueId), "thread"],
        });
        for (const [, comments] of threadCaches) {
          const match = comments?.find((c) => c.id === commentId);
          if (match) {
            entry = match;
            break;
          }
        }
      }
      if (!entry) {
        entry = timelineRef.current.find((e) => e.id === commentId);
      }
      const existing: Reaction | undefined = (entry?.reactions ?? []).find(
        (r) =>
          r.emoji === emoji &&
          r.actor_type === "member" &&
          r.actor_id === userId,
      );
      toggleCommentReaction({ commentId, emoji, existing, actorId: userId });
    },
    [userId, issueId, toggleCommentReaction],
  );

  return {
    timeline,
    loading: loading || (needsThread && threadQuery.isPending),
    error: query.error,
    refetch: query.refetch,
    fetching: query.isFetching,
    /**
     * When the cached timeline was last written (Query's `dataUpdatedAt`).
     * Lets a caller tell whether `timeline` already reflects a read it
     * started; `loading` cannot, as it is false while cached data refreshes.
     */
    dataUpdatedAt,
    submitComment,
    submitReply,
    retryPendingComment,
    editPendingComment,
    discardPendingComment,
    editComment,
    deleteComment,
    toggleResolveComment,
    togglePinComment,
    toggleReaction,
  };
}

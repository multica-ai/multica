/**
 * Comment creation mutation. Mirrors the optimistic + invalidate pattern of
 * apps/mobile/data/mutations/inbox.ts:17 — operates on the flat
 * `TimelineEntry[]` timeline cache (ASC, oldest first; server-side
 * pagination was dropped in #2322).
 *
 * Optimistic strategy:
 *   - Cancel timeline refetches.
 *   - Snapshot the current cache.
 *   - Append a synthetic comment-typed TimelineEntry to the end of the list
 *     (newest position, since the array is ASC).
 *   - On error: roll back to the snapshot.
 *   - On settled: invalidate so the server's real comment row replaces the
 *     synthetic one (real id, real created_at).
 */
import { useMutation, useQueryClient } from "@tanstack/react-query";
import type {
  Comment,
  AgentQuestionAnswerItem,
  CreateIssueRequest,
  Issue,
  IssueReaction,
  IssueStatus,
  Label,
  Reaction,
  TimelineEntry,
  UpdateIssueRequest,
} from "@multica/core/types";
import type { AppConfigResponse } from "@multica/core/api/schemas";
import {
  applyCommentDeletion,
  removeCommentSubtree,
} from "@multica/core/issues/comment-deletion";
import { api } from "@/data/api";
import { isBuiltInIssueStatus, statusCategoryOfKey } from "@/lib/issue-status";
import { appConfigOptions } from "@/data/queries/billing";
import { issueKeys } from "@/data/queries/issues";
import { inboxKeys } from "@/data/queries/inbox";
import { useAuthStore } from "@/data/auth-store";
import { useWorkspaceStore } from "@/data/workspace-store";
import { useFailedCommentsStore } from "@/data/stores/failed-comments-store";
import {
  createIdempotencyKey,
  isSameComment,
  type CommentRequest,
} from "@/lib/comment-idempotency";
import { shouldAcceptServerRevision } from "@/data/revision";
import {
  advanceCommentRevision,
  appendTimelineEntry,
  invalidateIssueOwnerProjections,
  onIssueAuxiliaryRevision,
  reconcileIssueFullSnapshotRevision,
  commentToTimelineEntry,
  patchIssueLabels,
  replaceCommentTimelineEntry,
} from "@/data/realtime/issue-ws-updaters";
import {
  refreshInboxList,
  refreshInboxUnreadSummary,
} from "@/data/realtime/inbox-ws-updaters";

export type ToggleCommentReactionVars = {
  commentId: string;
  emoji: string;
  /** Pass the existing Reaction from the entry to indicate this is a remove.
   *  Undefined means "add". Mirrors web's ToggleCommentReactionVars shape so
   *  call sites stay portable across clients. */
  existing?: Reaction;
};

export type ToggleIssueReactionVars = {
  emoji: string;
  /** See above. */
  existing?: IssueReaction;
};

export type CreateCommentVars = {
  content: string;
  /** When set, the new comment is a threaded reply to this comment id. */
  parentId?: string;
  /** Attachment ids previously returned by `useFileAttach.pickAndUpload*`,
   *  filtered by the caller to only those whose `url` is still referenced
   *  in `content`. The server re-parents each attachment from issue-scoped
   *  to comment-scoped so a `DELETE /comment/:id` cascades the attachments
   *  too. Mirrors web's `CommentInput.handleSubmit` `activeIds` derivation
   *  (`packages/views/issues/components/comment-input.tsx:76-78`). */
  attachmentIds?: string[];
  /** One per comment; every attempt to send it reuses the key. Never the
   *  `optimistic-*` id, which is a timestamp and changes on each attempt. */
  idempotencyKey: string;
};

/** idempotencyKey → the send of it that has not settled. */
const commentSendsInFlight = new Map<string, Promise<Comment>>();

/**
 * Sends a comment, or joins the send of the same key that has not settled, so
 * one comment never has two sends racing. Registered here rather than in the
 * mutationFn, which does not run until onMutate is done and, offline, until
 * the network is back.
 */
export function sendComment(
  { mutateAsync }: Pick<ReturnType<typeof useCreateComment>, "mutateAsync">,
  vars: CreateCommentVars,
): Promise<Comment> {
  const key = vars.idempotencyKey;
  const inFlight = commentSendsInFlight.get(key);
  if (inFlight) return inFlight;
  const send = mutateAsync(vars).finally(() => commentSendsInFlight.delete(key));
  commentSendsInFlight.set(key, send);
  return send;
}

export function useCreateComment(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const userId = useAuthStore((s) => s.user?.id ?? null);

  return useMutation({
    mutationFn: ({ content, parentId, attachmentIds, idempotencyKey }: CreateCommentVars) =>
      api.createComment(issueId, content, { parentId, attachmentIds, idempotencyKey }),
    onMutate: async ({ content, parentId }) => {
      const key = issueKeys.timeline(wsId, issueId);
      await qc.cancelQueries({ queryKey: key });
      const prev = qc.getQueryData<TimelineEntry[]>(key);
      if (!userId) return { prev, key, optimistic: null };

      const optimisticId = `optimistic-${Date.now()}`;
      const optimistic: TimelineEntry = {
        type: "comment",
        id: optimisticId,
        actor_type: "member",
        actor_id: userId,
        content,
        parent_id: parentId ?? null,
        created_at: new Date().toISOString(),
        updated_at: new Date().toISOString(),
        comment_type: "comment",
        reactions: [],
        attachments: [],
      };

      // ASC list: new comment goes to the end (newest position on screen).
      qc.setQueryData<TimelineEntry[]>(key, (old) =>
        old ? [...old, optimistic] : [optimistic],
      );

      return { prev, key, optimistic };
    },
    onError: (err, vars, ctx) => {
      // Deliberately do NOT roll back here — the optimistic entry stays in
      // the cache so the user sees an inline "Failed · Retry · Discard"
      // affordance instead of having their typed comment vanish into a
      // toast. The matching failed-comments store entry carries the
      // payload needed to re-fire the same submission. Note: this is the
      // only mutation in the issues file that intentionally avoids
      // rollback — every other path treats error as "undo the optimism".
      if (ctx?.optimistic) {
        const optimistic = ctx.optimistic;
        // A `comment:created` broadcast with the same author, reply target
        // and content can arrive before the POST fails and replace this row
        // (`appendCreatedComment`). Put the row back so the failed send
        // still has Retry / Discard; the broadcast comment stays as well.
        // Re-insert in timeline order: comments may have arrived meanwhile.
        if (wsId) appendTimelineEntry(qc, wsId, issueId, optimistic);
        useFailedCommentsStore.getState().markFailed(optimistic.id, {
          content: vars.content,
          parentId: vars.parentId,
          attachmentIds: vars.attachmentIds,
          idempotencyKey: vars.idempotencyKey,
          error: err instanceof Error ? err.message : "Send failed",
        });
      }
    },
    // Invalidate only on success — the failed-comment path needs the cache
    // to keep its optimistic entry so the inline retry UI has something to
    // render against. The success refetch replaces the synthetic id with
    // the server-issued one (same ASC bottom position).
    onSuccess: (comment, _vars, ctx) => {
      if (wsId) {
        onIssueAuxiliaryRevision(qc, wsId, issueId, comment.issue_revision);
      }
      // Swap the optimistic row for the saved comment now, so it does not
      // linger next to it when comment:created already arrived or the refetch
      // below fails. A replayed key returns the same comment for every send of
      // it, so drop the row instead when that comment is already shown.
      const optimisticId = ctx?.optimistic?.id;
      if (optimisticId && comment.id) {
        qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(wsId, issueId), (old) => {
          if (!old) return old;
          if (old.some((e) => e.type === "comment" && e.id === comment.id)) {
            return old.filter((e) => e.id !== optimisticId);
          }
          return old.map((e) =>
            e.id === optimisticId ? commentToTimelineEntry(comment) : e,
          );
        });
      }
      qc.invalidateQueries({
        queryKey: issueKeys.timeline(wsId, issueId),
      });
    },
  });
}

/**
 * Prepares a comment sent from the composer. `restored` is the send whose
 * text the composer put back after it failed; any other send passes `null`.
 *
 * Sending that restored text unchanged is the same comment, so it keeps the
 * key: while that key's send has not settled (a Retry tapped on the failed
 * row) `sendComment` joins it instead of sending again; while it has a failed
 * row, the resend replaces the row instead of stacking another. Once
 * neither holds (the row was retried or discarded) the key is spent, and any
 * other text was never that comment — both get a new key.
 */
export function prepareComposerComment(
  qc: ReturnType<typeof useQueryClient>,
  wsId: string | null,
  issueId: string,
  restored: CreateCommentVars | null,
  request: CommentRequest,
): CreateCommentVars {
  if (restored && isSameComment(restored, request)) {
    const key = restored.idempotencyKey;
    if (commentSendsInFlight.has(key)) return restored;
    const failedRows = Object.entries(useFailedCommentsStore.getState().failed).filter(
      ([, failed]) => failed.idempotencyKey === key,
    );
    if (wsId && failedRows.length > 0) {
      for (const [failedId] of failedRows) discardFailedComment(qc, wsId, issueId, failedId);
      return restored;
    }
  }
  return { ...request, idempotencyKey: createIdempotencyKey() };
}

/**
 * Drop a failed-but-still-rendered optimistic comment from both the cache
 * and the failed-comments store. Mirrors the Discard half of the inline
 * "Failed · Retry · Discard" affordance on a failed CommentBody.
 */
export function discardFailedComment(
  qc: ReturnType<typeof useQueryClient>,
  wsId: string,
  issueId: string,
  optimisticId: string,
) {
  qc.setQueryData<TimelineEntry[]>(
    issueKeys.timeline(wsId, issueId),
    (old) => (old ? old.filter((e) => e.id !== optimisticId) : old),
  );
  useFailedCommentsStore.getState().clear(optimisticId);
}

/**
 * Toggle a reaction on a comment. Cache target is the timeline infinite
 * query — comment reactions ride on `TimelineEntry.reactions[]` inside each
 * page.entries, so no separate query is involved.
 *
 * Optimistic strategy mirrors useCreateComment: cancel → snapshot → mutate
 * cache → on error rollback → on settle invalidate (so the synthetic
 * reaction id is replaced by the server's real id).
 *
 * Argument shape mirrors web's `ToggleCommentReactionVars` so the eventual
 * migration to the web pattern (useMutationState-derived optimistic state,
 * once WS lands) does not require changing trigger code.
 */
export function useToggleCommentReaction(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const userId = useAuthStore((s) => s.user?.id ?? null);

  return useMutation({
    mutationKey: ["toggleCommentReaction", issueId] as const,
    mutationFn: async ({
      commentId,
      emoji,
      existing,
    }: ToggleCommentReactionVars) => {
      if (existing) {
        await api.removeReaction(commentId, emoji);
        return null;
      }
      return api.addReaction(commentId, emoji);
    },
    onMutate: async ({ commentId, emoji, existing }) => {
      const key = issueKeys.timeline(wsId, issueId);
      await qc.cancelQueries({ queryKey: key });
      const prev = qc.getQueryData<TimelineEntry[]>(key);
      if (!userId) return { prev, key };

      qc.setQueryData<TimelineEntry[]>(key, (old) => {
        if (!old) return old;
        return old.map((entry) => {
          if (entry.id !== commentId) return entry;
          const reactions = entry.reactions ?? [];
          if (existing) {
            return {
              ...entry,
              reactions: reactions.filter((r) => r.id !== existing.id),
            };
          }
          const optimistic: Reaction = {
            id: `optimistic-${emoji}-${Date.now()}`,
            comment_id: commentId,
            actor_type: "member",
            actor_id: userId,
            emoji,
            created_at: new Date().toISOString(),
          };
          return { ...entry, reactions: [...reactions, optimistic] };
        });
      });
      return { prev, key };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prev !== undefined && ctx.key) {
        qc.setQueryData(ctx.key, ctx.prev);
      }
    },
    onSuccess: (reaction, vars) => {
      if (reaction && wsId) {
        advanceCommentRevision(
          qc,
          wsId,
          issueId,
          vars.commentId,
          reaction.comment_revision,
        );
      }
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: issueKeys.timeline(wsId, issueId) });
    },
  });
}

/**
 * Whether the server keeps a deleted comment's replies (#8296). Older servers
 * omit `comment_delete_keep_replies_supported` and delete the replies too, so
 * anything but an explicit `true` — including a config that has not loaded —
 * fails closed. Shared by the confirm copy and `useDeleteComment`.
 */
export function commentDeleteKeepsReplies(
  config: AppConfigResponse | undefined,
): boolean {
  return config?.comment_delete_keep_replies_supported === true;
}

/**
 * Delete a comment. On a server that declares
 * `comment_delete_keep_replies_supported`, only that comment goes (#8296): one
 * with replies stays as a tombstone so they keep their parent. Older servers
 * delete the replies too. Not optimistic — which outcome applies depends on
 * replies only the server sees for certain. Once it confirms, mirror its
 * outcome with the same pure helpers web uses (`useDeleteComment` in
 * packages/core/issues/mutations.ts); realtime events and the settle refetch
 * reconcile the rest.
 */
export function useDeleteComment(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);

  return useMutation({
    // The capability is read when the delete runs, from the same config cache
    // the confirm copy reads, so the route matches what the user was told.
    mutationFn: async (commentId: string) => {
      const keepReplies = commentDeleteKeepsReplies(
        qc.getQueryData(appConfigOptions().queryKey),
      );
      await api.deleteComment(commentId, { keepReplies });
      return keepReplies;
    },
    onSuccess: (keptReplies, commentId) => {
      qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(wsId, issueId), (old) => {
        if (!old) return old;
        return keptReplies
          ? applyCommentDeletion(old, commentId, new Date().toISOString())
          : removeCommentSubtree(old, commentId);
      });
      // The endpoint remains 204 for compatibility, so the local caller has
      // no body carrying issue_revision. The realtime event narrows this
      // with its revision when connected; this is the no-WS safety net.
      if (wsId) invalidateIssueOwnerProjections(qc, wsId, issueId);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: issueKeys.timeline(wsId, issueId) });
    },
  });
}

/**
 * Resolve / unresolve a comment thread (root comments only — server rejects
 * the call on a reply). Toggle is driven by the `resolved` boolean param:
 * true → POST /resolve, false → DELETE /resolve. Mirrors web
 * `useResolveComment(commentId, resolved)` semantics.
 *
 * Optimistic patch sets `resolved_at` to now (or null on unresolve) so the
 * UI flips immediately; server response replaces with authoritative values.
 */
export function useResolveComment(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);

  return useMutation({
    mutationFn: ({
      commentId,
      resolved,
    }: {
      commentId: string;
      resolved: boolean;
    }) =>
      resolved
        ? api.resolveComment(commentId)
        : api.unresolveComment(commentId),
    onMutate: async ({ commentId, resolved }) => {
      const key = issueKeys.timeline(wsId, issueId);
      await qc.cancelQueries({ queryKey: key });
      const prev = qc.getQueryData<TimelineEntry[]>(key);
      const now = resolved ? new Date().toISOString() : null;
      qc.setQueryData<TimelineEntry[]>(key, (old) =>
        old?.map((entry) =>
          entry.type === "comment" && entry.id === commentId
            ? { ...entry, resolved_at: now }
            : entry,
        ),
      );
      return { prev, key };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prev !== undefined && ctx.key) {
        qc.setQueryData(ctx.key, ctx.prev);
      }
    },
    onSuccess: (comment) => {
      if (wsId) {
        replaceCommentTimelineEntry(
          qc,
          wsId,
          issueId,
          commentToTimelineEntry(comment),
        );
      }
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: issueKeys.timeline(wsId, issueId) });
    },
  });
}

/**
 * Toggle a reaction on the issue itself. Cache target is the issue detail
 * query — Issue.reactions is an optional array on the Issue object.
 *
 * Mobile reads issue reactions directly off the detail cache, as web does.
 * Single source of truth, less code, fewer requests.
 */
export function useToggleIssueReaction(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const userId = useAuthStore((s) => s.user?.id ?? null);

  return useMutation({
    mutationKey: ["toggleIssueReaction", issueId] as const,
    mutationFn: async ({ emoji, existing }: ToggleIssueReactionVars) => {
      if (existing) {
        await api.removeIssueReaction(issueId, emoji);
        return null;
      }
      return api.addIssueReaction(issueId, emoji);
    },
    onMutate: async ({ emoji, existing }) => {
      const key = issueKeys.detail(wsId, issueId);
      await qc.cancelQueries({ queryKey: key });
      const prev = qc.getQueryData<Issue>(key);
      if (!userId || !prev) return { prev, key };

      const reactions = prev.reactions ?? [];
      let nextReactions: IssueReaction[];
      if (existing) {
        nextReactions = reactions.filter((r) => r.id !== existing.id);
      } else {
        const optimistic: IssueReaction = {
          id: `optimistic-${emoji}-${Date.now()}`,
          issue_id: issueId,
          actor_type: "member",
          actor_id: userId,
          emoji,
          created_at: new Date().toISOString(),
        };
        nextReactions = [...reactions, optimistic];
      }
      qc.setQueryData<Issue>(key, { ...prev, reactions: nextReactions });
      return { prev, key };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prev !== undefined && ctx.key) {
        qc.setQueryData(ctx.key, ctx.prev);
      }
    },
    onSuccess: (reaction) => {
      if (reaction && wsId) {
        onIssueAuxiliaryRevision(
          qc,
          wsId,
          issueId,
          reaction.issue_revision,
          "issue_reactions",
        );
      }
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, issueId) });
    },
  });
}

/**
 * Keeps `status_category` consistent with an optimistic `status` write
 * (MUL-6243).
 *
 * A cached issue looks like `{status: "todo", status_category: "unstarted"}` while a
 * patch carries only `{status: "human_review"}`, so a bare spread would leave
 * the STALE category on an issue that no longer behaves that way — and category
 * is what every list groups on. A custom key this response cannot resolve gets
 * `undefined` rather than the inherited value: unresolvable is honest, stale is
 * not, and `issueColumnCategory` falls back from there. The server's full
 * response lands moments later and settles it either way.
 */
function statusCategoryPatch(status: IssueStatus | undefined): Partial<Issue> {
  if (status === undefined) return {};
  return {
    status_category: isBuiltInIssueStatus(status) ? statusCategoryOfKey(status) : undefined,
  };
}

/**
 * Update an issue's editable fields (status / priority / assignee / due_date /
 * project_id / etc). Predictable fields merge optimistically into the detail
 * cache; description stays authoritative because the server resolves it
 * against description_base and hidden channel-media markers. Settle invalidates
 * the my-issues list so a status change re-buckets the SectionList in
 * (tabs)/my-issues.tsx automatically.
 *
 * Mobile cache is flat `Issue[]` (not bucketed `byStatus`), so we DON'T mirror
 * web's `patchIssueInBuckets` rebalancing — settling via `invalidate` is
 * cheaper and produces the same end state.
 */
export function useUpdateIssue(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);

  return useMutation({
    mutationKey: ["updateIssue", issueId] as const,
    mutationFn: (patch: UpdateIssueRequest) => api.updateIssue(issueId, patch),
    onMutate: async (patch) => {
      const key = issueKeys.detail(wsId, issueId);
      await qc.cancelQueries({ queryKey: key });
      const prev = qc.getQueryData<Issue>(key);
      if (prev) {
        const {
          description: _description,
          description_base: _descriptionBase,
          title_base: _titleBase,
          expected_revision: _expectedRevision,
          blocked_by: _blockedBy,
          remove_blocked_by: _removeBlockedBy,
          ...optimisticPatch
        } = patch;
        qc.setQueryData<Issue>(key, {
          ...prev,
          ...optimisticPatch,
          ...statusCategoryPatch(optimisticPatch.status),
        });
      }
      return { prev, key };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prev !== undefined && ctx.key) {
        qc.setQueryData(ctx.key, ctx.prev);
      }
    },
    onSuccess: (server) => {
      qc.setQueryData<Issue>(issueKeys.detail(wsId, issueId), (current) =>
        !current || shouldAcceptServerRevision(current.revision, server.revision)
          ? server
          : current,
      );
      if (wsId) {
        reconcileIssueFullSnapshotRevision(
          qc,
          wsId,
          issueId,
          server.revision,
        );
      }
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, issueId) });
      qc.invalidateQueries({ queryKey: issueKeys.myAll(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.list(wsId) });
    },
  });
}

/**
 * Attach a label to the issue. Caller already has the full Label object
 * from the picker, so we don't need to fetch it. Optimistic append to
 * `issue.labels[]`; on success, replace with server-returned full array
 * (handles ordering / dup safety).
 */
export function useAttachLabel(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);

  return useMutation({
    mutationKey: ["attachLabel", issueId] as const,
    mutationFn: ({ label }: { label: Label }) =>
      api.attachLabel(issueId, label.id),
    onMutate: async ({ label }) => {
      const key = issueKeys.detail(wsId, issueId);
      await qc.cancelQueries({ queryKey: key });
      const prev = qc.getQueryData<Issue>(key);
      if (prev) {
        const existing = prev.labels ?? [];
        // Skip dup append — the optimistic case must be idempotent because
        // the picker can fire twice on rapid taps before the request lands.
        if (!existing.some((l) => l.id === label.id)) {
          qc.setQueryData<Issue>(key, {
            ...prev,
            labels: [...existing, label],
          });
        }
      }
      return { prev, key };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prev !== undefined && ctx.key) {
        qc.setQueryData(ctx.key, ctx.prev);
      }
    },
    onSuccess: (server) => {
      if (wsId) {
        patchIssueLabels(qc, wsId, issueId, server.labels, server.issue_revision);
      }
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, issueId) });
    },
  });
}

/** Detach a label. Mirror of useAttachLabel — same invalidation surface. */
export function useDetachLabel(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);

  return useMutation({
    mutationKey: ["detachLabel", issueId] as const,
    mutationFn: ({ labelId }: { labelId: string }) =>
      api.detachLabel(issueId, labelId),
    onMutate: async ({ labelId }) => {
      const key = issueKeys.detail(wsId, issueId);
      await qc.cancelQueries({ queryKey: key });
      const prev = qc.getQueryData<Issue>(key);
      if (prev) {
        const existing = prev.labels ?? [];
        qc.setQueryData<Issue>(key, {
          ...prev,
          labels: existing.filter((l) => l.id !== labelId),
        });
      }
      return { prev, key };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prev !== undefined && ctx.key) {
        qc.setQueryData(ctx.key, ctx.prev);
      }
    },
    onSuccess: (server) => {
      if (wsId) {
        patchIssueLabels(qc, wsId, issueId, server.labels, server.issue_revision);
      }
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, issueId) });
    },
  });
}

/**
 * Issue creation mutation. No optimistic insert — the my-issues list is
 * status-bucketed + scope-filtered (assigned/created/agents), so optimism
 * needs to decide which bucket + scope the row lands in, with rollback.
 * Invalidation is simpler and the hosted server returns in <300ms.
 *
 * Invalidates:
 *  - issueKeys.myAll(wsId)        my-issues list (all three scopes)
 *  - inboxKeys.all(wsId)          inbox (assignment notification if any) —
 *                                 prefix-matches the inbox list key
 */
export function useCreateIssue() {
  const qc = useQueryClient();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);

  return useMutation({
    mutationFn: (body: CreateIssueRequest) => api.createIssue(body),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: issueKeys.myAll(wsId) });
      qc.invalidateQueries({ queryKey: inboxKeys.all(wsId) });
    },
  });
}

/**
 * Keep the issue visible until the server confirms deletion. A rejected delete
 * leaves list, detail, timeline and run caches intact for retry.
 */
export function useDeleteIssue() {
  const qc = useQueryClient();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);

  return useMutation({
    mutationFn: (id: string) => api.deleteIssue(id),
    onSuccess: async (_data, id) => {
      const listKey = issueKeys.list(wsId);
      const myAllKey = issueKeys.myAll(wsId);
      await Promise.all([
        qc.cancelQueries({ queryKey: listKey }),
        qc.cancelQueries({ queryKey: myAllKey }),
      ]);
      qc.setQueryData<Issue[]>(listKey, (old) =>
        old ? old.filter((issue) => issue.id !== id) : old,
      );
      qc.setQueriesData<Issue[]>({ queryKey: myAllKey }, (old) =>
        old ? old.filter((issue) => issue.id !== id) : old,
      );
      qc.removeQueries({ queryKey: issueKeys.detail(wsId, id) });
      qc.removeQueries({ queryKey: issueKeys.timeline(wsId, id) });
      qc.removeQueries({ queryKey: issueKeys.activeTasks(wsId, id) });
      qc.removeQueries({ queryKey: issueKeys.tasks(wsId, id) });
      qc.invalidateQueries({ queryKey: listKey });
      qc.invalidateQueries({ queryKey: myAllKey });
    },
  });
}

export function useCancelTask(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);

  return useMutation({
    mutationFn: (taskId: string) => api.cancelTaskById(taskId),
    // Pending mutation options can change when the workspace changes.
    onMutate: () => ({
      activeKey: issueKeys.activeTasks(wsId, issueId),
      tasksKey: issueKeys.tasks(wsId, issueId),
    }),
    onSettled: (_data, _err, _taskId, context) => {
      if (!context) return;
      qc.invalidateQueries({ queryKey: context.activeKey });
      qc.invalidateQueries({ queryKey: context.tasksKey });
    },
  });
}

/**
 * submit a structured answer to an agent question card on
 * mobile. Mirrors packages/core/issues/mutations.ts `useAnswerCommentQuestion`.
 */
export function useAnswerCommentQuestion(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);

  return useMutation({
    mutationFn: ({
      commentId,
      answers,
      note,
    }: {
      commentId: string;
      answers: AgentQuestionAnswerItem[];
      note?: string;
    }) => api.answerCommentQuestion(commentId, answers, note),
    onMutate: () => ({
      wsId,
      timelineKey: issueKeys.timeline(wsId, issueId),
      tasksKey: issueKeys.tasks(wsId, issueId),
      activeTasksKey: issueKeys.activeTasks(wsId, issueId),
    }),
    onSuccess: ({ question, answer }, _vars, context) => {
      if (!context) return;
      if (context.wsId) void refreshInboxList(qc, context.wsId);
      void refreshInboxUnreadSummary(qc);
      qc.invalidateQueries({ queryKey: context.tasksKey });
      qc.invalidateQueries({ queryKey: context.activeTasksKey });
      if (!context.wsId || !question.id || !answer.id) {
        qc.invalidateQueries({ queryKey: context.timelineKey });
        return;
      }
      const questionEntry = commentToTimelineEntry(question);
      const answerEntry = commentToTimelineEntry(answer);
      replaceCommentTimelineEntry(qc, context.wsId, issueId, questionEntry);
      appendTimelineEntry(qc, context.wsId, issueId, answerEntry);
    },
    onError: (err, _vars, context) => {
      if (!context) return;
      if (typeof err === "object" && err && "status" in err && err.status === 409) {
        if (context.wsId) void refreshInboxList(qc, context.wsId);
        void refreshInboxUnreadSummary(qc);
      }
      qc.invalidateQueries({ queryKey: context.timelineKey });
    },
  });
}

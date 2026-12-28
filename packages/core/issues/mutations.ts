import { issueBehavesAs, normalizeStatusPatch } from "./status-category";
import {
  hashKey,
  useMutation,
  useMutationState,
  useQueryClient,
  type QueryClient,
  type QueryKey,
} from "@tanstack/react-query";
import { api, ApiError } from "../api";
import { issueKeys, issueTasksOptions } from "./queries";
import {
  agentTaskSnapshotKeys,
  workspaceWorkingAgentsKeys,
} from "../agents/queries";
import { projectKeys } from "../projects/queries";
import { inboxKeys, type ArchivedInboxCache } from "../inbox/queries";
import {
  cancelInboxLists,
  inboxQueriesExceptSnoozed,
  isInboxListRequestInFlight,
  onInboxInvalidate,
  onInboxIssuesDeleted,
  onInboxQuestionClosed,
  onInboxQuestionReopened,
  onInboxSummaryInvalidate,
  type QuestionClosure,
  refreshInboxFromPrimary,
} from "../inbox/ws-updaters";
import {
  applyIssueChange,
  invalidateIssueDerivatives,
  invalidateLastActivitySortedIssueLists,
  invalidateStaleListKeys,
  rollbackIssueChange,
  type IssueFlatCache,
  type IssueTableRowCache,
} from "./cache-coordinator";
import { issueChangedDims } from "./surface/membership";
import { addIssueToBuckets } from "./cache-helpers";
import {
  cleanupDeletedIssueCaches,
  collectDeletedIssueCacheMetadata,
  invalidateDeletedIssueDependentCaches,
  invalidateDeletedIssueParentCaches,
  invalidateIssueScopedCaches,
  pruneDeletedIssueFromListCaches,
  pruneDeletedIssueFromParentChildrenCaches,
} from "./delete-cache";
import { useAuthStore } from "../auth";
import { useWorkspaceId } from "../hooks";
import { refreshSubscribedIssues } from "./subscribed";
import { getCurrentWsId } from "../platform/workspace-storage";
import { useRecentContextStore } from "../chat/recent-context-store";
import { useRecentIssuesStore } from "./stores";
import {
  recordCommittedCommentId,
  usePendingCommentsStore,
} from "./stores/pending-comments-store";
import { createSafeId } from "../utils";
import { hasRecordedCleanTask, useStarPromptStore } from "../star-prompt";
import type { AgentTask, Attachment, InboxItem, Issue, IssueReaction } from "../types";
import type {
  CreateCommentSubIssueManualRequest,
  CreateIssueRequest,
  ListIssuesCache,
  ListIssuesResponse,
  MoveIssueRequest,
  UpdateIssueRequest,
  BatchIssueLabelOps,
  BatchIssuePropertyOps,
} from "../types";
import type { AgentQuestionAnnotation, AgentQuestionAnswerItem, Comment, TimelineEntry, IssueSubscriber, Reaction } from "../types";
import { sortTimelineEntriesAsc } from "./timeline-sort";
import { commentToTimelineEntry } from "./comment-thread";
import { answeredTelepathy } from "../telepathy";
import { applyCommentDeletion, removeCommentSubtree } from "./comment-deletion";
import { configStore } from "../config";
import {
  addReactionToList,
  onIssueAuxiliaryRevision,
  invalidateIssueOwnerProjections,
  patchIssueReactions,
  reconcileIssueFullSnapshotRevision,
  removeReactionFromList,
} from "./ws-updaters";
import { flushIssueProjectionRefresh } from "./projection-refresh";

// Shared mutation variable types — used by both mutation hooks and
// useMutationState consumers to keep the type assertion in sync.

export type ToggleCommentReactionVars = {
  commentId: string;
  emoji: string;
  existing: Reaction | undefined;
  actorId?: string;
};

export type ToggleIssueReactionVars = {
  emoji: string;
  existing: IssueReaction | undefined;
  actorId?: string;
};

let optimisticReactionSeq = 0;

const DISPATCHED_COMMENT_OUTCOME_STATUSES = new Set([
  "queued",
  "coalesced",
  "deferred",
  "steered",
]);

function commentDispatchedAgent(comment: Comment): boolean {
  return (
    comment.trigger_outcomes?.some((outcome) =>
      DISPATCHED_COMMENT_OUTCOME_STATUSES.has(outcome.status),
    ) ?? false
  );
}

function isAgentOrSquadAssignee(
  assigneeType: Issue["assignee_type"] | null | undefined,
): boolean {
  return assigneeType === "agent" || assigneeType === "squad";
}

/**
 * Refresh per-issue runs and workspace working-agent caches right after a local
 * write that can enqueue, steer, or cancel an agent task. Realtime `task:*`
 * broadcasts remain the cross-client signal; invalidating here removes the
 * blind spot right after dispatch when the socket is half-open or disconnected
 * (MUL-11183).
 */
function refreshAgentRunsAfterDispatch(
  qc: QueryClient,
  wsId: string,
  issueIds: readonly string[],
): void {
  for (const issueId of issueIds) {
    qc.invalidateQueries({ queryKey: issueKeys.tasks(issueId) });
  }
  if (wsId) {
    qc.invalidateQueries({ queryKey: workspaceWorkingAgentsKeys.all(wsId) });
    qc.invalidateQueries({ queryKey: agentTaskSnapshotKeys.all(wsId) });
  }
}

function resolveReactionActorId(actorId?: string): string {
  return actorId ?? useAuthStore.getState?.()?.user?.id ?? "";
}

function findFreshCachedIssueTasks(qc: QueryClient, issueId: string): AgentTask[] | null {
  for (const key of [
    issueKeys.tasks(issueId),
    [...issueKeys.tasks(issueId), "history"] as const,
  ]) {
    const state = qc.getQueryState<AgentTask[]>(key);
    if (state && !state.isInvalidated && Array.isArray(state.data)) {
      return state.data;
    }
  }
  return null;
}

/**
 * Only credit a manually completed agent issue toward the star prompt if the
 * issue actually has at least one completed agent run (excluding issues with
 * only cancelled/failed runs or no runs). Already-credited issues short-circuit
 * without refetching so manual Done still deduplicates and enriches copy.
 */
async function reportVerifiedAgentIssueDone(
  qc: QueryClient,
  input: { wsId: string; agentId: string; issueId: string },
): Promise<void> {
  const { wsId, agentId, issueId } = input;
  if (hasRecordedCleanTask(`issue:${issueId}`)) {
    useStarPromptStore.getState().reportAgentIssueDone({ wsId, agentId, issueId });
    return;
  }
  const cachedTasks = findFreshCachedIssueTasks(qc, issueId);
  if (cachedTasks !== null) {
    if (cachedTasks.some((task) => task.status === "completed")) {
      useStarPromptStore.getState().reportAgentIssueDone({ wsId, agentId, issueId });
    }
    return;
  }
  try {
    const tasks = await qc.fetchQuery(issueTasksOptions(issueId));
    if (Array.isArray(tasks) && tasks.some((task) => task.status === "completed")) {
      useStarPromptStore.getState().reportAgentIssueDone({ wsId, agentId, issueId });
    }
  } catch {
    // Skip crediting when task history cannot be verified.
  }
}

function addCommentReactionToList(
  reactions: Reaction[],
  reaction: Reaction,
  replaceId?: string | null,
): Reaction[] {
  if (reactions.some((r) => r.id === reaction.id)) {
    return replaceId && reactions.some((r) => r.id === replaceId)
      ? reactions.filter((r) => r.id !== replaceId)
      : reactions;
  }
  const replaceIdx = reactions.findIndex(
    (r) =>
      (replaceId != null && r.id === replaceId) ||
      (r.emoji === reaction.emoji &&
        r.actor_type === reaction.actor_type &&
        r.actor_id === reaction.actor_id),
  );
  if (replaceIdx !== -1) {
    const next = [...reactions];
    next[replaceIdx] = reaction;
    return next;
  }
  return [...reactions, reaction];
}

function removeCommentReactionFromList(
  reactions: Reaction[],
  target: Pick<Reaction, "id" | "emoji" | "actor_type" | "actor_id">,
): Reaction[] {
  const next = reactions.filter(
    (r) =>
      r.id !== target.id &&
      !(
        r.emoji === target.emoji &&
        r.actor_type === target.actor_type &&
        r.actor_id === target.actor_id
      ),
  );
  return next.length === reactions.length ? reactions : next;
}

function reinsertReactionAt<T extends { id: string; emoji: string; actor_type: string; actor_id: string }>(
  reactions: T[],
  item: T,
  index: number,
): T[] {
  const alreadyPresent = reactions.some(
    (r) =>
      r.id === item.id ||
      (r.emoji === item.emoji &&
        r.actor_type === item.actor_type &&
        r.actor_id === item.actor_id),
  );
  if (alreadyPresent) return reactions;
  const clamped = index >= 0 && index <= reactions.length ? index : reactions.length;
  const next = [...reactions];
  next.splice(clamped, 0, item);
  return next;
}

function patchCommentReactionsInCaches(
  qc: QueryClient,
  issueId: string,
  commentId: string,
  update: (reactions: Reaction[]) => Reaction[],
) {
  const patchList = <T extends { id: string; reactions?: Reaction[] }>(
    old: T[] | undefined,
  ): T[] | undefined => {
    if (!old) return old;
    let changed = false;
    const next = old.map((entry) => {
      if (entry.id !== commentId) return entry;
      const current = entry.reactions ?? [];
      const updated = update(current);
      if (updated === current) return entry;
      changed = true;
      return { ...entry, reactions: updated };
    });
    return changed ? next : old;
  };

  qc.setQueryData<TimelineCache>(issueKeys.timeline(issueId), patchList);
  qc.setQueriesData<Comment[]>(
    { queryKey: [...issueKeys.timeline(issueId), "thread"] },
    patchList,
  );
}

export type UpdateIssueMutationInput = {
  id: string;
  /**
   * Present only for drag/drop. `position` remains in the optimistic patch,
   * while the request sent to the server contains relative anchors instead.
   */
  move_intent?: Pick<MoveIssueRequest, "before_id" | "after_id">;
} & UpdateIssueRequest;

// Per-status pagination

// Issue CRUD

// Shared by the single and batch update hooks, so the inbox re-read can wait
// for the last of them (see `owedInboxRereads`).
const ISSUE_WRITE = "issue-write";
export const issueWriteMutationKey = (wsId: string) => [ISSUE_WRITE, wsId] as const;

// Workspaces whose inbox lists owe a re-read, per client.
const inboxRereadsOwed = new WeakMap<QueryClient, Set<string>>();

// A client's owed re-reads, each paid once its workspace has no issue write
// left in flight. Issued earlier, the re-read could read a pending write's old
// value and land after that write's patch, reverting a saved change. The check
// runs when a write reaches its terminal state, not in onSettled: TanStack
// calls onSettled while the mutation still counts as pending, so two writes
// settling in the same tick would each count the other and both skip
// (MUL-7286).
function owedInboxRereads(qc: QueryClient): Set<string> {
  const existing = inboxRereadsOwed.get(qc);
  if (existing) return existing;
  const owed = new Set<string>();
  inboxRereadsOwed.set(qc, owed);
  qc.getMutationCache().subscribe((event) => {
    if (event.type !== "updated") return;
    if (event.action.type !== "success" && event.action.type !== "error") return;
    const [kind, wsId] = event.mutation.options.mutationKey ?? [];
    if (kind !== ISSUE_WRITE || typeof wsId !== "string") return;
    if (!owed.has(wsId)) return;
    if (qc.isMutating({ mutationKey: issueWriteMutationKey(wsId) }) > 0) return;
    owed.delete(wsId);
    void onInboxInvalidate(qc, wsId);
  });
  return owed;
}

// Inbox side of settling a status / priority write. It patched the inbox rows
// optimistically, so the lists owe a re-read only when the write left them
// behind the server: onMutate interrupted one of their requests (see
// `cancelInboxLists`), a failure restored their rollback snapshot, or a list
// request is still out and may have read the server before this write
// committed. Otherwise the patch was the whole change, and no request is added.
function settleInboxAfterIssueWrite(
  qc: QueryClient,
  wsId: string,
  // Set by onMutate for status / priority writes only.
  inboxWrite: { interrupted: boolean } | undefined,
  failed: boolean,
) {
  if (!inboxWrite) return;
  if (inboxWrite.interrupted || failed || isInboxListRequestInFlight(qc, wsId)) {
    owedInboxRereads(qc).add(wsId);
  }
}

function useIssueCreateMutation<TVariables>(
  mutationFn: (variables: TVariables) => Promise<Issue>,
) {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn,
    onSuccess: (newIssue) => {
      for (const [key, data] of qc.getQueriesData<ListIssuesCache>({ queryKey: issueKeys.list(wsId) })) {
        if (data) qc.setQueryData<ListIssuesCache>(key, addIssueToBuckets(data, newIssue));
      }
      // Surface the just-created issue in cmd+k's Recent list without
      // requiring the user to open it first.
      useRecentIssuesStore.getState().recordVisit(wsId, newIssue.id);
      // Invalidate parent's children query so sub-issues list updates immediately
      if (newIssue.parent_issue_id) {
        qc.invalidateQueries({ queryKey: issueKeys.children(wsId, newIssue.parent_issue_id) });
        qc.invalidateQueries({ queryKey: issueKeys.childProgress(wsId) });
      }
      if (isAgentOrSquadAssignee(newIssue.assignee_type)) {
        refreshAgentRunsAfterDispatch(qc, wsId, [newIssue.id]);
      }
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: issueKeys.list(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.flatAll(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.projectGanttAll(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.sidebarAll(wsId) });
      qc.invalidateQueries({ queryKey: projectKeys.all(wsId) });
    },
  });
}

export function useCreateIssue() {
  return useIssueCreateMutation((data: CreateIssueRequest) => api.createIssue(data));
}

export function useCreateCommentSubIssue() {
  return useIssueCreateMutation(({
    anchorCommentId,
    data,
  }: {
    anchorCommentId: string;
    data: CreateCommentSubIssueManualRequest;
  }) => api.createCommentSubIssue(anchorCommentId, data));
}

export function useUpdateIssue() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationKey: issueWriteMutationKey(wsId),
    mutationFn: ({ id, move_intent: moveIntent, ...data }: UpdateIssueMutationInput) => {
      if (!moveIntent) return api.updateIssue(id, data);
      const { position: _optimisticPosition, ...target } = data;
      return api.moveIssue(id, { ...target, ...moveIntent });
    },
    onMutate: ({ id, move_intent: _moveIntent, ...data }) => {
      // suppress_run is a write-time control field, not an Issue column.
      // description_base is merge metadata, while description itself
      // is resolved against that base on the server and therefore is not safe
      // to predict optimistically. Keep the authoritative raw description in
      // cache so hidden channel-media markers remain available as the base for
      // a rapid follow-up edit. mutationFn still sends the full payload.
      const {
        suppress_run: _suppressRun,
        stop_previous_assignee_runs: _stopPreviousAssigneeRuns,
        enter_workflow_step: _enterWorkflowStep,
        duplicate_of_issue_id: _duplicateOfIssueId,
        description: _description,
        description_base: _descriptionBase,
        description_base_revision: _descriptionBaseRevision,
        blocked_by: _blockedBy,
        remove_blocked_by: _removeBlockedBy,
        title_base: _titleBase,
        expected_revision: _expectedRevision,
        ...patch
      } = data;
      // Fire-and-forget cancelQueries — keeps onMutate synchronous so the
      // cache update happens in the same tick as mutate(). Awaiting would
      // yield to the event loop, letting @dnd-kit reset its visual state
      // before the optimistic update lands.
      qc.cancelQueries({ queryKey: issueKeys.list(wsId) });
      qc.cancelQueries({ queryKey: issueKeys.myAll(wsId) });
      qc.cancelQueries({ queryKey: issueKeys.flatAll(wsId) });
      qc.cancelQueries({ queryKey: issueKeys.tableAll(wsId) });
      const inboxWrite =
        patch.status !== undefined || patch.priority !== undefined
          ? { interrupted: cancelInboxLists(qc, wsId) }
          : undefined;
      const prevDetail = qc.getQueryData<Issue>(issueKeys.detail(wsId, id));
      // The coordinator owns the cross-cache rules: surgical patch/rebucket
      // where the card is loaded and still belongs, surgical REMOVE where the
      // change moves it off a filtered surface, stale-key bookkeeping where
      // the server result may have drifted (invalidated on settle, not here —
      // a mid-flight refetch would stomp the optimistic state).
      const change = applyIssueChange(qc, wsId, id, patch as Partial<Issue>, {
        changed: issueChangedDims(patch, prevDetail),
        baseIssue: prevDetail,
      });

      // Resolve parent_issue_id from the freshest source so we can keep the
      // parent's children cache in sync (used by the parent issue's
      // sub-issues list). Falls back to scanning loaded children caches —
      // when the user navigates straight to a parent's detail page, the
      // child may live only there, not in detail/list.
      let parentId: string | null =
        prevDetail?.parent_issue_id ??
        change.prevIssue?.parent_issue_id ??
        null;
      if (!parentId) {
        const childrenCaches = qc.getQueriesData<Issue[]>({
          queryKey: [...issueKeys.all(wsId), "children"],
        });
        for (const [key, data] of childrenCaches) {
          if (!data?.some((c) => c.id === id)) continue;
          const candidate = key[key.length - 1];
          if (typeof candidate === "string") {
            parentId = candidate;
            break;
          }
        }
      }
      const prevChildren = parentId
        ? qc.getQueryData<Issue[]>(issueKeys.children(wsId, parentId))
        : undefined;

      if (parentId) {
        // When the write re-parents this issue away from `parentId` (detach
        // to standalone, or move under a different parent), prune it from the
        // old parent's children cache. The parent's sub-issues list renders
        // that array directly, so a bare patch to parent_issue_id: null would
        // leave an orphaned row in the list until the settle refetch lands.
        // onError restores prevChildren, so the prune rolls back on failure.
        const detachedFromParent =
          Object.prototype.hasOwnProperty.call(patch, "parent_issue_id") &&
          patch.parent_issue_id !== parentId;
        qc.setQueryData<Issue[]>(
          issueKeys.children(wsId, parentId),
          (old) =>
            detachedFromParent
              ? old?.filter((c) => c.id !== id)
              : old?.map((c) => (c.id === id ? { ...c, ...normalizeStatusPatch(patch) } : c)),
        );
      }
      return { change, prevChildren, parentId, id, inboxWrite };
    },
    onError: (_err, vars, ctx) => {
      if (ctx) {
        rollbackIssueChange(qc, wsId, ctx.id, ctx.change);
      }
      if (ctx?.parentId && ctx.prevChildren !== undefined) {
        qc.setQueryData(
          issueKeys.children(wsId, ctx.parentId),
          ctx.prevChildren,
        );
      }
      // A remote revision may have landed through WS after onMutate captured
      // its rollback snapshot. Restoring that snapshot on any failed request
      // can therefore transiently put an older entity back into cache; refresh
      // every loaded owner projection after rollback. A revision conflict is
      // the common case, but transport/5xx failures have the same interleave.
      qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, vars.id) });
      qc.invalidateQueries({ queryKey: issueKeys.list(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.myAll(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.flatAll(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
    },
    onSuccess: (serverIssue, vars, ctx) => {
      // Reconcile with the authoritative server entity by patching the one card
      // in place — NOT by invalidating + refetching the list. The list refetch
      // is what made a successful move flicker: the optimistic card was already
      // in the right place, then the refetch replaced the whole column and the
      // card re-landed. updateIssue returns the full issue and a position update
      // touches only that row, so a surgical patch is the authoritative
      // reconcile and is a visual no-op when the optimistic value matched.
      //
      // baseIssue = serverIssue: membership moves were already handled
      // optimistically; against the post-write entity the changed dims come
      // out false unless the server coerced a different value, so this pass
      // is the plain surgical patch it always was.
      const {
        suppress_run: _suppressRun,
        stop_previous_assignee_runs: _stopPreviousAssigneeRuns,
        enter_workflow_step: _enterWorkflowStep,
        duplicate_of_issue_id: _duplicateOfIssueId,
        description_base: _descriptionBase,
        description_base_revision: _descriptionBaseRevision,
        blocked_by: _blockedBy,
        remove_blocked_by: _removeBlockedBy,
        move_intent: _moveIntent,
        id: _id,
        ...intent
      } = vars;
      // Drop `properties` from the reconcile payload: the bag is owned by the
      // property mutation pipeline (single-key atomic writes + its own
      // optimistic state). An UpdateIssue snapshot taken before a concurrent
      // property write resolves would otherwise overwrite the newer bag
      // (clean-room review F3 response-ordering race).
      const { properties: _staleBag, ...reconcilable } = serverIssue;
      const reconcile = applyIssueChange(qc, wsId, serverIssue.id, reconcilable as typeof serverIssue, {
        changed: issueChangedDims(intent, serverIssue),
        baseIssue: serverIssue,
        // The HTTP response can arrive after a newer WS event. Reconcile the
        // committed snapshot only into projections that have not already
        // advanced beyond it; otherwise an older successful response would
        // undo a later remote write in cache.
        acceptCurrent: (current) =>
          current.revision === undefined ||
          (serverIssue.revision !== undefined &&
            serverIssue.revision > current.revision),
      });
      reconcileIssueFullSnapshotRevision(
        qc,
        wsId,
        serverIssue.id,
        serverIssue.revision,
      );
      // The server has committed — safe to flush any drift it reported now.
      invalidateStaleListKeys(qc, reconcile.staleKeys);
      if (
        vars.status !== undefined &&
        serverIssue.assignee_type === "agent" &&
        serverIssue.assignee_id &&
        issueBehavesAs(serverIssue, "done")
      ) {
        void reportVerifiedAgentIssueDone(qc, {
          wsId,
          agentId: serverIssue.assignee_id,
          issueId: serverIssue.id,
        });
      }
      const dispatchFieldChanged =
        vars.assignee_id !== undefined ||
        vars.assignee_type !== undefined ||
        vars.status !== undefined ||
        vars.enter_workflow_step !== undefined;
      if (
        dispatchFieldChanged &&
        (isAgentOrSquadAssignee(serverIssue.assignee_type) ||
          isAgentOrSquadAssignee(ctx?.change.prevIssue?.assignee_type))
      ) {
        refreshAgentRunsAfterDispatch(qc, wsId, [serverIssue.id]);
      }
    },
    onSettled: (_data, err, vars, ctx) => {
      settleInboxAfterIssueWrite(qc, wsId, ctx?.inboxWrite, err !== null);
      // The issue's own list + detail caches are reconciled surgically in
      // onSuccess / onError, so they are deliberately NOT invalidated here — a
      // full-list refetch on settle is what made drags flicker. Only aggregate
      // caches that cannot be patched from a single issue are refreshed, plus
      // the specific list keys the coordinator flagged as drifted (unknown
      // membership, enter/leave beyond the loaded window, bucket-count drift).
      // Those stale keys are the surgical replacement for the old blanket
      // "invalidate myAll on project move" safety net (MUL-3669 / #4548): the
      // old project's loaded list already had the card removed in onMutate,
      // and only genuinely undecidable lists refetch here.
      invalidateIssueDerivatives(qc, wsId, {
        statusOrProjectChanged:
          vars.status !== undefined ||
          Object.prototype.hasOwnProperty.call(vars, "project_id"),
      });
      qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
      flushIssueProjectionRefresh(qc, wsId);
      if (ctx) {
        invalidateStaleListKeys(qc, ctx.change.staleKeys);
      }
      // Refresh the issue's attachments cache when the description editor
      // bound new uploads — the description editor reads `issueAttachments`
      // to resolve text-preview Eye gates, and unlike other mutations this
      // payload mutates the attachment join table.
      if (vars.attachment_ids?.length) {
        qc.invalidateQueries({ queryKey: issueKeys.attachments(vars.id) });
      }
      // A duplicate mark is not on Issue; refresh both sides now rather than
      // waiting for the realtime echo.
      if (vars.duplicate_of_issue_id) {
        qc.invalidateQueries({ queryKey: issueKeys.duplicates(wsId, vars.id) });
        qc.invalidateQueries({
          queryKey: issueKeys.duplicates(wsId, vars.duplicate_of_issue_id),
        });
      }
      // Invalidate old parent's children cache
      if (ctx?.parentId) {
        qc.invalidateQueries({
          queryKey: issueKeys.children(wsId, ctx.parentId),
        });
        qc.invalidateQueries({ queryKey: issueKeys.childProgress(wsId) });
      }
      // Invalidate new parent's children cache when parent_issue_id changed
      const newParentId = vars.parent_issue_id;
      if (newParentId && newParentId !== ctx?.parentId) {
        qc.invalidateQueries({
          queryKey: issueKeys.children(wsId, newParentId),
        });
        qc.invalidateQueries({ queryKey: issueKeys.childProgress(wsId) });
      }
      // Invalidate the batched-children cache only when the parent link
      // actually changed. The WS path (ws-updaters.ts) invalidates
      // unconditionally because it doesn't know what the server change
      // touched; here onMutate already patched issueKeys.children(parent)
      // optimistically, so we only need to flush when the parent relation
      // itself moved.
      if (ctx?.parentId || newParentId) {
        qc.invalidateQueries({ queryKey: issueKeys.childrenByParentsAll(wsId) });
      }
    },
  });
}

export function useDeleteIssue() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (id: string) => api.deleteIssue(id),
    onMutate: async (id) => {
      await Promise.all([
        qc.cancelQueries({ queryKey: issueKeys.list(wsId) }),
        qc.cancelQueries({ queryKey: issueKeys.myAll(wsId) }),
        qc.cancelQueries({ queryKey: issueKeys.flatAll(wsId) }),
      ]);
      const metadata = collectDeletedIssueCacheMetadata(qc, wsId, id);
      await Promise.all(
        metadata.parentIssueIds.map((parentId) =>
          qc.cancelQueries({ queryKey: issueKeys.children(wsId, parentId) }),
        ),
      );
      const prevLists = qc.getQueriesData<ListIssuesCache>({ queryKey: issueKeys.list(wsId) });
      const prevMyLists = qc.getQueriesData<ListIssuesCache>({
        queryKey: issueKeys.myAll(wsId),
      });
      const prevFlatLists = qc.getQueriesData<IssueFlatCache>({
        queryKey: issueKeys.flatAll(wsId),
      });
      const prevDetail = qc.getQueryData<Issue>(issueKeys.detail(wsId, id));
      const prevChildren = new Map<string, Issue[] | undefined>();
      for (const parentId of metadata.parentIssueIds) {
        prevChildren.set(
          parentId,
          qc.getQueryData<Issue[]>(issueKeys.children(wsId, parentId)),
        );
      }

      pruneDeletedIssueFromListCaches(qc, wsId, id);
      pruneDeletedIssueFromParentChildrenCaches(qc, wsId, id, metadata);
      qc.removeQueries({ queryKey: issueKeys.detail(wsId, id) });
      return {
        id,
        metadata,
        prevLists,
        prevMyLists,
        prevFlatLists,
        prevDetail,
        prevChildren,
      };
    },
    onError: (_err, _id, ctx) => {
      if (ctx?.prevLists) {
        for (const [key, snapshot] of ctx.prevLists) {
          qc.setQueryData(key, snapshot);
        }
      }
      if (ctx?.prevMyLists) {
        for (const [key, snapshot] of ctx.prevMyLists) {
          qc.setQueryData(key, snapshot);
        }
      }
      if (ctx?.prevFlatLists) {
        for (const [key, snapshot] of ctx.prevFlatLists) {
          qc.setQueryData(key, snapshot);
        }
      }
      if (ctx?.prevDetail) {
        qc.setQueryData(issueKeys.detail(wsId, ctx.id), ctx.prevDetail);
      }
      if (ctx?.prevChildren) {
        for (const [parentId, snapshot] of ctx.prevChildren) {
          qc.setQueryData(issueKeys.children(wsId, parentId), snapshot);
        }
      }
    },
    onSuccess: (_data, id, ctx) => {
      useRecentContextStore.getState().forgetContext(wsId, { type: "issue", id });
      cleanupDeletedIssueCaches(qc, wsId, id, ctx?.metadata);
      // The deleting client's own inbox rows go with the issue; the WS echo
      // (`issue:deleted` → `onInboxIssueDeleted`) is the backstop, not the
      // plan — a dropped socket would leave ghost rows that 404 on click.
      void onInboxIssuesDeleted(qc, wsId, [id]);
    },
    onSettled: (_data, _err, _id, ctx) => {
      qc.invalidateQueries({ queryKey: issueKeys.list(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.flatAll(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.projectGanttAll(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.sidebarAll(wsId) });
      qc.invalidateQueries({ queryKey: projectKeys.all(wsId) });
      if (ctx?.metadata) invalidateDeletedIssueParentCaches(qc, wsId, ctx.metadata);
    },
  });
}

interface BatchUpdateSnapshots {
  prevLists?: Iterable<readonly [QueryKey, unknown]>;
  prevFlatLists?: Iterable<readonly [QueryKey, unknown]>;
  prevTableRows?: Iterable<readonly [QueryKey, unknown]>;
  prevSidebarLists?: Iterable<readonly [QueryKey, unknown]>;
  prevDetailById?: Iterable<readonly [string, unknown]>;
  prevInboxList?: unknown;
  prevArchivedInboxCaches?: Iterable<readonly [QueryKey, unknown]>;
  prevChildren?: Iterable<readonly [string, unknown]>;
}

export function useBatchUpdateIssues() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const rollback = (ctx: BatchUpdateSnapshots | undefined) => {
    for (const [key, snapshot] of ctx?.prevLists ?? []) qc.setQueryData(key, snapshot);
    for (const [key, snapshot] of ctx?.prevFlatLists ?? []) qc.setQueryData(key, snapshot);
    for (const [key, snapshot] of ctx?.prevTableRows ?? []) qc.setQueryData(key, snapshot);
    for (const [key, snapshot] of ctx?.prevSidebarLists ?? []) qc.setQueryData(key, snapshot);
    for (const [id, snapshot] of ctx?.prevDetailById ?? []) qc.setQueryData(issueKeys.detail(wsId, id), snapshot);
    if (ctx?.prevInboxList !== undefined) qc.setQueryData(inboxKeys.list(wsId), ctx.prevInboxList);
    for (const [key, snapshot] of ctx?.prevArchivedInboxCaches ?? []) qc.setQueryData(key, snapshot);
    for (const [parentId, snapshot] of ctx?.prevChildren ?? []) {
      qc.setQueryData(issueKeys.children(wsId, parentId), snapshot);
    }
  };
  return useMutation({
    mutationKey: issueWriteMutationKey(wsId),
    mutationFn: ({
      ids,
      updates,
      labels,
      properties,
    }: {
      ids: string[];
      updates: UpdateIssueRequest;
      labels?: BatchIssueLabelOps;
      properties?: BatchIssuePropertyOps;
    }) =>
      labels || properties
        ? api.batchUpdateIssues(ids, updates, { labels, properties })
        : api.batchUpdateIssues(ids, updates),
    onMutate: async ({ ids, updates }) => {
      // Control and description-merge fields are not safe optimistic cache
      // patches. The server resolves description against description_base, so
      // preserve the authoritative raw description (including media markers)
      // until a refetch returns the committed result.
      const {
        suppress_run: _suppressRun,
        stop_previous_assignee_runs: _stopPreviousAssigneeRuns,
        enter_workflow_step: _enterWorkflowStep,
        description: _description,
        description_base: _descriptionBase,
        description_base_revision: _descriptionBaseRevision,
        blocked_by: _blockedBy,
        remove_blocked_by: _removeBlockedBy,
        ...patch
      } = updates;
      await qc.cancelQueries({ queryKey: issueKeys.list(wsId) });
      await qc.cancelQueries({ queryKey: issueKeys.myAll(wsId) });
      await qc.cancelQueries({ queryKey: issueKeys.flatAll(wsId) });
      await qc.cancelQueries({ queryKey: issueKeys.tableAll(wsId) });
      const inboxWrite =
        patch.status !== undefined || patch.priority !== undefined
          ? { interrupted: cancelInboxLists(qc, wsId) }
          : undefined;

      // Run every issue through the coordinator — the same rules table the
      // single-issue update uses, so a batch edit patches/removes across the
      // workspace board AND every filtered myList surface identically.
      // Snapshots are first-wins per cache key: after the first issue's
      // application a cache already carries partial patches, so only the
      // first snapshot per key is pristine for rollback.
      const prevListByHash = new Map<string, [QueryKey, ListIssuesCache]>();
      const prevFlatListByHash = new Map<string, [QueryKey, IssueFlatCache]>();
      const prevTableRowByHash = new Map<
        string,
        [QueryKey, IssueTableRowCache]
      >();
      const prevSidebarListByHash = new Map<string, [QueryKey, ListIssuesResponse]>();
      const prevDetailById = new Map<string, Issue>();
      let prevInboxList: InboxItem[] | undefined;
      let prevArchivedInboxCaches: [QueryKey, ArchivedInboxCache | undefined][] | undefined;
      const staleKeys: QueryKey[] = [];
      for (const id of ids) {
        const base = qc.getQueryData<Issue>(issueKeys.detail(wsId, id));
        const change = applyIssueChange(qc, wsId, id, patch as Partial<Issue>, {
          changed: issueChangedDims(patch, base),
          baseIssue: base,
        });
        for (const [key, snapshot] of change.prevLists) {
          const hash = hashKey(key);
          if (!prevListByHash.has(hash)) prevListByHash.set(hash, [key, snapshot]);
        }
        for (const [key, snapshot] of change.prevFlatLists) {
          const hash = hashKey(key);
          if (!prevFlatListByHash.has(hash)) {
            prevFlatListByHash.set(hash, [key, snapshot]);
          }
        }
        for (const [key, snapshot] of change.prevTableRows) {
          const hash = hashKey(key);
          if (!prevTableRowByHash.has(hash)) {
            prevTableRowByHash.set(hash, [key, snapshot]);
          }
        }
        for (const [key, snapshot] of change.prevSidebarLists) {
          const hash = hashKey(key);
          if (!prevSidebarListByHash.has(hash)) {
            prevSidebarListByHash.set(hash, [key, snapshot]);
          }
        }
        if (change.prevDetail) prevDetailById.set(id, change.prevDetail);
        if (prevInboxList === undefined && change.prevInboxList !== undefined) {
          prevInboxList = change.prevInboxList;
        }
        if (
          prevArchivedInboxCaches === undefined &&
          change.prevArchivedInboxCaches !== undefined
        ) {
          prevArchivedInboxCaches = change.prevArchivedInboxCaches;
        }
        staleKeys.push(...change.staleKeys);
      }

      // Mirror the optimistic patch into any loaded children cache so
      // sub-issue rows on a parent's detail page reflect the change too.
      const idSet = new Set(ids);
      const childrenCaches = qc.getQueriesData<Issue[]>({
        queryKey: [...issueKeys.all(wsId), "children"],
      });
      const prevChildren = new Map<string, Issue[] | undefined>();
      const affectedParentIds = new Set<string>();
      for (const [key, data] of childrenCaches) {
        if (!data?.some((c) => idSet.has(c.id))) continue;
        const parentId = key[key.length - 1];
        if (typeof parentId !== "string") continue;
        affectedParentIds.add(parentId);
        prevChildren.set(parentId, data);
        qc.setQueryData<Issue[]>(issueKeys.children(wsId, parentId), (old) =>
          old?.map((c) => (idSet.has(c.id) ? { ...c, ...normalizeStatusPatch(patch) } : c)),
        );
      }

      return {
        prevLists: [...prevListByHash.values()],
        prevFlatLists: [...prevFlatListByHash.values()],
        prevTableRows: [...prevTableRowByHash.values()],
        prevSidebarLists: [...prevSidebarListByHash.values()],
        prevDetailById,
        prevInboxList,
        prevArchivedInboxCaches,
        inboxWrite,
        staleKeys,
        prevChildren,
        affectedParentIds,
      };
    },
    onError: (_err, _vars, ctx) => rollback(ctx),
    // The server skips items its per-issue guards refuse (a status the
    // issue's workflow does not list, an assignee it cannot take) and reports
    // only how many it wrote. Which ones were skipped is unknown, so the
    // optimistic writes are undone and the affected caches refetched.
    onSuccess: (data, vars, ctx) => {
      const { ids, updates } = vars;
      if (
        data.updated > 0 &&
        (updates.assignee_id !== undefined ||
          updates.assignee_type !== undefined ||
          updates.status !== undefined)
      ) {
        refreshAgentRunsAfterDispatch(qc, wsId, ids);
      }
      if (data.updated >= ids.length) return;
      rollback(ctx);
      qc.invalidateQueries({ queryKey: issueKeys.list(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.myAll(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.flatAll(wsId) });
      for (const id of ids) qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, id) });
    },
    onSettled: (_data, err, _vars, ctx) => {
      settleInboxAfterIssueWrite(qc, wsId, ctx?.inboxWrite, err !== null);
      // Deliberately NOT invalidating issueKeys.list / myAll here: the onMutate
      // pass above is a complete surgical reconcile for the loaded bucketed
      // boards, so a full-board refetch on settle would only re-introduce the
      // flicker the single-issue update already removed. Aggregate / grouped
      // caches that cannot be recomputed from a single-issue patch are
      // refreshed below, plus the specific keys the coordinator flagged as
      // drifted — the surgical replacement for the old blanket "invalidate
      // myAll on project move" safety net (MUL-3669 / #4548).
      // Label and property writes are not patched optimistically; the
      // realtime events usually land first, and this catches a dropped socket.
      if (_vars.labels || _vars.properties) {
        qc.invalidateQueries({ queryKey: issueKeys.list(wsId) });
        qc.invalidateQueries({ queryKey: issueKeys.myAll(wsId) });
        qc.invalidateQueries({ queryKey: issueKeys.flatAll(wsId) });
        for (const id of _vars.ids) qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, id) });
      }
      invalidateIssueDerivatives(qc, wsId, {
        statusOrProjectChanged:
          _vars.updates.status !== undefined ||
          Object.prototype.hasOwnProperty.call(_vars.updates, "project_id"),
      });
      qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
      flushIssueProjectionRefresh(qc, wsId);
      if (ctx) {
        invalidateStaleListKeys(qc, ctx.staleKeys);
      }
      if (ctx?.affectedParentIds && ctx.affectedParentIds.size > 0) {
        for (const parentId of ctx.affectedParentIds) {
          qc.invalidateQueries({
            queryKey: issueKeys.children(wsId, parentId),
          });
        }
        qc.invalidateQueries({ queryKey: issueKeys.childProgress(wsId) });
      }
    },
  });
}

export function useBatchDeleteIssues() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: (ids: string[]) => api.batchDeleteIssues(ids),
    onMutate: async (ids) => {
      await Promise.all([
        qc.cancelQueries({ queryKey: issueKeys.list(wsId) }),
        qc.cancelQueries({ queryKey: issueKeys.myAll(wsId) }),
        qc.cancelQueries({ queryKey: issueKeys.flatAll(wsId) }),
      ]);
      const metadataById = new Map(
        ids.map((id) => [
          id,
          collectDeletedIssueCacheMetadata(qc, wsId, id),
        ]),
      );
      const parentIssueIds = new Set<string>();
      for (const metadata of metadataById.values()) {
        for (const parentId of metadata.parentIssueIds) {
          parentIssueIds.add(parentId);
        }
      }
      await Promise.all(
        Array.from(parentIssueIds).map((parentId) =>
          qc.cancelQueries({ queryKey: issueKeys.children(wsId, parentId) }),
        ),
      );
      const prevLists = qc.getQueriesData<ListIssuesCache>({ queryKey: issueKeys.list(wsId) });
      const prevMyLists = qc.getQueriesData<ListIssuesCache>({
        queryKey: issueKeys.myAll(wsId),
      });
      const prevFlatLists = qc.getQueriesData<IssueFlatCache>({
        queryKey: issueKeys.flatAll(wsId),
      });
      const prevChildren = new Map<string, Issue[] | undefined>();
      for (const parentId of parentIssueIds) {
        prevChildren.set(
          parentId,
          qc.getQueryData<Issue[]>(issueKeys.children(wsId, parentId)),
        );
      }

      for (const id of ids) {
        const metadata = metadataById.get(id);
        pruneDeletedIssueFromListCaches(qc, wsId, id);
        if (metadata) {
          pruneDeletedIssueFromParentChildrenCaches(qc, wsId, id, metadata);
        }
      }
      return {
        prevLists,
        prevMyLists,
        prevFlatLists,
        prevChildren,
        parentIssueIds,
        metadataById,
      };
    },
    onError: (_err, _ids, ctx) => {
      if (ctx?.prevLists) {
        for (const [key, snapshot] of ctx.prevLists) {
          qc.setQueryData(key, snapshot);
        }
      }
      if (ctx?.prevMyLists) {
        for (const [key, snapshot] of ctx.prevMyLists) {
          qc.setQueryData(key, snapshot);
        }
      }
      if (ctx?.prevFlatLists) {
        for (const [key, snapshot] of ctx.prevFlatLists) {
          qc.setQueryData(key, snapshot);
        }
      }
      if (ctx?.prevChildren) {
        for (const [parentId, snapshot] of ctx.prevChildren) {
          qc.setQueryData(issueKeys.children(wsId, parentId), snapshot);
        }
      }
    },
    onSuccess: (data, ids, ctx) => {
      if (data.deleted === ids.length) {
        const { forgetContext } = useRecentContextStore.getState();
        for (const id of ids) {
          forgetContext(wsId, { type: "issue", id });
          cleanupDeletedIssueCaches(qc, wsId, id, ctx?.metadataById.get(id));
        }
        // Same inbox ownership as the single delete: prune this client's rows
        // now instead of waiting for the `issue:deleted` echoes.
        void onInboxIssuesDeleted(qc, wsId, ids);
        return;
      }

      if (ctx?.prevLists) {
        for (const [key, snapshot] of ctx.prevLists) {
          qc.setQueryData(key, snapshot);
        }
      }
      if (ctx?.prevMyLists) {
        for (const [key, snapshot] of ctx.prevMyLists) {
          qc.setQueryData(key, snapshot);
        }
      }
      if (ctx?.prevFlatLists) {
        for (const [key, snapshot] of ctx.prevFlatLists) {
          qc.setQueryData(key, snapshot);
        }
      }
      if (ctx?.prevChildren) {
        for (const [parentId, snapshot] of ctx.prevChildren) {
          qc.setQueryData(issueKeys.children(wsId, parentId), snapshot);
        }
      }
      for (const id of ids) {
        invalidateIssueScopedCaches(qc, wsId, id);
      }
      qc.invalidateQueries({ queryKey: issueKeys.all(wsId) });
      invalidateDeletedIssueDependentCaches(qc, wsId);
      // The server skipped some of the batch and only reports the count, so
      // which inbox rows survived is unknowable client-side — re-read the
      // inbox instead of pruning by id.
      void onInboxInvalidate(qc, wsId);
      void onInboxSummaryInvalidate(qc);
    },
    onSettled: (_data, _err, _ids, ctx) => {
      qc.invalidateQueries({ queryKey: issueKeys.list(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.flatAll(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.projectGanttAll(wsId) });
      qc.invalidateQueries({ queryKey: issueKeys.sidebarAll(wsId) });
      qc.invalidateQueries({ queryKey: projectKeys.all(wsId) });
      if (ctx?.parentIssueIds && ctx.parentIssueIds.size > 0) {
        invalidateDeletedIssueParentCaches(qc, wsId, {
          parentIssueIds: Array.from(ctx.parentIssueIds),
        });
      }
    },
  });
}

// Comments / Timeline

type TimelineCache = TimelineEntry[];

export interface CreateCommentVariables {
  content: string;
  type?: string;
  parentId?: string;
  attachmentIds?: string[];
  /** Optional preview attachments rendered on the optimistic pending bubble. */
  attachments?: Attachment[];
  suppressAgentIds?: string[];
  /** Running turns this comment goes into instead of a follow-up run. */
  steerTaskIds?: string[];
  /** Existing pending comment id when retrying a failed optimistic send. */
  clientId?: string;
  /**
   * Stable Idempotency-Key for this composed message (GH #12953). Generated
   * once per submit and reused on retry; sent as the Idempotency-Key header.
   */
  idempotencyKey?: string;
  /** Optional author id override; defaults to current authenticated user. */
  authorId?: string;
  /** Set `false` to opt out of inserting a pending timeline bubble. */
  optimistic?: boolean;
}

function nextPendingCommentTimestamp(timeline: TimelineCache | undefined): string {
  let latestMs = Date.now();
  if (timeline && timeline.length > 0) {
    for (const entry of timeline) {
      const ts = Date.parse(entry.created_at);
      if (Number.isFinite(ts) && ts >= latestMs) {
        latestMs = ts + 1;
      }
    }
  }
  return new Date(latestMs).toISOString();
}

export function useCreateComment(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: ({
      content,
      type,
      parentId,
      attachmentIds,
      suppressAgentIds,
      steerTaskIds,
      idempotencyKey,
    }: CreateCommentVariables) =>
      api.createComment(
        issueId,
        content,
        type,
        parentId,
        attachmentIds,
        suppressAgentIds,
        steerTaskIds,
        idempotencyKey,
      ),
    onMutate: (vars) => {
      // Pin a stable Idempotency-Key on the vars object before mutationFn runs
      // so retries of the same composed message reuse it (GH #12953). Mutating
      // vars is visible to mutationFn because TanStack Query passes the same
      // object reference through the mutation lifecycle.
      if (!vars.idempotencyKey) {
        if (vars.clientId) {
          const existing = usePendingCommentsStore.getState().getById(issueId, vars.clientId);
          vars.idempotencyKey = existing?.idempotencyKey ?? createSafeId();
        } else {
          vars.idempotencyKey = createSafeId();
        }
      }
      if (vars.optimistic === false) return { clientId: null as string | null };
      const store = usePendingCommentsStore.getState();
      if (vars.clientId) {
        store.markPending(issueId, vars.clientId);
        return { clientId: vars.clientId };
      }
      const authorId = vars.authorId ?? useAuthStore.getState?.()?.user?.id ?? null;
      if (!authorId) return { clientId: null as string | null };
      const timeline = qc.getQueryData<TimelineCache>(issueKeys.timeline(issueId));
      const pending = store.enqueue({
        issueId,
        authorId,
        content: vars.content,
        type: vars.type,
        parentId: vars.parentId ?? null,
        attachmentIds: vars.attachmentIds,
        attachments: vars.attachments,
        suppressAgentIds: vars.suppressAgentIds,
        steerTaskIds: vars.steerTaskIds,
        createdAt: nextPendingCommentTimestamp(timeline),
        idempotencyKey: vars.idempotencyKey,
      });
      return { clientId: pending.clientId };
    },
    onError: (err, _vars, ctx) => {
      if (!ctx?.clientId) return;
      const message = err instanceof Error && err.message ? err.message : undefined;
      usePendingCommentsStore.getState().markFailed(issueId, ctx.clientId, message);
    },
    onSuccess: (comment, _vars, ctx) => {
      if (comment.issue_revision) {
        onIssueAuxiliaryRevision(qc, wsId, issueId, comment.issue_revision);
      } else {
        invalidateIssueOwnerProjections(qc, wsId, issueId);
      }
      invalidateLastActivitySortedIssueLists(qc, wsId);
      flushIssueProjectionRefresh(qc, wsId);
      const entry: TimelineEntry = {
        type: "comment",
        id: comment.id,
        actor_type: comment.author_type,
        actor_id: comment.author_id,
        content: comment.content,
        parent_id: comment.parent_id,
        comment_type: comment.type,
        reactions: comment.reactions ?? [],
        attachments: comment.attachments ?? [],
        created_at: comment.created_at,
        updated_at: comment.updated_at,
        supplements: comment.supplements,
      };
      const steered = !!comment.supplements?.length;
      // Dedupe by id: the `comment:created` WS event may have already added
      // this entry from the broadcast path before this onSuccess fires. Skip
      // the append if the entry is already in the cache — but keep the
      // steering receipts, which that broadcast predates.
      qc.setQueryData<TimelineCache>(issueKeys.timeline(issueId), (old) => {
        if (!old) return [entry];
        if (old.some((e) => e.id === entry.id)) {
          return steered
            ? old.map((e) => (e.id === entry.id && !e.supplements?.length ? { ...e, supplements: entry.supplements } : e))
            : old;
        }
        return sortTimelineEntriesAsc([...old, entry]);
      });
      if (ctx?.clientId) {
        recordCommittedCommentId(ctx.clientId, comment.id);
        usePendingCommentsStore.getState().remove(issueId, ctx.clientId);
      }
      // A steered turn or triggered/reply run now reflects this comment.
      const cachedIssue = wsId
        ? qc.getQueryData<Issue>(issueKeys.detail(wsId, issueId))
        : undefined;
      const parentComment = comment.parent_id
        ? qc
            .getQueryData<TimelineCache>(issueKeys.timeline(issueId))
            ?.find((e) => e.type === "comment" && e.id === comment.parent_id)
        : undefined;
      if (
        steered ||
        commentDispatchedAgent(comment) ||
        isAgentOrSquadAssignee(cachedIssue?.assignee_type) ||
        parentComment?.actor_type === "agent" ||
        comment.trigger_outcomes === undefined
      ) {
        refreshAgentRunsAfterDispatch(qc, wsId, [issueId]);
      }
      // Posting a comment changes the trigger answer itself (the enqueued
      // task now dedupes follow-up triggers), so cached previews for this
      // issue are stale the moment the create lands.
      qc.invalidateQueries({ queryKey: issueKeys.commentTriggerPreview(issueId) });
    },
    // No onSettled invalidate. The `comment:created` WS broadcast keeps
    // the timeline cache fresh after a successful create, and reconnect
    // recovery in useIssueTimeline already invalidates if the connection
    // dropped. Re-fetching on every submit replaces every entry's
    // reference, which forces every memoized CommentCard subtree to
    // re-render (visible as a flash across sibling threads during AI
    // streaming).
  });
}

export function useUpdateComment(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: ({
      commentId,
      content,
      attachmentIds,
      suppressAgentIds,
      contentBase,
      expectedRevision,
    }: {
      commentId: string;
      content: string;
      attachmentIds: string[];
      suppressAgentIds?: string[];
      contentBase?: string;
      expectedRevision?: number;
    }) => api.updateComment(commentId, content, attachmentIds, suppressAgentIds, contentBase, expectedRevision),
    onMutate: async ({ commentId, content, attachmentIds }) => {
      await qc.cancelQueries({ queryKey: issueKeys.timeline(issueId) });
      const prev = qc.getQueryData<TimelineCache>(issueKeys.timeline(issueId));
      const kept = new Set(attachmentIds);
      qc.setQueryData<TimelineCache>(issueKeys.timeline(issueId), (old) =>
        old?.map((e) =>
          e.id === commentId
            ? { ...e, content, attachments: e.attachments?.filter((a) => kept.has(a.id)) }
            : e,
        ),
      );
      return { prev };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prev !== undefined) {
        qc.setQueryData(issueKeys.timeline(issueId), ctx.prev);
      }
    },
    onSuccess: (comment) => {
      if (comment.issue_revision) {
        onIssueAuxiliaryRevision(qc, wsId, issueId, comment.issue_revision);
      } else {
        // Mixed-version fallback: an older backend may have committed the
        // aggregate revision without returning it.
        invalidateIssueOwnerProjections(qc, wsId, issueId);
      }
      invalidateLastActivitySortedIssueLists(qc, wsId);
      flushIssueProjectionRefresh(qc, wsId);
      if (commentDispatchedAgent(comment)) {
        refreshAgentRunsAfterDispatch(qc, wsId, [issueId]);
      }
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
    },
  });
}

export function useDeleteComment(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    // The capability is read when the delete runs, so the route matches the
    // copy the confirmation showed. Older servers delete the replies too.
    mutationFn: async (commentId: string) => {
      const keepReplies = configStore.getState().commentDeleteKeepRepliesSupported;
      await api.deleteComment(commentId, { keepReplies });
      return keepReplies;
    },
    // Not optimistic: whether the comment disappears or stays as a tombstone
    // depends on replies only the server sees for certain (#8296). Once it
    // confirms, mirror its outcome; realtime events and the settle refetch
    // reconcile the rest.
    onSuccess: (keptReplies, commentId) => {
      const prevTimeline = qc.getQueryData<TimelineCache>(issueKeys.timeline(issueId));
      const deletedEntry = prevTimeline?.find((entry) => entry.type === "comment" && entry.id === commentId);
      const reopenedQuestionId =
        deletedEntry?.type === "comment"
          ? deletedEntry.question_answer?.question_comment_id
          : undefined;
      if (wsId && reopenedQuestionId) {
        // The server restored the reminder in the delete's own transaction.
        // Re-read here rather than count on the `inbox:unarchived` echo.
        onInboxQuestionReopened(qc, wsId, issueId, reopenedQuestionId);
        void refreshInboxFromPrimary(qc, wsId);
      }
      qc.setQueryData<TimelineCache>(issueKeys.timeline(issueId), (old) => {
        if (!old) return old;
        return keptReplies
          ? applyCommentDeletion(old, commentId, new Date().toISOString())
          : removeCommentSubtree(old, commentId);
      });
      // The endpoint remains 204 for compatibility, so the local caller has
      // no body carrying issue_revision. The realtime event will narrow this
      // with its revision when connected; this is the no-WS safety net.
      invalidateIssueOwnerProjections(qc, wsId, issueId);
      invalidateLastActivitySortedIssueLists(qc, wsId);
      flushIssueProjectionRefresh(qc, wsId);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
    },
  });
}

// Every comment id in the same thread as `commentId` — the thread root plus
// every descendant. Mirrors the server's thread walk in
// ClearOtherThreadResolutions so the resolve optimistic update can clear sibling
// resolutions exactly as the backend will, instead of briefly showing two
// resolutions until the refetch settles.
function collectThreadCommentIds(
  entries: TimelineCache,
  commentId: string,
): Set<string> {
  const byId = new Map<string, TimelineEntry>();
  for (const e of entries) {
    if (e.type === "comment") byId.set(e.id, e);
  }
  // Walk up to the thread root (cycle-guarded against malformed parent chains).
  let rootId = commentId;
  const guard = new Set<string>();
  let cur = byId.get(commentId);
  while (cur?.parent_id && byId.has(cur.parent_id) && !guard.has(cur.id)) {
    guard.add(cur.id);
    rootId = cur.parent_id;
    cur = byId.get(cur.parent_id);
  }
  // Expand back down over the whole subtree.
  const childrenByParent = new Map<string, string[]>();
  for (const e of byId.values()) {
    if (e.parent_id) {
      const list = childrenByParent.get(e.parent_id) ?? [];
      list.push(e.id);
      childrenByParent.set(e.parent_id, list);
    }
  }
  const ids = new Set<string>([rootId]);
  const stack = [rootId];
  while (stack.length > 0) {
    const id = stack.pop()!;
    for (const child of childrenByParent.get(id) ?? []) {
      if (!ids.has(child)) {
        ids.add(child);
        stack.push(child);
      }
    }
  }
  return ids;
}

/** Prefix of the mutation keys that close a question card: answer and dismiss. */
const questionRequestKey = ["comment-question"] as const;

function pendingQuestionRequests(commentId: string) {
  return {
    mutationKey: questionRequestKey,
    status: "pending" as const,
    predicate: ({ state }: { state: { variables: unknown } }) => {
      const variables = state.variables as string | { commentId: string } | undefined;
      return (typeof variables === "string" ? variables : variables?.commentId) === commentId;
    },
  };
}

/**
 * Whether this client is still answering or dismissing a question comment.
 * Until that settles, the question can look closed and then reopen: the server
 * withdraws an answer whose agent did not start.
 */
export function hasPendingQuestionRequest(qc: QueryClient, commentId: string): boolean {
  return qc.isMutating(pendingQuestionRequests(commentId)) > 0;
}

function closedQuestionConflict(err: unknown): QuestionClosure | undefined {
  if (!(err instanceof ApiError) || err.status !== 409) return;
  const body = err.body;
  if (typeof body !== "object" || body === null || !("question" in body)) return;
  const question = body.question;
  if (typeof question !== "object" || question === null) return;
  if ("question_dismissed" in question && question.question_dismissed) return "dismissed";
  if ("question_answered_at" in question && question.question_answered_at) return "answered";
  return undefined;
}

function settleQuestionInbox(qc: QueryClient, wsId: string, issueId: string, commentId: string, outcome: QuestionClosure) {
  if (!wsId) return;
  void qc.cancelQueries(inboxQueriesExceptSnoozed(wsId));
  void qc.cancelQueries({ queryKey: inboxKeys.unreadSummary() });
  onInboxQuestionClosed(qc, wsId, issueId, commentId, outcome);
  void refreshInboxFromPrimary(qc, wsId);
}

/**
 * Answer an agent question card (MUL-7067). The server answers with the
 * question, now marked answered, and the member's answer comment; both go
 * into the timeline cache in place, deduped against the WS broadcasts that
 * carry the same rows. A failure (including 409, someone else answered
 * first) refetches the timeline so the card shows the accepted answer.
 */
export function useAnswerCommentQuestion(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationKey: [...questionRequestKey, "answer"],
    mutationFn: ({ commentId, answers, note, annotations }: {
      commentId: string;
      answers: AgentQuestionAnswerItem[];
      note?: string;
      annotations?: AgentQuestionAnnotation[];
    }) => api.answerCommentQuestion(commentId, answers, note, annotations),
    onSuccess: ({ question, answer }, { commentId }) => {
      // Answering retires this question's inbox item on the server and
      // subscribes the member to the issue. Patch the active inbox cache
      // immediately so Inbox rows and V1 Needs me / Working split converge
      // without waiting on a debounced WS refetch.
      settleQuestionInbox(qc, wsId, issueId, commentId, "answered");
      if (wsId) refreshSubscribedIssues(qc, wsId);
      if (!question.id || !answer.id) {
        qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
        return;
      }
      const questionEntry = commentToTimelineEntry(question);
      const answerEntry = commentToTimelineEntry(answer);
      qc.setQueryData<TimelineCache>(issueKeys.timeline(issueId), (old) => {
        if (!old) return old;
        const next = old.map((e) =>
          e.id === questionEntry.id
            ? { ...questionEntry, actor_name: e.actor_name, actor_avatar_url: e.actor_avatar_url }
            : e,
        );
        return next.some((e) => e.id === answerEntry.id) ? next : sortTimelineEntriesAsc([...next, answerEntry]);
      });
      // The answer starts the asking agent's next run.
      refreshAgentRunsAfterDispatch(qc, wsId, [issueId]);
    },
    onError: (err, { commentId }) => {
      const outcome = closedQuestionConflict(err);
      if (outcome) settleQuestionInbox(qc, wsId, issueId, commentId, outcome);
      qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
    },
  });
}

/**
 * Dismiss an agent question card without answering it (MUL-11760). The
 * server answers with the question, now closed, which replaces the cached
 * entry. A failure (including 409, it closed meanwhile) refetches the
 * timeline so the card shows how it actually closed.
 */
export function useDismissCommentQuestion(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationKey: [...questionRequestKey, "dismiss"],
    mutationFn: (commentId: string) => api.dismissCommentQuestion(commentId),
    onSuccess: (question, commentId) => {
      settleQuestionInbox(qc, wsId, issueId, commentId, "dismissedByMe");
      if (!question.id) {
        qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
        return;
      }
      const questionEntry = commentToTimelineEntry(question);
      qc.setQueryData<TimelineCache>(issueKeys.timeline(issueId), (old) =>
        old?.map((e) =>
          e.id === questionEntry.id
            ? { ...questionEntry, actor_name: e.actor_name, actor_avatar_url: e.actor_avatar_url }
            : e,
        ),
      );
    },
    onError: (err, commentId) => {
      const outcome = closedQuestionConflict(err);
      if (outcome) settleQuestionInbox(qc, wsId, issueId, commentId, outcome);
      qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
    },
  });
}

export interface IssueTelepathyReplyVariables {
  /** The agent's carrier comment; the reply is posted under it. */
  carrierCommentId: string;
  telepathyId: string;
  content: string;
  sensitive: boolean;
}

/**
 * Reply to a Telepathy message on an issue. Not optimistic: the reply is
 * posted, then the server's comment goes into the timeline (deduped against
 * the `comment:created` broadcast) and the carrier is marked answered from
 * the server's answer. A failure refetches the timeline so the card shows
 * the carrier as the server has it.
 */
export function useReplyToIssueTelepathy(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationFn: ({ carrierCommentId, telepathyId, content, sensitive }: IssueTelepathyReplyVariables) =>
      api.replyToIssueTelepathy(issueId, carrierCommentId, content, { telepathy_id: telepathyId, sensitive }),
    onSuccess: (comment, vars) => {
      if (!comment.id) {
        qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
        qc.invalidateQueries({ queryKey: issueKeys.tasks(issueId) });
        return;
      }
      if (comment.issue_revision) {
        onIssueAuxiliaryRevision(qc, wsId, issueId, comment.issue_revision);
      } else {
        invalidateIssueOwnerProjections(qc, wsId, issueId);
      }
      invalidateLastActivitySortedIssueLists(qc, wsId);
      flushIssueProjectionRefresh(qc, wsId);
      const replyEntry = commentToTimelineEntry(comment);
      const telepathyReply = comment.telepathy_reply ?? {
        telepathy_id: vars.telepathyId,
        sensitive: vars.sensitive,
      };
      qc.setQueryData<TimelineCache>(issueKeys.timeline(issueId), (old) => {
        if (!old) return old;
        let next = old.map((e) => {
          if (e.id === vars.carrierCommentId && e.telepathy?.id === vars.telepathyId) {
            return {
              ...e,
              telepathy: answeredTelepathy(e.telepathy, {
                author_id: comment.author_id,
                comment_id: comment.id,
                sensitive: telepathyReply.sensitive,
                delivery: telepathyReply.delivery,
                replied_at: comment.created_at,
              }),
            };
          }
          // The broadcast may have landed first without the reply marker.
          if (e.id === comment.id && !e.telepathy_reply) return { ...e, telepathy_reply: telepathyReply };
          return e;
        });
        if (!next.some((e) => e.id === replyEntry.id)) {
          next = sortTimelineEntriesAsc([...next, { ...replyEntry, telepathy_reply: telepathyReply }]);
        }
        return next;
      });
      // A reply goes into the live run or starts a new one.
      qc.invalidateQueries({ queryKey: issueKeys.tasks(issueId) });
    },
    onError: () => {
      qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
    },
  });
}

/**
 * The answer or dismissal in flight for a question comment, or null. Read from
 * the mutation cache rather than a hook's own `isPending`, so a card that
 * unmounted and came back still sees the request it sent before.
 */
export function usePendingQuestionRequest(commentId: string): "answer" | "dismiss" | null {
  const pending = useMutationState({
    filters: pendingQuestionRequests(commentId),
    select: (mutation) => mutation.options.mutationKey?.[questionRequestKey.length] as "answer" | "dismiss",
  });
  return pending[0] ?? null;
}

/** The questions whose answer is taking annotations to the server right now. */
export function usePendingAnnotatedAnswerIds(): string[] {
  const pending = useMutationState({
    filters: { mutationKey: [...questionRequestKey, "answer"], status: "pending" },
    select: (mutation) => mutation.state.variables as { commentId: string; annotations?: AgentQuestionAnnotation[] },
  });
  return pending.filter((answer) => answer.annotations?.length).map((answer) => answer.commentId);
}

export function useResolveComment(issueId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ commentId, resolved }: { commentId: string; resolved: boolean }) =>
      resolved ? api.resolveComment(commentId) : api.unresolveComment(commentId),
    onMutate: async ({ commentId, resolved }) => {
      await qc.cancelQueries({ queryKey: issueKeys.timeline(issueId) });
      const prev = qc.getQueryData<TimelineCache>(issueKeys.timeline(issueId));
      qc.setQueryData<TimelineCache>(issueKeys.timeline(issueId), (old) => {
        if (!old) return old;
        // Resolving makes this comment the sole resolution in its thread, so
        // mirror the server (ClearOtherThreadResolutions) and clear every other
        // resolution in the same thread. Without this the cache shows two
        // resolutions until the settle refetch, which is exactly the flash the
        // single-resolution fix removes. Unresolve only clears its own row.
        const threadIds = resolved ? collectThreadCommentIds(old, commentId) : null;
        return old.map((e) => {
          if (e.id === commentId) {
            return {
              ...e,
              resolved_at: resolved ? new Date().toISOString() : null,
              resolved_by_type: resolved ? e.resolved_by_type ?? null : null,
              resolved_by_id: resolved ? e.resolved_by_id ?? null : null,
            };
          }
          if (resolved && e.resolved_at && threadIds?.has(e.id)) {
            return { ...e, resolved_at: null, resolved_by_type: null, resolved_by_id: null };
          }
          return e;
        });
      });
      return { prev };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prev !== undefined) {
        qc.setQueryData(issueKeys.timeline(issueId), ctx.prev);
      }
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
    },
  });
}

export function usePinComment(issueId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ commentId, pinned }: { commentId: string; pinned: boolean }) =>
      pinned ? api.pinComment(commentId) : api.unpinComment(commentId),
    onMutate: async ({ commentId, pinned }) => {
      await qc.cancelQueries({ queryKey: issueKeys.timeline(issueId) });
      const prev = qc.getQueryData<TimelineCache>(issueKeys.timeline(issueId));
      qc.setQueryData<TimelineCache>(issueKeys.timeline(issueId), (old) =>
        old?.map((e) => {
          if (e.id !== commentId || !!e.pinned_at === pinned) return e;
          return pinned
            ? { ...e, pinned_at: new Date().toISOString() }
            : { ...e, pinned_at: null, pinned_by_type: null, pinned_by_id: null };
        }),
      );
      return { prev };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prev !== undefined) {
        qc.setQueryData(issueKeys.timeline(issueId), ctx.prev);
      }
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
    },
  });
}

export function useToggleCommentReaction(issueId: string) {
  const qc = useQueryClient();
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
    onMutate: ({ commentId, emoji, existing, actorId }) => {
      // Fire-and-forget cancelQueries keeps the optimistic cache update
      // synchronous (0ms) in the same tick as mutate().
      void qc.cancelQueries({ queryKey: issueKeys.timeline(issueId) });

      if (existing) {
        let removedIndex = -1;
        patchCommentReactionsInCaches(qc, issueId, commentId, (reactions) => {
          if (removedIndex === -1) {
            removedIndex = reactions.findIndex(
              (r) =>
                r.id === existing.id ||
                (r.emoji === existing.emoji &&
                  r.actor_type === existing.actor_type &&
                  r.actor_id === existing.actor_id),
            );
          }
          return removeCommentReactionFromList(reactions, existing);
        });
        return {
          optimisticId: null as string | null,
          removed: existing,
          removedIndex,
        };
      }

      const resolvedActorId = resolveReactionActorId(actorId);
      const optimisticId = `optimistic-comment-reaction-${++optimisticReactionSeq}-${emoji}`;
      const optimistic: Reaction = {
        id: optimisticId,
        comment_id: commentId,
        actor_type: "member",
        actor_id: resolvedActorId,
        emoji,
        created_at: new Date().toISOString(),
      };
      let inserted = false;
      patchCommentReactionsInCaches(qc, issueId, commentId, (reactions) => {
        const alreadyExists = reactions.some(
          (r) =>
            r.emoji === emoji &&
            r.actor_type === "member" &&
            r.actor_id === resolvedActorId,
        );
        if (alreadyExists) return reactions;
        inserted = true;
        return [...reactions, optimistic];
      });
      return {
        optimisticId: inserted ? optimisticId : null,
        removed: undefined as Reaction | undefined,
        removedIndex: -1,
      };
    },
    onSuccess: (reaction, { commentId, existing }, ctx) => {
      if (reaction) {
        patchCommentReactionsInCaches(qc, issueId, commentId, (reactions) =>
          addCommentReactionToList(reactions, reaction, ctx?.optimisticId),
        );
      } else if (existing) {
        patchCommentReactionsInCaches(qc, issueId, commentId, (reactions) =>
          removeCommentReactionFromList(reactions, existing),
        );
      }
    },
    onError: (_err, { commentId }, ctx) => {
      if (ctx?.optimisticId) {
        const idToRemove = ctx.optimisticId;
        patchCommentReactionsInCaches(qc, issueId, commentId, (reactions) => {
          const next = reactions.filter((r) => r.id !== idToRemove);
          return next.length === reactions.length ? reactions : next;
        });
      } else if (ctx?.removed) {
        const removed = ctx.removed;
        const removedIndex = ctx.removedIndex;
        patchCommentReactionsInCaches(qc, issueId, commentId, (reactions) =>
          reinsertReactionAt(reactions, removed, removedIndex),
        );
      }
    },
    onSettled: () => {
      if (qc.isMutating({ mutationKey: ["toggleCommentReaction", issueId] }) <= 1) {
        qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
      }
    },
  });
}

// Issue-level Reactions

export function useToggleIssueReaction(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  return useMutation({
    mutationKey: ["toggleIssueReaction", issueId] as const,
    mutationFn: async ({
      emoji,
      existing,
    }: ToggleIssueReactionVars) => {
      if (existing) {
        await api.removeIssueReaction(issueId, emoji);
        return null;
      }
      return api.addIssueReaction(issueId, emoji);
    },
    onMutate: ({ emoji, existing, actorId }) => {
      const detailKey = issueKeys.detail(wsId, issueId);
      // Fire-and-forget cancelQueries keeps the optimistic cache update
      // synchronous (0ms) in the same tick as mutate(). A first load is left
      // alone: there is nothing to patch yet, and nothing would restart it.
      if (qc.getQueryData(detailKey)) void qc.cancelQueries({ queryKey: detailKey, exact: true });

      if (existing) {
        let removedIndex = -1;
        qc.setQueryData<Issue>(detailKey, (old) => {
          if (!old) return old;
          const reactions = old.reactions ?? [];
          removedIndex = reactions.findIndex(
            (r) =>
              r.id === existing.id ||
              (r.emoji === existing.emoji &&
                r.actor_type === existing.actor_type &&
                r.actor_id === existing.actor_id),
          );
          const next = reactions.filter(
            (r) =>
              r.id !== existing.id &&
              !(
                r.emoji === existing.emoji &&
                r.actor_type === existing.actor_type &&
                r.actor_id === existing.actor_id
              ),
          );
          return next.length === reactions.length ? old : { ...old, reactions: next };
        });
        return {
          detailKey,
          optimisticId: null as string | null,
          removed: existing,
          removedIndex,
        };
      }

      const resolvedActorId = resolveReactionActorId(actorId);
      const optimisticId = `optimistic-issue-reaction-${++optimisticReactionSeq}-${emoji}`;
      const optimistic: IssueReaction = {
        id: optimisticId,
        issue_id: issueId,
        actor_type: "member",
        actor_id: resolvedActorId,
        emoji,
        created_at: new Date().toISOString(),
      };
      let inserted = false;
      qc.setQueryData<Issue>(detailKey, (old) => {
        if (!old) return old;
        const reactions = old.reactions ?? [];
        const alreadyExists = reactions.some(
          (r) =>
            r.emoji === emoji &&
            r.actor_type === "member" &&
            r.actor_id === resolvedActorId,
        );
        if (alreadyExists) return old;
        inserted = true;
        return { ...old, reactions: [...reactions, optimistic] };
      });
      return {
        detailKey,
        optimisticId: inserted ? optimisticId : null,
        removed: undefined as IssueReaction | undefined,
        removedIndex: -1,
      };
    },
    onSuccess: (reaction, { existing }, ctx) => {
      if (reaction) {
        patchIssueReactions(
          qc,
          wsId,
          issueId,
          addReactionToList(reaction, ctx?.optimisticId),
          reaction.issue_revision,
        );
      } else if (existing) {
        patchIssueReactions(qc, wsId, issueId, removeReactionFromList(existing));
      }
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.optimisticId) {
        const idToRemove = ctx.optimisticId;
        qc.setQueryData<Issue>(ctx.detailKey, (old) => {
          if (!old) return old;
          const reactions = old.reactions ?? [];
          const next = reactions.filter((r) => r.id !== idToRemove);
          return next.length === reactions.length ? old : { ...old, reactions: next };
        });
      } else if (ctx?.removed) {
        const removed = ctx.removed;
        const removedIndex = ctx.removedIndex;
        qc.setQueryData<Issue>(ctx.detailKey, (old) => {
          if (!old) return old;
          const reactions = old.reactions ?? [];
          const next = reinsertReactionAt(reactions, removed, removedIndex);
          return next === reactions ? old : { ...old, reactions: next };
        });
      }
      if (qc.isMutating({ mutationKey: ["toggleIssueReaction", issueId] }) <= 1) {
        qc.invalidateQueries({ queryKey: issueKeys.detail(wsId, issueId), exact: true });
      }
    },
  });
}

// Issue Subscribers

export function useToggleIssueSubscriber(issueId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async ({
      userId,
      userType,
      subscribed,
    }: {
      userId: string;
      userType: "member" | "agent";
      subscribed: boolean;
    }) => {
      if (subscribed) {
        await api.unsubscribeFromIssue(issueId, userId, userType);
      } else {
        await api.subscribeToIssue(issueId, userId, userType);
      }
    },
    onMutate: async ({ userId, userType, subscribed }) => {
      await qc.cancelQueries({ queryKey: issueKeys.subscribers(issueId) });
      const prev = qc.getQueryData<IssueSubscriber[]>(
        issueKeys.subscribers(issueId),
      );

      if (subscribed) {
        qc.setQueryData<IssueSubscriber[]>(
          issueKeys.subscribers(issueId),
          (old) =>
            old?.filter(
              (s) => !(s.user_id === userId && s.user_type === userType),
            ),
        );
      } else {
        const temp: IssueSubscriber = {
          issue_id: issueId,
          user_type: userType,
          user_id: userId,
          reason: "manual",
          created_at: new Date().toISOString(),
        };
        qc.setQueryData<IssueSubscriber[]>(
          issueKeys.subscribers(issueId),
          (old) => {
            // An explicit subscribe rewrites an existing row's reason to
            // manual. The delivery tier is the server's to report, so it is
            // dropped until onSettled refetches it.
            if (
              old?.some(
                (s) => s.user_id === userId && s.user_type === userType,
              )
            )
              return old.map((s) =>
                s.user_id === userId && s.user_type === userType
                  ? { ...s, reason: "manual" as const, delivery: undefined }
                  : s,
              );
            return [...(old ?? []), temp];
          },
        );
      }
      return { prev };
    },
    onError: (_err, _vars, ctx) => {
      if (ctx?.prev)
        qc.setQueryData(issueKeys.subscribers(issueId), ctx.prev);
    },
    onSettled: (_data, _err, { userType }) => {
      qc.invalidateQueries({ queryKey: issueKeys.subscribers(issueId) });
      const wsId = getCurrentWsId();
      if (wsId && userType === "member") void refreshSubscribedIssues(qc, wsId);
    },
  });
}

/**
 * Leave an issue AND its whole sub-tree (MUL-5483). Not optimistic: it writes
 * to an unknown number of other issues' subscriber lists, so there is nothing
 * determinate to patch — invalidate every subscriber query instead and let the
 * server be the source of truth.
 */
export function useUnsubscribeFromIssueSubtree(issueId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async ({
      userId,
      userType,
    }: {
      userId: string;
      userType: "member" | "agent";
    }) => {
      await api.unsubscribeFromIssueSubtree(issueId, userId, userType);
    },
    onSettled: (_data, _err, { userType }) => {
      qc.invalidateQueries({ queryKey: issueKeys.subscribersAll() });
      const wsId = getCurrentWsId();
      if (wsId && userType === "member") void refreshSubscribedIssues(qc, wsId);
    },
  });
}

export function useCancelIssueRun(issueId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (taskId: string) => api.cancelTask(issueId, taskId),
    onSuccess: () => client.invalidateQueries({ queryKey: issueKeys.tasks(issueId) }),
  });
}

export function useRetryTaskSupplement(issueId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ taskId, commentId }: { taskId: string; commentId: string }) =>
      api.retryTaskSupplement(issueId, taskId, commentId),
    onSettled: () => {
      client.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
      client.invalidateQueries({ queryKey: issueKeys.tasks(issueId) });
    },
  });
}

export function useRetryIssueRun(issueId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (taskId: string) => api.rerunIssue(issueId, taskId),
    onSuccess: () => client.invalidateQueries({ queryKey: issueKeys.tasks(issueId) }),
  });
}

export function useReassignQueuedIssueRun(issueId: string) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ taskId, agentId }: { taskId: string; agentId: string }) =>
      api.reassignTask(taskId, agentId),
    onSuccess: (res) => {
      void client.invalidateQueries({ queryKey: issueKeys.tasks(issueId) });
      const wsId = getCurrentWsId();
      if (wsId && res.assignee_updated) {
        void client.invalidateQueries({ queryKey: issueKeys.detail(wsId, issueId) });
        void client.invalidateQueries({ queryKey: issueKeys.list(wsId) });
      }
    },
    onError: () => {
      // Refresh active tasks on conflict (e.g. task was just claimed) so the UI
      // settles onto the live running state immediately.
      void client.invalidateQueries({ queryKey: issueKeys.tasks(issueId) });
    },
  });
}

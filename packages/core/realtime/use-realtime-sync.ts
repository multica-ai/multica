"use client";
import { docKeys } from "../docs/queries";
import { applyDocFolderUpdated, applyDocUpdated } from "../docs/realtime";

import { weixinKeys } from "../weixin/queries";


import { useEffect, useRef } from "react";
import { forgetLocalSearchIndex } from "../search-index/instance";
import { focusManager, partialMatchKey, useQueryClient, type InfiniteData, type Query, type QueryClient, type QueryFilters } from "@tanstack/react-query";
import type { WSClient } from "../api/ws-client";
import {
  holdSyncCauses,
  registerRealtimeSyncTarget,
  runWithSyncCauses,
  type SyncCauses,
} from "../api/realtime-observer";
import type { WSMessage } from "../types/events";
import type { StoreApi, UseBoundStore } from "zustand";
import type { AuthState } from "../auth/store";
import { createLogger } from "../logger";
import { clearWorkspaceStorage } from "../platform/storage-cleanup";
import { defaultStorage } from "../platform/storage";
import { getCurrentWsId, getCurrentSlug } from "../platform/workspace-storage";
import { issueKeys } from "../issues/queries";
import { findCachedIssue } from "../issues/undo";
import type { SidebarIssuesRequest } from "../issues/sidebar-list";
import { refreshIssueUnread } from "../issues/unread";
import { refreshSubscribedIssues, subscribedIssueKeys } from "../issues/subscribed";
import { refreshProjectActivity } from "../projects/activity-refresh";
import { dropRevokedProject, projectKeys } from "../projects/queries";
import { projectResourceKeys } from "../projects/resource-queries";
import { pinKeys } from "../pins/queries";
import { autopilotKeys } from "../autopilots/queries";
import {
  invalidateAutopilotSchedules,
  parseWorkspaceAutomationSettings,
} from "../autopilots/automation-settings";
import { runtimeKeys } from "../runtimes/queries";
import { runVerificationKeys } from "../run-verification/queries";
import { labelKeys } from "../labels/queries";
import { propertyKeys } from "../properties/queries";
import { issueStatusKeys } from "../issue-statuses/queries";
import { issueWorkflowKeys } from "../issue-workflows/queries";
import { issueViewKeys } from "../issue-views/queries";
import { issueViewPrefKeys } from "../issue-views/preferences";
import {
  agentTaskSnapshotKeys,
  workspaceWorkingAgentsKeys,
  agentActivityKeys,
  agentRunCountsKeys,
  agentTasksKeys,
  taskUsageKeys,
} from "../agents/queries";
import { githubKeys } from "../github/queries";
import { useGitHubConnectionStore } from "../github/connection-store";
import { larkKeys } from "../lark/queries";
import { slackKeys } from "../slack/queries";
import { dingtalkKeys } from "../dingtalk/queries";
import { wecomKeys } from "../wecom/queries";
import { telegramKeys } from "../telegram/queries";
import {
  onIssueCreated,
  onIssueUpdated,
  onIssueDuplicateMarkChanged,
  onIssueDeleted,
  onIssueLabelsChanged,
  onIssuePropertiesChanged,
  onIssueMetadataChanged,
  onIssueAuxiliaryRevision,
  onIssueCommentRevision,
  onIssueReactionAdded,
  onIssueReactionRemoved,
  invalidateIssueOwnerProjections,
} from "../issues/ws-updaters";
import {
  invalidateLastActivitySortedIssueLists,
  invalidateUpdatedAtSortedIssueLists,
} from "../issues/cache-coordinator";
import {
  refreshRelationsAfterIssueCreated,
  refreshRelationsAfterIssueDeleted,
  refreshRelationsAfterIssueUpdated,
} from "../issues/relation-refresh";
import {
  allWakeupFilters,
  issueSystemWakeupsOptions,
  issueWakeupsOptions,
  wakeupOverviewFilters,
} from "../issues/wakeups";
import {
  discardCoalescedRefreshes,
  markForCoalescedRefresh,
  onCoalescedRefreshFocusChange,
} from "./coalesced-refresh";
import {
  inboxEventChangesSnoozed,
  onInboxNew,
  onInboxInvalidate,
  onInboxIssueStatusChanged,
  onInboxIssueDeleted,
  onInboxQuestionClosed,
  onInboxQuestionReopened,
  onInboxSummaryInvalidate,
  refreshInboxFromPrimary,
  scheduleInboxRefresh,
} from "../inbox/ws-updaters";
import { noteInboxAutoArchive } from "../inbox/auto-archive";
import { isWorkspaceMulticaV1Enabled, useV1LayoutOverrideStore } from "../navigation/v1-layout-override";
import {
  notificationPreferenceOptions,
  notificationPreferenceKeys,
} from "../notification-preferences/queries";
import { workspaceKeys, workspaceListOptions } from "../workspace/queries";
import { patchAgentStatusFromEvent, showsUnnamedAgent } from "../workspace/ws-updaters";
import { memberLimitKeys } from "../billing/member-limit";
import { guestLimitKeys } from "../billing/guest-limit";
import { isWorkspaceDeletePending } from "../workspace/pending-delete";
import {
  showSystemNotification,
  systemNotificationSuppressedByFocus,
  type SystemNotificationPayload,
} from "../platform/system-notification";
import type { Workspace } from "../types/workspace";
import type { AgentRuntime, AgentTask } from "../types/agent";
import type { RunVerification } from "../types/run-verification";
import { useStarPromptStore } from "../star-prompt";
import {
  chatKeys,
  isTaskMessageTimelineHeld,
  mergeTaskMessagesBySeq,
  sortChatSessions,
  QUICK_ACTIONS_PENDING_TIMEOUT_MS,
} from "../chat/queries";
import { useChatStore } from "../chat";
import { refetchChatSessionsAfterCommit } from "../chat/session-list";
import { connectedAppsKeys } from "../connected-apps/queries";
import { upsertChatMessageToCaches } from "../chat/message-cache";
import {
  promotePendingChatTask,
  removePendingChatTask,
} from "../chat/pending";
import { hasPendingQuestionRequest } from "../issues/mutations";
import { questionDraftKey, useQuestionDraftStore } from "../issues/stores/question-draft-store";
import { resolvePostAuthDestination, useHasOnboarded } from "../paths";
import type {
  IssueTableFacetsRequest,
  IssueTableQuerySpec,
  MemberAddedPayload,
  WorkspaceDeletedPayload,
  WorkspaceUpdatedPayload,
  MemberRemovedPayload,
  IssueUpdatedPayload,
  IssueCreatedPayload,
  IssueDeletedPayload,
  IssueAttachmentsChangedPayload,
  IssueLabelsChangedPayload,
  IssueUnreadChangedPayload,
  IssueWakeupSummaryRow,
  SystemWakeup,
  IssueMetadataChangedPayload,
  IssuePropertiesChangedPayload,
  InboxNewPayload,
  InboxBatchArchivedPayload,
  InboxItem,
  NotificationPreferenceResponse,
  CommentCreatedPayload,
  CommentUpdatedPayload,
  CommentDeletedPayload,
  CommentResolvedPayload,
  CommentUnresolvedPayload,
  ActivityCreatedPayload,
  ReactionAddedPayload,
  ReactionRemovedPayload,
  IssueReactionAddedPayload,
  IssueReactionRemovedPayload,
  SubscriberAddedPayload,
  SubscriberRemovedPayload,
  TaskMessagePayload,
  TaskQueuedPayload,
  TaskDispatchPayload,
  TaskRunningPayload,
  TaskWaitingLocalDirectoryPayload,
  TaskCompletedPayload,
  TaskFailedPayload,
  TaskCancelledPayload,
  ChatDonePayload,
  ChatReplyNotificationPayload,
  ChatQuickActionsPayload,
  ChatQuickActionsPendingState,
  ChatQuickActionsFailureState,
  ChatCancelFinalizedPayload,
  ChatWakeupChangedPayload,
  ChatWakeup,
  ChatMessage,
  ChatMessageEventPayload,
  ChatPendingTask,
  ChatMessagesPage,
  ChatSession,
  ChatSessionCreatedPayload,
  ChatSessionsBatchReadPayload,
  ChatSessionsBatchUpdatedPayload,
  InvitationCreatedPayload,
  Issue,
  IssuePullRequestsResponse,
} from "../types";

const chatWsLogger = createLogger("chat.ws");

/**
 * Window over which incoming `task:message` frames are batched into a single
 * timeline cache write (MUL-6396).
 *
 * The first frame after an idle window lands immediately; that is the
 * user-visible leading edge. It also arms a fixed 100ms window for subsequent
 * frames, not reset by later ones, so a sustained stream still costs at most
 * one additional merge/render per window instead of one per frame.
 */
const TASK_MESSAGE_FLUSH_MS = 100;

/**
 * Window over which `task:usage` reports refresh an issue's runs and usage at
 * most once (MUL-11005). The daemon reports a running run's usage every 30s;
 * only its displayed cost moves, so it may lag by up to this window.
 */
export const TASK_USAGE_REFRESH_WINDOW_MS = 60_000;

function listsAnyTask(data: unknown, taskIds: ReadonlySet<string>): boolean {
  return Array.isArray(data) && data.some((task: { id?: unknown } | null) =>
    typeof task?.id === "string" && taskIds.has(task.id));
}

/** Whether a task event can change which of the viewer's runs wait for two-step verification. */
function changesHeldRuns(qc: QueryClient, wsId: string, payload: unknown): boolean {
  const { task_id, status } = (payload ?? {}) as { task_id?: unknown; status?: unknown };
  if (status === "deferred") return true;
  const cached = qc.getQueryData<RunVerification>(runVerificationKeys.all(wsId));
  return cached?.held_runs.some((run) => run.task_id === task_id) ?? false;
}

const logger = createLogger("realtime-sync");

export function invalidateChatMessageQueries(
  qc: QueryClient,
  sessionId: string,
) {
  qc.invalidateQueries({ queryKey: chatKeys.messages(sessionId) });
  qc.invalidateQueries({ queryKey: chatKeys.messagesPage(sessionId) });
}

// refetchPendingChatAggregate marks the current user's cross-session pending
// aggregate stale so it is refetched from the permission-filtering endpoint
// (/api/chat/pending-tasks[/has-any]).
//
// SECURITY (review on PR #5018 / MUL-4159): this is deliberately an
// invalidate, NOT an optimistic setQueryData. Chat `task:*` events are a
// workspace fanout delivered to every member with no creator / agent
// visibility in the payload, so optimistically writing the aggregate from them
// would let one member's task flip another member's FAB to has_pending=true,
// bypassing the server-side permission filter. Invalidation forces the
// authoritative, creator+agent-scoped server response to be the source of
// truth. The has-any key is nested under pendingTasks, so invalidating
// pendingTasks refreshes both the detailed list and the boolean fast-path.
export function refetchPendingChatAggregate(
  qc: QueryClient,
  wsId: string | null | undefined,
) {
  if (!wsId) return;
  qc.invalidateQueries({ queryKey: chatKeys.pendingTasks(wsId) });
}

/**
 * Apply a chat:message event: write the turn's USER message into the message
 * caches, then reconcile authoritatively (MUL-5711).
 *
 * The payload has always carried the whole message; this handler used to read
 * `chat_session_id` off it and drop the rest, which made a human's own prompt
 * the one row that reached the transcript ONLY through the refetch below. Any
 * client that did not write it locally — a second window or device, a send
 * whose HTTP response failed after the server committed, a surface mounting
 * mid-flight — lost it whenever that refetch was dropped, most reliably to the
 * chat:quick_actions cancel. Both caches are staleTime: Infinity, so nothing
 * re-fetched afterwards and the prompt stayed missing until a remount.
 *
 * Only `role: "user"` is written. SendChatMessage is the event's one producer,
 * and an assistant row fabricated from this payload would carry no elapsed_ms /
 * message_kind / quick_actions while still claiming the id that
 * applyChatDoneToCache is about to write properly.
 *
 * The invalidate stays: this payload has no `attachments`, so the reconciling
 * refetch is what fills them in for clients that did not send the message.
 */
export function applyChatMessageToCache(
  qc: QueryClient,
  payload: ChatMessageEventPayload,
) {
  const sessionId = payload.chat_session_id;
  if (payload.role === "user" && payload.message_id) {
    upsertChatMessageToCaches(qc, sessionId, {
      id: payload.message_id,
      chat_session_id: sessionId,
      role: "user",
      content: payload.content ?? "",
      task_id: payload.task_id ?? null,
      created_at: payload.created_at ?? new Date().toISOString(),
      ...(payload.quoted_message ? { quoted_message: payload.quoted_message } : {}),
    });
  }
  invalidateChatMessageQueries(qc, sessionId);
  qc.invalidateQueries({ queryKey: chatKeys.pendingTask(sessionId) });
}

export function applyChatDoneToCache(
  qc: QueryClient,
  payload: ChatDonePayload,
) {
  const sessionId = payload.chat_session_id;
  const taskId = payload.task_id;
  const messageId = payload.message_id;
  const content = payload.content;
  if (messageId && (content !== undefined || (payload.quick_actions?.length ?? 0) > 0)) {
    const assistant: ChatMessage = {
      id: messageId,
      chat_session_id: sessionId,
      role: "assistant",
      content: content ?? "",
      task_id: taskId,
      created_at: payload.created_at ?? new Date().toISOString(),
      elapsed_ms: payload.elapsed_ms ?? null,
      // Carry the kind so a no_response turn renders its placeholder inline
      // without waiting for the reconciling refetch (MUL-4351). Missing →
      // "message" for older servers.
      message_kind: payload.message_kind ?? "message",
      ...(payload.quick_actions !== undefined
        ? { quick_actions: payload.quick_actions }
        : {}),
    };
    // Idempotent against reconnect replay and against a refetch that already
    // landed this row.
    upsertChatMessageToCaches(qc, sessionId, assistant);
  }
  // Replacement is in the messages list now; remove only this task. If a
  // follow-up is queued, it becomes the next head in the same render tick.
  qc.setQueryData<ChatPendingTask>(
    chatKeys.pendingTask(sessionId),
    (old) => removePendingChatTask(old, taskId),
  );
  // Raise/clear the quick-actions placeholder marker. Kept OUTSIDE the
  // message caches deliberately: the authoritative refetch below replaces
  // those, and a flag stored on the message would vanish with it. Explicit
  // `=== true` — older servers omit the field entirely.
  qc.setQueryData<ChatQuickActionsPendingState | null>(
    chatKeys.quickActionsPending(sessionId),
    payload.quick_actions_pending === true && messageId
      ? {
          message_id: messageId,
          task_id: taskId,
          expires_at: Date.now() + QUICK_ACTIONS_PENDING_TIMEOUT_MS,
        }
      : null,
  );
  // Authoritative refetch reconciles redaction / migrations / clients
  // that took the fallback branch above.
  invalidateChatMessageQueries(qc, sessionId);
  qc.invalidateQueries({ queryKey: chatKeys.pendingTask(sessionId) });
}

/**
 * Apply a chat:quick_actions supplement: patch the identified assistant
 * message's quick_actions in both message caches and resolve the pending
 * placeholder. An empty/missing list is terminal ("no suggestions this
 * turn") — the placeholder still resolves.
 *
 * `payload.failed` marks a resolution whose regeneration failed: the carried
 * actions are the turn's UNCHANGED prior pills, so the patch is a no-op, but a
 * failure signal is raised for a view to toast — otherwise an explicit refresh
 * that failed would look identical to one that succeeded with the same
 * suggestions (MUL-5149 review).
 */
export async function applyChatQuickActionsToCache(
  qc: QueryClient,
  payload: ChatQuickActionsPayload,
) {
  const sessionId = payload.chat_session_id;
  const actions = payload.quick_actions ?? [];
  const patch = (m: ChatMessage): ChatMessage =>
    m.id === payload.message_id ? { ...m, quick_actions: actions } : m;
  if (actions.length > 0) {
    // chat:done's invalidate may still have a messages refetch in flight that
    // read the assistant row BEFORE the daemon persisted these actions. Cancel
    // it first so its actions-less response can't land after — and overwrite —
    // the patch below. Both message caches are staleTime: Infinity, so such an
    // overwrite would never self-heal (MUL-5149 stale-refetch race). Cancelling
    // before setQueryData is required: cancelQueries reverts to the pre-fetch
    // state, so patching first would be undone by the revert.
    await Promise.all([
      qc.cancelQueries({ queryKey: chatKeys.messages(sessionId) }),
      qc.cancelQueries({ queryKey: chatKeys.messagesPage(sessionId) }),
    ]);
    qc.setQueryData<ChatMessage[] | undefined>(
      chatKeys.messages(sessionId),
      (old) => old?.map(patch),
    );
    qc.setQueryData<InfiniteData<ChatMessagesPage> | undefined>(
      chatKeys.messagesPage(sessionId),
      (old) =>
        old
          ? {
              ...old,
              pages: old.pages.map((page) => ({
                ...page,
                messages: page.messages.map(patch),
              })),
            }
          : old,
    );
    // Settle the cancel (MUL-5711). cancelQueries defaults to `revert: true`,
    // so the line above does more than ignore the in-flight response — it rolls
    // the cache back to the snapshot taken when that fetch STARTED, dropping
    // rows only that response carried (a peer's user message, anything that
    // landed while this surface was unmounted). With staleTime: Infinity and no
    // further trigger, the hole survived until a remount. Re-invalidating costs
    // one request per supplement and cannot lose the pills: the server persists
    // the actions BEFORE broadcasting this event (SupplementChatQuickActions),
    // so the refetch this schedules reads them back.
    invalidateChatMessageQueries(qc, sessionId);
  }
  // Resolve the marker only when it belongs to THIS message: a late
  // supplement for turn N must not clear the marker turn N+1's chat:done
  // just raised (near-unreachable — the daemon cancels stale passes — but
  // the guard costs one comparison).
  qc.setQueryData<ChatQuickActionsPendingState | null>(
    chatKeys.quickActionsPending(sessionId),
    (current) =>
      current && current.message_id !== payload.message_id ? current : null,
  );
  // Raise a one-shot failure signal on an explicit refresh whose regeneration
  // failed. A view consumes it to toast and clears it; the `at` nonce keeps a
  // repeat failure on the same turn from being deduped away.
  if (payload.failed === true) {
    qc.setQueryData<ChatQuickActionsFailureState | null>(
      chatKeys.quickActionsFailure(sessionId),
      { message_id: payload.message_id, at: Date.now() },
    );
  }
}

type ChatSessionUpdatedPayload = {
  chat_session_id: string;
  title?: string;
  project_id?: string | null;
  pinned?: boolean;
  status?: "active" | "archived";
  updated_at?: string;
};

/**
 * Patch the cached sessions row for a `chat:session_updated` event (rename,
 * pin/unpin, archive/unarchive from any tab/device) instead of refetching the
 * whole list. `pinned` is present only on pin/unpin events and `status` only on
 * archive/unarchive; a plain rename omits both, so absent fields leave existing
 * state untouched. When either changes we re-sort so the row lands in the right
 * place (pin → top; archive → the other list) like the server order.
 *
 * Archiving MUST also zero the row's unread here: the server payload carries
 * only status/updated_at, and chatSessionsOptions is `staleTime: Infinity`, so a
 * stale cache in another tab/device would otherwise keep an archived session's
 * unread badge lit forever — the same MUL-4360 stuck-badge bug, one surface over.
 * This mirrors the archive mutation's optimistic patch and the backend deriving
 * unread_count=0 for archived rows. Unarchive does NOT fabricate a count — the
 * true unread state comes back from the server refetch (last_read_at is
 * untouched), so we leave the row's unread fields as-is for `active`.
 */
function archivedChatSessionPatch(s: ChatSession) {
  const archivedUnread =
    s.status === "archived"
      ? (s.archived_unread_count ?? 0)
      : (s.unread_count ?? (s.has_unread ? 1 : 0));
  return {
    unread_count: 0,
    has_unread: false,
    ...(archivedUnread > 0 ? { archived_unread_count: archivedUnread } : {}),
  };
}

export function applyChatSessionUpdatedToCache(
  qc: QueryClient,
  wsId: string,
  payload: ChatSessionUpdatedPayload,
): void {
  qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), (old) => {
    if (!old) return old;
    const next = old.map((s) =>
      s.id === payload.chat_session_id
        ? {
            ...s,
            title: payload.title ?? s.title,
            ...("project_id" in payload ? { project_id: payload.project_id } : {}),
            pinned: payload.pinned ?? s.pinned,
            status: payload.status ?? s.status,
            updated_at: payload.updated_at || s.updated_at,
            ...(payload.status === "archived"
              ? archivedChatSessionPatch(s)
              : payload.status === "active"
                ? { archived_unread_count: 0 }
                : {}),
          }
        : s,
    );
    return payload.pinned === undefined && payload.status === undefined
      ? next
      : sortChatSessions(next);
  });
}

export function applyChatSessionsBatchReadToCache(
  qc: QueryClient,
  wsId: string,
  payload: ChatSessionsBatchReadPayload,
): void {
  const ids = new Set(payload.chat_session_ids);
  if (ids.size === 0) return;
  qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), (old) =>
    old?.map((s) =>
      ids.has(s.id) ? { ...s, unread_count: 0, has_unread: false } : s,
    ),
  );
}

export function applyChatSessionsBatchUpdatedToCache(
  qc: QueryClient,
  wsId: string,
  payload: ChatSessionsBatchUpdatedPayload,
): void {
  const ids = new Set(payload.chat_session_ids);
  if (ids.size === 0) return;
  qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), (old) => {
    if (!old) return old;
    return sortChatSessions(
      old.map((s) =>
        ids.has(s.id)
          ? {
              ...s,
              status: payload.status,
              updated_at: payload.updated_at || s.updated_at,
              ...(payload.status === "archived"
                ? archivedChatSessionPatch(s)
                : payload.status === "active"
                  ? { archived_unread_count: 0 }
                  : {}),
            }
          : s,
      ),
    );
  });
}

function removeChatMessageFromPageCache(
  qc: QueryClient,
  sessionId: string,
  messageId: string,
) {
  qc.setQueryData<InfiniteData<ChatMessagesPage> | undefined>(
    chatKeys.messagesPage(sessionId),
    (old) => {
      if (!old) return old;
      return {
        ...old,
        pages: old.pages.map((page) => ({
          ...page,
          messages: page.messages.filter((m) => m.id !== messageId),
        })),
      };
    },
  );
}

export function removeChatMessageFromCaches(
  qc: QueryClient,
  sessionId: string,
  messageId: string,
) {
  qc.setQueryData<ChatMessage[]>(
    chatKeys.messages(sessionId),
    (old) => old?.filter((m) => m.id !== messageId) ?? old,
  );
  removeChatMessageFromPageCache(qc, sessionId, messageId);
}

/**
 * Apply a chat:cancel_finalized event (#5219): the deferred outcome of a
 * cancelled chat task, settled after the daemon's transcript flush.
 *
 * - outcome "stopped": a late "Stopped." assistant row was persisted —
 *   insert it exactly like a chat:done message.
 * - outcome "restored": the triggering user message was deleted — drop it
 *   from the caches. The deleted prompt itself never rides this
 *   workspace-wide broadcast: it is durable server-side and only the
 *   initiator's client refetches it through the creator-authorized
 *   draft-restores query, which the session's composer applies and consumes.
 *
 * The draft-restores invalidation is gated to the task's initiator and fails
 * closed when initiator_user_id is missing — nothing is lost either way,
 * because the durable restore is fetched again on the next composer mount or
 * network reconnect. Cache patches stay unconditional — they are no-ops for
 * anyone not viewing the session.
 */
export function applyChatCancelFinalizedToCache(
  qc: QueryClient,
  payload: ChatCancelFinalizedPayload,
  currentUserId?: string,
) {
  const sessionId = payload.chat_session_id;
  if (!sessionId) return;
  if (payload.outcome === "stopped") {
    applyChatDoneToCache(qc, {
      chat_session_id: sessionId,
      task_id: payload.task_id,
      message_id: payload.message_id,
      content: payload.content,
      elapsed_ms: payload.elapsed_ms,
      created_at: payload.created_at,
      message_kind: payload.message_kind,
    });
    return;
  }
  if (payload.outcome === "restored") {
    if (payload.message_id) {
      removeChatMessageFromCaches(qc, sessionId, payload.message_id);
    }
    // Deferred finalization can arrive after a queued successor was promoted.
    // Remove only the cancelled task so a late restore cannot hide newer work.
    qc.setQueryData<ChatPendingTask>(
      chatKeys.pendingTask(sessionId),
      (old) => removePendingChatTask(old, payload.task_id),
    );
    invalidateChatMessageQueries(qc, sessionId);
    qc.invalidateQueries({ queryKey: chatKeys.pendingTask(sessionId) });
    const isInitiator =
      !!payload.initiator_user_id &&
      !!currentUserId &&
      payload.initiator_user_id === currentUserId;
    if (isInitiator) {
      void qc.invalidateQueries({ queryKey: chatKeys.draftRestores(sessionId) });
    }
  }
}

/**
 * Apply a workspace:updated event directly to the cached workspace list.
 * If the incoming `issue_prefix` differs from what's currently cached, also
 * invalidates issueKeys.all for that workspace, since every issue's rendered
 * identifier (`MUL-123`) is recomputed from the workspace prefix at read time.
 *
 * If the workspace isn't in the cached list (first observation), we
 * conservatively invalidate — the prefix is effectively "new" relative to
 * what's cached, so any issues already loaded under the old prefix would
 * be stale anyway.
 */
export function applyWorkspaceUpdatedToCache(
  qc: QueryClient,
  payload: WorkspaceUpdatedPayload,
): void {
  const next = payload.workspace;
  if (next?.id) {
    const list = qc.getQueryData<Workspace[]>(workspaceKeys.list());
    const cached = list?.find((w) => w.id === next.id) ?? null;
    if (cached && cached.issue_prefix !== next.issue_prefix) {
      qc.invalidateQueries({ queryKey: issueKeys.all(next.id) });
    }
    if (
      cached &&
      JSON.stringify(parseWorkspaceAutomationSettings(cached.settings).quietHours) !==
        JSON.stringify(parseWorkspaceAutomationSettings(next.settings).quietHours)
    ) {
      invalidateAutopilotSchedules(qc, next.id);
    }
    if (cached && list) {
      qc.setQueryData<Workspace[]>(
        workspaceKeys.list(),
        list.map((workspace) => (workspace.id === next.id ? next : workspace)),
      );
      return;
    }
    // Do not seed an absent list with one workspace: staleTime is Infinity,
    // so doing so would hide every other membership until a hard refresh.
    qc.invalidateQueries({ queryKey: issueKeys.all(next.id) });
    invalidateAutopilotSchedules(qc, next.id);
  }
  qc.invalidateQueries({ queryKey: workspaceKeys.list() });
}

/**
 * Resolves the slug of the workspace an inbox item originated from, via the
 * cached workspace list (fetched once when the cache is cold).
 *
 * Desktop notification routing must pin to the *source* workspace of the
 * inbox item, not the currently active one: the user can be on workspace B
 * when an `inbox:new` for workspace A arrives, and macOS Notification Center
 * holds banners across workspace switches. Returns null when the workspace
 * cannot be resolved — callers must NOT fall back to the current slug (that
 * recreates the wrong-workspace routing this exists to prevent, #3766) and
 * should show the notification without a deep link instead.
 */
export async function resolveInboxSourceSlug(
  qc: QueryClient,
  workspaceId: string,
): Promise<string | null> {
  if (!workspaceId) return null;
  try {
    const workspaces = await qc.ensureQueryData(workspaceListOptions());
    return workspaces?.find((w) => w.id === workspaceId)?.slug ?? null;
  } catch {
    // Workspace list unavailable (e.g. network hiccup): degrade to a
    // link-less notification rather than guessing a slug.
    return null;
  }
}

/** Whether the recipient sees the item's workspace in the Multica 1.0 layout. */
async function showsV1Inbox(qc: QueryClient, item: InboxItem): Promise<boolean> {
  if (useV1LayoutOverrideStore.getState().classicByUserId[item.recipient_id]) return false;
  try {
    const workspaces = await qc.ensureQueryData(workspaceListOptions());
    return isWorkspaceMulticaV1Enabled(workspaces?.find((w) => w.id === item.workspace_id));
  } catch {
    return false;
  }
}

/**
 * Handles an `inbox:new` event end-to-end: inbox cache invalidation, the
 * focus / mute checks, and the native OS banner. Exported so the handler
 * behavior (not just slug resolution) is testable.
 *
 * Every workspace-scoped read here keys on the ITEM's workspace
 * (`item.workspace_id`), never the currently active one (#3766): the cache
 * invalidation must refresh the source workspace's inbox list / unread
 * count / dock badge, the mute check must honor the source workspace's
 * preference, and the deep link must carry the source workspace's slug.
 */
export async function handleInboxNew(
  qc: QueryClient,
  item: InboxItem,
): Promise<void> {
  const sourceWsId = item.workspace_id;
  if (sourceWsId) void onInboxNew(qc, sourceWsId, item);
  // A new item in ANY workspace can light the workspace-switcher dot, so
  // refresh the cross-workspace summary regardless of the active workspace.
  void onInboxSummaryInvalidate(qc);
  // Moving to in_progress is routine progress (an agent picking the issue
  // up), the same exception the server's delegated-handoff rule makes. The
  // row still lands in the inbox; it just doesn't interrupt with a banner.
  if (item.type === "status_changed" && item.details?.to === "in_progress") return;
  // Fire a native OS notification only when the app isn't focused. When
  // the user is already looking at Multica, the inbox sidebar's unread
  // styling is enough — no need to interrupt with a banner. `desktopAPI`
  // is injected by the preload script; its absence (web app) skips silently.
  if (systemNotificationSuppressedByFocus()) return;
  // "Approved, waiting for CI" is where the work stands, not its result. The
  // Multica 1.0 Inbox keeps it on the Waiting tab; the banner comes with the
  // result. The classic Inbox has no such tab, so it still announces it.
  if (item.details?.request_waiting === "true" && (await showsV1Inbox(qc, item))) return;
  // Resolve the source workspace's slug once: it pins BOTH the mute check
  // and the deep link to the workspace the inbox item BELONGS to, never the
  // currently active one. Reading `getCurrentSlug()` here was the source of
  // wrong-workspace routing (#3766): an `inbox:new` from workspace A arriving
  // while workspace B is active emitted a notification carrying B's slug and
  // A's issue id, deep-linking to an issue B doesn't have.
  const slug = await resolveInboxSourceSlug(qc, sourceWsId);
  // Respect the SOURCE workspace's system-notification preference. Keying the
  // query on `sourceWsId` is not enough: the request resolves its workspace
  // from the `X-Workspace-Slug` header, which follows the ACTIVE workspace —
  // so a cold-cache lookup while viewing B would read B's mute setting and
  // cache it under A's key. Passing the source slug scopes the fetch to A.
  // When the slug can't be resolved we read only an already-warm cache
  // (populated earlier with the correct workspace context) rather than fetch
  // with the wrong one; on network failure we fall through to the default
  // ("all") rather than swallow the banner.
  if (sourceWsId) {
    try {
      const prefData = slug
        ? await qc.ensureQueryData(
            notificationPreferenceOptions(sourceWsId, slug),
          )
        : qc.getQueryData<NotificationPreferenceResponse>(
            notificationPreferenceKeys.all(sourceWsId),
          );
      if (prefData?.preferences?.system_notifications === "muted") return;
    } catch {
      // Fall through with default behavior.
    }
  }
  // `issueKey` matches the inbox page's URL selector (issue id when the
  // item is attached to an issue, otherwise the inbox item id). `itemId`
  // is the inbox row's own id, needed to fire markInboxRead on click.
  // A null slug (workspace list unavailable / item from a workspace this
  // client can't see) still shows the banner — the user should learn about
  // the inbox item — but with an empty slug so the click is a no-op
  // (the inbox bridge ignores empty slugs) instead of routing wrong.
  const payload: SystemNotificationPayload = {
    slug: slug ?? "",
    itemId: item.id,
    issueKey: item.issue_id ?? item.id,
    title: item.title,
    body: item.body ?? "",
  };
  showSystemNotification(payload);
}

export function createChatReplyNotifier(
  qc: QueryClient,
  getUserId: () => string | undefined,
): (payload: ChatReplyNotificationPayload) => Promise<void> {
  const seen = new Set<string>();
  return async (payload) => {
    const messageId = payload.message_id;
    const userId = getUserId();
    if (!payload.workspace_id || !messageId || !payload.chat_session_id || !userId || seen.has(messageId)) return;
    seen.add(messageId);
    if (seen.size > 1_000) seen.delete(seen.values().next().value!);
    if (systemNotificationSuppressedByFocus()) return;

    const slug = await resolveInboxSourceSlug(qc, payload.workspace_id);
    if (!slug) return;
    try {
      const { preferences } = await qc.ensureQueryData(notificationPreferenceOptions(payload.workspace_id, slug));
      if (preferences.system_notifications === "muted" || preferences.chat_replies === "muted") return;
    } catch {
      // Match the existing default-on system-notification behavior.
    }
    if (getUserId() !== userId || systemNotificationSuppressedByFocus()) return;
    showSystemNotification({
      slug,
      itemId: `chat:${messageId}`,
      chatSessionId: payload.chat_session_id,
      title: payload.title,
      body: payload.body,
    });
  };
}

/**
 * No data yet and a request still open — fetching, or paused before a retry
 * (a hidden page pauses retries): a caller may be awaiting it.
 */
function isFirstLoad(query: Query): boolean {
  return query.state.data === undefined && query.state.fetchStatus !== "idle";
}

/**
 * A cron preview that a reconnect has no reason to touch. Its answer depends
 * only on its expression and timezone, so no event missed while disconnected
 * can change a settled answer, and a save validates through a request in
 * flight, which must not be cancelled. A preview whose last request failed
 * (the server was restarting) is refreshed like any other query.
 */
function isSettledOrPendingCronPreview(query: Query): boolean {
  const [scope, , kind] = query.queryKey;
  const [previewScope, , previewKind] = autopilotKeys.cronPreview("", "", "");
  if (scope !== previewScope || kind !== previewKind) return false;
  return query.state.status === "success" || query.state.fetchStatus !== "idle";
}

/**
 * Mark queries for the workspace's coalesced refresh, except those still on
 * their first load. A coalesced refresh cancels a request that began before
 * its mark, and on a first load that request is what a caller awaiting
 * fetchQuery holds (a CSV export reading members and properties, a save
 * validating its schedule), so cancelling it rejects that caller. A plain
 * invalidate joins the request instead.
 */
function markUnlessFirstLoad(qc: QueryClient, wsId: string, filters: readonly QueryFilters[]): void {
  const firstLoads = new Set(filters.flatMap((filter) => qc.getQueryCache().findAll(filter)).filter(isFirstLoad));
  if (firstLoads.size > 0) qc.invalidateQueries({ predicate: (query) => firstLoads.has(query) });
  markForCoalescedRefresh(
    qc,
    wsId,
    filters.map((filter) => ({
      ...filter,
      predicate: (query: Query) => !firstLoads.has(query) && (filter.predicate?.(query) ?? true),
    })),
  );
}

/**
 * Refetch at once on a page that is shown. A hidden page only marks the
 * queries and refetches each once when it is shown again. Marking them stale
 * would not be enough: most never refetch on window focus.
 */
function refreshNowOrOnceShown(qc: QueryClient, wsId: string | null, filters: readonly QueryFilters[]): void {
  if (wsId && !focusManager.isFocused()) markUnlessFirstLoad(qc, wsId, filters);
  else filters.forEach((filter) => qc.invalidateQueries(filter));
}

/**
 * Invalidates workspace and account caches. Used after reconnect and when a
 * new WSClient instance is detected (workspace switch) to recover events
 * missed while disconnected.
 */
function invalidateWorkspaceScopedQueries(qc: QueryClient): void {
  const wsId = getCurrentWsId();
  if (wsId) {
    qc.invalidateQueries({ queryKey: issueKeys.all(wsId) });
    void refreshIssueUnread(qc, wsId);
    qc.invalidateQueries({ queryKey: subscribedIssueKeys.all(wsId) });
    // Through the inbox's own entry point, not a plain invalidate: a reconnect
    // can land during the list's first load, and a plain invalidate would be
    // answered by the request already on the wire (see refreshInboxQuery).
    void onInboxInvalidate(qc, wsId);
    // Workspace catalog, list, and aggregate queries: every open tab
    // reconnects at once, so they go through the coalesced refresh (at most
    // one refetch per window while shown, none while hidden, one when shown
    // again) instead of all refetching in every background tab (#12821).
    markUnlessFirstLoad(qc, wsId, [
      { queryKey: workspaceKeys.members(wsId) },
      { queryKey: workspaceKeys.squads(wsId) },
      { queryKey: workspaceKeys.skills(wsId) },
      { queryKey: workspaceKeys.invitations(wsId) },
      { queryKey: projectKeys.all(wsId) },
      { queryKey: autopilotKeys.all(wsId), predicate: (query) => !isSettledOrPendingCronPreview(query) },
      { queryKey: agentActivityKeys.all(wsId) },
      { queryKey: agentRunCountsKeys.all(wsId) },
      { queryKey: labelKeys.all(wsId) },
      { queryKey: propertyKeys.all(wsId) },
      // A catalog edit missed while disconnected would otherwise sit behind the
      // 5-minute staleTime — long enough to offer a status the server already
      // archived, or to keep painting its old name.
      { queryKey: issueStatusKeys.all(wsId) },
      { queryKey: issueWorkflowKeys.all(wsId) },
      { queryKey: issueViewKeys.all(wsId) },
      { queryKey: issueViewPrefKeys.all(wsId) },
      { queryKey: docKeys.all(wsId) },
      { queryKey: connectedAppsKeys.requests(wsId) },
      ...allWakeupFilters(wsId),
    ]);
    // Always coalesced, first load included (#12821): these stay fresh
    // forever and do not refetch on focus, so a first response read before
    // the reconnect must be followed by a refetch, not joined.
    markForCoalescedRefresh(qc, wsId, [
      { queryKey: workspaceKeys.agents(wsId) },
      { queryKey: workspaceKeys.agentNames(wsId) },
      { queryKey: runtimeKeys.all(wsId) },
      { queryKey: runVerificationKeys.all(wsId) },
    ]);
    // Every open tab reconnects, and these two stay mounted for the whole
    // workspace session. A hidden page only marks them; both refetch on window
    // focus once it is shown, and neither refetches on `online` while hidden.
    const presenceFilters: QueryFilters[] = [
      { queryKey: agentTaskSnapshotKeys.all(wsId) },
      { queryKey: workspaceWorkingAgentsKeys.all(wsId) },
    ];
    if (focusManager.isFocused()) presenceFilters.forEach((filter) => qc.invalidateQueries(filter));
    else void markStaleWhileHidden(qc, presenceFilters);
    // The session list feeds the desktop dock badge, which is on screen while
    // the window is minimized, so it refreshes on a hidden page too.
    const sessionsKey = chatKeys.sessions(wsId);
    qc.invalidateQueries({ queryKey: sessionsKey });
    refreshNowOrOnceShown(qc, wsId, [
      { queryKey: chatKeys.all(wsId), predicate: (query) => !partialMatchKey(query.queryKey, sessionsKey) },
    ]);
  }
  // Cross-workspace, so outside the wsId guard: a reconnect may have missed
  // inbox events from any workspace, so re-pull the switcher-dot summary.
  void onInboxSummaryInvalidate(qc);
  refreshNowOrOnceShown(qc, wsId, [
    // Account invitations can change while only the socket is disconnected,
    // with no browser focus or online event to trigger the fallback refetch.
    { queryKey: workspaceKeys.myInvitations() },
    // Per-issue caches are keyed without wsId, so the issueKeys.all(wsId)
    // prefix above does not reach them. They rely on WS events for freshness,
    // so events missed while disconnected left them stale until a full
    // reload — the inbox showed an agent's new comment while the issue
    // timeline didn't (#3953). Inactive caches only get marked stale and
    // refetch on next mount. This is the only reconnect refresh of the mounted
    // issue: a second one in its hooks would request everything twice.
    { queryKey: issueKeys.timelineAll() },
    { queryKey: issueKeys.subscribersAll() },
    { queryKey: issueKeys.usageAll() },
    { queryKey: issueKeys.attachmentsAll() },
    { queryKey: issueKeys.tasksAll() },
    // Per-chat-session caches are also keyed without wsId, so the
    // chatKeys.all(wsId) prefix above only reaches session lists / aggregates.
    // Message streams rely on WS invalidation with staleTime: Infinity; recover
    // sessions that missed chat/task events while the socket was disconnected.
    { queryKey: chatKeys.messagesAll() },
    { queryKey: chatKeys.messagesPageAll() },
    { queryKey: chatKeys.pendingTaskAll() },
    { queryKey: chatKeys.taskMessagesAll() },
    // A chat:cancel_finalized broadcast missed while disconnected is exactly
    // what the durable draft-restore rows exist for (#5219) — re-pull them so
    // a mounted composer recovers the prompt without a remount.
    { queryKey: chatKeys.draftRestoresAll() },
    { queryKey: chatKeys.wakeupsAll() },
  ]);
  qc.invalidateQueries({ queryKey: workspaceKeys.list() });
}

/** Queries whose membership follows task lifecycle (working / idle agents). */
function workingAgentQueryFilters(wsId: string): QueryFilters[] {
  return [
    { queryKey: workspaceWorkingAgentsKeys.all(wsId) },
    { queryKey: agentTaskSnapshotKeys.all(wsId) },
    {
      queryKey: issueKeys.tableAll(wsId),
      predicate: ({ queryKey }) => {
        const kind = queryKey[3];
        let spec: IssueTableQuerySpec | undefined;
        if (kind === "facets") {
          const request = queryKey[4] as IssueTableFacetsRequest;
          if (request.facets.some((facet) => facet.kind === "working_agents")) return true;
          spec = request.query;
        } else if (kind === "rows" || kind === "groups") {
          spec = queryKey[4] as IssueTableQuerySpec;
        }
        // An explicit empty id list is still a working filter: its next
        // projection may contain newly started work. Other facets also
        // depend on this membership, not only rows and group descriptors.
        return spec?.filters.working_only === true ||
          spec?.filters.idle_only === true ||
          spec?.filters.working_issue_ids !== undefined;
      },
    },
    {
      queryKey: issueKeys.sidebarAll(wsId),
      predicate: ({ queryKey }) => {
        const request = queryKey[4] as SidebarIssuesRequest | undefined;
        return request?.table.filters.working_only === true || request?.table.filters.idle_only === true;
      },
    },
  ];
}

/**
 * Drop requests in flight for a hidden page that has missed a change: they
 * started before it, so their responses must not stand in for the refresh the
 * page makes when it is shown again.
 */
async function cancelInFlight(qc: QueryClient, filters: QueryFilters[]): Promise<void> {
  await Promise.all(filters.map((filter) => qc.cancelQueries(filter)));
}

/**
 * Mark queries stale without requesting them while the page is hidden, for
 * queries whose window-focus refetch reads them again once it is shown.
 */
async function markStaleWhileHidden(qc: QueryClient, filters: QueryFilters[]): Promise<void> {
  await cancelInFlight(qc, filters);
  await Promise.all(filters.map((filter) => qc.invalidateQueries({ ...filter, refetchType: "none" })));
}

type SyncEventHandler = Parameters<WSClient["on"]>[1];

/**
 * `ws.on` / `ws.onAny` that remember realtime sync's own handlers, so the dev
 * toolbar can replay a frame through them alone. Other subscribers stay out
 * of a replay: some answer an event with a server write, such as reading the
 * inbox notification of the issue on screen.
 */
function replayableSubscriptions(ws: WSClient) {
  const handlers = new Map<string, Set<SyncEventHandler>>();
  const anyHandlers = new Set<(msg: WSMessage) => void>();
  return {
    on(event: Parameters<WSClient["on"]>[0], handler: SyncEventHandler) {
      const set = handlers.get(event) ?? new Set();
      handlers.set(event, set);
      set.add(handler);
      const unsubscribe = ws.on(event, handler);
      return () => {
        set.delete(handler);
        unsubscribe();
      };
    },
    onAny(handler: (msg: WSMessage) => void) {
      anyHandlers.add(handler);
      const unsubscribe = ws.onAny(handler);
      return () => {
        anyHandlers.delete(handler);
        unsubscribe();
      };
    },
    replay(msg: WSMessage) {
      for (const handler of handlers.get(msg.type) ?? []) {
        handler(msg.payload, msg.actor_id, msg.actor_type);
      }
      for (const handler of anyHandlers) handler(msg);
    },
  };
}

// task:dispatch stays a run-count trigger: quick-create and autopilot run_only
// enqueue without broadcasting task:queued, so the claim is the first event
// that tells this client a new task exists.
const NON_RUN_COUNT_TASK_EVENTS = new Set([
  "task:running",
  "task:waiting_local_directory",
  "task:coalesced",
]);

const NON_ACTIVITY_TASK_EVENTS = new Set([
  "task:queued",
  "task:dispatch",
  "task:running",
  "task:waiting_local_directory",
  "task:coalesced",
]);

function squadMemberStatusQueryFilter(wsId: string): QueryFilters {
  return {
    queryKey: workspaceKeys.squads(wsId),
    predicate: (query) => query.queryKey[4] === "members-status",
  };
}

export interface RealtimeSyncStores {
  authStore: UseBoundStore<StoreApi<AuthState>>;
}

/**
 * Centralized WS -> store sync. Called once from WSProvider.
 *
 * Uses the "WS as invalidation signal + refetch" pattern:
 * - onAny handler extracts event prefix and calls the matching store refresh
 * - Debounce per-prefix prevents rapid-fire refetches (e.g. bulk issue updates)
 * - Precise handlers only for side effects (toast, navigation, self-check)
 *
 * Per-issue events (comments, activity, reactions, subscribers) are handled
 * both here (invalidation fallback) and by per-page useWSEvent hooks (granular
 * updates). Daemon register events refresh runtimes globally; heartbeats
 * are skipped to avoid excessive refetches.
 *
 * @param client - WebSocket client instance (null when not yet connected)
 * @param stores - Platform-created Zustand store instances for auth and workspace
 * @param onToast - Optional callback for showing toast messages (platform-specific)
 */
export function useRealtimeSync(
  client: WSClient | null,
  stores: RealtimeSyncStores,
  onToast?: (message: string, type?: "info" | "error") => void,
) {
  const { authStore } = stores;
  const qc = useQueryClient();

  // Captured via ref so the (rare) hasOnboarded change doesn't re-subscribe
  // every WS handler in this effect. The resolver reads `.current` at the
  // moment workspace-loss fires, which is what we want.
  const hasOnboarded = useHasOnboarded();
  const hasOnboardedRef = useRef(hasOnboarded);
  hasOnboardedRef.current = hasOnboarded;

  // Main sync: onAny -> refreshMap with debounce
  useEffect(() => {
    if (!client) return;
    const ws = replayableSubscriptions(client);
    const releaseSyncTarget = registerRealtimeSyncTarget({
      replay: ws.replay,
      drop: () => client.drop(),
    });

    const refreshMap: Record<string, () => void> = {
      // Agent and squad members-status queries refresh through the coalesced
      // refresh in onAny.
      member: () => {
        const wsId = getCurrentWsId();
        if (wsId) qc.invalidateQueries({ queryKey: workspaceKeys.members(wsId) });
      },
      // workspace:updated is handled by the specific handler below
      // (compares prefixes to decide whether to also invalidate issues).
      // This generic fallback still fires for workspace:deleted (paired
      // with the specific navigation handler) and any future workspace:*
      // events without dedicated handlers.
      workspace: () => {
        qc.invalidateQueries({ queryKey: workspaceKeys.list() });
      },
      // app_request:changed carries ids only; refetch through the
      // authorized list endpoints.
      app_request: () => {
        const wsId = getCurrentWsId();
        if (wsId) qc.invalidateQueries({ queryKey: connectedAppsKeys.requests(wsId) });
      },
      app_call: () => {
        const wsId = getCurrentWsId();
        if (wsId) qc.invalidateQueries({ queryKey: connectedAppsKeys.calls(wsId) });
      },
      skill: () => {
        const wsId = getCurrentWsId();
        if (wsId) qc.invalidateQueries({ queryKey: workspaceKeys.skills(wsId) });
      },
      project: () => {
        const wsId = getCurrentWsId();
        if (wsId) {
          qc.invalidateQueries({ queryKey: projectKeys.all(wsId) });
          // Workflow responses include the projects using them. Creating,
          // deleting or changing a project also changes that usage list.
          qc.invalidateQueries({ queryKey: issueWorkflowKeys.all(wsId) });
          // The issue table can filter on a project's status, so a
          // project create/update/delete changes which issues a filtered
          // window holds. The payload carries no previous status to compare
          // against, and project writes are rare, so refresh the table
          // queries unconditionally rather than guess.
          qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
          // Deleting a project deletes the saved views scoped to it.
          qc.invalidateQueries({ queryKey: issueViewKeys.all(wsId) });
        }
      },
      squad: () => {
        const wsId = getCurrentWsId();
        if (wsId) {
          qc.invalidateQueries({ queryKey: workspaceKeys.squads(wsId) });
          // squad:deleted triggers assignee transfer — refresh issues too.
          qc.invalidateQueries({ queryKey: issueKeys.all(wsId) });
        }
      },
      label: () => {
        // Label catalogs are independently scoped to issues, agents, and
        // skills. The generic event prefix does not carry the scope into this
        // dispatcher, so refresh all three resource projections. Issue rows
        // embed label snapshots; agent/skill label pickers use their resource
        // cache plus the shared label query tree.
        const wsId = getCurrentWsId();
        if (wsId) {
          qc.invalidateQueries({ queryKey: ["labels", wsId] });
          qc.invalidateQueries({ queryKey: issueKeys.all(wsId) });
          markForCoalescedRefresh(qc, wsId, [{ queryKey: workspaceKeys.agents(wsId) }]);
          qc.invalidateQueries({ queryKey: workspaceKeys.skills(wsId) });
        }
      },
      // The issue status catalog (MUL-6243). An admin edits it in the settings
      // page; every other tab and device is rendering statuses out of it.
      //
      // Invalidate only — the event carries no entry to merge. Issue caches are
      // deliberately NOT dragged along: a row stores the status KEY, and its
      // name, color and category are resolved from this catalog at render time
      // (`useStatusLabel`, `colorOf`), so refetching the catalog is what makes a
      // rename repaint. Pulling every board and list with it would turn one
      // admin rename into a workspace-wide refetch storm on every connected
      // client. (MUL-6458)
      issue_status: () => {
        const wsId = getCurrentWsId();
        if (wsId) {
          qc.invalidateQueries({ queryKey: issueStatusKeys.all(wsId) });
          // Creating or archiving a status also adds it to, or drops it from,
          // the stored Default workflow.
          qc.invalidateQueries({ queryKey: issueWorkflowKeys.all(wsId) });
          // Status-group order is server-owned and depends on catalog positions.
          // Rows/facets and unrelated groupings do not change on catalog edits.
          qc.invalidateQueries({
            queryKey: [...issueKeys.tableAll(wsId), "groups"],
            predicate: (query) => {
              const group = query.queryKey[5];
              return !!group && typeof group === "object" && "kind" in group && group.kind === "status";
            },
          });
        }
      },
      // Workspace workflows (MUL-7420). Same contract as the status catalog:
      // the event carries no row, so every write answers with one list read.
      issue_workflow: () => {
        const wsId = getCurrentWsId();
        if (wsId) qc.invalidateQueries({ queryKey: issueWorkflowKeys.all(wsId) });
      },
      pin: () => {
        const wsId = getCurrentWsId();
        const userId = authStore.getState().user?.id;
        if (wsId && userId) qc.invalidateQueries({ queryKey: pinKeys.all(wsId, userId) });
      },
      issue_view: () => {
        const wsId = getCurrentWsId();
        if (wsId) qc.invalidateQueries({ queryKey: issueViewKeys.all(wsId) });
      },
      // The member's own preferences, saved on another tab or device.
      issue_view_preference: () => {
        const wsId = getCurrentWsId();
        if (!wsId) return;
        // A document with a write still in flight here refetches when that
        // write settles; refetching it now could paint an older copy over the
        // optimistic one. Every other document refreshes now.
        qc.invalidateQueries({
          queryKey: issueViewPrefKeys.all(wsId),
          predicate: (query) => qc.isMutating({ mutationKey: query.queryKey, exact: true }) === 0,
        });
      },
      // Runtime, agent, and squad members-status queries refresh through the
      // coalesced refresh in onAny.
      autopilot: () => {
        const wsId = getCurrentWsId();
        if (wsId) qc.invalidateQueries({ queryKey: autopilotKeys.all(wsId) });
      },
      github_installation: () => {
        const wsId = getCurrentWsId();
        if (wsId) qc.invalidateQueries({ queryKey: githubKeys.installations(wsId) });
      },
      lark_installation: () => {
        const wsId = getCurrentWsId();
        if (wsId) qc.invalidateQueries({ queryKey: larkKeys.installations(wsId) });
      },
      slack_installation: () => {
        const wsId = getCurrentWsId();
        if (wsId) qc.invalidateQueries({ queryKey: slackKeys.installations(wsId) });
      },
      dingtalk_installation: () => {
        const wsId = getCurrentWsId();
        if (wsId) qc.invalidateQueries({ queryKey: dingtalkKeys.installations(wsId) });
      },
      vcs_connection: () => {
        const wsId = getCurrentWsId();
        if (wsId) qc.invalidateQueries({ queryKey: ["vcs", wsId] });
      },
      wecom_installation: () => {
        const wsId = getCurrentWsId();
        if (wsId) qc.invalidateQueries({ queryKey: wecomKeys.installations(wsId) });
      },
      weixin_installation: () => {
        const wsId = getCurrentWsId();
        if (wsId) qc.invalidateQueries({ queryKey: weixinKeys.installations(wsId) });
      },
      telegram_installation: () => {
        const wsId = getCurrentWsId();
        if (wsId) qc.invalidateQueries({ queryKey: telegramKeys.installations(wsId) });
      },
      // Task aggregates follow lifecycle changes. Activity membership,
      // including the presence snapshot, uses the bounded refresh below so it
      // cancels a pre-event first load without repeatedly cancelling its own
      // slow refreshes. task:message and task:progress stay in specificEvents.
      task: () => {
        const wsId = getCurrentWsId();
        if (!wsId) return;
        // 30d activity series and 30d run counts refresh in onAny via
        // markForCoalescedRefresh, narrowed to mutating task events.
        // Per-agent run history is refreshed in onAny, scoped to the run's agent.
        // Squad members-status refreshes through the coalesced refresh in onAny.
        // Comment trigger previews are refreshed in onAny, scoped to the task's
        // issue and coalesced through markForCoalescedRefresh.
        // Issue-trigger previews (assign/status/create/batch) are deliberately
        // NOT invalidated here. Unlike comment triggers, the assign source
        // (create / assignee change) cancels existing tasks before enqueuing, so
        // a task event can never change its verdict; only the status source's
        // pending dedup could, and that preview is advisory — the write path
        // re-evaluates authoritatively, so a rare stale label is harmless.
        // Refetching every mounted preview on every workspace task event caused
        // visible flicker, so the preview now refetches only on input change
        // (signature), mirroring its query design (MUL-3375).
      },
    };

    // Every open tab is its own client and receives every task event of its
    // workspace, and the presence snapshot stays mounted for the whole
    // workspace session. Working-agent membership therefore goes through the
    // coalesced refresh: at most one round per second, none while hidden.
    const scheduleWorkingAgentRefresh = (wsId: string) => {
      markForCoalescedRefresh(qc, wsId, workingAgentQueryFilters(wsId));
    };
    const unsubCoalescedRefreshFocus = focusManager.subscribe((focused) => {
      onCoalescedRefreshFocusChange(qc, focused);
    });

    // Every event that advances an issue's activity can move its project's
    // last_activity_at; see refreshProjectActivity for who refreshes it.
    const scheduleProjectActivityRefresh = (wsId: string) => refreshProjectActivity(qc, wsId);

    const timers = new Map<string, ReturnType<typeof setTimeout>>();
    const timerCauses = new Map<string, SyncCauses>();
    const debouncedRefresh = (prefix: string, fn: () => void) => {
      const existing = timers.get(prefix);
      if (existing) clearTimeout(existing);
      const causes = holdSyncCauses(timerCauses.get(prefix));
      if (causes.length > 0) timerCauses.set(prefix, causes);
      timers.set(
        prefix,
        setTimeout(() => {
          timers.delete(prefix);
          timerCauses.delete(prefix);
          runWithSyncCauses(causes, fn);
        }, 100),
      );
    };

    // Wakeup queries do not poll (issues/wakeups.ts), so these keep an open
    // issue's lists current. Only mounted queries refetch.
    const refreshSystemWakeups = (wsId: string, issueId: string | null | undefined) => {
      if (!issueId) return;
      debouncedRefresh(`issue-system-wakeups:${issueId}`, () => {
        qc.invalidateQueries({ queryKey: issueSystemWakeupsOptions(wsId, issueId).queryKey });
      });
    };
    const refreshIssueWakeups = (wsId: string, issueId: string) => {
      debouncedRefresh(`issue-wakeups:${issueId}`, () => {
        qc.invalidateQueries({ queryKey: issueWakeupsOptions(wsId, issueId).queryKey });
      });
      refreshSystemWakeups(wsId, issueId);
    };
    // The workspace-wide lists and summaries take the coalesced refresh: a
    // board or the Automation page keeps them mounted, and any issue's rules
    // or runs can change them.
    const refreshWakeups = (wsId: string, issueId: string | null | undefined) => {
      markForCoalescedRefresh(qc, wsId, wakeupOverviewFilters(wsId));
      if (issueId) refreshIssueWakeups(wsId, issueId);
    };

    // An issue's runs and usage. Events do not carry the ancestor chain, so a
    // subtree projection (a parent's log including sub-issues) refetches only
    // when it already lists a changed run. A queued run can be new to any of
    // them (a promoted deferred run is queued again), so it, like an event
    // without a task id, still refetches them all (null). A request in flight
    // may have started before the run was queued and land without its new
    // status, so a lifecycle change restarts it too; usage only moves a cost.
    const subtreeChanges = new Map<string, { taskIds: Set<string>; lifecycle: boolean } | null>();
    const noteRunChange = (issueId: string, taskId: string | null, type: string) => {
      const changed = subtreeChanges.get(issueId);
      if (changed === null) return;
      if (!taskId || type === "task:queued") {
        subtreeChanges.set(issueId, null);
        return;
      }
      const next = changed ?? { taskIds: new Set<string>(), lifecycle: false };
      next.taskIds.add(taskId);
      next.lifecycle ||= type !== "task:usage";
      subtreeChanges.set(issueId, next);
    };
    const refreshIssueRuns = (issueId: string | null) => {
      debouncedRefresh(`issue-task:${issueId ?? "all"}`, () => {
        qc.invalidateQueries({ queryKey: issueId ? issueKeys.tasks(issueId) : issueKeys.tasksAll() });
        if (issueId) {
          const changed = subtreeChanges.get(issueId);
          subtreeChanges.delete(issueId);
          qc.invalidateQueries({
            queryKey: issueKeys.tasksAll(),
            predicate: (q) => q.queryKey[3] === "subtree" && (
              !changed ||
              listsAnyTask(q.state.data, changed.taskIds) ||
              (changed.lifecycle && q.state.fetchStatus === "fetching")
            ),
          });
        }
        qc.invalidateQueries({ queryKey: issueId ? issueKeys.usage(issueId) : issueKeys.usageAll() });
      });
    };

    // task:usage repeats for as long as a run lasts. Per issue, the first
    // report refreshes at once and later ones together when the window ends.
    // A lifecycle event refreshes anyway and closes the window, so a final
    // report right after a run ends (e.g. a cancel) still shows at once.
    const usageWindows = new Map<string, { timer: ReturnType<typeof setTimeout>; due: boolean; causes: SyncCauses }>();
    const openUsageWindow = (issueId: string | null) => {
      const key = issueId ?? "all";
      const close = () => {
        const pending = usageWindows.get(key);
        if (!pending?.due) {
          usageWindows.delete(key);
          return;
        }
        usageWindows.set(key, { timer: setTimeout(close, TASK_USAGE_REFRESH_WINDOW_MS), due: false, causes: [] });
        runWithSyncCauses(pending.causes, () => refreshIssueRuns(issueId));
      };
      usageWindows.set(key, { timer: setTimeout(close, TASK_USAGE_REFRESH_WINDOW_MS), due: false, causes: [] });
    };
    const refreshIssueRunsForUsage = (issueId: string | null) => {
      const pending = usageWindows.get(issueId ?? "all");
      if (pending) {
        pending.due = true;
        pending.causes = holdSyncCauses(pending.causes);
        return;
      }
      openUsageWindow(issueId);
      refreshIssueRuns(issueId);
    };
    const closeUsageWindow = (issueId: string | null) => {
      const key = issueId ?? "all";
      const pending = usageWindows.get(key);
      if (pending) clearTimeout(pending.timer);
      usageWindows.delete(key);
    };

    // Event types handled by specific handlers below -- skip generic refresh
    const specificEvents = new Set([
      "workspace:updated",
      "issue:updated", "issue:created", "issue:deleted", "issue_attachments:changed", "issue_labels:changed", "issue_unread:changed", "issue_metadata:changed", "issue_properties:changed", "property:created", "property:updated", "inbox:new",
      "environment:changed", "wakeup:changed",
      "pull_request:linked", "pull_request:updated", "pull_request:unlinked",
      "comment:created", "comment:updated", "comment:deleted",
      "comment:resolved", "comment:unresolved",
      "activity:created",
      "reaction:added", "reaction:removed",
      "issue_reaction:added", "issue_reaction:removed",
      "subscriber:added", "subscriber:removed",
      "daemon:heartbeat",
      // Chat events are handled explicitly below; do not double-invalidate.
      "chat:message", "chat:done", "chat:reply_notification", "chat:project_activity", "chat:quick_actions", "chat:cancel_finalized", "chat:wakeup_changed", "chat:session_read", "chat:sessions_batch_read",
      "chat:session_created", "chat:session_deleted", "chat:session_updated", "chat:sessions_batch_updated",
      // task:message stays out of the prefix path because it fires per
      // streamed message during a long run — invalidating the snapshot on
      // every message would flood the network. Specific chat handlers below
      // still receive it via ws.on() (a separate subscription channel).
      "task:message",
      // task:progress only carries a run's summary text. It changes no task
      // state, so it refreshes neither run history nor any aggregate. No web
      // or desktop surface subscribes to it.
      "task:progress",
      // task:owner_completed is a member-private attribution signal handled
      // explicitly via ws.on("task:owner_completed"); task:completed already
      // owns the task-prefix cache invalidation.
      "task:owner_completed",
      // task:completed / task:failed deliberately NOT here. They reach both
      // onAny (task-prefix invalidation and bounded activity refresh) and the
      // chat-specific ws.on() handlers below through independent subscriptions.
    ]);

    const unsubAny = ws.onAny((msg) => {
      const currentWsId = getCurrentWsId();
      if (currentWsId && showsUnnamedAgent(qc, currentWsId, msg.type, msg.payload)) {
        markForCoalescedRefresh(qc, currentWsId, [{ queryKey: workspaceKeys.agentNames(currentWsId) }]);
      }
      if (specificEvents.has(msg.type)) return;
      const prefix = msg.type.split(":")[0] ?? "";
      if (prefix === "task") {
        const payload = msg.payload as {
          task_id?: unknown;
          agent_id?: unknown;
          issue_id?: unknown;
          doc_id?: unknown;
          chat_session_id?: unknown;
          issue_revision?: unknown;
        };
        const taskId = typeof payload?.task_id === "string" && payload.task_id ? payload.task_id : null;
        const agentId = typeof payload?.agent_id === "string" && payload.agent_id ? payload.agent_id : null;
        const issueId = typeof payload?.issue_id === "string" && payload.issue_id ? payload.issue_id : null;
        const docId = typeof payload?.doc_id === "string" && payload.doc_id ? payload.doc_id : null;
        const chatSessionId = typeof payload?.chat_session_id === "string" && payload.chat_session_id ? payload.chat_session_id : null;
        const wsId = getCurrentWsId();
        // Per-agent run history (Activity tab "Recent work") follows the run's
        // lifecycle. It shows no usage, so task:usage skips it, and a run only
        // changes its own agent's history. An event without an agent id still
        // refreshes every agent's.
        if (wsId && msg.type !== "task:usage") {
          debouncedRefresh(`agent-tasks:${agentId ?? "all"}`, () => {
            qc.invalidateQueries({
              queryKey: agentId ? agentTasksKeys.detail(wsId, agentId) : agentTasksKeys.all(wsId),
            });
          });
        }
        // A doc discussion run only changes that doc's run status.
        if (docId) {
          if (wsId) debouncedRefresh(`doc-task:${docId}`, () => {
            qc.invalidateQueries({ queryKey: docKeys.tasks(wsId, docId) });
          });
        } else if (issueId || !chatSessionId) {
          // A chat run belongs to no issue; only an unscoped event refreshes them all.
          const isTerminalTaskEvent =
            msg.type === "task:completed" ||
            msg.type === "task:failed" ||
            msg.type === "task:cancelled";
          if (issueId) noteRunChange(issueId, taskId, msg.type);
          if (msg.type === "task:usage") {
            refreshIssueRunsForUsage(issueId);
          } else {
            closeUsageWindow(issueId);
            refreshIssueRuns(issueId);
            // A child or blocker run starting/ending changes its parent or
            // blocked issue's waiting signal (child_done / blockers_done), and
            // which sub-issues a parent that waits for delivery still lacks.
            // The Automation page shows each rule's runs.
            // Comment trigger previews answer "who would a send wake right
            // now" — pending/active task checks are scoped to a single issue,
            // so refresh only that issue's previews (falling back to all
            // previews when a non-chat task event omits issue_id).
            if (wsId) {
              const filters: QueryFilters[] = [
                { queryKey: ["issue-waiting-summaries", wsId] },
                {
                  queryKey: ["issue-system-wakeups", wsId],
                  predicate: (query) =>
                    (query.state.data as SystemWakeup[] | undefined)?.some((rule) => rule.timing === "delivered") ?? false,
                },
                { queryKey: ["workspace-wakeups", wsId] },
                {
                  queryKey: issueId
                    ? issueKeys.commentTriggerPreview(issueId)
                    : issueKeys.commentTriggerPreviewAll(),
                },
              ];
              if (isTerminalTaskEvent) filters.push({ queryKey: ["issue-wakeup-summaries", wsId] });
              markForCoalescedRefresh(qc, wsId, filters);
            }
          }
          if (isTerminalTaskEvent && issueId) {
            if (msg.type === "task:completed" && wsId && taskId) {
              const myUserId = authStore.getState().user?.id;
              if (myUserId) {
                // Fallback for older servers that do not emit member-private
                // `task:owner_completed` events: inspect only issues the user
                // already loaded from authorized caches.
                const cachedIssue = findCachedIssue(qc, wsId, issueId);
                const ownsIssue = Boolean(
                  cachedIssue &&
                    ((cachedIssue.creator_type !== "agent" &&
                      cachedIssue.creator_id === myUserId) ||
                      cachedIssue.requester_id === myUserId),
                );
                if (ownsIssue) {
                  useStarPromptStore.getState().reportTaskCompleted({
                    wsId,
                    taskId,
                    agentId: agentId ?? undefined,
                    issueId,
                  });
                }
              }
            }
            const terminalIssueRevision =
              typeof payload.issue_revision === "number" && payload.issue_revision > 0
                ? payload.issue_revision
                : undefined;
            // Reconcile the issue timeline and detail when a run terminates.
            // Task lifecycle events use workspace fanout, while comment:created
            // and activity:created can be dropped or delayed independently
            // (e.g. private project audience lookups, cross-shard relay lag,
            // or a transient disconnect). Use a dedicated debounce key so a
            // follow-up task:queued/task:usage cannot cancel this reconcile.
            debouncedRefresh(`issue-task-terminal:${issueId}`, () => {
              qc.invalidateQueries({ queryKey: issueKeys.timeline(issueId) });
              if (wsId) {
                // The event names the issue revision after the run's last
                // write. A detail already there saw every comment event, so
                // only a lagging one (or an older server's event, which has no
                // revision) is refetched (MUL-11004).
                const detailKey = issueKeys.detail(wsId, issueId);
                const cachedRevision = qc.getQueryData<Issue>(detailKey)?.revision;
                if (
                  terminalIssueRevision === undefined ||
                  cachedRevision === undefined ||
                  cachedRevision < terminalIssueRevision
                ) {
                  qc.invalidateQueries({ queryKey: detailKey });
                }
              }
            });
            // A rule shows how the run it started ended (last_task_status).
            if (wsId) refreshIssueWakeups(wsId, issueId);
          }
        }
      }
      // task:usage reports a live run's token totals again on a timer for as
      // long as the run lasts. It changes usage numbers, not which tasks exist
      // or their state, so it skips working-agent membership, run history and
      // the lifecycle aggregates; only the issue runs and usage above and the
      // reporting run's transcript usage refresh.
      if (msg.type === "task:usage") {
        const wsId = getCurrentWsId();
        // The transcript dialog fetches usage per run; the key is per task, so
        // only a dialog open on this run refetches.
        const taskId = (msg.payload as { task_id?: unknown } | undefined)?.task_id;
        if (wsId && typeof taskId === "string" && taskId) {
          qc.invalidateQueries({ queryKey: taskUsageKeys.detail(wsId, taskId) });
        }
        return;
      }
      if (prefix === "agent" || prefix === "daemon" || prefix === "task") {
        const wsId = getCurrentWsId();
        if (wsId) {
          // Squad members-status derives each agent's working/idle/offline
          // pill from agent, runtime, and task lifecycle transitions. Share a
          // single workspace coalesced batch across all three prefixes without
          // refetching the static squad list summary.
          markForCoalescedRefresh(qc, wsId, [squadMemberStatusQueryFilter(wsId)]);
        }
      }
      if (prefix === "task") {
        const wsId = getCurrentWsId();
        if (wsId) {
          // GetWorkspaceAgentActivity30d filters on `completed_at IS NOT NULL`,
          // so only terminal transitions shift it. GetWorkspaceAgentRunCounts
          // counts tasks created in the trailing 30d, so it shifts on
          // task:queued, or task:dispatch for paths that never send queued
          // (plus terminal fallback if both were missed).
          const aggregateFilters: QueryFilters[] = [];
          if (!NON_ACTIVITY_TASK_EVENTS.has(msg.type)) {
            aggregateFilters.push({ queryKey: agentActivityKeys.last30d(wsId) });
          }
          if (!NON_RUN_COUNT_TASK_EVENTS.has(msg.type)) {
            aggregateFilters.push({ queryKey: agentRunCountsKeys.last30d(wsId) });
          }
          if (changesHeldRuns(qc, wsId, msg.payload)) {
            aggregateFilters.push({ queryKey: runVerificationKeys.all(wsId) });
          }
          if (aggregateFilters.length > 0) {
            markForCoalescedRefresh(qc, wsId, aggregateFilters);
          }
        }
      }
      if (prefix === "agent" || prefix === "task") {
        const wsId = getCurrentWsId();
        if (wsId) scheduleWorkingAgentRefresh(wsId);
      }
      // The agent list (with the agent details under it) and the runtime
      // lists also stay mounted in every tab, and every runtime that goes
      // offline or comes back sends daemon:register to the whole workspace,
      // so they take the same coalesced refresh. Task-lifecycle `agent:status`
      // events (status_only: true) only change status and updated_at, so patch
      // cached rows in place instead of refetching the full list.
      if (
        prefix === "agent" ||
        prefix === "daemon" ||
        msg.type === "skill:updated" ||
        msg.type === "skill:deleted"
      ) {
        const wsId = getCurrentWsId();
        if (wsId) {
          if (
            msg.type === "agent:status" &&
            patchAgentStatusFromEvent(qc, wsId, msg.payload)
          ) {
            // Cached list and detail rows were updated in place.
          } else {
            // daemon:*: shared agents may carry a redacted runtime liveness
            // projection, so the agent list refreshes even when the private
            // runtime is absent from this member's runtime list.
            // skill:updated / skill:deleted: agent lists and details embed
            // skill summaries (description, restricted flag) used by the skills
            // tab and duplication; an edit or a visibility change rewrites them.
            const filters: QueryFilters[] = [{ queryKey: workspaceKeys.agents(wsId) }];
            // An edited agent may have a new name, or have moved in or out of
            // this member's list. A run status change does neither.
            if (prefix === "agent" && (msg.payload as { status_only?: unknown } | undefined)?.status_only !== true) {
              filters.push({ queryKey: workspaceKeys.agentNames(wsId) });
            }
            // A run only counts as active work, which an issue can be waiting
            // for, while its runtime is online.
            if (prefix === "daemon") {
              filters.push(
                { queryKey: runtimeKeys.all(wsId) },
                { queryKey: ["issue-waiting-summaries", wsId] },
                { queryKey: runVerificationKeys.all(wsId) },
              );
            }
            // Comment trigger previews also depend on whether the mentioned
            // agent is archived or has a runtime. Archiving or a runtime
            // teardown cancels its tasks, but those events are scoped to chat
            // sessions or other issues, so the per-issue task-event refresh
            // cannot catch it. Ordinary agent:status (every run start/end) is
            // excluded; only an explicit runtime_bound=false counts as unbound.
            const agentPayload = (msg.payload as { agent?: { runtime_bound?: unknown } } | undefined)?.agent;
            if (
              msg.type === "agent:archived" ||
              msg.type === "agent:restored" ||
              (msg.type === "agent:status" && agentPayload?.runtime_bound === false)
            ) {
              filters.push({ queryKey: issueKeys.commentTriggerPreviewAll() });
            }
            markForCoalescedRefresh(qc, wsId, filters);
          }
        }
      }
      if (prefix === "inbox") {
        // inbox:read / inbox:archived / inbox:unarchived / batch events arrive
        // here. They can originate from a workspace other than the active one
        // (personal events fan out to all the user's connections), so this
        // always refreshes the cross-workspace summary — its dot must clear
        // when another workspace's items are read/archived, and light again
        // when an unread item is restored from the archive.
        const wsId = getCurrentWsId();
        scheduleInboxRefresh(qc, wsId, {
          snoozed: !!wsId && inboxEventChangesSnoozed(qc, wsId, msg.type, msg.payload),
        });
      }
      const refresh = refreshMap[prefix];
      if (refresh) debouncedRefresh(prefix, refresh);
    });

    // --- Specific event handlers (granular cache updates) ---
    // No self-event filtering: actor_id identifies the USER, not the TAB.
    // Filtering by actor_id would block other tabs of the same user.
    // Instead, both mutations and WS handlers use dedup checks to be idempotent.

    // Resource changes made by another client (CLI, another tab, another
    // member) only reach an open project through these events; the local
    // mutations refresh their own client via onSettled.
    const refreshProjectResources = (payload: unknown) => {
      const wsId = getCurrentWsId();
      const projectId = (payload as { project_id?: unknown } | null)?.project_id;
      if (wsId && typeof projectId === "string" && projectId) {
        markForCoalescedRefresh(qc, wsId, [{ queryKey: projectResourceKeys.list(wsId, projectId) }]);
      }
    };
    const unsubProjectResourceEvents = (
      ["project_resource:created", "project_resource:updated", "project_resource:deleted"] as const
    ).map((type) => ws.on(type, refreshProjectResources));

    // Its issues, inbox items, runs and autopilots went with the project, and
    // nothing else tells this member that they did.
    const unsubProjectAccessRevoked = ws.on("project:access_revoked", (payload) => {
      const wsId = getCurrentWsId();
      const projectId = (payload as { project_id?: unknown } | null)?.project_id;
      if (wsId && typeof projectId === "string" && projectId) dropRevokedProject(qc, wsId, projectId);
      invalidateWorkspaceScopedQueries(qc);
    });

    const unsubGitHubInstallationCreated = ws.on("github_installation:created", (payload) => {
      useGitHubConnectionStore.getState().complete(payload);
    });

    const unsubRuntimeRateLimitsUpdated = ws.on("runtime:rate_limits_updated", (payload) => {
      const wsId = getCurrentWsId();
      if (!wsId) return;
      const runtimeId = (payload as { runtime_id?: unknown } | null)?.runtime_id;
      const filters: QueryFilters[] = [{ queryKey: runtimeKeys.rateLimitsAll(wsId) }];
      if (typeof runtimeId === "string" && runtimeId) {
        const cachedRuntimes = qc.getQueryData<AgentRuntime[]>(runtimeKeys.list(wsId));
        if (cachedRuntimes && !cachedRuntimes.some((rt) => rt.id === runtimeId)) {
          return;
        }
        filters.push({ queryKey: runtimeKeys.rateLimits(runtimeId) });
      }
      markForCoalescedRefresh(qc, wsId, filters);
    });

    const unsubIssueUpdated = ws.on("issue:updated", (p) => {
      const payload = p as IssueUpdatedPayload;
      const { issue } = payload;
      if (!issue?.id) return;
      const subtreeFilter = {
        queryKey: issueKeys.tasksAll(),
        predicate: (q: { queryKey: readonly unknown[] }) => q.queryKey[3] === "subtree",
      };
      if (payload.parent_changed) {
        qc.invalidateQueries(subtreeFilter);
      } else if (payload.title_changed) {
        qc.setQueriesData<AgentTask[]>(subtreeFilter, (tasks) => tasks?.map((task) =>
          task.issue_id === issue.id ? { ...task, issue_title: issue.title } : task,
        ));
      }
      // Whose issue it is decides each subscriber's delivery tier, and a
      // reassignment can change that without any subscriber event (MUL-9360).
      if (payload.assignee_changed) {
        qc.invalidateQueries({ queryKey: issueKeys.subscribers(issue.id) });
      }
      const wsId = getCurrentWsId();
      if (wsId) {
        // The sub-issue rule counts the parent's open sub-issues and names its
        // assignee; neither change writes wakeup activity.
        if (payload.status_changed || payload.stage_changed || payload.parent_changed) {
          refreshSystemWakeups(wsId, issue.parent_issue_id);
          if (payload.parent_changed) refreshSystemWakeups(wsId, payload.prev_parent_issue_id);
        }
        // Closing an issue disables its rules without wakeup activity.
        if (payload.status_changed) refreshIssueWakeups(wsId, issue.id);
        else if (payload.assignee_changed) refreshSystemWakeups(wsId, issue.id);
        const overviews: QueryFilters[] = [];
        // Only open issues count, so the summary refreshes when an issue it
        // lists changes status. A paused rule is listed again on reopen.
        const summariesKey = ["issue-wakeup-summaries", wsId];
        if (payload.status_changed) {
          overviews.push({ queryKey: ["issue-wakeup-paused", wsId] });
          if (qc.getQueryData<IssueWakeupSummaryRow[]>(summariesKey)?.some((row) => row.issue_id === issue.id)) {
            overviews.push({ queryKey: summariesKey });
          }
        }
        // Status, parent, or blocker changes can flip child_done / blockers_done
        // waiting signals on related issues even when this issue itself was not
        // listed in the waiting summary, which also shows the issue's title.
        if (payload.status_changed || payload.parent_changed || payload.blockers_changed || payload.title_changed) {
          overviews.push({ queryKey: ["issue-waiting-summaries", wsId] });
        }
        // The Automation page names each rule's issue, and for a sub-issue
        // rule its assignee and the sub-issues it still waits for.
        if (
          payload.status_changed ||
          payload.stage_changed ||
          payload.parent_changed ||
          payload.assignee_changed ||
          payload.title_changed
        ) {
          overviews.push({ queryKey: ["workspace-wakeups", wsId] });
        }
        markForCoalescedRefresh(qc, wsId, overviews);
        // Moving an issue between projects (or into/out of a project) shifts
        // project-scoped working-agent lists for both source and target
        // projects without emitting a task lifecycle event.
        if (payload.project_changed) {
          scheduleWorkingAgentRefresh(wsId);
        }
        refreshRelationsAfterIssueUpdated(qc, wsId, payload);
        onIssueUpdated(qc, wsId, issue, {
          assigneeChanged: payload.assignee_changed,
          statusChanged: payload.status_changed,
          projectChanged: payload.project_changed,
          parentChanged: payload.parent_changed,
          prevParentIssueId: payload.prev_parent_issue_id,
          titleChanged: payload.title_changed,
          priorityChanged: payload.priority_changed,
          startDateChanged: payload.start_date_changed,
          dueDateChanged: payload.due_date_changed,
          // Known only when the server sent both ends of the mark.
          duplicateMarkChanged:
            payload.duplicate_of_issue_id === undefined ||
            payload.prev_duplicate_of_issue_id === undefined
              ? undefined
              : payload.duplicate_of_issue_id !== payload.prev_duplicate_of_issue_id,
        });
        onIssueDuplicateMarkChanged(
          qc,
          wsId,
          issue.id,
          payload.duplicate_of_issue_id,
          payload.prev_duplicate_of_issue_id,
        );
        if (issue.status) {
          onInboxIssueStatusChanged(qc, wsId, issue.id, issue.status);
        }
      }
    });

    const unsubIssueCreated = ws.on("issue:created", (p) => {
      const { issue } = p as IssueCreatedPayload;
      if (!issue) return;
      const wsId = getCurrentWsId();
      if (wsId) {
        refreshRelationsAfterIssueCreated(qc, wsId, issue);
        onIssueCreated(qc, wsId, issue);
        refreshSystemWakeups(wsId, issue.parent_issue_id);
        // It can be a sub-issue its parent waits for, or be waiting itself.
        markForCoalescedRefresh(qc, wsId, [
          { queryKey: ["issue-waiting-summaries", wsId] },
          { queryKey: ["workspace-wakeups", wsId] },
        ]);
      }
    });

    const unsubIssueDeleted = ws.on("issue:deleted", (p) => {
      const { issue_id } = p as IssueDeletedPayload;
      if (!issue_id) return;
      qc.invalidateQueries({ queryKey: issueKeys.tasksAll(), predicate: (q) => q.queryKey[3] === "subtree" });
      const wsId = getCurrentWsId();
      if (wsId) {
        refreshRelationsAfterIssueDeleted(qc, wsId, issue_id);
        onIssueDeleted(qc, wsId, issue_id);
        void onInboxIssueDeleted(qc, wsId, issue_id);
        // The event does not name the parent whose sub-issue rule counted it.
        markForCoalescedRefresh(qc, wsId, [
          ...wakeupOverviewFilters(wsId),
          { queryKey: ["issue-system-wakeups", wsId] },
        ]);
      }
    });

    const unsubIssueLabelsChanged = ws.on("issue_labels:changed", (p) => {
      const { issue_id, labels, issue_revision } = p as IssueLabelsChangedPayload;
      if (!issue_id) return;
      const wsId = getCurrentWsId();
      if (wsId) {
        onIssueLabelsChanged(qc, wsId, issue_id, labels ?? [], issue_revision);
        scheduleProjectActivityRefresh(wsId);
      }
    });

    // Personal; may belong to a workspace other than the open one.
    const unsubIssueUnreadChanged = ws.on("issue_unread:changed", (p) => {
      const { workspace_id } = p as IssueUnreadChangedPayload;
      if (workspace_id) {
        void refreshIssueUnread(qc, workspace_id);
        markForCoalescedRefresh(qc, workspace_id, [
          { queryKey: ["issue-wakeup-summaries", workspace_id] },
          { queryKey: ["issue-waiting-summaries", workspace_id] },
        ]);
      }
    });

    const unsubIssueAttachmentsChanged = ws.on("issue_attachments:changed", (p) => {
      const { issue_id, issue_revision } = p as IssueAttachmentsChangedPayload;
      if (!issue_id) return;
      qc.invalidateQueries({ queryKey: issueKeys.attachments(issue_id) });
      const wsId = getCurrentWsId();
      if (wsId) onIssueAuxiliaryRevision(qc, wsId, issue_id, issue_revision);
    });

    // The event names its issue, so only that issue's environments refetch,
    // not every issue page open in the workspace.
    const unsubEnvironmentChanged = ws.on("environment:changed", (p) => {
      const issueId = (p as { issue_id?: unknown } | null)?.issue_id;
      const wsId = getCurrentWsId();
      if (!wsId || typeof issueId !== "string" || !issueId) return;
      debouncedRefresh(`environment:${issueId}`, () => {
        qc.invalidateQueries({ queryKey: issueKeys.environments(wsId, issueId) });
      });
    });

    // Rules changed without wakeup activity: an edit, a schedule that moved
    // on, an error noted or cleared. Without an issue the workspace default
    // changed.
    const unsubWakeupChanged = ws.on("wakeup:changed", (p) => {
      const issueId = (p as { issue_id?: unknown } | null)?.issue_id;
      const wsId = getCurrentWsId();
      if (!wsId) return;
      if (typeof issueId === "string" && issueId) refreshWakeups(wsId, issueId);
      else markForCoalescedRefresh(qc, wsId, allWakeupFilters(wsId));
    });

    // A PR event names the issues whose PR list it changed: `linked_issue_ids`
    // and/or `issue_id`. Those lists refetch, and so does every cached list
    // that shows the PR: `linked_issue_ids` leaves out manual links, and an
    // issue the PR was just unlinked from is named nowhere. An event naming no
    // issue (older server) refetches every list. Events within one debounce
    // window refetch each list once.
    let pendingPullRequests = { all: false, issueIds: new Set<string>(), prIds: new Set<string>() };
    const refreshPullRequests = () => {
      const { all, issueIds, prIds } = pendingPullRequests;
      pendingPullRequests = { all: false, issueIds: new Set(), prIds: new Set() };
      if (all) {
        qc.invalidateQueries({ queryKey: ["github", "pull-requests"] });
        return;
      }
      qc.invalidateQueries({
        queryKey: ["github", "pull-requests"],
        predicate: (query) => {
          const issueId = query.queryKey[2];
          // The workspace summaries share this prefix with a longer key.
          if (query.queryKey.length !== 3 || typeof issueId !== "string") return false;
          if (issueIds.has(issueId)) return true;
          const prs = (query.state.data as Partial<IssuePullRequestsResponse> | undefined)?.pull_requests;
          return Array.isArray(prs) && prs.some((pr) => prIds.has(pr.id));
        },
      });
      const wsId = getCurrentWsId();
      if (wsId) qc.invalidateQueries({ queryKey: githubKeys.pullRequestSummaries(wsId) });
    };
    const onPullRequestEvent = (p: unknown) => {
      const payload = p as {
        issue_id?: unknown;
        linked_issue_ids?: unknown;
        pull_request?: { id?: unknown } | null;
      } | null;
      const linked = Array.isArray(payload?.linked_issue_ids) ? payload.linked_issue_ids : null;
      const issueId = payload?.issue_id;
      if (!linked && (typeof issueId !== "string" || !issueId)) {
        pendingPullRequests.all = true;
      } else {
        for (const id of [...(linked ?? []), issueId]) {
          if (typeof id === "string" && id) pendingPullRequests.issueIds.add(id);
        }
        const prId = payload?.pull_request?.id;
        if (typeof prId === "string" && prId) pendingPullRequests.prIds.add(prId);
      }
      debouncedRefresh("pull_request", refreshPullRequests);
    };
    const unsubPullRequestEvents = (
      ["pull_request:linked", "pull_request:updated", "pull_request:unlinked"] as const
    ).map((type) => ws.on(type, onPullRequestEvent));

    const unsubIssueMetadataChanged = ws.on("issue_metadata:changed", (p) => {
      const { issue_id, metadata, issue_revision } = p as IssueMetadataChangedPayload;
      if (!issue_id) return;
      const wsId = getCurrentWsId();
      if (wsId) {
        onIssueMetadataChanged(qc, wsId, issue_id, metadata ?? {}, issue_revision);
        scheduleProjectActivityRefresh(wsId);
      }
    });

    const unsubIssuePropertiesChanged = ws.on("issue_properties:changed", (p) => {
      const { issue_id, properties, issue_revision } = p as IssuePropertiesChangedPayload;
      if (!issue_id) return;
      const wsId = getCurrentWsId();
      if (wsId) {
        onIssuePropertiesChanged(qc, wsId, issue_id, properties ?? {}, issue_revision);
        scheduleProjectActivityRefresh(wsId);
        // Value set/unset shifts usage counts only; the plain catalog is
        // unchanged. Only the settings view observes the counted list.
        qc.invalidateQueries({ queryKey: propertyKeys.withUsage(wsId) });
      }
    });

    // Definition changes (create / rename / options / archive) — refetch the
    // catalog; issue caches keep raw value bags so they stay valid.
    const unsubPropertyChanged = ["property:created", "property:updated"].map((event) =>
      ws.on(event as "property:created" | "property:updated", () => {
        const wsId = getCurrentWsId();
        if (wsId) {
          qc.invalidateQueries({ queryKey: propertyKeys.all(wsId) });
          // Group order, supported group types, and unavailable option values
          // are derived from the property definition, not just issue rows.
          qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
        }
      }),
    );

    const unsubInboxNew = ws.on("inbox:new", async (p) => {
      const { item } = p as InboxNewPayload;
      if (!item) return;
      await handleInboxNew(qc, item);
    });

    // Recorded before the refresh the generic inbox handler schedules, so the
    // Inbox knows why the open notification left once the list drops it.
    const unsubInboxBatchArchived = ws.on("inbox:batch-archived", (p) => {
      noteInboxAutoArchive(p as InboxBatchArchivedPayload);
    });

    // --- Timeline event handlers (global fallback) ---
    // These events are also handled granularly by useIssueTimeline when
    // IssueDetail is mounted. This global handler exists to mark the
    // timeline cache stale for issues whose IssueDetail is *not* mounted,
    // so stale data isn't served on next mount (staleTime: Infinity, set on
    // the QueryClient default, relies on this).
    //
    // `refetchType: "none"` is the load-bearing detail: without it, an
    // active IssueDetail observer would refetch the entire timeline on
    // every comment / activity / reaction event. The refetch replaces
    // every entry's reference and busts React.memo on every CommentCard
    // subtree (visible during AI streaming as a flash across all sibling
    // threads, MUL-1941). Inactive observers don't refetch either way;
    // when IssueDetail mounts later, the stale flag triggers the refetch
    // through `refetchOnMount`. Active observers stay fresh via the
    // granular setQueryData handlers in `useIssueTimeline`.
    const invalidateTimeline = (issueId: string) => {
      qc.invalidateQueries({
        queryKey: issueKeys.timeline(issueId),
        refetchType: "none",
      });
    };
    // The issue attachment list is the complete file inventory, labelled with
    // each file's comment. Only comment writes bind, rebind or delete comment
    // files; activity, reactions and resolutions leave it as it is.
    const invalidateCommentFiles = (issueId: string) => {
      qc.invalidateQueries({ queryKey: issueKeys.attachments(issueId) });
    };

    // Only the tree lists docs and folders; an open doc's body and comments
    // are not touched by these.
    const docUnsubs = ([
      "doc:created", "doc_folder:created", "doc_folder:deleted",
    ] as const).map((event) => ws.on(event, () => {
      const wsId = getCurrentWsId();
      if (wsId) void qc.invalidateQueries({ queryKey: docKeys.tree(wsId) });
    }));
    docUnsubs.push(ws.on("doc_folder:updated", (p) => {
      const wsId = getCurrentWsId();
      if (wsId) applyDocFolderUpdated(qc, wsId, p);
    }));
    docUnsubs.push(ws.on("doc:updated", (p) => {
      const wsId = getCurrentWsId();
      if (wsId) applyDocUpdated(qc, wsId, p);
    }));
    docUnsubs.push(ws.on("doc:deleted", (p) => {
      const wsId = getCurrentWsId();
      if (!wsId) return;
      void qc.invalidateQueries({ queryKey: docKeys.tree(wsId) });
      const docId = (p as { doc_id?: string } | undefined)?.doc_id;
      if (docId) void qc.invalidateQueries({ queryKey: docKeys.detail(wsId, docId) });
    }));
    // A discussion changed on one doc: refetch that doc's comments only.
    docUnsubs.push(ws.on("doc_comment:changed", (p) => {
      const wsId = getCurrentWsId();
      const docId = (p as { doc_id?: string } | undefined)?.doc_id;
      if (wsId && docId) void qc.invalidateQueries({ queryKey: docKeys.comments(wsId, docId) });
    }));
    const unsubCommentCreated = ws.on("comment:created", (p) => {
      const payload = p as CommentCreatedPayload;
      const { comment, issue_revision: issueRevision } = payload;
      if (!comment?.issue_id) return;
      invalidateTimeline(comment.issue_id);
      invalidateCommentFiles(comment.issue_id);
      // A new comment bumps the parent issue's updated_at server-side
      // (MUL-5009), so any open board/list sorted by "Updated date" has
      // drifted. Refetch just those keys to re-sort the commented card into
      // place; every other sort is untouched. Only comment:created bumps
      // updated_at, so the other comment events below deliberately do not.
      const wsId = getCurrentWsId();
      if (wsId) {
        invalidateUpdatedAtSortedIssueLists(qc, wsId);
        invalidateLastActivitySortedIssueLists(qc, wsId);
        scheduleProjectActivityRefresh(wsId);
        // A comment carries the owner revision and the two timestamps it
        // moved, not a full Issue snapshot: snapshots one revision behind are
        // advanced in place, the rest are marked for an authoritative fetch.
        if (issueRevision) {
          onIssueCommentRevision(qc, wsId, comment.issue_id, issueRevision, payload);
        } else {
          invalidateIssueOwnerProjections(qc, wsId, comment.issue_id);
        }
      }
    });

    const unsubCommentUpdated = ws.on("comment:updated", (p) => {
      const payload = p as CommentUpdatedPayload;
      const { comment, issue_revision } = payload;
      if (!comment?.issue_id) return;
      // The card may be unmounted, and deleting the answer reopens the question
      // under the same id: drop the unsent answer now or it would come back.
      // Any comment update carries these fields (a pin does too), so while our
      // own request is pending they may not last; its outcome decides instead.
      const questionClosed = comment.question_answered_at || comment.question_dismissed;
      const wsId = getCurrentWsId();
      if (questionClosed && !hasPendingQuestionRequest(qc, comment.id)) {
        useQuestionDraftStore.getState().clearCard(questionDraftKey(comment.issue_id, comment.id));
        const outcome = comment.question_dismissed ? "dismissed" : "answered";
        if (wsId && onInboxQuestionClosed(qc, wsId, comment.issue_id, comment.id, outcome)) {
          void refreshInboxFromPrimary(qc, wsId);
        }
      } else if (comment.question && !questionClosed && wsId) {
        onInboxQuestionReopened(qc, wsId, comment.issue_id, comment.id);
      }
      invalidateTimeline(comment.issue_id);
      invalidateCommentFiles(comment.issue_id);
      if (wsId) {
        invalidateLastActivitySortedIssueLists(qc, wsId);
        scheduleProjectActivityRefresh(wsId);
        if (issue_revision) {
          onIssueCommentRevision(qc, wsId, comment.issue_id, issue_revision, payload);
        } else {
          invalidateIssueOwnerProjections(qc, wsId, comment.issue_id);
        }
      }
    });

    const unsubCommentDeleted = ws.on("comment:deleted", (p) => {
      const payload = p as CommentDeletedPayload;
      const { issue_id, issue_revision } = payload;
      if (!issue_id) return;
      invalidateTimeline(issue_id);
      invalidateCommentFiles(issue_id);
      const wsId = getCurrentWsId();
      if (wsId) {
        invalidateLastActivitySortedIssueLists(qc, wsId);
        scheduleProjectActivityRefresh(wsId);
        if (issue_revision) {
          onIssueCommentRevision(qc, wsId, issue_id, issue_revision, payload);
        } else {
          invalidateIssueOwnerProjections(qc, wsId, issue_id);
        }
      }
    });

    const unsubCommentResolved = ws.on("comment:resolved", (p) => {
      const { comment } = p as CommentResolvedPayload;
      if (comment?.issue_id) invalidateTimeline(comment.issue_id);
    });

    const unsubCommentUnresolved = ws.on("comment:unresolved", (p) => {
      const { comment } = p as CommentUnresolvedPayload;
      if (comment?.issue_id) invalidateTimeline(comment.issue_id);
    });

    const unsubActivityCreated = ws.on("activity:created", (p) => {
      const { issue_id, entry } = p as ActivityCreatedPayload & { entry?: { action?: string } };
      if (issue_id) invalidateTimeline(issue_id);
      if (entry?.action?.startsWith("wakeup_")) {
        const wsId = getCurrentWsId();
        if (wsId) refreshWakeups(wsId, issue_id);
      }
    });

    const unsubReactionAdded = ws.on("reaction:added", (p) => {
      const { issue_id } = p as ReactionAddedPayload;
      if (issue_id) invalidateTimeline(issue_id);
    });

    const unsubReactionRemoved = ws.on("reaction:removed", (p) => {
      const { issue_id } = p as ReactionRemovedPayload;
      if (issue_id) invalidateTimeline(issue_id);
    });

    // --- Issue-level reactions & subscribers (global fallback) ---

    const unsubIssueReactionAdded = ws.on("issue_reaction:added", (p) => {
      const { issue_id, reaction, issue_revision } = p as IssueReactionAddedPayload;
      const wsId = getCurrentWsId();
      if (issue_id && wsId) {
        onIssueReactionAdded(qc, wsId, issue_id, reaction, issue_revision);
      }
    });

    const unsubIssueReactionRemoved = ws.on("issue_reaction:removed", (p) => {
      const { issue_id, issue_revision, ...removed } = p as IssueReactionRemovedPayload;
      const wsId = getCurrentWsId();
      if (issue_id && wsId) {
        onIssueReactionRemoved(qc, wsId, issue_id, removed, issue_revision);
      }
    });

    // The viewer's own subscription changing also moves issues in and out of
    // views filtered by the "subscribed" relation.
    const onSubscriberChanged = (p: SubscriberAddedPayload | SubscriberRemovedPayload) => {
      if (!p.issue_id) return;
      qc.invalidateQueries({ queryKey: issueKeys.subscribers(p.issue_id) });
      const wsId = getCurrentWsId();
      if (wsId && p.user_type === "member" && p.user_id === authStore.getState().user?.id) {
        void refreshSubscribedIssues(qc, wsId);
      }
    };
    const unsubSubscriberAdded = ws.on("subscriber:added", (p) =>
      onSubscriberChanged(p as SubscriberAddedPayload),
    );
    const unsubSubscriberRemoved = ws.on("subscriber:removed", (p) =>
      onSubscriberChanged(p as SubscriberRemovedPayload),
    );

    // --- Side-effect handlers (toast, navigation) ---

    // After the current workspace disappears (deleted or we were kicked out),
    // navigate to another workspace the user still has access to, or to the
    // create-workspace page. We use a full-page navigation: this reliably
    // tears down any in-flight queries / subscriptions tied to the dead
    // workspace without relying on framework-specific routers from here in
    // core.
    const relocateAfterWorkspaceLoss = async (lostWsId: string) => {
      const wsList = await qc.fetchQuery({
        ...workspaceListOptions(),
        staleTime: 0,
      });
      const remaining = wsList.filter((w) => w.id !== lostWsId);
      const target = resolvePostAuthDestination(
        remaining,
        hasOnboardedRef.current,
      );
      if (typeof window !== "undefined") {
        // eslint-disable-next-line no-restricted-syntax -- in-app path, not an external URL; core has no router to hand it to
        window.location.assign(target);
      }
    };

    const unsubWsUpdated = ws.on("workspace:updated", (p) => {
      applyWorkspaceUpdatedToCache(qc, p as WorkspaceUpdatedPayload);
    });

    const unsubWsDeleted = ws.on("workspace:deleted", (p) => {
      const { workspace_id } = p as WorkspaceDeletedPayload;
      // Self-initiated delete: useDeleteWorkspace owns storage cleanup and
      // navigation (both run after the DELETE resolves). Reacting here too
      // would race that flow's navigation with a full-page relocate — the
      // CancelledError + reload combo this guard exists to prevent. This
      // handler only serves deletes initiated elsewhere (other user/device).
      if (isWorkspaceDeletePending(workspace_id)) return;
      // Any deleted workspace, not only the current one: its local search
      // copy must not outlive it.
      void forgetLocalSearchIndex(workspace_id);
      // Event payload has UUID; look up slug from cached workspace list
      // since clearWorkspaceStorage keys are namespaced by slug.
      const wsList = qc.getQueryData<{ id: string; slug: string }[]>(workspaceKeys.list()) ?? [];
      const deletedSlug = wsList.find((w) => w.id === workspace_id)?.slug;
      if (deletedSlug) clearWorkspaceStorage(defaultStorage, deletedSlug);
      if (getCurrentWsId() === workspace_id) {
        logger.warn("current workspace deleted, switching");
        onToast?.("This workspace was deleted", "info");
        relocateAfterWorkspaceLoss(workspace_id);
      }
    });

    const unsubMemberRemoved = ws.on("member:removed", (p) => {
      const { user_id, workspace_id } = p as MemberRemovedPayload;
      const myUserId = authStore.getState().user?.id;
      if (user_id === myUserId) {
        const lostWsId = workspace_id || getCurrentWsId();
        if (lostWsId) void forgetLocalSearchIndex(lostWsId);
        const slug = getCurrentSlug();
        const wsId = getCurrentWsId();
        if (slug && wsId) {
          clearWorkspaceStorage(defaultStorage, slug);
          logger.warn("removed from workspace, switching");
          onToast?.("You were removed from this workspace", "info");
          relocateAfterWorkspaceLoss(wsId);
        }
      } else if (workspace_id && workspace_id === getCurrentWsId()) {
        // Their rules were turned off with them, on any issue.
        markForCoalescedRefresh(qc, workspace_id, allWakeupFilters(workspace_id));
      }
    });

    const unsubMemberAdded = ws.on("member:added", (p) => {
      const { member, workspace_name } = p as MemberAddedPayload;
      const myUserId = authStore.getState().user?.id;
      if (member.user_id === myUserId) {
        qc.invalidateQueries({ queryKey: workspaceKeys.list() });
        qc.invalidateQueries({ queryKey: workspaceKeys.myInvitations() });
        onToast?.(
          `You joined ${workspace_name ?? "a workspace"}`,
          "info",
        );
      }
    });

    // invitation:created — notify the invitee of a new pending invitation
    const unsubInvitationCreated = ws.on("invitation:created", (p) => {
      const { workspace_name } = p as InvitationCreatedPayload;
      qc.invalidateQueries({ queryKey: workspaceKeys.myInvitations() });
      onToast?.(
        `You were invited to ${workspace_name ?? "a workspace"}`,
        "info",
      );
    });

    // invitation:accepted / declined / revoked — refresh invitation lists.
    // The workspace broadcast reaches every online member, so the admin lists
    // refresh unconditionally. The account-level pending list is gated on the
    // acting user: only the invitee who concluded the invite (possibly from
    // another surface or device) needs an immediate refresh even while its
    // cached list is fresh. Without the gate every accept/decline fanout
    // refetches the list once per online member. The actor arrives in the frame
    // envelope (the handler's second argument), not the event payload.
    const unsubInvitationAccepted = ws.on(
      "invitation:accepted",
      (_payload, actorId) => {
        const currentWsId = getCurrentWsId();
        if (currentWsId) {
          qc.invalidateQueries({ queryKey: workspaceKeys.invitations(currentWsId) });
          qc.invalidateQueries({ queryKey: workspaceKeys.members(currentWsId) });
        }
        if (actorId === authStore.getState().user?.id) {
          qc.invalidateQueries({ queryKey: workspaceKeys.myInvitations() });
        }
      },
    );
    const unsubInvitationDeclined = ws.on(
      "invitation:declined",
      (_payload, actorId) => {
        const currentWsId = getCurrentWsId();
        if (currentWsId) {
          qc.invalidateQueries({ queryKey: workspaceKeys.invitations(currentWsId) });
          // A declined invitation frees its member or guest slot.
          qc.invalidateQueries({ queryKey: memberLimitKeys.all(currentWsId) });
          qc.invalidateQueries({ queryKey: guestLimitKeys.all(currentWsId) });
        }
        if (actorId === authStore.getState().user?.id) {
          qc.invalidateQueries({ queryKey: workspaceKeys.myInvitations() });
        }
      },
    );
    const unsubInvitationRevoked = ws.on("invitation:revoked", () => {
      qc.invalidateQueries({ queryKey: workspaceKeys.myInvitations() });
    });

    // --- Chat / task events (global, survives ChatWindow unmount) ---
    //
    // Single source of truth: the Query cache. No Zustand writes here — the
    // earlier mirror caused a race where the cache and store disagreed
    // during the invalidate → refetch window and the UI rendered duplicates.
    //
    // task:message is written directly into the task-messages cache so the
    // live timeline updates in place. chat:message / chat:done /
    // task:completed / task:failed invalidate messages + pending-task so the
    // DB remains authoritative.

    // Two guards stand between the message stream and the renderer
    // (MUL-6396). The server sends this client an issue run's `task:message`
    // only while a view subscribes to that run (MUL-11279), but older servers
    // still broadcast every run in the workspace, and only the handful of runs
    // a user actually opens is ever rendered:
    //
    // 1. Frames are kept only for a task this client already holds a timeline
    //    entry for — opened at some point, and not yet garbage-collected. The
    //    old `(old = [])` default built that entry on first sight instead, so
    //    every client accumulated the transcript of every run its user would
    //    never open, unbounded tool input included.
    // 2. Frames that survive that gate are coalesced into one cache write per
    //    window, so a burst costs one merge and one render instead of N.
    //
    // The entry can be collected between the two, which is why the flush
    // re-checks rather than trusting the gate — see flushTaskMessages.
    const taskMessageBatches = new Map<string, TaskMessagePayload[]>();
    let taskMessageFlushTimer: ReturnType<typeof setTimeout> | null = null;
    let taskMessageCauses: SyncCauses = [];

    const writeTaskMessageBatch = (taskId: string, batch: TaskMessagePayload[]) => {
      // Re-check, because a queued batch may be up to one window old and
      // `setQueryData` does NOT postpone garbage collection — query-core arms
      // that timer when the last observer leaves and never again on write.
      // Closing a transcript while its run keeps streaming therefore has the
      // entry disappear mid-window, and writing then REBUILDS it holding only
      // this batch. With the app-wide `staleTime: Infinity` the next open
      // would read that stub as fresh and never fetch, so everything before it
      // would be missing until the window is reloaded. Dropping the batch
      // instead costs nothing: the rows are persisted, so the next open fetches
      // the whole timeline.
      if (!isTaskMessageTimelineHeld(qc, taskId)) return;
      qc.setQueryData<TaskMessagePayload[]>(
        chatKeys.taskMessages(taskId),
        (old = []) => mergeTaskMessagesBySeq(old, batch),
      );
    };

    const flushTaskMessages = () => {
      taskMessageFlushTimer = null;
      const causes = taskMessageCauses;
      taskMessageCauses = [];

      runWithSyncCauses(causes, () => {
        for (const [taskId, batch] of taskMessageBatches) {
          writeTaskMessageBatch(taskId, batch);
        }
      });
      taskMessageBatches.clear();
    };

    const unsubTaskMessage = ws.on("task:message", (p) => {
      const payload = p as TaskMessagePayload;
      // Cheap Map lookup, and it runs before anything allocates — this is the
      // hot path for every run in the workspace, not just the visible ones.
      if (!isTaskMessageTimelineHeld(qc, payload.task_id)) return;

      // Leading edge: render the first frame after an idle window now. The
      // timer is still armed so the remainder of a burst is coalesced and a
      // continuous stream cannot render more than once per fixed window after
      // this one immediate write.
      if (!taskMessageFlushTimer) {
        writeTaskMessageBatch(payload.task_id, [payload]);
        taskMessageFlushTimer = setTimeout(flushTaskMessages, TASK_MESSAGE_FLUSH_MS);
      } else {
        const batch = taskMessageBatches.get(payload.task_id);
        if (batch) batch.push(payload);
        else taskMessageBatches.set(payload.task_id, [payload]);
        taskMessageCauses = holdSyncCauses(taskMessageCauses);
      }

      chatWsLogger.debug("task:message (global)", {
        task_id: payload.task_id,
        seq: payload.seq,
        type: payload.type,
      });
    });

    // Helpers reused by chat lifecycle handlers.
    //
    // SECURITY (review on PR #5018 / MUL-4159): chat `task:*` events are a
    // *workspace fanout* — every member of the workspace receives them — and
    // the payload carries no creator / agent-visibility. So we must NEVER
    // optimistically write the cross-session pending AGGREGATE
    // (chatKeys.pendingTasks / chatKeys.pendingTasksHasAny) from these events:
    // member B starting a chat task would otherwise flip member A's FAB to
    // has_pending=true, bypassing the server-side permission filter on
    // /api/chat/pending-tasks[/has-any]. Instead we authoritatively (debounced)
    // invalidate the aggregate so it is refetched through the filtering
    // endpoint, which only returns the caller's own creator-owned,
    // accessible-agent tasks.
    //
    // The per-session `pendingTask` cache IS still written directly by the
    // handlers below — it is keyed by chat_session_id and only rendered for a
    // session the user is allowed to open (server-gated), so it is not a
    // cross-user aggregate leak.
    //
    // chat:message is intentionally NOT a trigger (it fires per streamed
    // message and would re-create the request storm MUL-4159 fixed); the
    // aggregate is refreshed only on task lifecycle transitions, which are
    // per-task and low-frequency, then coalesced by the debounce below.
    let aggregateRefreshTimer: ReturnType<typeof setTimeout> | null = null;
    let aggregateCauses: SyncCauses = [];
    const invalidatePendingAggregate = () => {
      if (aggregateRefreshTimer) clearTimeout(aggregateRefreshTimer);
      aggregateCauses = holdSyncCauses(aggregateCauses);
      aggregateRefreshTimer = setTimeout(() => {
        aggregateRefreshTimer = null;
        const causes = aggregateCauses;
        aggregateCauses = [];
        runWithSyncCauses(causes, () => refetchPendingChatAggregate(qc, getCurrentWsId()));
      }, 750);
    };
    const invalidateSessionLists = () => {
      const id = getCurrentWsId();
      if (id) qc.invalidateQueries({ queryKey: chatKeys.sessions(id) });
    };

    const unsubChatMessage = ws.on("chat:message", (p) => {
      const payload = p as ChatMessageEventPayload;
      chatWsLogger.info("chat:message (global)", {
        chat_session_id: payload.chat_session_id,
        role: payload.role,
      });
      // Write the user turn before invalidating so the prompt does not depend
      // on the refetch surviving (MUL-5711) — same shape as chat:done.
      applyChatMessageToCache(qc, payload);
      // NOTE: intentionally does NOT touch the pending aggregate. chat:message
      // fires per streamed message with no status; the aggregate is maintained
      // by the task lifecycle handlers below (MUL-4159).
    });

    const notifyChatReply = createChatReplyNotifier(qc, () => authStore.getState().user?.id);
    const unsubChatReplyNotification = ws.on("chat:reply_notification", (p) => {
      void notifyChatReply(p as ChatReplyNotificationPayload);
    });
    const unsubChatDone = ws.on("chat:done", (p) => {
      const payload = p as ChatDonePayload;
      chatWsLogger.info("chat:done (global)", {
        task_id: payload.task_id,
        chat_session_id: payload.chat_session_id,
        has_message: !!payload.message_id,
      });
      // Inline-insert the assistant message into the messages cache BEFORE
      // clearing pending-task. Both writes land in the same React render
      // tick, so ChatMessageList sees `pendingAlreadyPersisted === true`
      // and the live TimelineView unmounts only after AssistantMessage has
      // mounted — no flicker window. This applies TkDodo's "combine
      // setQueryData (active query) + invalidateQueries (others)" pattern
      // (https://tkdodo.eu/blog/using-web-sockets-with-react-query).
      //
      // Falls back to invalidate-only when the server omits the message
      // payload (older builds). Older clients hitting a newer server also
      // work: they ignore the extra fields and rely on the invalidate
      // below, which keeps the old behavior alive.
      applyChatDoneToCache(qc, payload);
      // NOTE: the pending aggregate is left to the task:completed / task:failed
      // handlers (which carry the task_id needed to remove the right entry).
      // chat:done no longer invalidates it, so a chatty session doesn't refetch
      // the aggregate on every turn (MUL-4159).
      // Assistant message just landed → has_unread may have flipped to true.
      invalidateSessionLists();
      // `chat:done` is creator-private (routed exclusively to ChatSessionOwnerID),
      // unlike workspace-wide `task:completed`. Count only real completed replies.
      const chatWsId = payload.notification?.workspace_id ?? getCurrentWsId();
      const isMeaningfulReply =
        payload.message_kind !== "no_response" &&
        payload.message_kind !== "onboarding_kickoff" &&
        payload.message_kind !== "project_kickoff";
      if (chatWsId && payload.task_id && isMeaningfulReply) {
        useStarPromptStore.getState().reportTaskCompleted({
          wsId: chatWsId,
          taskId: payload.task_id,
          chatSessionId: payload.chat_session_id,
        });
      }
    });

    // Late quick-actions supplement from the daemon's background suggestion
    // pass — patches the finished turn's message in place; no invalidate
    // needed (the payload is authoritative and tiny).
    const unsubChatQuickActions = ws.on("chat:quick_actions", (p) => {
      const payload = p as ChatQuickActionsPayload;
      chatWsLogger.info("chat:quick_actions (global)", {
        task_id: payload.task_id,
        chat_session_id: payload.chat_session_id,
        count: payload.quick_actions?.length ?? 0,
      });
      void applyChatQuickActionsToCache(qc, payload);
    });

    // Deferred cancellation outcome (#5219): the server settles the
    // empty/non-empty judgment only after the daemon's transcript flush, so
    // this event arrives seconds after the cancel HTTP response — nothing
    // else re-fetches at that point.
    const unsubChatCancelFinalized = ws.on("chat:cancel_finalized", (p) => {
      const payload = p as ChatCancelFinalizedPayload;
      chatWsLogger.info("chat:cancel_finalized (global)", {
        task_id: payload.task_id,
        chat_session_id: payload.chat_session_id,
        outcome: payload.outcome,
      });
      applyChatCancelFinalizedToCache(qc, payload, authStore.getState().user?.id);
      if (payload.outcome === "stopped") {
        // A Stopped. assistant row just landed → session previews change.
        invalidateSessionLists();
      }
    });

    // A wakeup changed. When it started a turn (task_id), the turn's hidden
    // input row is new too, so the transcript and queue refetch.
    const unsubChatWakeupChanged = ws.on("chat:wakeup_changed", (p) => {
      const payload = p as ChatWakeupChangedPayload;
      chatWsLogger.info("chat:wakeup_changed (global)", payload);
      qc.invalidateQueries({ queryKey: chatKeys.wakeups(payload.chat_session_id) });
      const id = getCurrentWsId();
      if (id) qc.invalidateQueries({ queryKey: chatKeys.myWakeups(id) });
      if (payload.task_id) {
        qc.invalidateQueries({ queryKey: chatKeys.messages(payload.chat_session_id) });
        qc.invalidateQueries({ queryKey: chatKeys.messagesPage(payload.chat_session_id) });
        qc.invalidateQueries({ queryKey: chatKeys.pendingTask(payload.chat_session_id) });
        invalidatePendingAggregate();
        invalidateSessionLists();
      }
    });

    // A wakeup's row shows how its report turn is going (last_task_status),
    // so task lifecycle in a conversation with started wakeups refreshes it.
    const refreshWakeupTurns = (sessionId: string) => {
      const cached = qc.getQueryData<ChatWakeup[]>(chatKeys.wakeups(sessionId));
      if (cached?.some((w) => w.last_task_id)) {
        qc.invalidateQueries({ queryKey: chatKeys.wakeups(sessionId) });
      }
    };

    // Lifecycle events are invalidation hints. They intentionally omit queue
    // previews and message ids, so only the pending-task endpoint can author
    // the complete queue shape.
    const unsubTaskQueued = ws.on("task:queued", (p) => {
      const payload = p as TaskQueuedPayload;
      if (!payload.chat_session_id) return;
      qc.invalidateQueries({ queryKey: chatKeys.pendingTask(payload.chat_session_id) });
      invalidatePendingAggregate();
    });

    // task:dispatch fires when the daemon claims the queued task. The daemon
    // immediately follows with StartTask, so dispatched→running is sub-second.
    // We collapse that window by writing "running" directly — the pill jumps
    // from "Queued" straight to "Thinking", skipping a meaningless "Starting"
    // frame. Stage decision in TaskStatusPill maps "running" + empty
    // taskMessages → "Thinking · Ns".
    const unsubTaskDispatch = ws.on("task:dispatch", (p) => {
      const payload = p as TaskDispatchPayload;
      if (!payload.chat_session_id) return;
      qc.setQueryData<ChatPendingTask>(
        chatKeys.pendingTask(payload.chat_session_id),
        (old) => promotePendingChatTask(old, payload.task_id, "running"),
      );
      invalidateChatMessageQueries(qc, payload.chat_session_id);
      qc.invalidateQueries({ queryKey: chatKeys.pendingTask(payload.chat_session_id) });
      invalidatePendingAggregate();
    });

    // task:running fires when the daemon transitions a previously-parked task
    // (waiting_local_directory) back into the run phase. The dispatch→running
    // path is collapsed in the handler above, so this handler exists mainly to
    // clear a stale `waiting_local_directory` pill — without it, the pill
    // would stay parked even after the daemon resumed work.
    const unsubTaskRunning = ws.on("task:running", (p) => {
      const payload = p as TaskRunningPayload;
      if (!payload.chat_session_id) return;
      qc.setQueryData<ChatPendingTask>(
        chatKeys.pendingTask(payload.chat_session_id),
        (old) => promotePendingChatTask(old, payload.task_id, "running"),
      );
      invalidateChatMessageQueries(qc, payload.chat_session_id);
      qc.invalidateQueries({ queryKey: chatKeys.pendingTask(payload.chat_session_id) });
      refreshWakeupTurns(payload.chat_session_id);
      invalidatePendingAggregate();
    });

    // task:waiting_local_directory fires when the daemon dequeues a task but
    // can't acquire the local_directory path lock — another task on this
    // daemon is in the same directory. Write the status so TaskStatusPill
    // can render the "Waiting for local directory" stage instead of pinning
    // a stale "Starting / Thinking" frame.
    const unsubTaskWaitingLocalDir = ws.on(
      "task:waiting_local_directory",
      (p) => {
        const payload = p as TaskWaitingLocalDirectoryPayload;
        if (!payload.chat_session_id) return;
        qc.setQueryData<ChatPendingTask>(
          chatKeys.pendingTask(payload.chat_session_id),
          (old) =>
            promotePendingChatTask(
              old,
              payload.task_id,
              "waiting_local_directory",
              undefined,
              payload.wait_reason,
            ),
        );
        invalidateChatMessageQueries(qc, payload.chat_session_id);
        qc.invalidateQueries({ queryKey: chatKeys.pendingTask(payload.chat_session_id) });
        invalidatePendingAggregate();
      },
    );

    // task:cancelled reaches us when:
    //   1. handleStop already cleared the cache locally (this is a no-op confirm)
    //   2. another tab / admin / system cancels — this is the only path that
    //      drops the pending pill in those cases. Without it the pill spins
    //      forever in the second-tab scenario.
    // CancelTask also persists a best-effort assistant snapshot when the
    // stopped chat task had already streamed transcript rows, so refresh the
    // message page along with clearing pending.
    const unsubTaskCancelled = ws.on("task:cancelled", (p) => {
      const payload = p as TaskCancelledPayload;
      if (!payload.chat_session_id) return;
      chatWsLogger.info("task:cancelled (global, chat)", {
        task_id: payload.task_id,
        chat_session_id: payload.chat_session_id,
      });
      qc.setQueryData<ChatPendingTask>(
        chatKeys.pendingTask(payload.chat_session_id),
        (old) => removePendingChatTask(old, payload.task_id),
      );
      qc.invalidateQueries({ queryKey: chatKeys.pendingTask(payload.chat_session_id) });
      invalidateChatMessageQueries(qc, payload.chat_session_id);
      refreshWakeupTurns(payload.chat_session_id);
      invalidatePendingAggregate();
      invalidateSessionLists();
    });

    const unsubTaskOwnerCompleted = ws.on("task:owner_completed", (p) => {
      const payload = p as { task_id?: unknown; agent_id?: unknown; issue_id?: unknown };
      const wsId = getCurrentWsId();
      const taskId = typeof payload?.task_id === "string" && payload.task_id ? payload.task_id : null;
      const issueId = typeof payload?.issue_id === "string" && payload.issue_id ? payload.issue_id : null;
      const agentId = typeof payload?.agent_id === "string" && payload.agent_id ? payload.agent_id : null;
      if (!wsId || !taskId || !issueId) return;
      useStarPromptStore.getState().reportTaskCompleted({
        wsId,
        taskId,
        agentId: agentId ?? undefined,
        issueId,
      });
    });

    const unsubTaskCompleted = ws.on("task:completed", (p) => {
      const payload = p as TaskCompletedPayload;
      if (!payload.chat_session_id) return; // issue tasks handled elsewhere
      chatWsLogger.info("task:completed (global, chat)", {
        task_id: payload.task_id,
        chat_session_id: payload.chat_session_id,
      });
      const pendingKey = chatKeys.pendingTask(payload.chat_session_id);
      // chat:done normally clears this turn and refreshes its reply. If the
      // turn is still pending locally, recover the persisted outcome here.
      if (qc.getQueryData<ChatPendingTask>(pendingKey)?.task_id === payload.task_id) {
        invalidateChatMessageQueries(qc, payload.chat_session_id);
        invalidateSessionLists();
      }
      qc.setQueryData<ChatPendingTask>(pendingKey, (old) =>
        removePendingChatTask(old, payload.task_id),
      );
      qc.invalidateQueries({ queryKey: pendingKey });
      refreshWakeupTurns(payload.chat_session_id);
      invalidatePendingAggregate();
    });

    const unsubTaskFailed = ws.on("task:failed", (p) => {
      const payload = p as TaskFailedPayload;
      if (!payload.chat_session_id) return;
      chatWsLogger.warn("task:failed (global, chat)", {
        task_id: payload.task_id,
        chat_session_id: payload.chat_session_id,
      });
      // FailTask writes a failure chat_message (mirroring CompleteTask's
      // success message), so this path mirrors the task:completed handler:
      // clear the pending signal AND invalidate the messages list so the
      // failure bubble shows up without requiring a page refresh. Pre-#1823
      // this branch only flipped pending — the comment "No new message"
      // was true then, but FailTask now persists a row.
      qc.setQueryData<ChatPendingTask>(
        chatKeys.pendingTask(payload.chat_session_id),
        (old) => removePendingChatTask(old, payload.task_id),
      );
      invalidateChatMessageQueries(qc, payload.chat_session_id);
      qc.invalidateQueries({ queryKey: chatKeys.pendingTask(payload.chat_session_id) });
      refreshWakeupTurns(payload.chat_session_id);
      invalidatePendingAggregate();
      // FailTask persisted a failure chat_message, so the thread list's
      // last_message / unread_count / sort order changed too. Mirror the
      // chat:done (success) path and refresh the sessions list — otherwise the
      // left rail keeps a stale preview until the next full refetch.
      invalidateSessionLists();
    });

    const unsubChatSessionRead = ws.on("chat:session_read", (p) => {
      const source = getCurrentWsId();
      if (source) void qc.invalidateQueries({ queryKey: projectKeys.replies(source) });
      const payload = p as { chat_session_id: string };
      chatWsLogger.info("chat:session_read (global)", payload);
      invalidateSessionLists();
    });

    const unsubChatSessionsBatchRead = ws.on("chat:sessions_batch_read", (p) => {
      const payload = p as ChatSessionsBatchReadPayload;
      chatWsLogger.info("chat:sessions_batch_read (global)", payload);
      const id = getCurrentWsId();
      if (id) applyChatSessionsBatchReadToCache(qc, id, payload);
      invalidateSessionLists();
    });

    const unsubChatSessionCreated = ws.on("chat:session_created", (p) => {
      const payload = p as ChatSessionCreatedPayload;
      chatWsLogger.info("chat:session_created (global)", payload);
      if (payload.workspace_id !== getCurrentWsId()) return;
      // A bare invalidate joins a sessions-list request that is already in
      // flight. If that request started before this session was committed,
      // its stale response wins and staleTime: Infinity keeps the new row
      // hidden. Cancel first so the refetch starts after the commit.
      void refetchChatSessionsAfterCommit(qc, chatKeys.sessions(payload.workspace_id));
    });

    // chat:session_updated fires after the creator renames, pins, or archives
    // a session in any tab/device. Patch the cached row inline so the dropdown
    // and badges reflect the change without a full sessions-list refetch — see
    // applyChatSessionUpdatedToCache for why archive must also zero unread.
    const unsubChatSessionUpdated = ws.on("chat:session_updated", (p) => {
      const payload = p as ChatSessionUpdatedPayload;
      chatWsLogger.info("chat:session_updated (global)", payload);
      const id = getCurrentWsId();
      if (!id) return;
      applyChatSessionUpdatedToCache(qc, id, payload);
    });

    const unsubChatSessionsBatchUpdated = ws.on("chat:sessions_batch_updated", (p) => {
      const payload = p as ChatSessionsBatchUpdatedPayload;
      chatWsLogger.info("chat:sessions_batch_updated (global)", payload);
      const id = getCurrentWsId();
      if (!id) return;
      applyChatSessionsBatchUpdatedToCache(qc, id, payload);
      qc.invalidateQueries({ queryKey: chatKeys.sessions(id) });
      if (payload.status === "archived") {
        qc.invalidateQueries({ queryKey: chatKeys.myWakeups(id) });
      }
    });

    // chat:session_deleted fires after a hard delete. The originating tab has
    // already optimistically dropped the row via useDeleteChatSession; this
    // handler keeps OTHER tabs/devices in sync and also clears the active
    // session pointer so a deleted session doesn't keep the chat window
    // pointed at vanished messages.
    const unsubChatSessionDeleted = ws.on("chat:session_deleted", (p) => {
      const payload = p as { chat_session_id: string };
      chatWsLogger.info("chat:session_deleted (global)", payload);
      const id = getCurrentWsId();
      if (id) {
        const drop = (old?: { id: string }[]) =>
          old?.filter((s) => s.id !== payload.chat_session_id);
        qc.setQueryData(chatKeys.sessions(id), drop);
      }
      qc.removeQueries({ queryKey: chatKeys.messages(payload.chat_session_id) });
      qc.removeQueries({ queryKey: chatKeys.pendingTask(payload.chat_session_id) });
      invalidatePendingAggregate();

      const chatState = useChatStore.getState?.();
      if (chatState && chatState.activeSessionId === payload.chat_session_id) {
        chatState.setActiveSession(null);
      }
    });

    return () => {
      releaseSyncTarget();
      unsubAny();
      unsubChatWakeupChanged();
      for (const unsub of unsubProjectResourceEvents) unsub();
      unsubProjectAccessRevoked();
      unsubGitHubInstallationCreated();
      unsubRuntimeRateLimitsUpdated();
      unsubIssueUpdated();
      unsubIssueCreated();
      unsubIssueDeleted();
      unsubIssueAttachmentsChanged();
      unsubEnvironmentChanged();
      unsubWakeupChanged();
      for (const unsub of unsubPullRequestEvents) unsub();
      unsubIssueLabelsChanged();
      unsubIssueUnreadChanged();
      unsubIssueMetadataChanged();
      unsubIssuePropertiesChanged();
      unsubPropertyChanged.forEach((unsub) => unsub());
      unsubInboxNew();
      unsubInboxBatchArchived();
      docUnsubs.forEach(unsub => unsub());
      unsubCommentCreated();
      unsubCommentUpdated();
      unsubCommentDeleted();
      unsubCommentResolved();
      unsubCommentUnresolved();
      unsubActivityCreated();
      unsubReactionAdded();
      unsubReactionRemoved();
      unsubIssueReactionAdded();
      unsubIssueReactionRemoved();
      unsubSubscriberAdded();
      unsubSubscriberRemoved();
      unsubWsUpdated();
      unsubWsDeleted();
      unsubMemberRemoved();
      unsubMemberAdded();
      unsubInvitationCreated();
      unsubInvitationAccepted();
      unsubInvitationDeclined();
      unsubInvitationRevoked();
      unsubTaskMessage();
      unsubChatMessage();
      unsubChatDone();
      unsubChatReplyNotification();
      unsubChatQuickActions();
      unsubChatCancelFinalized();
      unsubTaskQueued();
      unsubTaskDispatch();
      unsubTaskRunning();
      unsubTaskWaitingLocalDir();
      unsubTaskCancelled();
      unsubTaskOwnerCompleted();
      unsubTaskCompleted();
      unsubTaskFailed();
      unsubChatSessionRead();
      unsubChatSessionsBatchRead();
      unsubChatSessionCreated();
      unsubChatSessionDeleted();
      unsubChatSessionUpdated();
      unsubChatSessionsBatchUpdated();
      if (taskMessageFlushTimer) clearTimeout(taskMessageFlushTimer);
      if (aggregateRefreshTimer) clearTimeout(aggregateRefreshTimer);
      timers.forEach(clearTimeout);
      timers.clear();
      usageWindows.forEach((pending) => clearTimeout(pending.timer));
      usageWindows.clear();
      unsubCoalescedRefreshFocus();
      discardCoalescedRefreshes(qc);
    };
  }, [client, qc, authStore, onToast]);

  // Reconnect -> refetch all data to recover missed events
  useEffect(() => {
    if (!client) return;

    const unsub = client.onReconnect(async () => {
      logger.info("reconnected, refetching all data");
      try {
        invalidateWorkspaceScopedQueries(qc);
      } catch (e) {
        logger.error("reconnect refetch failed", e);
      }
    });

    return unsub;
  }, [client, qc]);

  // New WSClient instance (workspace switch) -> invalidate workspace-scoped
  // queries to recover events missed while the previous instance was torn down.
  // Skips the initial assignment to avoid a redundant refetch on first mount.
  const wsInstanceRef = useRef<WSClient | null>(null);
  useEffect(() => {
    if (!client) return;
    if (wsInstanceRef.current === null) {
      // First non-null instance — store and skip invalidation.
      wsInstanceRef.current = client;
      return;
    }
    if (wsInstanceRef.current === client) return;
    wsInstanceRef.current = client;

    logger.info("new WSClient instance detected, invalidating workspace queries");
    invalidateWorkspaceScopedQueries(qc);
  }, [client, qc]);
}

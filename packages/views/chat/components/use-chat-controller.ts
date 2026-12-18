"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { toast } from "sonner";
import { useWorkspaceId } from "@multica/core/hooks";
import { useAuthStore } from "@multica/core/auth";
import { getCurrentWsId } from "@multica/core/platform";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import { projectListOptions } from "@multica/core/projects/queries";
import { quickActionListOptions } from "@multica/core/quick-actions";
import { canAssignAgent } from "../../issues/components/pickers/assignee-picker";
import { api, dispatchReasonCode } from "@multica/core/api";
import {
  isAgentRuntimeBound as hasAgentRuntime,
  useAgentPresenceDetail,
  useWorkspaceAgentAvailability,
} from "@multica/core/agents";
import { isSlashPickableSkill } from "@multica/core/agents/slash-skills";
import {
  chatSessionsOptions,
  chatMessagesPageOptions,
  pendingChatTaskOptions,
  chatKeys,
  isTaskMessageTaskId,
  sortChatSessions,
  usePendingChatTurnPolling,
} from "@multica/core/chat/queries";
import { issueKeys } from "@multica/core/issues/queries";
import { parseChatControlCommand } from "@multica/core/markdown";
import { upsertChatMessageToCaches } from "@multica/core/chat/message-cache";
import {
  useCreateChatSession,
  useMarkChatSessionRead,
  useSetChatSessionProject,
  useSetChatSessionArchived,
} from "@multica/core/chat/mutations";
import { useChatStore } from "@multica/core/chat";
import { refetchChatSessionsAfterCommit } from "@multica/core/chat/session-list";
import {
  enqueuePendingChatTask,
  hideQueuedChatMessages,
} from "@multica/core/chat/pending";
import { useChatDraftRestore } from "./use-chat-draft-restore";
import { useChatTaskActions } from "./use-chat-task-actions";
import { useChatProjectContextSupport } from "./use-chat-project-context-support";
import { createLogger } from "@multica/core/logger";
import type {
  Agent,
  Attachment,
  ChatMessage,
  ChatPendingTask,
  ChatSession,
} from "@multica/core/types";
import { useT } from "../../i18n";
import { useAppForeground } from "../../common/use-app-foreground";

const uiLogger = createLogger("chat.ui");
const apiLogger = createLogger("chat.api");

/**
 * After a send resolves: is the user still composing to the target they sent
 * from? Decides whether to scrub the composer and open the sent session, or
 * treat the send as fire-and-forget (the reply surfaces as unread instead).
 *
 * Within one workspace the session alone answers this. The new-chat
 * composer is ONE box per workspace (see DRAFT_NEW_SESSION), so moving the
 * agent picker re-points where the next send goes without moving the view or
 * the draft slot — that is not "navigating away" (MUL-4864). Counting it as
 * such would leave a completed send's text sitting in the composer, primed to
 * be sent a second time to the agent just picked.
 */
export function isStillOnComposeTarget(
  liveActiveSessionId: string | null,
  sentFromSessionId: string | null,
): boolean {
  return liveActiveSessionId === sentFromSessionId;
}

/**
 * Decide what a project-context change should do, given the open session.
 *
 *  - `awaitSession`: an active session id is set but its row has not loaded
 *    yet. Bail so a persisted selection resolving before its sessions query
 *    cannot misfile a project change into the new-chat draft.
 *  - `detachCurrent`: removing context from the open session — safe in place,
 *    it only changes what future turns receive.
 *  - `startFreshChat`: switching to a DIFFERENT project. A fresh chat is
 *    started so the old project's provider memory / reused workdir cannot
 *    bleed in. It must stay bound to the agent whose session we are leaving
 *    (`agentId`): clearing the active session otherwise drops selection back
 *    to the stored `selectedAgentId`, which can be a stale preference for a
 *    different agent, sending the lazily-created session to the wrong agent.
 *  - `setDraftProject`: no open session, so this only adjusts the new-chat
 *    draft's project.
 */
export type ProjectContextChange =
  | { kind: "awaitSession" }
  | { kind: "detachCurrent"; sessionId: string }
  | { kind: "startFreshChat"; agentId: string; projectId: string }
  | { kind: "setDraftProject"; projectId: string | null };

export type ChatArchiveAdvanceDirection = "next" | "prev";

export type ChatArchiveAdvanceResult =
  | { moved: false }
  | { moved: true; targetSessionId: string; direction: ChatArchiveAdvanceDirection }
  | { moved: true; targetSessionId: null; direction: null };

export function planProjectContextChange(input: {
  targetProjectId: string | null;
  activeSessionId: string | null;
  currentSession: { id: string; agent_id: string } | null;
}): ProjectContextChange {
  if (input.activeSessionId) {
    if (!input.currentSession) return { kind: "awaitSession" };
    if (input.targetProjectId === null) {
      return { kind: "detachCurrent", sessionId: input.currentSession.id };
    }
    return {
      kind: "startFreshChat",
      agentId: input.currentSession.agent_id,
      projectId: input.targetProjectId,
    };
  }
  return { kind: "setDraftProject", projectId: input.targetProjectId };
}

// True when a session has an in-flight pending task in the cache — the signal
// of a just-created (or actively-sending) session still awaiting server
// confirmation, before the sessions-list refetch includes it. `handleSend`
// seeds this task from the server response the instant the send is accepted, so
// it is populated before `setActiveSession` publishes the new session.
// Deliberately NOT "has cached messages": a session deleted elsewhere can still
// have real cached history, which must not exempt it from the stale-session
// self-heal.
export function hasInFlightPendingTask(
  qc: ReturnType<typeof useQueryClient>,
  sessionId: string,
): boolean {
  const pending = qc.getQueryData<ChatPendingTask>(chatKeys.pendingTask(sessionId));
  return Boolean(pending?.task_id);
}

export function seedAcceptedPendingTask(
  qc: ReturnType<typeof useQueryClient>,
  sessionId: string,
  task: {
    task_id: string;
    created_at: string;
    message_id: string;
    content: string;
    supports_queue?: boolean;
    queued?: boolean;
  },
) {
  qc.setQueryData<ChatPendingTask>(
    chatKeys.pendingTask(sessionId),
    (old) => {
      const next = enqueuePendingChatTask(old, {
        task_id: task.task_id,
        status: "queued",
        created_at: task.created_at,
        message_id: task.message_id,
        content: task.content,
      }, task.queued);
      if (task.supports_queue === true || old?.supports_queue === true) {
        next.supports_queue = true;
      }
      return next;
    },
  );
  qc.invalidateQueries({ queryKey: chatKeys.pendingTask(sessionId) });
}

const CHAT_VIRTUOSO_INITIAL_FIRST_ITEM_INDEX = 1_000_000;


/**
 * Layout-agnostic chat controller. Holds every piece of chat conversation
 * state and behavior — agent resolution, session lookup, the await-then-render
 * send/stop/cancel flow, message pagination, and auto-mark-read — so that
 * both surfaces render the same conversation logic:
 *
 *  - ChatWindow: the floating FAB overlay (adds resize / expand / minimize).
 *  - ChatPage:   the first-class Chat tab (two-pane thread list + conversation).
 *
 * The only thing the caller supplies is `isActive` — whether its surface is
 * currently on screen — which gates auto-mark-read so a background overlay
 * doesn't silently clear unread state the user hasn't actually seen.
 */
export function useChatController(opts?: { isActive?: boolean }) {
  const isActive = opts?.isActive ?? true;
  const { t } = useT("chat");
  const wsId = useWorkspaceId();
  const activeSessionId = useChatStore((s) => s.activeSessionId);
  const selectedAgentId = useChatStore((s) => s.selectedAgentId);
  const selectedProjectId = useChatStore((s) => s.selectedProjectId);
  const setActiveSession = useChatStore((s) => s.setActiveSession);
  const setSelectedAgentId = useChatStore((s) => s.setSelectedAgentId);
  const setSelectedProjectId = useChatStore((s) => s.setSelectedProjectId);
  const user = useAuthStore((s) => s.user);
  const { data: agents = [], isSuccess: agentsLoaded } = useQuery(
    agentListOptions(wsId),
  );
  const { data: members = [], isSuccess: membersLoaded } = useQuery(
    memberListOptions(wsId),
  );
  const { data: sessions = [], isSuccess: sessionsLoaded } = useQuery(
    chatSessionsOptions(wsId),
  );
  const { data: projects = [], isSuccess: projectsLoaded } = useQuery(
    projectListOptions(wsId),
  );
  const isGuest = members.some((m) => m.user_id === user?.id && m.role === "guest");
  const { data: rawQuickActions } = useQuery({
    ...quickActionListOptions(wsId),
    enabled: !!wsId && isActive && !isGuest,
  });
  const quickActions = useMemo(
    () => (Array.isArray(rawQuickActions) ? rawQuickActions.filter((a) => a.status === "active") : []),
    [rawQuickActions],
  );
  const {
    data: rawMessagePages,
    isLoading: messagesLoading,
    fetchNextPage: fetchOlderMessages,
    hasNextPage: hasOlderMessages,
    isFetchingNextPage: isFetchingOlderMessages,
  } = useInfiniteQuery({
    ...chatMessagesPageOptions(activeSessionId ?? ""),
    // The floating window stays mounted while closed; it must not load a
    // persisted session's transcript nobody is looking at.
    enabled: !!activeSessionId && isActive,
  });

  const messagePages = activeSessionId ? rawMessagePages?.pages ?? [] : [];
  const allMessages = [...messagePages].reverse().flatMap((page) => page.messages);

  const { data: pendingTask, isLoading: pendingTaskLoading } = useQuery(
    pendingChatTaskOptions(activeSessionId ?? ""),
  );
  const showSkeleton =
    !!activeSessionId && (messagesLoading || pendingTaskLoading);
  const messages = hideQueuedChatMessages(allMessages, pendingTask);
  const olderMessageCount = messagePages
    .slice(1)
    .reduce((sum, page) => sum + page.messages.length, 0);
  const firstItemIndex =
    messages.length > 0
      ? CHAT_VIRTUOSO_INITIAL_FIRST_ITEM_INDEX - olderMessageCount
      : 0;
  const pendingTaskId = pendingTask?.task_id ?? null;
  usePendingChatTurnPolling(wsId, activeSessionId ?? "", isActive ? pendingTaskId : null);
  // A Stop pressed while a send still waits for its server task id. The intent
  // belongs to that one send: it acts on it once accepted, and a send that
  // fails or is replaced simply drops it, so it can never cancel a later send.
  const sendAwaitingTaskRef = useRef<{ stopRequested: boolean } | null>(null);
  // Durable deferred-cancellation draft restores (#5219). The whole lifecycle —
  // fetch, offer, skip-and-re-offer, apply, consume, reconcile — lives in this
  // hook, shared with the floating chat window.
  //
  // Gated on isActive AND app foreground: a backgrounded browser tab still renders
  // this controller, and it must not fetch/apply/consume a restore the user is
  // waiting on in a foreground surface. It recovers on its next fetch once the
  // surface is on screen and the app is refocused. (appForeground also gates auto
  // mark-read below.)
  const appForeground = useAppForeground();
  const { restoreDraftRequest, enqueueLocalRestore, handleRestoreDraftApplied } =
    useChatDraftRestore(activeSessionId, isActive && appForeground);
  const {
    cancelChatTask,
    handleEditQueuedTask,
    handleRemoveQueuedTask,
    handleClearQueuedTasks,
    handleSendQueuedTaskNow,
  } = useChatTaskActions(activeSessionId, enqueueLocalRestore);
  // Nonce handed to ChatInput to pull focus into the compose box when a new
  // chat starts (new chat, agent switch, project change, conversation
  // starter), so selecting an existing chat or a deep link never steals focus.
  const [focusInputRequest, setFocusInputRequest] = useState(0);
  const requestInputFocus = useCallback(
    () => setFocusInputRequest((n) => n + 1),
    [],
  );
  const [conversationStarterRequest, setConversationStarterRequest] = useState<{
    id: number;
    content: string;
  } | null>(null);
  const nextConversationStarterRequestIdRef = useRef(0);
  const sendConversationStarter = useCallback(
    (prompt: string) => {
      setConversationStarterRequest({
        id: ++nextConversationStarterRequestIdRef.current,
        content: prompt,
      });
      requestInputFocus();
    },
    [requestInputFocus],
  );
  const handleConversationStarterApplied = useCallback(
    () => setConversationStarterRequest(null),
    [],
  );
  // A follow-up suggestion the user wants to reword before sending. ChatInput
  // puts it into the draft and focuses the caret after it.
  const [draftInsertRequest, setDraftInsertRequest] = useState<{
    id: number;
    content: string;
  } | null>(null);
  const nextDraftInsertRequestIdRef = useRef(0);
  const insertIntoDraft = useCallback((content: string) => {
    setDraftInsertRequest({ id: ++nextDraftInsertRequestIdRef.current, content });
  }, []);
  const handleDraftInsertApplied = useCallback(() => setDraftInsertRequest(null), []);

  const currentSession = activeSessionId
    ? sessions.find((s) => s.id === activeSessionId)
    : null;
  const isSessionArchived = currentSession?.status === "archived";
  const candidateProjectId = currentSession
    ? currentSession.project_id ?? null
    : selectedProjectId;
  const activeProjectId = candidateProjectId &&
    (!projectsLoaded || projects.some((project) => project.id === candidateProjectId))
    ? candidateProjectId
    : null;

  // A project may be deleted on another client while this workspace's next
  // chat preference is still persisted locally. Normalize it as soon as the
  // authoritative project list settles so a future send cannot carry a stale
  // selection. An outgoing route can retain its queries after the shared
  // store has rehydrated another workspace; only clean up our own namespace.
  useEffect(() => {
    if (getCurrentWsId() !== wsId) return;
    if (!projectsLoaded || !selectedProjectId) return;
    if (projects.some((project) => project.id === selectedProjectId)) return;
    setSelectedProjectId(null);
  }, [wsId, projectsLoaded, projects, selectedProjectId, setSelectedProjectId]);

  const qc = useQueryClient();
  const createSession = useCreateChatSession();
  const markRead = useMarkChatSessionRead();
  const setSessionProject = useSetChatSessionProject();
  const setArchived = useSetChatSessionArchived();

  const currentMember = members.find((m) => m.user_id === user?.id);
  const memberRole = currentMember?.role;
  const availableAgents = agents.filter(
    (a) => !a.archived_at && canAssignAgent(a, user?.id, memberRole),
  );
  // `availableAgents` is only trustworthy once BOTH queries above succeeded:
  // the permission filter reads the member role, so agents-without-members
  // misreports a public_to agent as unavailable. Consumers that must tell
  // "still loading" apart from "settled and not available" (the `?agent=`
  // deep link) gate on this instead of sniffing list emptiness. Query errors
  // deliberately keep this false — a failed fetch is not a permission verdict.
  const agentsSettled = agentsLoaded && membersLoaded;

  // The agent bound to the OPEN session, resolved from the full agent list
  // (archived included, since agentListOptions passes include_archived). An
  // archived agent is filtered out of `availableAgents`, so resolving the
  // active agent only from that list would make an archived-agent session
  // silently render some *other* available agent — wrong avatar/name/presence
  // in the header, and a send that targets the wrong agent. Binding to the
  // session's real agent keeps the conversation honest; the archived state
  // then makes it read-only (see isAgentArchived).
  const sessionAgent = currentSession
    ? agents.find((a) => a.id === currentSession.agent_id) ?? null
    : null;
  const isAgentArchived = !!sessionAgent?.archived_at;

  // Resolve selected agent: open session's agent → stored preference → first
  // available. New chats have no session, so they fall through to the picker.
  const activeAgent =
    sessionAgent ??
    availableAgents.find((a) => a.id === selectedAgentId) ??
    availableAgents[0] ??
    null;
  const isAgentRuntimeBound = !!activeAgent && hasAgentRuntime(activeAgent);

  // A session outlives the permission that created it. The agent can be flipped
  // to personal, change owner, or drop this member from its allow-list, and the
  // server then refuses every send with `invocation_not_allowed` while still
  // serving the transcript (MUL-4525 — read uses the view gate, send re-runs the
  // invoke gate). Judge the SESSION's agent, not just the picker list, so the
  // composer goes read-only up front instead of after the user types
  // (MUL-6380). Same rule the server enforces, via the shared predicate.
  const isAgentAccessRevoked =
    !!activeAgent && !canAssignAgent(activeAgent, user?.id, memberRole);

  // Skills the `/` picker lists. An open chat only offers its own agent's: while
  // the session row or agent list is still loading, or once that agent is
  // archived or no longer invocable, the picker stays empty rather than falling
  // back to the stored preference like `activeAgent` does. A new chat offers
  // the skills of the agent its first send goes to.
  const slashSkillAgent = activeSessionId
    ? sessionAgent &&
      !sessionAgent.archived_at &&
      canAssignAgent(sessionAgent, user?.id, memberRole)
      ? sessionAgent
      : null
    : activeAgent;
  const slashSkills = (slashSkillAgent?.skills ?? []).filter(isSlashPickableSkill);

  const agentAvailability = useWorkspaceAgentAvailability();
  const noAgent = agentAvailability === "none";

  const projectContextSupport = useChatProjectContextSupport(wsId, activeAgent);

  const presenceDetail = useAgentPresenceDetail(wsId, activeAgent?.id);
  const availability =
    presenceDetail === "loading" ? undefined : presenceDetail.availability;

  // Auto mark-as-read whenever the user is actively looking at a session with
  // unread state. `isActive` lets the caller say "my surface is on screen":
  // the floating overlay passes `isOpen`, the tab passes `true`. `appForeground`
  // additionally requires the window to be visible and focused: a reply landing
  // while the app is backgrounded must stay unread so the sidebar badges it
  // (MUL-4485); it clears the moment the user returns and this effect re-runs.
  //
  // The read is deferred by a tick and cancelled on cleanup, so a session that
  // is only *momentarily* active never gets marked read. This is the fix for
  // MUL-4360's mount race: `activeSessionId` is persisted, so on a bare `/chat`
  // navigation the page restores the last session for one frame before its
  // URL→store effect (which runs AFTER this hook's effects, since the hook is
  // called first) clears it back to null. Without the defer, that restored-but-
  // never-opened session was marked read in that gap — its badge vanished
  // though the user never opened it (right pane still shows "select a chat").
  // Deferring lets the subsequent activeSessionId change cancel the pending
  // read via cleanup; the store re-check is a belt-and-suspenders guard. Only a
  // session that stays active past the tick — a real select, deep link, or
  // refresh — is read.
  const currentHasUnread =
    sessions.find((s) => s.id === activeSessionId)?.has_unread ?? false;
  useEffect(() => {
    if (!isActive || !appForeground || !activeSessionId) return;
    if (!currentHasUnread) return;
    const sessionId = activeSessionId;
    const timer = setTimeout(() => {
      if (useChatStore.getState().activeSessionId !== sessionId) return;
      uiLogger.info("auto markRead", { sessionId });
      markRead.mutate(sessionId);
    }, 0);
    return () => clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- markRead ref stable
  }, [isActive, appForeground, activeSessionId, currentHasUnread]);

  const sessionPromiseRef = useRef<{ wsId: string; promise: Promise<string> } | null>(null);
  const ensureSession = useCallback(
    async (): Promise<string | null> => {
      // Trust the current session id only when it's real: present in the
      // loaded list, or a just-created one still awaiting the list refetch
      // (has an optimistic write). A dangling id (deleted / no access) must not
      // be treated as an existing session — fall through and create a fresh one
      // so the message lands somewhere instead of POSTing into a 404.
      if (
        activeSessionId &&
        (!sessionsLoaded ||
          sessions.some((s) => s.id === activeSessionId) ||
          hasInFlightPendingTask(qc, activeSessionId))
      ) {
        return activeSessionId;
      }
      if (!activeAgent) return null;
      if (sessionPromiseRef.current?.wsId === wsId) return sessionPromiseRef.current.promise;

      // Untitled on purpose: the server derives the title from the first
      // message it accepts, the same rule for every client and channel.
      const promise = createSession.mutateAsync({
        workspaceId: wsId,
        agent_id: activeAgent.id,
        project_id: activeProjectId,
      }).then((session) => session.id);
      sessionPromiseRef.current = { wsId, promise };
      try {
        return await promise;
      } finally {
        // A retained controller may already be creating a different session.
        if (sessionPromiseRef.current?.promise === promise) sessionPromiseRef.current = null;
      }
    },
    [
      wsId,
      activeSessionId,
      activeAgent,
      activeProjectId,
      createSession,
      sessions,
      sessionsLoaded,
      qc,
    ],
  );

  // Self-heal a dangling `activeSessionId`. Once the sessions list has loaded
  // and it isn't in the list — with no in-flight optimistic write exempting a
  // just-created session — the id was deleted, lost access, or never existed
  // (a stale `?session=` deep link, or a persisted floating-window selection).
  // Clearing it stops BOTH surfaces (the tab and the floating window) from
  // rendering an editable empty chat whose send would POST into a nonexistent
  // session. Lives in the shared controller so every surface self-heals.
  useEffect(() => {
    if (getCurrentWsId() !== wsId) return;
    if (!activeSessionId || !sessionsLoaded) return;
    if (sessions.some((s) => s.id === activeSessionId)) return;
    if (hasInFlightPendingTask(qc, activeSessionId)) return;
    uiLogger.info("clearing dangling activeSessionId", { sessionId: activeSessionId });
    setActiveSession(null);
  }, [wsId, activeSessionId, sessionsLoaded, sessions, qc, setActiveSession]);

  // Inline notice for non-persisted chat slash commands (/help, /issue usage).
  const [commandNotice, setCommandNotice] = useState<{ command: string; output: string } | null>(null);
  const dismissCommandNotice = useCallback(() => setCommandNotice(null), []);
  useEffect(() => {
    setCommandNotice(null);
  }, [activeSessionId, wsId]);

  // Upload transport moved into the coordinated-upload engine inside ChatInput
  // (MUL-5181 L2); surfaces only forward whether the affordance exists.
  const uploadEnabled = !!activeAgent;

  const handleSend = useCallback(
    async (
      content: string,
      attachmentIds?: string[],
      commitInput?: (options?: { extraDraftKeys?: string[]; clearEditor?: boolean }) => void,
      draftAttachments: Attachment[] = [],
      options?: { queue?: boolean },
    ): Promise<boolean> => {
      if (getCurrentWsId() !== wsId) return false;
      if (!activeAgent) {
        apiLogger.warn("sendChatMessage skipped: no active agent");
        return false;
      }
      // Read-only conversation: the agent is retired and can no longer pick up
      // work, so refuse to enqueue a task that would sit orphaned forever. The
      // input is disabled in this state; this is the belt-and-braces guard.
      if (isAgentArchived) {
        apiLogger.warn("sendChatMessage skipped: agent is archived", {
          sessionId: activeSessionId,
          agentId: activeAgent.id,
        });
        return false;
      }
      // Invoke permission was revoked while this session was open. The server
      // would refuse with a 403 before persisting anything; not attempting the
      // send keeps the draft and avoids a pointless roundtrip. The input is
      // disabled in this state — this is the belt-and-braces guard.
      if (isAgentAccessRevoked) {
        apiLogger.warn("sendChatMessage skipped: invoke permission revoked", {
          sessionId: activeSessionId,
          agentId: activeAgent.id,
        });
        return false;
      }
      if (pendingTaskId && pendingTask?.supports_queue !== true) {
        apiLogger.warn("sendChatMessage skipped: server does not support follow-up queues", {
          sessionId: activeSessionId,
        });
        return false;
      }
      const finalContent = content;
      const parsedCommand = parseChatControlCommand(finalContent);
      const commandSkipsRuntimeCheck =
        parsedCommand !== null &&
        (parsedCommand.kind === "help" ||
          parsedCommand.kind === "issue" ||
          (parsedCommand.kind === "clear" && parsedCommand.args === "") ||
          (parsedCommand.kind === "new" && parsedCommand.args === ""));

      if (!isAgentRuntimeBound && !commandSkipsRuntimeCheck) {
        toast.error(t(($) => $.input.runtime_required_toast));
        return false;
      }

      const isNewSession = !activeSessionId;

      apiLogger.info("sendChatMessage.start", {
        sessionId: activeSessionId,
        isNewSession,
        agentId: activeAgent.id,
        contentLength: finalContent.length,
        attachmentCount: attachmentIds?.length ?? 0,
      });

      const sendAttempt = { stopRequested: false };
      sendAwaitingTaskRef.current = sendAttempt;

      let sessionId: string | null = null;
      try {
        sessionId = await ensureSession();
      } catch (err) {
        apiLogger.error("sendChatMessage.ensureSession.error", err);
        // A revoked invoke permission blocks session create with a structured
        // 403 (MUL-4525) — name the cause instead of a generic failure.
        const reason = dispatchReasonCode(err);
        toast.error(
          reason === "invocation_not_allowed"
            ? t(($) => $.input.send_blocked_toast)
            : reason === "agent_runtime_required"
              ? t(($) => $.input.runtime_required_toast)
              : reason === "runtime_access_denied"
                ? t(($) => $.input.runtime_access_denied_toast)
                : t(($) => $.input.send_failed_toast),
        );
        return false;
      }
      if (!sessionId) {
        apiLogger.warn("sendChatMessage aborted: ensureSession returned null");
        return false;
      }

      // Await-then-render: the composer keeps the user's text and attachments
      // in place (editor locked, button spinning via `submitting`) until the
      // server accepts the send. Nothing is written into the caches, and the
      // draft is never cleared, before the roundtrip settles — a slow send never
      // reads as "posted but the box is still full", and a rejected one keeps
      // the draft for retry (ChatInput never cleared it).
      //
      // The request is bound to this controller's workspace, like the session
      // create in ensureSession: switching workspaces mid-send must not
      // redirect it to the newly active one.
      let result;
      try {
        result = await api.sendChatMessage(sessionId, finalContent, attachmentIds, {
          queue: options?.queue,
          workspace: { workspaceId: wsId },
        });
      } catch (err) {
        apiLogger.error("sendChatMessage.error", { sessionId, err });
        // Invoke permission can be revoked mid-session; the send is refused with
        // a structured 403 before anything persists (MUL-4525). Surface the
        // specific cause so the user knows it is a permission change, not a
        // transient failure they should retry.
        const reason = dispatchReasonCode(err);
        toast.error(
          reason === "invocation_not_allowed"
            ? t(($) => $.input.send_blocked_toast)
            : reason === "agent_runtime_required"
              ? t(($) => $.input.runtime_required_toast)
              : reason === "runtime_access_denied"
                ? t(($) => $.input.runtime_access_denied_toast)
                : t(($) => $.input.send_failed_toast),
        );
        return false;
      }
      apiLogger.info("sendChatMessage.success", {
        sessionId,
        messageId: result.message_id,
        taskId: result.task_id,
        command: result.command,
      });

      const stillInSourceWorkspace = getCurrentWsId() === wsId;

      // Handle direct-chat slash control commands (/help, /clear, /new, /issue)
      // whose server response differs from an ordinary user-message turn.
      if (result.command === "help" || result.command === "issue_usage") {
        if (stillInSourceWorkspace) {
          setCommandNotice({
            command: result.command,
            output: result.command_output ?? "",
          });
          const live = useChatStore.getState();
          const stillOnSourceSession = isStillOnComposeTarget(live.activeSessionId, activeSessionId);
          if (stillOnSourceSession) {
            setActiveSession(sessionId);
          }
          commitInput?.({ extraDraftKeys: [sessionId], clearEditor: stillOnSourceSession });
        }
        return true;
      }

      if (stillInSourceWorkspace) {
        setCommandNotice(null);
      }

      if (result.command === "clear" && !result.task_id) {
        if (result.message_id) {
          upsertChatMessageToCaches(
            qc,
            sessionId,
            {
              id: result.message_id,
              chat_session_id: sessionId,
              role: "assistant",
              content: "",
              task_id: null,
              message_kind: "context_reset",
              created_at: result.message_created_at ?? new Date().toISOString(),
            },
            { seedIfMissing: true },
          );
        }
        // A manual `/clear` invalidates steering into any task that was
        // already running before the reset divider.
        qc.setQueryData<ChatPendingTask>(chatKeys.pendingTask(sessionId), (old) =>
          old?.task_id ? { ...old, can_supplement: false } : old,
        );
        void qc.invalidateQueries({ queryKey: chatKeys.pendingTask(sessionId) });
        if (stillInSourceWorkspace) {
          const live = useChatStore.getState();
          const stillOnSourceSession = isStillOnComposeTarget(live.activeSessionId, activeSessionId);
          if (stillOnSourceSession) {
            setActiveSession(sessionId);
          }
          commitInput?.({ extraDraftKeys: [sessionId], clearEditor: stillOnSourceSession });
        }
        return true;
      }

      if (result.command === "new" && result.new_session_id) {
        const nextSessionId = result.new_session_id;
        const openingContent = parsedCommand?.kind === "new" ? parsedCommand.args : "";
        // Seed the newly created session into the sessions cache SYNCHRONOUSLY
        // before calling setActiveSession(nextSessionId). Bare `/new` has no
        // pending task, so without an immediate cache entry the dangling-session
        // self-heal effect would see nextSessionId missing from `sessions` and
        // wipe activeSessionId back to null before the async refetch finishes.
        const nowIso = result.message_created_at || result.created_at || new Date().toISOString();
        const seededSession: ChatSession = result.new_session ?? {
          id: nextSessionId,
          workspace_id: wsId,
          agent_id: currentSession?.agent_id ?? activeAgent?.id ?? "",
          creator_id: currentSession?.creator_id ?? "",
          project_id: null,
          title: "",
          status: "active",
          has_unread: false,
          unread_count: 0,
          last_message: null,
          pinned: false,
          created_at: nowIso,
          updated_at: nowIso,
        };
        qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), (old) => {
          const list = old ?? [];
          if (list.some((s) => s.id === nextSessionId)) return list;
          return [seededSession, ...list];
        });
        if (result.task_id && result.message_id && openingContent) {
          upsertChatMessageToCaches(
            qc,
            nextSessionId,
            {
              id: result.message_id,
              chat_session_id: nextSessionId,
              role: "user",
              content: openingContent,
              task_id: result.message_task_id ?? result.task_id,
              created_at: result.message_created_at ?? result.created_at,
              attachments: draftAttachments,
            },
            { seedIfMissing: true },
          );
          seedAcceptedPendingTask(qc, nextSessionId, {
            task_id: result.task_id,
            created_at: result.created_at,
            message_id: result.message_id,
            content: openingContent,
            supports_queue: result.supports_queue,
            queued: result.queued,
          });
        }
        void refetchChatSessionsAfterCommit(qc, chatKeys.sessions(wsId));
        if (stillInSourceWorkspace) {
          const live = useChatStore.getState();
          const stillOnSourceSession = isStillOnComposeTarget(live.activeSessionId, activeSessionId);
          if (stillOnSourceSession) {
            setActiveSession(nextSessionId);
          }
          commitInput?.({
            extraDraftKeys: [sessionId, nextSessionId],
            clearEditor: stillOnSourceSession,
          });
        }
        return true;
      }

      if (result.command === "issue" && result.created_issue_id) {
        if (result.message_id && result.command_output) {
          upsertChatMessageToCaches(
            qc,
            sessionId,
            {
              id: result.message_id,
              chat_session_id: sessionId,
              role: "assistant",
              content: result.command_output,
              task_id: null,
              message_kind: "command_result",
              created_at: result.message_created_at ?? new Date().toISOString(),
            },
            { seedIfMissing: true },
          );
        }
        void qc.invalidateQueries({ queryKey: issueKeys.all(wsId) });
        if (stillInSourceWorkspace) {
          const live = useChatStore.getState();
          const stillOnSourceSession = isStillOnComposeTarget(live.activeSessionId, activeSessionId);
          if (stillOnSourceSession) {
            setActiveSession(sessionId);
          }
          commitInput?.({ extraDraftKeys: [sessionId], clearEditor: stillOnSourceSession });
        }
        return true;
      }

      // For `/clear <message>`, the server strips `/clear ` when persisting the
      // user message and inserts a `context_reset` divider immediately before it.
      const displayContent =
        result.command === "clear" && parsedCommand?.kind === "clear" && parsedCommand.args
          ? parsedCommand.args
          : finalContent;

      // Render the accepted message from the server response. Prime the message
      // caches BEFORE publishing the session so the first useQuery read after
      // activeSessionId flips hits data synchronously (no new-chat skeleton
      // flash), and seed the pending task with the server's real id and
      // created_at so the StatusPill mounts anchored to the true clock and the
      // stale-session self-heal exempts this just-created session until the
      // sessions-list refetch includes it.
      const sent: ChatMessage = {
        id: result.message_id,
        chat_session_id: sessionId,
        role: "user",
        content: displayContent,
        task_id: result.message_task_id ?? result.task_id,
        created_at: result.message_created_at ?? result.created_at,
        attachments: draftAttachments,
      };
      // Single door into the message caches (MUL-5711): idempotent by id, so
      // this row and the chat:message echo of the same send converge in either
      // arrival order, and this richer row (it carries the draft attachments)
      // is never downgraded by the echo, which has no attachments field.
      upsertChatMessageToCaches(qc, sessionId, sent, { seedIfMissing: true });
      if (result.command === "clear") {
        // Reconcile the context_reset divider that precedes this fresh message,
        // and immediately disable steering into any pre-clear running task.
        qc.setQueryData<ChatPendingTask>(chatKeys.pendingTask(sessionId), (old) =>
          old?.task_id ? { ...old, can_supplement: false } : old,
        );
        void qc.invalidateQueries({ queryKey: chatKeys.pendingTask(sessionId) });
        void qc.invalidateQueries({ queryKey: chatKeys.messages(sessionId) });
        void qc.invalidateQueries({ queryKey: chatKeys.messagesPage(sessionId) });
      }
      if (result.steered !== true) {
        seedAcceptedPendingTask(qc, sessionId, {
          task_id: result.task_id,
          created_at: result.created_at,
          message_id: result.message_id,
          content: displayContent,
          supports_queue: result.supports_queue,
          queued: result.queued,
        });
      }
      // This send just committed the new session's server-derived title.
      if (sessionId !== activeSessionId) {
        void refetchChatSessionsAfterCommit(qc, chatKeys.sessions(wsId));
      }
      // Both workspaces can have a null session for a new chat. Only the
      // source workspace can publish the session or consume its draft.
      if (stillInSourceWorkspace) {
        const live = useChatStore.getState();
        const stillOnSourceSession = isStillOnComposeTarget(live.activeSessionId, activeSessionId);
        if (stillOnSourceSession) {
          setActiveSession(sessionId);
        }
        commitInput?.({ extraDraftKeys: [sessionId], clearEditor: stillOnSourceSession });
      }

      // A Stop pressed before the task id existed still applies after a
      // workspace switch. The source draft was never consumed in that case, so
      // nothing needs restoring into the composer now showing another
      // workspace.
      if (sendAttempt.stopRequested) {
        await cancelChatTask(result.task_id, sessionId, {
          restoreDraftToInput: stillInSourceWorkspace,
          source: "deferred-send",
        });
        return false;
      }
      if (attachmentIds && attachmentIds.length > 0 && result.attachment_ids) {
        const boundIds = new Set(result.attachment_ids);
        const missing = attachmentIds.filter((id) => !boundIds.has(id));
        if (missing.length > 0) {
          apiLogger.warn("sendChatMessage.attachments missing after send", {
            sessionId,
            messageId: result.message_id,
            missing,
          });
          toast.error(t(($) => $.input.attachment_bind_failed_toast));
        }
      }
      qc.invalidateQueries({ queryKey: chatKeys.messages(sessionId) });
      qc.invalidateQueries({ queryKey: chatKeys.messagesPage(sessionId) });
      return true;
    },
    [
      wsId,
      activeSessionId,
      activeAgent,
      isAgentArchived,
      isAgentAccessRevoked,
      pendingTask,
      pendingTaskId,
      isAgentRuntimeBound,
      ensureSession,
      cancelChatTask,
      qc,
      setActiveSession,
      t,
    ],
  );

  const handleStop = useCallback(() => {
    if (!pendingTaskId || !activeSessionId) {
      apiLogger.debug("cancelTask skipped: no pending task");
      return;
    }
    if (!isTaskMessageTaskId(pendingTaskId)) {
      if (sendAwaitingTaskRef.current) sendAwaitingTaskRef.current.stopRequested = true;
      apiLogger.info("cancelTask.deferred until server task id", {
        taskId: pendingTaskId,
        sessionId: activeSessionId,
      });
      return;
    }
    void cancelChatTask(pendingTaskId, activeSessionId, {
      restoreDraftToInput: true,
      source: "active-input",
    });
  }, [pendingTaskId, activeSessionId, cancelChatTask]);

  const handleNewChat = useCallback(() => {
    uiLogger.info("newChat", {
      previousSessionId: activeSessionId,
      previousPendingTask: pendingTaskId,
    });
    // A fresh chat has no project unless the user explicitly chooses one.
    // The open session's project is server-owned history, not a default for
    // the next session.
    setSelectedProjectId(null);
    setActiveSession(null);
    requestInputFocus();
  }, [
    activeSessionId,
    pendingTaskId,
    setSelectedProjectId,
    setActiveSession,
    requestInputFocus,
  ]);

  // Start a fresh chat bound to a chosen agent. Unlike handleSelectAgent this
  // does not no-op when the agent is unchanged — "new chat" always clears the
  // active session so the user lands on an empty compose for that agent. The
  // session row is created lazily on the first send (see ensureSession).
  const handleStartNewChat = useCallback(
    (agent: Agent) => {
      uiLogger.info("startNewChat", {
        agentId: agent.id,
        previousSessionId: activeSessionId,
      });
      setSelectedAgentId(agent.id);
      setSelectedProjectId(null);
      setActiveSession(null);
      requestInputFocus();
    },
    [
      activeSessionId,
      setSelectedAgentId,
      setSelectedProjectId,
      setActiveSession,
      requestInputFocus,
    ],
  );

  // Switch the composer to another agent (the floating window's agent picker).
  const handleSelectAgent = useCallback(
    (agent: Agent) => {
      // No-op when clicking the already-active agent — don't clobber the
      // current session just because the user closed the menu this way.
      // Compare against activeAgent (what the UI shows), not selectedAgentId
      // (which may be null / point to an archived agent on first load).
      if (activeAgent && agent.id === activeAgent.id) return;
      uiLogger.info("selectAgent", {
        from: selectedAgentId,
        to: agent.id,
        previousSessionId: activeSessionId,
      });
      setSelectedAgentId(agent.id);
      // Preserve an explicitly chosen project while composing an unsent chat,
      // but never inherit project context from the historical session being
      // left behind.
      setSelectedProjectId(currentSession ? null : activeProjectId);
      setActiveSession(null);
      requestInputFocus();
    },
    [
      activeAgent,
      selectedAgentId,
      activeSessionId,
      activeProjectId,
      currentSession,
      setSelectedAgentId,
      setSelectedProjectId,
      setActiveSession,
      requestInputFocus,
    ],
  );

  const handleSelectSession = useCallback(
    (session: { id: string; agent_id: string; project_id?: string | null }) => {
      // Sessions are bound 1:1 to an agent — picking a session from a
      // different agent implicitly switches the agent too.
      if (activeAgent && session.agent_id !== activeAgent.id) {
        uiLogger.info("selectSession (cross-agent)", {
          from: activeAgent.id,
          toAgent: session.agent_id,
          toSession: session.id,
        });
        setSelectedAgentId(session.agent_id);
      }
      setActiveSession(session.id);
    },
    [activeAgent, setSelectedAgentId, setActiveSession],
  );

  const handleProjectChange = useCallback(
    (projectId: string | null) => {
      if (projectId === activeProjectId) return;
      uiLogger.info("selectProjectContext", {
        from: activeProjectId,
        to: projectId,
        previousSessionId: activeSessionId,
      });
      const plan = planProjectContextChange({
        targetProjectId: projectId,
        activeSessionId,
        currentSession: currentSession ?? null,
      });
      switch (plan.kind) {
        case "awaitSession":
          return;
        case "detachCurrent":
          setSessionProject.mutate({ sessionId: plan.sessionId, projectId: null });
          break;
        case "startFreshChat":
          setSelectedAgentId(plan.agentId);
          setSelectedProjectId(plan.projectId);
          setActiveSession(null);
          break;
        case "setDraftProject":
          setSelectedProjectId(plan.projectId);
          break;
      }
      requestInputFocus();
    }, [
      activeProjectId,
      activeSessionId,
      currentSession,
      setSessionProject,
      setSelectedAgentId,
      setSelectedProjectId,
      setActiveSession,
      requestInputFocus,
    ],
  );

  // Archiving the chat currently in view would otherwise strand the
  // conversation pane on a now read-only, "dangling" session. Mirror the Inbox
  // list: advance selection to the next chat in the (sorted, non-archived)
  // history, fall back to the previous one, and clear only when nothing is
  // left. Routing the non-null advance through handleSelectSession keeps
  // selectedAgentId in sync, so a follow-up "new chat" still defaults to the
  // right agent even when the next chat belongs to a different agent. A no-op
  // when the archived session isn't the open one — that selection stays put.
  const advanceSelectionAfterArchive = useCallback(
    (session: { id: string; agent_id: string }): ChatArchiveAdvanceResult => {
      if (activeSessionId !== session.id) return { moved: false };
      const history = sortChatSessions(
        sessions.filter((s) => s.status !== "archived"),
      );
      const idx = history.findIndex((s) => s.id === session.id);
      const next = history[idx + 1] ?? null;
      if (next) {
        handleSelectSession(next);
        return { moved: true, targetSessionId: next.id, direction: "next" };
      }
      const prev = history[idx - 1] ?? null;
      if (prev) {
        handleSelectSession(prev);
        return { moved: true, targetSessionId: prev.id, direction: "prev" };
      }
      setActiveSession(null);
      return { moved: true, targetSessionId: null, direction: null };
    },
    [activeSessionId, sessions, handleSelectSession, setActiveSession],
  );

  const archiveSession = useCallback(
    (sessionId: string) => setArchived.mutate({ sessionId, archived: true }),
    [setArchived],
  );

  const hasMessages = messages.length > 0 || !!pendingTaskId;

  const latestAssistantMessage = useMemo(() => {
    for (let i = messages.length - 1; i >= 0; i--) {
      const m = messages[i];
      if (m && m.role === "assistant" && (!m.message_kind || m.message_kind === "message") && m.content.trim()) {
        return { id: m.id, content: m.content };
      }
    }
    return null;
  }, [messages]);

  const canSteerWhileRunning = useMemo(() => {
    if (pendingTask?.can_supplement === undefined) return undefined;
    if (!pendingTask.can_supplement || !pendingTask.task_id) return false;
    const taskStartedMs = pendingTask.created_at ? Date.parse(pendingTask.created_at) : NaN;
    // Only manual `/clear` dividers (task_id === null) force a local override;
    // `/compact`-authored dividers carry a task_id and may already have been
    // consumed by the running turn (via compacted_from_task_id), which the
    // server evaluates authoritatively in `pendingTask.can_supplement`.
    const hasPostTaskManualReset = messages.some((m) => {
      if (m.message_kind !== "context_reset" || m.task_id) return false;
      if (Number.isNaN(taskStartedMs)) return true;
      const msgMs = Date.parse(m.created_at);
      if (Number.isNaN(msgMs)) return true;
      if (msgMs !== taskStartedMs) return msgMs > taskStartedMs;
      // Same-millisecond tie-break: `/clear <msg>` creates its divider before
      // its own task (divider UUIDv7 < task UUIDv7), whereas a later `/clear`
      // minted after this task has divider UUIDv7 > task UUIDv7.
      return m.id > pendingTask.task_id!;
    });
    return !hasPostTaskManualReset;
  }, [pendingTask, messages]);

  return {
    // identity / lists
    wsId,
    user,
    agents,
    availableAgents,
    agentsSettled,
    sessions,
    projects,
    activeSessionId,
    selectedAgentId,
    activeProjectId,
    projectContextUnsupported: projectContextSupport === false,
    isProjectUpdating:
      setSessionProject.isPending || (!!activeSessionId && !currentSession),
    currentSession,
    isSessionArchived,
    isAgentArchived,
    isAgentAccessRevoked,
    isAgentRuntimeBound,
    activeAgent,
    slashSkills,
    quickActions,
    noAgent,
    availability,
    // messages
    messages,
    latestAssistantMessage,
    pendingTask,
    canSteerWhileRunning,
    pendingTaskLoading,
    pendingTaskId,
    showSkeleton,
    hasMessages,
    firstItemIndex,
    hasOlderMessages: !!hasOlderMessages,
    isFetchingOlderMessages,
    fetchOlderMessages,
    // draft restore
    restoreDraftRequest,
    handleRestoreDraftApplied,
    // compose-box focus nonce (bumped on new chat)
    focusInputRequest,
    conversationStarterRequest,
    handleConversationStarterApplied,
    sendConversationStarter,
    draftInsertRequest,
    handleDraftInsertApplied,
    insertIntoDraft,
    // actions
    commandNotice,
    dismissCommandNotice,
    handleSend,
    handleStop,
    handleSendQueuedTaskNow,
    handleEditQueuedTask,
    handleRemoveQueuedTask,
    handleClearQueuedTasks,
    uploadEnabled,
    handleNewChat,
    handleStartNewChat,
    handleSelectAgent,
    handleSelectSession,
    handleProjectChange,
    advanceSelectionAfterArchive,
    archiveSession,
    // store setters (for surfaces that sync selection to the URL, etc.)
    setActiveSession,
    setSelectedAgentId,
  };
}

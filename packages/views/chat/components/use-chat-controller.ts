"use client";

import { useCallback, useEffect, useRef } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { useAuthStore } from "@multica/core/auth";
import { getCurrentWsId } from "@multica/core/platform";
import { agentListOptions, memberListOptions, squadListOptions } from "@multica/core/workspace/queries";
import { projectListOptions } from "@multica/core/projects/queries";
import { canAssignAgent } from "../../issues/components/pickers/assignee-picker";
import { useWorkspaceAgentAvailability } from "@multica/core/agents";
import {
  chatSessionsOptions,
  chatKeys,
  sortChatSessions,
} from "@multica/core/chat/queries";
import {
  useCreateChatSession,
  useSetChatSessionProject,
  useSetChatSessionArchived,
} from "@multica/core/chat/mutations";
import { useChatStore, type ComposerFocusSurface } from "@multica/core/chat";
import { refetchChatSessionsAfterCommit } from "@multica/core/chat/session-list";
import { useChatProjectContextSupport } from "./use-chat-project-context-support";
import {
  seedAcceptedPendingTask,
  useChatConversationCore,
  useChatSessionMessages,
  type SendAcceptedContext,
} from "./use-chat-conversation";
import {
  V1_SIDEBAR_AGENTS_ENABLED,
  agentEntryKey,
  squadEntryKey,
  resolveV1SidebarAgents,
  useV1SidebarActions,
  useV1SidebarPrefs,
} from "@multica/core/navigation";
import { useAppShell } from "../../layout/app-shell-context";
import { createLogger } from "@multica/core/logger";
import type { AgentPresenceDetail } from "@multica/core/agents";
import type { Agent, ChatPendingTask, Squad } from "@multica/core/types";

const uiLogger = createLogger("chat.ui");
const EMPTY_SQUADS: Squad[] = [];
const EMPTY_PRESENCE_MAP: ReadonlyMap<string, AgentPresenceDetail> = new Map();

export { seedAcceptedPendingTask };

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

/**
 * Multi-session workspace navigation layer WITHOUT a `messagesPage` infinite
 * query observer — used directly by floating `ChatWindow` (whose animated
 * `ChatWindowMessages` owns the sole message observer while open and releases
 * it on close) and composed with `useChatSessionMessages` by `useChatController`.
 */
export function useChatWorkspaceController(opts?: {
  isActive?: boolean;
  /** The surface a history pick asks to focus its compose box on. */
  focusSurface?: ComposerFocusSurface;
}) {
  const isActive = opts?.isActive ?? true;
  const focusSurface = opts?.focusSurface ?? "page";
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const activeSessionId = useChatStore((s) => s.activeSessionId);
  const selectedAgentId = useChatStore((s) => s.selectedAgentId);
  const selectedSquadId = useChatStore((s) => s.selectedSquadId);
  const selectedProjectId = useChatStore((s) => s.selectedProjectId);
  const setActiveSession = useChatStore((s) => s.setActiveSession);
  const setSelectedAgentId = useChatStore((s) => s.setSelectedAgentId);
  const setSelectedProjectId = useChatStore((s) => s.setSelectedProjectId);
  const requestComposerFocus = useChatStore((s) => s.requestComposerFocus);
  const user = useAuthStore((s) => s.user);
  const shell = useAppShell();
  const addsAgentToSidebar = V1_SIDEBAR_AGENTS_ENABLED && Boolean(shell?.v1Enabled);
  const v1SidebarPrefs = useV1SidebarPrefs(wsId, { enabled: addsAgentToSidebar });
  const v1SidebarActions = useV1SidebarActions(wsId, { enabled: addsAgentToSidebar });
  const { data: agents = [], isSuccess: agentsLoaded, isLoading: agentsLoading } = useQuery(
    agentListOptions(wsId),
  );
  const { data: squads = EMPTY_SQUADS, isSuccess: squadsLoaded } = useQuery(squadListOptions(wsId));
  const { data: members = [], isSuccess: membersLoaded } = useQuery(
    memberListOptions(wsId),
  );
  const { data: sessions = [], isSuccess: sessionsLoaded } = useQuery(
    chatSessionsOptions(wsId),
  );
  const { data: projects = [], isSuccess: projectsLoaded } = useQuery(
    projectListOptions(wsId),
  );

  const currentSession = activeSessionId
    ? sessions.find((s) => s.id === activeSessionId)
    : null;
  const isSessionArchived = currentSession?.status === "archived";
  const candidateProjectId = currentSession
    ? currentSession.project_id ?? null
    : selectedProjectId;
  const activeProjectId =
    candidateProjectId &&
    (!projectsLoaded || projects.some((project) => project.id === candidateProjectId))
      ? candidateProjectId
      : null;

  // Normalize stale locally persisted project preference once projects settle.
  useEffect(() => {
    if (getCurrentWsId() !== wsId) return;
    if (!projectsLoaded || !selectedProjectId) return;
    if (projects.some((project) => project.id === selectedProjectId)) return;
    setSelectedProjectId(null);
  }, [wsId, projectsLoaded, projects, selectedProjectId, setSelectedProjectId]);

  const createSession = useCreateChatSession();
  const setSessionProject = useSetChatSessionProject();
  const setArchived = useSetChatSessionArchived();

  const currentMember = members.find((m) => m.user_id === user?.id);
  const memberRole = currentMember?.role;
  const availableAgents = agents.filter(
    (a) => !a.archived_at && canAssignAgent(a, user?.id, memberRole),
  );
  const leaderIds = new Set(availableAgents.map((agent) => agent.id));
  const availableSquads = squads.filter((squad) => !squad.archived_at && leaderIds.has(squad.leader_id));
  const activeSquadId = currentSession ? currentSession.squad_id : selectedSquadId;
  const activeSquad = squads.find((squad) => squad.id === activeSquadId);
  const agentsSettled = agentsLoaded && membersLoaded;

  const sessionAgent = currentSession
    ? agents.find((a) => a.id === currentSession.agent_id) ?? null
    : null;

  // Resolve selected agent: open session's agent → stored preference → first available.
  // A squad draft must never fall back to another agent while it loads.
  const activeAgent =
    !activeSessionId && activeSquadId
      ? availableAgents.find((a) => a.id === activeSquad?.leader_id) ?? null
      : sessionAgent ??
        availableAgents.find((a) => a.id === selectedAgentId) ??
        availableAgents[0] ??
        null;
  const squadUnavailable = Boolean(
    activeSquadId &&
      squadsLoaded &&
      (!activeSquad ||
        activeSquad.archived_at ||
        (currentSession && activeSquad.leader_id !== currentSession.agent_id)),
  );

  // An open chat only exposes its own agent's skills (never falls back to
  // stored preference while the session row or agent list is loading).
  const slashSkillAgent = activeSessionId
    ? sessionAgent &&
      !sessionAgent.archived_at &&
      canAssignAgent(sessionAgent, user?.id, memberRole)
      ? sessionAgent
      : null
    : activeAgent;

  const agentAvailability = useWorkspaceAgentAvailability();
  const noAgent = agentAvailability === "none";

  const projectContextSupport = useChatProjectContextSupport(wsId, activeAgent);

  const currentHasUnread =
    sessions.find((s) => s.id === activeSessionId)?.has_unread ?? false;

  const sessionPromiseRef = useRef<{ target: string; promise: Promise<string> } | null>(null);
  const ensureSession = useCallback(async (): Promise<string | null> => {
    if (
      activeSessionId &&
      (!sessionsLoaded ||
        sessions.some((s) => s.id === activeSessionId) ||
        hasInFlightPendingTask(qc, activeSessionId))
    ) {
      return activeSessionId;
    }
    if (!activeAgent) return null;
    const target = [wsId, activeAgent.id, activeSquadId, activeProjectId].join(":");
    if (sessionPromiseRef.current?.target === target) return sessionPromiseRef.current.promise;

    const promise = createSession
      .mutateAsync({
        workspaceId: wsId,
        ...(activeSquadId ? { squad_id: activeSquadId } : { agent_id: activeAgent.id }),
        project_id: activeProjectId,
      })
      .then((session) => {
        // The leader may have changed between selection and session creation.
        if (activeSquadId && session.agent_id !== activeAgent.id) {
          throw new Error("Squad leader changed before send");
        }
        return session.id;
      });
    sessionPromiseRef.current = { target, promise };
    try {
      return await promise;
    } finally {
      if (sessionPromiseRef.current?.promise === promise) sessionPromiseRef.current = null;
    }
  }, [
    wsId,
    activeSessionId,
    activeAgent,
    activeSquadId,
    activeProjectId,
    createSession,
    sessions,
    sessionsLoaded,
    qc,
  ]);

  // Self-heal a dangling `activeSessionId` once the sessions list settles.
  useEffect(() => {
    if (getCurrentWsId() !== wsId) return;
    if (!activeSessionId || !sessionsLoaded) return;
    if (sessions.some((s) => s.id === activeSessionId)) return;
    if (hasInFlightPendingTask(qc, activeSessionId)) return;
    uiLogger.info("clearing dangling activeSessionId", { sessionId: activeSessionId });
    setActiveSession(null);
  }, [wsId, activeSessionId, sessionsLoaded, sessions, qc, setActiveSession]);

  const onSendAccepted = useCallback(
    ({
      sessionId,
      sentFromSessionId,
      agentId,
      stillInSourceWorkspace,
      commitInput,
    }: SendAcceptedContext) => {
      const isNewSession = sessionId !== sentFromSessionId;
      if (isNewSession) {
        void refetchChatSessionsAfterCommit(qc, chatKeys.sessions(wsId));
      }
      if (isNewSession && addsAgentToSidebar && memberRole !== "guest" && agentId) {
        const targetAgent = agents.find((a) => a.id === agentId);
        if (targetAgent && !targetAgent.archived_at) {
          const { visible } = resolveV1SidebarAgents({
            agents,
            squads,
            sessions,
            byAgent: EMPTY_PRESENCE_MAP,
            activeKey: null,
            userId: user?.id,
            prefs: v1SidebarPrefs,
          });
          const key = activeSquadId ? squadEntryKey(activeSquadId) : agentEntryKey(agentId);
          if (!visible.some((entry) => entry.key === key)) {
            v1SidebarActions.addAgent(
              key,
              visible.map((entry) => entry.key),
            );
          }
        }
      }
      if (stillInSourceWorkspace) {
        const live = useChatStore.getState();
        const stillOnSourceSession = isStillOnComposeTarget(
          live.activeSessionId,
          sentFromSessionId,
        );
        if (stillOnSourceSession) {
          setActiveSession(sessionId);
        }
        commitInput?.({ extraDraftKeys: [sessionId], clearEditor: stillOnSourceSession });
      }
    },
    [
      agents,
      squads,
      activeSquadId,
      memberRole,
      qc,
      sessions,
      setActiveSession,
      user?.id,
      addsAgentToSidebar,
      v1SidebarActions,
      v1SidebarPrefs,
      wsId,
    ],
  );

  const isStillActiveForRead = useCallback(
    (sessionId: string) => useChatStore.getState().activeSessionId === sessionId,
    [],
  );

  const conversation = useChatConversationCore({
    sessionId: activeSessionId,
    agent: activeAgent,
    slashSkillAgent,
    memberRole,
    isActive,
    isReadOnly: isSessionArchived || squadUnavailable,
    inputNoAgent: noAgent || squadUnavailable,
    noAgent,
    ensureSession,
    onSendAccepted,
    hasUnread: currentHasUnread,
    isStillActiveForRead,
  });

  const { pendingTaskId, requestInputFocus } = conversation;

  const handleNewChat = useCallback(() => {
    uiLogger.info("newChat", {
      previousSessionId: activeSessionId,
      previousPendingTask: pendingTaskId,
    });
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

  const handleStartNewChat = useCallback(
    (agent: Agent, squad?: Squad) => {
      uiLogger.info("startNewChat", {
        agentId: agent.id,
        previousSessionId: activeSessionId,
      });
      if (squad) setSelectedAgentId(agent.id, squad.id);
      else setSelectedAgentId(agent.id);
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

  const handleSelectAgent = useCallback(
    (agent: Agent, squad?: Squad) => {
      if (agent.id === activeAgent?.id && squad?.id === (activeSquadId ?? undefined)) return;
      uiLogger.info("selectAgent", {
        from: selectedAgentId,
        to: agent.id,
        previousSessionId: activeSessionId,
      });
      if (squad) setSelectedAgentId(agent.id, squad.id);
      else setSelectedAgentId(agent.id);
      setSelectedProjectId(currentSession ? null : activeProjectId);
      setActiveSession(null);
      requestInputFocus();
    },
    [
      activeAgent,
      activeSquadId,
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

  // Moves the selection without touching focus; the archive auto-advance uses
  // it directly so archiving from the history list leaves focus in the list.
  const selectSession = useCallback(
    (session: { id: string; agent_id: string; squad_id?: string | null; project_id?: string | null }) => {
      if (session.squad_id) setSelectedAgentId(session.agent_id, session.squad_id);
      else if (selectedSquadId || session.agent_id !== activeAgent?.id) setSelectedAgentId(session.agent_id);
      setActiveSession(session.id);
    },
    [activeAgent, selectedSquadId, setSelectedAgentId, setActiveSession],
  );

  // The person picked a chat from the history: they came to continue it, so
  // ask this surface to put the cursor in its compose box once it shows it.
  const handleSelectSession = useCallback(
    (session: { id: string; agent_id: string; squad_id?: string | null; project_id?: string | null }) => {
      requestComposerFocus(session.id, focusSurface);
      selectSession(session);
    },
    [requestComposerFocus, focusSurface, selectSession],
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
          if (currentSession?.squad_id) setSelectedAgentId(plan.agentId, currentSession.squad_id);
          else setSelectedAgentId(plan.agentId);
          setSelectedProjectId(plan.projectId);
          setActiveSession(null);
          break;
        case "setDraftProject":
          setSelectedProjectId(plan.projectId);
          break;
      }
      requestInputFocus();
    },
    [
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

  const advanceSelectionAfterArchive = useCallback(
    (session: { id: string; agent_id: string }): ChatArchiveAdvanceResult => {
      if (activeSessionId !== session.id) return { moved: false };
      const history = sortChatSessions(
        sessions.filter((s) => s.status !== "archived"),
      );
      const idx = history.findIndex((s) => s.id === session.id);
      const next = history[idx + 1] ?? null;
      if (next) {
        selectSession(next);
        return { moved: true, targetSessionId: next.id, direction: "next" };
      }
      const prev = history[idx - 1] ?? null;
      if (prev) {
        selectSession(prev);
        return { moved: true, targetSessionId: prev.id, direction: "prev" };
      }
      setActiveSession(null);
      return { moved: true, targetSessionId: null, direction: null };
    },
    [activeSessionId, sessions, selectSession, setActiveSession],
  );

  const archiveSession = useCallback(
    (sessionId: string) => setArchived.mutate({ sessionId, archived: true }),
    [setArchived],
  );

  return {
    // Shared single-session conversation engine
    conversation,
    // identity / lists
    wsId,
    user,
    agents,
    availableAgents,
    squads,
    activeSquad,
    availableSquads,
    squadUnavailable,
    agentsSettled,
    agentsLoading,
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
    isAgentArchived: conversation.isAgentArchived,
    isAgentAccessRevoked: conversation.isAgentAccessRevoked,
    isAgentRuntimeBound: conversation.isAgentRuntimeBound,
    activeAgent,
    slashSkills: conversation.slashSkills,
    noAgent,
    availability: conversation.availability,
    // pending task & wakeups
    pendingTask: conversation.pendingTask,
    pendingTaskLoading: conversation.pendingTaskLoading,
    pendingTaskId: conversation.pendingTaskId,
    wakeups: conversation.wakeups,
    // draft restore
    restoreDraftRequest: conversation.restoreDraftRequest,
    handleRestoreDraftApplied: conversation.handleRestoreDraftApplied,
    // compose-box focus nonce (bumped on new chat)
    focusInputRequest: conversation.focusInputRequest,
    conversationStarterRequest: conversation.conversationStarterRequest,
    handleConversationStarterApplied: conversation.handleConversationStarterApplied,
    sendConversationStarter: conversation.sendConversationStarter,
    draftInsertRequest: conversation.draftInsertRequest,
    handleDraftInsertApplied: conversation.handleDraftInsertApplied,
    insertIntoDraft: conversation.insertIntoDraft,
    // actions
    handleSend: conversation.handleSend,
    handleStop: conversation.handleStop,
    handleSendQueuedTaskNow: conversation.handleSendQueuedTaskNow,
    handleEditQueuedTask: conversation.handleEditQueuedTask,
    handleUpdateQueuedTask: conversation.handleUpdateQueuedTask,
    handleMoveQueuedTask: conversation.handleMoveQueuedTask,
    handleRemoveQueuedTask: conversation.handleRemoveQueuedTask,
    handleClearQueuedTasks: conversation.handleClearQueuedTasks,
    uploadEnabled: conversation.uploadEnabled,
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

/**
 * Full workspace chat controller (workspace navigation + single `messagesPage`
 * owner) used by full-page `ChatPage`.
 */
export function useChatController(opts?: {
  isActive?: boolean;
}) {
  const isActive = opts?.isActive ?? true;
  const workspace = useChatWorkspaceController({ isActive, focusSurface: "page" });
  const sessionMessages = useChatSessionMessages({
    sessionId: workspace.activeSessionId,
    enabled: isActive,
    pendingTask: workspace.conversation.pendingTask,
    pendingTaskLoading: workspace.conversation.pendingTaskLoading,
    optimisticMessages: workspace.conversation.optimisticMessages,
    optimisticBaselineById: workspace.conversation.optimisticBaselineById,
  });

  const conversation = {
    ...workspace.conversation,
    ...sessionMessages,
  };

  return {
    ...workspace,
    conversation,
    messages: sessionMessages.messages,
    showSkeleton: sessionMessages.showSkeleton,
    hasMessages: sessionMessages.hasMessages,
    hasOlderMessages: sessionMessages.hasOlderMessages,
    isFetchingOlderMessages: sessionMessages.isFetchingOlderMessages,
    fetchOlderMessages: sessionMessages.fetchOlderMessages,
  };
}

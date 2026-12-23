"use client";

import { useQuery } from "@tanstack/react-query";
import { squadListOptions } from "@multica/core/workspace/queries";
import { useEffect, useMemo, useRef, useState } from "react";
import { ArrowLeft, Bot, History, MessageSquare, Plus } from "@multica/ui/icons";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { useIsCompact } from "@multica/ui/hooks/use-mobile";
import { cn } from "@multica/ui/lib/utils";
import { useReducedMotion } from "@multica/core/appearance";
import { useRequiredWorkspaceSlug, useWorkspacePaths } from "@multica/core/paths";
import { getCurrentSlug } from "@multica/core/platform";
import { useChatStore } from "@multica/core/chat";
import type { Agent, ChatSession } from "@multica/core/types";
import { ActorAvatar } from "../common/actor-avatar";
import { CollectionPageState } from "../layout/collection-page";
import { CollapsedNavTrigger, PageHeader } from "../layout/page-header";
import { PanelHeader } from "../layout/panel-nav";
import { useAppShell, useListColumnCollapsed } from "../layout/app-shell-context";
import { ListColumn } from "../layout/list-column";
import { WindowTitleBarProvider, useWindowTitleBar } from "../platform/window-title-bar";
import { useNavigation } from "../navigation";
import { useT } from "../i18n";
import type { ChatMessageEnterTransition } from "./components/chat-message-list";
import { ChatConversationBody } from "./components/chat-conversation-body";
import { V1ChatFollowupStrip } from "./components/chat-automation-button";
import { ChatWakeupStrip } from "./components/chat-wakeups";
import { ChatThreadList } from "./components/chat-thread-list";
import { ChatSessionHeader } from "./components/chat-session-header";
import { EmptyState } from "./components/chat-empty-state";
import { NewChatButton } from "./components/new-chat-button";
import { useChatController } from "./components/use-chat-controller";
import { useChatContextItems } from "./components/use-chat-context-items";
import { useChatSessionPrefetch } from "./components/use-chat-session-prefetch";
import { useRegisterCommandBarContext } from "../search/register-context";
import { CollapsibleSlot } from "./components/collapsible-slot";
import { IssuePeekHost } from "../issues/components/issue-peek";
import { AgentMainChat } from "./components/agent-main-chat";
import { agentMainHref } from "./agent-main-href";
import { ChatPeekScope } from "./components/chat-peek-scope";

/**
 * Chat tab — the first-class two-pane surface (thread list on the left,
 * conversation on the right), mirroring the Inbox page layout. Shares
 * workspace chat navigation with the floating overlay via `useChatController`
 * and shares the single-conversation engine & stage via `ChatConversationBody`.
 *
 * Selection is URL-addressable via `?session=<id>` so a thread can be
 * deep-linked, opened from a notification, and survive refresh. `?agent=<id>`
 * is the complementary one-shot deep link for a NEW chat.
 */
export function ChatPage() {
  const { searchParams, pathname } = useNavigation();
  const paths = useWorkspacePaths();
  const v1Enabled = useAppShell()?.v1Enabled ?? false;
  const main = searchParams.get("main");
  // Keep the previous composer and its URL synchronization unmounted
  // while resolving a first visit. Explicit session links always win.
  if (v1Enabled && main && pathname === paths.chat() && !searchParams.get("session")) {
    const squadId = searchParams.get("squad") || undefined;
    return <AgentMainChat key={paths.chat() + main + squadId} agentId={main} squadId={squadId} />;
  }
  return <ChatPageContent v1Enabled={v1Enabled} />;
}

function ChatPageContent({ v1Enabled }: { v1Enabled: boolean }) {
  const { t } = useT("chat");
  const { t: tIssues } = useT("issues");
  const { pathname, searchParams, push, replace } = useNavigation();
  const workspaceSlug = useRequiredWorkspaceSlug();
  const wsPaths = useWorkspacePaths();
  // App Router can retain this page after navigation. Once the URL belongs
  // to another route, this instance must stop reconciling shared chat state.
  // Also check the live workspace mirror in each effect: the incoming layout
  // can rehydrate the store before this page observes the destination URL.
  const isCurrentChatRoute = pathname === wsPaths.chat();
  const isCompact = useIsCompact();

  const isSurfaceActive = isCurrentChatRoute && getCurrentSlug() === workspaceSlug;
  const urlSession = searchParams.get("session") || null;
  const urlSide = v1Enabled && !urlSession ? searchParams.get("side") : null;
  const c = useChatController({
    isActive: isSurfaceActive,
    sideAgentId: urlSide,
    squadId: urlSide ? searchParams.get("squad") || undefined : undefined,
  });
  const prefetchSession = useChatSessionPrefetch({
    wsId: c.wsId,
    sessions: c.sessions,
    activeSessionId: c.activeSessionId,
    isActive: isSurfaceActive,
  });
  const contextItems = useChatContextItems(c.wsId, isSurfaceActive);
  const reduceMotion = useReducedMotion();
  const urlAgent = urlSide || searchParams.get("agent") || null;
  const urlNew = searchParams.get("new") === "1";

  // "Composing a brand-new chat" — the user hit ⊕ but hasn't sent yet, so no
  // session exists. At compact widths this decides list-vs-conversation; on desktop the
  // conversation pane is always mounted so it only needs to reset itself once a
  // real session takes over.
  const [composingNew, setComposingNew] = useState(false);
  useEffect(() => {
    if (useChatStore.getState().activeSessionId) setComposingNew(false);
  }, [c.activeSessionId]);

  // URL → store: deep link, refresh, notification click, back/forward.
  useEffect(() => {
    if (!isCurrentChatRoute || getCurrentSlug() !== workspaceSlug) return;
    if (urlSession !== useChatStore.getState().activeSessionId) {
      c.setActiveSession(urlSession);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- reconcile URL/route changes, not store updates
  }, [isCurrentChatRoute, workspaceSlug, urlSession]);

  // store → URL: thread selection, "new chat", and sessions created by sending.
  useEffect(() => {
    if (!isCurrentChatRoute || getCurrentSlug() !== workspaceSlug) return;
    const live = useChatStore.getState().activeSessionId;
    const current = searchParams.get("session") || null;
    if (live !== current) {
      const base = wsPaths.chat();
      replace(live ? `${base}?session=${live}` : base);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- reconcile store/route changes, not URL updates
  }, [isCurrentChatRoute, workspaceSlug, c.activeSessionId]);

  const listCollapsed = useListColumnCollapsed();
  // Under Multica 1.0 the outer V1Sidebar replaces the always-on global thread
  // list so clicking an agent lands cleanly on a focused 1-on-1 conversation
  // stage; users can still toggle past threads on demand.
  const [v1HistoryOpen, setV1HistoryOpen] = useState(false);
  const effectiveListCollapsed = v1Enabled ? !v1HistoryOpen : listCollapsed;
  const outerTitleBar = useWindowTitleBar();
  const detailTitleBar = useMemo(
    () => (outerTitleBar ? { leadingInset: null } : null),
    [outerTitleBar],
  );

  const consumedAgentIntent = useRef<string | null>(null);
  const supersedeAgentIntent = () => {
    if (urlAgent) consumedAgentIntent.current = urlAgent;
  };

  const [sessionTransition, setSessionTransition] = useState<{
    sessionId: string | null;
    direction: ChatMessageEnterTransition;
  } | null>(null);
  const [prevActiveSessionId, setPrevActiveSessionId] = useState<string | null>(c.activeSessionId);
  if (c.activeSessionId !== prevActiveSessionId) {
    setPrevActiveSessionId(c.activeSessionId);
    if (
      prevActiveSessionId !== null &&
      c.activeSessionId !== null &&
      sessionTransition?.sessionId !== c.activeSessionId
    ) {
      setSessionTransition({ sessionId: c.activeSessionId, direction: "fade" });
    }
  }
  const activeTransition: ChatMessageEnterTransition | null =
    sessionTransition?.sessionId === c.activeSessionId ? sessionTransition.direction : null;

  const handleSelect = (session: ChatSession) => {
    supersedeAgentIntent();
    if (session.id !== c.activeSessionId) {
      setSessionTransition({ sessionId: session.id, direction: "fade" });
    }
    c.handleSelectSession(session);
    setComposingNew(false);
  };

  const handleArchive = (session: ChatSession) => {
    supersedeAgentIntent();
    if (session.id === c.activeSessionId) {
      if (isCompact) {
        setSessionTransition(null);
        c.setActiveSession(null);
        setComposingNew(false);
      } else {
        const result = c.advanceSelectionAfterArchive(session);
        if (result?.moved) {
          setSessionTransition({
            sessionId: result.targetSessionId,
            direction: result.direction ?? "fade",
          });
        }
      }
    }
    c.archiveSession(session.id);
  };

  const startNewChat = (agent: Agent | null) => {
    supersedeAgentIntent();
    setSessionTransition(null);
    if (agent) c.handleStartNewChat(agent);
    else c.handleNewChat();
    setComposingNew(true);
  };

  const changeProjectContext = (projectId: string | null) => {
    if (c.currentSession?.squad_id || projectId === c.activeProjectId) return;
    c.handleProjectChange(projectId);
    if (!c.currentSession || projectId !== null) setComposingNew(true);
  };

  const commandBarHandlersRef = useRef({ handleArchive, changeProjectContext });
  useEffect(() => {
    commandBarHandlersRef.current = { handleArchive, changeProjectContext };
  });
  const commandBarSession = c.currentSession ?? null;
  useRegisterCommandBarContext(
    useMemo(
      () =>
        commandBarSession
          ? {
              kind: "chat",
              session: commandBarSession,
              archive: (session: ChatSession) => commandBarHandlersRef.current.handleArchive(session),
              changeProject: (projectId: string | null) =>
                commandBarHandlersRef.current.changeProjectContext(projectId),
            }
          : null,
      [commandBarSession],
    ),
  );

  // URL → new chat: `?new=1` one-shot deep link (used by shortcuts, command
  // palette, and desktop menus under Multica 1.0 to land straight in the composer).
  useEffect(() => {
    if (!isCurrentChatRoute || getCurrentSlug() !== workspaceSlug) return;
    if (!urlNew) return;
    startNewChat(null);
    replace(wsPaths.chat());
    // eslint-disable-next-line react-hooks/exhaustive-deps -- consume the one-shot ?new=1 intent once per URL change
  }, [isCurrentChatRoute, workspaceSlug, urlNew]);

  // Prefilled ?agent links are consumed once. Keep ?side in the URL until
  // first send so refresh and the sidebar retain the selected recipient.
  useEffect(() => {
    if (!isCurrentChatRoute || getCurrentSlug() !== workspaceSlug) return;
    if (!urlAgent) {
      consumedAgentIntent.current = null;
      return;
    }
    if (consumedAgentIntent.current === urlAgent) return;
    const agent = c.availableAgents.find((a) => a.id === urlAgent);
    if (agent) {
      consumedAgentIntent.current = urlAgent;
      startNewChat(agent);
      if (!urlSide) replace(wsPaths.chat());
      return;
    }
    if (c.agentsSettled) {
      consumedAgentIntent.current = urlAgent;
      toast.error(t(($) => $.page.agent_link_no_access));
      replace(wsPaths.chat());
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- consume when the URL param or the resolving agent list changes
  }, [isCurrentChatRoute, workspaceSlug, urlAgent, urlSide, c.availableAgents, c.agentsSettled]);

  const newChatButton = (
    <NewChatButton
      agents={c.availableAgents}
      userId={c.user?.id}
      onStart={startNewChat}
      side="bottom"
    />
  );

  const { data: squads } = useQuery({ ...squadListOptions(c.wsId), enabled: v1Enabled && !!c.wsId });
  const squadId =
    c.currentSession?.squad_id ?? (urlSide ? searchParams.get("squad") || undefined : undefined);
  const squad = squads?.find((s) => s.id === squadId);
  const agent = c.activeAgent;
  const mainLabel = v1Enabled ? t(($) => $.page.main_chat) : undefined;
  const unavailableSquad = squadId && squads && (!squad || squad.archived_at);
  const canChat =
    agent &&
    !unavailableSquad &&
    !c.isAgentArchived &&
    !c.isAgentAccessRevoked &&
    !c.currentSession?.is_project_main &&
    !c.currentSession?.project_id &&
    !c.currentSession?.channel_source;
  const mainAction = v1Enabled && canChat && !c.currentSession?.is_agent_main && (
    <Button
      variant="ghost"
      size="sm"
      className="text-muted-foreground"
      onClick={() => push(agentMainHref(wsPaths.chat(), agent.id, c.sessions, squadId))}
    >
      <ArrowLeft />
      {t(($) => $.page.back_main)}
    </Button>
  );
  const openSide = () => {
    if (!agent) return;
    push(
      `${wsPaths.chat()}?side=${encodeURIComponent(agent.id)}${squadId ? `&squad=${encodeURIComponent(squadId)}` : ""}`,
    );
    setV1HistoryOpen(false);
  };
  const sideAction = v1Enabled && canChat && !urlSide && (
    <Button variant="ghost" size="sm" onClick={openSide}>
      <Plus />
      {t(($) => $.page.new_side)}
    </Button>
  );

  const listHeader = (
    <PanelHeader
      as="h1"
      title={v1Enabled ? t(($) => $.bar.history) : t(($) => $.page.title)}
      leading={<CollapsedNavTrigger />}
    >
      {v1Enabled && (effectiveListCollapsed || urlSide) ? null : newChatButton}
    </PanelHeader>
  );

  const listBody = (
    <div className="min-h-0 flex-1 px-2 py-1">
      <ChatThreadList
        squads={squads}
        mainLabel={mainLabel}
        sessions={c.sessions}
        agents={c.agents}
        activeSessionId={c.activeSessionId}
        onSelectSession={handleSelect}
        onArchive={handleArchive}
        onPrefetchSession={prefetchSession}
      />
    </div>
  );

  const compactConversation = isCompact && (!!c.activeSessionId || composingNew);
  const noAgentPage = c.noAgent && c.sessions.length === 0;
  const noAgentState = (
    <CollectionPageState
      icon={Bot}
      title={t(($) => $.page.no_agent_title)}
      description={t(($) => $.page.no_agent_description)}
      actions={
        <Button size="sm" onClick={() => push(wsPaths.newAgent())}>
          <Plus aria-hidden="true" />
          {t(($) => $.page.no_agent_action)}
        </Button>
      }
    />
  );
  const backToList = () => {
    setSessionTransition(null);
    c.setActiveSession(null);
    setComposingNew(false);
  };

  const hasActiveWakeup = !!c.activeSessionId && c.wakeups.some((w) => w.status === "active");
  const emptyEnterClass =
    activeTransition && !reduceMotion
      ? activeTransition === "next"
        ? "animate-chat-enter-next"
        : activeTransition === "prev"
          ? "animate-chat-enter-prev"
          : "animate-chat-enter-fade"
      : undefined;

  const v1HistoryToggle = v1Enabled ? (
    <IconButton
      label={t(($) => $.bar.history)}
      tooltipSide="bottom"
      aria-expanded={v1HistoryOpen}
      data-slot="v1-chat-history-toggle"
      variant={v1HistoryOpen ? "secondary" : "ghost"}
      className="text-muted-foreground"
      onClick={() => setV1HistoryOpen((open) => !open)}
    >
      <History className="h-4 w-4" />
    </IconButton>
  ) : null;

  const conversation = (
    <div className="flex flex-1 flex-col min-h-0 @container">
      {c.currentSession ? (
        <ChatSessionHeader
          squad={squad}
          mainLabel={mainLabel}
          leading={
            compactConversation ? (
              <IconButton
                label={t(($) => $.page.title)}
                tooltipSide="bottom"
                className="text-muted-foreground"
                onClick={backToList}
              >
                <ArrowLeft />
              </IconButton>
            ) : v1Enabled ? (
              <div className="flex items-center gap-1">
                {effectiveListCollapsed ? <CollapsedNavTrigger /> : null}
                {v1HistoryToggle}
              </div>
            ) : effectiveListCollapsed ? (
              <CollapsedNavTrigger />
            ) : undefined
          }
          directAction={mainAction || sideAction}
          session={c.currentSession}
          agent={c.activeAgent}
          onArchive={handleArchive}
        />
      ) : !isCompact && !effectiveListCollapsed && c.activeSessionId ? (
        // Keep the 48px header band reserved while the active session row
        // resolves from the sessions query so the message area never drops
        // down when metadata lands.
        <PageHeader leading={false} className="bg-background">
          {null}
        </PageHeader>
      ) : null}

      {unavailableSquad ? (
        <div
          role="alert"
          className="flex flex-1 items-center justify-center text-body text-muted-foreground"
        >
          {t(($) => $.page.squad_unavailable)}
        </div>
      ) : (
        <ChatConversationBody
          conversation={
            squad && c.conversation.agent
              ? {
                  ...c.conversation,
                  agent: { ...c.conversation.agent, name: squad.name },
                }
              : c.conversation
          }
          enterTransition={activeTransition}
          allowBodyFocusRedirect
          onNewChat={squadId ? openSide : c.activeAgent ? () => startNewChat(c.activeAgent) : undefined}
          inputContextItems={contextItems}
          emptyState={
            <div
              key={c.activeSessionId ?? "new"}
              className={cn("flex min-h-0 flex-1 flex-col overflow-hidden", emptyEnterClass)}
            >
              <EmptyState
                squadId={squadId}
                agent={
                  squad && c.activeAgent
                    ? { ...c.activeAgent, name: squad.name, description: squad.description }
                    : c.activeAgent
                }
                hasSessions={c.sessions.length > 0}
                onPickPrompt={c.sendConversationStarter}
              />
            </div>
          }
          hideActiveWakeupCards
          beforeQueueSlot={
            <CollapsibleSlot slotKey="chat-wakeup-slot" visible={hasActiveWakeup}>
              {v1Enabled && c.activeSessionId ? (
                <V1ChatFollowupStrip sessionId={c.activeSessionId} wakeups={c.wakeups} />
              ) : (
                <ChatWakeupStrip sessionId={c.activeSessionId} wakeups={c.wakeups} />
              )}
            </CollapsibleSlot>
          }
          inputProjects={squadId ? undefined : c.projects}
          inputProjectId={c.activeProjectId}
          inputProjectContextUnsupported={c.projectContextUnsupported}
          onInputProjectChange={squadId ? undefined : changeProjectContext}
          inputIsProjectUpdating={c.isProjectUpdating}
        />
      )}
    </div>
  );

  // Shift+Click on an issue mention, or Preview on its hover card, opens the
  // issue beside the conversation; the conversation narrows so both stay
  // whole. On a phone there is no room for two columns, so it becomes a flush
  // overlay drawer instead.
  const conversationWithPeek = (
    <IssuePeekHost
      scopeLabel={tIssues(($) => $.peek.conversation_scope)}
      scopeIcon={<MessageSquare className="size-3 shrink-0" aria-hidden="true" />}
    >
      <ChatPeekScope sessionId={c.activeSessionId} messages={c.messages} />
      {conversation}
    </IssuePeekHost>
  );

  // -- Compact: list / conversation toggle -----------------------------------
  if (isCompact) {
    if (compactConversation) {
      return (
        <div className="flex flex-1 flex-col min-h-0">
          {!c.currentSession && (
            <div className="flex h-12 shrink-0 items-center px-2">
              <Button
                variant="ghost"
                size="sm"
                onClick={backToList}
                className="gap-1.5 text-muted-foreground"
              >
                <ArrowLeft className="h-4 w-4" />
                {t(($) => $.page.title)}
              </Button>
            </div>
          )}
          {conversationWithPeek}
        </div>
      );
    }
    return (
      <div className="flex flex-1 flex-col min-h-0">
        {listHeader}
        {noAgentPage ? noAgentState : <div className="flex min-h-0 flex-1 flex-col">{listBody}</div>}
      </div>
    );
  }

  // -- Desktop: list column + conversation -----------------------------------
  const hasTarget = !!c.activeSessionId || composingNew;
  const conversationStage = (
    <div className="flex h-full min-h-0 min-w-0 flex-1 flex-col">
      {(effectiveListCollapsed || (v1Enabled && composingNew)) && !c.currentSession ? (
        <PageHeader
          leading={
            v1Enabled ? (
              <div className="flex items-center gap-1">
                <CollapsedNavTrigger />
                {v1HistoryToggle}
              </div>
            ) : undefined
          }
        >
          {v1Enabled && c.activeAgent ? (
            <div className="flex min-w-0 flex-1 items-center gap-2">
              <ActorAvatar
                actorType={squadId ? "squad" : "agent"}
                actorId={squadId ?? c.activeAgent.id}
                size="sm"
                profileLink={false}
                showStatusDot
              />
              <span className="truncate text-body font-medium text-foreground">
                {squad?.name ?? c.activeAgent.name}
              </span>
            </div>
          ) : (
            <div className="flex-1" />
          )}
          {(composingNew && mainAction) || newChatButton}
        </PageHeader>
      ) : null}
      {hasTarget ? (
        conversationWithPeek
      ) : noAgentPage ? (
        noAgentState
      ) : (
        <div
          className={cn(
            "flex min-h-0 flex-1 flex-col items-center justify-center gap-3 text-muted-foreground",
            activeTransition && !reduceMotion && "animate-chat-enter-fade",
          )}
        >
          <MessageSquare className="h-10 w-10 text-faint-foreground" />
          <p className="text-body">{t(($) => $.page.select_prompt)}</p>
        </div>
      )}
    </div>
  );

  return (
    <div className="flex min-h-0 flex-1">
      <ListColumn
        collapsed={effectiveListCollapsed}
        width={v1Enabled ? "chat" : "list"}
        onToggle={v1Enabled ? () => setV1HistoryOpen((open) => !open) : undefined}
      >
        {listHeader}
        <div className="flex min-h-0 flex-1 flex-col">{listBody}</div>
      </ListColumn>
      {v1Enabled && !effectiveListCollapsed ? (
        <WindowTitleBarProvider value={detailTitleBar}>{conversationStage}</WindowTitleBarProvider>
      ) : (
        conversationStage
      )}
    </div>
  );
}

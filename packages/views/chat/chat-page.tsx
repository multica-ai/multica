"use client";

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
import { sortChatSessions } from "@multica/core/chat/queries";
import { useFeatureEnabled } from "@multica/core/config";
import { CHAT_TOPICS_FLAG } from "@multica/core/feature-flags";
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
import { ChatTopicEmptyState, isEmptyTopicView } from "./components/chat-topic-empty-state";
import { NewChatButton } from "./components/new-chat-button";
import { useChatController } from "./components/use-chat-controller";
import { useChatContextItems } from "./components/use-chat-context-items";
import { useComposerFocusRequest } from "./components/use-chat-input-focus";
import { useChatSessionPrefetch } from "./components/use-chat-session-prefetch";
import {
  stepChat,
  TOPIC_STEP_ACTIONS,
  useChatSwitchShortcuts,
} from "./components/use-chat-switch-shortcuts";
import { useRegisterCommandBarContext } from "../search/register-context";
import { CollapsibleSlot } from "./components/collapsible-slot";
import { IssuePeekHost } from "../issues/components/issue-peek";
import { ChatPeekScope } from "./components/chat-peek-scope";
import {
  ChatTopicsHeaderButton,
  ChatTopicsRail,
  ChatTopicsSplit,
  useChatTopicsRail,
} from "./components/chat-topics-rail";
import { ChatTopicComposerChip } from "./components/chat-topic-composer-chip";
import {
  sendTopicIdForTarget,
  topicRailFilters,
  topicTargetForFilter,
  useChatTopicMerges,
  useChatTopics,
  type ChatTopicFilter,
  type ChatTopicTarget,
} from "./components/use-chat-topics";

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
  const { t } = useT("chat");
  const { t: tIssues } = useT("issues");
  const {
    pathname,
    searchParams,
    push,
    replace,
    pushWithReturnPath,
    backToReturnPath,
    returnEntryPath,
    replaceReturnEntry,
  } = useNavigation();
  const workspaceSlug = useRequiredWorkspaceSlug();
  const wsPaths = useWorkspacePaths();
  // App Router can retain this page after navigation. Once the URL belongs
  // to another route, this instance must stop reconciling shared chat state.
  // Also check the live workspace mirror in each effect: the incoming layout
  // can rehydrate the store before this page observes the destination URL.
  const isCurrentChatRoute = pathname === wsPaths.chat();
  const isCompact = useIsCompact();

  const isSurfaceActive = isCurrentChatRoute && getCurrentSlug() === workspaceSlug;

  // Topics (behind the chat_topics flag, never for channel-bound chats). The
  // selected topic lives in the URL (`&topic=<id|general>`) and filters the
  // transcript on the server; the composer chip says where the next message
  // goes and follows the selection. The controller drops both when the open
  // chat has no topics.
  const topicsFlag = useFeatureEnabled(CHAT_TOPICS_FLAG, false);
  const urlTopic = searchParams.get("topic") || null;
  const [composerTarget, setComposerTarget] = useState<ChatTopicTarget>(() =>
    topicTargetForFilter(urlTopic),
  );

  const c = useChatController({
    isActive: isSurfaceActive,
    topicFilter: urlTopic,
    sendTopicId: sendTopicIdForTarget(composerTarget),
  });
  const topicsEnabled = c.topicsEnabled ?? false;
  const topicFilter: ChatTopicFilter = c.topicFilter ?? null;
  // The filter of the messages on screen: the previous one while the new
  // filter's first page loads, so the pane never empties between filters.
  const shownFilter: ChatTopicFilter = c.messagesStale ? (c.messagesFilter ?? null) : topicFilter;
  const targetScope = `${c.activeSessionId ?? ""}:${topicFilter ?? ""}`;
  const [prevTargetScope, setPrevTargetScope] = useState(targetScope);
  if (targetScope !== prevTargetScope) {
    setPrevTargetScope(targetScope);
    setComposerTarget(topicTargetForFilter(topicFilter));
  }
  // A merged topic's view and composer target follow it into the target,
  // whether this client merged it or another one did.
  const topicMerges = useChatTopicMerges(c.activeSessionId, topicsEnabled);
  const filterMergedInto = topicFilter ? topicMerges[topicFilter] : undefined;
  const targetMergedInto = topicMerges[composerTarget];
  if (targetMergedInto && !filterMergedInto) setComposerTarget(targetMergedInto);
  // A deep link to a topic (a mention chip) opens the rail on it.
  const topicsRail = useChatTopicsRail({ selection: topicFilter });
  const setTopicFilter = (filter: ChatTopicFilter) => {
    if (!c.activeSessionId) return;
    replace(
      filter
        ? wsPaths.chatTopic(c.activeSessionId, filter)
        : wsPaths.chatSession(c.activeSessionId),
    );
  };
  // Picking a topic in the rail puts the cursor in the compose box, like
  // picking a chat (`useComposerFocusRequest`). A `&topic=` link, a merge and
  // a page load change the filter without asking. Neither does a pick in the
  // compact sheet, which stays open over the compose box.
  const requestComposerFocus = useChatStore((s) => s.requestComposerFocus);
  const pickTopic = (filter: ChatTopicFilter) => {
    if (c.activeSessionId && !topicsRail.isMobile) requestComposerFocus(c.activeSessionId, "page");
    setTopicFilter(filter);
  };
  const activeSessionId = c.activeSessionId;
  useEffect(() => {
    if (!filterMergedInto || !activeSessionId || !isSurfaceActive) return;
    replace(wsPaths.chatTopic(activeSessionId, filterMergedInto));
  }, [filterMergedInto, activeSessionId, isSurfaceActive, replace, wsPaths]);
  const prefetchSession = useChatSessionPrefetch({
    wsId: c.wsId,
    sessions: c.sessions,
    activeSessionId: c.activeSessionId,
    isActive: isSurfaceActive,
  });
  const contextItems = useChatContextItems(c.wsId, isSurfaceActive);
  // A switch to a chat (this page's list, the command palette, the sidebar's
  // Chat peek) leaves a composer focus request for this page; it is taken
  // once the chat shows here with its draft loaded. A page load, a reload,
  // Back/Forward or a `?session=` link leaves none.
  const composerFocus = useComposerFocusRequest({
    surface: "page",
    isActive: isSurfaceActive,
    sessionId: c.activeSessionId,
    ready: !!c.currentSession && c.agentsSettled,
    disabled: c.conversation.inputDisabled,
  });
  const reduceMotion = useReducedMotion();
  const urlSession = searchParams.get("session") || null;
  const urlAgent = searchParams.get("agent") || null;
  const urlNew = searchParams.get("new") === "1";
  const pendingListSelection = useRef<{ session: ChatSession; fromKeyboard: boolean } | null>(null);
  // Back or Forward just landed on the bare list entry.
  const steppedToList = useRef(false);

  // "Composing a brand-new chat" — the user hit ⊕ but hasn't sent yet, so no
  // session exists. At compact widths this decides list-vs-conversation; on desktop the
  // conversation pane is always mounted so it only needs to reset itself once a
  // real session takes over.
  const [composingNew, setComposingNew] = useState(false);
  useEffect(() => {
    if (useChatStore.getState().activeSessionId) setComposingNew(false);
  }, [c.activeSessionId]);

  const v1Enabled = useAppShell()?.v1Enabled ?? false;
  // Multica 1.0 opens Chat from many places (sidebar, shortcuts, command bar,
  // desktop menu). They all link to the bare page, which returns to the chat
  // this window had open last.
  const resumesLastChat = v1Enabled && !urlSession && !urlAgent && !urlNew;

  // URL → store: deep link, refresh, notification click, back/forward.
  useEffect(() => {
    if (!isCurrentChatRoute || getCurrentSlug() !== workspaceSlug) {
      pendingListSelection.current = null;
      steppedToList.current = false;
      return;
    }
    const selection = pendingListSelection.current;
    pendingListSelection.current = null;
    // At compact widths the bare entry is the list, so stepping back to it
    // shows the list instead of returning to the chat the user just left.
    const steppedBack = isCompact && steppedToList.current;
    steppedToList.current = false;
    if (selection && selection.session.id === urlSession) {
      if (selection.fromKeyboard) c.handleSelectSessionFromKeyboard(selection.session);
      else c.handleSelectSession(selection.session);
      return;
    }
    if (resumesLastChat && !steppedBack) return;
    if (urlSession !== useChatStore.getState().activeSessionId) {
      c.setActiveSession(urlSession);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- reconcile URL/route changes, not store updates
  }, [isCurrentChatRoute, workspaceSlug, urlSession]);

  // store → URL: thread selection, "new chat", sessions created by sending, and
  // the last chat when a bare link resumes it.
  useEffect(() => {
    if (!isCurrentChatRoute || getCurrentSlug() !== workspaceSlug) return;
    const live = useChatStore.getState().activeSessionId;
    const current = searchParams.get("session") || null;
    if (live !== current) {
      const base = wsPaths.chat();
      // A new chat started inside a conversation takes over its entry, which
      // keeps the way back to the list.
      if (!live && composingNew && replaceReturnEntry?.(base)) return;
      // Leaving a conversation opened from the compact list (archive, delete)
      // returns to the list's own entry instead of overwriting the
      // conversation entry with a second copy of the list. The session is
      // still listed when the user leaves it; a session missing from the list
      // was cleared as dangling (e.g. Forward to a deleted chat), and its URL
      // is normalized in place so Forward does not bounce back.
      if (
        !live &&
        current &&
        c.sessions.some((s) => s.id === current) &&
        backToReturnPath?.(base)
      ) {
        return;
      }
      const next = live ? `${base}?session=${live}` : base;
      // Switching conversations, or a new chat getting its session on first
      // send, keeps the entry's way back to the list.
      if (live && replaceReturnEntry?.(next)) return;
      replace(next);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- searchParams is a fresh object per render; urlSession tracks what matters
  }, [isCurrentChatRoute, workspaceSlug, c.activeSessionId, urlSession]);

  // A new chat has no URL of its own, so at compact widths its history entry
  // repeats the list's URL, marked as pushed from the list. Back closes the
  // draft and Forward reopens it; landing on that entry (reload, returning to
  // Chat) reopens it too.
  const chatPath = wsPaths.chat();
  useEffect(() => {
    if (!isSurfaceActive || !isCompact || !returnEntryPath) return;
    if (returnEntryPath(chatPath) === chatPath) setComposingNew(true);
    const syncDraftEntry = () => setComposingNew(returnEntryPath(chatPath) === chatPath);
    window.addEventListener("popstate", syncDraftEntry);
    return () => window.removeEventListener("popstate", syncDraftEntry);
  }, [isSurfaceActive, isCompact, returnEntryPath, chatPath]);

  // Browser Back can undo the list push before React observes its URL, so
  // urlSession never changes and the effect above never consumes the pending
  // selection. Drop it on any traversal so later rows stay selectable.
  useEffect(() => {
    const onTraversal = () => {
      pendingListSelection.current = null;
      steppedToList.current =
        window.location.pathname === chatPath &&
        !new URLSearchParams(window.location.search).has("session");
    };
    window.addEventListener("popstate", onTraversal);
    return () => window.removeEventListener("popstate", onTraversal);
  }, [chatPath]);

  const listCollapsed = useListColumnCollapsed();
  // Under Multica 1.0 the shell's toggle folds the outer sidebar, so the thread
  // list has a toggle of its own.
  const [v1HistoryOpen, setV1HistoryOpen] = useState(true);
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
  const [prevActiveSessionId, setPrevActiveSessionId] = useState<string | null>(
    c.activeSessionId,
  );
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
    sessionTransition?.sessionId === c.activeSessionId
      ? sessionTransition.direction
      : null;

  const openSession = (
    session: ChatSession,
    direction: ChatMessageEnterTransition,
    fromKeyboard: boolean,
  ) => {
    if (pendingListSelection.current) return;
    supersedeAgentIntent();
    if (session.id !== c.activeSessionId) {
      setSessionTransition({ sessionId: session.id, direction });
    }
    setComposingNew(false);
    if (
      isSurfaceActive &&
      isCompact &&
      pushWithReturnPath &&
      !c.activeSessionId &&
      !urlSession &&
      !urlAgent
    ) {
      // Let the URL commit before showing the conversation's Back button.
      pendingListSelection.current = { session, fromKeyboard };
      pushWithReturnPath(`${wsPaths.chat()}?session=${session.id}`);
      return;
    }
    if (fromKeyboard) c.handleSelectSessionFromKeyboard(session);
    else c.handleSelectSession(session);
  };
  const handleSelect = (session: ChatSession) => openSession(session, "fade", false);

  // Previous / Next chat: the chat above or below the open one in the list,
  // archived chats left out as the list leaves them out. The pane glides the
  // way the list moved, as it does when archiving advances.
  useChatSwitchShortcuts({
    scope: "page",
    enabled: isSurfaceActive,
    onStep: (step) => {
      const ordered = sortChatSessions(c.sessions.filter((s) => s.status !== "archived"));
      const targetId = stepChat(ordered.map((s) => s.id), c.activeSessionId, step);
      const target = ordered.find((s) => s.id === targetId);
      if (target) openSession(target, step === "next" ? "next" : "prev", true);
    },
  });

  // Previous / Next topic: the open chat's topics in the rail's order (All
  // messages, General, the open topics), whether or not the rail is showing.
  // From a closed topic, Next goes to All messages and Previous to the last
  // open topic. The cursor stays in, or moves to, the compose box.
  const { open: openTopics } = useChatTopics(c.activeSessionId, topicsEnabled);
  // Where the last step went, until the URL and the filter read from it catch
  // up: a quick second press counts from there, not from the topic still shown.
  const steppedToRef = useRef<{ filter: ChatTopicFilter } | null>(null);
  useEffect(() => {
    steppedToRef.current = null;
  }, [topicFilter, c.activeSessionId]);
  useChatSwitchShortcuts({
    scope: "page",
    enabled: isSurfaceActive && topicsEnabled && !!c.activeSessionId,
    actions: TOPIC_STEP_ACTIONS,
    onStep: (step) => {
      if (!c.activeSessionId) return;
      // stepChat takes ids; All messages (null) goes in as "".
      const ids = topicRailFilters(openTopics).map((filter) => filter ?? "");
      const from = steppedToRef.current ? steppedToRef.current.filter : topicFilter;
      const target = stepChat(ids, from ?? "", step);
      if (target === null) return;
      steppedToRef.current = { filter: target || null };
      requestComposerFocus(c.activeSessionId, "page", { fromKeyboard: true });
      setTopicFilter(target || null);
    },
  });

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

  // ⊕ in the list header. At compact widths the draft replaces the list, so it
  // gets a history entry of its own and Back returns to the list.
  const startNewChatFromList = (agent: Agent | null) => {
    const opensOverList =
      isSurfaceActive && isCompact && !c.activeSessionId && !urlSession && !urlAgent && !composingNew;
    startNewChat(agent);
    if (opensOverList) pushWithReturnPath?.(chatPath);
  };

  const changeProjectContext = (projectId: string | null) => {
    if (projectId === c.activeProjectId) return;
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

  // URL → new chat: `?agent=<id>` one-shot deep link.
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
      replace(wsPaths.chat());
      return;
    }
    if (c.agentsSettled) {
      consumedAgentIntent.current = urlAgent;
      toast.error(t(($) => $.page.agent_link_no_access));
      replace(wsPaths.chat());
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- consume when the URL param or the resolving agent list changes
  }, [isCurrentChatRoute, workspaceSlug, urlAgent, c.availableAgents, c.agentsSettled]);

  const newChatButton = (
    <NewChatButton
      agents={c.availableAgents}
      userId={c.user?.id}
      onStart={startNewChatFromList}
      side="bottom"
    />
  );

  const listHeader = (
    <PanelHeader as="h1" title={t(($) => $.page.title)} leading={<CollapsedNavTrigger />}>
      {newChatButton}
    </PanelHeader>
  );

  const listBody = (
    <div className="min-h-0 flex-1 px-2 py-1">
      <ChatThreadList
        sessions={c.sessions}
        agents={c.agents}
        agentsLoading={c.agentsLoading}
        activeSessionId={c.activeSessionId}
        onSelectSession={handleSelect}
        onArchive={handleArchive}
        onPrefetchSession={prefetchSession}
        scrollRestoration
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
    setComposingNew(false);
    // A conversation or new chat pushed over the list steps back to the list's
    // own entry; anything else clears in place.
    if (!backToReturnPath?.(chatPath)) c.setActiveSession(null);
  };

  const hasActiveWakeup =
    !!c.activeSessionId && c.wakeups.some((w) => w.status === "active");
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
      label={t(($) => $.page.title)}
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

  // The conversation below its header: the transcript, banners, queue and
  // composer. Beside the topics rail when the chat offers topics.
  const conversationBody = (
    <ChatConversationBody
      conversation={c.conversation}
      messageListScope={shownFilter}
      enterTransition={activeTransition}
      allowBodyFocusRedirect
      onNewChat={c.activeAgent ? () => startNewChat(c.activeAgent) : undefined}
      inputContextItems={contextItems}
      extraFocusRequest={composerFocus.focusRequest}
      appliedFocusRequest={composerFocus.appliedFocusRequest}
      onFocusRequestApplied={composerFocus.onFocusRequestApplied}
      onComposerDraftLoaded={composerFocus.onDraftLoaded}
      inputLeftAdornment={
        topicsEnabled && c.activeSessionId ? (
          <ChatTopicComposerChip
            sessionId={c.activeSessionId}
            target={composerTarget}
            onTargetChange={setComposerTarget}
            disabled={c.isSessionArchived}
          />
        ) : undefined
      }
      emptyState={
        c.activeSessionId &&
        shownFilter &&
        isEmptyTopicView({ topicsEnabled, topicFilter: shownFilter, session: c.currentSession }) ? (
          <div
            key={`${c.activeSessionId}:${shownFilter}`}
            aria-busy={c.messagesStale || undefined}
            className={cn(
              "flex min-h-0 flex-1 flex-col overflow-hidden transition-opacity duration-150 ease-ui-out motion-reduce:transition-none",
              c.messagesStale && "opacity-60",
            )}
          >
            <ChatTopicEmptyState sessionId={c.activeSessionId} filter={shownFilter} />
          </div>
        ) : (
          <div
            key={c.activeSessionId ?? "new"}
            className={cn("flex min-h-0 flex-1 flex-col overflow-hidden", emptyEnterClass)}
          >
            <EmptyState
              agent={c.activeAgent}
              hasSessions={c.sessions.length > 0}
              onPickPrompt={c.sendConversationStarter}
            />
          </div>
        )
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
      inputProjects={c.projects}
      inputProjectId={c.activeProjectId}
      inputProjectContextUnsupported={c.projectContextUnsupported}
      onInputProjectChange={changeProjectContext}
      inputIsProjectUpdating={c.isProjectUpdating}
    />
  );

  const conversation = (
    <div className="flex flex-1 flex-col min-h-0 @container">
      {c.currentSession ? (
        <ChatSessionHeader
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
          session={c.currentSession}
          agentLoading={c.agentsLoading}
          agent={c.activeAgent}
          onArchive={handleArchive}
          topicsControl={
            topicsEnabled ? (
              <ChatTopicsHeaderButton
                ref={topicsRail.buttonRef}
                sessionId={c.currentSession.id}
                open={topicsRail.open}
                onToggle={topicsRail.toggle}
              />
            ) : undefined
          }
        />
      ) : !isCompact && !effectiveListCollapsed && c.activeSessionId ? (
        // Keep the 48px header band reserved while the active session row
        // resolves from the sessions query so the message area never drops
        // down when metadata lands.
        <PageHeader leading={false} className="bg-background">
          {null}
        </PageHeader>
      ) : null}
      {topicsFlag ? (
        <ChatTopicsSplit
          controller={topicsRail}
          railLabel={t(($) => $.topics.rail_title)}
          rail={
            topicsEnabled && c.activeSessionId ? (
              <ChatTopicsRail
                sessionId={c.activeSessionId}
                filter={topicFilter}
                onFilterChange={setTopicFilter}
                onPick={pickTopic}
                onClose={() => topicsRail.setOpen(false, { returnFocus: true })}
                focusRequest={topicsRail.focusRequest}
                readOnly={c.isSessionArchived}
              />
            ) : null
          }
        >
          {conversationBody}
        </ChatTopicsSplit>
      ) : (
        conversationBody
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
        {noAgentPage ? (
          noAgentState
        ) : (
          <div className="flex min-h-0 flex-1 flex-col">{listBody}</div>
        )}
      </div>
    );
  }

  // -- Desktop: list column + conversation -----------------------------------
  const hasTarget = !!c.activeSessionId || composingNew;
  const conversationStage = (
    <div className="flex h-full min-h-0 min-w-0 flex-1 flex-col">
      {effectiveListCollapsed && !c.currentSession ? (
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
                actorType="agent"
                actorId={c.activeAgent.id}
                size="sm"
                profileLink={false}
                showStatusDot
              />
              <span className="truncate text-body font-medium text-foreground">
                {c.activeAgent.name}
              </span>
            </div>
          ) : (
            <div className="flex-1" />
          )}
          {newChatButton}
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
        <WindowTitleBarProvider value={detailTitleBar}>
          {conversationStage}
        </WindowTitleBarProvider>
      ) : (
        conversationStage
      )}
    </div>
  );
}

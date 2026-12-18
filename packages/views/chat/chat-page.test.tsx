// @vitest-environment jsdom

import { StrictMode, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { describe, it, expect, vi, afterEach, beforeEach } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { useAppearanceStore } from "@multica/core/appearance";
import { configureShortcutPlatform } from "@multica/core/shortcuts";
import { configStore } from "@multica/core/config";
import { CHAT_TOPICS_FLAG } from "@multica/core/feature-flags";
import type { Agent } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import { SidebarProvider } from "@multica/ui/components/ui/sidebar";
import enCommon from "../locales/en/common.json";
import enChat from "../locales/en/chat.json";
import { AppShellProvider } from "../layout/app-shell-context";
import {
  NavigationProvider,
  type NavigationAdapter,
} from "../navigation";

const TEST_RESOURCES = { en: { common: enCommon, chat: enChat } };

const lastMessageListProps = vi.hoisted(() => ({
  current: null as null | {
    revealKey?: string | null;
    enterTransition?: string | null;
    onNewChat?: () => void;
  },
}));
const mockArchiveOutcome = vi.hoisted(() => ({
  current: { moved: false } as
    | { moved: false }
    | { moved: true; targetSessionId: string; direction: "next" | "prev" }
    | { moved: true; targetSessionId: null; direction: null },
}));
const mockHasMessages = vi.hoisted(() => ({ current: false }));
// The controller's topic filter and the filter of the messages it returns:
// they differ while the new filter's first page loads (stale placeholder).
const mockMessages = vi.hoisted(() => ({
  topicFilter: null as string | null,
  messagesFilter: null as string | null,
  stale: false,
  listMounts: 0,
  topicsEnabled: false,
}));
// Where merged topics of the open chat went (source id to target id).
const mockTopicMerges = vi.hoisted(() => ({ current: {} as Record<string, string> }));
// The chat's draft each composer focus landed in.
const mockComposerFocuses = vi.hoisted(() => ({ current: [] as (string | null)[] }));
// The open chat's open topics, in rail order, for Previous / Next topic.
const mockOpenTopics = vi.hoisted(() => ({ current: [] as { id: string; status: string }[] }));
const mockAdvanceSelectionAfterArchive = vi.hoisted(() =>
  vi.fn(() => {
    const outcome = mockArchiveOutcome.current;
    if (outcome.moved) mockSetActiveSession(outcome.targetSessionId);
    return outcome;
  }),
);
const mockArchiveSession = vi.hoisted(() => vi.fn());
const mockSelectSession = vi.hoisted(() => vi.fn());
const mockSelectFromKeyboard = vi.hoisted(() => vi.fn());

// These tests target the page-level URL wiring (`?agent=` / `?session=`), so
// the conversation internals are stubbed and the controller is replaced with
// a ref-driven fake the tests can steer. The thread-list stub stays
// interactive: selecting a thread is the user action that must supersede a
// pending `?agent=` intent.
vi.mock("./components/chat-message-list", async () => {
  const { useEffect } = await import("react");
  return {
    ChatMessageList: ({
      revealKey,
      enterTransition,
      onNewChat,
      stale,
    }: {
      revealKey?: string | null;
      enterTransition?: string | null;
      onNewChat?: () => void;
      stale?: boolean;
    }) => {
      lastMessageListProps.current = { revealKey, enterTransition, onNewChat };
      useEffect(() => {
        mockMessages.listMounts += 1;
      }, []);
      return (
        <div
          data-testid="chat-message-list"
          data-reveal-key={revealKey ?? ""}
          data-enter-transition={enterTransition ?? ""}
          data-stale={stale ? "true" : "false"}
        >
          chat-message-list
        </div>
      );
    },
    ChatMessageSkeleton: () => <div>chat-message-skeleton</div>,
  };
});
// Keeps the part of ChatInput's contract the page's focus wiring relies on: it
// reports the draft it holds and focuses once per non-zero request.
vi.mock("./components/chat-input", async () => {
  const { useEffect } = await import("react");
  return {
    ChatInput: ({
      focusRequest,
      onFocusRequestApplied,
      onDraftLoaded,
    }: {
      focusRequest?: number;
      onFocusRequestApplied?: (request: number) => void;
      onDraftLoaded?: (draftKey: string | null) => void;
    }) => {
      const draftKey = storeRef.current.activeSessionId;
      useEffect(() => {
        if (!focusRequest) return;
        mockComposerFocuses.current.push(draftKey);
        onFocusRequestApplied?.(focusRequest);
        // eslint-disable-next-line react-hooks/exhaustive-deps -- once per request, as ChatInput
      }, [focusRequest]);
      useEffect(() => {
        onDraftLoaded?.(draftKey);
      }, [draftKey, onDraftLoaded]);
      return <div>chat-input</div>;
    },
  };
});
// The rail's own behavior is tested in chat-topics-rail.test.tsx. Here it is
// its two ways of moving the filter: a picked row, and the view following it.
vi.mock("./components/chat-topics-rail", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./components/chat-topics-rail")>()),
  ChatTopicsHeaderButton: () => null,
  ChatTopicsSplit: ({ rail, children }: { rail: ReactNode; children: ReactNode }) => (
    <>
      {children}
      {rail}
    </>
  ),
  ChatTopicsRail: ({
    onPick,
    onFilterChange,
  }: {
    onPick: (filter: string | null) => void;
    onFilterChange: (filter: string | null) => void;
  }) => (
    <>
      <button type="button" onClick={() => onPick("t1")}>
        pick-topic
      </button>
      <button type="button" onClick={() => onFilterChange("t2")}>
        follow-topic
      </button>
    </>
  ),
}));
vi.mock("./components/chat-topic-composer-chip", () => ({ ChatTopicComposerChip: () => null }));
vi.mock("./components/use-chat-topics", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./components/use-chat-topics")>()),
  useChatTopics: () => ({
    topics: mockOpenTopics.current,
    open: mockOpenTopics.current,
    closed: [],
    isLoading: false,
  }),
  useChatTopicMerges: () => mockTopicMerges.current,
}));
const mockChatContextItems = vi.hoisted(() => vi.fn(() => []));
vi.mock("./components/use-chat-context-items", () => ({
  useChatContextItems: mockChatContextItems,
}));
vi.mock("./components/chat-thread-list", () => ({
  ChatThreadList: ({
    activeSessionId,
    onSelectSession,
    onArchive,
  }: {
    activeSessionId: string | null;
    onSelectSession: (s: { id: string; agent_id: string }) => void;
    onArchive: (s: { id: string; agent_id: string }) => void;
  }) => (
    <div>
      <button
        type="button"
        onClick={() => onSelectSession({ id: "session-9", agent_id: "agent-9" })}
      >
        select-thread
      </button>
      <button
        type="button"
        onClick={() => onSelectSession({ id: "session-10", agent_id: "agent-9" })}
      >
        select-other-thread
      </button>
      <button
        type="button"
        onClick={() =>
          onArchive({ id: activeSessionId ?? "session-1", agent_id: "agent-1" })
        }
      >
        archive-active-thread
      </button>
    </div>
  ),
}));
const mockSessions = vi.hoisted(() => ({
  current: [] as {
    id: string;
    agent_id: string;
    status?: string;
    pinned?: boolean;
    updated_at?: string;
    last_message?: null;
  }[],
}));
const mockCurrentSession = vi.hoisted(() => ({
  current: null as { id: string; agent_id: string } | null,
}));

vi.mock("./components/chat-session-header", () => ({
  ChatSessionHeader: ({
    session,
    onArchive,
  }: {
    session: { id: string; agent_id: string };
    onArchive?: (s: { id: string; agent_id: string }) => void;
  }) => (
    <div>
      <span>chat-session-header</span>
      {onArchive && (
        <button type="button" onClick={() => onArchive(session)}>
          archive-from-header
        </button>
      )}
    </div>
  ),
}));
vi.mock("./components/chat-wakeups", () => ({
  ChatWakeupStrip: () => null,
  useChatWakeups: () => [],
}));
vi.mock("./components/chat-empty-state", () => ({
  EmptyState: () => <div>chat-empty-state</div>,
}));
vi.mock("./components/new-chat-button", () => ({
  NewChatButton: ({ agents, onStart }: { agents: unknown[]; onStart: (a: unknown) => void }) => (
    <button type="button" onClick={() => onStart(agents[0] ?? null)}>
      new-chat-button
    </button>
  ),
}));
vi.mock("./components/offline-banner", () => ({
  OfflineBanner: () => null,
}));
vi.mock("./components/no-agent-banner", () => ({
  NoAgentBanner: () => null,
}));
vi.mock("../common/app-requests", () => ({
  ChatAppRequests: () => null,
}));
vi.mock("../common/app-requests", () => ({
  ChatAppRequests: () => null,
}));
vi.mock("./components/archived-agent-banner", () => ({
  ArchivedAgentBanner: () => null,
}));
// Same width-driven layout mock the inbox page tests use: the deep-link tests
// all want the desktop two-pane layout, the breakpoint tests at the bottom set
// their own width.
// iPhone Duo's inner screen: 669px wide held upright, 951px held sideways.
const FOLD_INNER_PORTRAIT = 669;
const FOLD_INNER_LANDSCAPE = 951;
const TABLET = 768;
const DESKTOP = 1440;
const layout = vi.hoisted(() => ({ width: 1440 }));
vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsMobile: () => layout.width < 768,
  useIsCompact: () => layout.width < 768,
}));
vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));
vi.mock("../common/actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="actor-avatar" />,
}));
vi.mock("@multica/core/paths", () => ({
  spaceForPath: () => "chat",
  useCurrentWorkspace: () => ({ id: "ws-1", slug: "acme" }),
  useRequiredWorkspaceSlug: () => "acme",
  useWorkspacePaths: () => ({
    chat: () => "/acme/chat",
    chatSession: (id: string) => `/acme/chat?session=${id}`,
    chatTopic: (id: string, topic: string) => `/acme/chat?session=${id}&topic=${topic}`,
  }),
}));
const platformWorkspace = vi.hoisted(() => ({ slug: "acme" }));
vi.mock("@multica/core/platform", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/platform")>()),
  getCurrentSlug: () => platformWorkspace.slug,
}));

// The store mock is REACTIVE like real Zustand: setActiveSession replaces the
// snapshot and notifies subscribers, and the controller mock subscribes via
// useSyncExternalStore. A plain mutable ref would let React bail out of
// committing the post-effect re-render (no React state changed), leaving the
// DOM frozen on the first commit — which silently hides exactly the class of
// bug the StrictMode regression below exists to catch.
interface MockChatStore {
  activeSessionId: string | null;
  composerFocusRequest?: {
    id: number;
    sessionId: string;
    surface: string;
    fromKeyboard?: boolean;
  } | null;
  requestComposerFocus?: (
    sessionId: string,
    surface: string,
    options?: { fromKeyboard?: boolean },
  ) => void;
  dropComposerFocusRequest?: (id: number) => void;
}
const storeRef = vi.hoisted(() => ({
  current: { activeSessionId: null } as MockChatStore,
}));
const storeListeners = vi.hoisted(() => new Set<() => void>());
const availableAgentsRef = vi.hoisted(() => ({ current: [] as Agent[] }));
const agentsSettledRef = vi.hoisted(() => ({ current: true }));
const mockStartNewChat = vi.hoisted(() => vi.fn());
const mockToastError = vi.hoisted(() => vi.fn());
const mockSetActiveSession = vi.hoisted(() =>
  vi.fn((id: string | null) => {
    storeRef.current = { ...storeRef.current, activeSessionId: id };
    storeListeners.forEach((l) => l());
  }),
);
const subscribeToStore = vi.hoisted(() => (cb: () => void) => {
  storeListeners.add(cb);
  return () => storeListeners.delete(cb);
});

vi.mock("sonner", () => ({
  toast: { success: vi.fn(), error: mockToastError },
}));

vi.mock("@multica/core/chat", () => ({
  useChatStore: Object.assign(
    (selector?: (s: MockChatStore) => unknown) =>
      selector ? selector(storeRef.current) : storeRef.current,
    { getState: () => storeRef.current },
  ),
}));

vi.mock("./components/use-chat-controller", async () => {
  const { useSyncExternalStore } = await import("react");
  return {
    useChatController: () => {
      const activeSessionId = useSyncExternalStore(
        subscribeToStore,
        () => storeRef.current,
      ).activeSessionId;
      const activeAgent = availableAgentsRef.current[0] ?? null;
      const handleSend = vi.fn();
      const handleStop = vi.fn();
      const handleRestoreDraftApplied = vi.fn();
      const handleConversationStarterApplied = vi.fn();
      const sendConversationStarter = vi.fn();
      const handleDraftInsertApplied = vi.fn();
      const insertIntoDraft = vi.fn();
      const fetchOlderMessages = vi.fn();
      const conversation = {
        wsId: "ws-1",
        user: { id: "user-1" },
        sessionId: activeSessionId,
        agent: activeAgent,
        isActive: true,
        isReadOnly: false,
        noAgent: false,
        isAgentArchived: false,
        isAgentAccessRevoked: false,
        isAgentRuntimeBound: true,
        isAgentRuntimeRequired: false,
        availability: "online" as const,
        statusBannerKind: null,
        slashSkills: [],
        canSend: true,
        inputDisabled: false,
        inputNoAgent: false,
        uploadEnabled: true,
        messages: [],
        visibleMessages: [],
        pendingTask: null,
        pendingTaskLoading: false,
        pendingTaskId: null,
        isRunning: false,
        canStopInFlightSend: false,
        allowSubmitWhileRunning: false,
        canSteerWhileRunning: undefined,
        hasOrderedFollowUps: false,
        showSkeleton: false,
        hasMessages: mockHasMessages.current,
        hasOlderMessages: false,
        isFetchingOlderMessages: false,
        fetchOlderMessages,
        messagesStale: mockMessages.stale,
        wakeups: [],
        inputRef: { current: null },
        queuedTasks: [],
        displayQueuedTasks: [],
        isRestoringQueuedEdit: false,
        restoreDraftRequest: null,
        restoreDeferredMessage: undefined,
        handleRestoreDraftApplied,
        draftKeyOverride: undefined,
        editorKeyOverride: undefined,
        focusInputRequest: 0,
        requestInputFocus: vi.fn(),
        conversationStarterRequest: null,
        handleConversationStarterApplied,
        sendConversationStarter,
        draftInsertRequest: null,
        handleDraftInsertApplied,
        insertIntoDraft,
        handleSend,
        handleStop,
        cancelChatTask: vi.fn(),
        handleSendQueuedTaskNow: vi.fn(),
        handleEditQueuedTask: vi.fn(),
        handleUpdateQueuedTask: vi.fn(async () => true),
        handleMoveQueuedTask: vi.fn(),
        handleRemoveQueuedTask: vi.fn(),
        handleClearQueuedTasks: vi.fn(),
      };
      return {
        conversation,
        wsId: "ws-1",
        user: { id: "user-1" },
        agents: availableAgentsRef.current,
        availableAgents: availableAgentsRef.current,
        agentsSettled: agentsSettledRef.current,
        sessions: mockSessions.current,
        projects: [],
        activeSessionId,
        selectedAgentId: null,
        activeProjectId: null,
        projectContextUnsupported: false,
        isProjectUpdating: false,
        currentSession: mockCurrentSession.current,
        isSessionArchived: false,
        isAgentArchived: false,
        isAgentAccessRevoked: false,
        isAgentRuntimeBound: true,
        activeAgent,
        slashSkills: [],
        noAgent: false,
        availability: "online",
        messages: [],
        pendingTask: null,
        pendingTaskLoading: false,
        pendingTaskId: null,
        showSkeleton: false,
        hasMessages: mockHasMessages.current,
        hasOlderMessages: false,
        isFetchingOlderMessages: false,
        fetchOlderMessages,
        wakeups: [],
        restoreDraftRequest: null,
        handleRestoreDraftApplied,
        focusInputRequest: 0,
        conversationStarterRequest: null,
        handleConversationStarterApplied,
        sendConversationStarter,
        draftInsertRequest: null,
        handleDraftInsertApplied,
        insertIntoDraft,
        handleSend,
        handleStop,
        handleSendQueuedTaskNow: vi.fn(),
        handleEditQueuedTask: vi.fn(),
        handleUpdateQueuedTask: vi.fn(async () => true),
        handleMoveQueuedTask: vi.fn(),
        handleRemoveQueuedTask: vi.fn(),
        handleClearQueuedTasks: vi.fn(),
        topicsEnabled: mockMessages.topicsEnabled,
        topicFilter: mockMessages.topicFilter,
        messagesFilter: mockMessages.messagesFilter,
        messagesStale: mockMessages.stale,
        uploadEnabled: true,
        handleNewChat: vi.fn(),
        handleStartNewChat: mockStartNewChat,
        handleSelectAgent: vi.fn(),
        handleSelectSession: mockSelectSession,
        handleSelectSessionFromKeyboard: mockSelectFromKeyboard,
        handleProjectChange: vi.fn(),
        advanceSelectionAfterArchive: mockAdvanceSelectionAfterArchive,
        archiveSession: mockArchiveSession,
        setActiveSession: mockSetActiveSession,
        setSelectedAgentId: vi.fn(),
      };
    },
  };
});

import { ChatPage } from "./chat-page";

const agent: Agent = {
  id: "agent-1",
  workspace_id: "ws-1",
  runtime_id: "runtime-1",
  name: "Lambda",
  description: "",
  avatar_url: null,
  runtime_mode: "local",
  runtime_config: {},
  custom_args: [],
  visibility: "workspace",
  permission_mode: "public_to",
  invocation_targets: [{ target_type: "workspace", target_id: null }],
  status: "idle",
  max_concurrent_tasks: 1,
  model: "",
  owner_id: "user-2",
  skills: [],
  created_at: "2026-05-28T00:00:00Z",
  updated_at: "2026-05-28T00:00:00Z",
  archived_at: null,
  archived_by: null,
};

const NO_ACCESS_MSG = "You don't have access to chat with this agent.";

function renderPage(
  search: string,
  {
    strict = false,
    entry = null,
    v1 = false,
  }: { strict?: boolean; entry?: string | null; v1?: boolean } = {},
) {
  const pushWithReturnPath = vi.fn();
  const backToReturnPath = vi.fn((_path: string) => false);
  // What the adapter reports for the current history entry (see
  // NavigationAdapter.returnEntryPath); tests move it to model Back/Forward.
  const returnEntryPath = vi.fn((_from: string): string | null => entry);
  const replaceReturnEntry = vi.fn((_path: string) => false);
  const replace = vi.fn();
  let navigation: NavigationAdapter = {
    push: vi.fn(),
    pushWithReturnPath,
    backToReturnPath,
    returnEntryPath,
    replaceReturnEntry,
    replace,
    back: vi.fn(),
    pathname: "/acme/chat",
    searchParams: new URLSearchParams(search),
    hash: "",
    getShareableUrl: (path) => path,
  };
  // A fresh element per render — reusing one element object lets React bail
  // out of re-rendering, which would make the rerender-based tests vacuous.
  // ChatPage reads the client-only quick-actions pending marker via useQuery,
  // so the page needs a QueryClient like it has in the real app shell.
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const makeUi = () => {
    const page = (
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <NavigationProvider value={navigation}>
            {v1 ? (
              <SidebarProvider>
                <AppShellProvider v1Enabled>
                  <ChatPage />
                </AppShellProvider>
              </SidebarProvider>
            ) : (
              <ChatPage />
            )}
          </NavigationProvider>
        </I18nProvider>
      </QueryClientProvider>
    );
    return strict ? <StrictMode>{page}</StrictMode> : page;
  };
  const view = render(makeUi());
  return {
    pushWithReturnPath,
    backToReturnPath,
    returnEntryPath,
    replaceReturnEntry,
    replace,
    rerender: (
      { pathname, search }: { pathname?: string; search?: string } = {},
    ) => {
      navigation = {
        ...navigation,
        pathname: pathname ?? navigation.pathname,
        searchParams:
          search === undefined ? navigation.searchParams : new URLSearchParams(search),
      };
      view.rerender(makeUi());
    },
    unmount: () => view.unmount(),
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  storeRef.current = { activeSessionId: null };
  storeListeners.clear();
  availableAgentsRef.current = [agent];
  agentsSettledRef.current = true;
  platformWorkspace.slug = "acme";
  layout.width = DESKTOP;
  lastMessageListProps.current = null;
  mockArchiveOutcome.current = { moved: false };
  mockHasMessages.current = false;
  Object.assign(mockMessages, { topicFilter: null, messagesFilter: null, stale: false, listMounts: 0, topicsEnabled: false });
  mockOpenTopics.current = [];
  mockTopicMerges.current = {};
  mockComposerFocuses.current = [];
  mockCurrentSession.current = null;
  mockSessions.current = [];
  mockSelectFromKeyboard.mockImplementation((session: { id: string }) => {
    mockSetActiveSession(session.id);
  });
});

describe("ChatPage URL synchronization", () => {
  it("keeps the compact list in history when a user opens a conversation", () => {
    layout.width = FOLD_INNER_PORTRAIT;
    mockSelectSession.mockImplementationOnce(({ id }: { id: string }) => {
      mockSetActiveSession(id);
    });
    const { pushWithReturnPath, replace, rerender } = renderPage("", { strict: true });
    const row = () => screen.queryByRole("button", { name: "select-thread" });

    fireEvent.click(screen.getByRole("button", { name: "select-thread" }));

    expect(pushWithReturnPath).toHaveBeenCalledExactlyOnceWith("/acme/chat?session=session-9");
    expect(replace).not.toHaveBeenCalled();
    // The browser may still be committing the push. Keep the list visible
    // until then so the conversation's Back button has a history entry to pop.
    expect(row()).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "select-other-thread" }));
    rerender({ search: "session=session-9" });
    expect(row()).not.toBeInTheDocument();

    rerender({ search: "" }); // Browser Back
    expect(row()).toBeInTheDocument();
    rerender({ search: "session=session-9" }); // Browser Forward
    expect(row()).not.toBeInTheDocument();
    expect(pushWithReturnPath).toHaveBeenCalledTimes(1);
    expect(replace).not.toHaveBeenCalled();
  });

  it("returns to the list entry when a conversation opened from it is closed", () => {
    layout.width = FOLD_INNER_PORTRAIT;
    mockSessions.current = [{ id: "session-9", agent_id: "agent-9" }];
    mockSelectSession.mockImplementationOnce(({ id }: { id: string }) => {
      mockSetActiveSession(id);
    });
    const { backToReturnPath, replace, rerender } = renderPage("", { strict: true });
    fireEvent.click(screen.getByRole("button", { name: "select-thread" }));
    rerender({ search: "session=session-9" });
    // The conversation entry was pushed from the list, so the adapter can
    // consume it instead of replacing it with a second list entry.
    backToReturnPath.mockReturnValue(true);

    // Archive and delete leave the conversation by clearing it.
    act(() => mockSetActiveSession(null));

    expect(backToReturnPath).toHaveBeenCalledWith("/acme/chat");
    expect(replace).not.toHaveBeenCalled();
    rerender({ search: "" }); // The traversal commits on the list entry.
    expect(screen.getByRole("button", { name: "select-thread" })).toBeInTheDocument();
    expect(replace).not.toHaveBeenCalled();
  });

  it("normalizes a dangling conversation entry in place after Forward", () => {
    layout.width = FOLD_INNER_PORTRAIT;
    mockSessions.current = [{ id: "session-9", agent_id: "agent-9" }];
    mockSelectSession.mockImplementationOnce(({ id }: { id: string }) => {
      mockSetActiveSession(id);
    });
    const { backToReturnPath, replace, rerender } = renderPage("", { strict: true });
    fireEvent.click(screen.getByRole("button", { name: "select-thread" }));
    rerender({ search: "session=session-9" });
    backToReturnPath.mockReturnValue(true);
    act(() => mockSetActiveSession(null)); // Delete
    rerender({ search: "" });

    // The delete settles, then Forward restores the deleted conversation's
    // entry and the controller clears it as dangling.
    mockSessions.current = [];
    rerender({ search: "session=session-9" });
    expect(storeRef.current.activeSessionId).toBe("session-9");
    backToReturnPath.mockClear();
    act(() => mockSetActiveSession(null));

    expect(backToReturnPath).not.toHaveBeenCalled();
    expect(replace).toHaveBeenCalledExactlyOnceWith("/acme/chat");
  });

  it("replaces the URL when the closed conversation was not opened from the list", () => {
    layout.width = FOLD_INNER_PORTRAIT;
    mockSessions.current = [{ id: "session-1", agent_id: "agent-1" }];
    const { backToReturnPath, replace } = renderPage("session=session-1");

    act(() => mockSetActiveSession(null));

    expect(backToReturnPath).toHaveBeenCalledWith("/acme/chat");
    expect(replace).toHaveBeenCalledWith("/acme/chat");
  });

  it.each([
    { width: FOLD_INNER_PORTRAIT, shown: null },
    { width: DESKTOP, shown: "session-1" },
  ])("shows $shown after stepping back to the bare 1.0 entry at $width px", ({ width, shown }) => {
    layout.width = width;
    window.history.replaceState(null, "", "/acme/chat");
    storeRef.current = { activeSessionId: "session-1" };
    const { replace, rerender } = renderPage("session=session-1", { v1: true });

    act(() => window.dispatchEvent(new PopStateEvent("popstate")));
    rerender({ search: "" });

    expect(storeRef.current.activeSessionId).toBe(shown);
    if (shown) expect(replace).toHaveBeenCalledExactlyOnceWith(`/acme/chat?session=${shown}`);
    else expect(replace).not.toHaveBeenCalled();
  });

  it("keeps the way back to the list when the conversation switches", () => {
    layout.width = FOLD_INNER_PORTRAIT;
    const { replaceReturnEntry, replace } = renderPage("session=session-1");
    replaceReturnEntry.mockReturnValue(true);

    act(() => mockSetActiveSession("session-2"));

    expect(replaceReturnEntry).toHaveBeenCalledExactlyOnceWith("/acme/chat?session=session-2");
    expect(replace).not.toHaveBeenCalled();
  });

  it("replaces the URL when the entry has no way back to keep", () => {
    const { replaceReturnEntry, replace } = renderPage("session=session-1");

    act(() => mockSetActiveSession("session-2"));

    expect(replaceReturnEntry).toHaveBeenCalledWith("/acme/chat?session=session-2");
    expect(replace).toHaveBeenCalledExactlyOnceWith("/acme/chat?session=session-2");
  });

  it("gives a new chat opened from the compact list its own history entry", () => {
    layout.width = FOLD_INNER_PORTRAIT;
    const { pushWithReturnPath, returnEntryPath } = renderPage("", { strict: true });
    const row = () => screen.queryByRole("button", { name: "select-thread" });

    fireEvent.click(screen.getByRole("button", { name: "new-chat-button" }));
    expect(pushWithReturnPath).toHaveBeenCalledExactlyOnceWith("/acme/chat");
    expect(row()).not.toBeInTheDocument();

    // Back lands on the list's entry: the draft closes.
    act(() => window.dispatchEvent(new PopStateEvent("popstate")));
    expect(row()).toBeInTheDocument();

    // Forward returns to the draft's entry, which repeats the list's URL.
    returnEntryPath.mockReturnValue("/acme/chat");
    act(() => window.dispatchEvent(new PopStateEvent("popstate")));
    expect(row()).not.toBeInTheDocument();
  });

  it("keeps the way back to the list when a new chat starts inside a conversation", () => {
    layout.width = FOLD_INNER_PORTRAIT;
    mockHasMessages.current = true;
    mockSessions.current = [{ id: "session-1", agent_id: "agent-1" }];
    mockStartNewChat.mockImplementationOnce(() => mockSetActiveSession(null));
    const { backToReturnPath, replaceReturnEntry, replace } = renderPage("session=session-1");
    backToReturnPath.mockReturnValue(true);
    replaceReturnEntry.mockReturnValue(true);

    // "Start new chat" on a failed reply.
    act(() => lastMessageListProps.current?.onNewChat?.());

    expect(replaceReturnEntry).toHaveBeenCalledExactlyOnceWith("/acme/chat");
    expect(backToReturnPath).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: "select-thread" })).not.toBeInTheDocument();
  });

  it("reopens a new chat when the page lands on its entry", () => {
    layout.width = FOLD_INNER_PORTRAIT;

    renderPage("", { entry: "/acme/chat" });

    expect(screen.queryByRole("button", { name: "select-thread" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Chat" })).toBeInTheDocument();
  });

  it("shows the list on an entry pushed for a conversation, not a new chat", () => {
    layout.width = FOLD_INNER_PORTRAIT;

    renderPage("", { entry: "/acme/chat?session=session-9" });

    expect(screen.getByRole("button", { name: "select-thread" })).toBeInTheDocument();
  });

  it("does not push a new chat on desktop", () => {
    const { pushWithReturnPath } = renderPage("");

    fireEvent.click(screen.getByRole("button", { name: "new-chat-button" }));

    expect(pushWithReturnPath).not.toHaveBeenCalled();
  });

  it("returns a new chat's back bar to the list entry it was pushed from", () => {
    layout.width = FOLD_INNER_PORTRAIT;
    const { backToReturnPath } = renderPage("");
    fireEvent.click(screen.getByRole("button", { name: "new-chat-button" }));
    backToReturnPath.mockReturnValue(true);
    mockSetActiveSession.mockClear();

    fireEvent.click(screen.getByRole("button", { name: "Chat" }));

    expect(backToReturnPath).toHaveBeenCalledWith("/acme/chat");
    expect(mockSetActiveSession).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "select-thread" })).toBeInTheDocument();
  });

  it("accepts another row after browser Back undoes a pending list selection", () => {
    layout.width = FOLD_INNER_PORTRAIT;
    const { pushWithReturnPath } = renderPage("", { strict: true });
    fireEvent.click(screen.getByRole("button", { name: "select-thread" }));

    // Back lands on the list before React ever observes `?session=session-9`.
    act(() => {
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    fireEvent.click(screen.getByRole("button", { name: "select-other-thread" }));

    expect(pushWithReturnPath).toHaveBeenLastCalledWith("/acme/chat?session=session-10");
    expect(pushWithReturnPath).toHaveBeenCalledTimes(2);
  });

  it.each(["/globex/issues", "/acme/issues"])(
    "does not redirect back to chat when the retained page observes %s",
    (pathname) => {
      const { replace, rerender } = renderPage("session=session-1");
      expect(storeRef.current.activeSessionId).toBe("session-1");
      expect(mockChatContextItems).toHaveBeenLastCalledWith("ws-1", true);
      mockSetActiveSession.mockClear();

      // App Router can retain the outgoing page after the shared navigation
      // adapter has already published the destination URL.
      rerender({ pathname, search: "" });

      expect(mockChatContextItems).toHaveBeenLastCalledWith("ws-1", false);
      expect(replace).not.toHaveBeenCalled();
      expect(mockSetActiveSession).not.toHaveBeenCalled();
    },
  );

  it.each([null, "session-3"])(
    "does not write the rehydrated session %s into the outgoing workspace's URL",
    (sessionId) => {
      const { replace, rerender } = renderPage("session=session-1");
      rerender({ pathname: "/globex/issues" });
      mockSetActiveSession.mockClear();
      replace.mockClear();

      act(() => {
        mockSetActiveSession(sessionId);
      });

      expect(storeRef.current.activeSessionId).toBe(sessionId);
      expect(mockSetActiveSession).toHaveBeenCalledTimes(1);
      expect(replace).not.toHaveBeenCalled();
    },
  );

  it.each([null, "session-3"])(
    "ignores rehydration to %s before the destination pathname commits",
    (sessionId) => {
      const { replace } = renderPage("session=session-1");
      mockSetActiveSession.mockClear();

      // The incoming layout can rehydrate the shared store while the
      // outgoing page's navigation adapter still reports /acme/chat.
      platformWorkspace.slug = "globex";
      act(() => {
        mockSetActiveSession(sessionId);
      });

      expect(storeRef.current.activeSessionId).toBe(sessionId);
      expect(mockSetActiveSession).toHaveBeenCalledTimes(1);
      expect(replace).not.toHaveBeenCalled();
    },
  );

  it("resumes synchronization when returning to the same chat URL", () => {
    const { replace, rerender } = renderPage("session=session-1");
    rerender({ pathname: "/globex/issues", search: "session=session-1" });
    act(() => {
      mockSetActiveSession("session-2");
    });
    replace.mockClear();
    mockSetActiveSession.mockClear();

    rerender({ pathname: "/acme/chat" });

    expect(mockSetActiveSession).toHaveBeenCalledWith("session-1");
    expect(storeRef.current.activeSessionId).toBe("session-1");
    expect(replace).not.toHaveBeenCalled();
  });

  it("mirrors thread selection and clearing while the chat route is current", () => {
    const { replace } = renderPage("session=session-1");

    act(() => {
      mockSetActiveSession("session-2");
    });
    expect(replace).toHaveBeenLastCalledWith("/acme/chat?session=session-2");

    act(() => {
      mockSetActiveSession(null);
    });
    expect(replace).toHaveBeenLastCalledWith("/acme/chat");
  });

  it.each(["pathname", "rehydration"])(
    "does not consume a pending agent link after workspace switching starts via %s",
    (transition) => {
      availableAgentsRef.current = [];
      agentsSettledRef.current = false;
      const { replace, rerender } = renderPage("agent=agent-1");

      availableAgentsRef.current = [agent];
      agentsSettledRef.current = true;
      if (transition === "rehydration") platformWorkspace.slug = "globex";
      rerender({
        pathname: transition === "pathname" ? "/globex/chat" : "/acme/chat",
      });

      expect(mockStartNewChat).not.toHaveBeenCalled();
      expect(mockToastError).not.toHaveBeenCalled();
      expect(replace).not.toHaveBeenCalled();
    },
  );
});

describe("ChatPage ?agent= deep link", () => {
  it("starts a new chat with the linked agent and strips the param", () => {
    const { replace } = renderPage("agent=agent-1");
    expect(mockStartNewChat).toHaveBeenCalledTimes(1);
    expect(mockStartNewChat).toHaveBeenCalledWith(agent);
    expect(replace).toHaveBeenCalledWith("/acme/chat");
    // composingNew opened the conversation pane instead of the neutral prompt.
    expect(screen.getByText("chat-input")).toBeInTheDocument();
  });

  it("consumes the intent only once even while the param is still in the URL", () => {
    // navigation.replace is async in real adapters — the param outlives the
    // consuming render. The real controller also allocates a fresh
    // availableAgents array every render (it filters), so the effect re-runs;
    // only the consumed-intent guard stops a second chat from starting.
    const { rerender } = renderPage("agent=agent-1");
    availableAgentsRef.current = [agent];
    rerender();
    expect(mockStartNewChat).toHaveBeenCalledTimes(1);
  });

  it("stays pending without a toast while the agent/member queries load", () => {
    availableAgentsRef.current = [];
    agentsSettledRef.current = false;
    const { replace } = renderPage("agent=agent-1");
    expect(mockStartNewChat).not.toHaveBeenCalled();
    expect(mockToastError).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalled();
  });

  it("waits for the agent list to resolve before consuming the intent", () => {
    availableAgentsRef.current = [];
    agentsSettledRef.current = false;
    const { replace, rerender } = renderPage("agent=agent-1");
    expect(mockStartNewChat).not.toHaveBeenCalled();
    availableAgentsRef.current = [agent];
    agentsSettledRef.current = true;
    rerender();
    expect(mockStartNewChat).toHaveBeenCalledWith(agent);
    expect(replace).toHaveBeenCalledWith("/acme/chat");
  });

  it("toasts and strips the param once the list settles without the agent", () => {
    // Revoked access, archived agent, or a bad id: a settled miss must
    // explain itself and consume the intent so a later refetch that surfaces
    // the agent cannot auto-start a chat without a fresh click.
    const { replace, rerender } = renderPage("agent=other-agent");
    expect(mockStartNewChat).not.toHaveBeenCalled();
    expect(mockToastError).toHaveBeenCalledWith(NO_ACCESS_MSG);
    expect(replace).toHaveBeenCalledWith("/acme/chat");
    expect(screen.queryByText("chat-input")).not.toBeInTheDocument();
    rerender();
    expect(mockToastError).toHaveBeenCalledTimes(1);
  });

  it("lets an explicit thread selection supersede a still-pending intent", () => {
    // Deferred-intent race (review P1): the user picks a thread while the
    // agent/member queries are still loading; when they settle, the stale
    // deep link must NOT fire and clobber that selection.
    availableAgentsRef.current = [];
    agentsSettledRef.current = false;
    const { replace, rerender } = renderPage("agent=agent-1");
    fireEvent.click(screen.getByRole("button", { name: "select-thread" }));
    availableAgentsRef.current = [agent];
    agentsSettledRef.current = true;
    rerender();
    expect(mockStartNewChat).not.toHaveBeenCalled();
    expect(mockToastError).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalled();
  });

  it("opens the compose pane under StrictMode with a persisted previous session", () => {
    // StrictMode replays mount effects with render-captured values (review
    // P2): the composingNew reset must read the LIVE store value, or the
    // stale persisted session re-closes the pane the intent just opened —
    // while the consumed-intent guard rightly refuses to fire again.
    storeRef.current = { activeSessionId: "old-session" };
    const { replace } = renderPage("agent=agent-1", { strict: true });
    expect(mockStartNewChat).toHaveBeenCalledTimes(1);
    expect(replace).toHaveBeenCalledWith("/acme/chat");
    expect(screen.getByText("chat-input")).toBeInTheDocument();
  });
});

describe("ChatPage responsive layout", () => {
  const SELECT_PROMPT = "Pick a conversation, or start a new one with +";

  it.each([DESKTOP, FOLD_INNER_PORTRAIT])(
    "gives the new-chat welcome area the remaining space above the composer at %spx",
    (width) => {
      layout.width = width;
      renderPage("agent=agent-1");

      const welcome = screen.getByText("chat-empty-state").parentElement;
      expect(welcome).toHaveClass("flex-1", "min-h-0");
      expect(welcome).not.toContainElement(screen.getByText("chat-input"));
    },
  );

  it("folds to a single column on a foldable's inner screen held upright", () => {
    // Below the compact breakpoint, with nothing open, the page spends the
    // whole width on the thread list instead of an empty conversation pane.
    layout.width = FOLD_INNER_PORTRAIT;
    renderPage("");

    expect(
      screen.getByRole("button", { name: "select-thread" }),
    ).toBeInTheDocument();
    expect(screen.queryByText(SELECT_PROMPT)).not.toBeInTheDocument();
  });

  it("gives the open conversation the whole upright inner screen", () => {
    // Opening a thread replaces the list, so the way back has to travel with
    // the conversation — same trip the phone layout already had.
    layout.width = FOLD_INNER_PORTRAIT;
    // The page reconciles the store against `?session=`, so the open thread has
    // to be in the URL too — otherwise the sync effect closes it.
    storeRef.current = { activeSessionId: "session-1" };
    renderPage("session=session-1");

    expect(
      screen.queryByRole("button", { name: "select-thread" }),
    ).not.toBeInTheDocument();
    expect(screen.getByText("chat-input")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Chat" })).toBeInTheDocument();
  });

  it.each([TABLET, FOLD_INNER_LANDSCAPE])("keeps both panes at %spx", (width) => {
    // 768px is the first width that keeps two panes. The nav auto-collapses
    // there instead (see the sidebar), so the thread list stays on screen next
    // to an open conversation.
    layout.width = width;
    storeRef.current = { activeSessionId: "session-1" };
    renderPage("session=session-1");

    expect(
      screen.getByRole("button", { name: "select-thread" }),
    ).toBeInTheDocument();
    expect(screen.getByText("chat-input")).toBeInTheDocument();
  });
});

describe("ChatPage archive and session transitions", () => {
  it("opens an initial deep-linked session with revealKey and no directional transition", () => {
    mockHasMessages.current = true;
    storeRef.current = { activeSessionId: "session-1" };
    renderPage("session=session-1");

    const list = screen.getByTestId("chat-message-list");
    expect(list).toHaveAttribute("data-reveal-key", "session-1");
    expect(list).toHaveAttribute("data-enter-transition", "");
  });

  it("applies the 'next' transition when archiving advances to the following thread", () => {
    mockHasMessages.current = true;
    storeRef.current = { activeSessionId: "session-1" };
    mockArchiveOutcome.current = {
      moved: true,
      targetSessionId: "session-2",
      direction: "next",
    };
    renderPage("session=session-1");

    fireEvent.click(screen.getByRole("button", { name: "archive-active-thread" }));

    expect(mockAdvanceSelectionAfterArchive).toHaveBeenCalledTimes(1);
    expect(mockArchiveSession).toHaveBeenCalledWith("session-1");
    const list = screen.getByTestId("chat-message-list");
    expect(list).toHaveAttribute("data-reveal-key", "session-2");
    expect(list).toHaveAttribute("data-enter-transition", "next");
  });

  it("applies the 'prev' transition when archiving the last thread falls back upward", () => {
    mockHasMessages.current = true;
    storeRef.current = { activeSessionId: "session-3" };
    mockArchiveOutcome.current = {
      moved: true,
      targetSessionId: "session-2",
      direction: "prev",
    };
    renderPage("session=session-3");

    fireEvent.click(screen.getByRole("button", { name: "archive-active-thread" }));

    const list = screen.getByTestId("chat-message-list");
    expect(list).toHaveAttribute("data-reveal-key", "session-2");
    expect(list).toHaveAttribute("data-enter-transition", "prev");
  });

  it("fades in the neutral select prompt when archiving the only thread on desktop", () => {
    mockHasMessages.current = true;
    storeRef.current = { activeSessionId: "session-only" };
    mockArchiveOutcome.current = {
      moved: true,
      targetSessionId: null,
      direction: null,
    };
    renderPage("session=session-only");

    fireEvent.click(screen.getByRole("button", { name: "archive-active-thread" }));

    const prompt = screen.getByText("Pick a conversation, or start a new one with +");
    expect(prompt.parentElement?.className).toContain("animate-chat-enter-fade");
  });

  describe("under reduced motion", () => {
    function archiveOnlyThread() {
      mockHasMessages.current = true;
      storeRef.current = { activeSessionId: "session-only" };
      mockArchiveOutcome.current = { moved: true, targetSessionId: null, direction: null };
      renderPage("session=session-only");
      fireEvent.click(screen.getByRole("button", { name: "archive-active-thread" }));
      return screen.getByText("Pick a conversation, or start a new one with +").parentElement!;
    }
    afterEach(() => {
      useAppearanceStore.getState().reset();
      vi.unstubAllGlobals();
    });

    it("shows the select prompt at once with the Appearance Reduce motion switch", () => {
      useAppearanceStore.getState().set({ reduceMotion: true });
      expect(archiveOnlyThread().className).not.toMatch(/animate-chat-enter/);
    });

    it("shows the select prompt at once with the system reduced-motion setting", () => {
      vi.stubGlobal("matchMedia", vi.fn((query: string) => ({
        matches: query === "(prefers-reduced-motion: reduce)",
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      })));
      expect(archiveOnlyThread().className).not.toMatch(/animate-chat-enter/);
    });
  });

  it("applies a gentle fade when selecting another thread directly", () => {
    mockHasMessages.current = true;
    storeRef.current = { activeSessionId: "session-1" };
    mockSelectSession.mockImplementationOnce((s: { id: string }) => {
      mockSetActiveSession(s.id);
    });
    renderPage("session=session-1");

    fireEvent.click(screen.getByRole("button", { name: "select-thread" }));

    const list = screen.getByTestId("chat-message-list");
    expect(list).toHaveAttribute("data-reveal-key", "session-9");
    expect(list).toHaveAttribute("data-enter-transition", "fade");
  });

  it("returns to the thread list without advancing when archiving in compact layout", () => {
    layout.width = FOLD_INNER_PORTRAIT;
    mockHasMessages.current = true;
    mockCurrentSession.current = { id: "session-1", agent_id: "agent-1" };
    storeRef.current = { activeSessionId: "session-1" };
    renderPage("session=session-1");

    fireEvent.click(screen.getByRole("button", { name: "archive-from-header" }));

    expect(mockSetActiveSession).toHaveBeenCalledWith(null);
    expect(mockArchiveSession).toHaveBeenCalledWith("session-1");
    expect(mockAdvanceSelectionAfterArchive).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "select-thread" })).toBeInTheDocument();
  });

  it("opens straight into the ready composer on ?new=1 and strips the query param", () => {
    const { replace } = renderPage("new=1");
    expect(replace).toHaveBeenCalledWith("/acme/chat");
    expect(screen.getByText("chat-input")).toBeInTheDocument();
  });
});

describe("ChatPage across multica_v1", () => {
  function renderInShell(v1Enabled: boolean, search = "") {
    const replace = vi.fn();
    const navigation: NavigationAdapter = {
      push: vi.fn(),
      replace,
      back: vi.fn(),
      pathname: "/acme/chat",
      searchParams: new URLSearchParams(search),
      hash: "",
      getShareableUrl: (path) => path,
    };
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const view = render(
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <NavigationProvider value={navigation}>
            <SidebarProvider>
              <AppShellProvider v1Enabled={v1Enabled}>
                <ChatPage />
              </AppShellProvider>
            </SidebarProvider>
          </NavigationProvider>
        </I18nProvider>
      </QueryClientProvider>,
    );
    return { ...view, replace };
  }

  afterEach(() => {
    localStorage.clear();
  });

  it("returns a bare Chat link to the last open chat under multica_v1", () => {
    storeRef.current = { activeSessionId: "session-1" };
    const { replace } = renderInShell(true);
    expect(storeRef.current.activeSessionId).toBe("session-1");
    expect(replace).toHaveBeenCalledWith("/acme/chat?session=session-1");
  });

  it("waits for a choice when a bare link has no chat to return to", () => {
    const { replace } = renderInShell(true);
    expect(storeRef.current.activeSessionId).toBeNull();
    expect(replace).not.toHaveBeenCalled();
    expect(screen.queryByText("chat-input")).toBeNull();
  });

  it.each(["agent=agent-1", "new=1"])("starts fresh on ?%s despite a last open chat", (search) => {
    storeRef.current = { activeSessionId: "session-1" };
    const { replace } = renderInShell(true, search);
    expect(storeRef.current.activeSessionId).toBeNull();
    expect(replace).not.toHaveBeenCalledWith("/acme/chat?session=session-1");
    expect(screen.getByText("chat-input")).toBeInTheDocument();
  });

  it("keeps the bare link's empty selection in the classic layout", () => {
    storeRef.current = { activeSessionId: "session-1" };
    renderInShell(false);
    expect(storeRef.current.activeSessionId).toBeNull();
  });

  it("shows the thread list by default", () => {
    const { container } = renderInShell(true, "session=session-1");
    const column = container.querySelector("[data-slot='list-column']");
    expect(column).toHaveAttribute("data-state", "expanded");
  });

  it("keeps reading and writing list_column_width when multica_v1 is disabled", () => {
    localStorage.clear();
    localStorage.setItem("list_column_width", "424");

    const { container } = renderInShell(false);
    const wrapper = container.querySelector<HTMLElement>("[data-slot='sidebar-wrapper']")!;
    const column = container.querySelector<HTMLElement>("[data-slot='list-column']")!;
    const handle = container.querySelector<HTMLElement>("[data-slot='space-panel-resize']")!;

    expect(column).toHaveClass("w-[min(var(--list-column-width),40vw)]");
    expect(wrapper.style.getPropertyValue("--list-column-width")).toBe("424px");

    vi.spyOn(column, "getBoundingClientRect").mockReturnValue({ width: 424 } as DOMRect);
    fireEvent.pointerDown(handle, { button: 0, isPrimary: true, pointerId: 11, clientX: 424 });
    act(() => {
      document.dispatchEvent(new PointerEvent("pointermove", { pointerId: 11, clientX: 450 }));
    });
    act(() => {
      document.dispatchEvent(new PointerEvent("pointerup", { pointerId: 11, clientX: 450 }));
    });

    expect(localStorage.getItem("list_column_width")).toBe("450");
    expect(localStorage.getItem("chat_list_width")).toBeNull();
    expect(wrapper.style.getPropertyValue("--list-column-width")).toBe("450px");
  });

  it("reads and writes chat_list_width independently when multica_v1 is enabled", () => {
    localStorage.clear();
    localStorage.setItem("list_column_width", "424");

    const { container } = renderInShell(true);

    const wrapper = container.querySelector<HTMLElement>("[data-slot='sidebar-wrapper']")!;
    const column = container.querySelector<HTMLElement>("[data-slot='list-column']")!;
    const handle = container.querySelector<HTMLElement>("[data-slot='space-panel-resize']")!;

    expect(column).toHaveClass("w-[min(var(--chat-list-width),40vw)]");
    expect(wrapper.style.getPropertyValue("--chat-list-width")).toBe("320px");

    vi.spyOn(column, "getBoundingClientRect").mockReturnValue({ width: 320 } as DOMRect);
    fireEvent.pointerDown(handle, { button: 0, isPrimary: true, pointerId: 12, clientX: 320 });
    act(() => {
      document.dispatchEvent(new PointerEvent("pointermove", { pointerId: 12, clientX: 390 }));
    });
    act(() => {
      document.dispatchEvent(new PointerEvent("pointerup", { pointerId: 12, clientX: 390 }));
    });

    expect(localStorage.getItem("chat_list_width")).toBe("390");
    expect(localStorage.getItem("list_column_width")).toBe("424");
    expect(wrapper.style.getPropertyValue("--chat-list-width")).toBe("390px");
    expect(wrapper.style.getPropertyValue("--list-column-width")).toBe("424px");
  });
});

describe("ChatPage Previous / Next chat keys", () => {
  const chat = (id: string, minutesAgo: number, extra: { pinned?: boolean; archived?: boolean } = {}) => ({
    id,
    agent_id: "agent-1",
    status: extra.archived ? "archived" : "active",
    pinned: extra.pinned ?? false,
    updated_at: new Date(Date.parse("2026-12-18T12:00:00Z") - minutesAgo * 60_000).toISOString(),
    last_message: null,
  });
  // As the list shows them: pinned first, then the most recent; archived left out.
  const sessions = () => [
    chat("older", 30),
    chat("archived", 5, { archived: true }),
    chat("recent", 10),
    chat("pinned", 60, { pinned: true }),
  ];
  const press = (key: "[" | "]", target: EventTarget = document.body) => {
    const event = new KeyboardEvent("keydown", { key, metaKey: true, bubbles: true, cancelable: true });
    act(() => {
      target.dispatchEvent(event);
    });
    return event;
  };

  beforeEach(() => {
    configureShortcutPlatform("macos");
    mockSessions.current = sessions();
    mockHasMessages.current = true;
  });

  afterEach(() => {
    configureShortcutPlatform(null);
  });

  it("opens the chat below with ⌘] and the one above with ⌘[, in list order, skipping archived chats", () => {
    storeRef.current = { activeSessionId: "recent" };
    renderPage("session=recent");

    const next = press("]");
    expect(next.defaultPrevented).toBe(true);
    expect(mockSelectFromKeyboard).toHaveBeenLastCalledWith(expect.objectContaining({ id: "older" }));
    expect(screen.getByTestId("chat-message-list")).toHaveAttribute("data-enter-transition", "next");

    press("[");
    press("[");
    expect(mockSelectFromKeyboard.mock.calls.map(([s]) => s.id)).toEqual(["older", "recent", "pinned"]);
    expect(screen.getByTestId("chat-message-list")).toHaveAttribute("data-enter-transition", "prev");
    expect(mockSelectSession).not.toHaveBeenCalled();
  });

  it("stops at the top and the bottom of the list", () => {
    storeRef.current = { activeSessionId: "pinned" };
    renderPage("session=pinned");
    press("[");
    expect(mockSelectFromKeyboard).not.toHaveBeenCalled();

    act(() => mockSetActiveSession("older"));
    press("]");
    expect(mockSelectFromKeyboard).not.toHaveBeenCalled();
  });

  it("starts at the top from a new chat or an archived one", () => {
    renderPage("");
    press("]");
    expect(mockSelectFromKeyboard).toHaveBeenLastCalledWith(expect.objectContaining({ id: "pinned" }));

    act(() => mockSetActiveSession("archived"));
    press("[");
    expect(mockSelectFromKeyboard).toHaveBeenLastCalledWith(expect.objectContaining({ id: "older" }));
  });

  it("keeps the compact list in history when a key opens the first chat from it", () => {
    layout.width = FOLD_INNER_PORTRAIT;
    const { pushWithReturnPath, replace, rerender } = renderPage("");

    press("]");
    expect(pushWithReturnPath).toHaveBeenCalledExactlyOnceWith("/acme/chat?session=pinned");
    rerender({ search: "session=pinned" });
    expect(mockSelectFromKeyboard).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: "pinned" }));
    expect(replace).not.toHaveBeenCalled();
  });

  it("does nothing once another route is current", () => {
    storeRef.current = { activeSessionId: "recent" };
    const { rerender } = renderPage("session=recent");
    rerender({ pathname: "/acme/issues", search: "" });

    const event = press("]");
    expect(event.defaultPrevented).toBe(false);
    expect(mockSelectFromKeyboard).not.toHaveBeenCalled();
  });
});

describe("ChatPage topic filter switches", () => {
  it("keeps the previous filter's list, dimmed, until the next filter's page lands, then remounts once", () => {
    mockHasMessages.current = true;
    storeRef.current = { activeSessionId: "session-1" };
    const { rerender } = renderPage("session=session-1");
    expect(mockMessages.listMounts).toBe(1);
    expect(screen.getByTestId("chat-message-list")).toHaveAttribute("data-stale", "false");

    // The rail picks T1; its first page is still loading.
    Object.assign(mockMessages, { topicFilter: "t1", messagesFilter: null, stale: true });
    rerender();
    expect(screen.getByTestId("chat-message-list")).toHaveAttribute("data-stale", "true");
    expect(screen.queryByText("chat-empty-state")).not.toBeInTheDocument();
    expect(screen.queryByText("chat-message-skeleton")).not.toBeInTheDocument();
    expect(mockMessages.listMounts).toBe(1);

    // T1's page lands: a fresh list for the new filter, no longer dimmed.
    Object.assign(mockMessages, { messagesFilter: "t1", stale: false });
    rerender();
    expect(screen.getByTestId("chat-message-list")).toHaveAttribute("data-stale", "false");
    expect(mockMessages.listMounts).toBe(2);
  });
});

/** A store snapshot on `activeSessionId` that takes composer focus requests. */
function storeWithFocusRequests(activeSessionId: string): MockChatStore {
  let seq = 0;
  const patch = (next: Partial<MockChatStore>) => {
    storeRef.current = { ...storeRef.current, ...next };
    storeListeners.forEach((l) => l());
  };
  return {
    activeSessionId,
    composerFocusRequest: null,
    requestComposerFocus: (sessionId, surface, options) =>
      patch({ composerFocusRequest: { id: ++seq, sessionId, surface, ...options } }),
    dropComposerFocusRequest: () => patch({ composerFocusRequest: null }),
  };
}

describe("ChatPage compose focus on a topic pick", () => {
  const session = { id: "session-1", agent_id: "agent-1" };

  beforeEach(() => {
    configStore.setState({ featureFlags: { [CHAT_TOPICS_FLAG]: true } });
    mockMessages.topicsEnabled = true;
    mockHasMessages.current = true;
    mockCurrentSession.current = session;
    storeRef.current = storeWithFocusRequests(session.id);
  });

  afterEach(() => {
    configStore.setState({ featureFlags: {} });
    vi.unstubAllGlobals();
  });

  /** The URL moved to a topic, and the controller with it. */
  const showTopic = (rerender: ReturnType<typeof renderPage>["rerender"], topic: string) => {
    Object.assign(mockMessages, { topicFilter: topic, messagesFilter: topic });
    rerender({ search: `session=${session.id}&topic=${topic}` });
  };

  it("focuses the compose box once when a topic is picked in the rail", () => {
    const { replace, rerender } = renderPage(`session=${session.id}`);
    fireEvent.click(screen.getByText("pick-topic"));
    expect(replace).toHaveBeenLastCalledWith(`/acme/chat?session=${session.id}&topic=t1`);
    showTopic(rerender, "t1");
    expect(mockComposerFocuses.current).toEqual([session.id]);
    expect(storeRef.current.composerFocusRequest).toBeNull();
  });

  it("leaves focus alone on a touch screen", () => {
    vi.stubGlobal(
      "matchMedia",
      vi.fn((query: string) => ({
        matches: query === "(pointer: coarse)",
        media: query,
        addEventListener: () => {},
        removeEventListener: () => {},
      })),
    );
    const { replace } = renderPage(`session=${session.id}`);
    fireEvent.click(screen.getByText("pick-topic"));
    expect(replace).toHaveBeenLastCalledWith(`/acme/chat?session=${session.id}&topic=t1`);
    expect(mockComposerFocuses.current).toEqual([]);
    expect(storeRef.current.composerFocusRequest).toBeNull();
  });

  it("leaves focus in the rail's sheet, which covers the compose box", () => {
    layout.width = 390;
    const { replace } = renderPage(`session=${session.id}`);
    fireEvent.click(screen.getByText("pick-topic"));
    expect(replace).toHaveBeenLastCalledWith(`/acme/chat?session=${session.id}&topic=t1`);
    expect(mockComposerFocuses.current).toEqual([]);
    expect(storeRef.current.composerFocusRequest).toBeNull();
  });

  it("leaves focus alone on a page load and a &topic= link", () => {
    Object.assign(mockMessages, { topicFilter: "t1", messagesFilter: "t1" });
    const { rerender } = renderPage(`session=${session.id}&topic=t1`);
    expect(mockComposerFocuses.current).toEqual([]);
    showTopic(rerender, "t2");
    expect(mockComposerFocuses.current).toEqual([]);
  });

  it("leaves focus alone when the view follows a merge", () => {
    Object.assign(mockMessages, { topicFilter: "t1", messagesFilter: "t1" });
    const { replace, rerender } = renderPage(`session=${session.id}&topic=t1`);
    // This client merged T1 into T2: the rail moves the view.
    fireEvent.click(screen.getByText("follow-topic"));
    expect(replace).toHaveBeenLastCalledWith(`/acme/chat?session=${session.id}&topic=t2`);
    expect(mockComposerFocuses.current).toEqual([]);
    // Another client did: the page redirects.
    replace.mockClear();
    mockTopicMerges.current = { t1: "t2" };
    rerender();
    expect(replace).toHaveBeenLastCalledWith(`/acme/chat?session=${session.id}&topic=t2`);
    showTopic(rerender, "t2");
    expect(mockComposerFocuses.current).toEqual([]);
  });
});

describe("ChatPage Previous / Next topic keys", () => {
  // ⌥⌘[ / ⌥⌘] in a browser on macOS (⇧⌘[ / ⇧⌘] are the browser's own tab keys).
  const press = (key: "[" | "]", target: EventTarget = document.body) => {
    const event = new KeyboardEvent("keydown", {
      key: key === "[" ? "\u201c" : "\u2018",
      code: key === "[" ? "BracketLeft" : "BracketRight",
      metaKey: true,
      altKey: true,
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      target.dispatchEvent(event);
    });
    return event;
  };
  const filters = (replace: ReturnType<typeof vi.fn>) =>
    replace.mock.calls.map(([path]) => new URLSearchParams(String(path).split("?")[1]).get("topic"));

  beforeEach(() => {
    configureShortcutPlatform("macos");
    mockMessages.topicsEnabled = true;
    mockOpenTopics.current = [
      { id: "t1", status: "open" },
      { id: "t2", status: "open" },
    ];
    mockHasMessages.current = true;
    mockCurrentSession.current = { id: "session-1", agent_id: "agent-1" };
    storeRef.current = storeWithFocusRequests("session-1");
  });

  afterEach(() => {
    configureShortcutPlatform(null);
  });

  it("steps from All messages to General and puts the cursor in the compose box", () => {
    const { replace } = renderPage("session=session-1");

    const first = press("]");
    expect(first.defaultPrevented).toBe(true);
    expect(filters(replace)).toEqual(["general"]);
    expect(mockComposerFocuses.current).toEqual(["session-1"]);

    expect(mockSelectFromKeyboard).not.toHaveBeenCalled();
  });

  it("has nowhere to go before All messages", () => {
    const { replace } = renderPage("session=session-1");
    press("[");
    expect(replace).not.toHaveBeenCalled();
    expect(mockComposerFocuses.current).toEqual([]);
  });

  it("counts a quick second press from the topic the first one asked for", () => {
    const { replace, rerender } = renderPage("session=session-1");
    // The URL and the filter haven't moved yet.
    press("]");
    press("]");
    press("[");
    expect(filters(replace)).toEqual(["general", "t1", "general"]);

    // Once a filter shows, a step counts from it, however it got there.
    mockMessages.topicFilter = "t2";
    rerender({ search: "session=session-1&topic=t2" });
    press("[");
    expect(filters(replace).at(-1)).toBe("t1");
  });

  it("focuses the compose box on a touch screen too, since a key means a keyboard", () => {
    vi.stubGlobal(
      "matchMedia",
      vi.fn((query: string) => ({
        matches: query === "(pointer: coarse)",
        media: query,
        addEventListener: () => {},
        removeEventListener: () => {},
      })),
    );
    renderPage("session=session-1");
    press("]");
    expect(mockComposerFocuses.current).toEqual(["session-1"]);
    vi.unstubAllGlobals();
  });

  it("goes back to All messages from General, and stops after the last open topic", () => {
    mockMessages.topicFilter = "general";
    const general = renderPage("session=session-1&topic=general");
    press("[");
    expect(general.replace).toHaveBeenLastCalledWith("/acme/chat?session=session-1");
    general.unmount();

    mockMessages.topicFilter = "t2";
    const last = renderPage("session=session-1&topic=t2");
    press("]");
    expect(last.replace).not.toHaveBeenCalled();
    press("[");
    expect(filters(last.replace)).toEqual(["t1"]);
  });

  it("from a closed topic, goes to All messages or the last open topic", () => {
    mockMessages.topicFilter = "closed-1";
    const next = renderPage("session=session-1&topic=closed-1");
    press("]");
    expect(next.replace.mock.calls).toEqual([["/acme/chat?session=session-1"]]);
    next.unmount();

    const previous = renderPage("session=session-1&topic=closed-1");
    press("[");
    expect(previous.replace.mock.calls).toEqual([["/acme/chat?session=session-1&topic=t2"]]);
  });

  it("leaves the keys alone when the chat has no topics, or in another input", () => {
    mockMessages.topicsEnabled = false;
    const off = renderPage("session=session-1");
    expect(press("]").defaultPrevented).toBe(false);
    expect(off.replace).not.toHaveBeenCalled();
    off.unmount();

    mockMessages.topicsEnabled = true;
    const on = renderPage("session=session-1");
    const input = document.createElement("input");
    document.body.appendChild(input);
    expect(press("]", input).defaultPrevented).toBe(false);
    expect(on.replace).not.toHaveBeenCalled();
    input.remove();
  });

  it("doesn't step chats, and Previous / Next chat don't step topics", () => {
    const { replace } = renderPage("session=session-1");
    press("]");
    expect(mockSelectFromKeyboard).not.toHaveBeenCalled();
    act(() => {
      document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "]", metaKey: true, bubbles: true, cancelable: true }));
    });
    expect(filters(replace)).toEqual(["general"]);
  });
});

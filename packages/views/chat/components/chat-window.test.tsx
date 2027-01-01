// @vitest-environment jsdom

import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@multica/core/api/errors";
import { createChatStore, registerChatStore, useChatStore, useRecentContextStore } from "@multica/core/chat";
import { chatSessionsOptions } from "@multica/core/chat/queries";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { getCurrentWsId, setCurrentWorkspace } from "@multica/core/platform";
import { defaultQueryRetry } from "@multica/core/query-client";
import type { Agent, ChatSession, MemberWithUser } from "@multica/core/types";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import { configureShortcutPlatform } from "@multica/core/shortcuts";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enChat from "../../locales/en/chat.json";

const TEST_RESOURCES = { en: { common: enCommon, chat: enChat } };

const memory = new Map<string, string>();
registerChatStore(
  createChatStore({
    storage: {
      getItem: (k) => memory.get(k) ?? null,
      setItem: (k, v) => void memory.set(k, v),
      removeItem: (k) => void memory.delete(k),
    },
  }),
);

const context = vi.hoisted(() => ({ getIssue: vi.fn(), getProject: vi.fn(), pathname: "/ws-1/docs" }));
// Leave unrelated requests pending while exercising the real context queries.
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: new Proxy({}, {
    get: (_, key) => key === "getIssue" || key === "getProject" ? context[key] : () => new Promise(() => {}),
  }),
}));
// With an agent present the composer area links to it, which needs a workspace route.
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useWorkspaceSlug: () => "acme",
    useRequiredWorkspaceSlug: () => "acme",
    useWorkspacePaths: () => actual.paths.workspace("acme"),
  };
});
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (sel: (s: { user: { id: string } }) => unknown) =>
    sel({ user: { id: "user-1" } }),
}));
vi.mock("@multica/core/hooks", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/hooks")>()),
  useWorkspaceId: () => "ws-1",
}));
vi.mock("@multica/core/agents", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/agents")>()),
  useAgentPresenceDetail: () => "loading",
  useWorkspaceAgentAvailability: () => "loading",
}));
vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsMobile: () => false,
  useIsCompact: () => false,
}));
const resize = vi.hoisted(() => ({ isAtMax: false }));
vi.mock("./use-chat-resize", () => ({
  useChatResize: () => ({
    renderWidth: 380,
    renderHeight: 600,
    isAtMax: resize.isAtMax,
    boundsReady: true,
    isDragging: false,
    toggleExpand: () => {},
    startDrag: () => {},
  }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ pathname: context.pathname, searchParams: new URLSearchParams() }),
  // The agent's avatar in the composer area links to its profile.
  useIntentNavigate: () => () => {},
}));
vi.mock("./chat-window-messages", () => ({ ChatWindowMessages: () => null }));
vi.mock("../../common/app-requests", () => ({ ChatAppRequests: () => null }));
type ChatInputProps = {
  hidden?: boolean;
  contextItems?: { id: string; label: string }[];
  pageContext?: { id: string };
  focusRequest?: number;
  onFocusRequestApplied?: (request: number) => void;
  onDraftLoaded?: (key: string | null) => void;
};
const chatInputProps = vi.hoisted(() => ({ last: null as ChatInputProps | null }));
// The composer's draft and focus, as the real one handles them: it holds the
// open chat's draft unless an upload in flight pins the previous one, and
// focuses once per non-zero request, into the draft it holds.
const composer = vi.hoisted(() => {
  const listeners = new Set<() => void>();
  const state = {
    pinnedTo: null as string | null,
    focusedIn: [] as string[],
    pin(key: string | null) {
      state.pinnedTo = key;
      listeners.forEach((l) => l());
    },
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => void listeners.delete(listener);
    },
  };
  return state;
});
vi.mock("./chat-input", async () => {
  const { useEffect, useSyncExternalStore } = await import("react");
  const { useChatStore: store } = await import("@multica/core/chat");
  return {
    ChatInput: (props: ChatInputProps) => {
      chatInputProps.last = props;
      const activeSessionId = store((s) => s.activeSessionId);
      const pinnedTo = useSyncExternalStore(composer.subscribe, () => composer.pinnedTo);
      const held = pinnedTo ?? activeSessionId ?? "__new__";
      const { focusRequest = 0, onFocusRequestApplied, onDraftLoaded } = props;
      useEffect(() => {
        if (!focusRequest) return;
        composer.focusedIn.push(held);
        onFocusRequestApplied?.(focusRequest);
        // eslint-disable-next-line react-hooks/exhaustive-deps -- once per request, as ChatInput
      }, [focusRequest]);
      useEffect(() => {
        onDraftLoaded?.(held);
      }, [held, onDraftLoaded]);
      return null;
    },
  };
});
vi.mock("./chat-empty-state", () => ({ EmptyState: () => null }));
vi.mock("./session-history-list", () => ({
  SessionHistoryList: ({
    sessions,
    renderRow,
  }: {
    sessions: ChatSession[];
    renderRow: (session: ChatSession) => ReactNode;
  }) => <div>{sessions.map((s) => <div key={s.id}>{renderRow(s)}</div>)}</div>,
}));
vi.mock("./chat-resize-handles", () => ({ ChatResizeHandles: () => null }));
vi.mock("./offline-banner", () => ({ OfflineBanner: () => null }));
vi.mock("./no-agent-banner", () => ({ NoAgentBanner: () => null }));
vi.mock("./archived-agent-banner", () => ({ ArchivedAgentBanner: () => null }));
vi.mock("./agent-access-revoked-banner", () => ({ AgentAccessRevokedBanner: () => null }));
vi.mock("./runtime-required-banner", () => ({ RuntimeRequiredBanner: () => null }));

import { ChatWindow } from "./chat-window";

// With no session open the session picker's visible label is also "New chat";
// an open session keeps the header button the only control with that name.
const session: ChatSession = {
  id: "session-1",
  workspace_id: "ws-1",
  agent_id: "agent-1",
  creator_id: "user-1",
  title: "Roadmap",
  status: "active",
  has_unread: false,
  created_at: "2026-11-01T00:00:00Z",
  updated_at: "2026-11-01T00:00:00Z",
};

const other: ChatSession = { ...session, id: "session-2", title: "Weekly report" };

// The chats' agent, which the user may chat with, so the composer is enabled.
const agent = {
  id: "agent-1",
  workspace_id: "ws-1",
  runtime_id: "rt-1",
  name: "Lambda",
  visibility: "workspace",
  permission_mode: "public_to",
  invocation_targets: [{ target_type: "workspace", target_id: null }],
  owner_id: "user-1",
  skills: [],
  archived_at: null,
} as unknown as Agent;

function renderWindow(extra?: ReactNode, sessions: ChatSession[] = [session]) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: defaultQueryRetry, retryDelay: 0 } } });
  qc.setQueryData(chatSessionsOptions("ws-1").queryKey, sessions);
  qc.setQueryData(agentListOptions("ws-1").queryKey, [agent]);
  qc.setQueryData(memberListOptions("ws-1").queryKey, [
    { user_id: "user-1", role: "owner" } as unknown as MemberWithUser,
  ]);
  const tree = (children?: ReactNode) => (
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatWindow />
        {children}
      </I18nProvider>
    </QueryClientProvider>
  );
  const view = render(tree(extra));
  return { ...view, rerenderWith: (children?: ReactNode) => view.rerender(tree(children)) };
}

// Stands in for an issue page observing the same detail query as the chat.
const detailProbe = vi.hoisted(() => ({ data: undefined as { id: string } | undefined }));
function IssueDetailProbe({ id }: { id: string }) {
  detailProbe.data = useQuery(issueDetailOptions("ws-1", id)).data;
  return null;
}

const issueIds = () => context.getIssue.mock.calls.map(([id]) => id);

beforeEach(() => {
  resize.isAtMax = false;
  composer.pinnedTo = null;
  composer.focusedIn = [];
  act(() => {
    useChatStore.setState({ isOpen: true, isExpanded: false, activeSessionId: session.id });
  });
});

describe("ChatWindow recent context", () => {
  afterEach(() => {
    context.getIssue.mockReset();
    context.getProject.mockReset();
    context.pathname = "/ws-1/docs";
    detailProbe.data = undefined;
    setCurrentWorkspace(null, null);
    useRecentContextStore.setState({ byWorkspace: {} });
  });

  it("loads recent details only while open and keeps the current page when minimized", async () => {
    const { recordVisit } = useRecentContextStore.getState();
    recordVisit("ws-1", { type: "issue", id: "recent" });
    recordVisit("ws-1", { type: "project", id: "project" });
    context.getIssue.mockImplementation(async (id: string) => ({ id, identifier: id === "recent" ? "MUL-1" : "MUL-2" }));
    context.getProject.mockResolvedValue({ id: "project", title: "Roadmap" });
    useChatStore.setState({ isOpen: false });
    renderWindow();
    expect(context.getIssue).not.toHaveBeenCalled();
    expect(context.getProject).not.toHaveBeenCalled();

    context.pathname = "/ws-1/issues/current";
    act(() => useChatStore.setState({ isOpen: true }));
    await waitFor(() => expect(chatInputProps.last?.contextItems?.map((item) => item.label))
      .toEqual(["MUL-2", "Roadmap", "MUL-1"]));
    fireEvent.click(screen.getByRole("button", { name: enChat.window.minimize_tooltip }));
    act(() => recordVisit("ws-1", { type: "issue", id: "later" }));
    expect(issueIds()).not.toContain("later");
    expect(chatInputProps.last?.pageContext?.id).toBe("current");
  });

  it("forgets missing mentions once their read settles without pruning another workspace", async () => {
    const { recordVisit } = useRecentContextStore.getState();
    recordVisit("ws-1", { type: "issue", id: "gone", label: "Old" });
    recordVisit("ws-1", { type: "project", id: "removed" });
    recordVisit("ws-2", { type: "issue", id: "gone" });
    const missing = new ApiError("missing", 404, "Not Found");
    context.getIssue.mockRejectedValue(missing);
    context.getProject.mockRejectedValue(missing);
    renderWindow();
    await waitFor(() => expect(useRecentContextStore.getState().byWorkspace["ws-1"]).toBeUndefined());
    expect(useRecentContextStore.getState().byWorkspace["ws-2"]).toHaveLength(1);
    expect(chatInputProps.last?.contextItems).toEqual([]);
    act(() => useChatStore.setState({ isOpen: false }));
    act(() => useChatStore.setState({ isOpen: true }));
    expect(context.getIssue).toHaveBeenCalledTimes(2);
    // A refused project is not asked for again.
    expect(context.getProject).toHaveBeenCalledTimes(1);
  });

  // The chat and an issue page share one detail query, so neither may change
  // how the other's request is retried, whichever of them starts it.
  it.each([
    ["the chat", true],
    ["the issue page", false],
  ])("lets a shared detail read recover from a first 404 when %s starts it", async (_, chatFirst) => {
    useRecentContextStore.getState().recordVisit("ws-1", { type: "issue", id: "shared" });
    const first = Promise.withResolvers<never>();
    context.getIssue.mockReturnValueOnce(first.promise)
      .mockResolvedValueOnce({ id: "shared", identifier: "MUL-7" });
    useChatStore.setState({ isOpen: chatFirst });
    const { rerenderWith } = renderWindow(chatFirst ? undefined : <IssueDetailProbe id="shared" />);
    if (chatFirst) rerenderWith(<IssueDetailProbe id="shared" />);
    else act(() => useChatStore.setState({ isOpen: true }));
    expect(context.getIssue).toHaveBeenCalledTimes(1);

    first.reject(new ApiError("not yet", 404, "Not Found"));
    await waitFor(() => expect(detailProbe.data?.id).toBe("shared"));
    expect(context.getIssue).toHaveBeenCalledTimes(2);
    expect(useRecentContextStore.getState().byWorkspace["ws-1"]?.map((item) => item.id)).toEqual(["shared"]);
  });

  // A composer left mounted for workspace A keeps asking A, even when its
  // retry goes out after the user switched to B; returning to A reuses it.
  it("keeps a workspace's mentions when a retry runs after switching away and back", async () => {
    setCurrentWorkspace("workspace-a", "ws-1");
    useRecentContextStore.getState().recordVisit("ws-1", { type: "issue", id: "kept" });
    const first = Promise.withResolvers<never>();
    // The server answers for the workspace the request names; the issue
    // exists only in ws-1.
    context.getIssue.mockReturnValueOnce(first.promise).mockImplementation(
      async (id: string, options?: { workspace?: { workspaceId: string } }) => {
        if ((options?.workspace?.workspaceId ?? getCurrentWsId()) !== "ws-1") {
          throw new ApiError("not here", 404, "Not Found");
        }
        return { id, identifier: "MUL-9" };
      },
    );
    renderWindow();
    expect(context.getIssue).toHaveBeenLastCalledWith("kept", { workspace: { workspaceId: "ws-1" } });

    setCurrentWorkspace("workspace-b", "ws-2");
    first.reject(new ApiError("busy", 503, "Unavailable"));
    await waitFor(() => expect(chatInputProps.last?.contextItems?.map((item) => item.label)).toEqual(["MUL-9"]));
    expect(context.getIssue).toHaveBeenCalledTimes(2);
    expect(context.getIssue).toHaveBeenLastCalledWith("kept", { workspace: { workspaceId: "ws-1" } });

    setCurrentWorkspace("workspace-a", "ws-1");
    act(() => useChatStore.setState({ isOpen: false }));
    act(() => useChatStore.setState({ isOpen: true }));
    expect(context.getIssue).toHaveBeenCalledTimes(2);
    expect(useRecentContextStore.getState().byWorkspace["ws-1"]?.map((item) => item.id)).toEqual(["kept"]);
    expect(chatInputProps.last?.contextItems?.map((item) => item.label)).toEqual(["MUL-9"]);
  });

  it("cleans up a late 404 after minimizing without fetching the next visit", async () => {
    const { recordVisit } = useRecentContextStore.getState();
    recordVisit("ws-1", { type: "issue", id: "gone" });
    const pending = Promise.withResolvers<never>();
    context.getIssue.mockReturnValue(pending.promise);
    renderWindow();
    act(() => useChatStore.setState({ isOpen: false }));
    act(() => recordVisit("ws-1", { type: "issue", id: "new" }));
    pending.reject(new ApiError("gone", 404, "Not Found"));
    await waitFor(() => expect(useRecentContextStore.getState().byWorkspace["ws-1"]?.map((item) => item.id))
      .toEqual(["new"]));
    // The in-flight read keeps its single retry; the new visit is not fetched.
    expect(issueIds()).toEqual(["gone", "gone"]);
  });

  it("retries transient failures and retains rate-limited mentions", async () => {
    const { recordVisit } = useRecentContextStore.getState();
    recordVisit("ws-1", { type: "issue", id: "retry" });
    recordVisit("ws-1", { type: "project", id: "limited", label: "Saved" });
    context.getIssue.mockRejectedValueOnce(new ApiError("busy", 503, "Unavailable"))
      .mockResolvedValueOnce({ id: "retry", identifier: "MUL-2" });
    context.getProject.mockRejectedValue(new ApiError("limited", 429, "Too Many Requests"));
    renderWindow();
    await waitFor(() => expect(chatInputProps.last?.contextItems?.map((item) => item.label))
      .toEqual(["Saved", "MUL-2"]));
    expect(context.getIssue).toHaveBeenCalledTimes(2);
    expect(context.getProject).toHaveBeenCalledTimes(1);
    expect(useRecentContextStore.getState().byWorkspace["ws-1"]).toHaveLength(2);
  });
});

describe("ChatWindow header buttons", () => {
  it("names the new chat, expand, minimize and close buttons after their tooltips", () => {
    renderWindow();

    expect(screen.getByRole("button", { name: enChat.window.new_chat_tooltip })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: enChat.window.expand_tooltip })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: enChat.window.minimize_tooltip })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: enChat.window.close_tooltip })).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: enChat.window.restore_tooltip }),
    ).not.toBeInTheDocument();
  });

  it("names the toggle Restore while the window is expanded", () => {
    act(() => {
      useChatStore.setState({ isExpanded: true });
    });
    renderWindow();

    expect(screen.getByRole("button", { name: enChat.window.restore_tooltip })).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: enChat.window.expand_tooltip }),
    ).not.toBeInTheDocument();
  });

  it("names the toggle Restore when a manual resize already fills the bounds", () => {
    resize.isAtMax = true;
    renderWindow();

    expect(screen.getByRole("button", { name: enChat.window.restore_tooltip })).toBeInTheDocument();
  });
});

describe("ChatWindow minimize and close", () => {
  beforeEach(() => {
    act(() => {
      useChatStore.setState({ chatBarKept: [session.id], chatBarDismissed: {} });
    });
  });

  it("minimize hides the window and keeps the chat's chip", () => {
    renderWindow();

    fireEvent.click(screen.getByRole("button", { name: enChat.window.minimize_tooltip }));

    expect(useChatStore.getState().isOpen).toBe(false);
    expect(useChatStore.getState().chatBarKept).toEqual([session.id]);
  });

  it("close hides the window and closes the chat's chip", () => {
    renderWindow();

    fireEvent.click(screen.getByRole("button", { name: enChat.window.close_tooltip }));

    const state = useChatStore.getState();
    expect(state.isOpen).toBe(false);
    expect(state.chatBarKept).toEqual([]);
    expect(state.chatBarDismissed).toEqual({ [session.id]: session.updated_at });
  });

  it("turns off voice input in the composer while the window is closed", () => {
    renderWindow();
    expect(chatInputProps.last?.hidden).toBe(false);

    fireEvent.click(screen.getByRole("button", { name: enChat.window.minimize_tooltip }));

    expect(chatInputProps.last?.hidden).toBe(true);
  });

  it("highlights the current session row in the history dropdown without a left accent bar", () => {
    renderWindow();

    fireEvent.click(screen.getByRole("button", { name: session.title! }));

    const currentRow = document.querySelector('[aria-current="true"]');
    expect(currentRow).not.toBeNull();
    expect(currentRow?.className).toContain("bg-accent/70");
    expect(currentRow?.querySelector(".bg-brand")).toBeNull();
  });
});

describe("ChatWindow focus on open", () => {
  beforeEach(() => {
    act(() => {
      useChatStore.setState({ isOpen: false, composerFocusRequest: null });
    });
  });

  it("focuses the open chat when the window opens on its own (the toggle shortcut, the button)", () => {
    renderWindow(undefined, [session, other]);
    expect(composer.focusedIn).toEqual([]);

    act(() => useChatStore.getState().setOpen(true));

    expect(composer.focusedIn).toEqual([session.id]);
  });

  it("leaves focus to the pick when a chip opens the window on another chat", () => {
    renderWindow(undefined, [session, other]);
    // An image still uploading in the chat the window was minimized on.
    act(() => composer.pin(session.id));

    // A bottom-bar chip (or the bar's history) picks the other chat, opening the window.
    act(() => {
      const chat = useChatStore.getState();
      chat.requestComposerFocus(other.id, "window");
      chat.setActiveSession(other.id);
      chat.setOpen(true);
    });
    // Opening doesn't focus the draft still on screen.
    expect(composer.focusedIn).toEqual([]);
    expect(useChatStore.getState().composerFocusRequest?.sessionId).toBe(other.id);

    // The upload settles and the picked chat's draft loads: focus lands there, once.
    act(() => composer.pin(null));
    expect(composer.focusedIn).toEqual([other.id]);
    expect(useChatStore.getState().composerFocusRequest).toBeNull();
  });

  it("focuses once when a chip opens the window on the chat it was already showing", () => {
    renderWindow(undefined, [session, other]);

    act(() => {
      const chat = useChatStore.getState();
      chat.requestComposerFocus(session.id, "window");
      chat.setActiveSession(session.id);
      chat.setOpen(true);
    });

    expect(composer.focusedIn).toEqual([session.id]);
  });
});

describe("ChatWindow composer focus on a chip switch", () => {
  const other: ChatSession = { ...session, id: "session-2", title: "Billing" };

  it("focuses the compose box once a chip switches the open window to its chat", () => {
    renderWindow(undefined, [session, other]);
    expect(composer.focusedIn).toEqual([]);

    act(() => {
      useChatStore.getState().requestComposerFocus(other.id, "window");
    });
    // Still on the old chat: the request waits for its own chat.
    expect(composer.focusedIn).toEqual([]);

    act(() => {
      useChatStore.getState().setActiveSession(other.id);
    });

    expect(composer.focusedIn).toEqual([other.id]);
    expect(useChatStore.getState().composerFocusRequest).toBeNull();
  });

  it("leaves a request for the Chat page to the page", () => {
    renderWindow();

    act(() => {
      useChatStore.getState().requestComposerFocus(session.id, "page");
    });

    expect(composer.focusedIn).toEqual([]);
    expect(useChatStore.getState().composerFocusRequest).not.toBeNull();
    act(() => {
      useChatStore.setState({ composerFocusRequest: null });
    });
  });

  it("leaves focus alone when the open chat changes without a pick", () => {
    renderWindow();

    act(() => {
      useChatStore.getState().setActiveSession(other.id);
    });

    expect(composer.focusedIn).toEqual([]);
  });
});

describe("ChatWindow Previous / Next chat keys", () => {
  // Chips are ordered newest first: Today, Yesterday, Last week. "No chip" was
  // never opened in the window and has nothing running or unread.
  const chat = (id: string, title: string, created: string): ChatSession => ({
    ...session,
    id,
    title,
    created_at: created,
    updated_at: created,
  });
  const today = chat("today", "Today", "2026-12-18T09:00:00Z");
  const noChip = chat("no-chip", "No chip", "2026-12-18T08:00:00Z");
  const yesterday = chat("yesterday", "Yesterday", "2026-12-17T09:00:00Z");
  const lastWeek = chat("last-week", "Last week", "2026-12-11T09:00:00Z");
  const all = [lastWeek, noChip, today, yesterday];

  const press = (key: "[" | "]", target: EventTarget) => {
    const event = new KeyboardEvent("keydown", { key, metaKey: true, bubbles: true, cancelable: true });
    act(() => {
      target.dispatchEvent(event);
    });
    return event;
  };
  const inWindow = () => document.querySelector('[data-chat-switch-scope="window"]')!;

  beforeEach(() => {
    configureShortcutPlatform("macos");
    act(() => {
      useChatStore.setState({
        activeSessionId: yesterday.id,
        chatBarKept: [today.id, yesterday.id, lastWeek.id],
        chatBarDismissed: {},
      });
    });
  });

  afterEach(() => {
    configureShortcutPlatform(null);
    vi.unstubAllGlobals();
  });

  it("steps through the bottom bar's chips in their order and focuses the compose box", () => {
    renderWindow(undefined, all);

    const next = press("]", inWindow());
    expect(next.defaultPrevented).toBe(true);
    expect(useChatStore.getState().activeSessionId).toBe(lastWeek.id);
    expect(composer.focusedIn).toEqual([lastWeek.id]);

    press("[", inWindow());
    press("[", inWindow());
    // A chat without a chip is skipped.
    expect(useChatStore.getState().activeSessionId).toBe(today.id);
  });

  it("stops at either end", () => {
    renderWindow(undefined, all);
    press("]", inWindow());
    press("]", inWindow());
    expect(useChatStore.getState().activeSessionId).toBe(lastWeek.id);

    act(() => {
      useChatStore.getState().setActiveSession(today.id);
    });
    press("[", inWindow());
    expect(useChatStore.getState().activeSessionId).toBe(today.id);
  });

  it("does nothing while the window is closed or the focus is outside it", () => {
    renderWindow(undefined, all);
    const outside = press("]", document.body);
    expect(outside.defaultPrevented).toBe(false);
    expect(useChatStore.getState().activeSessionId).toBe(yesterday.id);

    act(() => {
      useChatStore.setState({ isOpen: false });
    });
    press("]", inWindow());
    expect(useChatStore.getState().activeSessionId).toBe(yesterday.id);
  });

  it("focuses the compose box on a touch screen too, since a keyboard made the switch", () => {
    vi.stubGlobal(
      "matchMedia",
      (query: string) =>
        ({
          matches: query.includes("coarse"),
          media: query,
          addEventListener: () => {},
          removeEventListener: () => {},
        }) as unknown as MediaQueryList,
    );
    renderWindow(undefined, all);
    press("[", inWindow());
    expect(useChatStore.getState().activeSessionId).toBe(today.id);
    expect(composer.focusedIn).toEqual([today.id]);
  });
});

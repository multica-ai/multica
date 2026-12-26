import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { VirtuosoMockContext } from "react-virtuoso";
import { I18nProvider } from "@multica/core/i18n/react";
import { useChatFilterStore } from "@multica/core/chat/filter-store";
import type { Agent, ChatSession } from "@multica/core/types";
import enChat from "../../locales/en/chat.json";
import enIssues from "../../locales/en/issues.json";

// --- Mocks ------------------------------------------------------------------
// The list no longer owns the archive-advance behavior — the parent (ChatPage)
// does, so it stays layout-aware and routes through the shared controller. Here
// we only assert the history-row Archive action delegates to the `onArchive`
// prop and does NOT fire the archive mutation itself. The advance semantics
// (next / previous / clear / cross-agent sync) are covered in the controller
// test, and mobile-vs-desktop in the page. setActiveSession/archiveMutate are
// kept as negative assertions: the list must not touch them for a history
// archive anymore.

const setActiveSession = vi.fn();
const archiveMutate = vi.fn();

const shell = vi.hoisted(() => ({ v1Enabled: false }));
vi.mock("../../layout/app-shell-context", () => ({
  useAppShell: () => (shell.v1Enabled ? { v1Enabled: true } : null),
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => (
    <span data-testid={`avatar-${actorId}`} />
  ),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/agents", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/agents")>();
  return {
    ...actual,
    useWorkspacePresenceMap: () => ({ byAgent: new Map() }),
  };
});

vi.mock("@multica/core/api", () => ({
  api: { cancelTaskById: vi.fn() },
}));

vi.mock("@multica/core/chat", () => ({
  useChatStore: (selector: (s: { setActiveSession: typeof setActiveSession }) => unknown) =>
    selector({ setActiveSession }),
}));

vi.mock("@multica/core/chat/mutations", () => ({
  useDeleteChatSession: () => ({ mutate: vi.fn(), isPending: false }),
  useSetChatSessionPinned: () => ({ mutate: vi.fn(), isPending: false }),
  useSetChatSessionArchived: () => ({ mutate: archiveMutate, isPending: false }),
  useUpdateChatSession: () => ({ mutate: vi.fn(), isPending: false }),
  useMarkAllChatSessionsRead: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useArchiveAllChatSessions: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useArchiveAllReadChatSessions: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock("@tanstack/react-query", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@tanstack/react-query")>();
  return {
    ...actual,
    useQuery: ({ queryKey }: { queryKey: readonly unknown[] }) =>
      queryKey.includes("pending-tasks")
        ? { data: { tasks: [] } }
        : { data: [] },
    useQueryClient: () => ({ setQueryData: vi.fn(), invalidateQueries: vi.fn() }),
  };
});

import { ChatThreadList } from "./chat-thread-list";
import { SESSION_LIST_VIRTUALIZE_AFTER } from "./session-history-list";

const TEST_RESOURCES = { en: { chat: enChat, issues: enIssues } };

function makeSession(overrides: Partial<ChatSession> & Pick<ChatSession, "id">): ChatSession {
  return {
    workspace_id: "ws-1",
    agent_id: "agent-1",
    creator_id: "user-1",
    title: `Chat ${overrides.id}`,
    status: "active",
    has_unread: false,
    unread_count: 0,
    last_message: null,
    pinned: false,
    created_at: new Date(0).toISOString(),
    updated_at: new Date(0).toISOString(),
    ...overrides,
  };
}

const agent = { id: "agent-1", name: "Alpha" } as unknown as Agent;

// Sessions are sorted by most-recent activity (updated_at) first, pinned first.
// Give them descending timestamps so the rendered order is s1, s2, s3.
const sessions: ChatSession[] = [
  makeSession({ id: "s1", updated_at: "2026-07-08T03:00:00Z" }),
  makeSession({ id: "s2", updated_at: "2026-07-08T02:00:00Z" }),
  makeSession({ id: "s3", updated_at: "2026-07-08T01:00:00Z" }),
];

function renderList(
  activeSessionId: string | null,
  {
    onArchive = vi.fn(),
    onSelectSession = vi.fn(),
    onPrefetchSession = vi.fn(),
    renderedSessions = sessions,
    renderedAgents = [agent],
  } = {},
) {
  const makeUi = (list: ChatSession[], activeId: string | null) => (
    <VirtuosoMockContext.Provider value={{ viewportHeight: 560, itemHeight: 56 }}>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatThreadList
          sessions={list}
          agents={renderedAgents}
          activeSessionId={activeId}
          onSelectSession={onSelectSession}
          onArchive={onArchive}
          onPrefetchSession={onPrefetchSession}
        />
      </I18nProvider>
    </VirtuosoMockContext.Provider>
  );
  const view = render(makeUi(renderedSessions, activeSessionId));
  return {
    onArchive,
    onSelectSession,
    onPrefetchSession,
    rerenderList: (list: ChatSession[], activeId: string | null = activeSessionId) =>
      view.rerender(makeUi(list, activeId)),
  };
}

const ARCHIVE_LABEL = enChat.list.archive;

describe("ChatThreadList unread count", () => {
  it.each([
    [true, "text-brand"],
    [false, "text-white"],
  ])("follows the layout's badge style (1.0: %s)", (v1Enabled, className) => {
    shell.v1Enabled = v1Enabled;
    renderList(null, {
      renderedSessions: [makeSession({ id: "s1", has_unread: true, unread_count: 2 })],
    });
    shell.v1Enabled = false;
    expect(screen.getByText("2")).toHaveClass(className);
  });
});

describe("ChatThreadList windowing", () => {
  it("mounts only a window of a long history without an archive footer", () => {
    renderList(null, {
      renderedSessions: Array.from({ length: 200 }, (_, i) => makeSession({ id: `history-${i}` })),
    });
    expect(screen.getByText("Chat history-0")).toBeInTheDocument();
    expect(screen.getAllByTestId("avatar-agent-1").length).toBeLessThan(30);
    expect(screen.queryByText("Chat history-199")).not.toBeInTheDocument();
  });

  it("keeps the archive entry reachable and windows archived sessions", () => {
    renderList(null, {
      renderedSessions: [
        ...sessions,
        ...Array.from({ length: 200 }, (_, i) => makeSession({ id: `archived-${i}`, status: "archived" })),
      ],
    });
    fireEvent.click(screen.getByRole("tab", { name: "Archived" }));
    expect(screen.getByText("Chat archived-0")).toBeInTheDocument();
    expect(screen.getAllByTestId("avatar-agent-1").length).toBeLessThan(30);
    expect(screen.queryByText("Chat archived-199")).not.toBeInTheDocument();
  });

  it("stays on the Archived tab when archived list is empty and hides bulk actions", () => {
    renderList(null, { renderedSessions: sessions });
    fireEvent.click(screen.getByRole("tab", { name: "Archived" }));
    expect(screen.getByRole("tab", { name: "Archived" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(screen.getByText("No archived chats")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "More actions" })).not.toBeInTheDocument();
  });
});

describe("ChatThreadList archive delegation", () => {
  beforeEach(() => {
    setActiveSession.mockClear();
    archiveMutate.mockClear();
  });

  it("delegates the history-row Archive action to onArchive with that session", () => {
    const { onArchive } = renderList("s2");
    // Rows render in order s1, s2, s3 → the second archive button is s2's.
    const archiveButtons = screen.getAllByRole("button", { name: ARCHIVE_LABEL });
    fireEvent.click(archiveButtons[1]!);

    expect(onArchive).toHaveBeenCalledTimes(1);
    expect(onArchive.mock.calls[0]![0]).toMatchObject({ id: "s2" });
  });

  it("passes the archived row's session even when it isn't the open one", () => {
    const { onArchive } = renderList("s1");
    const archiveButtons = screen.getAllByRole("button", { name: ARCHIVE_LABEL });
    // Archive s3 while s1 is the open one — the parent decides what to do.
    fireEvent.click(archiveButtons[2]!);

    expect(onArchive).toHaveBeenCalledTimes(1);
    expect(onArchive.mock.calls[0]![0]).toMatchObject({ id: "s3" });
  });

  it("does not flip archive status or move selection itself", () => {
    renderList("s2");
    const archiveButtons = screen.getAllByRole("button", { name: ARCHIVE_LABEL });
    fireEvent.click(archiveButtons[1]!);

    // Advance + mutation are the parent/controller's job now; the list stays out.
    expect(setActiveSession).not.toHaveBeenCalled();
    expect(archiveMutate).not.toHaveBeenCalled();
  });
});

describe("ChatThreadList no_response preview (MUL-4351)", () => {
  it("shows a localized 'no text reply' preview instead of the fallback body", () => {
    const session = makeSession({
      id: "nr1",
      last_message: {
        content: "The agent finished this turn without a text reply.",
        role: "assistant",
        created_at: "2026-07-08T03:00:00Z",
        message_kind: "no_response",
      },
    });
    renderList(null, { renderedSessions: [session] });
    expect(screen.getByText(enChat.list.no_response_preview)).toBeInTheDocument();
    // The stored English fallback body must not leak into the preview.
    expect(
      screen.queryByText("The agent finished this turn without a text reply."),
    ).not.toBeInTheDocument();
  });

  it("renders neutral stopped preview and severity-tiered failure reason previews (MUL-11898)", () => {
    const stoppedSession = makeSession({
      id: "stopped-row",
      title: "Stopped chat",
      last_message: {
        content: "",
        role: "assistant",
        created_at: "2026-07-08T03:00:00Z",
        failure_reason: "manual",
      },
    });
    const configFailedSession = makeSession({
      id: "config-failed-row",
      title: "Model error chat",
      last_message: {
        content: "invalid model",
        role: "assistant",
        created_at: "2026-07-08T02:59:00Z",
        failure_reason: "agent_error.model_not_found_or_unavailable",
      },
    });
    const networkFailedSession = makeSession({
      id: "network-failed-row",
      title: "Network error chat",
      last_message: {
        content: "stream disconnected",
        role: "assistant",
        created_at: "2026-07-08T02:58:00Z",
        failure_reason: "agent_error.provider_network",
      },
    });

    renderList(null, {
      renderedSessions: [stoppedSession, configFailedSession, networkFailedSession],
    });

    const stoppedEl = screen.getByText(enChat.list.stopped);
    expect(stoppedEl.className).toContain("text-muted-foreground");
    expect(stoppedEl.className).not.toContain("text-destructive");

    const modelEl = screen.getByText(
      `Reply failed · ${enChat.message_list.failure_title.model_not_found_or_unavailable}`,
    );
    expect(modelEl.className).toContain("text-warning");

    const networkEl = screen.getByText(
      `Reply failed · ${enChat.message_list.failure_title.provider_network}`,
    );
    expect(networkEl.className).toContain("text-destructive");
  });
});

describe("ChatThreadList agent identity", () => {
  it("shows and bounds the resolved agent name without replacing the preview", () => {
    const longName = "A very long agent name that must not take over the conversation row";
    const longNameAgent = { id: "agent-1", name: longName } as unknown as Agent;
    const session = makeSession({
      id: "agent-name",
      last_message: {
        content: "Latest project update",
        role: "assistant",
        created_at: "2026-07-08T03:00:00Z",
      },
    });

    renderList(null, {
      renderedSessions: [session],
      renderedAgents: [longNameAgent],
    });

    const name = screen.getByText(longName);
    expect(name.className).toContain("max-w-[40%]");
    expect(name.className).toContain("truncate");
    expect(screen.getByText("Latest project update")).toBeInTheDocument();
  });

  it("keeps the existing preview when the session agent is unavailable", () => {
    const session = makeSession({
      id: "missing-agent",
      agent_id: "missing-agent-id",
      last_message: {
        content: "Still identifiable by its preview",
        role: "assistant",
        created_at: "2026-07-08T03:00:00Z",
      },
    });

    renderList(null, { renderedSessions: [session] });

    expect(screen.queryByText("Alpha")).not.toBeInTheDocument();
    expect(screen.getByText("Still identifiable by its preview")).toBeInTheDocument();
  });
});

// Touch has no hover, so the hover strip's actions also live in a per-row menu.
describe("ChatThreadList compact row menu", () => {
  beforeEach(() => {
    setActiveSession.mockClear();
    archiveMutate.mockClear();
  });

  const openRowMenu = (index: number) =>
    fireEvent.click(
      screen.getAllByRole("button", { name: enChat.list.row_actions_aria })[index]!,
    );

  it("archives the row it belongs to", async () => {
    const { onArchive } = renderList("s1");

    openRowMenu(1);
    fireEvent.click(await screen.findByRole("menuitem", { name: ARCHIVE_LABEL }));

    expect(onArchive).toHaveBeenCalledTimes(1);
    expect(onArchive.mock.calls[0]![0]).toMatchObject({ id: "s2" });
  });

  it("offers the same pin toggle the hover strip does", async () => {
    renderList(null);

    openRowMenu(0);

    expect(await screen.findByRole("menuitem", { name: enChat.list.pin })).toBeInTheDocument();
  });

  it("does not select the row when the menu opens", () => {
    const { onSelectSession } = renderList(null);

    openRowMenu(0);

    expect(onSelectSession).not.toHaveBeenCalled();
  });

  it("stays reachable on a wide viewport that cannot hover", () => {
    // The menu and the hover strip must both switch on hover capability. Gating
    // either on width strands a landscape phone: past `md` the menu would be
    // hidden and the strip would wait for a hover that never arrives.
    renderList(null);

    const trigger = screen.getAllByRole("button", {
      name: enChat.list.row_actions_aria,
    })[0]!;
    const strip = trigger.parentElement!.querySelector(
      "[class*='group-hover/row']",
    )!;

    expect(trigger.className).toContain("[@media(hover:hover)]:hidden");
    expect(trigger.className).not.toMatch(/(^|\s)(sm|md|lg|xl|2xl):hidden/);
    expect(strip.className).toContain("[@media(hover:hover)]:group-hover/row:flex");
    expect(strip.className).not.toMatch(/(^|\s)(sm|md|lg|xl|2xl):group-/);
  });
});

describe("ChatThreadList row keyboard semantics", () => {
  it("selects the row on Enter", () => {
    const { onSelectSession } = renderList(null);

    const row = screen.getByText("Chat s1").closest("[tabindex]")!;
    fireEvent.keyDown(row, { key: "Enter" });

    expect(onSelectSession).toHaveBeenCalledTimes(1);
  });

  it("leaves Enter pressed inside a row control to that control", () => {
    // Opening the action menu with the keyboard must not also select the row.
    const { onSelectSession } = renderList(null);

    fireEvent.keyDown(
      screen.getAllByRole("button", { name: enChat.list.row_actions_aria })[0]!,
      { key: "Enter" },
    );

    expect(onSelectSession).not.toHaveBeenCalled();
  });
});

describe("ChatThreadList right-click menu", () => {
  beforeEach(() => {
    archiveMutate.mockClear();
  });

  it("keeps the row's actions available after pointer departure and acts on that row", async () => {
    const { onArchive, onSelectSession } = renderList("s1");

    fireEvent.contextMenu(screen.getByText("Chat s2"), { clientX: 30, clientY: 90 });
    const menu = await screen.findByRole("menu");
    expect(
      Array.from(menu.querySelectorAll('[role="menuitem"]'), (el) => el.textContent?.trim()),
    ).toEqual([enChat.list.pin, ARCHIVE_LABEL, enChat.header.rename]);

    fireEvent.mouseLeave(menu.parentElement!, { relatedTarget: document.body });
    expect(screen.getByRole("menu")).toBeVisible();

    fireEvent.click(screen.getByRole("menuitem", { name: ARCHIVE_LABEL }));
    expect(onArchive).toHaveBeenCalledTimes(1);
    expect(onArchive.mock.calls[0]![0]).toMatchObject({ id: "s2" });
    expect(onSelectSession).not.toHaveBeenCalled();
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
  });

  it("dismisses with Escape and reopens actions for a different chat", async () => {
    const { onArchive } = renderList("s1");
    fireEvent.contextMenu(screen.getByText("Chat s2"), { clientX: 30, clientY: 90 });
    fireEvent.keyDown(await screen.findByRole("menu"), { key: "Escape" });
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();

    fireEvent.contextMenu(screen.getByText("Chat s3"), { clientX: 40, clientY: 140 });
    fireEvent.click(await screen.findByRole("menuitem", { name: ARCHIVE_LABEL }));
    expect(onArchive).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: "s3" }));
  });

  it("dismisses on an outside press without running a row action", async () => {
    const { onArchive, onSelectSession } = renderList("s1");
    fireEvent.contextMenu(screen.getByText("Chat s2"), { clientX: 30, clientY: 90 });
    await screen.findByRole("menu");
    await userEvent.click(document.body);
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(onArchive).not.toHaveBeenCalled();
    expect(onSelectSession).not.toHaveBeenCalled();
  });

  it("keeps the modal dismissal layer after pointer departure", async () => {
    const { onArchive, onSelectSession } = renderList("s1");
    fireEvent.contextMenu(screen.getByText("Chat s2"), { clientX: 30, clientY: 90 });
    const menu = await screen.findByRole("menu");
    // The real Base UI backdrop prevents an outside press reaching the row below.
    const backdrop = document.querySelector<HTMLElement>(
      'div[role="presentation"][data-base-ui-inert]',
    )!;
    expect(backdrop).toBeInTheDocument();

    fireEvent.mouseLeave(menu.parentElement!, { relatedTarget: document.body });
    expect(backdrop).toBeInTheDocument();
    await userEvent.click(backdrop);
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(onArchive).not.toHaveBeenCalled();
    expect(onSelectSession).not.toHaveBeenCalled();
  });
});

describe("ChatThreadList double-click rename", () => {
  beforeEach(() => {
    setActiveSession.mockClear();
  });

  it("selects the row, then opens a focused, fully selected rename input", async () => {
    const user = userEvent.setup();
    // A real double-click dispatches two clicks before dblclick, so the row is
    // selected first. Feed the selection back like the page does, so the list
    // re-renders with the new active session while the rename input mounts.
    let rerender: (list: ChatSession[], activeId: string | null) => void = () => {};
    const onSelectSession = vi.fn((session: ChatSession) => rerender(sessions, session.id));
    ({ rerenderList: rerender } = renderList("s1", { onSelectSession }));

    await user.dblClick(screen.getByText("Chat s2"));

    expect(onSelectSession).toHaveBeenCalledWith(expect.objectContaining({ id: "s2" }));
    const input = screen.getByLabelText(
      enChat.session_history.row_rename_aria,
    ) as HTMLInputElement;
    expect(input).toHaveValue("Chat s2");
    expect(input).toHaveFocus();
    expect(input.selectionStart).toBe(0);
    expect(input.selectionEnd).toBe("Chat s2".length);
  });

  it("does not open rename from a double-click in the archived view", () => {
    const archived = [makeSession({ id: "a1", status: "archived" })];
    renderList(null, { renderedSessions: [...sessions, ...archived] });
    fireEvent.click(screen.getByRole("button", { name: /Archived.*1/ }));

    fireEvent.doubleClick(screen.getByText("Chat a1"));

    expect(
      screen.queryByLabelText(enChat.session_history.row_rename_aria),
    ).not.toBeInTheDocument();
  });
});

describe("ChatThreadList prefetch and smooth exit", () => {
  it("triggers onPrefetchSession when hovering or focusing a row", () => {
    const { onPrefetchSession } = renderList("s1");
    const row = screen.getByText("Chat s2").closest("[data-chat-thread-row]")!;

    fireEvent.pointerEnter(row);
    fireEvent.focus(row);

    expect(onPrefetchSession).toHaveBeenCalledTimes(2);
    expect(onPrefetchSession).toHaveBeenNthCalledWith(1, "s2");
    expect(onPrefetchSession).toHaveBeenNthCalledWith(2, "s2");
  });

  it("marks a removed history row as exiting while animating out in a short list", () => {
    const { rerenderList } = renderList("s1");
    expect(screen.getByText("Chat s1")).toBeInTheDocument();

    // Optimistic archive flips s1 to status="archived", dropping it from history.
    const nextSessions = sessions.map((s) =>
      s.id === "s1" ? { ...s, status: "archived" as const } : s,
    );
    rerenderList(nextSessions, "s2");

    const exiting = document.querySelector("[data-chat-row-exiting]");
    expect(exiting).toBeInTheDocument();
    expect(exiting).toHaveAttribute("aria-hidden", "true");
    expect(exiting?.className).toContain("pointer-events-none");
    expect(screen.getByText("Chat s2").closest("[aria-current]")).toHaveAttribute(
      "aria-current",
      "true",
    );
  });

  it("marks a removed archived row as exiting when unarchived in the archived view", () => {
    const archived = [
      makeSession({ id: "a1", status: "archived", updated_at: "2026-07-08T03:00:00Z" }),
      makeSession({ id: "a2", status: "archived", updated_at: "2026-07-08T02:00:00Z" }),
    ];
    const { rerenderList } = renderList(null, {
      renderedSessions: [...sessions, ...archived],
    });
    fireEvent.click(screen.getByRole("tab", { name: "Archived" }));
    expect(screen.getByText("Chat a1")).toBeInTheDocument();

    rerenderList(
      [...sessions, { ...archived[0]!, status: "active" }, archived[1]!],
      null,
    );

    const exiting = document.querySelector("[data-chat-row-exiting]");
    expect(exiting).toBeInTheDocument();
    expect(exiting).toHaveAttribute("aria-hidden", "true");
  });

  it("keeps the same scroll container element when crossing the virtualization threshold", () => {
    const overThreshold = Array.from(
      { length: SESSION_LIST_VIRTUALIZE_AFTER + 1 },
      (_, i) => makeSession({ id: `s-${i}` }),
    );
    const { rerenderList } = renderList("s-0", {
      renderedSessions: overThreshold,
    });

    const scrollerBefore = document.querySelector("[data-chat-session-scroller]");
    expect(scrollerBefore).toBeInTheDocument();

    // Archiving one row drops the active count from 61 to 60 (virtualized -> animated list).
    rerenderList(overThreshold.slice(1), "s-1");

    const scrollerAfter = document.querySelector("[data-chat-session-scroller]");
    expect(scrollerAfter).toBe(scrollerBefore);
  });

  it("renders load error with retry instead of empty state when sessions fail to load", () => {
    const onRetry = vi.fn();
    render(
      <VirtuosoMockContext.Provider value={{ viewportHeight: 560, itemHeight: 56 }}>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <ChatThreadList
            sessions={[]}
            sessionsError
            onRetrySessions={onRetry}
            agents={[agent]}
            activeSessionId={null}
            onSelectSession={vi.fn()}
            onArchive={vi.fn()}
          />
        </I18nProvider>
      </VirtuosoMockContext.Provider>,
    );

    expect(screen.getByText("Couldn't load chats")).toBeInTheDocument();
    expect(screen.queryByText("No previous chats")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("filters archived unread sessions on Archived tab using archived_unread_count", async () => {
    localStorage.clear();
    useChatFilterStore.setState({ filtersByWorkspace: {} });
    const archivedSessions = [
      makeSession({
        id: "arch-unread",
        status: "archived",
        unread_count: 0,
        has_unread: false,
        archived_unread_count: 1,
        updated_at: "2026-07-08T03:00:00Z",
      }),
      makeSession({
        id: "arch-read",
        status: "archived",
        unread_count: 0,
        has_unread: false,
        archived_unread_count: 0,
        updated_at: "2026-07-08T02:00:00Z",
      }),
    ];
    renderList(null, { renderedSessions: archivedSessions });

    fireEvent.click(screen.getByRole("tab", { name: "Archived" }));
    expect(screen.getByText("Chat arch-unread")).toBeInTheDocument();
    expect(screen.getByText("Chat arch-read")).toBeInTheDocument();

    const filterBtn = screen.getByRole("button", { name: "Filter chats" });
    fireEvent.pointerDown(filterBtn);
    fireEvent.click(filterBtn);

    fireEvent.click(await screen.findByRole("menuitem", { name: /^Read state/ }));
    const unreadItem = await screen.findByRole("menuitemcheckbox", {
      name: /^Unread/,
    });
    expect(unreadItem).toHaveTextContent("1");
    fireEvent.click(unreadItem);

    expect(screen.getByText("Chat arch-unread")).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.queryByText("Chat arch-read")).not.toBeInTheDocument(),
    );
  });
});

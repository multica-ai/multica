import { describe, expect, it, vi, beforeEach, type Mock } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { VirtuosoMockContext } from "react-virtuoso";
import { I18nProvider } from "@multica/core/i18n/react";
import type { Agent, ChatSession, Project } from "@multica/core/types";
import { useChatOrderStore } from "@multica/core/chat/order-store";
import { useSidebarTreeStore } from "@multica/core/issues/stores/sidebar-tree-store";
import enChat from "../../locales/en/chat.json";
import enIssues from "../../locales/en/issues.json";
import enLayout from "../../locales/en/layout.json";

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
const setProjectMutate = vi.fn();
const openModal = vi.fn();
const updateProjectPrefs = vi.fn();
let pinnedItems: Array<{ item_type: string; item_id: string }> = [];
let testFolders: Array<{ id: string; name: string }> = [];
let testFolderOf = new Map<string, string>();
const moveProject = vi.fn();

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => (
    <span data-testid={`avatar-${actorId}`} />
  ),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } }) => unknown) =>
    selector({ user: { id: "user-1" } }),
}));

vi.mock("@multica/core/agents", () => ({
  useWorkspacePresenceMap: () => ({ byAgent: new Map() }),
}));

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
  useSetChatSessionProject: () => ({ mutate: setProjectMutate, isPending: false }),
  useSetChatSessionArchived: () => ({ mutate: archiveMutate, isPending: false }),
  useUpdateChatSession: () => ({ mutate: vi.fn(), isPending: false }),
}));

vi.mock("@multica/core/issues/sidebar-project-prefs", () => ({
  useSidebarProjectPrefs: () => ({ projectOrder: [] }),
  useUpdateSidebarProjectPrefs: () => updateProjectPrefs,
}));

vi.mock("@multica/core/modals", () => ({
  useModalStore: { getState: () => ({ open: openModal }) },
}));

vi.mock("../../extensions", () => ({
  useProjectFolders: () => ({
    folders: testFolders,
    folderOf: testFolderOf,
    canFile: true,
    moveProject,
    labels: {
      group: "Folder",
      noFolder: "No folder",
      empty: "No projects yet",
      newProjectIn: (name: string) => `New project in ${name}`,
    },
  }),
  getProjectFoldersExtension: () => ({
    AddMenuItems: () => (
      <div data-testid="add-folder-menu-item">New folder</div>
    ),
    FolderMenu: ({
      folder,
      showTrigger,
    }: {
      folder: { id: string; name: string };
      showTrigger?: boolean;
    }) => (
      <button
        type="button"
        aria-label={`Folder actions ${folder.name}`}
        data-show-trigger={showTrigger ? "true" : undefined}
      >
        …
      </button>
    ),
  }),
}));

vi.mock("../../projects/components/project-row-actions", () => ({
  ProjectMenu: ({
    leading,
    pinLabel,
    unpinLabel,
  }: {
    leading?: { props?: { onClick?: () => void } };
    pinLabel?: string;
    unpinLabel?: string;
  }) => (
    <span
      data-testid="project-menu"
      data-pin-label={pinLabel}
      data-unpin-label={unpinLabel}
    >
      {leading && (
        <button type="button" onClick={leading.props?.onClick}>
          New chat
        </button>
      )}
    </span>
  ),
}));

vi.mock("./new-chat-button", () => ({
  AgentPicker: ({
    agents,
    open,
    onSelect,
  }: {
    agents: Agent[];
    open: boolean;
    onSelect: (agent: Agent) => void;
  }) =>
    open ? (
      <div role="dialog">
        {agents.map((a) => (
          <button key={a.id} type="button" onClick={() => onSelect(a)}>
            {a.name}
          </button>
        ))}
      </div>
    ) : null,
}));

vi.mock("@tanstack/react-query", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@tanstack/react-query")>();
  return {
    ...actual,
    useQuery: ({ queryKey }: { queryKey: readonly unknown[] }) =>
      queryKey.includes("pins")
        ? { data: pinnedItems }
        : queryKey.includes("my-wakeups")
          ? { data: [] }
          : { data: { tasks: [] } },
    useQueryClient: () => ({ setQueryData: vi.fn(), invalidateQueries: vi.fn() }),
  };
});

import { ChatThreadList } from "./chat-thread-list";
import { SESSION_LIST_VIRTUALIZE_AFTER } from "./session-history-list";

const TEST_RESOURCES = {
  en: { chat: enChat, issues: enIssues, layout: enLayout },
};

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

type RenderListOptions = {
  onArchive?: Mock<(session: ChatSession) => void>;
  onSelectSession?: Mock<(session: ChatSession) => void>;
  onPrefetchSession?: Mock<(sessionId: string) => void>;
  onNewProjectChat?: Mock<(projectId: string, agent: Agent) => void>;
  renderedSessions?: ChatSession[];
  renderedAgents?: Agent[];
  projects?: Project[];
};

function renderList(
  activeSessionId: string | null,
  {
    onArchive = vi.fn(),
    onSelectSession = vi.fn(),
    onPrefetchSession = vi.fn(),
    onNewProjectChat = vi.fn(),
    renderedSessions = sessions,
    renderedAgents = [agent],
    projects = [],
  }: RenderListOptions = {},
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
          projects={projects}
          onNewProjectChat={onNewProjectChat}
        />
      </I18nProvider>
    </VirtuosoMockContext.Provider>
  );
  const view = render(makeUi(renderedSessions, activeSessionId));
  return {
    onArchive,
    onSelectSession,
    onPrefetchSession,
    onNewProjectChat,
    rerenderList: (list: ChatSession[], activeId: string | null = activeSessionId) =>
      view.rerender(makeUi(list, activeId)),
  };
}

const ARCHIVE_LABEL = enChat.list.archive;

beforeEach(() => {
  pinnedItems = [];
  testFolders = [];
  testFolderOf = new Map();
  moveProject.mockClear();
  useSidebarTreeStore.setState({ expanded: [] });
});

function createDataTransfer() {
  const data = new Map<string, string>();
  const dt = {
    types: [] as string[],
    effectAllowed: "none",
    dropEffect: "none",
    setData(type: string, value: string) {
      data.set(type, value);
      if (!dt.types.includes(type)) dt.types.push(type);
    },
    getData(type: string) {
      return data.get(type) ?? "";
    },
  };
  return dt;
}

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
    fireEvent.click(screen.getByRole("button", { name: /Archived.*200/ }));
    expect(screen.getByText("Chat archived-0")).toBeInTheDocument();
    expect(screen.getAllByTestId("avatar-agent-1").length).toBeLessThan(30);
    expect(screen.queryByText("Chat archived-199")).not.toBeInTheDocument();
  });
});

describe("ChatThreadList project groups", () => {
  const projects = [
    { id: "project-alpha", title: "Alpha", icon: null, archived_at: null },
    { id: "project-beta", title: "Beta", icon: null, archived_at: null },
    { id: "project-empty", title: "Empty", icon: null, archived_at: null },
    {
      id: "project-archived",
      title: "Archived project",
      icon: null,
      archived_at: "2026-07-01T00:00:00Z",
    },
  ] as unknown as Project[];

  it("restores project and folder expansion from the workspace cache", () => {
    testFolders = [{ id: "folder-1", name: "Growth" }];
    testFolderOf = new Map([["project-alpha", "folder-1"]]);
    useSidebarTreeStore.setState({
      expanded: ["chat:project:closed:project-alpha", "chat:folder:open:folder-1"],
    });

    renderList(null, {
      renderedSessions: [
        makeSession({ id: "alpha-chat", project_id: "project-alpha" }),
      ],
      projects: [projects[0]!],
    });

    expect(screen.getByRole("button", { name: /Alpha \(1\)/ })).toHaveAttribute(
      "aria-expanded",
      "false",
    );
    expect(screen.getByRole("button", { name: /Growth \(1\)/ })).toHaveAttribute(
      "aria-expanded",
      "true",
    );

    fireEvent.click(screen.getByRole("button", { name: /Alpha \(1\)/ }));
    expect(useSidebarTreeStore.getState().expanded).toEqual(
      expect.arrayContaining([
        "chat:project:open:project-alpha",
        "chat:folder:open:folder-1",
      ]),
    );
  });

  it("collapses populated groups so every project remains visible, and can start a chat in an empty project", () => {
    const projectSessions = [
      ...Array.from({ length: 5 }, (_, index) =>
        makeSession({
          id: `alpha-${index}`,
          project_id: "project-alpha",
          updated_at: `2026-07-08T03:00:0${4 - index}Z`,
        }),
      ),
      ...Array.from({ length: 6 }, (_, index) =>
        makeSession({
          id: `beta-${index}`,
          project_id: "project-beta",
          updated_at: `2026-07-08T02:00:0${5 - index}Z`,
        }),
      ),
      makeSession({
        id: "archived-project-chat",
        project_id: "project-archived",
        updated_at: "2026-07-08T01:00:00Z",
      }),
    ];
    const { onNewProjectChat } = renderList(null, {
      renderedSessions: projectSessions,
      projects,
    });

    const alphaHeader = screen.getByRole("button", { name: /Alpha \(5\)/ });
    expect(alphaHeader).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("Chat alpha-0")).not.toBeInTheDocument();
    fireEvent.click(alphaHeader);
    expect(alphaHeader).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("Chat alpha-0")).toBeInTheDocument();

    const betaHeader = screen.getByRole("button", { name: /Beta \(6\)/ });
    expect(betaHeader).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("Chat beta-0")).not.toBeInTheDocument();
    fireEvent.click(betaHeader);
    expect(betaHeader).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("Chat beta-0")).toBeInTheDocument();

    expect(
      screen.getByRole("button", { name: /Empty \(0\)/ }),
    ).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("Chat archived-project-chat")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /Archived project/ }),
    ).not.toBeInTheDocument();
    const emptyHeader = screen.getByRole("button", { name: /Empty \(0\)/ });
    fireEvent.click(emptyHeader.parentElement!.querySelector('button:not([aria-expanded])')!);
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Alpha" }));
    expect(onNewProjectChat).toHaveBeenCalledWith("project-empty", agent);
  });

  it("keeps empty project groups available when there are no chats at all", () => {
    const { onNewProjectChat } = renderList(null, {
      renderedSessions: [],
      projects: [projects[2]!],
    });

    expect(
      screen.getByRole("button", { name: /Empty \(0\)/ }),
    ).toHaveAttribute("aria-expanded", "true");
    const emptyHeader = screen.getByRole("button", { name: /Empty \(0\)/ });
    fireEvent.click(emptyHeader.parentElement!.querySelector('button:not([aria-expanded])')!);
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Alpha" }));
    expect(onNewProjectChat).toHaveBeenCalledWith("project-empty", agent);
  });

  it("puts project groups above the long history tail", () => {
    renderList(null, {
      renderedSessions: [
        makeSession({
          id: "project-chat",
          project_id: "project-alpha",
          updated_at: "2026-07-08T01:00:00Z",
        }),
        makeSession({
          id: "loose-chat",
          updated_at: "2026-07-08T03:00:00Z",
        }),
      ],
      projects: [projects[0]!],
    });

    const projectsLabel = screen.getByText("Projects");
    const historyLabel = screen.getByText("Chat history");
    expect(
      projectsLabel.compareDocumentPosition(historyLabel) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /Alpha \(1\)/ }));
    expect(screen.getByText("Chat project-chat")).toBeInTheDocument();
    expect(screen.getByText("Chat loose-chat")).toBeInTheDocument();
  });

  it("keeps project creation out of the section heading while retaining row actions", () => {
    renderList(null, { projects: [projects[0]!] });

    expect(
      screen.queryByRole("button", { name: "New project" }),
    ).not.toBeInTheDocument();
    expect(screen.getByTestId("project-menu")).toBeInTheDocument();
  });

  it("labels project pinning as placement at the top", () => {
    renderList(null, { projects: [projects[0]!] });

    expect(screen.getByTestId("project-menu")).toHaveAttribute(
      "data-pin-label",
      enChat.list.pin_project,
    );
    expect(screen.getByTestId("project-menu")).toHaveAttribute(
      "data-unpin-label",
      enChat.list.unpin_project,
    );
  });

  it("can collapse the history section independently", () => {
    renderList(null, {
      renderedSessions: [
        makeSession({ id: "history-chat", project_id: null }),
        makeSession({ id: "project-chat", project_id: "project-alpha" }),
      ],
      projects: [projects[0]!],
    });

    const historyHeader = screen.getByRole("button", { name: "Chat history" });
    expect(historyHeader).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("Chat history-chat")).toBeInTheDocument();
    fireEvent.click(historyHeader);
    expect(historyHeader).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("Chat history-chat")).not.toBeInTheDocument();
  });

  it("keeps projects and history in one scrolling group list", () => {
    renderList(null, {
      renderedSessions: [
        makeSession({ id: "history-chat", project_id: null }),
        makeSession({ id: "project-chat", project_id: "project-alpha" }),
      ],
      projects: [projects[0]!],
    });

    const scrollGroup = screen.getByTestId("chat-groups-scroll");
    const projectsSection = screen.getByTestId("chat-section-projects");
    const historySection = screen.getByTestId("chat-section-history");
    expect(scrollGroup).toContainElement(projectsSection);
    expect(scrollGroup).toContainElement(historySection);
    expect(historySection).not.toHaveClass("flex-1");
  });

  it("files a dragged chat into a project and can move it back to history", () => {
    setProjectMutate.mockClear();
    renderList(null, { projects: [projects[0]!] });

    const row = screen.getByText("Chat s1").closest("[data-chat-thread-row]")!;
    const header = screen
      .getByRole("button", { name: /Alpha \(0\)/ })
      .parentElement!;
    expect(screen.getByRole("button", { name: /Alpha \(0\)/ })).toHaveAttribute("draggable", "true");

    const dt = createDataTransfer();
    fireEvent.dragStart(row, { dataTransfer: dt });
    fireEvent.dragOver(header, { dataTransfer: dt });
    fireEvent.drop(header, { dataTransfer: dt });
    expect(setProjectMutate).toHaveBeenCalledWith({
      sessionId: "s1",
      projectId: "project-alpha",
    });

    const history = document.querySelector('[data-chat-section="history"]')!;
    fireEvent.drop(history, { dataTransfer: dt });
    expect(setProjectMutate).toHaveBeenLastCalledWith({
      sessionId: "s1",
      projectId: null,
    });
  });

  it("reorders projects by dragging one project header onto another", () => {
    updateProjectPrefs.mockClear();
    renderList(null, { projects: [projects[0]!, projects[1]!] });

    const source = screen.getByRole("button", { name: /Beta \(0\)/ });
    const target = screen.getByRole("button", { name: /Alpha \(0\)/ }).parentElement!;
    const dt = createDataTransfer();

    fireEvent.dragStart(source, { dataTransfer: dt });
    expect(dt.getData("application/x-multica-project")).toBe("project-beta");
    fireEvent.dragOver(target, { dataTransfer: dt });
    expect(target).toHaveAttribute("data-chat-project-drop-target", "true");
    fireEvent.drop(target, { dataTransfer: dt });

    expect(updateProjectPrefs).toHaveBeenCalledWith({
      projectOrder: ["project-beta", "project-alpha"],
      projectSettings: { ordering: "manual" },
    });
  });
});

describe("ChatThreadList manual order, pins and folders", () => {
  beforeEach(() => {
    useChatOrderStore.setState({ order: [] });
    setProjectMutate.mockClear();
    updateProjectPrefs.mockClear();
  });

  const rowIds = () =>
    Array.from(
      document.querySelectorAll("[data-chat-thread-row]"),
      (element) => element.getAttribute("data-chat-thread-row"),
    );

  it("reorders chats by dropping one row onto another", () => {
    renderList(null);

    const source = screen.getByText("Chat s3").closest("[data-chat-thread-row]")!;
    const target = screen.getByText("Chat s1").closest("[data-chat-thread-row]")!;
    const dt = createDataTransfer();

    fireEvent.dragStart(source, { dataTransfer: dt });
    fireEvent.dragOver(target, { dataTransfer: dt });
    expect(target).toHaveAttribute("data-chat-session-drop-target", "true");
    fireEvent.drop(target, { dataTransfer: dt });

    expect(useChatOrderStore.getState().order).toEqual(["s3", "s1", "s2"]);
    expect(rowIds()).toEqual(["s3", "s1", "s2"]);
  });

  it("moves a chat to the target chat's project while reordering it", () => {
    const projectSessions = [
      makeSession({
        id: "alpha-1",
        project_id: "project-alpha",
        updated_at: "2026-07-08T03:00:00Z",
      }),
      makeSession({
        id: "alpha-2",
        project_id: "project-alpha",
        updated_at: "2026-07-08T02:00:00Z",
      }),
      makeSession({
        id: "beta-1",
        project_id: "project-beta",
        updated_at: "2026-07-08T01:00:00Z",
      }),
    ];
    renderList(null, {
      renderedSessions: projectSessions,
      projects: [
        { id: "project-alpha", title: "Alpha", icon: null, archived_at: null },
        { id: "project-beta", title: "Beta", icon: null, archived_at: null },
      ] as unknown as Project[],
    });

    fireEvent.click(screen.getByRole("button", { name: /Alpha \(2\)/ }));
    fireEvent.click(screen.getByRole("button", { name: /Beta \(1\)/ }));
    const source = screen.getByText("Chat beta-1").closest("[data-chat-thread-row]")!;
    const target = screen.getByText("Chat alpha-1").closest("[data-chat-thread-row]")!;
    const dt = createDataTransfer();

    fireEvent.dragStart(source, { dataTransfer: dt });
    fireEvent.drop(target, { dataTransfer: dt });

    expect(setProjectMutate).toHaveBeenCalledWith({
      sessionId: "beta-1",
      projectId: "project-alpha",
    });
    expect(useChatOrderStore.getState().order).toEqual([
      "beta-1",
      "alpha-1",
      "alpha-2",
    ]);
  });

  it("sorts pinned projects above unpinned projects", () => {
    pinnedItems = [{ item_type: "project", item_id: "project-beta" }];
    renderList(null, {
      projects: [
        { id: "project-alpha", title: "Alpha", icon: null, archived_at: null },
        { id: "project-beta", title: "Beta", icon: null, archived_at: null },
      ] as unknown as Project[],
    });

    const alpha = screen.getByRole("button", { name: /Alpha \(0\)/ });
    const beta = screen.getByRole("button", { name: /Beta \(0\)/ });
    expect(
      beta.compareDocumentPosition(alpha) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(within(beta).getByLabelText(enChat.list.pinned)).toBeInTheDocument();
  });

  it("renders folders and files a dragged project into one", () => {
    testFolders = [{ id: "folder-1", name: "Growth" }];
    testFolderOf = new Map([["project-alpha", "folder-1"]]);
    renderList(null, {
      projects: [
        { id: "project-alpha", title: "Alpha", icon: null, archived_at: null },
        { id: "project-beta", title: "Beta", icon: null, archived_at: null },
      ] as unknown as Project[],
    });

    const folderHeader = screen
      .getByRole("button", { name: /Growth \(1\)/ })
      .parentElement!;
    expect(
      screen.getByRole("button", { name: "Folder actions Growth" }),
    ).toHaveAttribute("data-show-trigger", "true");
    expect(screen.getByRole("button", { name: /Alpha \(0\)/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Beta \(0\)/ })).toBeInTheDocument();
    const filedProject = screen
      .getByTestId("chat-section-projects")
      .querySelector('[data-chat-project-group="project-alpha"]');
    expect(filedProject?.parentElement).toHaveClass("ml-2");

    const source = screen.getByRole("button", { name: /Beta \(0\)/ });
    const dt = createDataTransfer();
    fireEvent.dragStart(source, { dataTransfer: dt });
    fireEvent.dragOver(folderHeader, { dataTransfer: dt });
    expect(folderHeader).toHaveAttribute("data-chat-folder-drop-target", "true");
    fireEvent.drop(folderHeader, { dataTransfer: dt });

    expect(moveProject).toHaveBeenCalledWith("project-beta", "folder-1");
    expect(updateProjectPrefs).toHaveBeenCalledWith(
      expect.objectContaining({ projectSettings: { ordering: "manual" } }),
    );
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
    fireEvent.click(screen.getByRole("button", { name: /Archived.*2/ }));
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
});

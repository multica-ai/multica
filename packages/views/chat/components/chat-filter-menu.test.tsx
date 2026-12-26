// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useChatFilterStore } from "@multica/core/chat/filter-store";
import {
  computeChatFilterFacets,
  EMPTY_CHAT_FILTERS,
  type ChatTab,
} from "@multica/core/chat/filters";
import { projectKeys } from "@multica/core/projects/queries";
import type { Agent, ChatSession, Project } from "@multica/core/types";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { ChatFilterMenu } from "./chat-filter-menu";
import { ChatFilterChipsBar } from "./chat-filter-options";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="actor-avatar" />,
}));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useWorkspaceSlug: () => "acme",
    useRequiredWorkspaceSlug: () => "acme",
    useWorkspacePaths: () => actual.paths.workspace("acme"),
  };
});

function makeAgent(id: string, name: string): Agent {
  return {
    id,
    workspace_id: "ws-1",
    runtime_id: "rt-1",
    name,
    description: "",
    instructions: "",
    avatar_url: null,
    runtime_mode: "cloud",
    runtime_config: {},
    custom_args: [],
    visibility: "workspace",
    permission_mode: "public_to",
    invocation_targets: [],
    status: "idle",
    max_concurrent_tasks: 1,
    model: "claude",
    owner_id: "u1",
    skills: [],
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    archived_at: null,
    archived_by: null,
  };
}

function makeProject(id: string, title: string): Project {
  return {
    id,
    workspace_id: "ws-1",
    title,
    description: null,
    status: "in_progress",
    priority: "medium",
    icon: null,
    color: "#3b82f6",
    lead_id: null,
    owner_id: "u1",
    visibility: "workspace",
    issue_workflow_id: null,
    position: 0,
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    archived_at: null,
  } as unknown as Project;
}

function makeSession(overrides: Partial<ChatSession> = {}): ChatSession {
  return {
    id: "s1",
    workspace_id: "ws-1",
    agent_id: "agent-1",
    creator_id: "u1",
    project_id: "proj-1",
    title: "Chat",
    status: "active",
    has_unread: false,
    unread_count: 0,
    created_at: "2026-12-16T08:00:00Z",
    updated_at: "2026-12-16T10:00:00Z",
    ...overrides,
  };
}

describe("ChatFilterMenu & ChatFilterChipsBar", () => {
  const agents = [makeAgent("agent-1", "Coder"), makeAgent("agent-2", "Reviewer")];
  const projects = [makeProject("proj-1", "Core App")];
  const sessions = [
    makeSession({ id: "s1", agent_id: "agent-1", project_id: "proj-1", unread_count: 2, has_unread: true }),
    makeSession({ id: "s2", agent_id: "agent-2", project_id: null, unread_count: 0, has_unread: false }),
  ];

  function Harness({ tab = "chats" }: { tab?: ChatTab }) {
    const filters = useChatFilterStore((s) => s.filtersByWorkspace["ws-1"] ?? EMPTY_CHAT_FILTERS);
    const facets = computeChatFilterFacets(sessions, filters, {
      tab,
      runningSessionIds: new Set(["s1"]),
      waitingSessionIds: new Set(["s2"]),
      now: new Date("2026-12-16T14:00:00Z"),
    });
    const nav: NavigationAdapter = {
      push: vi.fn(),
      replace: vi.fn(),
      back: vi.fn(),
      pathname: "/acme/chat",
      searchParams: new URLSearchParams(),
      hash: "",
      getShareableUrl: (path) => path,
    };
    return (
      <NavigationProvider value={nav}>
        <ChatFilterMenu tab={tab} filters={filters} facets={facets} agents={agents} />
        <ChatFilterChipsBar tab={tab} filters={filters} agents={agents} />
      </NavigationProvider>
    );
  }

  let qc: QueryClient;

  beforeEach(() => {
    localStorage.clear();
    useChatFilterStore.setState({ filtersByWorkspace: {} });
    qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    qc.setQueryData(projectKeys.list("ws-1"), { projects, total: projects.length });
  });

  afterEach(() => {
    cleanup();
    document.body.innerHTML = "";
    qc.clear();
    vi.restoreAllMocks();
  });

  function openMenu(name = "Filter chats") {
    const trigger = screen.getByRole("button", { name });
    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);
  }

  it("groups dimensions into Chat and Live status on active tab and hides Live status on archived tab", async () => {
    const { rerender } = renderWithI18n(
      <QueryClientProvider client={qc}>
        <Harness tab="chats" />
      </QueryClientProvider>,
    );

    openMenu();

    const chatGroup = await screen.findByText("Chat");
    const liveGroup = screen.getByText("Live status");
    expect(chatGroup.compareDocumentPosition(liveGroup) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    for (const name of ["Read state", "Agent", "Project", "Last active", "Agent status", "Wakeup"]) {
      const pattern = name === "Agent" ? /^Agent$/ : new RegExp(`^${name}`);
      expect(screen.getByRole("menuitem", { name: pattern })).toBeInTheDocument();
    }
    expect(screen.queryByRole("menuitem", { name: "Reset all filters" })).not.toBeInTheDocument();

    rerender(
      <QueryClientProvider client={qc}>
        <Harness tab="archived" />
      </QueryClientProvider>,
    );

    expect(screen.getByText("Chat")).toBeInTheDocument();
    expect(screen.queryByText("Live status")).not.toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: /^Read state/ })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: /^Agent/ })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: /^Project/ })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: /^Last active/ })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: /^Agent status/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: /^Wakeup/ })).not.toBeInTheDocument();
  });

  it("pins active filters on top with inline operator and value summary", async () => {
    const store = useChatFilterStore.getState();
    store.toggleAgent("ws-1", "agent-1");
    store.setNegated("ws-1", "agent", true);

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <Harness tab="chats" />
      </QueryClientProvider>,
    );

    openMenu("1 active filter");

    expect(await screen.findByText("Active")).toBeInTheDocument();
    const agentItem = screen.getByRole("menuitem", { name: /^Agent(?! status)/ });
    expect(agentItem).toHaveTextContent(/is not/);
    expect(agentItem).toHaveTextContent(/Coder/);
    // Pinned once: not repeated inside the Chat group.
    expect(screen.getAllByRole("menuitem", { name: /^Agent(?! status)/ })).toHaveLength(1);
  });

  it("searches fields and values from the top search input and toggles matches in one click", async () => {
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <Harness tab="chats" />
      </QueryClientProvider>,
    );

    openMenu();

    const searchInput = await screen.findByRole("textbox", { name: "Filter by field or value..." });

    fireEvent.change(searchInput, { target: { value: "last 7" } });
    fireEvent.click(await screen.findByRole("menuitemcheckbox", { name: /Last active.*Last 7 days/ }));
    expect(useChatFilterStore.getState().filtersByWorkspace["ws-1"]?.activity).toBe("last_7_days");

    fireEvent.change(searchInput, { target: { value: "Core App" } });
    fireEvent.click(await screen.findByRole("menuitemcheckbox", { name: /Project.*Core App/ }));
    expect(useChatFilterStore.getState().filtersByWorkspace["ws-1"]?.projectIds).toEqual(["proj-1"]);

    fireEvent.change(searchInput, { target: { value: "Agent" } });
    expect(await screen.findByText("Fields")).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: /^Agent$/ })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: /^Agent status$/ })).toBeInTheDocument();

    fireEvent.change(searchInput, { target: { value: "nonexistent-xyz" } });
    expect(await screen.findByText("No results")).toBeInTheDocument();
  });

  it("resets active filters from the bottom button while preserving chats-only filters on archived tab", async () => {
    const store = useChatFilterStore.getState();
    store.setUnreadOnly("ws-1", true);
    store.toggleAgent("ws-1", "agent-1");
    store.setAgentState("ws-1", "running");
    store.setWaitingOnly("ws-1", true);

    const { rerender } = renderWithI18n(
      <QueryClientProvider client={qc}>
        <Harness tab="archived" />
      </QueryClientProvider>,
    );

    openMenu("2 active filters");
    fireEvent.click(await screen.findByRole("menuitem", { name: "Reset all filters" }));

    const afterArchivedReset = useChatFilterStore.getState().filtersByWorkspace["ws-1"];
    expect(afterArchivedReset?.unreadOnly).toBe(false);
    expect(afterArchivedReset?.agentIds).toEqual([]);
    expect(afterArchivedReset?.agentState).toBe("running");
    expect(afterArchivedReset?.waitingOnly).toBe(true);

    rerender(
      <QueryClientProvider client={qc}>
        <Harness tab="chats" />
      </QueryClientProvider>,
    );

    openMenu("2 active filters");
    fireEvent.click(await screen.findByRole("menuitem", { name: "Reset all filters" }));
    expect(useChatFilterStore.getState().filtersByWorkspace["ws-1"]).toBeUndefined();
  });

  it("renders active filter chips and preserves chats-only filters when clearing archived tab", async () => {
    useChatFilterStore.getState().setUnreadOnly("ws-1", true);
    useChatFilterStore.getState().toggleAgent("ws-1", "agent-1");
    useChatFilterStore.getState().setNegated("ws-1", "agent", true);
    useChatFilterStore.getState().toggleProject("ws-1", "__no_project__");
    useChatFilterStore.getState().setActivity("ws-1", "last_7_days");
    useChatFilterStore.getState().setAgentState("ws-1", "running");
    useChatFilterStore.getState().setWaitingOnly("ws-1", true);

    const { rerender } = renderWithI18n(
      <QueryClientProvider client={qc}>
        <Harness tab="chats" />
      </QueryClientProvider>,
    );

    expect(screen.getByRole("button", { name: "6 active filters" })).toBeInTheDocument();
    expect(screen.getByText("Coder")).toBeInTheDocument();
    expect(screen.getByText("No project")).toBeInTheDocument();
    expect(screen.getByText("Last 7 days")).toBeInTheDocument();
    expect(screen.getByText("Running")).toBeInTheDocument();

    // Remove Read state chip on chats tab.
    fireEvent.click(screen.getByRole("button", { name: "Remove Read state filter" }));
    expect(useChatFilterStore.getState().filtersByWorkspace["ws-1"]?.unreadOnly).toBe(false);

    // On archived tab, clearing filters keeps chats-tab-only selections stored.
    rerender(
      <QueryClientProvider client={qc}>
        <Harness tab="archived" />
      </QueryClientProvider>,
    );
    await waitFor(() =>
      expect(screen.queryByText("Running")).not.toBeInTheDocument(),
    );
    fireEvent.click(screen.getByRole("button", { name: "Clear" }));
    const stored = useChatFilterStore.getState().filtersByWorkspace["ws-1"];
    expect(stored?.agentIds).toEqual([]);
    expect(stored?.agentState).toBe("running");
    expect(stored?.waitingOnly).toBe(true);
  });

  it("keeps Project and Agent submenu headers fixed inside a non-scrolling flex shell with a single inner list scrollbar", async () => {
    const manyProjects = [makeProject("proj-1", "Core App"), makeProject("proj-2", "Design System")];
    qc.setQueryData(projectKeys.list("ws-1"), { projects: manyProjects, total: manyProjects.length });

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <Harness tab="chats" />
      </QueryClientProvider>,
    );

    openMenu();
    fireEvent.click(await screen.findByRole("menuitem", { name: /^Project$/ }));

    const projectSearch = await screen.findByPlaceholderText("Filter...");
    const projectSubContent = projectSearch.closest('[data-slot="dropdown-menu-sub-content"]');
    expect(projectSubContent).not.toBeNull();
    expect(projectSubContent).toHaveClass("flex", "flex-col", "overflow-hidden", "p-0");
    expect(projectSubContent).not.toHaveClass("overflow-y-auto");

    const projectOperatorGroup = projectSubContent?.querySelector('[data-slot="dropdown-menu-radio-group"]');
    const projectSeparator = projectSubContent?.querySelector('[data-slot="dropdown-menu-separator"]');
    const projectSearchWrapper = projectSearch.parentElement;
    expect(projectOperatorGroup).toHaveClass("shrink-0");
    expect(projectSeparator).toHaveClass("shrink-0");
    expect(projectSearchWrapper).toHaveClass("shrink-0");
    expect(projectSearchWrapper?.parentElement).toBe(projectSubContent);

    const projectScrollContainers = projectSubContent?.querySelectorAll(".overflow-y-auto");
    expect(projectScrollContainers).toHaveLength(1);
    const projectScroller = projectScrollContainers?.[0];
    expect(projectScroller).toHaveClass("min-h-0", "overflow-x-hidden", "max-h-64");
    expect(projectScroller).toContainElement(screen.getByRole("menuitemcheckbox", { name: /Core App/ }));

    fireEvent.change(projectSearch, { target: { value: "Design" } });
    expect(screen.getByRole("menuitemcheckbox", { name: /Design System/ })).toBeInTheDocument();
    expect(screen.queryByRole("menuitemcheckbox", { name: /Core App/ })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("menuitem", { name: /^Agent(?! status)/ }));
    const coderItem = await screen.findByRole("menuitemcheckbox", { name: /Coder/ });
    const agentSubContent = coderItem.closest('[data-slot="dropdown-menu-sub-content"]');
    expect(agentSubContent).not.toBeNull();
    expect(agentSubContent).toHaveClass("flex", "flex-col", "overflow-hidden", "p-0");
    expect(agentSubContent).not.toHaveClass("overflow-y-auto");

    const agentOperatorGroup = agentSubContent?.querySelector('[data-slot="dropdown-menu-radio-group"]');
    const agentSeparator = agentSubContent?.querySelector('[data-slot="dropdown-menu-separator"]');
    expect(agentOperatorGroup).toHaveClass("shrink-0");
    expect(agentSeparator).toHaveClass("shrink-0");

    const agentScrollContainers = agentSubContent?.querySelectorAll(".overflow-y-auto");
    expect(agentScrollContainers).toHaveLength(1);
    expect(agentScrollContainers?.[0]).toHaveClass("min-h-0", "overflow-x-hidden", "max-h-72");
    expect(agentScrollContainers?.[0]).toContainElement(coderItem);
  });
});

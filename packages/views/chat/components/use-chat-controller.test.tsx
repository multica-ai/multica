import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient } from "@tanstack/react-query";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import { toast } from "sonner";
import type { Agent, ChatMessage, ChatPendingTask, ChatSession, Project } from "@multica/core/types";

interface QueuedRestore {
  id: string;
  content: string;
  attachments?: unknown[];
  sessionId: string;
}

// --- Shared mutable state (hoisted so vi.mock factories can reach it) --------
const h = vi.hoisted(() => {
  const store = {
    activeSessionId: null as string | null,
    selectedAgentId: null as string | null,
    selectedProjectId: null as string | null,
    setActiveSession: vi.fn((id: string | null) => {
      store.activeSessionId = id;
    }),
    setSelectedAgentId: vi.fn((id: string | null) => {
      store.selectedAgentId = id;
    }),
    setSelectedProjectId: vi.fn((id: string | null) => {
      store.selectedProjectId = id;
    }),
    requestComposerFocus: vi.fn(),
    appliedDraftRestoreIds: [] as string[],
    markDraftRestoreApplied: vi.fn((id: string) => {
      if (!store.appliedDraftRestoreIds.includes(id)) {
        store.appliedDraftRestoreIds = [...store.appliedDraftRestoreIds, id];
      }
    }),
    forgetDraftRestoreApplied: vi.fn((id: string) => {
      store.appliedDraftRestoreIds = store.appliedDraftRestoreIds.filter((x) => x !== id);
    }),
    // Server-less restores (a failed send, a synchronous cancel) queue per session
    // and are persisted; the shared slot never holds one for another session.
    pendingSendRestores: {} as Record<string, QueuedRestore[]>,
    enqueuePendingSendRestore: vi.fn((r: QueuedRestore) => {
      const existing = store.pendingSendRestores[r.sessionId] ?? [];
      if (existing.some((q) => q.id === r.id)) return;
      store.pendingSendRestores = {
        ...store.pendingSendRestores,
        [r.sessionId]: [...existing, r],
      };
    }),
    dequeuePendingSendRestore: vi.fn((sessionId: string, restoreId: string) => {
      const existing = store.pendingSendRestores[sessionId] ?? [];
      const remaining = existing.filter((q) => q.id !== restoreId);
      const next = { ...store.pendingSendRestores };
      if (remaining.length > 0) next[sessionId] = remaining;
      else delete next[sessionId];
      store.pendingSendRestores = next;
    }),
  };
  const queryClient = {
    getQueryData: vi.fn(),
    ensureQueryData: vi.fn(),
    setQueryData: vi.fn(),
    invalidateQueries: vi.fn(),
    cancelQueries: vi.fn(),
  };
  return {
    store,
    queryClient,
    listRuntimes: vi.fn(),
    archivedMutate: vi.fn(),
    markReadMutate: vi.fn(),
    // Stable across renders so tests can assert on it; lazy-creates the session
    // a new chat's first send needs.
    createSessionMutate: vi.fn(async () => ({ id: "new-session" })),
    // Foreground gate for the auto mark-read effect; tests flip it.
    appForeground: { value: true },
    currentWorkspaceId: "ws-1",
    consumeRestoreMutate: vi.fn(),
    setProjectMutate: vi.fn(),
    removeFromCaches: vi.fn(),
    // useQuery reads these so each test can vary the loaded data.
    sessions: [] as ChatSession[],
    agents: [] as Agent[],
    projects: [] as Project[],
    pendingTask: null as ChatPendingTask | null,
    messagesQueryEnabled: undefined as boolean | undefined,
    draftRestores: null as
      | { restores: { id: string; chat_session_id: string; content: string }[] }
      | null,
  };
});

vi.mock("@multica/core/chat/queries", async (original) => ({
  ...await original<typeof import("@multica/core/chat/queries")>(),
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => h.currentWorkspaceId }));
vi.mock("@multica/core/platform", () => ({
  getCurrentWsId: () => h.currentWorkspaceId,
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (sel: (s: { user: { id: string } }) => unknown) =>
    sel({ user: { id: "user-1" } }),
}));
vi.mock("@multica/core/workspace/queries", () => ({
  agentListOptions: () => ({ queryKey: ["agents"] }),
  memberListOptions: () => ({ queryKey: ["members"] }),
}));
vi.mock("@multica/core/projects/queries", () => ({
  projectListOptions: () => ({ queryKey: ["projects"] }),
}));
// Steerable per test: the invoke rule is what decides whether an OPEN session's
// agent is still runnable. Default true so every existing case is unaffected.
const invokableAgentIds = vi.hoisted(() => ({ current: null as string[] | null }));
vi.mock("../../issues/components/pickers/assignee-picker", () => ({
  canAssignAgent: (agent: { id: string }) =>
    invokableAgentIds.current === null ||
    invokableAgentIds.current.includes(agent.id),
}));
vi.mock("@multica/core/api", () => ({
  ApiError: class ApiError extends Error {
    constructor(
      message: string,
      readonly status: number,
    ) {
      super(message);
    }
  },
  api: {
    listRuntimes: h.listRuntimes,
    sendChatMessage: vi.fn(),
    cancelTaskById: vi.fn(),
    clearQueuedChatTasks: vi.fn(),
    prioritizeQueuedChatTask: vi.fn(),
    reorderQueuedChatTasks: vi.fn(),
    updateQueuedChatTask: vi.fn(),
  },
  // Names the 403 that a revoked invoke permission raises (MUL-4525); plain
  // failures have no reason code.
  dispatchReasonCode: () => undefined,
  errorCode: (err: { body?: { code?: string } }) => err.body?.code,
}));
vi.mock("@multica/core/agents", () => ({
  isAgentRuntimeBound: (agent: { runtime_id: string; runtime_bound?: boolean }) =>
    agent.runtime_bound !== false && agent.runtime_id.length > 0,
  useAgentPresenceDetail: () => ({ availability: "online" }),
  useWorkspaceAgentAvailability: () => "available",
}));
vi.mock("@multica/core/hooks/use-file-upload", () => ({
  useFileUpload: () => ({ uploadWithToast: vi.fn() }),
}));
vi.mock("@multica/core/chat/mutations", () => ({
  useCreateChatSession: () => ({ mutateAsync: h.createSessionMutate }),
  useMarkChatSessionRead: () => ({ mutate: h.markReadMutate }),
  useSetChatSessionArchived: () => ({ mutate: h.archivedMutate }),
  useSetChatSessionProject: () => ({
    mutate: h.setProjectMutate,
    isPending: false,
  }),
  useConsumeChatDraftRestore: () => ({ mutate: h.consumeRestoreMutate }),
}));
vi.mock("../../common/use-app-foreground", () => ({
  useAppForeground: () => h.appForeground.value,
}));
vi.mock("@multica/core/chat", () => ({
  useChatStore: Object.assign(
    (sel: (s: typeof h.store) => unknown) => sel(h.store),
    { getState: () => h.store },
  ),
}));
vi.mock("@multica/core/navigation", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/navigation")>();
  return {
    ...actual,
    useV1SidebarPrefs: () => ({ ...actual.DEFAULT_V1_SIDEBAR_PREFS, loaded: false }),
    useV1SidebarActions: () => ({ addAgent: vi.fn(), removeAgent: vi.fn(), reorderAgents: vi.fn() }),
  };
});
vi.mock("@multica/core/realtime", () => ({
  removeChatMessageFromCaches: h.removeFromCaches,
}));
vi.mock("@multica/core/logger", () => {
  const noop = { info: vi.fn(), warn: vi.fn(), error: vi.fn(), debug: vi.fn() };
  return {
    createLogger: () => noop,
    noopLogger: noop,
  };
});
vi.mock("../../i18n", () => ({ useT: () => ({ t: () => "x" }) }));
vi.mock("sonner", () => ({ toast: { error: vi.fn(), success: vi.fn(), message: vi.fn(), warning: vi.fn() } }));

vi.mock("@tanstack/react-query", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@tanstack/react-query")>();
  return {
    ...actual,
    useQuery: (options: { queryKey?: unknown[] }) => {
      const key = options.queryKey ?? [];
      if (key.includes("agents")) return { data: h.agents };
      if (key.includes("members")) {
        return { data: [{ user_id: "user-1", role: "admin" }] };
      }
      if (key.includes("runtimes")) return { data: [] };
      if (key.includes("sessions")) return { data: h.sessions, isSuccess: true };
      if (key.includes("projects")) return { data: h.projects, isSuccess: true };
      if (key.includes("pending-task")) return { data: h.pendingTask };
      if (key.includes("draft-restores")) return { data: h.draftRestores };
      return { data: null };
    },
    useInfiniteQuery: (options: { enabled?: boolean }) => {
      h.messagesQueryEnabled = options.enabled;
      return {
        data: undefined,
        isLoading: false,
        fetchNextPage: vi.fn(),
        hasNextPage: false,
        isFetchingNextPage: false,
      };
    },
    useQueryClient: () => h.queryClient,
  };
});

import { useChatController, useChatWorkspaceController } from "./use-chat-controller";
import { api, ApiError } from "@multica/core/api";
import { chatKeys } from "@multica/core/chat/queries";

// --- Fixtures ---------------------------------------------------------------
function makeSession(
  overrides: Partial<ChatSession> & Pick<ChatSession, "id" | "agent_id">,
): ChatSession {
  return {
    workspace_id: "ws-1",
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

const agentA = {
  id: "agent-a",
  name: "Alpha",
  runtime_id: "runtime-a",
  runtime_bound: true,
} as unknown as Agent;
const agentB = {
  id: "agent-b",
  name: "Beta",
  runtime_id: "runtime-b",
  runtime_bound: true,
} as unknown as Agent;

// Descending updated_at → sortChatSessions renders them sA, sB, sC.
const sA = makeSession({ id: "sA", agent_id: "agent-a", updated_at: "2026-07-08T03:00:00Z" });
const sB = makeSession({ id: "sB", agent_id: "agent-b", updated_at: "2026-07-08T02:00:00Z" });
const sC = makeSession({ id: "sC", agent_id: "agent-a", updated_at: "2026-07-08T01:00:00Z" });

function setup(
  activeSessionId: string | null,
  sessions: ChatSession[],
  agents: Agent[],
  pendingTask: ChatPendingTask | null = null,
) {
  h.store.activeSessionId = activeSessionId;
  h.store.selectedAgentId = null;
  h.store.selectedProjectId = null;
  h.sessions = sessions;
  h.agents = agents;
  h.projects = [];
  h.pendingTask = pendingTask;
  const { result } = renderHook(() => useChatController());
  // Ignore any render-time store writes (self-heal etc.); we assert only the
  // effect of the call under test.
  h.store.setActiveSession.mockClear();
  h.store.setSelectedAgentId.mockClear();
  h.store.setSelectedProjectId.mockClear();
  h.archivedMutate.mockClear();
  return result;
}

describe("useChatController project context", () => {
  const project = {
    id: "project-a",
    workspace_id: "ws-1",
    title: "Project Alpha",
  } as Project;
  const otherProject = {
    id: "project-b",
    workspace_id: "ws-1",
    title: "Project Beta",
  } as Project;

  beforeEach(() => {
    h.store.setActiveSession.mockClear();
    h.store.setSelectedProjectId.mockClear();
    h.createSessionMutate.mockClear();
    h.setProjectMutate.mockClear();
    h.createSessionMutate.mockResolvedValue({ id: "new-session" });
  });

  afterEach(() => {
    h.store.selectedProjectId = null;
    h.projects = [];
  });

  it("removes the project from the current chat without leaving it", () => {
    const projectSession = makeSession({
      id: "project-session",
      agent_id: "agent-a",
      project_id: project.id,
    });
    h.store.activeSessionId = projectSession.id;
    h.store.selectedProjectId = project.id;
    h.sessions = [projectSession];
    h.agents = [agentA];
    h.projects = [project];

    const { result } = renderHook(() => useChatController());
    h.store.setActiveSession.mockClear();
    h.store.setSelectedProjectId.mockClear();

    act(() => result.current.handleProjectChange(null));

    expect(h.setProjectMutate).toHaveBeenCalledWith({
      sessionId: projectSession.id,
      projectId: null,
    });
    expect(h.store.setSelectedProjectId).not.toHaveBeenCalled();
    expect(h.store.setActiveSession).not.toHaveBeenCalled();
  });

  it("starts a fresh chat when switching an existing chat to another project", () => {
    const projectSession = makeSession({
      id: "project-session",
      agent_id: "agent-a",
      project_id: project.id,
    });
    h.store.activeSessionId = projectSession.id;
    h.store.selectedProjectId = project.id;
    h.sessions = [projectSession];
    h.agents = [agentA];
    h.projects = [project, otherProject];

    const { result } = renderHook(() => useChatController());
    h.store.setActiveSession.mockClear();
    h.store.setSelectedProjectId.mockClear();

    act(() => result.current.handleProjectChange(otherProject.id));

    expect(h.setProjectMutate).not.toHaveBeenCalled();
    expect(h.store.setSelectedProjectId).toHaveBeenCalledWith(otherProject.id);
    expect(h.store.setActiveSession).toHaveBeenCalledWith(null);
  });

  it("pins the fresh chat to the open session's agent when selectedAgentId is stale", () => {
    // The open session belongs to agent B, but the persisted preference is
    // still agent A. Switching to another project clears the active session,
    // which would otherwise drop selection back to the stale agent A and send
    // the lazily-created chat to the wrong agent (MUL-5150 regression). The
    // switch must first sync selectedAgentId to the open session's agent.
    const projectSession = makeSession({
      id: "project-session",
      agent_id: agentB.id,
      project_id: project.id,
    });
    h.store.activeSessionId = projectSession.id;
    h.store.selectedAgentId = agentA.id; // stale preference for a different agent
    h.store.selectedProjectId = project.id;
    h.sessions = [projectSession];
    h.agents = [agentA, agentB];
    h.projects = [project, otherProject];

    const { result } = renderHook(() => useChatController());
    h.store.setActiveSession.mockClear();
    h.store.setSelectedAgentId.mockClear();
    h.store.setSelectedProjectId.mockClear();

    act(() => result.current.handleProjectChange(otherProject.id));

    expect(h.store.setSelectedAgentId).toHaveBeenCalledWith(agentB.id);
    expect(h.store.setSelectedProjectId).toHaveBeenCalledWith(otherProject.id);
    expect(h.store.setActiveSession).toHaveBeenCalledWith(null);
  });

  it("does not write project changes into the new-chat draft while an active session resolves", () => {
    h.store.activeSessionId = "loading-session";
    h.store.selectedProjectId = project.id;
    h.sessions = [];
    h.agents = [agentA];
    h.projects = [project];

    const { result } = renderHook(() => useChatController());
    h.store.setActiveSession.mockClear();
    h.store.setSelectedProjectId.mockClear();

    act(() => result.current.handleProjectChange(null));

    expect(h.setProjectMutate).not.toHaveBeenCalled();
    expect(h.store.setSelectedProjectId).not.toHaveBeenCalled();
    expect(h.store.setActiveSession).not.toHaveBeenCalled();
  });

  it("persists the selected project when lazy-creating a session", async () => {
    h.store.activeSessionId = null;
    h.store.selectedAgentId = agentA.id;
    h.store.selectedProjectId = project.id;
    h.sessions = [];
    h.agents = [agentA];
    h.projects = [project];
    vi.mocked(api.sendChatMessage).mockResolvedValue({
      message_id: "message-1",
      task_id: "task-1",
      created_at: new Date(0).toISOString(),
    } as Awaited<ReturnType<typeof api.sendChatMessage>>);

    const { result } = renderHook(() => useChatController());
    await act(async () => {
      await result.current.handleSend("hello", undefined, vi.fn());
    });

    expect(h.createSessionMutate).toHaveBeenCalledWith(
      expect.objectContaining({ project_id: project.id }),
    );
  });

  it("creates the session untitled and refetches the list once the first send lands", async () => {
    h.store.activeSessionId = null;
    h.store.selectedAgentId = agentA.id;
    h.sessions = [];
    h.agents = [agentA];
    h.queryClient.invalidateQueries.mockClear();
    h.queryClient.cancelQueries.mockClear();
    vi.mocked(api.sendChatMessage).mockResolvedValue({
      message_id: "message-1",
      task_id: "task-1",
      created_at: new Date(0).toISOString(),
    } as Awaited<ReturnType<typeof api.sendChatMessage>>);

    const { result } = renderHook(() => useChatController());
    await act(async () => {
      await result.current.handleSend("# Release checklist\nmore", undefined, vi.fn());
    });

    expect(h.createSessionMutate).toHaveBeenCalledWith(
      expect.not.objectContaining({ title: expect.anything() }),
    );
    const sessionsKey = { queryKey: chatKeys.sessions("ws-1") };
    expect(h.queryClient.cancelQueries).toHaveBeenCalledWith(sessionsKey);
    expect(h.queryClient.invalidateQueries).toHaveBeenCalledWith(sessionsKey);
    const cancelOrder = h.queryClient.cancelQueries.mock.invocationCallOrder[0]!;
    const refetchOrder = h.queryClient.invalidateQueries.mock.calls.findIndex(
      ([arg]) => JSON.stringify(arg) === JSON.stringify(sessionsKey),
    );
    expect(cancelOrder).toBeLessThan(
      h.queryClient.invalidateQueries.mock.invocationCallOrder[refetchOrder]!,
    );
  });

  it("does not inherit the current session project when starting a new chat", () => {
    const projectSession = makeSession({
      id: "project-session",
      agent_id: "agent-a",
      project_id: project.id,
    });
    h.store.activeSessionId = projectSession.id;
    h.store.selectedProjectId = project.id;
    h.sessions = [projectSession];
    h.agents = [agentA, agentB];
    h.projects = [project];

    const { result } = renderHook(() => useChatController());
    h.store.setActiveSession.mockClear();
    h.store.setSelectedProjectId.mockClear();

    act(() => result.current.handleStartNewChat(agentB));

    expect(h.store.setSelectedProjectId).toHaveBeenCalledWith(null);
    expect(h.store.setActiveSession).toHaveBeenCalledWith(null);
  });

  it("clears the current session project when using the plain new-chat action", () => {
    const projectSession = makeSession({
      id: "project-session",
      agent_id: "agent-a",
      project_id: project.id,
    });
    h.store.activeSessionId = projectSession.id;
    h.store.selectedProjectId = project.id;
    h.sessions = [projectSession];
    h.agents = [agentA];
    h.projects = [project];

    const { result } = renderHook(() => useChatController());
    h.store.setActiveSession.mockClear();
    h.store.setSelectedProjectId.mockClear();

    act(() => result.current.handleNewChat());

    expect(h.store.setSelectedProjectId).toHaveBeenCalledWith(null);
    expect(h.store.setActiveSession).toHaveBeenCalledWith(null);
  });

  it("keeps a historical session project out of the next-chat draft state", () => {
    const projectSession = makeSession({
      id: "project-session",
      agent_id: "agent-a",
      project_id: project.id,
    });
    h.store.activeSessionId = null;
    h.store.selectedProjectId = null;
    h.sessions = [projectSession];
    h.agents = [agentA];
    h.projects = [project];

    const { result } = renderHook(() => useChatController());
    h.store.setActiveSession.mockClear();
    h.store.setSelectedProjectId.mockClear();

    act(() => result.current.handleSelectSession(projectSession));

    expect(h.store.setSelectedProjectId).not.toHaveBeenCalled();
    expect(h.store.setActiveSession).toHaveBeenCalledWith(projectSession.id);
  });

  it("asks the Chat page to focus its compose box when a history chat is picked", () => {
    const session = makeSession({ id: "picked", agent_id: "agent-a" });
    h.store.activeSessionId = null;
    h.sessions = [session];
    h.agents = [agentA];
    h.store.requestComposerFocus.mockClear();

    const { result } = renderHook(() => useChatController());
    act(() => result.current.handleSelectSession(session));

    expect(h.store.requestComposerFocus).toHaveBeenCalledWith("picked", "page");
    // The request comes first, so moving the selection lands it, not drops it.
    expect(h.store.requestComposerFocus.mock.invocationCallOrder[0]).toBeLessThan(
      h.store.setActiveSession.mock.invocationCallOrder.at(-1) ?? 0,
    );
    expect(h.store.setActiveSession).toHaveBeenCalledWith("picked");
  });

  it("asks the floating window to focus when its history picks a chat", () => {
    const session = makeSession({ id: "picked", agent_id: "agent-a" });
    h.store.activeSessionId = null;
    h.sessions = [session];
    h.agents = [agentA];
    h.store.requestComposerFocus.mockClear();

    const { result } = renderHook(() =>
      useChatWorkspaceController({ isActive: true, focusSurface: "window" }),
    );
    act(() => result.current.handleSelectSession(session));

    expect(h.store.requestComposerFocus).toHaveBeenCalledWith("picked", "window");
  });

  it("ignores picking the agent that is already active", () => {
    h.store.activeSessionId = null;
    h.store.selectedAgentId = agentA.id;
    h.sessions = [];
    h.agents = [agentA, agentB];

    const { result } = renderHook(() => useChatController());
    h.store.setActiveSession.mockClear();
    h.store.setSelectedAgentId.mockClear();

    act(() => result.current.handleSelectAgent(agentA));

    expect(h.store.setSelectedAgentId).not.toHaveBeenCalled();
    expect(h.store.setActiveSession).not.toHaveBeenCalled();
  });

  it("keeps the draft project when switching agent before the first send", () => {
    h.store.activeSessionId = null;
    h.store.selectedAgentId = agentA.id;
    h.store.selectedProjectId = project.id;
    h.sessions = [];
    h.agents = [agentA, agentB];
    h.projects = [project];

    const { result } = renderHook(() => useChatController());
    h.store.setSelectedProjectId.mockClear();

    act(() => result.current.handleSelectAgent(agentB));

    expect(h.store.setSelectedAgentId).toHaveBeenCalledWith(agentB.id);
    expect(h.store.setSelectedProjectId).toHaveBeenCalledWith(project.id);
    expect(h.store.setActiveSession).toHaveBeenCalledWith(null);
  });

  it("drops the open session's project when switching agent away from it", () => {
    const projectSession = makeSession({
      id: "project-session",
      agent_id: "agent-a",
      project_id: project.id,
    });
    h.store.activeSessionId = projectSession.id;
    h.sessions = [projectSession];
    h.agents = [agentA, agentB];
    h.projects = [project];

    const { result } = renderHook(() => useChatController());
    h.store.setSelectedProjectId.mockClear();

    act(() => result.current.handleSelectAgent(agentB));

    expect(h.store.setSelectedAgentId).toHaveBeenCalledWith(agentB.id);
    expect(h.store.setSelectedProjectId).toHaveBeenCalledWith(null);
    expect(h.store.setActiveSession).toHaveBeenCalledWith(null);
  });
});

describe("useChatController slash skills", () => {
  const plannerSkill = { id: "plan", name: "plan", description: "" };
  const reviewSkill = { id: "review-patch", name: "review-patch", description: "" };
  const pausedSkill = { id: "paused", name: "paused", description: "", enabled: false };
  // Still runs with the agent, but the viewer can't open it to pick it.
  const restrictedSkill = { id: "pricing", name: "pricing", description: "", restricted: true };
  const planner = { ...agentA, skills: [plannerSkill] } as Agent;
  const reviewer = { ...agentB, skills: [reviewSkill, pausedSkill, restrictedSkill] } as Agent;
  const reviewSession = makeSession({ id: "review-session", agent_id: reviewer.id });

  afterEach(() => {
    invokableAgentIds.current = null;
  });

  function render(
    activeSessionId: string | null,
    sessions: ChatSession[],
    agents: Agent[],
    // By default the stored preference still points at the other agent, the
    // way opening an older chat by its link leaves it.
    selectedAgentId: string | null = planner.id,
  ) {
    h.store.activeSessionId = activeSessionId;
    h.store.selectedAgentId = selectedAgentId;
    h.store.selectedProjectId = null;
    h.sessions = sessions;
    h.agents = agents;
    h.projects = [];
    h.pendingTask = null;
    return renderHook(() => useChatController()).result;
  }

  it("lists the open chat's agent skills, not the stored preference's", () => {
    const result = render(reviewSession.id, [reviewSession], [planner, reviewer]);
    expect(result.current.slashSkills).toEqual([reviewSkill]);
  });

  it("stays empty while the open chat's session row has not loaded", () => {
    const result = render(reviewSession.id, [], [planner, reviewer]);
    expect(result.current.activeAgent?.id).toBe(planner.id);
    expect(result.current.slashSkills).toEqual([]);
  });

  it("stays empty while the agent list has not loaded", () => {
    const result = render(reviewSession.id, [reviewSession], []);
    expect(result.current.slashSkills).toEqual([]);
  });

  it("stays empty when the open chat's agent is archived", () => {
    const archived = { ...reviewer, archived_at: "2026-12-01T00:00:00Z" } as Agent;
    const result = render(reviewSession.id, [reviewSession], [planner, archived]);
    expect(result.current.slashSkills).toEqual([]);
  });

  it("stays empty when the open chat's agent can no longer be invoked", () => {
    invokableAgentIds.current = [planner.id];
    const result = render(reviewSession.id, [reviewSession], [planner, reviewer]);
    expect(result.current.slashSkills).toEqual([]);
  });

  it("lists the selected agent's skills for a new chat", () => {
    const result = render(null, [reviewSession], [planner, reviewer]);
    expect(result.current.slashSkills).toEqual([plannerSkill]);
  });

  it("falls back to the first available agent for a new chat without a preference", () => {
    const result = render(null, [], [reviewer, planner], null);
    expect(result.current.slashSkills).toEqual([reviewSkill]);
  });
});

describe("useChatController message loading", () => {
  it("does not load the open session's messages while its surface is hidden", () => {
    h.store.activeSessionId = "session-1";
    h.sessions = [makeSession({ id: "session-1", agent_id: "agent-a" })];

    const { rerender } = renderHook(
      ({ isActive }) => useChatController({ isActive }),
      { initialProps: { isActive: false } },
    );
    expect(h.messagesQueryEnabled).toBe(false);

    rerender({ isActive: true });
    expect(h.messagesQueryEnabled).toBe(true);
  });
});

describe("useChatController.advanceSelectionAfterArchive", () => {
  beforeEach(() => {
    h.store.setActiveSession.mockClear();
    h.store.setSelectedAgentId.mockClear();
    h.archivedMutate.mockClear();
  });

  it("advances to the next chat and syncs the selected agent across agents", () => {
    const result = setup("sA", [sA, sB, sC], [agentA, agentB]);
    let outcome;
    act(() => {
      outcome = result.current.advanceSelectionAfterArchive(sA);
    });

    expect(outcome).toEqual({ moved: true, targetSessionId: "sB", direction: "next" });
    expect(h.store.setActiveSession).toHaveBeenCalledWith("sB");
    // The next chat belongs to a different agent — selectedAgentId must follow
    // so a subsequent "new chat" defaults to the right agent (the review bug).
    expect(h.store.setSelectedAgentId).toHaveBeenCalledWith("agent-b");
  });

  it("does not touch the selected agent when the next chat is the same agent", () => {
    // Both chats belong to agent-a; archiving the open one advances within the
    // same agent, so there is no reason to rewrite selectedAgentId.
    const a1 = makeSession({ id: "a1", agent_id: "agent-a", updated_at: "2026-07-08T03:00:00Z" });
    const a2 = makeSession({ id: "a2", agent_id: "agent-a", updated_at: "2026-07-08T02:00:00Z" });
    const result = setup("a1", [a1, a2], [agentA, agentB]);
    let outcome;
    act(() => {
      outcome = result.current.advanceSelectionAfterArchive(a1);
    });

    expect(outcome).toEqual({ moved: true, targetSessionId: "a2", direction: "next" });
    expect(h.store.setActiveSession).toHaveBeenCalledWith("a2");
    expect(h.store.setSelectedAgentId).not.toHaveBeenCalled();
  });

  it("falls back to the previous chat when archiving the last open one", () => {
    const result = setup("sC", [sA, sB, sC], [agentA, agentB]);
    let outcome;
    act(() => {
      outcome = result.current.advanceSelectionAfterArchive(sC);
    });

    expect(outcome).toEqual({ moved: true, targetSessionId: "sB", direction: "prev" });
    expect(h.store.setActiveSession).toHaveBeenCalledWith("sB");
  });

  it("clears the selection when archiving the only chat", () => {
    const only = makeSession({ id: "only", agent_id: "agent-a" });
    const result = setup("only", [only], [agentA]);
    let outcome;
    act(() => {
      outcome = result.current.advanceSelectionAfterArchive(only);
    });

    expect(outcome).toEqual({ moved: true, targetSessionId: null, direction: null });
    expect(h.store.setActiveSession).toHaveBeenCalledWith(null);
    expect(h.store.setSelectedAgentId).not.toHaveBeenCalled();
  });

  it("leaves focus alone when archiving advances to another chat", () => {
    const result = setup("sA", [sA, sB, sC], [agentA, agentB]);
    h.store.requestComposerFocus.mockClear();
    act(() => {
      result.current.advanceSelectionAfterArchive(sA);
    });

    expect(h.store.setActiveSession).toHaveBeenCalledWith("sB");
    expect(h.store.requestComposerFocus).not.toHaveBeenCalled();
  });

  it("is a no-op when the archived chat is not the open one", () => {
    const result = setup("sB", [sA, sB, sC], [agentA, agentB]);
    let outcome;
    act(() => {
      outcome = result.current.advanceSelectionAfterArchive(sA);
    });

    expect(outcome).toEqual({ moved: false });
    expect(h.store.setActiveSession).not.toHaveBeenCalled();
    expect(h.store.setSelectedAgentId).not.toHaveBeenCalled();
  });
});

describe("useChatController.archiveSession", () => {
  it("fires the archive mutation for the given session", () => {
    const result = setup("sA", [sA, sB, sC], [agentA, agentB]);
    act(() => result.current.archiveSession("sA"));

    expect(h.archivedMutate).toHaveBeenCalledWith({ sessionId: "sA", archived: true });
  });
});

describe("useChatController queued task actions", () => {
  beforeEach(() => {
    vi.mocked(toast.error).mockClear();
    vi.mocked(api.sendChatMessage).mockReset();
    vi.mocked(api.cancelTaskById).mockReset();
    vi.mocked(api.clearQueuedChatTasks).mockReset();
    vi.mocked(api.prioritizeQueuedChatTask).mockReset();
    h.removeFromCaches.mockClear();
    h.store.enqueuePendingSendRestore.mockClear();
    h.store.pendingSendRestores = {};
    h.queryClient.getQueryData.mockReset();
    h.queryClient.ensureQueryData.mockReset();
    h.listRuntimes.mockReset();
    h.queryClient.setQueryData.mockReset();
    h.queryClient.invalidateQueries.mockReset();
    h.queryClient.cancelQueries.mockReset();
  });

  it("recovers an edited queued prompt through durable draft restore", async () => {
    vi.mocked(api.cancelTaskById).mockResolvedValue({
      id: "task-queued",
      cancelled_chat_message: {
        chat_session_id: "sA",
        message_id: "message-queued",
        content: "Revise this follow-up",
        restore_to_input: true,
        attachments: [],
      },
    } as Awaited<ReturnType<typeof api.cancelTaskById>>);
    const result = setup("sA", [sA], [agentA]);

    await act(async () => {
      await result.current.handleEditQueuedTask("task-queued");
    });

    expect(api.cancelTaskById).toHaveBeenCalledWith("task-queued", {
      queuedAction: "edit",
      sessionId: "sA",
      workspace: { workspaceId: "ws-1" },
    });
    expect(h.removeFromCaches).toHaveBeenCalledWith(
      expect.anything(),
      "sA",
      "message-queued",
    );
    expect(h.store.enqueuePendingSendRestore).not.toHaveBeenCalled();
    expect(h.queryClient.invalidateQueries).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: expect.arrayContaining(["draft-restores"]) }),
    );
  });

  it("uses durable edit cancellation when Stop targets a queued head", async () => {
    const taskId = "11111111-1111-4111-8111-111111111111";
    const pending: ChatPendingTask = {
      task_id: taskId,
      status: "queued",
      supports_queue: true,
      queued_tasks: [],
    };
    h.queryClient.getQueryData.mockReturnValue(pending);
    vi.mocked(api.cancelTaskById).mockResolvedValue({
      id: taskId,
    } as Awaited<ReturnType<typeof api.cancelTaskById>>);
    const result = setup("sA", [sA], [agentA], pending);

    act(() => result.current.handleStop());

    await waitFor(() => {
      expect(api.cancelTaskById).toHaveBeenCalledWith(taskId, {
        queuedAction: "edit",
        sessionId: "sA",
        workspace: { workspaceId: "ws-1" },
      });
    });
  });

  it("keeps the legacy synchronous restore path when queue capability is absent", async () => {
    const taskId = "11111111-1111-4111-8111-111111111111";
    const pending: ChatPendingTask = {
      task_id: taskId,
      status: "queued",
      queued_tasks: [],
    };
    h.queryClient.getQueryData.mockReturnValue(pending);
    vi.mocked(api.cancelTaskById).mockResolvedValue({
      id: taskId,
      cancelled_chat_message: {
        chat_session_id: "sA",
        message_id: "message-queued",
        content: "Keep this prompt",
        restore_to_input: true,
        attachments: [],
      },
    } as Awaited<ReturnType<typeof api.cancelTaskById>>);
    const result = setup("sA", [sA], [agentA], pending);

    act(() => result.current.handleStop());

    await waitFor(() => {
      expect(api.cancelTaskById).toHaveBeenCalledWith(taskId, { workspace: { workspaceId: "ws-1" } });
      expect(h.store.enqueuePendingSendRestore).toHaveBeenCalledWith(
        expect.objectContaining({ content: "Keep this prompt" }),
      );
    });
  });

  it("falls back to active cancellation when a derived queued Stop loses the claim race", async () => {
    const taskId = "11111111-1111-4111-8111-111111111111";
    const pending: ChatPendingTask = {
      task_id: taskId,
      status: "queued",
      supports_queue: true,
      queued_tasks: [],
    };
    h.queryClient.getQueryData.mockReturnValue(pending);
    vi.mocked(api.cancelTaskById)
      .mockRejectedValueOnce(new ApiError("task is no longer queued", 409, "Conflict"))
      .mockResolvedValueOnce({
        id: taskId,
        cancelled_chat_message: {
          chat_session_id: "sA",
          message_id: "message-queued",
          content: "Stop and restore this",
          restore_to_input: true,
          attachments: [],
        },
      } as Awaited<ReturnType<typeof api.cancelTaskById>>);
    const result = setup("sA", [sA], [agentA], pending);

    act(() => result.current.handleStop());

    await waitFor(() => {
      expect(api.cancelTaskById).toHaveBeenNthCalledWith(1, taskId, {
        queuedAction: "edit",
        sessionId: "sA",
        workspace: { workspaceId: "ws-1" },
      });
      expect(api.cancelTaskById).toHaveBeenNthCalledWith(2, taskId, { workspace: { workspaceId: "ws-1" } });
      expect(h.store.enqueuePendingSendRestore).toHaveBeenCalledWith(
        expect.objectContaining({ content: "Stop and restore this" }),
      );
    });
  });

  it("removes a queued prompt without restoring it", async () => {
    vi.mocked(api.cancelTaskById).mockResolvedValue({
      id: "task-queued",
      cancelled_chat_message: {
        chat_session_id: "sA",
        message_id: "message-queued",
        content: "Discard this follow-up",
        restore_to_input: false,
        attachments: [],
      },
    } as Awaited<ReturnType<typeof api.cancelTaskById>>);
    const result = setup("sA", [sA], [agentA]);

    await act(async () => {
      await result.current.handleRemoveQueuedTask("task-queued");
    });

    expect(api.cancelTaskById).toHaveBeenCalledWith("task-queued", {
      queuedAction: "remove",
      sessionId: "sA",
      workspace: { workspaceId: "ws-1" },
    });
    expect(h.removeFromCaches).toHaveBeenCalled();
    expect(h.store.enqueuePendingSendRestore).not.toHaveBeenCalled();
  });

  it("restores the pending snapshot when queued-only cancellation loses a race", async () => {
    const pending: ChatPendingTask = {
      task_id: "task-active",
      status: "running",
      queued_tasks: [
        { task_id: "task-queued", status: "queued", created_at: "2026-07-01T00:00:01Z" },
      ],
    };
    h.queryClient.getQueryData.mockReturnValue(pending);
    vi.mocked(api.cancelTaskById).mockRejectedValue(new Error("task is no longer queued"));
    const result = setup("sA", [sA], [agentA], pending);

    await act(async () => {
      await result.current.handleRemoveQueuedTask("task-queued");
    });

    expect(h.queryClient.setQueryData).toHaveBeenLastCalledWith(
      expect.anything(),
      pending,
    );
  });

  it("refetches the durable restore when a queued edit response is lost", async () => {
    vi.mocked(api.cancelTaskById).mockRejectedValue(new Error("response lost"));
    const result = setup("sA", [sA], [agentA]);

    await act(async () => {
      await result.current.handleEditQueuedTask("task-queued");
    });

    expect(h.queryClient.invalidateQueries).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: expect.arrayContaining(["draft-restores"]) }),
    );
    expect(h.store.enqueuePendingSendRestore).not.toHaveBeenCalled();
  });

  it("clears the queue with one session-scoped request", async () => {
    vi.mocked(api.clearQueuedChatTasks).mockResolvedValue();
    const pending: ChatPendingTask = {
      task_id: "task-active",
      status: "running",
      queued_tasks: [
        {
          task_id: "task-1",
          status: "queued",
          created_at: "2026-07-01T00:00:01Z",
          message_id: "message-1",
        },
        {
          task_id: "task-2",
          status: "queued",
          created_at: "2026-07-01T00:00:02Z",
          message_id: "message-2",
        },
      ],
    };
    h.queryClient.getQueryData.mockReturnValue(pending);
    const result = setup("sA", [sA], [agentA], pending);

    await act(async () => {
      await result.current.handleClearQueuedTasks();
    });

    expect(api.clearQueuedChatTasks).toHaveBeenCalledTimes(1);
    expect(api.clearQueuedChatTasks).toHaveBeenCalledWith("sA");
    expect(api.cancelTaskById).not.toHaveBeenCalled();
    expect(h.removeFromCaches).toHaveBeenCalledWith(
      expect.anything(),
      "sA",
      "message-1",
    );
    expect(h.removeFromCaches).toHaveBeenCalledWith(
      expect.anything(),
      "sA",
      "message-2",
    );
  });

  it("refetches messages when the clear response is lost", async () => {
    vi.mocked(api.clearQueuedChatTasks).mockRejectedValue(new Error("response lost"));
    const result = setup("sA", [sA], [agentA]);

    await act(async () => {
      await result.current.handleClearQueuedTasks();
    });

    expect(h.queryClient.invalidateQueries).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: expect.arrayContaining(["messages"]) }),
    );
    expect(h.queryClient.invalidateQueries).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: expect.arrayContaining(["messages-page"]) }),
    );
  });

  it("reserves an early click on the server immediately, pinned to the displayed head", async () => {
    const result = setup("sA", [sA], [agentA], { ...pending, status: "queued", steer_turn_id: "" });
    expect(result.current.pendingTask?.status).toBe("waiting_remote_turn");
    vi.mocked(api.prioritizeQueuedChatTask).mockResolvedValue({ task_id: "selected", steer_status: "submitted" });
    await act(() => result.current.handleSendQueuedTaskNow("selected"));
    expect(api.prioritizeQueuedChatTask).toHaveBeenCalledExactlyOnceWith("sA", "selected", pending.task_id);
    expect(api.cancelTaskById).not.toHaveBeenCalled();
  });

  it("pins a native click to the displayed turn", async () => {
    const result = setup("sA", [sA], [agentA], { ...pending, steer_turn_id: "turn_current" });
    vi.mocked(api.prioritizeQueuedChatTask).mockResolvedValue({ task_id: "queued", steer_status: "submitted" });
    await act(() => result.current.handleSendQueuedTaskNow("queued"));
    expect(api.prioritizeQueuedChatTask).toHaveBeenCalledWith("sA", "queued", pending.task_id, "turn_current");
  });

  it.each([
    { steer_turn_id: "", active_task_id: "visible-head" },
    { steer_turn_id: "turn_current", active_task_id: "visible-head" },
    { steer_turn_id: null, active_task_id: "different-head" },
  ])("refuses an unsafe legacy cancellation without runtime metadata %j", async ({ steer_turn_id, active_task_id }) => {
    vi.mocked(api.prioritizeQueuedChatTask).mockResolvedValue({ task_id: "selected", active_task_id });
    const result = setup("sA", [sA], [{ ...agentA, runtime_id: "" }], { ...pending, steer_turn_id });
    await act(() => result.current.handleSendQueuedTaskNow("selected"));
    expect(api.cancelTaskById).not.toHaveBeenCalled();
    expect(h.queryClient.setQueryData).not.toHaveBeenCalled();
    expect(toast.error).toHaveBeenCalled();
  });

  it.each([agentA.runtime_id, ""])("prioritizes before cancel on the legacy path with runtime ID %j", async (runtime_id) => {
    h.queryClient.ensureQueryData.mockResolvedValue([{ id: agentA.runtime_id, provider: "codex" }]);
    vi.mocked(api.prioritizeQueuedChatTask).mockResolvedValue({
      task_id: "task-queued",
      active_task_id: "task-active",
    });
    vi.mocked(api.cancelTaskById).mockResolvedValue({
      id: "task-active",
    } as Awaited<ReturnType<typeof api.cancelTaskById>>);
    const result = setup("sA", [sA], [{ ...agentA, runtime_id }], {
      task_id: "task-active",
      status: "running",
      queued_tasks: [
        { task_id: "task-queued", status: "queued", created_at: "2026-07-01T00:00:01Z" },
      ],
    });

    await act(async () => {
      await result.current.handleSendQueuedTaskNow("task-queued");
    });

    expect(api.prioritizeQueuedChatTask).toHaveBeenCalledWith("sA", "task-queued", "task-active");
    expect(h.queryClient.ensureQueryData).toHaveBeenCalledTimes(runtime_id ? 1 : 0);
    expect(api.cancelTaskById).toHaveBeenCalledWith("task-active", { workspace: { workspaceId: "ws-1" } });
    expect(
      vi.mocked(api.prioritizeQueuedChatTask).mock.invocationCallOrder[0],
    ).toBeLessThan(vi.mocked(api.cancelTaskById).mock.invocationCallOrder[0]!);
  });

  const pending: ChatPendingTask = {
    task_id: "visible-head",
    status: "running",
    queued_tasks: [
      { task_id: "first", status: "queued", created_at: "1", content: "Leave this queued" },
      { task_id: "selected", status: "queued", created_at: "2", message_id: "original", content: "Keep my text" },
    ],
  };

  it.each(["submitted", "accepted", "applied", "rejected", "unknown"] as const)(
    "keeps the original user message and active run for a native %s receipt",
    async (steer_status) => {
      const qc = new QueryClient();
      const flat = chatKeys.messages("sA");
      const paged = chatKeys.messagesPage("sA");
      const key = chatKeys.pendingTask("sA");
      const original: ChatMessage = {
        id: "original", chat_session_id: "sA", task_id: "original-task", role: "user",
        content: "Keep my text", created_at: "2",
        attachments: [{
          id: "att-1", workspace_id: "ws-1", issue_id: null, comment_id: null,
          chat_session_id: "sA", chat_message_id: "original", uploader_type: "member", uploader_id: "user-1",
          filename: "notes.txt", content_type: "text/plain", size_bytes: 24, created_at: "2",
          url: "/uploads/notes.txt", download_url: "/uploads/notes.txt", markdown_url: "/uploads/notes.txt",
        }],
      };
      qc.setQueryData(flat, [original]);
      qc.setQueryData(paged, { pages: [{ messages: [original], limit: 50, has_more: false }], pageParams: [null] });
      qc.setQueryData(key, { ...pending, task_id: "newer-cached-head" });
      h.queryClient.getQueryData.mockImplementation(qc.getQueryData.bind(qc));
      h.queryClient.setQueryData.mockImplementation(qc.setQueryData.bind(qc));
      vi.mocked(api.prioritizeQueuedChatTask).mockResolvedValue({
        task_id: "selected", active_task_id: "must-never-cancel", steer_status,
      });
      const result = setup("sA", [sA], [agentA], pending);
      await act(() => result.current.handleSendQueuedTaskNow("selected"));

      expect(api.prioritizeQueuedChatTask).toHaveBeenCalledExactlyOnceWith("sA", "selected", "visible-head");
      expect(api.cancelTaskById).not.toHaveBeenCalled();
      expect(api.sendChatMessage).not.toHaveBeenCalled();
      expect(h.queryClient.ensureQueryData).not.toHaveBeenCalled();
      expect(h.removeFromCaches).not.toHaveBeenCalled();
      expect(h.store.enqueuePendingSendRestore).not.toHaveBeenCalled();
      expect(qc.getQueryData(flat)).toEqual([{ ...original, steer_status }]);
      expect(qc.getQueryData(paged)).toMatchObject({ pages: [{ messages: [{ ...original, steer_status }] }] });
      expect(qc.getQueryData(key)).toEqual({ ...pending, task_id: "newer-cached-head", queued_tasks: [pending.queued_tasks![0]] });
      for (const queryKey of [key, flat, paged]) {
        expect(h.queryClient.invalidateQueries).toHaveBeenCalledWith({ queryKey });
      }
    },
  );

  it.each([null, { ...pending, supports_queue: true }])(
    "sends ordinary input through the message endpoint until the user explicitly steers", async (head) => {
      const result = setup("sA", [sA], [agentA], head);
      const commitInput = vi.fn();
      vi.mocked(api.sendChatMessage).mockResolvedValue({
        message_id: "original", task_id: "selected", created_at: "2", queued: !!head,
      });
      await act(() => result.current.handleSend("Keep my text", ["attachment"], commitInput));

      expect(api.sendChatMessage).toHaveBeenCalledWith("sA", "Keep my text", ["attachment"], { workspace: { workspaceId: "ws-1" }, queue: undefined });
      expect(commitInput).toHaveBeenCalledTimes(1);
      expect(api.prioritizeQueuedChatTask).not.toHaveBeenCalled();
      expect(api.cancelTaskById).not.toHaveBeenCalled();
    },
  );

  it.each(["cached native", "cold native", "missing runtime", "lookup failed"])(
    "protects the active run on a legacy response with %s", async (scenario) => {
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      h.queryClient.ensureQueryData.mockImplementation(qc.ensureQueryData.bind(qc));
      const runtimes = [{ id: agentA.runtime_id, provider: "agents_api" }];
      if (scenario === "cached native") qc.setQueryData([...runtimeListOptions("ws-1").queryKey], runtimes);
      if (scenario === "lookup failed") h.listRuntimes.mockRejectedValue(new Error("offline"));
      else h.listRuntimes.mockResolvedValue(scenario === "missing runtime" ? [] : runtimes);
      vi.mocked(api.prioritizeQueuedChatTask).mockResolvedValue({ task_id: "selected", active_task_id: "visible-head" });

      const result = setup("sA", [sA], [agentA], pending);
      await act(() => result.current.handleSendQueuedTaskNow("selected"));

      expect(h.listRuntimes).toHaveBeenCalledTimes(scenario === "cached native" ? 0 : 1);
      expect(api.cancelTaskById).not.toHaveBeenCalled();
      expect(h.queryClient.setQueryData).not.toHaveBeenCalled();
      expect(toast.error).toHaveBeenCalled();
    },
  );

  it("still stops the visible running task when the user explicitly presses Stop", async () => {
    const taskId = "11111111-1111-4111-8111-111111111111";
    vi.mocked(api.cancelTaskById).mockResolvedValue({ id: taskId } as Awaited<ReturnType<typeof api.cancelTaskById>>);
    const result = setup("sA", [sA], [agentA], { ...pending, task_id: taskId });
    act(() => result.current.handleStop());

    await waitFor(() => expect(api.cancelTaskById).toHaveBeenCalledExactlyOnceWith(taskId, { workspace: { workspaceId: "ws-1" } }));
    expect(api.prioritizeQueuedChatTask).not.toHaveBeenCalled();
  });

  it("never acts on a prioritize response for another queued message", async () => {
    vi.mocked(api.prioritizeQueuedChatTask).mockResolvedValue({ task_id: "other", active_task_id: "visible-head" });
    const result = setup("sA", [sA], [agentA], pending);
    await act(() => result.current.handleSendQueuedTaskNow("selected"));
    expect(api.cancelTaskById).not.toHaveBeenCalled();
    expect(h.queryClient.setQueryData).not.toHaveBeenCalled();
    expect(toast.error).toHaveBeenCalled();
  });

  it.each([new Error("response lost"), new ApiError("stale target", 409, "Conflict")])(
    "preserves the queue and reconciles history after %s", async (error) => {
      vi.mocked(api.prioritizeQueuedChatTask).mockRejectedValue(error);
      const result = setup("sA", [sA], [agentA], pending);
      await act(() => result.current.handleSendQueuedTaskNow("selected"));

      expect(api.prioritizeQueuedChatTask).toHaveBeenCalledExactlyOnceWith("sA", "selected", "visible-head");
      expect(h.queryClient.setQueryData).not.toHaveBeenCalled();
      expect(api.cancelTaskById).not.toHaveBeenCalled();
      expect(api.sendChatMessage).not.toHaveBeenCalled();
      expect(h.removeFromCaches).not.toHaveBeenCalled();
      expect(h.store.enqueuePendingSendRestore).not.toHaveBeenCalled();
      expect(toast.error).toHaveBeenCalled();
      for (const queryKey of [chatKeys.pendingTask("sA"), chatKeys.messages("sA"), chatKeys.messagesPage("sA")]) {
        expect(h.queryClient.invalidateQueries).toHaveBeenCalledWith({ queryKey });
      }
    },
  );

  it("persists adjacent queue reorder and rolls back on conflict", async () => {
    const pending: ChatPendingTask = {
      task_id: "task-active",
      status: "running",
      queued_tasks: [
        { task_id: "q1", status: "queued", content: "First", created_at: "2026-07-01T00:00:01Z" },
        { task_id: "q2", status: "queued", content: "Second", created_at: "2026-07-01T00:00:02Z" },
      ],
    };
    h.queryClient.getQueryData.mockReturnValue(pending);
    vi.mocked(api.reorderQueuedChatTasks).mockResolvedValue({
      queued_tasks: [pending.queued_tasks![1]!, pending.queued_tasks![0]!],
    });
    const result = setup("sA", [sA], [agentA], pending);

    await act(async () => {
      await result.current.handleMoveQueuedTask("q2", "up");
    });

    expect(api.reorderQueuedChatTasks).toHaveBeenCalledWith("sA", ["q2", "q1"]);

    vi.mocked(api.reorderQueuedChatTasks).mockRejectedValueOnce(new Error("conflict"));
    await act(async () => {
      await result.current.handleMoveQueuedTask("q1", "down");
    });

    expect(h.queryClient.setQueryData).toHaveBeenLastCalledWith(expect.anything(), pending);
  });

  it("updates a queued task in place without cancelling or touching draft restores", async () => {
    const pending: ChatPendingTask = {
      task_id: "task-active",
      status: "running",
      queued_tasks: [
        { task_id: "q1", status: "queued", content: "Original", created_at: "2026-07-01T00:00:01Z" },
      ],
    };
    h.queryClient.getQueryData.mockReturnValue(pending);
    vi.mocked(api.updateQueuedChatTask).mockResolvedValue({
      task_id: "q1",
      status: "queued",
      content: "Revised in place",
      created_at: "2026-07-01T00:00:01Z",
    });
    const result = setup("sA", [sA], [agentA], pending);

    let ok = false;
    await act(async () => {
      ok = await result.current.handleUpdateQueuedTask("q1", "Revised in place");
    });

    expect(ok).toBe(true);
    expect(api.updateQueuedChatTask).toHaveBeenCalledWith("sA", "q1", "Revised in place");
    expect(api.cancelTaskById).not.toHaveBeenCalled();

    vi.mocked(api.updateQueuedChatTask).mockRejectedValueOnce(new Error("claimed"));
    await act(async () => {
      ok = await result.current.handleUpdateQueuedTask("q1", "Too late");
    });

    expect(ok).toBe(false);
    expect(h.queryClient.setQueryData).toHaveBeenLastCalledWith(expect.anything(), pending);
  });
});

// MUL-4360 mount race: `activeSessionId` is persisted, so on a bare `/chat`
// navigation the page restores the last session as active for one frame before
// its URL→store effect clears it back to null. The auto-mark-read must NOT fire
// for that transiently-active session — otherwise the badge vanishes though the
// user never opened it (the exact "no active session yet the red dot cleared"
// report). The read is deferred a tick and cancelled when activeSessionId moves.
describe("useChatController auto mark-read", () => {
  const unread = makeSession({
    id: "sA",
    agent_id: "agent-a",
    has_unread: true,
    unread_count: 2,
  });

  beforeEach(() => {
    vi.useFakeTimers();
    h.store.activeSessionId = null;
    h.store.selectedAgentId = null;
    h.markReadMutate.mockClear();
    h.appForeground.value = true;
    h.sessions = [unread];
    h.agents = [agentA];
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("marks read a session that stays active past the tick", () => {
    h.store.activeSessionId = "sA";
    renderHook(() => useChatController());

    // Deferred, not synchronous — nothing fires on the mount frame.
    expect(h.markReadMutate).not.toHaveBeenCalled();

    act(() => vi.advanceTimersByTime(1));
    expect(h.markReadMutate).toHaveBeenCalledWith("sA");
  });

  it("does NOT mark read a session that was only momentarily active on mount", () => {
    // Mount restores sA as active (persisted, unread)...
    h.store.activeSessionId = "sA";
    const { rerender } = renderHook(() => useChatController());

    // ...then the page's URL→store effect clears it before the tick elapses.
    h.store.activeSessionId = null;
    rerender();

    act(() => vi.advanceTimersByTime(1));
    expect(h.markReadMutate).not.toHaveBeenCalled();
  });
});

// Foreground gating (MUL-4485): a reply that lands while the app is backgrounded
// must stay unread and clear once the user returns. This composes with the
// MUL-4360 mount-race defer above — the read is scheduled a tick after the
// effect runs — so each assertion advances fake timers to let it (or not) fire.
describe("useChatController auto mark-read — foreground gating (MUL-4485)", () => {
  const unreadActive = makeSession({ id: "sU", agent_id: "agent-a", has_unread: true });

  beforeEach(() => {
    vi.useFakeTimers();
    h.markReadMutate.mockClear();
    h.appForeground.value = true;
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  function renderController(activeSessionId: string | null, sessions: ChatSession[]) {
    h.store.activeSessionId = activeSessionId;
    h.store.selectedAgentId = null;
    h.sessions = sessions;
    h.agents = [agentA];
    return renderHook(() => useChatController({ isActive: true }));
  }

  it("marks the active unread session read while the app is in the foreground", () => {
    renderController("sU", [unreadActive]);
    act(() => vi.advanceTimersByTime(1));
    expect(h.markReadMutate).toHaveBeenCalledWith("sU");
  });

  it("does NOT mark read while the app is backgrounded, so the reply stays unread", () => {
    h.appForeground.value = false;
    renderController("sU", [unreadActive]);
    act(() => vi.advanceTimersByTime(1));
    expect(h.markReadMutate).not.toHaveBeenCalled();
  });

  it("marks read once the user returns to the foreground", () => {
    h.appForeground.value = false;
    const { rerender } = renderController("sU", [unreadActive]);
    act(() => vi.advanceTimersByTime(1));
    expect(h.markReadMutate).not.toHaveBeenCalled();

    act(() => {
      h.appForeground.value = true;
      rerender();
    });
    act(() => vi.advanceTimersByTime(1));
    expect(h.markReadMutate).toHaveBeenCalledWith("sU");
  });
});

describe("useChatController durable draft restores (#5219)", () => {
  beforeEach(() => {
    h.draftRestores = null;
    h.consumeRestoreMutate.mockClear();
    h.removeFromCaches.mockClear();
    h.store.appliedDraftRestoreIds = [];
    h.store.markDraftRestoreApplied.mockClear();
    h.store.forgetDraftRestoreApplied.mockClear();
    h.store.pendingSendRestores = {};
    h.store.enqueuePendingSendRestore.mockClear();
    h.store.dequeuePendingSendRestore.mockClear();
    h.appForeground.value = true;
  });

  // The reconnect/offline recovery path: no chat:cancel_finalized event was
  // seen — the restore arrives purely through the draft-restores query on
  // composer mount, is handed to the composer, and is consumed server-side
  // only after the composer reports the hand-off complete.
  it("hands a fetched restore to the composer and consumes it after the hand-off", () => {
    h.draftRestores = {
      restores: [{ id: "msg-1", chat_session_id: "sA", content: "run the thing" }],
    };
    const result = setup("sA", [sA, sB, sC], [agentA, agentB]);

    expect(result.current.restoreDraftRequest).toEqual({
      id: "msg-1",
      content: "run the thing",
      attachments: undefined,
      sessionId: "sA",
      serverRestoreId: "msg-1",
    });
    // The deleted bubble may still be cached when the event was missed.
    expect(h.removeFromCaches).toHaveBeenCalledWith(expect.anything(), "sA", "msg-1");
    // Not yet consumed: the draft isn't persisted client-side until the
    // composer takes it.
    expect(h.consumeRestoreMutate).not.toHaveBeenCalled();

    act(() => {
      result.current.handleRestoreDraftApplied();
    });

    // The ledger entry is written BEFORE the request goes out: a consume that
    // never lands must not let this restore be offered (and re-sent) again.
    expect(h.store.markDraftRestoreApplied).toHaveBeenCalledWith("msg-1");
    expect(h.consumeRestoreMutate).toHaveBeenCalledWith(
      { sessionId: "sA", restoreId: "msg-1" },
      expect.anything(),
    );
    expect(result.current.restoreDraftRequest).toBeNull();
  });

  // The lost-consume case (#5219 review): the DELETE never reached the server,
  // so the row comes back on the next fetch — but it was already applied, and
  // the user may have sent it. It must be reconciled (consumed again), never
  // re-offered to the composer.
  it("reconciles a row whose consume was lost instead of re-offering it", () => {
    h.store.appliedDraftRestoreIds = ["msg-1"];
    h.draftRestores = {
      restores: [{ id: "msg-1", chat_session_id: "sA", content: "run the thing" }],
    };
    const result = setup("sA", [sA, sB, sC], [agentA, agentB]);

    expect(result.current.restoreDraftRequest).toBeNull();
    expect(h.consumeRestoreMutate).toHaveBeenCalledWith(
      { sessionId: "sA", restoreId: "msg-1" },
      expect.anything(),
    );
  });

  it("leaves a restore belonging to another session pending", () => {
    h.draftRestores = {
      restores: [{ id: "msg-2", chat_session_id: "sB", content: "other session draft" }],
    };
    const result = setup("sA", [sA, sB, sC], [agentA, agentB]);

    expect(result.current.restoreDraftRequest).toBeNull();
    expect(h.consumeRestoreMutate).not.toHaveBeenCalled();
  });

  // A backgrounded browser tab still renders this controller. It must not claim a
  // restore the user is waiting on in a foreground surface — the same silent-theft
  // hazard the hidden chat window guards against, reached here through the app
  // foreground gate rather than isOpen.
  it("does NOT offer or consume a restore while the app is backgrounded", () => {
    h.appForeground.value = false;
    h.draftRestores = {
      restores: [{ id: "msg-1", chat_session_id: "sA", content: "run the thing" }],
    };
    const result = setup("sA", [sA, sB, sC], [agentA, agentB]);

    expect(result.current.restoreDraftRequest).toBeNull();
    expect(h.consumeRestoreMutate).not.toHaveBeenCalled();
  });

  it("offers the restore once the surface returns to the foreground", () => {
    h.appForeground.value = false;
    h.draftRestores = {
      restores: [{ id: "msg-1", chat_session_id: "sA", content: "run the thing" }],
    };
    h.store.activeSessionId = "sA";
    h.store.selectedAgentId = null;
    h.sessions = [sA, sB, sC];
    h.agents = [agentA, agentB];
    const { result, rerender } = renderHook(() => useChatController());

    expect(result.current.restoreDraftRequest).toBeNull();

    act(() => {
      h.appForeground.value = true;
      rerender();
    });

    expect(result.current.restoreDraftRequest?.serverRestoreId).toBe("msg-1");
  });
});

// After a send, the composer is scrubbed only if the user is still on the
// session they sent from — otherwise the shared editor is showing a different
// draft and clearing it would wipe visible input. MUL-4864 changes what
// "still here" means: with ONE new-chat draft, the composer no longer belongs
// to an agent, so only `activeSessionId` can answer it.
describe("useChatController.handleSend — compose target tracking", () => {
  beforeEach(() => {
    h.store.setActiveSession.mockClear();
    h.createSessionMutate.mockClear();
    h.createSessionMutate.mockResolvedValue({ id: "new-session" });
    vi.mocked(api.sendChatMessage).mockClear();
    vi.mocked(api.sendChatMessage).mockResolvedValue({
      message_id: "msg-1",
      task_id: "task-1",
      created_at: new Date(0).toISOString(),
    } as unknown as Awaited<ReturnType<typeof api.sendChatMessage>>);
  });

  afterEach(() => {
    h.currentWorkspaceId = "ws-1";
  });

  function sendFrom(activeSessionId: string | null, whileSending?: () => void) {
    h.store.activeSessionId = activeSessionId;
    h.store.selectedAgentId = "agent-a";
    h.sessions = [sA];
    h.agents = [agentA];
    const { result } = renderHook(() => useChatController());
    h.store.setActiveSession.mockClear();
    const commitInput = vi.fn();
    return {
      commitInput,
      send: () =>
        act(async () => {
          const pending = result.current.handleSend("hello", undefined, commitInput);
          // Runs between ensureSession and the commit — the window the user
          // actually races with when they touch the picker after hitting send.
          whileSending?.();
          await pending;
        }),
    };
  }

  it("keeps the active retry and stores guidance under its root input owner", async () => {
    h.pendingTask = { task_id: "running-task", status: "running", supports_queue: true };
    vi.mocked(api.sendChatMessage).mockResolvedValue({
      message_id: "guidance", task_id: "running-task", message_task_id: "root-task", steered: true,
      created_at: "2026-01-01T00:00:00Z", message_created_at: "2026-01-01T00:01:00Z",
    });
    h.queryClient.setQueryData.mockClear();
    const { send, commitInput } = sendFrom("sA");
    await send();
    expect(h.queryClient.setQueryData.mock.calls.filter(([key]) =>
      JSON.stringify(key) === JSON.stringify(chatKeys.pendingTask("sA"))))
      .toHaveLength(0);
    const cacheWrite = h.queryClient.setQueryData.mock.calls.find(([key]) =>
      JSON.stringify(key) === JSON.stringify(chatKeys.messages("sA")));
    expect(cacheWrite).toBeDefined();
    expect(cacheWrite![1](undefined)).toEqual([
      expect.objectContaining({
        id: "guidance",
        task_id: "root-task",
        created_at: "2026-01-01T00:01:00Z",
      }),
    ]);
    expect(commitInput).toHaveBeenCalled();
    expect(api.cancelTaskById).not.toHaveBeenCalled();
  });

  it("still posts to the source workspace after switching workspaces during session creation", async () => {
    const { send, commitInput } = sendFrom(null, () => {
      h.currentWorkspaceId = "ws-2";
    });
    await send();

    expect(h.createSessionMutate).toHaveBeenCalledOnce();
    // Bound to the workspace the send started in, not the newly active one.
    expect(api.sendChatMessage).toHaveBeenCalledWith("new-session", "hello", undefined, {
      queue: undefined,
      workspace: { workspaceId: "ws-1" },
    });
    expect(h.store.setActiveSession).not.toHaveBeenCalled();
    expect(commitInput).not.toHaveBeenCalled();
  });

  it("cancels a deferred Stop in its source workspace without leaking into the next send", async () => {
    vi.mocked(api.cancelTaskById).mockReset();
    vi.mocked(api.cancelTaskById).mockResolvedValue({
      id: "task-1",
      cancelled_chat_message: {
        chat_session_id: "sA",
        message_id: "msg-1",
        content: "hello",
        restore_to_input: true,
        attachments: [],
      },
    } as Awaited<ReturnType<typeof api.cancelTaskById>>);
    h.store.enqueuePendingSendRestore.mockClear();
    // A running task whose server id is not known yet, so Stop is deferred.
    h.pendingTask = { task_id: "local-pending", status: "running", supports_queue: true };
    h.store.activeSessionId = "sA";
    h.store.selectedAgentId = "agent-a";
    h.sessions = [sA];
    h.agents = [agentA];
    const { result, rerender } = renderHook(() => useChatController());

    let accepted: boolean | undefined;
    await act(async () => {
      const pending = result.current.handleSend("hello");
      result.current.handleStop();
      h.currentWorkspaceId = "ws-2";
      accepted = await pending;
    });

    expect(accepted).toBe(false);
    expect(api.cancelTaskById).toHaveBeenCalledOnce();
    expect(api.cancelTaskById).toHaveBeenCalledWith("task-1", {
      workspace: { workspaceId: "ws-1" },
    });
    // The source draft was never consumed, so nothing is restored into the
    // composer that now shows another workspace.
    expect(h.store.enqueuePendingSendRestore).not.toHaveBeenCalled();

    // The same controller (Desktop's floating chat) sends in the new workspace.
    h.pendingTask = null;
    rerender();
    await act(async () => {
      accepted = await result.current.handleSend("next");
    });
    expect(accepted).toBe(true);
    expect(api.cancelTaskById).toHaveBeenCalledOnce();
  });

  it("drops a deferred Stop with its send when that send fails", async () => {
    vi.mocked(api.cancelTaskById).mockReset();
    h.pendingTask = { task_id: "local-pending", status: "running", supports_queue: true };
    h.store.activeSessionId = "sA";
    h.store.selectedAgentId = "agent-a";
    h.sessions = [sA];
    h.agents = [agentA];
    const { result, rerender } = renderHook(() => useChatController());
    vi.mocked(api.sendChatMessage).mockRejectedValueOnce(new Error("offline"));

    let accepted: boolean | undefined;
    await act(async () => {
      const pending = result.current.handleSend("hello");
      result.current.handleStop();
      h.currentWorkspaceId = "ws-2";
      accepted = await pending;
    });
    expect(accepted).toBe(false);

    // The same controller's next send, in the new workspace, is not cancelled.
    h.pendingTask = null;
    rerender();
    await act(async () => {
      accepted = await result.current.handleSend("next");
    });
    expect(accepted).toBe(true);
    expect(api.cancelTaskById).not.toHaveBeenCalled();
  });

  it("does not reuse another workspace's in-flight session when the controller stays mounted", async () => {
    let finish!: (session: { id: string }) => void;
    h.createSessionMutate.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }));
    h.store.activeSessionId = null;
    h.store.selectedAgentId = "agent-a";
    h.sessions = [];
    h.agents = [agentA];
    const { result, rerender } = renderHook(() => useChatController());
    let source!: Promise<boolean>;
    act(() => { source = result.current.handleSend("from source"); });
    h.currentWorkspaceId = "ws-2";
    rerender();
    await act(async () => {
      const target = result.current.handleSend("from target");
      finish({ id: "source-session" });
      await Promise.all([source, target]);
    });

    expect(h.createSessionMutate).toHaveBeenCalledTimes(2);
    expect(h.createSessionMutate).toHaveBeenNthCalledWith(1, expect.objectContaining({ workspaceId: "ws-1" }));
    expect(h.createSessionMutate).toHaveBeenNthCalledWith(2, expect.objectContaining({ workspaceId: "ws-2" }));
    // Each send lands in its own workspace's session.
    expect(api.sendChatMessage).toHaveBeenCalledTimes(2);
    expect(api.sendChatMessage).toHaveBeenCalledWith("source-session", "from source", undefined, {
      queue: undefined,
      workspace: { workspaceId: "ws-1" },
    });
    expect(api.sendChatMessage).toHaveBeenCalledWith("new-session", "from target", undefined, {
      queue: undefined,
      workspace: { workspaceId: "ws-2" },
    });
  });

  it("caches an accepted message without selecting its session in another workspace", async () => {
    const { send, commitInput } = sendFrom(null);
    h.queryClient.setQueryData.mockClear();
    vi.mocked(api.sendChatMessage).mockImplementationOnce(async () => {
      // Both workspaces are composing a new chat, so both session IDs are null.
      h.currentWorkspaceId = "ws-2";
      return { message_id: "accepted", task_id: "task-1", created_at: new Date(0).toISOString() };
    });
    await send();

    const cacheWrite = h.queryClient.setQueryData.mock.calls.find(([key]) =>
      JSON.stringify(key) === JSON.stringify(chatKeys.messages("new-session")));
    expect(cacheWrite?.[1](undefined)).toEqual([expect.objectContaining({ id: "accepted" })]);
    expect(h.store.setActiveSession).not.toHaveBeenCalled();
    expect(commitInput).not.toHaveBeenCalled();
  });

  it("scrubs the composer after a new chat's first send", async () => {
    const { commitInput, send } = sendFrom(null);
    await send();

    expect(commitInput).toHaveBeenCalledWith(
      expect.objectContaining({ clearEditor: true, extraDraftKeys: ["new-session"] }),
    );
    expect(h.store.setActiveSession).toHaveBeenCalledWith("new-session");
  });

  it("does not create or send a chat for an unbound agent", async () => {
    h.store.activeSessionId = null;
    h.store.selectedAgentId = "agent-a";
    h.sessions = [];
    h.agents = [{ ...agentA, runtime_id: "", runtime_bound: false }];
    const { result } = renderHook(() => useChatController());
    const commitInput = vi.fn();

    let sent = true;
    await act(async () => {
      sent = await result.current.handleSend("hello", undefined, commitInput);
    });

    expect(sent).toBe(false);
    expect(h.createSessionMutate).not.toHaveBeenCalled();
    expect(api.sendChatMessage).not.toHaveBeenCalled();
    expect(commitInput).not.toHaveBeenCalled();
  });

  it("scrubs the composer even if the agent picker moved mid-send", async () => {
    // The sent text is still sitting in the one shared composer. Leaving it
    // there would arm a second, unintended send to the agent just picked.
    const { commitInput, send } = sendFrom(null, () => {
      h.store.selectedAgentId = "agent-b";
    });
    await send();

    expect(commitInput).toHaveBeenCalledWith(
      expect.objectContaining({ clearEditor: true, extraDraftKeys: ["new-session"] }),
    );
    // The message goes to the agent selected when Send was pressed — a later
    // flick of the picker does not re-route work already on its way.
    expect(h.createSessionMutate).toHaveBeenCalledWith(
      expect.objectContaining({ agent_id: "agent-a" }),
    );
    // …and that session is what opens, so the user sees the reply they asked for.
    expect(h.store.setActiveSession).toHaveBeenCalledWith("new-session");
  });

  it("keeps the input when session create fails, and opens nothing", async () => {
    h.createSessionMutate.mockRejectedValue(new Error("create failed"));
    const { commitInput, send } = sendFrom(null);
    await send();

    // No commit = the draft is never cleared, so the user's words survive.
    expect(commitInput).not.toHaveBeenCalled();
    expect(h.store.setActiveSession).not.toHaveBeenCalled();
  });

  it("leaves the composer alone when the user navigated to another session mid-send", async () => {
    // Genuine navigation: the editor now shows sB's draft, which this send has
    // no business clearing. Fire-and-forget — the reply surfaces as unread.
    const { commitInput, send } = sendFrom(null, () => {
      h.store.activeSessionId = "sB";
    });
    await send();

    expect(commitInput).toHaveBeenCalledWith(
      expect.objectContaining({ clearEditor: false, extraDraftKeys: ["new-session"] }),
    );
    expect(h.store.setActiveSession).not.toHaveBeenCalled();
  });

  it("still clears the sent draft when sending from an existing session", async () => {
    const { commitInput, send } = sendFrom("sA");
    await send();

    expect(commitInput).toHaveBeenCalledWith(
      expect.objectContaining({ clearEditor: true, extraDraftKeys: ["sA"] }),
    );
  });
});

// MUL-6380: a chat session outlives the permission that created it. The agent can
// be flipped to personal, change owner, or drop this member from its allow-list;
// the server keeps serving the transcript (view gate) but refuses every send
// (invoke gate, MUL-4525). The controller must reach that verdict up front so the
// composer is read-only, instead of the user learning it from a 403 after typing.
describe("useChatController revoked invoke permission", () => {
  const revokedSession = makeSession({ id: "revoked", agent_id: "agent-a" });

  beforeEach(() => {
    h.createSessionMutate.mockClear();
    vi.mocked(api.sendChatMessage).mockClear();
  });

  afterEach(() => {
    invokableAgentIds.current = null;
  });

  it("flags the open session's agent as revoked while still resolving it", () => {
    invokableAgentIds.current = [];
    const result = setup("revoked", [revokedSession], [agentA]);

    // Still bound — the transcript stays readable and the header keeps naming
    // the real agent; only running is refused.
    expect(result.current.activeAgent?.id).toBe("agent-a");
    expect(result.current.isAgentAccessRevoked).toBe(true);
    // Not conflated with the retired-agent state, which has different copy.
    expect(result.current.isAgentArchived).toBe(false);
  });

  it("does not flag an agent the user may still invoke", () => {
    invokableAgentIds.current = ["agent-a"];
    const result = setup("revoked", [revokedSession], [agentA]);

    expect(result.current.isAgentAccessRevoked).toBe(false);
  });

  it("refuses the send instead of letting the server reject it", async () => {
    invokableAgentIds.current = [];
    const result = setup("revoked", [revokedSession], [agentA]);

    let sent: boolean | undefined;
    await act(async () => {
      sent = await result.current.handleSend("are you there?");
    });

    expect(sent).toBe(false);
    expect(vi.mocked(api.sendChatMessage)).not.toHaveBeenCalled();
    expect(h.createSessionMutate).not.toHaveBeenCalled();
  });
});

describe("useChatController queue clear ordering & new-session stop rollback", () => {
  beforeEach(() => {
    vi.mocked(api.sendChatMessage).mockReset();
    vi.mocked(api.clearQueuedChatTasks).mockReset();
    vi.mocked(api.cancelTaskById).mockReset();
    h.queryClient.getQueryData.mockReset();
    h.createSessionMutate.mockReset();
    h.createSessionMutate.mockImplementation(async () => ({ id: "new-session" }));
    h.store.setActiveSession.mockClear();
  });

  it("serializes Clear all after an in-flight queued send and cancels waiting queued items", async () => {
    const runningTask: ChatPendingTask = {
      task_id: "task-active",
      status: "running",
      supports_queue: true,
      can_supplement: false,
      queued_tasks: [],
    };
    const session = makeSession({ id: "s-queue", agent_id: "agent-a" });
    const result = setup("s-queue", [session], [agentA], runningTask);

    const serverQueue: string[] = [];
    const events: string[] = [];
    let resolveFirstSend!: () => void;

    vi.mocked(api.sendChatMessage).mockImplementation(async (_sid, content) => {
      events.push(`send:start:${content}`);
      if (content === "First queued") {
        await new Promise<void>((resolve) => {
          resolveFirstSend = resolve;
        });
      }
      serverQueue.push(content);
      events.push(`send:done:${content}`);
      return {
        message_id: `msg-${content}`,
        task_id: `task-${content}`,
        created_at: "2026-12-21T00:00:01Z",
        queued: true,
        supports_queue: true,
      };
    });
    vi.mocked(api.clearQueuedChatTasks).mockImplementation(async () => {
      events.push("clear:server");
      serverQueue.length = 0;
      return { cleared: 1 } as never;
    });

    const commitFirst = vi.fn();
    const commitSecond = vi.fn();

    let p1!: Promise<boolean>;
    let p2!: Promise<boolean>;
    let pClear!: Promise<void>;

    act(() => {
      p1 = result.current.handleSend("First queued", undefined, commitFirst, [], { queue: true });
      p2 = result.current.handleSend("Second queued", undefined, commitSecond, [], { queue: true });
      pClear = result.current.handleClearQueuedTasks();
    });

    // Clear all MUST NOT hit the server while First queued is still in flight.
    expect(vi.mocked(api.clearQueuedChatTasks)).not.toHaveBeenCalled();

    await act(async () => {
      resolveFirstSend();
      await Promise.all([p1, p2, pClear]);
    });

    expect(vi.mocked(api.sendChatMessage)).toHaveBeenCalledTimes(1);
    expect(vi.mocked(api.clearQueuedChatTasks)).toHaveBeenCalledTimes(1);
    expect(serverQueue).toEqual([]);
    expect(events).toEqual([
      "send:start:First queued",
      "send:done:First queued",
      "clear:server",
    ]);
    expect(commitFirst).toHaveBeenCalledWith(
      expect.objectContaining({ suppressLocalRollback: true }),
    );
    expect(commitSecond).toHaveBeenCalledWith(
      expect.objectContaining({ suppressLocalRollback: true }),
    );
  });

  it("leaves local rollback enabled when stopping a brand-new chat before ensureSession resolves", async () => {
    let resolveSession!: (val: { id: string }) => void;
    h.createSessionMutate.mockImplementation(
      () => new Promise<{ id: string }>((resolve) => {
        resolveSession = resolve;
      }),
    );

    const result = setup(null, [], [agentA]);
    const commitInput = vi.fn();
    let sendPromise!: Promise<boolean>;

    act(() => {
      sendPromise = result.current.handleSend("First message on new chat", undefined, commitInput);
    });
    act(() => {
      result.current.handleStop();
    });

    let accepted: boolean | undefined;
    await act(async () => {
      resolveSession({ id: "created-late" });
      accepted = await sendPromise;
    });

    expect(accepted).toBe(false);
    expect(vi.mocked(api.sendChatMessage)).not.toHaveBeenCalled();
    expect(vi.mocked(api.cancelTaskById)).not.toHaveBeenCalled();
    // No server restore exists -> commitInput must NOT suppress ChatInput's local draft rollback.
    expect(commitInput).not.toHaveBeenCalledWith(
      expect.objectContaining({ suppressLocalRollback: true }),
    );
  });

  it("suppresses local rollback once sendChatMessage reached the server and deferred cancel runs", async () => {
    let resolveSend!: () => void;
    vi.mocked(api.sendChatMessage).mockImplementation(async () => {
      await new Promise<void>((resolve) => {
        resolveSend = resolve;
      });
      return {
        message_id: "m-new-1",
        task_id: "task-new-1",
        created_at: "2026-12-21T00:00:01Z",
        supports_queue: true,
      };
    });
    vi.mocked(api.cancelTaskById).mockResolvedValue({
      cancelled_chat_message: {
        chat_session_id: "new-session",
        message_id: "m-new-1",
        content: "First message on new chat",
        restore_to_input: true,
      },
    } as never);

    const result = setup(null, [], [agentA]);
    const commitInput = vi.fn();
    let sendPromise!: Promise<boolean>;

    act(() => {
      sendPromise = result.current.handleSend("First message on new chat", undefined, commitInput);
    });
    // Wait for createSessionMutate to settle so sendChatMessage is in flight.
    await waitFor(() => expect(vi.mocked(api.sendChatMessage)).toHaveBeenCalledTimes(1));

    act(() => {
      result.current.handleStop();
    });

    let accepted: boolean | undefined;
    await act(async () => {
      resolveSend();
      accepted = await sendPromise;
    });

    expect(accepted).toBe(false);
    expect(vi.mocked(api.cancelTaskById)).toHaveBeenCalledTimes(1);
    expect(commitInput).toHaveBeenCalledWith(
      expect.objectContaining({ suppressLocalRollback: true }),
    );
  });
});

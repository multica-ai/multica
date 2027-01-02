// @vitest-environment jsdom
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  DEFAULT_V1_SIDEBAR_PREFS,
  type V1AgentEntryKey,
  type V1WorkspaceSidebarPrefs,
} from "@multica/core/navigation";
import type { Agent, ChatSession } from "@multica/core/types";
import { useChatWorkspaceController } from "./use-chat-controller";

const h = vi.hoisted(() => ({
  wsId: "ws-1",
  userId: "u-1",
  v1Enabled: true,
  agentsSection: true,
  activeSessionId: null as string | null,
  selectedAgentId: null as string | null,
  agents: [] as Agent[],
  sessions: [] as ChatSession[],
  prefs: null as V1WorkspaceSidebarPrefs | null,
  addAgent: vi.fn(),
  sendChatMessage: vi.fn(),
  createChatSession: vi.fn(),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => h.wsId,
}));

vi.mock("@multica/core/platform", () => ({
  getCurrentWsId: () => h.wsId,
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } | null }) => unknown) =>
    selector({ user: { id: h.userId } }),
}));

vi.mock("@multica/core/workspace/queries", () => ({
  squadListOptions: () => ({ queryKey: ["workspaces", h.wsId, "squads"], queryFn: async () => [] }),
  agentListOptions: () => ({
    queryKey: ["workspaces", h.wsId, "agents"],
    queryFn: async () => h.agents,
  }),
  memberListOptions: () => ({
    queryKey: ["workspaces", h.wsId, "members"],
    queryFn: async () => [{ user_id: h.userId, role: "admin" }],
  }),
}));

vi.mock("@multica/core/projects/queries", () => ({
  projectListOptions: () => ({
    queryKey: ["workspaces", h.wsId, "projects"],
    queryFn: async () => [],
  }),
}));

vi.mock("@multica/core/agents", () => ({
  isAgentRuntimeBound: () => true,
  useAgentPresenceDetail: () => ({ availability: "online" }),
  useWorkspaceAgentAvailability: () => new Map(),
}));

vi.mock("@multica/core/chat/queries", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/chat/queries")>();
  return {
    ...actual,
    chatSessionsOptions: () => ({
      queryKey: actual.chatKeys.sessions(h.wsId),
      queryFn: async () => h.sessions,
    }),
    chatMessagesPageOptions: () => ({
      queryKey: ["chat-messages-page"],
      queryFn: async () => ({ messages: [], has_more: false }),
      initialPageParam: undefined,
      getNextPageParam: () => undefined,
    }),
    chatWakeupsOptions: () => ({
      queryKey: ["chat-wakeups"],
      queryFn: async () => [],
    }),
    pendingChatTaskOptions: () => ({
      queryKey: ["chat-pending"],
      queryFn: async () => null,
    }),
    usePendingChatTurnPolling: () => {},
  };
});

vi.mock("@multica/core/chat/mutations", () => ({
  useCreateChatSession: () => ({ mutateAsync: h.createChatSession }),
  useSetChatSessionProject: () => ({ mutate: vi.fn() }),
  useSetChatSessionArchived: () => ({ mutate: vi.fn() }),
  useMarkChatSessionRead: () => ({ mutate: vi.fn() }),
  useConsumeChatDraftRestore: () => ({ mutate: vi.fn() }),
  useCancelChatWakeup: () => ({ mutate: vi.fn() }),
  useRescheduleChatWakeup: () => ({ mutate: vi.fn() }),
  useRetryChatWakeup: () => ({ mutate: vi.fn() }),
  useFireChatWakeup: () => ({ mutate: vi.fn() }),
}));

vi.mock("@multica/core/chat", () => {
  const storeState = () => ({
    activeSessionId: h.activeSessionId,
    selectedAgentId: h.selectedAgentId,
    selectedProjectId: null,
    pendingSendRestores: {},
    setActiveSession: (id: string | null) => {
      h.activeSessionId = id;
    },
    setSelectedAgentId: (id: string | null) => {
      h.selectedAgentId = id;
    },
    setSelectedProjectId: vi.fn(),
  });
  const useChatStore = (selector: (s: ReturnType<typeof storeState>) => unknown) =>
    selector(storeState());
  useChatStore.getState = storeState;
  return { useChatStore };
});

vi.mock("@multica/core/api", () => ({
  api: {
    sendChatMessage: (...args: unknown[]) => h.sendChatMessage(...args),
  },
  dispatchReasonCode: () => null,
}));

vi.mock("@multica/core/navigation", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/navigation")>();
  return {
    ...actual,
    get V1_SIDEBAR_AGENTS_ENABLED() {
      return h.agentsSection;
    },
    useV1SidebarPrefs: () => ({
      ...(h.prefs ?? actual.DEFAULT_V1_SIDEBAR_PREFS),
      loaded: true,
    }),
    useV1SidebarActions: () => ({
      addAgent: (key: V1AgentEntryKey, visibleKeys?: readonly V1AgentEntryKey[]) =>
        h.addAgent(key, visibleKeys),
    }),
  };
});

vi.mock("../../layout/app-shell-context", () => ({
  useAppShell: () => ({ v1Enabled: h.v1Enabled }),
}));

vi.mock("../../issues/components/pickers/assignee-picker", () => ({
  canAssignAgent: () => ({ allowed: true }),
}));

vi.mock("../../common/use-app-foreground", () => ({
  useAppForeground: () => true,
}));

vi.mock("../../i18n", () => ({
  useT: () => ({ t: () => "x" }),
}));

vi.mock("sonner", () => ({
  toast: { error: vi.fn(), success: vi.fn() },
}));

function makeAgent(id: string, name: string, ownerId: string, createdAt: string): Agent {
  return {
    id,
    workspace_id: "ws-1",
    name,
    owner_id: ownerId,
    runtime_id: "rt-1",
    runtime_bound: true,
    created_at: createdAt,
    updated_at: createdAt,
    archived_at: null,
  } as unknown as Agent;
}

function makeWrapper(qc: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  };
}

describe("useChatWorkspaceController V1 sidebar auto-add on 1:1 DM send", () => {
  beforeEach(() => {
    h.v1Enabled = true;
    h.agentsSection = true;
    h.activeSessionId = "sess-b";
    h.selectedAgentId = "ag-b";
    h.agents = [
      makeAgent("ag-a", "Agent A", "u-1", "2026-02-10T00:00:00Z"),
      makeAgent("ag-b", "Agent B", "u-2", "2026-01-01T00:00:00Z"),
    ];
    h.sessions = [
      {
        id: "sess-b",
        workspace_id: "ws-1",
        agent_id: "ag-b",
        creator_id: "u-1",
        title: "Chat with B",
        status: "active",
        has_unread: false,
        is_project_main: false,
        created_at: "2026-03-01T00:00:00Z",
        updated_at: "2026-03-01T00:00:00Z",
        last_message: { role: "assistant", content: "Reply", created_at: "2026-03-01T00:05:00Z" },
      } as unknown as ChatSession,
    ];
    h.prefs = {
      ...DEFAULT_V1_SIDEBAR_PREFS,
      dismissedAgents: { "agent:ag-b": Date.parse("2026-03-01T00:02:00Z") },
    };
    h.addAgent.mockReset();
    h.sendChatMessage.mockReset();
    h.createChatSession.mockReset();
  });

  it("does not re-add a removed agent when continuing to send messages in the existing session", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(["workspaces", "ws-1", "agents"], h.agents);
    qc.setQueryData(["workspaces", "ws-1", "members"], [{ user_id: "u-1", role: "admin" }]);
    qc.setQueryData(["chat", "ws-1", "sessions"], h.sessions);

    h.sendChatMessage.mockResolvedValueOnce({
      message_id: "msg-follow-up",
      task_id: "task-follow-up",
      created_at: "2026-03-01T00:10:00Z",
    });

    const { result } = renderHook(() => useChatWorkspaceController(), {
      wrapper: makeWrapper(qc),
    });

    // Staying on existing session sess-b must NOT undo sidebar removal
    await act(async () => {
      await result.current.handleSend("follow up in old session");
    });
    expect(h.createChatSession).not.toHaveBeenCalled();
    expect(h.addAgent).not.toHaveBeenCalled();
  });

  it("restores a removed agent and appends it after existing sidebar entries only when a new 1:1 DM send succeeds", async () => {
    h.activeSessionId = null;
    h.selectedAgentId = "ag-b";

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(["workspaces", "ws-1", "agents"], h.agents);
    qc.setQueryData(["workspaces", "ws-1", "members"], [{ user_id: "u-1", role: "admin" }]);
    qc.setQueryData(["chat", "ws-1", "sessions"], h.sessions);

    h.createChatSession.mockResolvedValue({
      id: "sess-b-new",
      workspace_id: "ws-1",
      agent_id: "ag-b",
      creator_id: "u-1",
      title: "",
      status: "active",
      has_unread: false,
      is_project_main: false,
      created_at: "2026-03-01T00:10:00Z",
      updated_at: "2026-03-01T00:10:00Z",
      last_message: null,
    });
    h.sendChatMessage.mockRejectedValueOnce(new Error("offline"));

    const { result } = renderHook(() => useChatWorkspaceController(), {
      wrapper: makeWrapper(qc),
    });

    // Failed send in a newly created session must NOT restore the removed agent
    await act(async () => {
      await result.current.handleSend("hello while offline");
    });
    expect(h.addAgent).not.toHaveBeenCalled();

    // Successful first send in a new 1:1 DM restores agent:ag-b and snapshots ["agent:ag-a"]
    h.sendChatMessage.mockResolvedValueOnce({
      message_id: "msg-2",
      task_id: "task-2",
      created_at: "2026-03-01T00:11:00Z",
    });
    await act(async () => {
      await result.current.handleSend("hello new chat");
    });
    expect(h.addAgent).toHaveBeenCalledTimes(1);
    expect(h.addAgent).toHaveBeenCalledWith("agent:ag-b", ["agent:ag-a"]);
  });

  it("leaves saved sidebar agents alone while the section is not offered", async () => {
    h.agentsSection = false;
    h.activeSessionId = null;
    h.selectedAgentId = "ag-b";
    h.createChatSession.mockResolvedValue({
      ...h.sessions[0],
      id: "sess-b-new",
      last_message: null,
    });
    h.sendChatMessage.mockResolvedValueOnce({
      message_id: "msg-1",
      task_id: "task-1",
      created_at: "2026-03-01T00:11:00Z",
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(["workspaces", "ws-1", "agents"], h.agents);
    qc.setQueryData(["workspaces", "ws-1", "members"], [{ user_id: "u-1", role: "admin" }]);
    qc.setQueryData(["chat", "ws-1", "sessions"], h.sessions);

    const { result } = renderHook(() => useChatWorkspaceController(), {
      wrapper: makeWrapper(qc),
    });
    await act(async () => {
      await result.current.handleSend("hello");
    });
    expect(h.sendChatMessage).toHaveBeenCalledTimes(1);
    expect(h.addAgent).not.toHaveBeenCalled();
  });

  it("does not write sidebar prefs when starting a new 1:1 DM with an agent already in the sidebar", async () => {
    h.activeSessionId = null;
    h.selectedAgentId = "ag-a";
    h.prefs = { ...DEFAULT_V1_SIDEBAR_PREFS };
    h.createChatSession.mockResolvedValueOnce({
      id: "sess-a-new",
      workspace_id: "ws-1",
      agent_id: "ag-a",
      creator_id: "u-1",
      title: "",
      status: "active",
      has_unread: false,
      is_project_main: false,
      created_at: "2026-03-01T00:10:00Z",
      updated_at: "2026-03-01T00:10:00Z",
      last_message: null,
    });
    h.sendChatMessage.mockResolvedValueOnce({
      message_id: "msg-1",
      task_id: "task-1",
      created_at: "2026-03-01T00:10:00Z",
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(["workspaces", "ws-1", "agents"], h.agents);
    qc.setQueryData(["workspaces", "ws-1", "members"], [{ user_id: "u-1", role: "admin" }]);
    qc.setQueryData(["chat", "ws-1", "sessions"], h.sessions);

    const { result } = renderHook(() => useChatWorkspaceController(), {
      wrapper: makeWrapper(qc),
    });

    await act(async () => {
      await result.current.handleSend("ping A");
    });
    expect(h.addAgent).not.toHaveBeenCalled();
  });
});

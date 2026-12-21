import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import type { Agent, ChatSession } from "../types";

const { listAgents, createAgent, listChatSessions, createChatSession } =
  vi.hoisted(() => ({
    listAgents: vi.fn(),
    createAgent: vi.fn(),
    listChatSessions: vi.fn(),
    createChatSession: vi.fn(),
  }));

vi.mock("../api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api")>();
  return {
    ...actual,
    api: {
      listAgents,
      createAgent,
      listChatSessions,
      createChatSession,
    },
  };
});

import { bootstrapStarterAgent } from "./use-bootstrap-starter-agent";

const AGENT: Agent = {
  id: "agent-1",
  workspace_id: "ws-1",
  name: "Assistant",
  description: "General-purpose workspace assistant.",
  instructions: "You are a helpful workspace assistant.",
  avatar_url: null,
  runtime_mode: "local",
  runtime_config: {},
  runtime_id: "rt-1",
  custom_args: [],
  visibility: "workspace",
  permission_mode: "public_to",
  invocation_targets: [],
  status: "idle",
  max_concurrent_tasks: 3,
  model: "claude-sonnet-4-6",
  owner_id: "user-1",
  skills: [],
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
  archived_at: null,
  archived_by: null,
};

const SESSION: ChatSession = {
  id: "session-1",
  workspace_id: "ws-1",
  agent_id: "agent-1",
  creator_id: "user-1",
  title: "",
  status: "active",
  has_unread: false,
  last_message: null,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

const INPUT = {
  workspaceId: "ws-1",
  workspaceSlug: "acme",
  runtimeId: "rt-1",
  model: "claude-sonnet-4-6",
  ownerId: "user-1",
  name: "Assistant",
  description: "General-purpose workspace assistant.",
  instructions: "You are a helpful workspace assistant.",
};

describe("bootstrapStarterAgent", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    listChatSessions.mockResolvedValue([]);
  });

  it("creates an ordinary workspace agent and opens a blank chat session", async () => {
    listAgents.mockResolvedValue([]);
    createAgent.mockResolvedValue(AGENT);
    createChatSession.mockResolvedValue(SESSION);

    const result = await bootstrapStarterAgent(INPUT);

    expect(listAgents).toHaveBeenCalledWith({ workspace_id: "ws-1" }, "acme");
    expect(createAgent).toHaveBeenCalledWith(
      {
        name: "Assistant",
        description: "General-purpose workspace assistant.",
        instructions: "You are a helpful workspace assistant.",
        runtime_id: "rt-1",
        model: "claude-sonnet-4-6",
        visibility: "workspace",
        max_concurrent_tasks: 3,
      },
      "acme",
    );
    expect(createChatSession).toHaveBeenCalledWith(
      { agent_id: "agent-1", reuse_if_empty: true },
      "acme",
    );
    expect(result).toEqual({ agent: AGENT, chatSession: SESSION });
  });

  it("reuses a matching onboarding agent and its existing blank session across refresh", async () => {
    listAgents.mockResolvedValue([AGENT]);
    listChatSessions.mockResolvedValue([SESSION]);

    const result = await bootstrapStarterAgent(INPUT);

    expect(createAgent).not.toHaveBeenCalled();
    expect(listChatSessions).toHaveBeenCalledWith({ status: "active" }, "acme");
    expect(createChatSession).not.toHaveBeenCalled();
    expect(result).toEqual({ agent: AGENT, chatSession: SESSION });
  });

  it("does not take over a historical non-empty session when reusing a matching starter agent", async () => {
    const historicalSession: ChatSession = {
      ...SESSION,
      id: "session-history",
      last_message: {
        content: "Earlier chat",
        role: "user",
        created_at: "2026-01-01T00:01:00Z",
      },
    };
    const freshBlankSession: ChatSession = {
      ...SESSION,
      id: "session-fresh",
    };
    listAgents.mockResolvedValue([AGENT]);
    listChatSessions.mockResolvedValue([historicalSession]);
    createChatSession.mockResolvedValue(freshBlankSession);

    const result = await bootstrapStarterAgent(INPUT);

    expect(createAgent).not.toHaveBeenCalled();
    expect(createChatSession).toHaveBeenCalledWith(
      { agent_id: "agent-1", reuse_if_empty: true },
      "acme",
    );
    expect(result).toEqual({ agent: AGENT, chatSession: freshBlankSession });
  });

  it("does not reuse an empty active session bound to a project", async () => {
    const projectBoundEmptySession: ChatSession = {
      ...SESSION,
      id: "session-project",
      project_id: "project-1",
      last_message: null,
    };
    const freshBlankSession: ChatSession = {
      ...SESSION,
      id: "session-fresh-no-project",
      project_id: null,
    };
    listAgents.mockResolvedValue([AGENT]);
    listChatSessions.mockResolvedValue([projectBoundEmptySession]);
    createChatSession.mockResolvedValue(freshBlankSession);

    const result = await bootstrapStarterAgent(INPUT);

    expect(createAgent).not.toHaveBeenCalled();
    expect(createChatSession).toHaveBeenCalledWith(
      { agent_id: "agent-1", reuse_if_empty: true },
      "acme",
    );
    expect(result).toEqual({ agent: AGENT, chatSession: freshBlankSession });
  });

  it("requests server-side atomic reuse when a second tab races before the first session commits", async () => {
    listAgents.mockResolvedValueOnce([]).mockResolvedValueOnce([AGENT]);
    createAgent.mockRejectedValue(
      new ApiError("agent already exists", 409, "Conflict"),
    );
    listChatSessions.mockResolvedValue([]);
    createChatSession.mockResolvedValue(SESSION);

    const result = await bootstrapStarterAgent(INPUT);

    expect(createChatSession).toHaveBeenCalledWith(
      { agent_id: "agent-1", reuse_if_empty: true },
      "acme",
    );
    expect(result).toEqual({ agent: AGENT, chatSession: SESSION });
  });

  it("ignores existing agents on another runtime and creates a starter agent on the selected runtime", async () => {
    const otherRuntimeAgent: Agent = {
      ...AGENT,
      id: "agent-other-rt",
      name: "Coder",
      runtime_id: "rt-2",
    };
    listAgents.mockResolvedValue([otherRuntimeAgent]);
    createAgent.mockResolvedValue(AGENT);
    createChatSession.mockResolvedValue(SESSION);

    const result = await bootstrapStarterAgent(INPUT);

    expect(createAgent).toHaveBeenCalledWith(
      expect.objectContaining({
        name: "Assistant",
        runtime_id: "rt-1",
        model: "claude-sonnet-4-6",
      }),
      "acme",
    );
    expect(result.agent.id).toBe("agent-1");
    expect(result.agent.runtime_id).toBe("rt-1");
  });

  it("uses a suffixed name when an unrelated same-named agent exists on a different runtime", async () => {
    const collidingOtherRuntime: Agent = {
      ...AGENT,
      id: "agent-other-rt",
      name: "Assistant",
      runtime_id: "rt-2",
    };
    const createdSuffixed: Agent = {
      ...AGENT,
      id: "agent-2",
      name: "Assistant 2",
      runtime_id: "rt-1",
    };
    listAgents.mockResolvedValue([collidingOtherRuntime]);
    createAgent.mockResolvedValue(createdSuffixed);
    createChatSession.mockResolvedValue({ ...SESSION, agent_id: "agent-2" });

    const result = await bootstrapStarterAgent(INPUT);

    expect(createAgent).toHaveBeenCalledWith(
      expect.objectContaining({
        name: "Assistant 2",
        runtime_id: "rt-1",
      }),
      "acme",
    );
    expect(result.agent.id).toBe("agent-2");
    expect(result.agent.runtime_id).toBe("rt-1");
  });

  it("recovers from a concurrent 409 by reusing only a matching starter agent", async () => {
    listAgents.mockResolvedValueOnce([]).mockResolvedValueOnce([AGENT]);
    createAgent.mockRejectedValue(
      new ApiError("agent already exists", 409, "Conflict"),
    );
    listChatSessions.mockResolvedValue([SESSION]);

    const result = await bootstrapStarterAgent(INPUT);

    expect(createAgent).toHaveBeenCalledTimes(1);
    expect(listAgents).toHaveBeenCalledTimes(2);
    expect(createChatSession).not.toHaveBeenCalled();
    expect(result).toEqual({ agent: AGENT, chatSession: SESSION });
  });

  it("does not select an agent on another runtime after a 409 conflict", async () => {
    const otherRuntimeAssistant: Agent = {
      ...AGENT,
      id: "agent-rt-2",
      name: "Assistant",
      runtime_id: "rt-2",
    };
    const suffixedAgent: Agent = {
      ...AGENT,
      id: "agent-rt-1",
      name: "Assistant 2",
      runtime_id: "rt-1",
    };
    listAgents
      .mockResolvedValueOnce([])
      .mockResolvedValueOnce([otherRuntimeAssistant]);
    createAgent
      .mockRejectedValueOnce(
        new ApiError("agent already exists", 409, "Conflict"),
      )
      .mockResolvedValueOnce(suffixedAgent);
    createChatSession.mockResolvedValue({ ...SESSION, agent_id: "agent-rt-1" });

    const result = await bootstrapStarterAgent(INPUT);

    expect(createAgent).toHaveBeenCalledTimes(2);
    expect(createAgent).toHaveBeenNthCalledWith(
      2,
      expect.objectContaining({ name: "Assistant 2", runtime_id: "rt-1" }),
      "acme",
    );
    expect(result.agent.id).toBe("agent-rt-1");
    expect(result.agent.runtime_id).toBe("rt-1");
  });

  it("rejects via Zod validation when createChatSession returns an empty object", async () => {
    listAgents.mockResolvedValue([]);
    createAgent.mockResolvedValue(AGENT);
    createChatSession.mockResolvedValue({});

    await expect(bootstrapStarterAgent(INPUT)).rejects.toThrow(
      /Starter chat session creation returned an invalid response/,
    );
  });

  it("rejects via Zod validation when createAgent returns an empty object", async () => {
    listAgents.mockResolvedValue([]);
    createAgent.mockResolvedValue({});

    await expect(bootstrapStarterAgent(INPUT)).rejects.toThrow(
      /Starter agent creation returned an invalid response/,
    );
    expect(createChatSession).not.toHaveBeenCalled();
  });
});

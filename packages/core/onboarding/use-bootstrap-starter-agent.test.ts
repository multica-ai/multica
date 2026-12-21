import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import type { Agent, ChatSession } from "../types";

const { listAgents, createAgent, createChatSession } = vi.hoisted(() => ({
  listAgents: vi.fn(),
  createAgent: vi.fn(),
  createChatSession: vi.fn(),
}));

vi.mock("../api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../api")>();
  return {
    ...actual,
    api: {
      listAgents,
      createAgent,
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
  model: "",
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
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

const INPUT = {
  workspaceId: "ws-1",
  workspaceSlug: "acme",
  runtimeId: "rt-1",
  model: "claude-sonnet-4-6",
  name: "Assistant",
  description: "General-purpose workspace assistant.",
  instructions: "You are a helpful workspace assistant.",
};

describe("bootstrapStarterAgent", () => {
  beforeEach(() => {
    vi.clearAllMocks();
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
      { agent_id: "agent-1" },
      "acme",
    );
    expect(result).toEqual({ agent: AGENT, chatSession: SESSION });
  });

  it("reuses an existing active workspace agent without creating a duplicate", async () => {
    listAgents.mockResolvedValue([AGENT]);
    createChatSession.mockResolvedValue(SESSION);

    const result = await bootstrapStarterAgent(INPUT);

    expect(createAgent).not.toHaveBeenCalled();
    expect(createChatSession).toHaveBeenCalledWith(
      { agent_id: "agent-1" },
      "acme",
    );
    expect(result).toEqual({ agent: AGENT, chatSession: SESSION });
  });

  it("recovers from a concurrent 409 name conflict by reusing the existing agent", async () => {
    listAgents
      .mockResolvedValueOnce([])
      .mockResolvedValueOnce([AGENT]);
    createAgent.mockRejectedValue(new ApiError("agent already exists", 409, "Conflict"));
    createChatSession.mockResolvedValue(SESSION);

    const result = await bootstrapStarterAgent(INPUT);

    expect(createAgent).toHaveBeenCalledTimes(1);
    expect(listAgents).toHaveBeenCalledTimes(2);
    expect(result).toEqual({ agent: AGENT, chatSession: SESSION });
  });
});

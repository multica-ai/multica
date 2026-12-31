// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { afterEach, describe, expect, it } from "vitest";
import type { Agent, AgentDetail } from "../types";
import { workspaceKeys } from "./queries";
import { patchAgentStatusFromEvent, showsUnnamedAgent } from "./ws-updaters";

function makeAgent(overrides: Partial<Agent> = {}): Agent {
  return {
    id: "agent-1",
    workspace_id: "ws-1",
    runtime_id: "rt-1",
    name: "Builder",
    description: "Builds things",
    avatar_url: null,
    runtime_mode: "cloud",
    runtime_config: { model: "claude" },
    custom_args: [],
    visibility: "workspace",
    permission_mode: "public_to",
    invocation_targets: [{ target_type: "workspace", target_id: null }],
    model: "",
    status: "idle",
    max_concurrent_tasks: 2,
    owner_id: "user-1",
    skills: [{ id: "skill-1", name: "review" }],
    runtime_availability: "online",
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-18T10:00:00Z",
    archived_at: null,
    archived_by: null,
    ...overrides,
  };
}

function makeAgentDetail(overrides: Partial<AgentDetail> = {}): AgentDetail {
  return {
    ...makeAgent(),
    instructions: "Keep instructions intact",
    skills: [{ id: "skill-1", name: "review", description: "Reviews code" }],
    ...overrides,
  };
}

describe("patchAgentStatusFromEvent", () => {
  let qc: QueryClient | undefined;

  afterEach(() => {
    qc?.clear();
    qc = undefined;
  });

  function createClient() {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    return qc;
  }

  it("patches cached list and detail entries in place while preserving viewer-scoped fields and dataUpdatedAt", () => {
    const client = createClient();
    const serverFetchedAt = Date.parse("2026-12-18T10:00:00Z");
    const agent1 = makeAgent({ id: "agent-1", status: "idle", runtime_availability: "online" });
    const agent2 = makeAgent({ id: "agent-2", status: "idle", name: "Reviewer" });
    client.setQueryData(workspaceKeys.agents("ws-1"), [agent1, agent2], {
      updatedAt: serverFetchedAt,
    });
    client.setQueryData(workspaceKeys.agent("ws-1", "agent-1"), makeAgentDetail(), {
      updatedAt: serverFetchedAt,
    });

    const handled = patchAgentStatusFromEvent(client, "ws-1", {
      status_only: true,
      agent: {
        id: "agent-1",
        status: "working",
        updated_at: "2026-12-18T10:05:00Z",
        // Broadcast maps strip skills/instructions/runtime_availability; the
        // patcher must ignore these and keep the cached viewer-scoped fields.
        skills: [],
      },
    });

    expect(handled).toBe(true);
    const list = client.getQueryData<Agent[]>(workspaceKeys.agents("ws-1"));
    expect(list).toHaveLength(2);
    expect(list![0]).toMatchObject({
      id: "agent-1",
      status: "working",
      updated_at: "2026-12-18T10:05:00Z",
      runtime_availability: "online",
      skills: [{ id: "skill-1", name: "review" }],
    });
    expect(list![0]).not.toHaveProperty("instructions");
    expect(list![1]).toBe(agent2);
    expect(client.getQueryState(workspaceKeys.agents("ws-1"))?.dataUpdatedAt).toBe(
      serverFetchedAt,
    );

    const detail = client.getQueryData<AgentDetail>(workspaceKeys.agent("ws-1", "agent-1"));
    expect(detail).toMatchObject({
      id: "agent-1",
      status: "working",
      updated_at: "2026-12-18T10:05:00Z",
      instructions: "Keep instructions intact",
      runtime_availability: "online",
      skills: [{ id: "skill-1", name: "review", description: "Reviews code" }],
    });
    expect(
      client.getQueryState(workspaceKeys.agent("ws-1", "agent-1"))?.dataUpdatedAt,
    ).toBe(serverFetchedAt);
  });

  it("falls back when status_only is absent (older server or non-status edit)", () => {
    const client = createClient();
    client.setQueryData(workspaceKeys.agents("ws-1"), [makeAgent()]);

    expect(
      patchAgentStatusFromEvent(client, "ws-1", {
        agent: { id: "agent-1", status: "working", updated_at: "2026-12-18T10:05:00Z" },
      }),
    ).toBe(false);
    expect(
      patchAgentStatusFromEvent(client, "ws-1", {
        agent_id: "agent-1",
        skills: [],
      }),
    ).toBe(false);
  });

  it("falls back when the cached list does not contain the agent id", () => {
    const client = createClient();
    client.setQueryData(workspaceKeys.agents("ws-1"), [makeAgent({ id: "agent-1" })]);

    const handled = patchAgentStatusFromEvent(client, "ws-1", {
      status_only: true,
      agent: { id: "agent-unknown", status: "working", updated_at: "2026-12-18T10:05:00Z" },
    });

    expect(handled).toBe(false);
  });

  it("falls back when an affected query is currently fetching", async () => {
    const client = createClient();
    client.setQueryData(workspaceKeys.agents("ws-1"), [makeAgent()]);
    let resolveFetch!: (agents: Agent[]) => void;
    const inFlight = client.fetchQuery({
      queryKey: workspaceKeys.agents("ws-1"),
      queryFn: () =>
        new Promise<Agent[]>((resolve) => {
          resolveFetch = resolve;
        }),
    });

    const handled = patchAgentStatusFromEvent(client, "ws-1", {
      status_only: true,
      agent: { id: "agent-1", status: "working", updated_at: "2026-12-18T10:05:00Z" },
    });

    expect(handled).toBe(false);
    resolveFetch([makeAgent()]);
    await inFlight;
  });

  it("falls back when an affected query is already invalidated so setQueryData does not clear it", async () => {
    const client = createClient();
    client.setQueryData(workspaceKeys.agents("ws-1"), [makeAgent()]);
    await client.invalidateQueries({ queryKey: workspaceKeys.agents("ws-1"), refetchType: "none" });

    const handled = patchAgentStatusFromEvent(client, "ws-1", {
      status_only: true,
      agent: { id: "agent-1", status: "working", updated_at: "2026-12-18T10:05:00Z" },
    });

    expect(handled).toBe(false);
    expect(client.getQueryState(workspaceKeys.agents("ws-1"))?.isInvalidated).toBe(true);
  });

  it("ignores older out-of-order status events without regressing cached status or rewriting cache", () => {
    const client = createClient();
    const fresh = makeAgent({ status: "working", updated_at: "2026-12-18T10:10:00Z" });
    const list = [fresh];
    client.setQueryData(workspaceKeys.agents("ws-1"), list);
    const updateCountBefore = client.getQueryState(workspaceKeys.agents("ws-1"))?.dataUpdateCount;

    const handled = patchAgentStatusFromEvent(client, "ws-1", {
      status_only: true,
      agent: { id: "agent-1", status: "idle", updated_at: "2026-12-18T10:05:00Z" },
    });

    expect(handled).toBe(true);
    expect(client.getQueryData<Agent[]>(workspaceKeys.agents("ws-1"))).toBe(list);
    expect(client.getQueryData<Agent[]>(workspaceKeys.agents("ws-1"))?.[0]?.status).toBe("working");
    expect(client.getQueryState(workspaceKeys.agents("ws-1"))?.dataUpdateCount).toBe(
      updateCountBefore,
    );
  });

  it("ignores duplicate same-second same-status events without rewriting cache", () => {
    const client = createClient();
    const fresh = makeAgent({ status: "working", updated_at: "2026-12-18T10:10:00Z" });
    const list = [fresh];
    client.setQueryData(workspaceKeys.agents("ws-1"), list);
    const updateCountBefore = client.getQueryState(workspaceKeys.agents("ws-1"))?.dataUpdateCount;

    const handled = patchAgentStatusFromEvent(client, "ws-1", {
      status_only: true,
      agent: { id: "agent-1", status: "working", updated_at: "2026-12-18T10:10:00Z" },
    });

    expect(handled).toBe(true);
    expect(client.getQueryData<Agent[]>(workspaceKeys.agents("ws-1"))).toBe(list);
    expect(client.getQueryState(workspaceKeys.agents("ws-1"))?.dataUpdateCount).toBe(
      updateCountBefore,
    );
  });

  it("falls back on same-second status conflicts in reverse order (idle before working)", () => {
    const client = createClient();
    const initial = makeAgent({ status: "idle", updated_at: "2026-12-18T10:00:00Z" });
    client.setQueryData(workspaceKeys.agents("ws-1"), [initial]);
    client.setQueryData(workspaceKeys.agent("ws-1", "agent-1"), initial);

    // Run starts and completes within 10:00:05Z; `idle` arrives first.
    expect(
      patchAgentStatusFromEvent(client, "ws-1", {
        status_only: true,
        agent: { id: "agent-1", status: "idle", updated_at: "2026-12-18T10:00:05Z" },
      }),
    ).toBe(true);

    // Delayed `working` from the same second arrives next -> must fall back
    // instead of overwriting list and detail to `working`.
    expect(
      patchAgentStatusFromEvent(client, "ws-1", {
        status_only: true,
        agent: { id: "agent-1", status: "working", updated_at: "2026-12-18T10:00:05Z" },
      }),
    ).toBe(false);
    expect(client.getQueryData<Agent[]>(workspaceKeys.agents("ws-1"))?.[0]?.status).toBe("idle");
    expect(client.getQueryData<Agent>(workspaceKeys.agent("ws-1", "agent-1"))?.status).toBe("idle");
  });

  it("falls back on same-second status conflicts in order (working before idle)", () => {
    const client = createClient();
    const initial = makeAgent({ status: "idle", updated_at: "2026-12-18T10:00:00Z" });
    client.setQueryData(workspaceKeys.agents("ws-1"), [initial]);
    client.setQueryData(workspaceKeys.agent("ws-1", "agent-1"), initial);

    expect(
      patchAgentStatusFromEvent(client, "ws-1", {
        status_only: true,
        agent: { id: "agent-1", status: "working", updated_at: "2026-12-18T10:00:05Z" },
      }),
    ).toBe(true);

    // Same-second `idle` arrives next -> must fall back rather than dropping.
    expect(
      patchAgentStatusFromEvent(client, "ws-1", {
        status_only: true,
        agent: { id: "agent-1", status: "idle", updated_at: "2026-12-18T10:00:05Z" },
      }),
    ).toBe(false);
  });

  it("falls back atomically when detail has a same-second conflict even if list is older", () => {
    const client = createClient();
    const older = makeAgent({ status: "idle", updated_at: "2026-12-18T10:00:00Z" });
    const newerDetail = makeAgent({ status: "idle", updated_at: "2026-12-18T10:00:05Z" });
    const list = [older];
    client.setQueryData(workspaceKeys.agents("ws-1"), list);
    client.setQueryData(workspaceKeys.agent("ws-1", "agent-1"), newerDetail);

    expect(
      patchAgentStatusFromEvent(client, "ws-1", {
        status_only: true,
        agent: { id: "agent-1", status: "working", updated_at: "2026-12-18T10:00:05Z" },
      }),
    ).toBe(false);
    // Neither list nor detail was mutated before falling back.
    expect(client.getQueryData<Agent[]>(workspaceKeys.agents("ws-1"))).toBe(list);
    expect(client.getQueryData<Agent>(workspaceKeys.agent("ws-1", "agent-1"))).toBe(newerDetail);
  });

  it("falls back on malformed payloads or unknown statuses", () => {
    const client = createClient();
    client.setQueryData(workspaceKeys.agents("ws-1"), [makeAgent()]);

    expect(patchAgentStatusFromEvent(client, "ws-1", null)).toBe(false);
    expect(
      patchAgentStatusFromEvent(client, "ws-1", {
        status_only: true,
        agent: { id: "agent-1", status: "bogus", updated_at: "2026-12-18T10:05:00Z" },
      }),
    ).toBe(false);
    expect(
      patchAgentStatusFromEvent(client, "ws-1", {
        status_only: true,
        agent: { id: "agent-1", status: "working", updated_at: "not-a-date" },
      }),
    ).toBe(false);
  });

  it("handles a cold cache cleanly without seeding a partial list", () => {
    const client = createClient();

    const handled = patchAgentStatusFromEvent(client, "ws-1", {
      status_only: true,
      agent: { id: "agent-1", status: "working", updated_at: "2026-12-18T10:05:00Z" },
    });

    expect(handled).toBe(true);
    expect(client.getQueryData(workspaceKeys.agents("ws-1"))).toBeUndefined();
    expect(client.getQueryData(workspaceKeys.agent("ws-1", "agent-1"))).toBeUndefined();
  });
});

describe("showsUnnamedAgent", () => {
  const shows = (names: unknown, type: string, payload: unknown) => {
    const qc = new QueryClient();
    qc.setQueryData(workspaceKeys.agents("ws-1"), [makeAgent()]);
    if (names !== undefined) qc.setQueryData(workspaceKeys.agentNames("ws-1"), names);
    const result = showsUnnamedAgent(qc, "ws-1", type, payload);
    qc.clear();
    return result;
  };
  const comment = (author_id: string, author_type = "agent") => ({ comment: { author_type, author_id } });

  it.each([
    ["a comment", "comment:created", comment("agent-9")],
    ["an assignment", "issue:updated", { issue: { assignee_type: "agent", assignee_id: "agent-9" } }],
    ["an unassigned issue", "issue:created", { issue: { creator_type: "agent", creator_id: "agent-9" } }],
    ["a run on an issue", "task:queued", { agent_id: "agent-9", issue_id: "i-1" }],
    ["a run on a doc", "task:dispatch", { agent_id: "agent-9", doc_id: "d-1" }],
  ])("is true for %s by an agent neither list knows", (_name, type, payload) => {
    expect(shows([], type, payload)).toBe(true);
  });

  it.each([
    ["an agent in the directory", [], "comment:created", comment("agent-1")],
    ["an agent already named", [{ id: "agent-9", name: "Bot", avatar_url: null }], "comment:created", comment("agent-9")],
    ["a member's comment", [], "comment:created", comment("user-9", "member")],
    ["an edit to an issue a deleted agent created", [], "issue:updated", { issue: { creator_type: "agent", creator_id: "agent-9" } }],
    // Nobody else sees a chat, so its agent stays unnamed on purpose.
    ["a chat run", [], "task:queued", { agent_id: "agent-9", chat_session_id: "c-1" }],
    ["a server without the endpoint", null, "comment:created", comment("agent-9")],
  ])("is false for %s", (_name, names, type, payload) => {
    expect(shows(names, type, payload)).toBe(false);
  });
});

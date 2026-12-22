import { beforeEach, describe, expect, it } from "vitest";
import { paths } from "../paths";
import type { Agent, ChatSession, Project, Squad } from "../types";
import type { AgentPresenceDetail } from "../agents";
import {
  DEFAULT_V1_SIDEBAR_PREFS,
  agentEntryKey,
  isV1IssuesPath,
  isV1SettingsPath,
  resolveV1SidebarAgents,
  resolveV1SidebarProjects,
  squadEntryKey,
  useV1SidebarStore,
} from "./v1-sidebar-store";

function makeAgent(id: string, name: string, updatedAt = "2026-01-01T00:00:00Z", archived = false): Agent {
  return {
    id,
    name,
    updated_at: updatedAt,
    archived_at: archived ? "2026-01-02T00:00:00Z" : null,
  } as unknown as Agent;
}

function makeSquad(id: string, name: string, leaderId: string, updatedAt = "2026-01-01T00:00:00Z"): Squad {
  return {
    id,
    name,
    leader_id: leaderId,
    updated_at: updatedAt,
    archived_at: null,
  } as unknown as Squad;
}

function makeProject(id: string, title: string, updatedAt = "2026-01-01T00:00:00Z", archived = false): Project {
  return {
    id,
    title,
    updated_at: updatedAt,
    archived_at: archived ? "2026-01-02T00:00:00Z" : null,
  } as unknown as Project;
}

function makeSession(agentId: string, updatedAt: string): ChatSession {
  return {
    id: `sess-${agentId}`,
    agent_id: agentId,
    updated_at: updatedAt,
    created_at: updatedAt,
    status: "active",
  } as unknown as ChatSession;
}

describe("v1-sidebar-store route helpers", () => {
  const p = paths.workspace("acme");

  it("classifies Settings and consolidated infrastructure routes as settings mode", () => {
    expect(isV1SettingsPath("/acme/settings", p)).toBe(true);
    expect(isV1SettingsPath("/acme/runtimes", p)).toBe(true);
    expect(isV1SettingsPath("/acme/runtimes/rt-1", p)).toBe(true);
    expect(isV1SettingsPath("/acme/skills", p)).toBe(true);
    expect(isV1SettingsPath("/acme/skills/sk-1", p)).toBe(true);
    expect(isV1SettingsPath("/acme/apps", p)).toBe(true);
    expect(isV1SettingsPath("/acme/apps/github", p)).toBe(true);
    expect(isV1SettingsPath("/acme/usage", p)).toBe(true);

    expect(isV1SettingsPath("/acme/issues", p)).toBe(false);
    expect(isV1SettingsPath("/acme/projects/p-1", p)).toBe(false);
    expect(isV1SettingsPath("/acme/agents", p)).toBe(false);
    expect(isV1SettingsPath("/acme/chat", p)).toBe(false);
  });

  it("groups issues, my-issues, and views under the single Issues workbench entry", () => {
    expect(isV1IssuesPath("/acme/issues", p)).toBe(true);
    expect(isV1IssuesPath("/acme/issues/ACM-1", p)).toBe(true);
    expect(isV1IssuesPath("/acme/my-issues", p)).toBe(true);
    expect(isV1IssuesPath("/acme/views", p)).toBe(true);
    expect(isV1IssuesPath("/acme/projects", p)).toBe(false);
  });

  it("persists per-workspace collapse toggle for the inbox working shelf", () => {
    const store = useV1SidebarStore.getState();
    store.setInboxWorkingCollapsed("ws-toggle", true);
    expect(useV1SidebarStore.getState().byWorkspace["ws-toggle"]?.inboxWorkingCollapsed).toBe(true);
    store.setInboxWorkingCollapsed("ws-toggle", false);
    expect(useV1SidebarStore.getState().byWorkspace["ws-toggle"]?.inboxWorkingCollapsed).toBe(false);
  });
});

describe("resolveV1SidebarAgents", () => {
  it("merges squads into agents, caps large workspaces to the configured limit, and honors custom drag order before running/recent", () => {
    const agents = Array.from({ length: 12 }, (_, idx) =>
      makeAgent(`a-${idx}`, `Agent ${String(idx).padStart(2, "0")}`, `2026-01-${String(idx + 1).padStart(2, "0")}T00:00:00Z`),
    );
    agents.push(makeAgent("a-archived", "Archived Agent", "2026-12-01T00:00:00Z", true));
    const squads = [makeSquad("s-1", "JSquad", "a-1", "2026-01-05T00:00:00Z")];
    const sessions = [makeSession("a-2", "2026-06-01T00:00:00Z")];
    const byAgent = new Map<string, AgentPresenceDetail>([
      ["a-3", { availability: "online", workload: "working", runningCount: 1, queuedCount: 0 } as AgentPresenceDetail],
    ]);

    const result = resolveV1SidebarAgents({
      agents,
      squads,
      sessions,
      byAgent,
      activeKey: null,
      prefs: {
        ...DEFAULT_V1_SIDEBAR_PREFS,
        agentOrder: [squadEntryKey("s-1"), agentEntryKey("a-0")],
        hiddenAgentKeys: [agentEntryKey("a-11")],
        agentLimit: 5,
      },
    });

    expect(result.totalCount).toBe(13);
    expect(result.visible).toHaveLength(5);
    expect(result.visible[0]?.key).toBe("squad:s-1");
    expect(result.visible[1]?.key).toBe("agent:a-0");
    expect(result.visible[2]?.key).toBe("agent:a-3");
    expect(result.visible[3]?.key).toBe("agent:a-2");
    expect(result.visible.some((e) => e.key === "agent:a-11")).toBe(false);
  });

  it("keeps the currently active agent visible even if beyond the limit or hidden", () => {
    const agents = Array.from({ length: 10 }, (_, idx) =>
      makeAgent(`a-${idx}`, `Agent ${idx}`),
    );
    const result = resolveV1SidebarAgents({
      agents,
      squads: [],
      sessions: [],
      byAgent: new Map(),
      activeKey: agentEntryKey("a-9"),
      prefs: {
        ...DEFAULT_V1_SIDEBAR_PREFS,
        hiddenAgentKeys: [agentEntryKey("a-9")],
        agentLimit: 3,
      },
    });

    expect(result.visible.some((e) => e.key === "agent:a-9" && e.active)).toBe(true);
  });
});

describe("resolveV1SidebarProjects", () => {
  it("honors custom dragged project order, respects limit and hidden list, and keeps open project visible", () => {
    const projects = [
      makeProject("p-1", "Alpha", "2026-01-01T00:00:00Z"),
      makeProject("p-2", "Beta", "2026-03-01T00:00:00Z"),
      makeProject("p-3", "Gamma", "2026-02-01T00:00:00Z"),
      makeProject("p-4", "Delta", "2026-04-01T00:00:00Z"),
      makeProject("p-arch", "Archived", "2026-05-01T00:00:00Z", true),
    ];

    const result = resolveV1SidebarProjects({
      projects,
      activeProjectId: "p-3",
      prefs: {
        ...DEFAULT_V1_SIDEBAR_PREFS,
        projectOrder: ["p-1"],
        hiddenProjectIds: ["p-4"],
        projectLimit: 2,
      },
    });

    expect(result.totalCount).toBe(4);
    expect(result.visible.map((v) => v.project.id)).toEqual(["p-1", "p-2", "p-3"]);
    expect(result.visible[2]?.active).toBe(true);
  });
});

describe("useV1SidebarStore", () => {
  beforeEach(() => {
    useV1SidebarStore.setState({ byWorkspace: {}, lastWorkspacePath: {} });
  });

  it("persists custom drag order, removes hidden entries from custom order, and resets cleanly", () => {
    const store = useV1SidebarStore.getState();
    store.reorderAgents("ws-1", ["agent:a-2", "agent:a-1"]);
    expect(useV1SidebarStore.getState().byWorkspace["ws-1"]?.agentOrder).toEqual([
      "agent:a-2",
      "agent:a-1",
    ]);

    store.toggleHideAgent("ws-1", "agent:a-1");
    expect(useV1SidebarStore.getState().byWorkspace["ws-1"]?.agentOrder).toEqual(["agent:a-2"]);
    expect(useV1SidebarStore.getState().byWorkspace["ws-1"]?.hiddenAgentKeys).toEqual(["agent:a-1"]);

    store.setAgentLimit("ws-1", 8);
    expect(useV1SidebarStore.getState().byWorkspace["ws-1"]?.agentLimit).toBe(8);

    store.resetAgents("ws-1");
    expect(useV1SidebarStore.getState().byWorkspace["ws-1"]?.agentOrder).toEqual([]);
    expect(useV1SidebarStore.getState().byWorkspace["ws-1"]?.hiddenAgentKeys).toEqual([]);
    expect(useV1SidebarStore.getState().byWorkspace["ws-1"]?.agentLimit).toBe(6);

    store.reorderProjects("ws-1", ["p-2", "p-1"]);
    expect(useV1SidebarStore.getState().byWorkspace["ws-1"]?.projectOrder).toEqual(["p-2", "p-1"]);
    store.resetProjects("ws-1");
    expect(useV1SidebarStore.getState().byWorkspace["ws-1"]?.projectOrder).toEqual([]);
  });
});

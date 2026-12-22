import { describe, expect, it } from "vitest";
import { paths } from "../paths";
import type { Agent, ChatSession, Project, Squad } from "../types";
import type { AgentPresenceDetail } from "../agents";
import {
  DEFAULT_V1_SECTION_ORDER,
  DEFAULT_V1_SIDEBAR_PREFS,
  V1_DYNAMIC_AGENT_LIMIT,
  agentEntryKey,
  computeAddProject,
  computeDismissAgent,
  computePinAgent,
  computeRemoveProject,
  computeReorderProjects,
  computeReorderSections,
  computeResetSidebarLayout,
  computeSetInboxWorkingCollapsed,
  computeSetInboxWorkingCompact,
  computeSetInboxWorkingScope,
  computeSetSectionVisible,
  computeSetTopItemVisible,
  isV1IssuesPath,
  isV1ProjectInSidebar,
  isV1SettingsPath,
  isV1SidebarLayoutDefault,
  resolveLatestV1ChatSession,
  resolveV1SidebarAgents,
  resolveV1SidebarProjects,
  squadEntryKey,
  v1SidebarPrefsFromDoc,
  v1SidebarPrefsToDoc,
} from "./v1-sidebar-store";

function makeAgent(
  id: string,
  name: string,
  updatedAt = "2026-01-01T00:00:00Z",
  archived = false,
): Agent {
  return {
    id,
    name,
    updated_at: updatedAt,
    archived_at: archived ? "2026-01-02T00:00:00Z" : null,
  } as unknown as Agent;
}

function makeSquad(
  id: string,
  name: string,
  leaderId: string,
  opts: { creatorId?: string; memberIds?: string[]; updatedAt?: string } = {},
): Squad {
  return {
    id,
    name,
    leader_id: leaderId,
    creator_id: opts.creatorId ?? "other-user",
    member_preview: (opts.memberIds ?? []).map((member_id) => ({
      member_type: "member",
      member_id,
      role: "member",
    })),
    created_at: opts.updatedAt ?? "2026-01-01T00:00:00Z",
    updated_at: opts.updatedAt ?? "2026-01-01T00:00:00Z",
    archived_at: null,
  } as unknown as Squad;
}

function makeProject(
  id: string,
  title: string,
  opts: {
    creatorId?: string | null;
    leadId?: string | null;
    leadType?: "member" | "agent" | null;
    status?: Project["status"];
    createdAt?: string;
    updatedAt?: string;
    archived?: boolean;
  } = {},
): Project {
  return {
    id,
    title,
    status: opts.status ?? "in_progress",
    creator_type: opts.creatorId ? "member" : null,
    creator_id: opts.creatorId ?? null,
    lead_type: opts.leadType ?? (opts.leadId ? "member" : null),
    lead_id: opts.leadId ?? null,
    created_at: opts.createdAt ?? "2026-01-01T00:00:00Z",
    updated_at: opts.updatedAt ?? "2026-01-01T00:00:00Z",
    archived_at: opts.archived ? "2026-01-02T00:00:00Z" : null,
  } as unknown as Project;
}

function makeSession(
  agentId: string,
  updatedAt: string,
  opts: {
    id?: string;
    isProjectMain?: boolean;
    archived?: boolean;
    lastMessageAt?: string | null;
  } = {},
): ChatSession {
  const lastMessageAt = opts.lastMessageAt === undefined ? updatedAt : opts.lastMessageAt;
  return {
    id: opts.id ?? `sess-${agentId}-${updatedAt}`,
    agent_id: agentId,
    updated_at: updatedAt,
    created_at: updatedAt,
    status: opts.archived ? "archived" : "active",
    is_project_main: opts.isProjectMain ?? false,
    last_message: lastMessageAt ? { created_at: lastMessageAt } : null,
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

  it("groups issues, my-issues, and views under the Issues section", () => {
    expect(isV1IssuesPath("/acme/issues", p)).toBe(true);
    expect(isV1IssuesPath("/acme/issues/ACM-1", p)).toBe(true);
    expect(isV1IssuesPath("/acme/my-issues", p)).toBe(true);
    expect(isV1IssuesPath("/acme/views", p)).toBe(true);
    expect(isV1IssuesPath("/acme/projects", p)).toBe(false);
  });

  it("toggles per-workspace collapse state for the inbox working shelf", () => {
    const collapsed = computeSetInboxWorkingCollapsed(DEFAULT_V1_SIDEBAR_PREFS, true);
    expect(collapsed.inboxWorkingCollapsed).toBe(true);
    const expanded = computeSetInboxWorkingCollapsed(collapsed, false);
    expect(expanded.inboxWorkingCollapsed).toBe(false);

    expect(DEFAULT_V1_SIDEBAR_PREFS.inboxWorkingCompact).toBe(true);
    expect(DEFAULT_V1_SIDEBAR_PREFS.inboxWorkingScope).toBe("mine");
    const standard = computeSetInboxWorkingCompact(DEFAULT_V1_SIDEBAR_PREFS, false);
    expect(standard.inboxWorkingCompact).toBe(false);
    const workspaceScope = computeSetInboxWorkingScope(standard, "workspace");
    expect(workspaceScope.inboxWorkingScope).toBe("workspace");
  });
});

describe("resolveV1SidebarAgents (dynamic recent chats)", () => {
  it("shows only chatted agents with real messages and pinned entries — never empty sessions, unpinned squads, or unrelated agents", () => {
    const agents = [
      makeAgent("a-chatted-old", "OldChat", "2026-12-01T00:00:00Z"),
      makeAgent("a-chatted-new", "NewChat", "2026-01-01T00:00:00Z"),
      makeAgent("a-empty-session", "EmptyDraftBot", "2026-12-30T00:00:00Z"),
      makeAgent("a-stranger", "ColleagueBot", "2026-12-30T00:00:00Z"),
      makeAgent("a-project-lead", "ProjectLeadBot", "2026-12-30T00:00:00Z"),
      makeAgent("a-pinned", "PinnedBot", "2026-01-01T00:00:00Z"),
      makeAgent("a-archived", "ArchivedBot", "2026-12-30T00:00:00Z", true),
    ];
    const squads = [
      makeSquad("s-pinned", "PinnedSquad", "a-pinned", { memberIds: ["u-1"], updatedAt: "2026-05-01T00:00:00Z" }),
      makeSquad("s-unpinned-mine", "MyUnpinnedSquad", "a-pinned", {
        creatorId: "u-1",
        memberIds: ["u-1"],
        updatedAt: "2026-12-01T00:00:00Z",
      }),
    ];
    const sessions = [
      makeSession("a-chatted-old", "2026-12-01T00:00:00Z", { lastMessageAt: "2026-04-01T00:00:00Z" }),
      makeSession("a-chatted-new", "2026-06-01T00:00:00Z", { lastMessageAt: "2026-06-01T00:00:00Z" }),
      // Empty draft session with no last_message must NOT enter the recent list.
      makeSession("a-empty-session", "2026-12-30T00:00:00Z", { lastMessageAt: null }),
      // Canonical project Lead chats must NOT pollute the 1:1 Agents DM list.
      makeSession("a-project-lead", "2026-07-01T00:00:00Z", { isProjectMain: true }),
    ];

    const result = resolveV1SidebarAgents({
      agents,
      squads,
      sessions,
      byAgent: new Map<string, AgentPresenceDetail>(),
      activeKey: null,
      userId: "u-1",
      prefs: {
        ...DEFAULT_V1_SIDEBAR_PREFS,
        pinnedAgentKeys: [agentEntryKey("a-pinned"), squadEntryKey("s-pinned")],
      },
    });

    expect(result.totalCount).toBe(8);
    expect(result.visible.map((e) => e.key)).toEqual([
      "agent:a-pinned",
      "squad:s-pinned",
      "agent:a-chatted-new",
      "agent:a-chatted-old",
    ]);
    expect(result.visible[0]?.pinned).toBe(true);
    expect(result.visible[1]?.pinned).toBe(true);
    expect(result.visible.some((e) => e.key === "agent:a-empty-session")).toBe(false);
    expect(result.visible.some((e) => e.key === "agent:a-stranger")).toBe(false);
    expect(result.visible.some((e) => e.key === "agent:a-project-lead")).toBe(false);
    expect(result.visible.some((e) => e.key === "squad:s-unpinned-mine")).toBe(false);
  });

  it("hides a dismissed agent even if its session is renamed, returning only when a newer real message arrives", () => {
    const agents = [makeAgent("a-1", "Mika")];
    const dismissedAt = Date.parse("2026-06-01T01:00:00Z");

    // Session was renamed at 03:00 (bumping updated_at) but last_message stayed at 00:30
    const renamedOnly = resolveV1SidebarAgents({
      agents,
      squads: [],
      sessions: [
        makeSession("a-1", "2026-06-01T03:00:00Z", { lastMessageAt: "2026-06-01T00:30:00Z" }),
      ],
      byAgent: new Map(),
      activeKey: null,
      userId: "u-1",
      prefs: {
        ...DEFAULT_V1_SIDEBAR_PREFS,
        dismissedAgents: { "agent:a-1": dismissedAt },
      },
    });
    expect(renamedOnly.visible).toHaveLength(0);

    const cameBack = resolveV1SidebarAgents({
      agents,
      squads: [],
      sessions: [
        makeSession("a-1", "2026-06-01T02:00:00Z", { lastMessageAt: "2026-06-01T02:00:00Z" }),
      ],
      byAgent: new Map(),
      activeKey: null,
      userId: "u-1",
      prefs: {
        ...DEFAULT_V1_SIDEBAR_PREFS,
        dismissedAgents: { "agent:a-1": dismissedAt },
      },
    });
    expect(cameBack.visible.map((e) => e.key)).toEqual(["agent:a-1"]);
  });

  it("picks the session with the latest real message for navigation, ignoring newer renames and empty drafts", () => {
    const sessions = [
      makeSession("a-1", "2026-06-05T00:00:00Z", { id: "sess-empty", lastMessageAt: null }),
      makeSession("a-1", "2026-06-04T00:00:00Z", {
        id: "sess-renamed-older-msg",
        lastMessageAt: "2026-06-01T00:00:00Z",
      }),
      makeSession("a-1", "2026-06-02T00:00:00Z", {
        id: "sess-newest-msg",
        lastMessageAt: "2026-06-02T00:00:00Z",
      }),
    ];
    expect(resolveLatestV1ChatSession(sessions, "a-1")?.id).toBe("sess-newest-msg");
    expect(resolveLatestV1ChatSession([sessions[0]!], "a-1")).toBeNull();
  });

  it("caps unpinned dynamic chats at V1_DYNAMIC_AGENT_LIMIT while keeping pinned and active entries visible", () => {
    const agents = Array.from({ length: 12 }, (_, idx) => makeAgent(`a-${idx}`, `Agent ${idx}`));
    const sessions = agents.map((a, idx) =>
      makeSession(a.id, `2026-06-${String(idx + 1).padStart(2, "0")}T00:00:00Z`),
    );

    const result = resolveV1SidebarAgents({
      agents,
      squads: [],
      sessions,
      byAgent: new Map(),
      activeKey: agentEntryKey("a-0"),
      userId: "u-1",
      prefs: {
        ...DEFAULT_V1_SIDEBAR_PREFS,
        pinnedAgentKeys: [agentEntryKey("a-1")],
      },
    });

    // 1 pinned + V1_DYNAMIC_AGENT_LIMIT unpinned + 1 active overflow entry
    expect(result.visible).toHaveLength(1 + V1_DYNAMIC_AGENT_LIMIT + 1);
    expect(result.visible[0]?.key).toBe("agent:a-1");
    expect(result.visible.at(-1)).toMatchObject({ key: "agent:a-0", active: true });
  });
});

describe("resolveV1SidebarProjects (static manually maintained)", () => {
  it("shows only created, led, or explicitly added projects, locks manual order, and never jumps on updated_at", () => {
    const projects = [
      makeProject("p-created", "Created", {
        creatorId: "u-1",
        createdAt: "2026-01-01T00:00:00Z",
        updatedAt: "2026-01-01T00:00:00Z",
      }),
      makeProject("p-led", "Led", {
        leadId: "u-1",
        createdAt: "2026-01-02T00:00:00Z",
        updatedAt: "2026-12-30T00:00:00Z",
      }),
      makeProject("p-added", "Added", {
        creatorId: "u-2",
        createdAt: "2026-01-03T00:00:00Z",
        updatedAt: "2026-01-03T00:00:00Z",
      }),
      makeProject("p-other", "OtherTeam", {
        creatorId: "u-2",
        createdAt: "2026-01-04T00:00:00Z",
        updatedAt: "2026-12-31T00:00:00Z",
      }),
      makeProject("p-removed", "RemovedMine", {
        creatorId: "u-1",
        createdAt: "2026-01-05T00:00:00Z",
      }),
      makeProject("p-arch", "Archived", { creatorId: "u-1", archived: true }),
    ];

    const prefs = {
      ...DEFAULT_V1_SIDEBAR_PREFS,
      addedProjectIds: ["p-added"],
      removedProjectIds: ["p-removed"],
      projectOrder: ["p-added", "p-created"],
    };

    const result = resolveV1SidebarProjects({
      projects,
      activeProjectId: "p-created",
      userId: "u-1",
      prefs,
    });

    expect(result.totalCount).toBe(5);
    expect(result.visible.map((v) => v.project.id)).toEqual(["p-added", "p-created", "p-led"]);
    expect(result.visible[1]?.active).toBe(true);
    expect(isV1ProjectInSidebar(projects[0]!, prefs, "u-1")).toBe(true);
    expect(isV1ProjectInSidebar(projects[2]!, prefs, "u-1")).toBe(true);
    expect(isV1ProjectInSidebar(projects[3]!, prefs, "u-1")).toBe(false);
    expect(isV1ProjectInSidebar(projects[4]!, prefs, "u-1")).toBe(false);
  });

  it("excludes cancelled and completed projects by default even when created or led by the user, while allowing explicit star override", () => {
    const projects = [
      makeProject("p-planned", "Planned", { creatorId: "u-1", status: "planned" }),
      makeProject("p-active", "In Progress", { creatorId: "u-1", status: "in_progress" }),
      makeProject("p-paused", "Paused", { leadId: "u-1", status: "paused" }),
      makeProject("p-completed", "Completed", { creatorId: "u-1", status: "completed" }),
      makeProject("p-cancelled", "Cancelled", { creatorId: "u-1", leadId: "u-1", status: "cancelled" }),
      makeProject("p-starred-cancelled", "Starred Cancelled", { creatorId: "u-1", status: "cancelled" }),
    ];

    const prefs = {
      ...DEFAULT_V1_SIDEBAR_PREFS,
      addedProjectIds: ["p-starred-cancelled"],
    };

    const result = resolveV1SidebarProjects({
      projects,
      activeProjectId: null,
      userId: "u-1",
      prefs,
    });

    expect(result.totalCount).toBe(6);
    expect(result.visible.map((v) => v.project.id)).toEqual([
      "p-active",
      "p-paused",
      "p-planned",
      "p-starred-cancelled",
    ]);
    expect(isV1ProjectInSidebar(projects[3]!, prefs, "u-1")).toBe(false);
    expect(isV1ProjectInSidebar(projects[4]!, prefs, "u-1")).toBe(false);
    expect(isV1ProjectInSidebar(projects[5]!, prefs, "u-1")).toBe(true);
  });

  it("always keeps all live shared projects visible for guests even if removedProjectIds is non-empty", () => {
    const projects = [
      makeProject("p-1", "Client Portal", { creatorId: "u-2" }),
      makeProject("p-2", "Shared Beta", { creatorId: "u-2" }),
    ];
    const result = resolveV1SidebarProjects({
      projects,
      activeProjectId: null,
      userId: "u-guest",
      guest: true,
      prefs: { ...DEFAULT_V1_SIDEBAR_PREFS, removedProjectIds: ["p-2"] },
    });
    expect(result.visible.map((v) => v.project.id)).toEqual(["p-1", "p-2"]);
  });
});

describe("v1 sidebar preference mutators & cloud doc serialization", () => {
  it("round-trips cloud preference docs cleanly and tolerates malformed remote fields", () => {
    const original = {
      pinnedAgentKeys: [squadEntryKey("s-1"), agentEntryKey("a-1")],
      dismissedAgents: { "agent:a-2": 1700000000000 },
      addedProjectIds: ["p-3"],
      removedProjectIds: ["p-4"],
      projectOrder: ["p-3", "p-1"],
      agentsCollapsed: false,
      projectsCollapsed: true,
      issuesCollapsed: true,
      inboxWorkingCollapsed: true,
      inboxWorkingCompact: false,
      inboxWorkingScope: "workspace" as const,
      showDocs: false,
      showAutomation: false,
      hiddenSections: ["pinned" as const, "issues" as const],
      sectionOrder: ["issues" as const, "agents" as const, "projects" as const, "pinned" as const],
    };
    const roundTripped = v1SidebarPrefsFromDoc(v1SidebarPrefsToDoc(original));
    expect(roundTripped).toEqual(original);

    const resilient = v1SidebarPrefsFromDoc({
      pinnedAgentKeys: ["agent:a-1", "bogus", 123],
      dismissedAgents: { "agent:a-2": 42, "bad-key": 100, "agent:nan": "nope" },
      issuesCollapsed: "not-a-bool",
      inboxWorkingCollapsed: "yes",
      inboxWorkingCompact: "no",
      inboxWorkingScope: "everything",
      showDocs: "yes",
      hiddenSections: ["agents", "unknown", 42],
      sectionOrder: ["issues", "issues", "bogus"],
    });
    expect(resilient.pinnedAgentKeys).toEqual(["agent:a-1"]);
    expect(resilient.dismissedAgents).toEqual({ "agent:a-2": 42 });
    expect(resilient.issuesCollapsed).toBe(false);
    expect(resilient.inboxWorkingCollapsed).toBe(false);
    expect(resilient.inboxWorkingCompact).toBe(true);
    expect(resilient.inboxWorkingScope).toBe("mine");
    expect(resilient.showDocs).toBe(true);
    expect(resilient.showAutomation).toBe(true);
    expect(resilient.hiddenSections).toEqual(["agents"]);
    // Always normalizes to contain all 4 valid sections with no duplicates
    expect(resilient.sectionOrder).toEqual(["issues", "pinned", "agents", "projects"]);
  });

  it("toggles top items, hides/reorders sections, and resets only layout without erasing curated items", () => {
    let prefs = DEFAULT_V1_SIDEBAR_PREFS;
    prefs = computePinAgent(prefs, "agent:a-1", true);
    prefs = computeAddProject(prefs, "p-1");
    expect(isV1SidebarLayoutDefault(prefs)).toBe(true);

    prefs = computeSetTopItemVisible(prefs, "docs", false);
    prefs = computeSetTopItemVisible(prefs, "automation", false);
    prefs = computeSetSectionVisible(prefs, "issues", false);
    prefs = computeReorderSections(prefs, ["issues", "projects", "agents", "pinned"]);

    expect(prefs.showDocs).toBe(false);
    expect(prefs.showAutomation).toBe(false);
    expect(prefs.hiddenSections).toEqual(["issues"]);
    expect(prefs.sectionOrder).toEqual(["issues", "projects", "agents", "pinned"]);
    expect(isV1SidebarLayoutDefault(prefs)).toBe(false);

    prefs = computeSetSectionVisible(prefs, "issues", true);
    expect(prefs.hiddenSections).toEqual([]);

    prefs = computeResetSidebarLayout(prefs);
    expect(isV1SidebarLayoutDefault(prefs)).toBe(true);
    expect(prefs.sectionOrder).toEqual([...DEFAULT_V1_SECTION_ORDER]);
    // Preserves curated sidebar membership
    expect(prefs.pinnedAgentKeys).toEqual(["agent:a-1"]);
    expect(prefs.addedProjectIds).toEqual(["p-1"]);
  });

  it("updates pin, dismiss, add/remove project, and reorder deterministically", () => {
    let prefs = DEFAULT_V1_SIDEBAR_PREFS;
    prefs = computePinAgent(prefs, "agent:a-1", true);
    prefs = computePinAgent(prefs, "squad:s-1", true);
    expect(prefs.pinnedAgentKeys).toEqual(["squad:s-1", "agent:a-1"]);

    prefs = computeDismissAgent(prefs, "agent:a-1", 1000);
    expect(prefs.pinnedAgentKeys).toEqual(["squad:s-1"]);
    expect(prefs.dismissedAgents["agent:a-1"]).toBe(1000);

    prefs = computeAddProject(prefs, "p-2");
    prefs = computeAddProject(prefs, "p-1");
    prefs = computeReorderProjects(prefs, ["p-1", "p-2"]);
    expect(prefs.projectOrder).toEqual(["p-1", "p-2"]);

    prefs = computeRemoveProject(prefs, "p-1");
    expect(prefs.addedProjectIds).toEqual(["p-2"]);
    expect(prefs.removedProjectIds).toEqual(["p-1"]);
    expect(prefs.projectOrder).toEqual(["p-2"]);
  });
});

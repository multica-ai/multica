import { describe, expect, it } from "vitest";
import { paths } from "../paths";
import type { Agent, ChatSession, Project, Squad } from "../types";
import type { AgentPresenceDetail } from "../agents";
import {
  DEFAULT_V1_SECTION_ORDER,
  DEFAULT_V1_SIDEBAR_PREFS,
  agentEntryKey,
  availableV1Sections,
  computeAddAgent,
  computeAddProject,
  computeRemoveAgent,
  computeRemoveProject,
  computeReorderAgents,
  computeReorderProjects,
  computeReorderSections,
  computeResetSidebarLayout,
  computeSetInboxWorkingCollapsed,
  computeSetInboxWorkingOthersCollapsed,
  computeSetInboxWorkingCompact,
  computeSetInboxWorkingScope,
  computeSetInboxWorkingShowInSidebar,
  computeSetSectionVisible,
  computeSetTopItemVisible,
  isV1AgentInSidebar,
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
  opts: {
    ownerId?: string | null;
    createdAt?: string;
    updatedAt?: string;
    archived?: boolean;
  } = {},
): Agent {
  const createdAt = opts.createdAt ?? opts.updatedAt ?? "2026-01-01T00:00:00Z";
  return {
    id,
    name,
    owner_id: opts.ownerId ?? "other-user",
    created_at: createdAt,
    updated_at: opts.updatedAt ?? createdAt,
    archived_at: opts.archived ? "2026-01-02T00:00:00Z" : null,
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

    expect(DEFAULT_V1_SIDEBAR_PREFS.inboxWorkingOthersCollapsed).toBe(false);
    const othersCollapsed = computeSetInboxWorkingOthersCollapsed(DEFAULT_V1_SIDEBAR_PREFS, true);
    expect(othersCollapsed.inboxWorkingOthersCollapsed).toBe(true);
    const othersExpanded = computeSetInboxWorkingOthersCollapsed(othersCollapsed, false);
    expect(othersExpanded.inboxWorkingOthersCollapsed).toBe(false);

    expect(DEFAULT_V1_SIDEBAR_PREFS.inboxWorkingCompact).toBe(true);
    expect(DEFAULT_V1_SIDEBAR_PREFS.inboxWorkingScope).toBe("mine");
    const standard = computeSetInboxWorkingCompact(DEFAULT_V1_SIDEBAR_PREFS, false);
    expect(standard.inboxWorkingCompact).toBe(false);
    const workspaceScope = computeSetInboxWorkingScope(standard, "workspace");
    expect(workspaceScope.inboxWorkingScope).toBe("workspace");
    expect(DEFAULT_V1_SIDEBAR_PREFS.inboxWorkingShowInSidebar).toBe(true);
    const hiddenSidebarCount = computeSetInboxWorkingShowInSidebar(workspaceScope, false);
    expect(hiddenSidebarCount.inboxWorkingShowInSidebar).toBe(false);
  });
});

describe("resolveV1SidebarAgents (unified curated list)", () => {
  it("shows owned agents, created squads, chatted agents, and explicitly added entries — never empty sessions, project-main chats, or unrelated agents/squads", () => {
    const agents = [
      makeAgent("a-owned", "MyBot", { ownerId: "u-1", createdAt: "2026-01-01T00:00:00Z" }),
      makeAgent("a-chatted-old", "OldChat", { createdAt: "2026-01-02T00:00:00Z" }),
      makeAgent("a-chatted-new", "NewChat", { createdAt: "2026-01-03T00:00:00Z" }),
      makeAgent("a-empty-session", "EmptyDraftBot", { createdAt: "2026-01-04T00:00:00Z" }),
      makeAgent("a-stranger", "ColleagueBot", { createdAt: "2026-01-05T00:00:00Z" }),
      makeAgent("a-project-lead", "ProjectLeadBot", { createdAt: "2026-01-06T00:00:00Z" }),
      makeAgent("a-added", "AddedBot", { createdAt: "2026-01-07T00:00:00Z" }),
      makeAgent("a-archived", "ArchivedBot", { ownerId: "u-1", archived: true }),
    ];
    const squads = [
      makeSquad("s-added", "AddedSquad", "a-added", { updatedAt: "2026-05-01T00:00:00Z" }),
      makeSquad("s-mine", "MySquad", "a-owned", {
        creatorId: "u-1",
        updatedAt: "2026-01-08T00:00:00Z",
      }),
      makeSquad("s-other", "OtherSquad", "a-stranger", {
        creatorId: "other-user",
        updatedAt: "2026-01-09T00:00:00Z",
      }),
    ];
    const sessions = [
      makeSession("a-chatted-old", "2026-12-01T00:00:00Z", { lastMessageAt: "2026-04-01T00:00:00Z" }),
      makeSession("a-chatted-new", "2026-06-01T00:00:00Z", { lastMessageAt: "2026-06-01T00:00:00Z" }),
      // Empty draft session with no last_message must NOT enter the list.
      makeSession("a-empty-session", "2026-12-30T00:00:00Z", { lastMessageAt: null }),
      // Canonical project Lead chats must NOT pollute the 1:1 Agents list.
      makeSession("a-project-lead", "2026-07-01T00:00:00Z", { isProjectMain: true }),
    ];

    const prefs = {
      ...DEFAULT_V1_SIDEBAR_PREFS,
      addedAgentKeys: [agentEntryKey("a-added"), squadEntryKey("s-added")],
      agentOrder: [squadEntryKey("s-added"), agentEntryKey("a-added")],
    };

    const result = resolveV1SidebarAgents({
      agents,
      squads,
      sessions,
      byAgent: new Map<string, AgentPresenceDetail>(),
      activeKey: null,
      userId: "u-1",
      prefs,
    });

    expect(result.totalCount).toBe(10);
    // Ordered entries first in manual order, then unordered eligible entries in sidebar-entry order
    expect(result.visible.map((e) => e.key)).toEqual([
      "squad:s-added",
      "agent:a-added",
      "agent:a-owned",
      "squad:s-mine",
      "agent:a-chatted-old",
      "agent:a-chatted-new",
    ]);
    expect(result.visible.some((e) => e.key === "agent:a-empty-session")).toBe(false);
    expect(result.visible.some((e) => e.key === "agent:a-stranger")).toBe(false);
    expect(result.visible.some((e) => e.key === "agent:a-project-lead")).toBe(false);
    expect(result.visible.some((e) => e.key === "squad:s-other")).toBe(false);

    // Shared membership predicate agrees with resolver
    expect(
      isV1AgentInSidebar({ entry: { kind: "agent", agent: agents[0]! }, prefs, userId: "u-1" }),
    ).toBe(true);
    expect(
      isV1AgentInSidebar({ entry: { kind: "agent", agent: agents[4]! }, prefs, userId: "u-1" }),
    ).toBe(false);
    expect(
      isV1AgentInSidebar({ entry: { kind: "squad", squad: squads[1]! }, prefs, userId: "u-1" }),
    ).toBe(true);
    expect(
      isV1AgentInSidebar({ entry: { kind: "squad", squad: squads[2]! }, prefs, userId: "u-1" }),
    ).toBe(false);
  });

  it("hides a removed agent immediately even while actively viewed or owned, and never revives it on an incoming assistant reply in the old session", () => {
    const agents = [makeAgent("a-1", "Mika", { ownerId: "u-1" })];
    const dismissedAt = Date.parse("2026-06-01T01:00:00Z");

    // Removing while actively viewed hides immediately
    const removedWhileActive = resolveV1SidebarAgents({
      agents,
      squads: [],
      sessions: [
        makeSession("a-1", "2026-06-01T03:00:00Z", { lastMessageAt: "2026-06-01T00:30:00Z" }),
      ],
      byAgent: new Map(),
      activeKey: agentEntryKey("a-1"),
      userId: "u-1",
      prefs: {
        ...DEFAULT_V1_SIDEBAR_PREFS,
        dismissedAgents: { "agent:a-1": dismissedAt },
      },
    });
    expect(removedWhileActive.visible).toHaveLength(0);

    // Assistant reply arriving AFTER removal on the same session must NOT undo removal
    const prefsAfterRemove = computeRemoveAgent(DEFAULT_V1_SIDEBAR_PREFS, "agent:a-1", dismissedAt);
    const afterAssistantReply = resolveV1SidebarAgents({
      agents,
      squads: [],
      sessions: [
        {
          ...makeSession("a-1", "2026-06-01T02:00:00Z", { lastMessageAt: "2026-06-01T02:00:00Z" }),
          last_message: { role: "assistant", content: "Done!", created_at: "2026-06-01T02:00:00Z" },
        } as unknown as ChatSession,
      ],
      byAgent: new Map(),
      activeKey: null,
      userId: "u-1",
      prefs: prefsAfterRemove,
    });
    expect(afterAssistantReply.visible).toHaveLength(0);
    expect(
      isV1AgentInSidebar({
        entry: { kind: "agent", agent: agents[0]! },
        prefs: prefsAfterRemove,
        lastChatAt: Date.parse("2026-06-01T02:00:00Z"),
        userId: "u-1",
      }),
    ).toBe(false);

    // Explicit re-add (manual star or successful user 1:1 DM send) brings the agent back
    const prefsReadded = computeAddAgent(prefsAfterRemove, "agent:a-1");
    const afterReadd = resolveV1SidebarAgents({
      agents,
      squads: [],
      sessions: [
        makeSession("a-1", "2026-06-01T02:00:00Z", { lastMessageAt: "2026-06-01T02:00:00Z" }),
      ],
      byAgent: new Map(),
      activeKey: null,
      userId: "u-1",
      prefs: prefsReadded,
    });
    expect(afterReadd.visible.map((e) => e.key)).toEqual(["agent:a-1"]);
  });

  it("appends a newly chatted older agent after existing sidebar entries in both undragged and dragged states", () => {
    const agentA = makeAgent("a-new", "AgentA", {
      ownerId: "u-1",
      createdAt: "2026-02-10T00:00:00Z",
    });
    const agentA2 = makeAgent("a-new-2", "AgentA2", {
      ownerId: "u-1",
      createdAt: "2026-02-12T00:00:00Z",
    });
    // Colleague's agent created MUCH earlier than AgentA
    const agentBOlder = makeAgent("a-older", "AgentB", {
      ownerId: "u-2",
      createdAt: "2026-01-01T00:00:00Z",
    });
    const firstChatWithB = makeSession("a-older", "2026-03-01T00:00:00Z", {
      lastMessageAt: "2026-03-01T00:00:00Z",
    });

    // 1. Undragged (agentOrder: []): auto-included A comes first, newly chatted older B appends after A
    const undragged = resolveV1SidebarAgents({
      agents: [agentA, agentBOlder],
      squads: [],
      sessions: [firstChatWithB],
      byAgent: new Map(),
      activeKey: null,
      userId: "u-1",
      prefs: DEFAULT_V1_SIDEBAR_PREFS,
    });
    expect(undragged.visible.map((e) => e.key)).toEqual(["agent:a-new", "agent:a-older"]);

    // Explicit add (via star or 1:1 DM send) with visibleKeys snapshot also appends B after A
    const prefsAfterAddUndragged = computeAddAgent(
      DEFAULT_V1_SIDEBAR_PREFS,
      "agent:a-older",
      ["agent:a-new"],
    );
    const undraggedExplicit = resolveV1SidebarAgents({
      agents: [agentA, agentBOlder],
      squads: [],
      sessions: [firstChatWithB],
      byAgent: new Map(),
      activeKey: null,
      userId: "u-1",
      prefs: prefsAfterAddUndragged,
    });
    expect(undraggedExplicit.visible.map((e) => e.key)).toEqual(["agent:a-new", "agent:a-older"]);

    // 2. Dragged (agentOrder: [A2, A]): newly chatted older B appends at the end [A2, A, B]
    const draggedPrefs = {
      ...DEFAULT_V1_SIDEBAR_PREFS,
      agentOrder: [agentEntryKey("a-new-2"), agentEntryKey("a-new")],
    };
    const dragged = resolveV1SidebarAgents({
      agents: [agentA, agentA2, agentBOlder],
      squads: [],
      sessions: [firstChatWithB],
      byAgent: new Map(),
      activeKey: null,
      userId: "u-1",
      prefs: draggedPrefs,
    });
    expect(dragged.visible.map((e) => e.key)).toEqual([
      "agent:a-new-2",
      "agent:a-new",
      "agent:a-older",
    ]);

    const draggedExplicit = computeAddAgent(draggedPrefs, "agent:a-older", [
      "agent:a-new-2",
      "agent:a-new",
    ]);
    expect(draggedExplicit.agentOrder).toEqual([
      "agent:a-new-2",
      "agent:a-new",
      "agent:a-older",
    ]);
  });

  it("never jumps order when new chat messages arrive", () => {
    const agents = [
      makeAgent("a-1", "Alpha", { ownerId: "u-1", createdAt: "2026-01-01T00:00:00Z" }),
      makeAgent("a-2", "Beta", { ownerId: "u-1", createdAt: "2026-01-02T00:00:00Z" }),
      makeAgent("a-3", "Gamma", { ownerId: "u-1", createdAt: "2026-01-03T00:00:00Z" }),
    ];
    const prefs = {
      ...DEFAULT_V1_SIDEBAR_PREFS,
      agentOrder: [agentEntryKey("a-2"), agentEntryKey("a-1"), agentEntryKey("a-3")],
    };

    const before = resolveV1SidebarAgents({
      agents,
      squads: [],
      sessions: [makeSession("a-1", "2026-06-01T00:00:00Z")],
      byAgent: new Map(),
      activeKey: null,
      userId: "u-1",
      prefs,
    });
    const after = resolveV1SidebarAgents({
      agents,
      squads: [],
      sessions: [
        makeSession("a-1", "2026-06-01T00:00:00Z"),
        makeSession("a-3", "2026-12-01T00:00:00Z"),
      ],
      byAgent: new Map(),
      activeKey: null,
      userId: "u-1",
      prefs,
    });

    expect(before.visible.map((e) => e.key)).toEqual(["agent:a-2", "agent:a-1", "agent:a-3"]);
    expect(after.visible.map((e) => e.key)).toEqual(["agent:a-2", "agent:a-1", "agent:a-3"]);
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
    sessions.push({ ...makeSession("a-1", "2026-06-06T00:00:00Z"), squad_id: "s-1" });
    expect(resolveLatestV1ChatSession(sessions, "a-1")?.id).toBe("sess-newest-msg");
    expect(resolveLatestV1ChatSession([sessions[0]!], "a-1")).toBeNull();
  });

  it("migrates legacy pinnedAgentKeys and survives mixed-version old/new client writebacks without losing starred entries or order", () => {
    // 1. Old Desktop pinned squad S (no addedAgentKeys / agentOrder fields)
    const oldDesktopInitialDoc = {
      pinnedAgentKeys: ["squad:s-1"],
      dismissedAgents: { "agent:a-old": 1700000000000 },
      addedProjectIds: [],
      removedProjectIds: [],
      projectOrder: [],
      projectsCollapsed: false,
    };
    const newWebLoaded = v1SidebarPrefsFromDoc(oldDesktopInitialDoc);
    expect(newWebLoaded.addedAgentKeys).toEqual(["squad:s-1"]);
    expect(newWebLoaded.agentOrder).toEqual(["squad:s-1"]);

    // 2. New Web stars agent B and reorders [B, S], then writes the cloud doc
    let newWebUpdated = computeAddAgent(newWebLoaded, "agent:b-1", ["squad:s-1"]);
    newWebUpdated = computeReorderAgents(newWebUpdated, ["agent:b-1", "squad:s-1"]);
    const docFromNewWeb = v1SidebarPrefsToDoc(newWebUpdated);
    expect(docFromNewWeb.pinnedAgentKeys).toEqual(["agent:b-1", "squad:s-1"]);

    // 3. Old Desktop reads docFromNewWeb (stripping unknown addedAgentKeys & agentOrder),
    // toggles only projectsCollapsed, and writes back its whole legacy document
    const docWrittenBackByOldDesktop = {
      pinnedAgentKeys: docFromNewWeb.pinnedAgentKeys,
      dismissedAgents: docFromNewWeb.dismissedAgents,
      addedProjectIds: docFromNewWeb.addedProjectIds,
      removedProjectIds: docFromNewWeb.removedProjectIds,
      projectOrder: docFromNewWeb.projectOrder,
      projectsCollapsed: true,
    };

    // 4. New Web reloads after old Desktop writeback — BOTH S and B and their exact order [B, S] survive!
    const newWebReloaded = v1SidebarPrefsFromDoc(docWrittenBackByOldDesktop);
    expect(newWebReloaded.projectsCollapsed).toBe(true);
    expect(newWebReloaded.addedAgentKeys).toEqual(["agent:b-1", "squad:s-1"]);
    expect(newWebReloaded.agentOrder).toEqual(["agent:b-1", "squad:s-1"]);

    // 5. Removing S on New Web also survives an Old Desktop writeback without resurrecting S
    const afterRemoveS = computeRemoveAgent(newWebReloaded, "squad:s-1", 1700000005000);
    const docAfterRemove = v1SidebarPrefsToDoc(afterRemoveS);
    expect(docAfterRemove.pinnedAgentKeys).toEqual(["agent:b-1"]);
    const oldWritebackAfterRemove = {
      pinnedAgentKeys: docAfterRemove.pinnedAgentKeys,
      dismissedAgents: docAfterRemove.dismissedAgents,
      addedProjectIds: docAfterRemove.addedProjectIds,
      removedProjectIds: docAfterRemove.removedProjectIds,
      projectOrder: docAfterRemove.projectOrder,
    };
    const reloadedAfterRemove = v1SidebarPrefsFromDoc(oldWritebackAfterRemove);
    expect(reloadedAfterRemove.addedAgentKeys).toEqual(["agent:b-1"]);
    expect(reloadedAfterRemove.agentOrder).toEqual(["agent:b-1"]);
    expect(reloadedAfterRemove.dismissedAgents["squad:s-1"]).toBe(1700000005000);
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
    // A project the person has their own chat in stays; someone else's does not count.
    expect(isV1ProjectInSidebar({ ...projects[3]!, chat_session_owner_id: "u-1" }, prefs, "u-1")).toBe(true);
    expect(isV1ProjectInSidebar({ ...projects[3]!, chat_session_owner_id: "u-2" }, prefs, "u-1")).toBe(false);
    expect(isV1ProjectInSidebar(projects[0]!, prefs, "u-1")).toBe(true);
    expect(isV1ProjectInSidebar(projects[2]!, prefs, "u-1")).toBe(true);
    expect(isV1ProjectInSidebar(projects[3]!, prefs, "u-1")).toBe(false);
    expect(isV1ProjectInSidebar(projects[4]!, prefs, "u-1")).toBe(false);
  });

  it("keeps snapshot membership when relationships change and only masks pins", () => {
    const projects = [
      makeProject("mine", "Mine", { creatorId: "u-1" }),
      makeProject("peer", "Peer", { creatorId: "u-2" }),
    ];
    const prefs = { ...DEFAULT_V1_SIDEBAR_PREFS, projectsInitialized: true };
    const input = { projects, activeProjectId: null, userId: "u-1", prefs };
    expect(resolveV1SidebarProjects(input).visible).toEqual([]);
    const saved = { ...input, prefs: { ...prefs, projectOrder: ["peer"] } };
    expect(resolveV1SidebarProjects({ ...saved, pinnedIds: new Set(["peer"]) }).visible).toEqual([]);
    expect(resolveV1SidebarProjects(saved).visible.map(row => row.project.id)).toEqual(["peer"]);
  });

  it("keeps pinned projects in their saved slots across a drag and unpin", () => {
    const projectOrder = ["a", "b", "c", "d"];
    const input = {
      projects: projectOrder.map((id) => makeProject(id, id)),
      activeProjectId: null,
      userId: "u-1",
      prefs: { ...DEFAULT_V1_SIDEBAR_PREFS, projectsInitialized: true, projectOrder },
    };
    const pinnedIds = new Set(["a", "c"]);
    const { visible } = resolveV1SidebarProjects({ ...input, pinnedIds });
    expect(visible.map((row) => row.project.id)).toEqual(["b", "d"]);

    const prefs = computeReorderProjects(input.prefs, ["d", "b"]);
    const unpinned = resolveV1SidebarProjects({ ...input, prefs });
    expect(unpinned.visible.map((row) => row.project.id)).toEqual(["a", "d", "c", "b"]);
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
      addedAgentKeys: [squadEntryKey("s-1"), agentEntryKey("a-1")],
      agentOrder: [squadEntryKey("s-1"), agentEntryKey("a-1")],
      dismissedAgents: { "agent:a-2": 1700000000000 },
      addedProjectIds: ["p-3"],
      removedProjectIds: ["p-4"],
      projectOrder: ["p-3", "p-1"],
      agentsCollapsed: false,
      projectsCollapsed: true,
      issuesCollapsed: true,
      inboxWorkingCollapsed: true,
      inboxWorkingOthersCollapsed: true,
      inboxNotificationsCompact: true,
      inboxWorkingCompact: false,
      inboxWorkingScope: "workspace" as const,
      inboxWorkingShowInSidebar: false,
      showDocs: false,
      showAutomation: false,
      hiddenSections: ["pinned" as const, "issues" as const],
      sectionOrder: ["issues" as const, "agents" as const, "projects" as const, "pinned" as const],
    };
    const roundTripped = v1SidebarPrefsFromDoc(v1SidebarPrefsToDoc(original));
    expect(roundTripped).toEqual(original);

    const resilient = v1SidebarPrefsFromDoc({
      addedAgentKeys: ["agent:a-1", "bogus", 123],
      agentOrder: ["agent:a-1", "bogus", 123],
      dismissedAgents: { "agent:a-2": 42, "bad-key": 100, "agent:nan": "nope" },
      issuesCollapsed: "not-a-bool",
      inboxWorkingCollapsed: "yes",
      inboxWorkingOthersCollapsed: "nope",
      inboxNotificationsCompact: "yes",
      inboxWorkingCompact: "no",
      inboxWorkingScope: "everything",
      inboxWorkingShowInSidebar: "never",
      showDocs: "yes",
      hiddenSections: ["agents", "unknown", 42],
      sectionOrder: ["issues", "issues", "bogus"],
    });
    expect(resilient.addedAgentKeys).toEqual(["agent:a-1"]);
    expect(resilient.agentOrder).toEqual(["agent:a-1"]);
    expect(resilient.dismissedAgents).toEqual({ "agent:a-2": 42 });
    expect(resilient.issuesCollapsed).toBe(false);
    expect(resilient.inboxWorkingCollapsed).toBe(false);
    expect(resilient.inboxWorkingOthersCollapsed).toBe(false);
    expect(resilient.inboxNotificationsCompact).toBe(false);
    expect(resilient.inboxWorkingCompact).toBe(true);
    expect(resilient.inboxWorkingScope).toBe("mine");
    expect(resilient.inboxWorkingShowInSidebar).toBe(true);
    expect(resilient.showDocs).toBe(true);
    expect(resilient.showAutomation).toBe(true);
    expect(resilient.hiddenSections).toEqual(["agents"]);
    // Always normalizes to contain all 4 valid sections with no duplicates
    expect(resilient.sectionOrder).toEqual(["issues", "pinned", "agents", "projects"]);
  });

  it("leaves the agents section out while it is off, and keeps its saved slot when the rest is reordered", () => {
    expect(availableV1Sections(DEFAULT_V1_SECTION_ORDER)).toEqual(["pinned", "projects", "issues"]);

    const saved = computeReorderSections(DEFAULT_V1_SIDEBAR_PREFS, [
      "projects",
      "agents",
      "pinned",
      "issues",
    ]);
    const reordered = computeReorderSections(saved, ["issues", "projects", "pinned"]);
    expect(reordered.sectionOrder).toEqual(["issues", "agents", "projects", "pinned"]);
  });

  it("toggles top items, hides/reorders sections, and resets only layout without erasing curated items", () => {
    let prefs = DEFAULT_V1_SIDEBAR_PREFS;
    prefs = computeAddAgent(prefs, "agent:a-1");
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
    expect(prefs.addedAgentKeys).toEqual(["agent:a-1"]);
    expect(prefs.addedProjectIds).toEqual(["p-1"]);
  });

  it("updates add/remove/reorder for agents and projects deterministically", () => {
    let prefs = DEFAULT_V1_SIDEBAR_PREFS;
    prefs = computeAddAgent(prefs, "agent:a-1");
    prefs = computeAddAgent(prefs, "squad:s-1");
    expect(prefs.addedAgentKeys).toEqual(["agent:a-1", "squad:s-1"]);
    expect(prefs.agentOrder).toEqual(["agent:a-1", "squad:s-1"]);

    prefs = computeReorderAgents(prefs, ["squad:s-1", "agent:a-1"]);
    expect(prefs.agentOrder).toEqual(["squad:s-1", "agent:a-1"]);

    prefs = computeRemoveAgent(prefs, "agent:a-1", 1000);
    expect(prefs.addedAgentKeys).toEqual(["squad:s-1"]);
    expect(prefs.agentOrder).toEqual(["squad:s-1"]);
    expect(prefs.dismissedAgents["agent:a-1"]).toBe(1000);

    // Re-adding clears dismissedAgents entry
    prefs = computeAddAgent(prefs, "agent:a-1");
    expect(prefs.dismissedAgents["agent:a-1"]).toBeUndefined();
    expect(prefs.addedAgentKeys).toEqual(["squad:s-1", "agent:a-1"]);
    expect(prefs.agentOrder).toEqual(["squad:s-1", "agent:a-1"]);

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

import { create } from "zustand";
import { parseWithFallback } from "../api/schema";
import { V1SidebarPrefsDocSchema, type V1SidebarPrefsDoc } from "../api/schemas";
import type { IssueViewPreferenceDoc } from "../issue-views/preferences";
import type { Agent, ChatSession, Project, Squad } from "../types";
import type { AgentPresenceDetail } from "../agents";
import type { WorkspacePaths } from "../paths";

/** Max unpinned recent-chat entries shown in the dynamic Agents section. */
export const V1_DYNAMIC_AGENT_LIMIT = 8;

export type V1AgentEntryKey = `agent:${string}` | `squad:${string}`;
export type V1SidebarSectionKey = "pinned" | "agents" | "projects" | "issues";
export type V1TopGlobalItemKey = "docs" | "automation";
export type V1InboxWorkingScope = "mine" | "workspace";

export function isV1InboxWorkingScope(value: unknown): value is V1InboxWorkingScope {
  return value === "mine" || value === "workspace";
}

export const DEFAULT_V1_SECTION_ORDER: readonly V1SidebarSectionKey[] = [
  "pinned",
  "agents",
  "projects",
  "issues",
];

export function isV1SidebarSectionKey(value: string): value is V1SidebarSectionKey {
  return value === "pinned" || value === "agents" || value === "projects" || value === "issues";
}

export function agentEntryKey(id: string): `agent:${string}` {
  return `agent:${id}`;
}

export function squadEntryKey(id: string): `squad:${string}` {
  return `squad:${id}`;
}

export function isV1AgentEntryKey(value: string): value is V1AgentEntryKey {
  return value.startsWith("agent:") || value.startsWith("squad:");
}

export type V1SidebarAgentEntry =
  | {
      kind: "squad";
      key: `squad:${string}`;
      squad: Squad;
      active: boolean;
      pinned: boolean;
      running: boolean;
      recentAt: number;
    }
  | {
      kind: "agent";
      key: `agent:${string}`;
      agent: Agent;
      presence: AgentPresenceDetail | undefined;
      active: boolean;
      pinned: boolean;
      running: boolean;
      stuck: boolean;
      recentAt: number;
    };

export interface V1SidebarProjectEntry {
  project: Project;
  active: boolean;
}

export interface V1WorkspaceSidebarPrefs {
  /** Explicitly pinned agents/squads locked at the top of the dynamic Agents list. */
  pinnedAgentKeys: V1AgentEntryKey[];
  /**
   * Dynamic Agents/Squads removed from the recent list, keyed to the epoch ms
   * when removed. They stay hidden until a newer chat message arrives after
   * that timestamp (or the user re-pins them).
   */
  dismissedAgents: Record<string, number>;
  /** Projects explicitly added to the static Projects list via the directory or menu. */
  addedProjectIds: string[];
  /** Created/led projects explicitly removed from the static Projects list. */
  removedProjectIds: string[];
  /** Manual drag order locking the static Projects list. */
  projectOrder: string[];
  agentsCollapsed: boolean;
  projectsCollapsed: boolean;
  issuesCollapsed: boolean;
  /** Whether the Multica 1.0 Inbox Working shelf is manually collapsed. */
  inboxWorkingCollapsed: boolean;
  /** Whether the Multica 1.0 Inbox Working shelf renders single-line compact rows (default true). */
  inboxWorkingCompact: boolean;
  /** Scope of active issues shown in the Multica 1.0 Inbox Working shelf ("mine" | "workspace"). */
  inboxWorkingScope: V1InboxWorkingScope;
  /** Whether the top-level Docs utility link is shown beneath Inbox. */
  showDocs: boolean;
  /** Whether the top-level Automation utility link is shown beneath Inbox. */
  showAutomation: boolean;
  /** Sections explicitly hidden from the sidebar via Customize Sidebar or context menu. */
  hiddenSections: V1SidebarSectionKey[];
  /** Display order of the four configurable sidebar sections. */
  sectionOrder: V1SidebarSectionKey[];
}

export const DEFAULT_V1_SIDEBAR_PREFS: V1WorkspaceSidebarPrefs = {
  pinnedAgentKeys: [],
  dismissedAgents: {},
  addedProjectIds: [],
  removedProjectIds: [],
  projectOrder: [],
  agentsCollapsed: false,
  projectsCollapsed: false,
  issuesCollapsed: false,
  inboxWorkingCollapsed: false,
  inboxWorkingCompact: true,
  inboxWorkingScope: "mine",
  showDocs: true,
  showAutomation: true,
  hiddenSections: [],
  sectionOrder: [...DEFAULT_V1_SECTION_ORDER],
};

const EMPTY_DOC: V1SidebarPrefsDoc = {
  pinnedAgentKeys: [],
  dismissedAgents: {},
  addedProjectIds: [],
  removedProjectIds: [],
  projectOrder: [],
  hiddenSections: undefined,
  sectionOrder: undefined,
};

function dedupeStrings<T extends string>(items: readonly T[]): T[] {
  const seen = new Set<T>();
  const out: T[] = [];
  for (const item of items) {
    if (!seen.has(item)) {
      seen.add(item);
      out.push(item);
    }
  }
  return out;
}

function normalizeSectionOrder(raw: readonly string[] | undefined): V1SidebarSectionKey[] {
  const out: V1SidebarSectionKey[] = [];
  const seen = new Set<V1SidebarSectionKey>();
  for (const key of raw ?? []) {
    if (isV1SidebarSectionKey(key) && !seen.has(key)) {
      seen.add(key);
      out.push(key);
    }
  }
  for (const key of DEFAULT_V1_SECTION_ORDER) {
    if (!seen.has(key)) {
      seen.add(key);
      out.push(key);
    }
  }
  return out;
}

export function isV1SidebarLayoutDefault(
  prefs: Pick<
    V1WorkspaceSidebarPrefs,
    "showDocs" | "showAutomation" | "hiddenSections" | "sectionOrder"
  >,
): boolean {
  if (!prefs.showDocs || !prefs.showAutomation) return false;
  if (prefs.hiddenSections.length > 0) return false;
  if (prefs.sectionOrder.length !== DEFAULT_V1_SECTION_ORDER.length) return false;
  return DEFAULT_V1_SECTION_ORDER.every((key, index) => prefs.sectionOrder[index] === key);
}

export function normalizeV1SidebarPrefs(
  raw:
    | (Partial<V1WorkspaceSidebarPrefs> & {
        workbenchCollapsed?: boolean;
      })
    | undefined,
): V1WorkspaceSidebarPrefs {
  if (!raw) return DEFAULT_V1_SIDEBAR_PREFS;
  const pinnedAgentKeys = dedupeStrings(
    (raw.pinnedAgentKeys ?? []).filter(isV1AgentEntryKey),
  );
  const dismissedAgents: Record<string, number> = {};
  if (raw.dismissedAgents && typeof raw.dismissedAgents === "object") {
    for (const [k, v] of Object.entries(raw.dismissedAgents)) {
      if (isV1AgentEntryKey(k) && typeof v === "number" && Number.isFinite(v)) {
        dismissedAgents[k] = v;
      }
    }
  }
  return {
    pinnedAgentKeys,
    dismissedAgents,
    addedProjectIds: dedupeStrings(raw.addedProjectIds ?? []),
    removedProjectIds: dedupeStrings(raw.removedProjectIds ?? []),
    projectOrder: dedupeStrings(raw.projectOrder ?? []),
    agentsCollapsed: raw.agentsCollapsed ?? false,
    projectsCollapsed: raw.projectsCollapsed ?? false,
    issuesCollapsed: raw.issuesCollapsed ?? false,
    inboxWorkingCollapsed: raw.inboxWorkingCollapsed ?? false,
    inboxWorkingCompact: raw.inboxWorkingCompact ?? true,
    inboxWorkingScope: isV1InboxWorkingScope(raw.inboxWorkingScope) ? raw.inboxWorkingScope : "mine",
    showDocs: raw.showDocs ?? true,
    showAutomation: raw.showAutomation ?? true,
    hiddenSections: dedupeStrings((raw.hiddenSections ?? []).filter(isV1SidebarSectionKey)),
    sectionOrder: normalizeSectionOrder(raw.sectionOrder),
  };
}

export function v1SidebarPrefsFromDoc(doc: Record<string, unknown>): V1WorkspaceSidebarPrefs {
  const parsed = parseWithFallback(doc, V1SidebarPrefsDocSchema, EMPTY_DOC, {
    endpoint: "issue-view-preferences:v1_sidebar",
  });
  return normalizeV1SidebarPrefs({
    pinnedAgentKeys: parsed.pinnedAgentKeys.filter(isV1AgentEntryKey),
    dismissedAgents: parsed.dismissedAgents,
    addedProjectIds: parsed.addedProjectIds,
    removedProjectIds: parsed.removedProjectIds,
    projectOrder: parsed.projectOrder,
    agentsCollapsed: parsed.agentsCollapsed,
    projectsCollapsed: parsed.projectsCollapsed,
    issuesCollapsed: parsed.issuesCollapsed,
    inboxWorkingCollapsed: parsed.inboxWorkingCollapsed,
    inboxWorkingCompact: parsed.inboxWorkingCompact,
    inboxWorkingScope: parsed.inboxWorkingScope,
    showDocs: parsed.showDocs,
    showAutomation: parsed.showAutomation,
    hiddenSections: parsed.hiddenSections?.filter(isV1SidebarSectionKey),
    sectionOrder: parsed.sectionOrder?.filter(isV1SidebarSectionKey),
  });
}

export function v1SidebarPrefsToDoc(prefs: V1WorkspaceSidebarPrefs): IssueViewPreferenceDoc {
  return {
    pinnedAgentKeys: prefs.pinnedAgentKeys,
    dismissedAgents: prefs.dismissedAgents,
    addedProjectIds: prefs.addedProjectIds,
    removedProjectIds: prefs.removedProjectIds,
    projectOrder: prefs.projectOrder,
    agentsCollapsed: prefs.agentsCollapsed,
    projectsCollapsed: prefs.projectsCollapsed,
    issuesCollapsed: prefs.issuesCollapsed,
    inboxWorkingCollapsed: prefs.inboxWorkingCollapsed,
    inboxWorkingCompact: prefs.inboxWorkingCompact,
    inboxWorkingScope: prefs.inboxWorkingScope,
    showDocs: prefs.showDocs,
    showAutomation: prefs.showAutomation,
    hiddenSections: prefs.hiddenSections,
    sectionOrder: prefs.sectionOrder,
  };
}

export function computePinAgent(
  prev: V1WorkspaceSidebarPrefs,
  key: V1AgentEntryKey,
  pinned: boolean,
): V1WorkspaceSidebarPrefs {
  if (pinned) {
    const nextDismissed = { ...prev.dismissedAgents };
    delete nextDismissed[key];
    return {
      ...prev,
      pinnedAgentKeys: prev.pinnedAgentKeys.includes(key)
        ? prev.pinnedAgentKeys
        : [key, ...prev.pinnedAgentKeys],
      dismissedAgents: nextDismissed,
    };
  }
  return {
    ...prev,
    pinnedAgentKeys: prev.pinnedAgentKeys.filter((k) => k !== key),
  };
}

export function computeReorderPinnedAgents(
  prev: V1WorkspaceSidebarPrefs,
  orderedKeys: readonly V1AgentEntryKey[],
): V1WorkspaceSidebarPrefs {
  const seen = new Set<V1AgentEntryKey>();
  const next: V1AgentEntryKey[] = [];
  for (const key of orderedKeys) {
    if (!seen.has(key)) {
      seen.add(key);
      next.push(key);
    }
  }
  for (const key of prev.pinnedAgentKeys) {
    if (!seen.has(key)) {
      seen.add(key);
      next.push(key);
    }
  }
  return { ...prev, pinnedAgentKeys: next };
}

export function computeDismissAgent(
  prev: V1WorkspaceSidebarPrefs,
  key: V1AgentEntryKey,
  dismissedAt: number,
): V1WorkspaceSidebarPrefs {
  return {
    ...prev,
    pinnedAgentKeys: prev.pinnedAgentKeys.filter((k) => k !== key),
    dismissedAgents: {
      ...prev.dismissedAgents,
      [key]: dismissedAt,
    },
  };
}

export function computeAddProject(
  prev: V1WorkspaceSidebarPrefs,
  projectId: string,
): V1WorkspaceSidebarPrefs {
  return {
    ...prev,
    addedProjectIds: prev.addedProjectIds.includes(projectId)
      ? prev.addedProjectIds
      : [...prev.addedProjectIds, projectId],
    removedProjectIds: prev.removedProjectIds.filter((id) => id !== projectId),
    projectOrder: prev.projectOrder.includes(projectId)
      ? prev.projectOrder
      : [...prev.projectOrder, projectId],
  };
}

export function computeRemoveProject(
  prev: V1WorkspaceSidebarPrefs,
  projectId: string,
): V1WorkspaceSidebarPrefs {
  return {
    ...prev,
    addedProjectIds: prev.addedProjectIds.filter((id) => id !== projectId),
    removedProjectIds: prev.removedProjectIds.includes(projectId)
      ? prev.removedProjectIds
      : [...prev.removedProjectIds, projectId],
    projectOrder: prev.projectOrder.filter((id) => id !== projectId),
  };
}

export function computeReorderProjects(
  prev: V1WorkspaceSidebarPrefs,
  orderedIds: readonly string[],
): V1WorkspaceSidebarPrefs {
  const seen = new Set<string>();
  const next: string[] = [];
  for (const id of orderedIds) {
    if (!seen.has(id)) {
      seen.add(id);
      next.push(id);
    }
  }
  for (const id of prev.projectOrder) {
    if (!seen.has(id)) {
      seen.add(id);
      next.push(id);
    }
  }
  return { ...prev, projectOrder: next };
}

export function computeSectionCollapsed(
  prev: V1WorkspaceSidebarPrefs,
  section: "agents" | "projects" | "issues",
  collapsed: boolean,
): V1WorkspaceSidebarPrefs {
  if (section === "agents") return { ...prev, agentsCollapsed: collapsed };
  if (section === "projects") return { ...prev, projectsCollapsed: collapsed };
  return { ...prev, issuesCollapsed: collapsed };
}

export function computeSetInboxWorkingCollapsed(
  prev: V1WorkspaceSidebarPrefs,
  collapsed: boolean,
): V1WorkspaceSidebarPrefs {
  return { ...prev, inboxWorkingCollapsed: collapsed };
}

export function computeSetInboxWorkingCompact(
  prev: V1WorkspaceSidebarPrefs,
  compact: boolean,
): V1WorkspaceSidebarPrefs {
  return { ...prev, inboxWorkingCompact: compact };
}

export function computeSetInboxWorkingScope(
  prev: V1WorkspaceSidebarPrefs,
  scope: V1InboxWorkingScope,
): V1WorkspaceSidebarPrefs {
  return { ...prev, inboxWorkingScope: scope };
}

export function computeSetTopItemVisible(
  prev: V1WorkspaceSidebarPrefs,
  item: V1TopGlobalItemKey,
  visible: boolean,
): V1WorkspaceSidebarPrefs {
  if (item === "docs") return { ...prev, showDocs: visible };
  return { ...prev, showAutomation: visible };
}

export function computeSetSectionVisible(
  prev: V1WorkspaceSidebarPrefs,
  section: V1SidebarSectionKey,
  visible: boolean,
): V1WorkspaceSidebarPrefs {
  if (visible) {
    return {
      ...prev,
      hiddenSections: prev.hiddenSections.filter((key) => key !== section),
    };
  }
  return {
    ...prev,
    hiddenSections: prev.hiddenSections.includes(section)
      ? prev.hiddenSections
      : [...prev.hiddenSections, section],
  };
}

export function computeReorderSections(
  prev: V1WorkspaceSidebarPrefs,
  orderedSections: readonly V1SidebarSectionKey[],
): V1WorkspaceSidebarPrefs {
  return {
    ...prev,
    sectionOrder: normalizeSectionOrder(orderedSections),
  };
}

export function computeResetSidebarLayout(
  prev: V1WorkspaceSidebarPrefs,
): V1WorkspaceSidebarPrefs {
  return {
    ...prev,
    showDocs: true,
    showAutomation: true,
    hiddenSections: [],
    sectionOrder: [...DEFAULT_V1_SECTION_ORDER],
  };
}

interface V1SidebarState {
  /** Session-only return target for "Back to workspace" from Settings. */
  lastWorkspacePath: Record<string, string>;
  rememberWorkspacePath: (wsId: string, path: string) => void;
}

export const useV1SidebarStore = create<V1SidebarState>()((set) => ({
  lastWorkspacePath: {},
  rememberWorkspacePath: (wsId, path) =>
    set((state) => {
      if (state.lastWorkspacePath[wsId] === path) return state;
      return {
        lastWorkspacePath: {
          ...state.lastWorkspacePath,
          [wsId]: path,
        },
      };
    }),
}));

function pathWithin(pathname: string, href: string): boolean {
  return pathname === href || pathname.startsWith(href + "/");
}

/**
 * Routes owned by the in-place Settings sidebar under Multica 1.0 (3A):
 * Settings itself plus consolidated infrastructure/admin pages (Runtimes,
 * Skills, Connected Apps, Usage/Analytics).
 */
export function isV1SettingsPath(
  pathname: string,
  paths: Pick<WorkspacePaths, "settings" | "runtimes" | "skills" | "apps" | "usage">,
): boolean {
  return (
    pathWithin(pathname, paths.settings()) ||
    pathWithin(pathname, paths.runtimes()) ||
    pathWithin(pathname, paths.skills()) ||
    pathWithin(pathname, paths.apps()) ||
    pathWithin(pathname, paths.usage())
  );
}

/**
 * Routes grouped under the Issues section in Multica 1.0:
 * All issues, My issues, and Saved views.
 */
export function isV1IssuesPath(
  pathname: string,
  paths: Pick<WorkspacePaths, "issues" | "myIssues" | "views">,
): boolean {
  return (
    pathWithin(pathname, paths.issues()) ||
    pathWithin(pathname, paths.myIssues()) ||
    pathWithin(pathname, paths.views())
  );
}

function parseTimestamp(value: string | null | undefined): number {
  if (!value) return 0;
  const ms = Date.parse(value);
  return Number.isFinite(ms) ? ms : 0;
}

/**
 * Real last-message timestamp for a 1:1 DM session. Returns 0 for archived
 * sessions, canonical project-main sessions, and empty sessions with no
 * messages so empty drafts and session renames never spoof chat activity.
 */
export function getV1SessionMessageTimestamp(session: ChatSession): number {
  if (session.status === "archived" || session.is_project_main) return 0;
  return parseTimestamp(session.last_message?.created_at);
}

/**
 * Picks the 1:1 DM session for an agent with the most recent real message,
 * matching the exact timestamp used to include and order dynamic Agents rows.
 */
export function resolveLatestV1ChatSession(
  sessions: readonly ChatSession[],
  agentId: string,
): ChatSession | null {
  let latest: ChatSession | null = null;
  let latestTs = 0;
  for (const session of sessions) {
    if (session.agent_id !== agentId) continue;
    const ts = getV1SessionMessageTimestamp(session);
    if (ts > latestTs) {
      latest = session;
      latestTs = ts;
    }
  }
  return latest;
}

/**
 * Resolves the dynamic recent-chats Agents list (with Squads merged in):
 * - Pinned entries (agents or squads) sit locked at the top in pinned order.
 * - Unpinned Agents appear ONLY if the user has exchanged a real message in a
 *   1:1 chat with them (excluding archived, empty, and project-main sessions)
 *   after any manual dismissal, sorted strictly by latest real message time
 *   (capped at V1_DYNAMIC_AGENT_LIMIT).
 * - Unpinned Squads do not currently carry 1:1 chat message history, so they
 *   stay discoverable in All agents and appear in the sidebar only when
 *   explicitly pinned (or while actively viewed).
 * - While viewing an agent/squad outside the list, keep it visible as the active
 *   row so navigation highlight never disappears.
 */
export function resolveV1SidebarAgents(input: {
  agents: readonly Agent[];
  squads: readonly Squad[];
  sessions: readonly ChatSession[];
  byAgent: ReadonlyMap<string, AgentPresenceDetail>;
  activeKey: V1AgentEntryKey | null;
  userId?: string | null;
  prefs: V1WorkspaceSidebarPrefs;
}): {
  visible: V1SidebarAgentEntry[];
  totalCount: number;
} {
  const { agents, squads, sessions, byAgent, activeKey, prefs } = input;
  const normalized = normalizeV1SidebarPrefs(prefs);
  const pinnedOrder = new Map<V1AgentEntryKey, number>();
  normalized.pinnedAgentKeys.forEach((key, index) => pinnedOrder.set(key, index));

  // Track latest real 1:1 DM message timestamp per agent (never updated_at/created_at).
  const latestChatByAgent = new Map<string, number>();
  for (const session of sessions) {
    const ts = getV1SessionMessageTimestamp(session);
    if (ts <= 0) continue;
    const prev = latestChatByAgent.get(session.agent_id) ?? 0;
    if (ts > prev) latestChatByAgent.set(session.agent_id, ts);
  }

  const liveAgents = agents.filter((a) => !a.archived_at);
  const liveSquads = squads.filter((s) => !s.archived_at);
  const totalCount = liveAgents.length + liveSquads.length;

  const byKey = new Map<V1AgentEntryKey, V1SidebarAgentEntry>();
  const pinnedEntries: V1SidebarAgentEntry[] = [];
  const dynamicEntries: V1SidebarAgentEntry[] = [];

  for (const squad of liveSquads) {
    const key = squadEntryKey(squad.id);
    const pinned = pinnedOrder.has(key);
    const leaderPresence = squad.leader_id ? byAgent.get(squad.leader_id) : undefined;
    const entry: V1SidebarAgentEntry = {
      kind: "squad",
      key,
      squad,
      active: key === activeKey,
      pinned,
      running: leaderPresence?.workload === "working",
      recentAt: 0,
    };
    byKey.set(key, entry);
    if (pinned) {
      pinnedEntries.push(entry);
    }
  }

  for (const agent of liveAgents) {
    const key = agentEntryKey(agent.id);
    const pinned = pinnedOrder.has(key);
    const presence = byAgent.get(agent.id);
    const lastChatAt = latestChatByAgent.get(agent.id) ?? 0;
    const dismissedAt = normalized.dismissedAgents[key] ?? 0;
    const entry: V1SidebarAgentEntry = {
      kind: "agent",
      key,
      agent,
      presence,
      active: key === activeKey,
      pinned,
      running: presence?.workload === "working",
      stuck: Boolean(presence && presence.availability !== "online" && presence.queuedCount > 0),
      recentAt: lastChatAt,
    };
    byKey.set(key, entry);
    if (pinned) {
      pinnedEntries.push(entry);
    } else if (lastChatAt > 0 && lastChatAt > dismissedAt) {
      dynamicEntries.push(entry);
    }
  }

  pinnedEntries.sort((a, b) => (pinnedOrder.get(a.key) ?? 0) - (pinnedOrder.get(b.key) ?? 0));

  dynamicEntries.sort((a, b) => {
    if (a.recentAt !== b.recentAt) return b.recentAt - a.recentAt;
    const aName = a.kind === "squad" ? a.squad.name : a.agent.name;
    const bName = b.kind === "squad" ? b.squad.name : b.agent.name;
    return aName.localeCompare(bName);
  });

  const visible = [...pinnedEntries, ...dynamicEntries.slice(0, V1_DYNAMIC_AGENT_LIMIT)];

  if (activeKey && !visible.some((entry) => entry.key === activeKey)) {
    const activeEntry = byKey.get(activeKey);
    if (activeEntry) visible.push(activeEntry);
  }

  return { visible, totalCount };
}

/**
 * Closed project lifecycle statuses excluded from the sidebar by default,
 * matching `DEFAULT_SIDEBAR_PROJECT_SETTINGS` (`planned`, `in_progress`, `paused`)
 * and `ProjectsPage`'s `CLOSED_STATUSES`.
 */
const V1_CLOSED_PROJECT_STATUSES: ReadonlySet<string> = new Set(["completed", "cancelled"]);

/**
 * Whether a single live project belongs in the user's static Projects list.
 * Shared by both V1Sidebar and the All Projects directory toggle so both
 * surfaces always agree on membership.
 */
export function isV1ProjectInSidebar(
  project: Pick<Project, "id" | "creator_id" | "lead_type" | "lead_id" | "archived_at"> & {
    status?: Project["status"] | null;
  },
  prefs: V1WorkspaceSidebarPrefs,
  userId?: string | null,
  guest = false,
): boolean {
  if (project.archived_at) return false;
  // Guests have no All Projects directory to re-add removed projects, so every
  // live shared project stays listed in their sidebar regardless of prefs.
  if (guest) return true;
  const normalized = normalizeV1SidebarPrefs(prefs);
  if (normalized.addedProjectIds.includes(project.id)) return true;
  if (normalized.removedProjectIds.includes(project.id)) return false;
  if (project.status && V1_CLOSED_PROJECT_STATUSES.has(project.status)) return false;
  if (!userId) return false;
  return (
    project.creator_id === userId ||
    (project.lead_type === "member" && project.lead_id === userId)
  );
}

/**
 * Resolves the static, manually maintained Projects list:
 * - Includes projects the user explicitly added, plus projects they created or
 *   lead (unless explicitly removed).
 * - Order is locked by `projectOrder` (drag-and-drop); newly eligible projects
 *   append in stable creation/title order and NEVER jump around on updates.
 */
export function resolveV1SidebarProjects(input: {
  projects: readonly Project[];
  activeProjectId: string | null;
  userId?: string | null;
  guest?: boolean;
  prefs: V1WorkspaceSidebarPrefs;
}): {
  visible: V1SidebarProjectEntry[];
  totalCount: number;
} {
  const { projects, activeProjectId, userId, guest = false, prefs } = input;
  const normalized = normalizeV1SidebarPrefs(prefs);
  const customOrder = new Map<string, number>();
  normalized.projectOrder.forEach((id, index) => customOrder.set(id, index));

  const live = projects.filter((p) => !p.archived_at);
  const totalCount = live.length;

  const eligible = live.filter((project) =>
    isV1ProjectInSidebar(project, normalized, userId, guest),
  );

  const ordered = eligible
    .filter((p) => customOrder.has(p.id))
    .sort((a, b) => (customOrder.get(a.id) ?? 0) - (customOrder.get(b.id) ?? 0));

  const unordered = eligible
    .filter((p) => !customOrder.has(p.id))
    .sort((a, b) => {
      const diff = parseTimestamp(a.created_at) - parseTimestamp(b.created_at);
      if (diff !== 0) return diff;
      return a.title.localeCompare(b.title);
    });

  return {
    visible: [...ordered, ...unordered].map((project) => ({
      project,
      active: project.id === activeProjectId,
    })),
    totalCount,
  };
}

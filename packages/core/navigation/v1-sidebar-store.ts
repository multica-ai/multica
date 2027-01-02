import { create } from "zustand";
import { parseWithFallback } from "../api/schema";
import { V1SidebarPrefsDocSchema, type V1SidebarPrefsDoc } from "../api/schemas";
import type { IssueViewPreferenceDoc } from "../issue-views/preferences";
import type { Agent, ChatSession, Project, Squad } from "../types";
import type { AgentPresenceDetail } from "../agents";
import type { WorkspacePaths } from "../paths";
import { reorderVisibleIds } from "./reorder-visible-ids";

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

/**
 * Whether agents and squads get their own sidebar section, together with
 * everything that curates it: stars, "Add to sidebar", and adding an agent when
 * a chat starts. Off while chats are found by title under Chat and people browse
 * agents and squads in their directory (MUL-12133). Saved preferences are left
 * as they are, so turning this back on restores each person's list.
 */
export const V1_SIDEBAR_AGENTS_ENABLED: boolean = false;

/** The sections the sidebar offers, in the person's saved order. */
export function availableV1Sections(
  sectionOrder: readonly V1SidebarSectionKey[],
): V1SidebarSectionKey[] {
  return sectionOrder.filter((key) => key !== "agents" || V1_SIDEBAR_AGENTS_ENABLED);
}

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
      running: boolean;
      recentAt: number;
    }
  | {
      kind: "agent";
      key: `agent:${string}`;
      agent: Agent;
      presence: AgentPresenceDetail | undefined;
      active: boolean;
      running: boolean;
      stuck: boolean;
      recentAt: number;
    };

export interface V1SidebarProjectEntry {
  project: Project;
  active: boolean;
}

export interface V1WorkspaceSidebarPrefs {
  /** Agents/squads explicitly added to the sidebar via directory star or menus. */
  addedAgentKeys: V1AgentEntryKey[];
  /**
   * Agents/squads explicitly removed from the sidebar, keyed to epoch ms when
   * removed. An agent stays hidden until manually re-added or a strictly newer
   * real 1:1 DM message arrives after that timestamp; squads stay hidden until
   * manually re-added.
   */
  dismissedAgents: Record<string, number>;
  /** Manual drag order locking the static Agents/Squads list. */
  agentOrder: V1AgentEntryKey[];
  /** Projects explicitly added to the static Projects list via the directory or menu. */
  addedProjectIds: string[];
  /** Created/led projects explicitly removed from the static Projects list. */
  removedProjectIds: string[];
  /** Manual drag order locking the static Projects list. */
  projectOrder: string[];
  projectsInitialized?: boolean;
  agentsCollapsed: boolean;
  projectsCollapsed: boolean;
  issuesCollapsed: boolean;
  /** Whether the Multica 1.0 Inbox Working shelf is manually collapsed. */
  inboxWorkingCollapsed: boolean;
  /** Whether the "Workspace others" subgroup inside the Working shelf is manually collapsed. */
  inboxWorkingOthersCollapsed: boolean;
  /** Needs me and Updates share a density, independent of Working. */
  inboxNotificationsCompact: boolean;
  /** Whether the Multica 1.0 Inbox Working shelf renders single-line compact rows (default true). */
  inboxWorkingCompact: boolean;
  /** Scope of active issues shown in the Multica 1.0 Inbox Working shelf ("mine" | "workspace"). */
  inboxWorkingScope: V1InboxWorkingScope;
  /** Whether the sidebar Inbox row displays the secondary Working count badge (default true). */
  inboxWorkingShowInSidebar: boolean;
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
  addedAgentKeys: [],
  dismissedAgents: {},
  agentOrder: [],
  addedProjectIds: [],
  removedProjectIds: [],
  projectOrder: [],
  agentsCollapsed: false,
  projectsCollapsed: false,
  issuesCollapsed: false,
  inboxWorkingCollapsed: false,
  inboxWorkingOthersCollapsed: false,
  inboxNotificationsCompact: false,
  inboxWorkingCompact: true,
  inboxWorkingScope: "mine",
  inboxWorkingShowInSidebar: true,
  showDocs: true,
  showAutomation: true,
  hiddenSections: [],
  sectionOrder: [...DEFAULT_V1_SECTION_ORDER],
};

const EMPTY_DOC: V1SidebarPrefsDoc = {
  pinnedAgentKeys: [],
  addedAgentKeys: undefined,
  agentOrder: undefined,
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
        pinnedAgentKeys?: readonly string[];
      })
    | undefined,
): V1WorkspaceSidebarPrefs {
  if (!raw) return DEFAULT_V1_SIDEBAR_PREFS;
  const legacyPinned = dedupeStrings(
    (raw.pinnedAgentKeys ?? []).filter(isV1AgentEntryKey),
  );
  const addedAgentKeys =
    raw.addedAgentKeys !== undefined
      ? dedupeStrings(raw.addedAgentKeys.filter(isV1AgentEntryKey))
      : legacyPinned;
  const agentOrder =
    raw.agentOrder !== undefined
      ? dedupeStrings(raw.agentOrder.filter(isV1AgentEntryKey))
      : legacyPinned;
  const dismissedAgents: Record<string, number> = {};
  if (raw.dismissedAgents && typeof raw.dismissedAgents === "object") {
    for (const [k, v] of Object.entries(raw.dismissedAgents)) {
      if (isV1AgentEntryKey(k) && typeof v === "number" && Number.isFinite(v)) {
        dismissedAgents[k] = v;
      }
    }
  }
  return {
    addedAgentKeys,
    dismissedAgents,
    agentOrder,
    addedProjectIds: dedupeStrings(raw.addedProjectIds ?? []),
    removedProjectIds: dedupeStrings(raw.removedProjectIds ?? []),
    projectOrder: dedupeStrings(raw.projectOrder ?? []),
    agentsCollapsed: raw.agentsCollapsed ?? false,
    projectsCollapsed: raw.projectsCollapsed ?? false,
    issuesCollapsed: raw.issuesCollapsed ?? false,
    inboxWorkingCollapsed: raw.inboxWorkingCollapsed ?? false,
    inboxWorkingOthersCollapsed: raw.inboxWorkingOthersCollapsed ?? false,
    inboxNotificationsCompact: raw.inboxNotificationsCompact ?? false,
    inboxWorkingCompact: raw.inboxWorkingCompact ?? true,
    inboxWorkingScope: isV1InboxWorkingScope(raw.inboxWorkingScope) ? raw.inboxWorkingScope : "mine",
    inboxWorkingShowInSidebar: raw.inboxWorkingShowInSidebar ?? true,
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
    pinnedAgentKeys: parsed.pinnedAgentKeys,
    addedAgentKeys: parsed.addedAgentKeys?.filter(isV1AgentEntryKey),
    agentOrder: parsed.agentOrder?.filter(isV1AgentEntryKey),
    dismissedAgents: parsed.dismissedAgents,
    addedProjectIds: parsed.addedProjectIds,
    removedProjectIds: parsed.removedProjectIds,
    projectOrder: parsed.projectOrder,
    agentsCollapsed: parsed.agentsCollapsed,
    projectsCollapsed: parsed.projectsCollapsed,
    issuesCollapsed: parsed.issuesCollapsed,
    inboxWorkingCollapsed: parsed.inboxWorkingCollapsed,
    inboxWorkingOthersCollapsed: parsed.inboxWorkingOthersCollapsed,
    inboxNotificationsCompact: parsed.inboxNotificationsCompact,
    inboxWorkingCompact: parsed.inboxWorkingCompact,
    inboxWorkingScope: parsed.inboxWorkingScope,
    inboxWorkingShowInSidebar: parsed.inboxWorkingShowInSidebar,
    showDocs: parsed.showDocs,
    showAutomation: parsed.showAutomation,
    hiddenSections: parsed.hiddenSections?.filter(isV1SidebarSectionKey),
    sectionOrder: parsed.sectionOrder?.filter(isV1SidebarSectionKey),
  });
}

export function v1SidebarPrefsToDoc(prefs: V1WorkspaceSidebarPrefs): IssueViewPreferenceDoc {
  // Mirror curated membership and order into legacy `pinnedAgentKeys` so an
  // older Web/Desktop client that strips `addedAgentKeys`/`agentOrder` on
  // writeback never erases starred agents/squads or their order.
  const legacyPinned = dedupeStrings([...prefs.agentOrder, ...prefs.addedAgentKeys]);
  return {
    pinnedAgentKeys: legacyPinned,
    addedAgentKeys: prefs.addedAgentKeys,
    agentOrder: prefs.agentOrder,
    dismissedAgents: prefs.dismissedAgents,
    addedProjectIds: prefs.addedProjectIds,
    removedProjectIds: prefs.removedProjectIds,
    projectOrder: prefs.projectOrder,
    agentsCollapsed: prefs.agentsCollapsed,
    projectsCollapsed: prefs.projectsCollapsed,
    issuesCollapsed: prefs.issuesCollapsed,
    inboxWorkingCollapsed: prefs.inboxWorkingCollapsed,
    inboxWorkingOthersCollapsed: prefs.inboxWorkingOthersCollapsed,
    inboxNotificationsCompact: prefs.inboxNotificationsCompact,
    inboxWorkingCompact: prefs.inboxWorkingCompact,
    inboxWorkingScope: prefs.inboxWorkingScope,
    inboxWorkingShowInSidebar: prefs.inboxWorkingShowInSidebar,
    showDocs: prefs.showDocs,
    showAutomation: prefs.showAutomation,
    hiddenSections: prefs.hiddenSections,
    sectionOrder: prefs.sectionOrder,
  };
}

export function computeAddAgent(
  prev: V1WorkspaceSidebarPrefs,
  key: V1AgentEntryKey,
  visibleKeys?: readonly V1AgentEntryKey[],
): V1WorkspaceSidebarPrefs {
  const nextDismissed = { ...prev.dismissedAgents };
  delete nextDismissed[key];
  const baseOrder = visibleKeys?.length
    ? dedupeStrings([...prev.agentOrder, ...visibleKeys])
    : prev.agentOrder;
  return {
    ...prev,
    addedAgentKeys: prev.addedAgentKeys.includes(key)
      ? prev.addedAgentKeys
      : [...prev.addedAgentKeys, key],
    dismissedAgents: nextDismissed,
    agentOrder: baseOrder.includes(key) ? baseOrder : [...baseOrder, key],
  };
}

export function computeRemoveAgent(
  prev: V1WorkspaceSidebarPrefs,
  key: V1AgentEntryKey,
  removedAt: number,
): V1WorkspaceSidebarPrefs {
  return {
    ...prev,
    addedAgentKeys: prev.addedAgentKeys.filter((k) => k !== key),
    agentOrder: prev.agentOrder.filter((k) => k !== key),
    dismissedAgents: {
      ...prev.dismissedAgents,
      [key]: removedAt,
    },
  };
}

export function computeReorderAgents(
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
  for (const key of prev.agentOrder) {
    if (!seen.has(key)) {
      seen.add(key);
      next.push(key);
    }
  }
  return { ...prev, agentOrder: next };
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
  return { ...prev, projectOrder: reorderVisibleIds(prev.projectOrder, orderedIds) };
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

export function computeSetInboxWorkingOthersCollapsed(
  prev: V1WorkspaceSidebarPrefs,
  collapsed: boolean,
): V1WorkspaceSidebarPrefs {
  return { ...prev, inboxWorkingOthersCollapsed: collapsed };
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

export function computeSetInboxWorkingShowInSidebar(
  prev: V1WorkspaceSidebarPrefs,
  showInSidebar: boolean,
): V1WorkspaceSidebarPrefs {
  return { ...prev, inboxWorkingShowInSidebar: showInSidebar };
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
  // A section the caller does not list (one the sidebar is not offering) keeps
  // its slot; the listed ones fill the others in their new order.
  const listed = new Set(orderedSections);
  const next = [...listed];
  return {
    ...prev,
    sectionOrder: normalizeSectionOrder(
      prev.sectionOrder.map((key) => (listed.has(key) ? next.shift()! : key)),
    ),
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
 * All issues, My issues, Saved views, and Workflows.
 */
export function isV1IssuesPath(
  pathname: string,
  paths: Pick<WorkspacePaths, "issues" | "myIssues" | "views" | "workflows">,
): boolean {
  return (
    pathWithin(pathname, paths.issues()) ||
    pathWithin(pathname, paths.myIssues()) ||
    pathWithin(pathname, paths.views()) ||
    pathWithin(pathname, paths.workflows())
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
 * Builds a map from agent_id to latest real 1:1 DM message timestamp (ms),
 * ignoring archived sessions, canonical project-main sessions, and empty drafts.
 */
export function getV1LatestChatByAgent(
  sessions: readonly ChatSession[],
): Map<string, number> {
  const latestChatByAgent = new Map<string, number>();
  for (const session of sessions) {
    const ts = getV1SessionMessageTimestamp(session);
    if (ts <= 0) continue;
    const prev = latestChatByAgent.get(session.agent_id) ?? 0;
    if (ts > prev) latestChatByAgent.set(session.agent_id, ts);
  }
  return latestChatByAgent;
}

/**
 * Builds a map from agent_id to the earliest real 1:1 DM session timestamp (ms),
 * used as an immutable sidebar entry timestamp for unordered colleague agents
 * so initiating a first chat with an older agent appends it after existing
 * sidebar entries and subsequent messages never reshuffle the list.
 */
export function getV1FirstChatByAgent(
  sessions: readonly ChatSession[],
): Map<string, number> {
  const firstChatByAgent = new Map<string, number>();
  for (const session of sessions) {
    const msgTs = getV1SessionMessageTimestamp(session);
    if (msgTs <= 0) continue;
    const createdTs = parseTimestamp(session.created_at);
    const entryTs = createdTs > 0 ? Math.min(createdTs, msgTs) : msgTs;
    const prev = firstChatByAgent.get(session.agent_id);
    if (prev === undefined || entryTs < prev) {
      firstChatByAgent.set(session.agent_id, entryTs);
    }
  }
  return firstChatByAgent;
}

/**
 * Whether a single live agent or squad belongs in the user's unified V1 sidebar
 * Agents list. Shared by V1Sidebar, V1CollapsedRailContent, All Agents / Squads
 * directory stars, detail pages, and chat headers so every surface agrees.
 *
 * Precedence (mirroring `isV1ProjectInSidebar`):
 * 1. Archived entries are never shown.
 * 2. Explicitly added entries (`addedAgentKeys`, including migrated legacy pins
 *    and agents added when the user sends a 1:1 DM) are always shown.
 * 3. Explicitly removed entries (`dismissedAgents[key]`) stay hidden until
 *    explicitly re-added via star/menu or a newly accepted user 1:1 DM send —
 *    incoming assistant replies on an existing session never undo removal.
 * 4. Otherwise, agents the user owns or has exchanged real 1:1 DM messages with,
 *    and squads the user created, appear by default.
 */
export function isV1AgentInSidebar(input: {
  entry:
    | { kind: "agent"; agent: Pick<Agent, "id" | "owner_id" | "archived_at"> }
    | { kind: "squad"; squad: Pick<Squad, "id" | "creator_id" | "archived_at"> };
  prefs: V1WorkspaceSidebarPrefs;
  lastChatAt?: number;
  userId?: string | null;
}): boolean {
  const { entry, prefs, lastChatAt = 0, userId } = input;
  const archived =
    entry.kind === "agent"
      ? Boolean(entry.agent.archived_at)
      : Boolean(entry.squad.archived_at);
  if (archived) return false;

  const key: V1AgentEntryKey =
    entry.kind === "agent"
      ? agentEntryKey(entry.agent.id)
      : squadEntryKey(entry.squad.id);
  const normalized = normalizeV1SidebarPrefs(prefs);

  if (normalized.addedAgentKeys.includes(key)) return true;

  if (normalized.dismissedAgents[key] !== undefined) {
    return false;
  }

  if (entry.kind === "agent") {
    if (lastChatAt > 0) return true;
    return Boolean(userId && entry.agent.owner_id === userId);
  }

  return Boolean(userId && entry.squad.creator_id === userId);
}

/**
 * Resolves the unified, manually-ordered Agents list (with Squads merged in),
 * matching `resolveV1SidebarProjects`:
 * - Binary membership via `isV1AgentInSidebar` (no separate Pin/Unpin zone and
 *   no forced active-route re-injection that blocks immediate removal).
 * - Order is locked by `agentOrder` (drag-and-drop across the whole list);
 *   newly eligible entries append in stable sidebar-entry order (creation time
 *   for owned agents/squads, earliest real 1:1 DM session time for colleague
 *   agents) and NEVER jump around when new chat messages arrive.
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
  const { agents, squads, sessions, byAgent, activeKey, userId, prefs } = input;
  const normalized = normalizeV1SidebarPrefs(prefs);
  const customOrder = new Map<V1AgentEntryKey, number>();
  normalized.agentOrder.forEach((key, index) => customOrder.set(key, index));

  const latestChatByAgent = getV1LatestChatByAgent(sessions);
  const firstChatByAgent = getV1FirstChatByAgent(sessions);
  const liveAgents = agents.filter((a) => !a.archived_at);
  const liveSquads = squads.filter((s) => !s.archived_at);
  const totalCount = liveAgents.length + liveSquads.length;

  const eligible: Array<{ entry: V1SidebarAgentEntry; joinedAt: number }> = [];

  for (const squad of liveSquads) {
    if (!isV1AgentInSidebar({ entry: { kind: "squad", squad }, prefs: normalized, userId })) {
      continue;
    }
    const key = squadEntryKey(squad.id);
    const leaderPresence = squad.leader_id ? byAgent.get(squad.leader_id) : undefined;
    eligible.push({
      entry: {
        kind: "squad",
        key,
        squad,
        active: key === activeKey,
        running: leaderPresence?.workload === "working",
        recentAt: 0,
      },
      joinedAt: parseTimestamp(squad.created_at),
    });
  }

  for (const agent of liveAgents) {
    const lastChatAt = latestChatByAgent.get(agent.id) ?? 0;
    if (
      !isV1AgentInSidebar({
        entry: { kind: "agent", agent },
        prefs: normalized,
        lastChatAt,
        userId,
      })
    ) {
      continue;
    }
    const key = agentEntryKey(agent.id);
    const presence = byAgent.get(agent.id);
    const isOwned = Boolean(userId && agent.owner_id === userId);
    const firstChatAt = firstChatByAgent.get(agent.id) ?? 0;
    const joinedAt = isOwned
      ? parseTimestamp(agent.created_at)
      : firstChatAt || parseTimestamp(agent.created_at);
    eligible.push({
      entry: {
        kind: "agent",
        key,
        agent,
        presence,
        active: key === activeKey,
        running: presence?.workload === "working",
        stuck: Boolean(presence && presence.availability !== "online" && presence.queuedCount > 0),
        recentAt: lastChatAt,
      },
      joinedAt,
    });
  }

  const ordered = eligible
    .filter(({ entry }) => customOrder.has(entry.key))
    .sort((a, b) => (customOrder.get(a.entry.key) ?? 0) - (customOrder.get(b.entry.key) ?? 0))
    .map(({ entry }) => entry);

  const unordered = eligible
    .filter(({ entry }) => !customOrder.has(entry.key))
    .sort((a, b) => {
      if (a.joinedAt !== b.joinedAt) return a.joinedAt - b.joinedAt;
      const aName = a.entry.kind === "squad" ? a.entry.squad.name : a.entry.agent.name;
      const bName = b.entry.kind === "squad" ? b.entry.squad.name : b.entry.agent.name;
      return aName.localeCompare(bName);
    })
    .map(({ entry }) => entry);

  return { visible: [...ordered, ...unordered], totalCount };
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
  project: Pick<Project, "id" | "creator_id" | "lead_type" | "lead_id" | "archived_at" | "chat_session_owner_id"> & {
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
  if (prefs.addedProjectIds.includes(project.id)) return true;
  if (prefs.removedProjectIds.includes(project.id)) return false;
  if (project.status && V1_CLOSED_PROJECT_STATUSES.has(project.status)) return false;
  if (prefs.projectsInitialized) return prefs.projectOrder.includes(project.id);
  if (!userId) return false;
  return (
    project.creator_id === userId ||
    // The server only names the viewer's own project chat.
    project.chat_session_owner_id === userId ||
    (project.lead_type === "member" && project.lead_id === userId)
  );
}

/**
 * Resolves the static, manually maintained Projects list:
 * - The initialized order defines membership. Pins only mask rows while
 *   their section is available, so unpinning preserves the original order.
 * - Order is locked by `projectOrder` (drag-and-drop); newly eligible projects
 *   append in stable creation/title order and NEVER jump around on updates.
 */
export function resolveV1SidebarProjects(input: {
  projects: readonly Project[];
  pinnedIds?: ReadonlySet<string>;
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
    !input.pinnedIds?.has(project.id) && isV1ProjectInSidebar(project, prefs, userId, guest),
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

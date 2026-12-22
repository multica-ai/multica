import { create } from "zustand";
import { persist } from "zustand/middleware";
import type { Agent, ChatSession, Project, Squad } from "../types";
import type { AgentPresenceDetail } from "../agents";
import type { WorkspacePaths } from "../paths";

export const V1_DEFAULT_AGENT_LIMIT = 6;
export const V1_DEFAULT_PROJECT_LIMIT = 5;
export const V1_AGENT_LIMIT_OPTIONS = [5, 6, 8, 12] as const;
export const V1_PROJECT_LIMIT_OPTIONS = [4, 5, 8, 12] as const;

export type V1AgentEntryKey = `agent:${string}` | `squad:${string}`;

export function agentEntryKey(id: string): `agent:${string}` {
  return `agent:${id}`;
}

export function squadEntryKey(id: string): `squad:${string}` {
  return `squad:${id}`;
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
  agentOrder: V1AgentEntryKey[];
  hiddenAgentKeys: V1AgentEntryKey[];
  agentLimit: number;
  projectOrder: string[];
  hiddenProjectIds: string[];
  projectLimit: number;
  agentsCollapsed: boolean;
  projectsCollapsed: boolean;
  workbenchCollapsed: boolean;
  inboxWorkingCollapsed: boolean;
}

export const DEFAULT_V1_SIDEBAR_PREFS: V1WorkspaceSidebarPrefs = {
  agentOrder: [],
  hiddenAgentKeys: [],
  agentLimit: V1_DEFAULT_AGENT_LIMIT,
  projectOrder: [],
  hiddenProjectIds: [],
  projectLimit: V1_DEFAULT_PROJECT_LIMIT,
  agentsCollapsed: false,
  projectsCollapsed: false,
  workbenchCollapsed: false,
  inboxWorkingCollapsed: false,
};

interface V1SidebarState {
  byWorkspace: Record<string, V1WorkspaceSidebarPrefs>;
  /** Session-only return target for "Back to workspace" from Settings. */
  lastWorkspacePath: Record<string, string>;
  reorderAgents: (wsId: string, orderedKeys: V1AgentEntryKey[]) => void;
  toggleHideAgent: (wsId: string, key: V1AgentEntryKey) => void;
  setAgentLimit: (wsId: string, limit: number) => void;
  reorderProjects: (wsId: string, orderedIds: string[]) => void;
  toggleHideProject: (wsId: string, projectId: string) => void;
  setProjectLimit: (wsId: string, limit: number) => void;
  setSectionCollapsed: (
    wsId: string,
    section: "agents" | "projects" | "workbench",
    collapsed: boolean,
  ) => void;
  setInboxWorkingCollapsed: (wsId: string, collapsed: boolean) => void;
  resetAgents: (wsId: string) => void;
  resetProjects: (wsId: string) => void;
  rememberWorkspacePath: (wsId: string, path: string) => void;
}

function getPrefs(
  byWorkspace: Record<string, V1WorkspaceSidebarPrefs>,
  wsId: string,
): V1WorkspaceSidebarPrefs {
  const raw = byWorkspace[wsId] as
    | (Partial<V1WorkspaceSidebarPrefs> & {
        pinnedAgentKeys?: V1AgentEntryKey[];
        pinnedProjectIds?: string[];
      })
    | undefined;
  if (!raw) return DEFAULT_V1_SIDEBAR_PREFS;
  return {
    ...DEFAULT_V1_SIDEBAR_PREFS,
    ...raw,
    agentOrder: raw.agentOrder ?? raw.pinnedAgentKeys ?? [],
    projectOrder: raw.projectOrder ?? raw.pinnedProjectIds ?? [],
    hiddenAgentKeys: raw.hiddenAgentKeys ?? [],
    hiddenProjectIds: raw.hiddenProjectIds ?? [],
  };
}

function updatePrefs(
  state: V1SidebarState,
  wsId: string,
  updater: (prev: V1WorkspaceSidebarPrefs) => V1WorkspaceSidebarPrefs,
): Pick<V1SidebarState, "byWorkspace"> {
  const prev = getPrefs(state.byWorkspace, wsId);
  return {
    byWorkspace: {
      ...state.byWorkspace,
      [wsId]: updater(prev),
    },
  };
}

export const useV1SidebarStore = create<V1SidebarState>()(
  persist(
    (set) => ({
      byWorkspace: {},
      lastWorkspacePath: {},
      reorderAgents: (wsId, orderedKeys) =>
        set((state) =>
          updatePrefs(state, wsId, (prev) => {
            const seen = new Set<V1AgentEntryKey>();
            const nextOrder: V1AgentEntryKey[] = [];
            for (const key of orderedKeys) {
              if (!seen.has(key)) {
                seen.add(key);
                nextOrder.push(key);
              }
            }
            for (const key of prev.agentOrder) {
              if (!seen.has(key)) {
                seen.add(key);
                nextOrder.push(key);
              }
            }
            return { ...prev, agentOrder: nextOrder };
          }),
        ),
      toggleHideAgent: (wsId, key) =>
        set((state) =>
          updatePrefs(state, wsId, (prev) => {
            const exists = prev.hiddenAgentKeys.includes(key);
            return {
              ...prev,
              hiddenAgentKeys: exists
                ? prev.hiddenAgentKeys.filter((k) => k !== key)
                : [...prev.hiddenAgentKeys, key],
              agentOrder: exists
                ? prev.agentOrder
                : prev.agentOrder.filter((k) => k !== key),
            };
          }),
        ),
      setAgentLimit: (wsId, limit) =>
        set((state) =>
          updatePrefs(state, wsId, (prev) => ({
            ...prev,
            agentLimit: Math.max(1, Math.min(20, Math.round(limit))),
          })),
        ),
      reorderProjects: (wsId, orderedIds) =>
        set((state) =>
          updatePrefs(state, wsId, (prev) => {
            const seen = new Set<string>();
            const nextOrder: string[] = [];
            for (const id of orderedIds) {
              if (!seen.has(id)) {
                seen.add(id);
                nextOrder.push(id);
              }
            }
            for (const id of prev.projectOrder) {
              if (!seen.has(id)) {
                seen.add(id);
                nextOrder.push(id);
              }
            }
            return { ...prev, projectOrder: nextOrder };
          }),
        ),
      toggleHideProject: (wsId, projectId) =>
        set((state) =>
          updatePrefs(state, wsId, (prev) => {
            const exists = prev.hiddenProjectIds.includes(projectId);
            return {
              ...prev,
              hiddenProjectIds: exists
                ? prev.hiddenProjectIds.filter((id) => id !== projectId)
                : [...prev.hiddenProjectIds, projectId],
              projectOrder: exists
                ? prev.projectOrder
                : prev.projectOrder.filter((id) => id !== projectId),
            };
          }),
        ),
      setProjectLimit: (wsId, limit) =>
        set((state) =>
          updatePrefs(state, wsId, (prev) => ({
            ...prev,
            projectLimit: Math.max(1, Math.min(20, Math.round(limit))),
          })),
        ),
      setSectionCollapsed: (wsId, section, collapsed) =>
        set((state) =>
          updatePrefs(state, wsId, (prev) => {
            if (section === "agents") return { ...prev, agentsCollapsed: collapsed };
            if (section === "projects") return { ...prev, projectsCollapsed: collapsed };
            return { ...prev, workbenchCollapsed: collapsed };
          }),
        ),
      setInboxWorkingCollapsed: (wsId, collapsed) =>
        set((state) =>
          updatePrefs(state, wsId, (prev) => ({
            ...prev,
            inboxWorkingCollapsed: collapsed,
          })),
        ),
      resetAgents: (wsId) =>
        set((state) =>
          updatePrefs(state, wsId, (prev) => ({
            ...prev,
            agentOrder: [],
            hiddenAgentKeys: [],
            agentLimit: V1_DEFAULT_AGENT_LIMIT,
          })),
        ),
      resetProjects: (wsId) =>
        set((state) =>
          updatePrefs(state, wsId, (prev) => ({
            ...prev,
            projectOrder: [],
            hiddenProjectIds: [],
            projectLimit: V1_DEFAULT_PROJECT_LIMIT,
          })),
        ),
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
    }),
    {
      name: "multica_v1_sidebar_prefs",
      partialize: (state) => ({ byWorkspace: state.byWorkspace }),
    },
  ),
);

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
 * Routes grouped under the single Issues base entry in Multica 1.0:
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
 * Resolves the curated list of Agents (with live Squads merged in) for the
 * single V1 sidebar. User-ordered items appear first in their dragged order,
 * followed by remaining active/recent entries up to `agentLimit`; the currently
 * open item stays visible while selected so navigation never loses highlight.
 */
export function resolveV1SidebarAgents(input: {
  agents: readonly Agent[];
  squads: readonly Squad[];
  sessions: readonly ChatSession[];
  byAgent: ReadonlyMap<string, AgentPresenceDetail>;
  activeKey: V1AgentEntryKey | null;
  prefs: V1WorkspaceSidebarPrefs;
}): {
  visible: V1SidebarAgentEntry[];
  totalCount: number;
} {
  const { agents, squads, sessions, byAgent, activeKey, prefs } = input;
  const legacyOrder = (prefs as { pinnedAgentKeys?: V1AgentEntryKey[] }).pinnedAgentKeys;
  const rawOrder = prefs.agentOrder ?? legacyOrder ?? [];
  const customOrder = new Map<V1AgentEntryKey, number>();
  rawOrder.forEach((key, index) => customOrder.set(key, index));
  const hiddenSet = new Set<V1AgentEntryKey>(prefs.hiddenAgentKeys ?? []);

  const latestChatByAgent = new Map<string, number>();
  for (const session of sessions) {
    if (session.status === "archived") continue;
    const ts = parseTimestamp(session.updated_at || session.created_at);
    const prev = latestChatByAgent.get(session.agent_id) ?? 0;
    if (ts > prev) latestChatByAgent.set(session.agent_id, ts);
  }

  const liveAgents = agents.filter((a) => !a.archived_at);
  const liveSquads = squads.filter((s) => !s.archived_at);
  const totalCount = liveAgents.length + liveSquads.length;

  const entries: V1SidebarAgentEntry[] = [];

  for (const squad of liveSquads) {
    const key = squadEntryKey(squad.id);
    if (hiddenSet.has(key) && key !== activeKey) continue;
    const leaderPresence = squad.leader_id ? byAgent.get(squad.leader_id) : undefined;
    const recentAt = Math.max(
      squad.leader_id ? (latestChatByAgent.get(squad.leader_id) ?? 0) : 0,
      parseTimestamp(squad.updated_at),
    );
    entries.push({
      kind: "squad",
      key,
      squad,
      active: key === activeKey,
      running: leaderPresence?.workload === "working",
      recentAt,
    });
  }

  for (const agent of liveAgents) {
    const key = agentEntryKey(agent.id);
    if (hiddenSet.has(key) && key !== activeKey) continue;
    const presence = byAgent.get(agent.id);
    const recentAt = Math.max(
      latestChatByAgent.get(agent.id) ?? 0,
      parseTimestamp(agent.updated_at),
    );
    entries.push({
      kind: "agent",
      key,
      agent,
      presence,
      active: key === activeKey,
      running: presence?.workload === "working",
      stuck: Boolean(presence && presence.availability !== "online" && presence.queuedCount > 0),
      recentAt,
    });
  }

  const ordered = entries
    .filter((entry) => customOrder.has(entry.key))
    .sort((a, b) => (customOrder.get(a.key) ?? 0) - (customOrder.get(b.key) ?? 0));

  const unordered = entries
    .filter((entry) => !customOrder.has(entry.key))
    .sort((a, b) => {
      if (a.running !== b.running) return a.running ? -1 : 1;
      if (a.recentAt !== b.recentAt) return b.recentAt - a.recentAt;
      const aName = a.kind === "squad" ? a.squad.name : a.agent.name;
      const bName = b.kind === "squad" ? b.squad.name : b.agent.name;
      return aName.localeCompare(bName);
    });

  const visible = [...ordered, ...unordered].slice(0, prefs.agentLimit);

  if (activeKey && !visible.some((entry) => entry.key === activeKey)) {
    const activeEntry = entries.find((entry) => entry.key === activeKey);
    if (activeEntry) visible.push(activeEntry);
  }

  return { visible, totalCount };
}

/**
 * Resolves the curated list of Projects for the single V1 sidebar.
 * User-ordered projects appear first in their dragged order, followed by
 * remaining active projects up to `projectLimit`; an open project stays visible
 * while active.
 */
export function resolveV1SidebarProjects(input: {
  projects: readonly Project[];
  activeProjectId: string | null;
  prefs: V1WorkspaceSidebarPrefs;
}): {
  visible: V1SidebarProjectEntry[];
  totalCount: number;
} {
  const { projects, activeProjectId, prefs } = input;
  const legacyOrder = (prefs as { pinnedProjectIds?: string[] }).pinnedProjectIds;
  const rawOrder = prefs.projectOrder ?? legacyOrder ?? [];
  const customOrder = new Map<string, number>();
  rawOrder.forEach((id, index) => customOrder.set(id, index));
  const hiddenSet = new Set<string>(prefs.hiddenProjectIds ?? []);

  const live = projects.filter((p) => !p.archived_at);
  const totalCount = live.length;

  const eligible = live.filter(
    (project) => !hiddenSet.has(project.id) || project.id === activeProjectId,
  );

  const ordered = eligible
    .filter((p) => customOrder.has(p.id))
    .sort((a, b) => (customOrder.get(a.id) ?? 0) - (customOrder.get(b.id) ?? 0));

  const unordered = eligible
    .filter((p) => !customOrder.has(p.id))
    .sort((a, b) => {
      const diff = parseTimestamp(b.updated_at) - parseTimestamp(a.updated_at);
      if (diff !== 0) return diff;
      return a.title.localeCompare(b.title);
    });

  const chosen = [...ordered, ...unordered].slice(0, prefs.projectLimit);

  if (activeProjectId && !chosen.some((p) => p.id === activeProjectId)) {
    const activeProject = live.find((p) => p.id === activeProjectId);
    if (activeProject) chosen.push(activeProject);
  }

  return {
    visible: chosen.map((project) => ({
      project,
      active: project.id === activeProjectId,
    })),
    totalCount,
  };
}

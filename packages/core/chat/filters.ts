import type { ChatSession } from "../types/chat";
import { isChatSessionUnread, isChatSessionUnreadForFilter } from "./unread";

export type ChatTab = "chats" | "archived";

export const CHAT_ACTIVITY_PRESETS = ["today", "last_7_days", "last_30_days"] as const;
export type ChatActivityPreset = (typeof CHAT_ACTIVITY_PRESETS)[number];

export const CHAT_AGENT_STATE_FILTERS = ["running", "idle"] as const;
export type ChatAgentStateFilter = (typeof CHAT_AGENT_STATE_FILTERS)[number];

export type ChatNegatableDimension = "agent" | "project";

export const CHAT_NO_PROJECT_SENTINEL = "__no_project__";

const ACTIVITY_DAYS: Record<ChatActivityPreset, number> = {
  today: 1,
  last_7_days: 7,
  last_30_days: 30,
};

export interface ChatFilters {
  unreadOnly: boolean;
  agentIds: string[];
  projectIds: string[];
  activity: ChatActivityPreset | null;
  agentState: ChatAgentStateFilter | null;
  waitingOnly: boolean;
  negated: ChatNegatableDimension[];
}

export const EMPTY_CHAT_FILTERS: ChatFilters = Object.freeze({
  unreadOnly: false,
  agentIds: [],
  projectIds: [],
  activity: null,
  agentState: null,
  waitingOnly: false,
  negated: [],
}) as ChatFilters;

export interface ChatFilterContext {
  tab: ChatTab;
  runningSessionIds: ReadonlySet<string>;
  waitingSessionIds: ReadonlySet<string>;
  now?: Date;
}

export interface ChatFilterFacets {
  unreadCount: number;
  agents: Map<string, number>;
  projects: Map<string, number>;
  noProjectCount: number;
  activity: Record<ChatActivityPreset, number>;
  agentState: { running: number; idle: number };
  waitingCount: number;
}

export interface BulkArchiveCandidates {
  eligibleAll: ChatSession[];
  eligibleRead: ChatSession[];
  protectedCount: number;
  protectedCounts: {
    pinned: number;
    running: number;
    channelBound: number;
  };
  eligibleAllWakeupCount: number;
  eligibleReadWakeupCount: number;
}

/** Local midnight N-1 calendar days before `now` (matches `inboxReceivedAfter`). */
export function chatActivityAfter(
  preset: ChatActivityPreset,
  now: Date = new Date(),
): Date {
  const start = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  start.setDate(start.getDate() - (ACTIVITY_DAYS[preset] - 1));
  return start;
}

function uniqueStringArray(raw: unknown): string[] {
  if (!Array.isArray(raw)) return [];
  const out: string[] = [];
  const seen = new Set<string>();
  for (const item of raw) {
    if (typeof item === "string" && item.length > 0 && !seen.has(item)) {
      seen.add(item);
      out.push(item);
    }
  }
  return out;
}

export function sanitizeChatFilters(raw: unknown): ChatFilters {
  if (!raw || typeof raw !== "object") return EMPTY_CHAT_FILTERS;
  const record = raw as Record<string, unknown>;
  const activity = CHAT_ACTIVITY_PRESETS.includes(record.activity as ChatActivityPreset)
    ? (record.activity as ChatActivityPreset)
    : null;
  const agentState = CHAT_AGENT_STATE_FILTERS.includes(record.agentState as ChatAgentStateFilter)
    ? (record.agentState as ChatAgentStateFilter)
    : null;
  const negated: ChatNegatableDimension[] = [];
  if (Array.isArray(record.negated)) {
    for (const d of record.negated) {
      if ((d === "agent" || d === "project") && !negated.includes(d)) {
        negated.push(d);
      }
    }
  }
  const normalized: ChatFilters = {
    unreadOnly: record.unreadOnly === true,
    agentIds: uniqueStringArray(record.agentIds),
    projectIds: uniqueStringArray(record.projectIds),
    activity,
    agentState,
    waitingOnly: record.waitingOnly === true,
    negated,
  };
  return isChatFiltersEmpty(normalized) ? EMPTY_CHAT_FILTERS : normalized;
}

export function isChatFiltersEmpty(filters: ChatFilters): boolean {
  return (
    !filters.unreadOnly &&
    filters.agentIds.length === 0 &&
    filters.projectIds.length === 0 &&
    filters.activity === null &&
    filters.agentState === null &&
    !filters.waitingOnly
  );
}

/**
 * Counts active filter dimensions applicable to `tab`.
 * On `archived` tab, `agentState` and `waitingOnly` are ignored & hidden while
 * keeping their stored values intact for when the user returns to `chats`.
 */
export function activeChatFilterCount(filters: ChatFilters, tab: ChatTab): number {
  let count = 0;
  if (filters.unreadOnly) count += 1;
  if (filters.agentIds.length > 0) count += 1;
  if (filters.projectIds.length > 0) count += 1;
  if (filters.activity !== null) count += 1;
  if (tab === "chats") {
    if (filters.agentState !== null) count += 1;
    if (filters.waitingOnly) count += 1;
  }
  return count;
}

export function hasActiveChatFilters(filters: ChatFilters, tab: ChatTab): boolean {
  return activeChatFilterCount(filters, tab) > 0;
}

function getSessionActivityMs(session: ChatSession): number {
  const ts = session.last_message?.created_at ?? session.updated_at ?? session.created_at;
  const ms = Date.parse(ts);
  return Number.isNaN(ms) ? 0 : ms;
}

function matchesAgent(session: ChatSession, filters: ChatFilters): boolean {
  if (filters.agentIds.length === 0) return true;
  const matched = filters.agentIds.includes(session.agent_id);
  return filters.negated.includes("agent") ? !matched : matched;
}

function matchesProject(session: ChatSession, filters: ChatFilters): boolean {
  if (filters.projectIds.length === 0) return true;
  const key = session.project_id ?? CHAT_NO_PROJECT_SENTINEL;
  const matched = filters.projectIds.includes(key);
  return filters.negated.includes("project") ? !matched : matched;
}

function matchesActivityCutoff(
  session: ChatSession,
  cutoffMs: number | null,
): boolean {
  if (cutoffMs === null) return true;
  return getSessionActivityMs(session) >= cutoffMs;
}

export function matchesChatFilters(
  session: ChatSession,
  filters: ChatFilters,
  ctx: ChatFilterContext,
): boolean {
  if (filters.unreadOnly && !isChatSessionUnreadForFilter(session)) return false;
  if (!matchesAgent(session, filters)) return false;
  if (!matchesProject(session, filters)) return false;
  if (filters.activity !== null) {
    const cutoff = chatActivityAfter(filters.activity, ctx.now).getTime();
    if (!matchesActivityCutoff(session, cutoff)) return false;
  }
  if (ctx.tab === "chats") {
    if (filters.agentState !== null) {
      const running = ctx.runningSessionIds.has(session.id);
      if (filters.agentState === "running" && !running) return false;
      if (filters.agentState === "idle" && running) return false;
    }
    if (filters.waitingOnly && !ctx.waitingSessionIds.has(session.id)) {
      return false;
    }
  }
  return true;
}

export function filterChatSessions(
  sessions: readonly ChatSession[],
  filters: ChatFilters,
  ctx: ChatFilterContext,
): ChatSession[] {
  if (!hasActiveChatFilters(filters, ctx.tab)) return [...sessions];
  const activityCutoff =
    filters.activity !== null
      ? chatActivityAfter(filters.activity, ctx.now).getTime()
      : null;

  return sessions.filter((session) => {
    if (filters.unreadOnly && !isChatSessionUnreadForFilter(session)) return false;
    if (!matchesAgent(session, filters)) return false;
    if (!matchesProject(session, filters)) return false;
    if (!matchesActivityCutoff(session, activityCutoff)) return false;
    if (ctx.tab === "chats") {
      if (filters.agentState !== null) {
        const running = ctx.runningSessionIds.has(session.id);
        if (filters.agentState === "running" && !running) return false;
        if (filters.agentState === "idle" && running) return false;
      }
      if (filters.waitingOnly && !ctx.waitingSessionIds.has(session.id)) {
        return false;
      }
    }
    return true;
  });
}

/**
 * Computes disjunctive facet counts for each filter dimension within `tabSessions`
 * by applying every active filter EXCEPT the dimension being counted.
 */
export function computeChatFilterFacets(
  tabSessions: readonly ChatSession[],
  filters: ChatFilters,
  ctx: ChatFilterContext,
): ChatFilterFacets {
  const now = ctx.now ?? new Date();
  const activeCutoff =
    filters.activity !== null ? chatActivityAfter(filters.activity, now).getTime() : null;
  const presetCutoffs: Record<ChatActivityPreset, number> = {
    today: chatActivityAfter("today", now).getTime(),
    last_7_days: chatActivityAfter("last_7_days", now).getTime(),
    last_30_days: chatActivityAfter("last_30_days", now).getTime(),
  };

  let unreadCount = 0;
  const agents = new Map<string, number>();
  const projects = new Map<string, number>();
  let noProjectCount = 0;
  const activity: Record<ChatActivityPreset, number> = {
    today: 0,
    last_7_days: 0,
    last_30_days: 0,
  };
  const agentState = { running: 0, idle: 0 };
  let waitingCount = 0;

  const isChatsTab = ctx.tab === "chats";

  for (const session of tabSessions) {
    const sessionUnread = isChatSessionUnreadForFilter(session);
    const passUnread = !filters.unreadOnly || sessionUnread;
    const passAgent = matchesAgent(session, filters);
    const passProject = matchesProject(session, filters);
    const passActivity = matchesActivityCutoff(session, activeCutoff);
    const isRunning = ctx.runningSessionIds.has(session.id);
    const isWaiting = ctx.waitingSessionIds.has(session.id);
    const passAgentState =
      !isChatsTab ||
      filters.agentState === null ||
      (filters.agentState === "running" ? isRunning : !isRunning);
    const passWaiting = !isChatsTab || !filters.waitingOnly || isWaiting;

    if (passAgent && passProject && passActivity && passAgentState && passWaiting) {
      if (sessionUnread) unreadCount += 1;
    }

    if (passUnread && passProject && passActivity && passAgentState && passWaiting) {
      if (session.agent_id) {
        agents.set(session.agent_id, (agents.get(session.agent_id) ?? 0) + 1);
      }
    }

    if (passUnread && passAgent && passActivity && passAgentState && passWaiting) {
      if (session.project_id) {
        projects.set(session.project_id, (projects.get(session.project_id) ?? 0) + 1);
      } else {
        noProjectCount += 1;
      }
    }

    if (passUnread && passAgent && passProject && passAgentState && passWaiting) {
      const activityMs = getSessionActivityMs(session);
      for (const preset of CHAT_ACTIVITY_PRESETS) {
        if (activityMs >= presetCutoffs[preset]) {
          activity[preset] += 1;
        }
      }
    }

    if (isChatsTab) {
      if (passUnread && passAgent && passProject && passActivity && passWaiting) {
        if (isRunning) agentState.running += 1;
        else agentState.idle += 1;
      }
      if (passUnread && passAgent && passProject && passActivity && passAgentState) {
        if (isWaiting) waitingCount += 1;
      }
    }
  }

  return {
    unreadCount,
    agents,
    projects,
    noProjectCount,
    activity,
    agentState,
    waitingCount,
  };
}

/**
 * Matches the backend bulk-archive SQL exclusion rules:
 * pinned sessions, sessions with an active/queued run, and sessions with an
 * active external channel route (`is_current_channel_route === true`) are
 * always preserved by bulk archive actions.
 */
export function isChatSessionProtectedFromBulkArchive(
  session: ChatSession,
  runningSessionIds: ReadonlySet<string>,
): boolean {
  return (
    Boolean(session.pinned) ||
    runningSessionIds.has(session.id) ||
    session.is_current_channel_route === true
  );
}

export function getBulkArchiveCandidates(
  activeSessions: readonly ChatSession[],
  runningSessionIds: ReadonlySet<string>,
  waitingSessionIds?: ReadonlySet<string>,
): BulkArchiveCandidates {
  const eligibleAll: ChatSession[] = [];
  const eligibleRead: ChatSession[] = [];
  const protectedCounts = { pinned: 0, running: 0, channelBound: 0 };
  let protectedCount = 0;
  let eligibleAllWakeupCount = 0;
  let eligibleReadWakeupCount = 0;

  for (const session of activeSessions) {
    if (session.status === "archived") continue;
    const isPinned = Boolean(session.pinned);
    const isRunning = runningSessionIds.has(session.id);
    const isBound = session.is_current_channel_route === true;
    if (isPinned || isRunning || isBound) {
      protectedCount += 1;
      if (isPinned) protectedCounts.pinned += 1;
      if (isRunning) protectedCounts.running += 1;
      if (isBound) protectedCounts.channelBound += 1;
      continue;
    }
    const hasWakeup = waitingSessionIds?.has(session.id) ?? false;
    eligibleAll.push(session);
    if (hasWakeup) eligibleAllWakeupCount += 1;
    if (!isChatSessionUnread(session)) {
      eligibleRead.push(session);
      if (hasWakeup) eligibleReadWakeupCount += 1;
    }
  }

  return {
    eligibleAll,
    eligibleRead,
    protectedCount,
    protectedCounts,
    eligibleAllWakeupCount,
    eligibleReadWakeupCount,
  };
}

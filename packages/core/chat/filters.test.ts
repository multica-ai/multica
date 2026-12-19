import { describe, expect, it } from "vitest";
import {
  activeChatFilterCount,
  CHAT_NO_PROJECT_SENTINEL,
  computeChatFilterFacets,
  EMPTY_CHAT_FILTERS,
  filterChatSessions,
  getBulkArchiveCandidates,
  hasActiveChatFilters,
  isChatSessionProtectedFromBulkArchive,
  sanitizeChatFilters,
  type ChatFilters,
} from "./filters";
import type { ChatSession } from "../types/chat";

function makeSession(overrides: Partial<ChatSession> = {}): ChatSession {
  return {
    id: "s-1",
    workspace_id: "ws-1",
    agent_id: "agent-a",
    creator_id: "user-1",
    project_id: "proj-1",
    title: "Session",
    status: "active",
    has_unread: false,
    unread_count: 0,
    pinned: false,
    created_at: "2026-12-16T08:00:00Z",
    updated_at: "2026-12-16T10:00:00Z",
    ...overrides,
  };
}

describe("chat filters", () => {
  const now = new Date("2026-12-16T14:00:00Z");

  const sessions: ChatSession[] = [
    makeSession({
      id: "today-unread-a",
      agent_id: "agent-a",
      project_id: "proj-1",
      unread_count: 2,
      has_unread: true,
      updated_at: "2026-12-16T12:00:00Z",
      last_message: {
        content: "hi",
        role: "assistant",
        created_at: "2026-12-16T12:30:00Z",
      },
    }),
    makeSession({
      id: "week-read-b",
      agent_id: "agent-b",
      project_id: null,
      unread_count: 0,
      has_unread: false,
      updated_at: "2026-12-12T09:00:00Z",
    }),
    makeSession({
      id: "month-read-a",
      agent_id: "agent-a",
      project_id: "proj-2",
      unread_count: 0,
      has_unread: false,
      updated_at: "2026-12-01T09:00:00Z",
    }),
    makeSession({
      id: "old-waiting-b",
      agent_id: "agent-b",
      project_id: "proj-2",
      unread_count: 1,
      has_unread: true,
      updated_at: "2026-10-01T09:00:00Z",
    }),
  ];

  const ctx = {
    tab: "chats" as const,
    runningSessionIds: new Set(["week-read-b"]),
    waitingSessionIds: new Set(["old-waiting-b"]),
    now,
  };

  it("filters by unread, agent (include & exclude), project (including no project), activity, agentState, and waitingOnly", () => {
    expect(
      filterChatSessions(sessions, { ...EMPTY_CHAT_FILTERS, unreadOnly: true }, ctx).map((s) => s.id),
    ).toEqual(["today-unread-a", "old-waiting-b"]);

    expect(
      filterChatSessions(
        sessions,
        { ...EMPTY_CHAT_FILTERS, agentIds: ["agent-a"], negated: ["agent"] },
        ctx,
      ).map((s) => s.id),
    ).toEqual(["week-read-b", "old-waiting-b"]);

    expect(
      filterChatSessions(
        sessions,
        { ...EMPTY_CHAT_FILTERS, projectIds: [CHAT_NO_PROJECT_SENTINEL] },
        ctx,
      ).map((s) => s.id),
    ).toEqual(["week-read-b"]);

    expect(
      filterChatSessions(sessions, { ...EMPTY_CHAT_FILTERS, activity: "last_7_days" }, ctx).map(
        (s) => s.id,
      ),
    ).toEqual(["today-unread-a", "week-read-b"]);

    expect(
      filterChatSessions(sessions, { ...EMPTY_CHAT_FILTERS, agentState: "running" }, ctx).map(
        (s) => s.id,
      ),
    ).toEqual(["week-read-b"]);

    expect(
      filterChatSessions(sessions, { ...EMPTY_CHAT_FILTERS, agentState: "idle" }, ctx).map(
        (s) => s.id,
      ),
    ).toEqual(["today-unread-a", "month-read-a", "old-waiting-b"]);

    expect(
      filterChatSessions(sessions, { ...EMPTY_CHAT_FILTERS, waitingOnly: true }, ctx).map(
        (s) => s.id,
      ),
    ).toEqual(["old-waiting-b"]);
  });

  it("ignores agentState and waitingOnly on archived tab without mutating filters", () => {
    const filters: ChatFilters = {
      ...EMPTY_CHAT_FILTERS,
      agentIds: ["agent-a"],
      agentState: "running",
      waitingOnly: true,
    };
    const archivedCtx = { ...ctx, tab: "archived" as const };
    expect(filterChatSessions(sessions, filters, archivedCtx).map((s) => s.id)).toEqual([
      "today-unread-a",
      "month-read-a",
    ]);
    expect(activeChatFilterCount(filters, "chats")).toBe(3);
    expect(activeChatFilterCount(filters, "archived")).toBe(1);
    expect(hasActiveChatFilters({ ...EMPTY_CHAT_FILTERS, waitingOnly: true }, "archived")).toBe(
      false,
    );
  });

  it("computes disjunctive facet counts", () => {
    const facets = computeChatFilterFacets(
      sessions,
      { ...EMPTY_CHAT_FILTERS, agentIds: ["agent-a"] },
      ctx,
    );
    // Agent facet omits agentIds filter itself so agent-b stays selectable.
    expect(facets.agents.get("agent-a")).toBe(2);
    expect(facets.agents.get("agent-b")).toBe(2);
    // Other facets reflect the active agentIds=["agent-a"] filter.
    expect(facets.unreadCount).toBe(1);
    expect(facets.projects.get("proj-1")).toBe(1);
    expect(facets.projects.get("proj-2")).toBe(1);
    expect(facets.noProjectCount).toBe(0);
    expect(facets.activity).toEqual({ today: 1, last_7_days: 1, last_30_days: 2 });
    expect(facets.agentState).toEqual({ running: 0, idle: 2 });
    expect(facets.waitingCount).toBe(0);
  });

  it("sanitizes corrupted persisted shapes safely", () => {
    expect(sanitizeChatFilters(null)).toBe(EMPTY_CHAT_FILTERS);
    expect(
      sanitizeChatFilters({
        unreadOnly: "yes",
        agentIds: ["a1", 42, "a1", ""],
        projectIds: [CHAT_NO_PROJECT_SENTINEL],
        activity: "bogus",
        agentState: "running",
        waitingOnly: true,
        negated: ["agent", "unread"],
      }),
    ).toEqual({
      unreadOnly: false,
      agentIds: ["a1"],
      projectIds: [CHAT_NO_PROJECT_SENTINEL],
      activity: null,
      agentState: "running",
      waitingOnly: true,
      negated: ["agent"],
    });
  });

  it("excludes pinned, running, and active channel-bound sessions from bulk archive candidates", () => {
    const pinnedAndRunning = makeSession({ id: "pinned-running", pinned: true });
    const activeBound = makeSession({
      id: "bound",
      is_current_channel_route: true,
      channel_source: { channel_type: "slack", installation_id: "i1", route_revision: 1 },
    });
    const retiredRoute = makeSession({
      id: "retired-bound",
      is_current_channel_route: false,
      channel_source: { channel_type: "slack", installation_id: "i1", route_revision: 1 },
      unread_count: 0,
      has_unread: false,
    });
    const readIdle = makeSession({ id: "read-idle", unread_count: 0, has_unread: false });
    const unreadIdle = makeSession({ id: "unread-idle", unread_count: 3, has_unread: true });
    const alreadyArchived = makeSession({ id: "archived", status: "archived" });

    const runningIds = new Set(["pinned-running"]);
    expect(isChatSessionProtectedFromBulkArchive(pinnedAndRunning, runningIds)).toBe(true);
    expect(isChatSessionProtectedFromBulkArchive(activeBound, runningIds)).toBe(true);
    expect(isChatSessionProtectedFromBulkArchive(retiredRoute, runningIds)).toBe(false);

    const waitingIds = new Set(["read-idle", "pinned-running"]);
    const summary = getBulkArchiveCandidates(
      [pinnedAndRunning, activeBound, retiredRoute, readIdle, unreadIdle, alreadyArchived],
      runningIds,
      waitingIds,
    );
    expect(summary.eligibleAll.map((s) => s.id)).toEqual([
      "retired-bound",
      "read-idle",
      "unread-idle",
    ]);
    expect(summary.eligibleRead.map((s) => s.id)).toEqual(["retired-bound", "read-idle"]);
    expect(summary.protectedCount).toBe(2);
    expect(summary.protectedCounts).toEqual({ pinned: 1, running: 1, channelBound: 1 });
    expect(summary.eligibleAllWakeupCount).toBe(1);
    expect(summary.eligibleReadWakeupCount).toBe(1);
  });

  it("filters archived unread sessions using preserved archived_unread_count", () => {
    const archivedSessions: ChatSession[] = [
      makeSession({
        id: "arch-unread",
        status: "archived",
        unread_count: 0,
        has_unread: false,
        archived_unread_count: 2,
      }),
      makeSession({
        id: "arch-read",
        status: "archived",
        unread_count: 0,
        has_unread: false,
        archived_unread_count: 0,
      }),
    ];
    const archivedCtx = { ...ctx, tab: "archived" as const };
    const filtered = filterChatSessions(
      archivedSessions,
      { ...EMPTY_CHAT_FILTERS, unreadOnly: true },
      archivedCtx,
    );
    expect(filtered.map((s) => s.id)).toEqual(["arch-unread"]);
    const archFacets = computeChatFilterFacets(
      archivedSessions,
      EMPTY_CHAT_FILTERS,
      archivedCtx,
    );
    expect(archFacets.unreadCount).toBe(1);
  });
});

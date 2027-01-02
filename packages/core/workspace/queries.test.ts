// @vitest-environment jsdom
import {
  focusManager,
  onlineManager,
  QueryClient,
  QueryObserver,
} from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Agent, Workspace } from "../types";
import {
  AGENT_AVAILABILITY_POLL_MS,
  agentListOptions,
  subscribeAgentListPollResync,
  squadMemberStatusOptions,
  workspaceBySlugOptions,
  workspaceKeys,
} from "./queries";
import { patchAgentStatusFromEvent } from "./ws-updaters";

function makeWorkspace(slug: string): Workspace {
  return {
    id: `id-${slug}`,
    name: slug,
    slug,
    description: null,
    context: null,
    settings: {},
    repos: [],
    issue_prefix: slug.toUpperCase(),
    avatar_url: null,
    created_at: "",
    updated_at: "",
  };
}

describe("workspaceBySlugOptions", () => {
  const workspaces = [makeWorkspace("acme")];

  it("selects a matching workspace", () => {
    expect(workspaceBySlugOptions("acme").select?.(workspaces)).toEqual(
      workspaces[0],
    );
  });

  it("returns null after an authoritative list omits the slug", () => {
    expect(workspaceBySlugOptions("missing").select?.(workspaces)).toBeNull();
  });
});

function makeAgent(overrides: Partial<Agent> = {}): Agent {
  return {
    id: "agent-1",
    workspace_id: "ws-1",
    runtime_id: "rt-1",
    name: "Builder",
    description: "",
    avatar_url: null,
    runtime_mode: "cloud",
    runtime_config: {},
    custom_args: [],
    visibility: "workspace",
    permission_mode: "public_to",
    invocation_targets: [{ target_type: "workspace", target_id: null }],
    model: "",
    status: "idle",
    max_concurrent_tasks: 2,
    owner_id: "user-1",
    skills: [],
    runtime_availability: "online",
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-18T10:00:00Z",
    archived_at: null,
    archived_by: null,
    ...overrides,
  };
}

describe("squadMemberStatusOptions", () => {
  it("isolates personal status by viewer and workspace", () => {
    const alice = squadMemberStatusOptions("workspace-a", "squad", "alice");
    expect(alice.queryKey).not.toEqual(
      squadMemberStatusOptions("workspace-a", "squad", "bob").queryKey,
    );
    expect(alice.queryKey).not.toEqual(
      squadMemberStatusOptions("workspace-b", "squad", "alice").queryKey,
    );
    expect(squadMemberStatusOptions("workspace-a", "squad", "").enabled).toBe(false);
    expect(alice.enabled).toBe(true);
  });
});

describe("agentListOptions", () => {
  afterEach(() => {
    vi.useRealTimers();
    focusManager.setFocused(true);
    onlineManager.setOnline(true);
  });

  it("polls only while an active agent's projected runtime is unstable", () => {
    const options = agentListOptions("ws-1");
    const interval = options.refetchInterval;
    expect(typeof interval).toBe("function");
    if (typeof interval !== "function") return;

    const queryState = (data: Agent[]) =>
      interval({ state: { status: "success", data } } as never);

    expect(
      queryState([{ runtime_availability: "online" } as Agent]),
    ).toBe(false);
    expect(
      queryState([{ runtime_availability: "unstable" } as Agent]),
    ).toBe(AGENT_AVAILABILITY_POLL_MS);
    expect(
      queryState([
        { runtime_availability: "online" } as Agent,
        { runtime_availability: "unstable" } as Agent,
      ]),
    ).toBe(30_000);
    expect(
      queryState([{ runtime_availability: "offline" } as Agent]),
    ).toBe(false);
    expect(
      queryState([{ runtime_availability: undefined } as Agent]),
    ).toBe(false);
    expect(
      queryState([
        {
          archived_at: "2026-09-04T00:00:00Z",
          runtime_availability: "unstable",
        } as Agent,
      ]),
    ).toBe(false);
    expect(queryState([])).toBe(false);
  });

  it("bases remaining interval on last server attempt without spinning when hidden, offline, fetching, or after error", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-18T10:00:20.000Z"));
    const options = agentListOptions("ws-1");
    const interval = options.refetchInterval;
    expect(typeof interval).toBe("function");
    if (typeof interval !== "function") return;

    const data = [makeAgent({ runtime_availability: "unstable" })];
    const fetchedAt = Date.parse("2026-12-18T10:00:00.000Z");

    // 20s elapsed -> 10s remaining.
    expect(
      interval({
        state: { status: "success", fetchStatus: "idle", data, dataUpdatedAt: fetchedAt, errorUpdatedAt: 0 },
      } as never),
    ).toBe(10_000);

    // Recent failed poll resets the 30s backoff via errorUpdatedAt.
    expect(
      interval({
        state: {
          status: "success",
          fetchStatus: "idle",
          data,
          dataUpdatedAt: fetchedAt,
          errorUpdatedAt: Date.now(),
        },
      } as never),
    ).toBe(AGENT_AVAILABILITY_POLL_MS);

    // While fetching, keep full interval so in-flight polls never arm a tight timer.
    expect(
      interval({
        state: { status: "success", fetchStatus: "fetching", data, dataUpdatedAt: fetchedAt - 20_000, errorUpdatedAt: 0 },
      } as never),
    ).toBe(AGENT_AVAILABILITY_POLL_MS);

    // Past deadline while focused & online -> fire promptly (1ms, never 0 which stops TanStack Query's interval).
    vi.setSystemTime(new Date("2026-12-18T10:00:35.000Z"));
    expect(
      interval({
        state: { status: "success", fetchStatus: "idle", data, dataUpdatedAt: fetchedAt, errorUpdatedAt: 0 },
      } as never),
    ).toBe(1);

    // Hidden or offline -> stay on the full 30s interval instead of spinning a 1ms loop.
    focusManager.setFocused(false);
    expect(
      interval({
        state: { status: "success", fetchStatus: "idle", data, dataUpdatedAt: fetchedAt, errorUpdatedAt: 0 },
      } as never),
    ).toBe(AGENT_AVAILABILITY_POLL_MS);

    focusManager.setFocused(true);
    onlineManager.setOnline(false);
    expect(
      interval({
        state: { status: "success", fetchStatus: "idle", data, dataUpdatedAt: fetchedAt, errorUpdatedAt: 0 },
      } as never),
    ).toBe(AGENT_AVAILABILITY_POLL_MS);
  });

  it("does not postpone the 30s poll when a mounted observer keeps receiving status_only patches", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-18T10:00:00.000Z"));
    focusManager.setFocused(true);
    onlineManager.setOnline(true);

    const agentA = makeAgent({
      id: "agent-a",
      runtime_availability: "unstable",
      status: "idle",
      updated_at: "2026-12-18T10:00:00Z",
    });
    const agentB = makeAgent({
      id: "agent-b",
      runtime_availability: "online",
      status: "idle",
      updated_at: "2026-12-18T10:00:00Z",
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    let fetchCount = 0;
    const queryFn = vi.fn(async () => {
      fetchCount += 1;
      if (fetchCount === 1) {
        return [agentA, agentB];
      }
      // Server reports agent A has aged from unstable -> offline.
      return [
        { ...agentA, runtime_availability: "offline" as const },
        { ...agentB, runtime_availability: "offline" as const },
      ];
    });

    const unsubscribe = new QueryObserver(qc, {
      ...agentListOptions("ws-1"),
      queryFn,
    }).subscribe(() => {});

    try {
      // Initial fetch lands at t = 0.
      await vi.advanceTimersByTimeAsync(0);
      expect(queryFn).toHaveBeenCalledTimes(1);

      // Keep patching agent B every 10s (and at 20s) before the 30s poll deadline.
      await vi.advanceTimersByTimeAsync(10_000);
      expect(
        patchAgentStatusFromEvent(qc, "ws-1", {
          status_only: true,
          agent: { id: "agent-b", status: "working", updated_at: "2026-12-18T10:00:10Z" },
        }),
      ).toBe(true);

      await vi.advanceTimersByTimeAsync(10_000);
      expect(
        patchAgentStatusFromEvent(qc, "ws-1", {
          status_only: true,
          agent: { id: "agent-b", status: "idle", updated_at: "2026-12-18T10:00:20Z" },
        }),
      ).toBe(true);
      expect(queryFn).toHaveBeenCalledTimes(1);

      // At t = 29_999ms, still before the 30s deadline.
      await vi.advanceTimersByTimeAsync(9_999);
      expect(queryFn).toHaveBeenCalledTimes(1);

      // At t = 30_000ms, the poll fires right on schedule despite continuous patching.
      await vi.advanceTimersByTimeAsync(1);
      expect(queryFn).toHaveBeenCalledTimes(2);
      expect(
        qc.getQueryData<Agent[]>(workspaceKeys.agents("ws-1"))?.find((a) => a.id === "agent-a")
          ?.runtime_availability,
      ).toBe("offline");

      // Once all agents are offline, polling stops.
      await vi.advanceTimersByTimeAsync(60_000);
      expect(queryFn).toHaveBeenCalledTimes(2);
    } finally {
      unsubscribe();
      qc.clear();
    }
  });

  it("drops a short catch-up timer when the tab is hidden and resumes on the original deadline", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-18T10:00:00.000Z"));
    focusManager.setFocused(true);
    onlineManager.setOnline(true);

    const agentA = makeAgent({
      id: "agent-a",
      runtime_availability: "unstable",
      updated_at: "2026-12-18T10:00:00Z",
    });
    const agentB = makeAgent({
      id: "agent-b",
      runtime_availability: "online",
      status: "idle",
      updated_at: "2026-12-18T10:00:00Z",
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const queryFn = vi.fn(async () => [agentA, agentB]);
    const unsubscribe = new QueryObserver(qc, {
      ...agentListOptions("ws-1"),
      queryFn,
    }).subscribe(() => {});
    const unsubscribeResync = subscribeAgentListPollResync(qc, "ws-1");
    const isFocused = vi.spyOn(focusManager, "isFocused");

    try {
      await vi.advanceTimersByTimeAsync(0);
      expect(queryFn).toHaveBeenCalledTimes(1);

      // A patch 5ms before the deadline arms a 5ms catch-up timer.
      await vi.advanceTimersByTimeAsync(29_995);
      expect(
        patchAgentStatusFromEvent(qc, "ws-1", {
          status_only: true,
          agent: { id: "agent-b", status: "working", updated_at: "2026-12-18T10:00:29Z" },
        }),
      ).toBe(true);

      // The tab goes to the background before that timer first fires.
      focusManager.setFocused(false);
      isFocused.mockClear();
      await vi.advanceTimersByTimeAsync(1_000);

      // No 5ms loop in the background: at most a handful of focus checks, no requests.
      expect(isFocused.mock.calls.length).toBeLessThan(5);
      expect(queryFn).toHaveBeenCalledTimes(1);

      // Back in the foreground the overdue poll runs promptly.
      focusManager.setFocused(true);
      await vi.advanceTimersByTimeAsync(5);
      expect(queryFn).toHaveBeenCalledTimes(2);
    } finally {
      isFocused.mockRestore();
      unsubscribeResync();
      unsubscribe();
      qc.clear();
    }
  });
});

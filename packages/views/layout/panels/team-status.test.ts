// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentPresenceDetail } from "@multica/core/agents";
import type { Agent, AgentRuntime } from "@multica/core/types";
import { isAgentStuck, summarizeOwnOfflineRuns } from "./team-status";

const detail = (overrides: Partial<AgentPresenceDetail>) =>
  ({ availability: "online", workload: "idle", runningCount: 0, queuedCount: 0, ...overrides }) as AgentPresenceDetail;

describe("isAgentStuck", () => {
  it("flags queued work on a runtime that is not online", () => {
    expect(isAgentStuck(detail({ availability: "offline", queuedCount: 2 }))).toBe(true);
  });

  // On an online runtime a queued task is just waiting to be claimed.
  it("does not flag queued work on an online runtime", () => {
    expect(isAgentStuck(detail({ availability: "online", queuedCount: 2 }))).toBe(false);
  });

  it("does not flag an offline agent with nothing queued", () => {
    expect(isAgentStuck(detail({ availability: "offline", queuedCount: 0 }))).toBe(false);
    expect(isAgentStuck(undefined)).toBe(false);
  });
});

describe("summarizeOwnOfflineRuns", () => {
  const runtime = (id: string, owner: string | null, host: string) =>
    ({
      id,
      owner_id: owner,
      daemon_id: `d-${host}`,
      name: `Claude (${host})`,
      custom_name: "",
      provider: "claude",
      runtime_mode: "local",
      status: "offline",
      device_info: "",
      last_seen_at: null,
      updated_at: "2026-01-01T00:00:00Z",
      metadata: {},
    }) as unknown as AgentRuntime;
  const runtimes = [
    runtime("mine-1", "me", "studio"),
    runtime("mine-2", "me", "studio"),
    runtime("mine-3", "me", "laptop"),
    runtime("theirs", "teammate", "their-mac"),
    runtime("unowned", null, "server"),
  ];
  const run = (queued: Record<string, number>, userId: string | null = "me") =>
    summarizeOwnOfflineRuns({
      stuck: Object.keys(queued).map((id) => ({ id: `a-${id}`, runtime_id: id }) as Agent),
      byAgent: new Map(
        Object.entries(queued).map(([id, queuedCount]) => [
          `a-${id}`,
          detail({ availability: "offline", queuedCount }),
        ]),
      ),
      runtimes,
      userId,
      now: Date.parse("2026-01-02T00:00:00Z"),
    });

  it("ignores teammates' machines and runtimes nobody owns", () => {
    expect(run({ theirs: 2, unowned: 1 })).toEqual({ count: 0, machines: [] });
  });

  it("counts only the viewer's runs and names the one machine they share", () => {
    const result = run({ "mine-1": 2, "mine-2": 1, theirs: 5 });
    expect(result.count).toBe(3);
    expect(result.machines.map((m) => m.title)).toEqual(["studio"]);
  });

  it("lists each of the viewer's machines that has runs waiting", () => {
    expect(run({ "mine-1": 1, "mine-3": 1 }).machines).toHaveLength(2);
  });

  it("reports nothing before the viewer is known", () => {
    expect(run({ unowned: 1, "mine-1": 1 }, null).count).toBe(0);
  });
});

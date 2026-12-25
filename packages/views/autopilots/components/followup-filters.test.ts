// @vitest-environment node

import { describe, expect, it } from "vitest";
import type { ChatWakeup } from "@multica/core/types";
import {
  countFollowupFilters,
  DEFAULT_FOLLOWUP_FILTERS,
  filterConversationFollowups,
  followupTime,
  type FollowupFilters,
} from "./followup-filters";

const followup = (id: string, fields: Partial<ChatWakeup>) =>
  ({
    id,
    agent_id: "agent-1",
    status: "active",
    ended_at: null,
    fire_at: null,
    next_eval_at: "2026-12-23T10:00:00Z",
    updated_at: "2026-12-23T08:00:00Z",
    ...fields,
  }) as ChatWakeup;

const wakeups = [
  followup("condition", { kind: "condition" }),
  followup("at", {
    kind: "at",
    agent_id: "agent-2",
    fire_at: "2026-12-23T18:00:00Z",
    updated_at: "2026-12-23T08:30:00Z",
  }),
  followup("ended", { kind: "check", status: "fired", ended_at: "2026-12-23T09:05:00Z" }),
];

const ids = (patch: Partial<FollowupFilters>) =>
  filterConversationFollowups(wakeups, { ...DEFAULT_FOLLOWUP_FILTERS, ...patch }).map((w) => w.id);

describe("filterConversationFollowups", () => {
  it("lists waiting follow-ups by default, ended ones in their own scope", () => {
    expect(ids({})).toEqual(["at", "condition"]);
    expect(ids({ scope: "ended" })).toEqual(["ended"]);
    expect(ids({ scope: "all" })).toEqual(["ended", "at", "condition"]);
  });

  it("applies the agent, trigger and source filters the server applies to issues", () => {
    expect(ids({ agent_id: "agent-2" })).toEqual(["at"]);
    expect(ids({ kind: "event" })).toEqual(["condition"]);
    expect(ids({ kind: "at" })).toEqual(["at"]);
    expect(ids({ kind: "recurring" })).toEqual([]);
    expect(ids({ source: "agent" })).toEqual(["at", "condition"]);
    expect(ids({ source: "member" })).toEqual([]);
    expect(ids({ source: "system" })).toEqual([]);
  });

  it("has nothing in the states only issue follow-ups reach", () => {
    expect(ids({ scope: "paused" })).toEqual([]);
    expect(ids({ scope: "disabled" })).toEqual([]);
  });
});

it("knows when a follow-up comes back, unless it waits on a condition", () => {
  expect(followupTime(wakeups[1]!)).toBe("2026-12-23T18:00:00Z");
  expect(followupTime(wakeups[2]!)).toBe("2026-12-23T10:00:00Z");
  expect(followupTime(wakeups[0]!)).toBeNull();
});

it("counts only the filters that differ from the default list", () => {
  expect(countFollowupFilters(DEFAULT_FOLLOWUP_FILTERS)).toBe(0);
  expect(countFollowupFilters({ scope: "all", kind: "at", source: "system", agent_id: "a" })).toBe(4);
});

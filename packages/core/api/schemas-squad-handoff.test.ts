// @vitest-environment node
// Squad handoff limit fields.
import { describe, expect, it } from "vitest";
import { SquadSchema } from "./schemas";

const baseSquad = {
  id: "squad-1",
  workspace_id: "ws-1",
  name: "Squad",
  description: "",
  instructions: "",
  avatar_url: null,
  leader_id: "agent-1",
  creator_id: "user-1",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
  archived_at: null,
  archived_by: null,
};

describe("SquadSchema handoff limits", () => {
  it("defaults to null (inherit) when an older backend omits them", () => {
    const parsed = SquadSchema.parse(baseSquad);
    expect(parsed.handoff_round_limit).toBeNull();
    expect(parsed.handoff_daily_limit).toBeNull();
  });

  it("keeps configured values", () => {
    const parsed = SquadSchema.parse({ ...baseSquad, handoff_round_limit: 5, handoff_daily_limit: 1000 });
    expect(parsed.handoff_round_limit).toBe(5);
    expect(parsed.handoff_daily_limit).toBe(1000);
  });

  it("falls back to null for malformed values", () => {
    const parsed = SquadSchema.parse({ ...baseSquad, handoff_round_limit: "5", handoff_daily_limit: 2.5 });
    expect(parsed.handoff_round_limit).toBeNull();
    expect(parsed.handoff_daily_limit).toBeNull();
  });
});

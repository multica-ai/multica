// @vitest-environment node
import { describe, expect, it } from "vitest";
import { resolveSquadHandoffLimits, workspaceSquadHandoffLimits } from "./squad";

describe("squad handoff limits", () => {
  it("uses the defaults without settings", () => {
    expect(workspaceSquadHandoffLimits(undefined)).toEqual({ round: 3, daily: 20 });
  });

  it("uses valid workspace settings and ignores invalid ones", () => {
    expect(workspaceSquadHandoffLimits({ squad_handoff_round_limit: 6, squad_handoff_daily_limit: 0 })).toEqual({ round: 6, daily: 20 });
    expect(workspaceSquadHandoffLimits({ squad_handoff_round_limit: 2.5, squad_handoff_daily_limit: "9" })).toEqual({ round: 3, daily: 20 });
  });

  it("lets a squad override the workspace per guard", () => {
    const settings = { squad_handoff_round_limit: 6, squad_handoff_daily_limit: 100 };
    expect(resolveSquadHandoffLimits({ handoff_round_limit: null, handoff_daily_limit: 500 }, settings)).toEqual({ round: 6, daily: 500 });
    expect(resolveSquadHandoffLimits({}, settings)).toEqual({ round: 6, daily: 100 });
  });
});

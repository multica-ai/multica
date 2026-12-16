// @vitest-environment node
import { describe, expect, it } from "vitest";
import { efficiency, formatCacheRate, leaderboardEfficiency, medianSpeed } from "./efficiency";
import { RESTRICTED_AGENTS_ROW_ID } from "./utils";

const sample = {
  provider: "test", model: "model", agent_id: "a", task_count: 2,
  input_tokens: 20, cache_read_tokens: 70, cache_write_tokens: 10, output_tokens: 2000,
  timed_output_tokens: 2000, generation_duration_ms: 20000, timed_task_count: 2,
  ttft_ms_sum: 2000, ttft_sample_count: 2, speed_bins: { "232": 2 },
};
const stall = {
  ...sample, agent_id: "b", input_tokens: 5, cache_read_tokens: 5, cache_write_tokens: 0,
  task_count: 1, output_tokens: 1000, timed_output_tokens: 1000, generation_duration_ms: 100000,
  timed_task_count: 1, ttft_ms_sum: 4000, ttft_sample_count: 1, speed_bins: { "116": 1 },
};

describe("dashboard efficiency", () => {
  it("weights cache reads by all input buckets and reserves the endpoints", () => {
    const { hit } = efficiency([sample, stall]);
    expect(hit).toBeCloseTo(750 / 11);
    expect(formatCacheRate(hit, "en")).toBe("68.2%");
    expect(formatCacheRate(99.99, "en")).toBe("99.9%");
    expect(formatCacheRate(0.01, "en")).toBe("0.1%");
    expect(formatCacheRate(100, "en")).toBe("100.0%");
    expect(formatCacheRate(0, "en")).toBe("0.0%");
    expect(formatCacheRate(null, "en")).toBe("—");
  });
  it("takes the median of runs, including unequal groups and even sample counts", () => {
    const totals = efficiency([sample, stall]);
    expect(totals.speed).toBeCloseTo(100, 0);
    expect(totals.ttft).toBe(2000);
    expect(totals.count).toBe(3);
    expect(efficiency([stall]).speed).toBe(10);
    expect(medianSpeed({ "116": 1, "232": 1 }, 2, 2000, 110000)).toBeCloseTo(55, 0);
    expect(efficiency([{ ...sample, speed_bins: undefined }]).speed).toBeNull();
    expect(efficiency([{ ...sample, speed_bins: { "232": 1 } }]).speed).toBeNull();
  });
  it("merges member distributions and keeps the restricted bucket anonymous", () => {
    const hidden = { ...stall, agent_id: RESTRICTED_AGENTS_ROW_ID };
    const data = leaderboardEfficiency([sample, hidden], [sample, hidden].map(row => ({ ...row, squad_id: "sq" })),
      new Set(["a"]), new Set(["sq"]));
    expect(data.squads.get("sq")?.speed).toBeCloseTo(100, 0);
    expect(data.agents.get(RESTRICTED_AGENTS_ROW_ID)?.speed).toBe(10);
    expect(data.members.get("sq/" + RESTRICTED_AGENTS_ROW_ID)?.count).toBe(1);
  });
});

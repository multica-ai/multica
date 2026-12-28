// @vitest-environment node
import { describe, expect, it } from "vitest";
import { FirstResultClaimSchema, GuidedProjectSchema, RuntimeTrialListSchema, RuntimeTrialSchema } from "./schemas";

describe("setup responses", () => {
  it("opens the first-result dialog only on an explicit grant", () => {
    expect(FirstResultClaimSchema.parse({ show: true }).show).toBe(true);
    expect(FirstResultClaimSchema.parse({ show: "true" }).show).toBe(false);
    expect(FirstResultClaimSchema.parse({}).show).toBe(false);
  });

  it("never reads an unknown trial status as passed", () => {
    expect(RuntimeTrialSchema.parse({ runtime_id: "rt-1", status: "probably", reason: 3 })).toMatchObject({
      status: "failed",
      reason: undefined,
      task_id: "",
    });
  });

  it("reads missing lists and projects as none", () => {
    expect(RuntimeTrialListSchema.parse({}).trials).toEqual([]);
    expect(GuidedProjectSchema.parse({}).project).toBeNull();
    expect(GuidedProjectSchema.safeParse({ project: "p1" }).success).toBe(false);
  });
});

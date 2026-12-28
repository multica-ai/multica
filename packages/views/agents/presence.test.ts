// @vitest-environment node
import { describe, expect, it } from "vitest";
import { AlertCircle, Circle, Clock, Loader2 } from "@multica/ui/icons";
import { workloadConfig } from "./presence";

describe("workloadConfig icons", () => {
  it("uses a neutral Circle icon for healthy idle agents instead of AlertCircle", () => {
    expect(workloadConfig.idle.icon).toBe(Circle);
    expect(workloadConfig.idle.icon).not.toBe(AlertCircle);
    expect(workloadConfig.idle.textClass).toBe("text-muted-foreground");
  });

  it("keeps distinct working and queued icons", () => {
    expect(workloadConfig.working.icon).toBe(Loader2);
    expect(workloadConfig.queued.icon).toBe(Clock);
  });
});

// @vitest-environment node

import { describe, expect, it } from "vitest";
import { opencodeRuntimeMode, withOpencodeRuntimeMode } from "./opencode-runtime-config";

describe("OpenCode runtime config", () => {
  it("reads optional mode IDs without a fixed build/plan allowlist", () => {
    expect(opencodeRuntimeMode({ mode: " reviewer " })).toBe("reviewer");
    expect(opencodeRuntimeMode({ mode: "plan" })).toBe("plan");
    for (const value of [undefined, null, {}, { mode: null }, { mode: false }]) {
      expect(opencodeRuntimeMode(value)).toBe("");
    }
  });

  it("updates or clears only mode without mutating cached configuration", () => {
    const original = { mode: "build", other: { keep: true } };
    expect(withOpencodeRuntimeMode(original, " plan ")).toEqual({ ...original, mode: "plan" });
    expect(withOpencodeRuntimeMode(original, " ")).toEqual({ other: { keep: true } });
    expect(original.mode).toBe("build");
  });
});

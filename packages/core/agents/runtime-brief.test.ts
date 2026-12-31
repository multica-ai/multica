// @vitest-environment node

import { describe, expect, it } from "vitest";
import { hasMinimalRuntimeBrief, withMinimalRuntimeBrief } from "./runtime-brief";

describe("hasMinimalRuntimeBrief", () => {
  it("is on only for the value the daemon reads", () => {
    expect(hasMinimalRuntimeBrief({ runtime_brief: "minimal" })).toBe(true);
    expect(hasMinimalRuntimeBrief({ runtime_brief: "full" })).toBe(false);
    expect(hasMinimalRuntimeBrief({ runtime_brief: true })).toBe(false);
    expect(hasMinimalRuntimeBrief({})).toBe(false);
  });

  it("is off for a missing or malformed runtime_config", () => {
    expect(hasMinimalRuntimeBrief(undefined)).toBe(false);
    expect(hasMinimalRuntimeBrief(null)).toBe(false);
    expect(hasMinimalRuntimeBrief("minimal")).toBe(false);
    expect(hasMinimalRuntimeBrief(["minimal"])).toBe(false);
  });
});

describe("withMinimalRuntimeBrief", () => {
  it("adds the key and keeps the other settings", () => {
    expect(
      withMinimalRuntimeBrief(
        { mode: "gateway", gateway: { host: "gw", token: "***" } },
        true,
      ),
    ).toEqual({
      mode: "gateway",
      gateway: { host: "gw", token: "***" },
      runtime_brief: "minimal",
    });
  });

  it("removes the key for the full brief", () => {
    expect(
      withMinimalRuntimeBrief({ mode: "local", runtime_brief: "minimal" }, false),
    ).toEqual({ mode: "local" });
    expect(withMinimalRuntimeBrief({ runtime_brief: "minimal" }, false)).toEqual({});
  });

  it("starts from an empty object when nothing usable is saved", () => {
    expect(withMinimalRuntimeBrief(undefined, true)).toEqual({
      runtime_brief: "minimal",
    });
    expect(withMinimalRuntimeBrief(null, false)).toEqual({});
  });

  it("does not change the object it was given", () => {
    const saved = { mode: "local" };
    withMinimalRuntimeBrief(saved, true);
    expect(saved).toEqual({ mode: "local" });
  });
});

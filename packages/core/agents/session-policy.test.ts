import { describe, expect, it } from "vitest";
import {
  parseAgentSessionPolicy,
  withAgentSessionPolicy,
} from "./session-policy";

describe("parseAgentSessionPolicy", () => {
  it("defaults missing, malformed, and unknown values to auto", () => {
    expect(parseAgentSessionPolicy(undefined)).toBe("auto");
    expect(parseAgentSessionPolicy({})).toBe("auto");
    expect(parseAgentSessionPolicy({ session_policy: "always" })).toBe("auto");
    expect(parseAgentSessionPolicy({ session_policy: true })).toBe("auto");
  });

  it("reads fresh and resume", () => {
    expect(parseAgentSessionPolicy({ session_policy: "fresh" })).toBe("fresh");
    expect(parseAgentSessionPolicy({ session_policy: "resume" })).toBe("resume");
  });
});

describe("withAgentSessionPolicy", () => {
  it("preserves provider-specific runtime_config keys", () => {
    expect(
      withAgentSessionPolicy(
        { mode: "gateway", gateway: { host: "gw.internal" } },
        "fresh",
      ),
    ).toEqual({
      mode: "gateway",
      gateway: { host: "gw.internal" },
      session_policy: "fresh",
    });
  });

  it("removes the field when reset to auto", () => {
    expect(withAgentSessionPolicy({ session_policy: "fresh", mode: "local" }, "auto")).toEqual({
      mode: "local",
    });
  });
});

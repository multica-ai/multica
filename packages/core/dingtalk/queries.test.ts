// @vitest-environment node

import { describe, expect, it } from "vitest";
import {
  dingtalkAgentGroupsOptions,
  dingtalkKeys,
} from "./queries";

describe("dingtalkAgentGroupsOptions", () => {
  it("separates each Agent detail cache from the admin workspace inventory and polls only while discovery is healthy", () => {
    const options = dingtalkAgentGroupsOptions("ws-1", "agent-1");
    expect(options.queryKey).toEqual(dingtalkKeys.agentGroups("ws-1", "agent-1"));
    expect(options.queryKey).not.toEqual(dingtalkKeys.groups("ws-1"));
    expect(options.enabled).toBe(true);
    expect(dingtalkAgentGroupsOptions("", "agent-1").enabled).toBe(false);
    expect(dingtalkAgentGroupsOptions("ws-1", "").enabled).toBe(false);

    const interval = options.refetchInterval;
    expect(typeof interval).toBe("function");
    if (typeof interval !== "function") return;
    expect(
      interval({
        state: {
          status: "success",
          data: { groups: [], group_discovery_supported: true },
        },
      } as never),
    ).toBe(5_000);
    expect(
      interval({
        state: {
          status: "success",
          data: { groups: [], group_discovery_supported: false },
        },
      } as never),
    ).toBe(false);
    expect(
      interval({
        state: {
          status: "success",
          data: { groups: [] },
        },
      } as never),
    ).toBe(false);
    expect(
      interval({
        state: {
          status: "success",
          data: { groups: [], group_discovery_supported: null },
        },
      } as never),
    ).toBe(false);
    expect(interval({ state: { status: "error" } } as never)).toBe(false);
  });
});

import { describe, expect, it } from "vitest";
import { CLI_TOOL_LARK_CLI, getRuntimeCLIToolStatus } from "./cli-tools";

describe("getRuntimeCLIToolStatus", () => {
  it("returns null for absent or legacy metadata", () => {
    expect(getRuntimeCLIToolStatus(null)).toBeNull();
    expect(getRuntimeCLIToolStatus({})).toBeNull();
    expect(getRuntimeCLIToolStatus({ cli_version: "0.6.4" })).toBeNull();
    expect(getRuntimeCLIToolStatus({ cli_tools: { "lark-cli": { status: "bogus" } } })).toBeNull();
  });

  it("parses valid lark-cli metadata entries", () => {
    expect(
      getRuntimeCLIToolStatus(
        {
          cli_tools: {
            [CLI_TOOL_LARK_CLI]: {
              status: "downloading",
              version: "v1.0.101",
              step: "npmmirror",
              source: "managed",
              updated_at: "2026-12-14T09:00:00Z",
            },
          },
        },
        CLI_TOOL_LARK_CLI,
      ),
    ).toEqual({
      status: "downloading",
      version: "v1.0.101",
      step: "npmmirror",
      source: "managed",
      error: undefined,
      updated_at: "2026-12-14T09:00:00Z",
    });
  });
});

import { describe, expect, it } from "vitest";
import {
  CLI_TOOL_LARK_CLI,
  CLI_TOOL_TIMEOUT_ERROR,
  getRuntimeCLIToolStatus,
  resolveRuntimeCLIToolStatus,
} from "./cli-tools";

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

  it("transitions stale queued or stalled downloading states into retryable failed", () => {
    const nowMs = Date.parse("2026-12-14T09:01:00Z");
    const fresh = resolveRuntimeCLIToolStatus(
      {
        cli_tools: {
          [CLI_TOOL_LARK_CLI]: {
            status: "downloading",
            step: "queued",
            updated_at: "2026-12-14T09:00:45Z",
          },
        },
      },
      CLI_TOOL_LARK_CLI,
      nowMs,
    );
    expect(fresh?.status).toBe("downloading");

    const staleQueued = resolveRuntimeCLIToolStatus(
      {
        cli_tools: {
          [CLI_TOOL_LARK_CLI]: {
            status: "downloading",
            step: "queued",
            updated_at: "2026-12-14T09:00:10Z",
          },
        },
      },
      CLI_TOOL_LARK_CLI,
      nowMs,
    );
    expect(staleQueued?.status).toBe("failed");
    expect(staleQueued?.error).toBe(CLI_TOOL_TIMEOUT_ERROR);
  });
});

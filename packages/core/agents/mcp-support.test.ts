import { describe, expect, it } from "vitest";

import {
  providerRuntimeMcpWinsNameClash,
  providerSupportsMcpConfig,
} from "./mcp-support";

describe("providerSupportsMcpConfig", () => {
  it("accepts a provider whose runtime consumes mcp_config", () => {
    expect(providerSupportsMcpConfig("areal")).toBe(true);
    expect(providerSupportsMcpConfig("claude")).toBe(true);
    expect(providerSupportsMcpConfig("devin")).toBe(true);
    expect(providerSupportsMcpConfig("zcode")).toBe(true);
    expect(providerSupportsMcpConfig("antigravity")).toBe(true);
  });
  it("rejects providers whose runtime ignores mcp_config", () => {
    expect(providerSupportsMcpConfig("copilot")).toBe(false);
    expect(providerSupportsMcpConfig("droid")).toBe(false);
    expect(providerSupportsMcpConfig("amp")).toBe(false);
    expect(providerSupportsMcpConfig("pi")).toBe(true);
    // ZeroClaw's ACP server never reads `params.mcpServers` — MCP lives in
    // ZeroClaw's own config-dir, so a value saved here could not be honoured.
    expect(providerSupportsMcpConfig("zeroclaw")).toBe(false);
    expect(providerSupportsMcpConfig(undefined)).toBe(false);
    expect(providerSupportsMcpConfig(null)).toBe(false);
  });
});

describe("providerRuntimeMcpWinsNameClash", () => {
  it("is true only for Antigravity", () => {
    expect(providerRuntimeMcpWinsNameClash("antigravity")).toBe(true);
    expect(providerRuntimeMcpWinsNameClash("claude")).toBe(false);
    expect(providerRuntimeMcpWinsNameClash(undefined)).toBe(false);
  });
});

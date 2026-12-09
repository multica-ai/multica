import { screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";

const apiMocks = vi.hoisted(() => ({
  listPersonalAccessTokens: vi.fn(),
  createPersonalAccessToken: vi.fn(),
  revokePersonalAccessToken: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({
  api: apiMocks,
}));

vi.mock("@multica/core/appearance", () => ({
  useReducedMotion: () => true,
}));

vi.mock("sonner", () => ({
  toast: {
    error: vi.fn(),
    success: vi.fn(),
  },
}));

import { TokensTab, isMcpOnlyToken } from "./tokens-tab";

describe("TokensTab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMocks.listPersonalAccessTokens.mockResolvedValue([
      {
        id: "tok-full",
        name: "My CLI",
        token_prefix: "mul_full",
        scopes: ["full"],
        expires_at: null,
        last_used_at: null,
        created_at: "2026-04-01T00:00:00Z",
      },
      {
        id: "tok-legacy",
        name: "Legacy CI",
        token_prefix: "mul_legc",
        expires_at: null,
        last_used_at: null,
        created_at: "2026-04-01T00:00:00Z",
      },
      {
        id: "tok-mcp",
        name: "Claude Code · Acme",
        token_prefix: "mul_mcp1",
        scopes: ["mcp:read", "mcp:write"],
        workspace_id: "ws-1",
        expires_at: null,
        last_used_at: null,
        created_at: "2026-04-02T00:00:00Z",
      },
    ]);
  });

  it("identifies MCP-only tokens accurately", () => {
    expect(isMcpOnlyToken({ scopes: ["mcp:read"] })).toBe(true);
    expect(isMcpOnlyToken({ scopes: ["mcp:read", "mcp:write"] })).toBe(true);
    expect(isMcpOnlyToken({ scopes: ["full"] })).toBe(false);
    expect(isMcpOnlyToken({ scopes: undefined })).toBe(false);
    expect(isMcpOnlyToken({ scopes: [] })).toBe(false);
  });

  it("shows regular API tokens and hides MCP-only connections", async () => {
    renderWithI18n(<TokensTab />);

    expect(await screen.findByText("My CLI")).toBeInTheDocument();
    expect(screen.getByText("Legacy CI")).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByText("Claude Code · Acme")).not.toBeInTheDocument();
    });
  });
});

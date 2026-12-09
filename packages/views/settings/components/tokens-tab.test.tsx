import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enSettings from "../../locales/en/settings.json";

const mockListTokens = vi.hoisted(() => vi.fn());
const mockCreateToken = vi.hoisted(() => vi.fn());
const mockRevokeToken = vi.hoisted(() => vi.fn());

vi.mock("@tanstack/react-query", () => ({
  useQuery: () => ({
    data: [
      { id: "ws-1", name: "Acme", slug: "acme" },
      { id: "ws-2", name: "Beta", slug: "beta" },
    ],
  }),
}));

vi.mock("@multica/core/workspace/queries", () => ({
  workspaceListOptions: () => ({ queryKey: ["workspaces"], queryFn: vi.fn() }),
}));

vi.mock("@multica/core/api", () => ({
  api: {
    getBaseUrl: () => "https://api.multica.ai",
    listPersonalAccessTokens: mockListTokens,
    createPersonalAccessToken: mockCreateToken,
    revokePersonalAccessToken: mockRevokeToken,
  },
}));

vi.mock("sonner", () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}));

import { TokensTab } from "./tokens-tab";

function renderTab() {
  return render(
    <I18nProvider locale="en" resources={{ en: { common: enCommon, settings: enSettings } }}>
      <TokensTab />
    </I18nProvider>,
  );
}

describe("TokensTab", () => {
  beforeEach(() => {
    mockListTokens.mockResolvedValue([
      {
        id: "tok-1",
        name: "Codex Local",
        token_prefix: "mul_codex123",
        scopes: ["mcp:read", "mcp:write"],
        workspace_id: "ws-1",
        workspace_slug: "acme",
        workspace_name: "Acme",
        expires_at: null,
        last_used_at: null,
        created_at: "2026-12-09T00:00:00Z",
      },
      {
        id: "tok-2",
        name: "Read Only Reader",
        token_prefix: "mul_ro123456",
        scopes: ["mcp:read"],
        workspace_id: null,
        expires_at: null,
        last_used_at: null,
        created_at: "2026-12-09T00:00:00Z",
      },
    ]);
    mockCreateToken.mockResolvedValue({
      id: "tok-3",
      name: "My MCP",
      token_prefix: "mul_new12345",
      scopes: ["mcp:read", "mcp:write"],
      workspace_id: "ws-1",
      workspace_slug: "acme",
      workspace_name: "Acme",
      expires_at: null,
      last_used_at: null,
      created_at: "2026-12-09T00:00:00Z",
      token: "mul_new12345_secret_value",
    });
  });

  afterEach(() => {
    vi.clearAllMocks();
  });

  it("displays scope and workspace badges for existing tokens", async () => {
    renderTab();
    await waitFor(() => {
      expect(screen.getByText("Codex Local")).toBeInTheDocument();
    });
    expect(screen.getByText("MCP Read & Write")).toBeInTheDocument();
    expect(screen.getByText("Acme")).toBeInTheDocument();
    expect(screen.getByText("MCP Read-only")).toBeInTheDocument();
  });

  it("creates a token and renders copyable MCP setup snippets for Claude Code, Codex, and Cursor", async () => {
    const user = userEvent.setup();
    renderTab();
    await waitFor(() => {
      expect(screen.getByText("Codex Local")).toBeInTheDocument();
    });

    await user.type(screen.getByPlaceholderText("Token name (e.g. My CLI)"), "My MCP");
    await user.click(screen.getByRole("button", { name: "Create" }));

    await waitFor(() => {
      expect(mockCreateToken).toHaveBeenCalledWith({
        name: "My MCP",
        expires_in_days: 90,
        scopes: ["full"],
        workspace_id: undefined,
      });
    });

    await waitFor(() => {
      expect(screen.getByText("Personal access token created")).toBeInTheDocument();
    });

    // Switch to Claude Code tab and verify workspace-scoped URL + Bearer token snippet
    await user.click(screen.getByRole("tab", { name: "Claude Code" }));
    expect(
      screen.getByText(/claude mcp add --transport http multica https:\/\/api\.multica\.ai\/w\/acme\/mcp/),
    ).toBeInTheDocument();

    // Switch to Codex tab and verify TOML snippet
    await user.click(screen.getByRole("tab", { name: "Codex" }));
    expect(screen.getByText(/\[mcp_servers\.multica\]/)).toBeInTheDocument();

    // Switch to Cursor tab and verify JSON snippet
    await user.click(screen.getByRole("tab", { name: "Cursor" }));
    expect(screen.getByText(/"mcpServers"/)).toBeInTheDocument();
  });
});

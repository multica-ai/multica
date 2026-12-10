import type { ReactNode } from "react";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";

const apiMocks = vi.hoisted(() => ({
  getBaseUrl: vi.fn(() => "https://api.multica.ai"),
  listPersonalAccessTokens: vi.fn(),
  createPersonalAccessToken: vi.fn(),
  revokePersonalAccessToken: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({
  api: apiMocks,
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", name: "Acme", slug: "acme" }),
}));

vi.mock("@multica/core/workspace/queries", () => ({
  workspaceListOptions: () => ({
    queryKey: ["workspaces"],
    queryFn: async () => [
      { id: "ws-1", name: "Acme", slug: "acme" },
      { id: "ws-2", name: "Beta", slug: "beta" },
    ],
  }),
}));

vi.mock("sonner", () => ({
  toast: {
    error: vi.fn(),
    success: vi.fn(),
  },
}));

import { MulticaMcpTab, buildCursorDeepLink } from "./multica-mcp-tab";

function renderTab() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const Wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  );
  return renderWithI18n(
    <Wrapper>
      <MulticaMcpTab />
    </Wrapper>,
  );
}

describe("MulticaMcpTab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMocks.getBaseUrl.mockReturnValue("https://api.multica.ai");
    apiMocks.listPersonalAccessTokens.mockResolvedValue([
      {
        id: "tok-full",
        name: "Regular CLI PAT",
        token_prefix: "mul_full",
        scopes: ["full"],
        expires_at: null,
        last_used_at: null,
        created_at: "2026-04-01T00:00:00Z",
      },
      {
        id: "tok-existing-mcp",
        name: "Codex · Acme",
        token_prefix: "mul_mcp0",
        scopes: ["mcp:read"],
        workspace_id: "ws-1",
        expires_at: null,
        last_used_at: null,
        created_at: "2026-04-02T00:00:00Z",
      },
    ]);
  });

  it("displays only MCP connections and hides full-access API tokens", async () => {
    renderTab();

    expect(await screen.findByText("Codex · Acme")).toBeInTheDocument();
    expect(screen.queryByText("Regular CLI PAT")).not.toBeInTheDocument();
    expect(screen.getByText("https://api.multica.ai/w/acme/mcp")).toBeInTheDocument();
  });

  it("connects Claude Code in place without a token form or modal", async () => {
    apiMocks.createPersonalAccessToken.mockResolvedValueOnce({
      id: "tok-claude",
      name: "Claude Code · Acme",
      token: "mul_secret_claude_token",
      token_prefix: "mul_secr",
      scopes: ["mcp:read", "mcp:write"],
      workspace_id: "ws-1",
      expires_at: null,
      last_used_at: null,
      created_at: "2026-04-10T00:00:00Z",
    });
    apiMocks.listPersonalAccessTokens
      .mockResolvedValueOnce([])
      .mockResolvedValueOnce([
        {
          id: "tok-claude",
          name: "Claude Code · Acme",
          token_prefix: "mul_secr",
          scopes: ["mcp:read", "mcp:write"],
          workspace_id: "ws-1",
          expires_at: null,
          last_used_at: null,
          created_at: "2026-04-10T00:00:00Z",
        },
      ]);

    renderTab();
    await screen.findByText("No external clients connected yet.");

    fireEvent.click(screen.getByRole("button", { name: "Connect" }));

    await waitFor(() => {
      expect(apiMocks.createPersonalAccessToken).toHaveBeenCalledWith({
        name: "Claude Code · Acme",
        scopes: ["mcp:read", "mcp:write"],
        workspace_id: "ws-1",
      });
    });

    const snippet = await screen.findByText(
      /claude mcp add --transport http multica https:\/\/api\.multica\.ai\/w\/acme\/mcp --header "Authorization: Bearer mul_secret_claude_token"/,
    );
    expect(snippet).toBeInTheDocument();
    expect(screen.getByText("Claude Code · Acme")).toBeInTheDocument();
  });

  it("shows Cursor JSON snippet and deep-link after connecting Cursor", async () => {
    apiMocks.createPersonalAccessToken.mockResolvedValueOnce({
      id: "tok-cursor",
      name: "Cursor · Acme",
      token: "mul_cursor_secret",
      token_prefix: "mul_curs",
      scopes: ["mcp:read", "mcp:write"],
      workspace_id: "ws-1",
      expires_at: null,
      last_used_at: null,
      created_at: "2026-04-10T00:00:00Z",
    });

    renderTab();
    await screen.findByText("Codex · Acme");

    fireEvent.click(screen.getByRole("tab", { name: "Cursor" }));
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));

    const link = await screen.findByRole("link", { name: "Add to Cursor" });
    expect(link).toHaveAttribute(
      "href",
      buildCursorDeepLink("https://api.multica.ai/w/acme/mcp", "mul_cursor_secret"),
    );
    expect(screen.getByText(/Bearer mul_cursor_secret/)).toBeInTheDocument();
  });

  it("shows keyless CLI command directly on the CLI tab", async () => {
    renderTab();
    await screen.findByText("Codex · Acme");

    fireEvent.click(screen.getByRole("tab", { name: "CLI" }));

    expect(screen.getByText("multica mcp --workspace acme")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Connect" })).not.toBeInTheDocument();
  });

  it("disconnects a client via confirmation dialog", async () => {
    apiMocks.revokePersonalAccessToken.mockResolvedValueOnce(undefined);

    renderTab();
    await screen.findByText("Codex · Acme");

    fireEvent.click(screen.getByRole("button", { name: "Disconnect" }));
    const confirmButtons = await screen.findAllByRole("button", { name: "Disconnect" });
    fireEvent.click(confirmButtons[confirmButtons.length - 1]!);

    await waitFor(() => {
      expect(apiMocks.revokePersonalAccessToken).toHaveBeenCalledWith("tok-existing-mcp");
    });
    await waitFor(() => {
      expect(screen.queryByText("Codex · Acme")).not.toBeInTheDocument();
    });
  });
});

import type { ReactNode } from "react";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";

const apiMocks = vi.hoisted(() => ({
  getBaseUrl: vi.fn(() => "https://api.multica.ai"),
  listMcpOAuthGrants: vi.fn(),
  revokeMcpOAuthGrant: vi.fn(),
  listPersonalAccessTokens: vi.fn(),
  createPersonalAccessToken: vi.fn(),
  revokePersonalAccessToken: vi.fn(),
  listMcpAuditLogs: vi.fn(),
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
    apiMocks.listMcpOAuthGrants.mockResolvedValue([
      {
        id: "grant-cursor",
        client_id: "moc_cursor",
        client_name: "Cursor",
        workspace_id: "ws-1",
        workspace_name: "Acme",
        workspace_slug: "acme",
        scopes: ["mcp:read", "mcp:write"],
        last_used_at: "2026-04-10T00:00:00Z",
        created_at: "2026-04-09T00:00:00Z",
      },
    ]);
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
    apiMocks.listMcpAuditLogs.mockResolvedValue({
      items: [
        {
          id: "aud-1",
          workspace_id: "ws-1",
          user_id: "user-1",
          user_name: "Alex",
          auth_type: "oauth",
          client_name: "OpenCode",
          method: "tools/call",
          target: "list_issues",
          status: "ok",
          duration_ms: 42,
          created_at: "2026-04-10T10:00:00Z",
        },
        {
          id: "aud-2",
          workspace_id: "ws-1",
          user_id: "user-1",
          user_name: "Alex",
          auth_type: "pat",
          client_name: "CI Script",
          method: "tools/call",
          target: "create_issue",
          status: "scope_denied",
          error_code: "scope_denied",
          error_message: 'tool "create_issue" requires mcp:write scope',
          duration_ms: 3,
          created_at: "2026-04-10T09:58:00Z",
        },
      ],
      total: 2,
      has_more: false,
      next_cursor: null,
      clients: ["CI Script", "OpenCode"],
      can_view_workspace: true,
      retention_days: 30,
    });
  });

  it("pins universal MCP endpoint URL first, defaults quick setup to Generic JSON, and merges OAuth + MCP PAT connections", async () => {
    renderTab();

    expect(
      screen.getByText("https://api.multica.ai/w/acme/mcp"),
    ).toBeInTheDocument();
    expect(screen.getByText(/"mcpServers"/)).toBeInTheDocument();
    expect(await screen.findByText("Cursor")).toBeInTheDocument();
    expect(screen.getByText("Codex · Acme")).toBeInTheDocument();
    expect(screen.queryByText("Regular CLI PAT")).not.toBeInTheDocument();
    expect(screen.getByText("OAuth 2.1")).toBeInTheDocument();
    expect(screen.getByText("Static token")).toBeInTheDocument();
  });

  it("shows zero-secret Cursor JSON snippet and deep-link without generating a PAT", async () => {
    renderTab();
    await screen.findByText("Cursor");

    fireEvent.click(screen.getByRole("tab", { name: "Cursor" }));

    const link = screen.getByRole("link", { name: "Add to Cursor" });
    expect(link).toHaveAttribute(
      "href",
      buildCursorDeepLink("https://api.multica.ai/w/acme/mcp"),
    );
    expect(apiMocks.createPersonalAccessToken).not.toHaveBeenCalled();
  });

  it("provisions a static PAT when the headless fallback is expanded on Claude Code", async () => {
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

    renderTab();
    await screen.findByText("Cursor");

    fireEvent.click(screen.getByRole("tab", { name: "Claude Code" }));
    fireEvent.click(
      screen.getByRole("button", {
        name: /Headless or script environment\? Use a static token/i,
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Connect" }));

    await waitFor(() => {
      expect(apiMocks.createPersonalAccessToken).toHaveBeenCalledWith({
        name: "Claude Code · Acme",
        scopes: ["mcp:read", "mcp:write"],
        workspace_id: "ws-1",
      });
    });

    expect(
      await screen.findByText(
        /claude mcp add --transport http multica https:\/\/api\.multica\.ai\/w\/acme\/mcp --header "Authorization: Bearer mul_secret_claude_token"/,
      ),
    ).toBeInTheDocument();
  });

  it("shows keyless CLI command directly on the CLI (stdio) tab", async () => {
    renderTab();
    await screen.findByText("Cursor");

    fireEvent.click(screen.getByRole("tab", { name: "CLI (stdio)" }));

    expect(screen.getByText("multica mcp --workspace acme")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /Use a static token/i }),
    ).not.toBeInTheDocument();
  });

  it("disconnects an OAuth grant via revokeMcpOAuthGrant", async () => {
    apiMocks.revokeMcpOAuthGrant.mockResolvedValueOnce(undefined);
    apiMocks.listPersonalAccessTokens.mockResolvedValueOnce([]);

    renderTab();
    await screen.findByText("Cursor");

    fireEvent.click(screen.getByRole("button", { name: "Disconnect" }));
    const confirmButtons = await screen.findAllByRole("button", {
      name: "Disconnect",
    });
    fireEvent.click(confirmButtons[confirmButtons.length - 1]!);

    await waitFor(() => {
      expect(apiMocks.revokeMcpOAuthGrant).toHaveBeenCalledWith("grant-cursor");
    });
    await waitFor(() => {
      expect(
        screen.getByText("No external clients connected yet."),
      ).toBeInTheDocument();
    });
  });

  it("disconnects a static PAT via revokePersonalAccessToken", async () => {
    apiMocks.revokePersonalAccessToken.mockResolvedValueOnce(undefined);
    apiMocks.listMcpOAuthGrants.mockResolvedValueOnce([]);

    renderTab();
    await screen.findByText("Codex · Acme");

    fireEvent.click(screen.getByRole("button", { name: "Disconnect" }));
    const confirmButtons = await screen.findAllByRole("button", {
      name: "Disconnect",
    });
    fireEvent.click(confirmButtons[confirmButtons.length - 1]!);

    await waitFor(() => {
      expect(apiMocks.revokePersonalAccessToken).toHaveBeenCalledWith(
        "tok-existing-mcp",
      );
    });
  });

  it("renders audit log view, expands diagnostic details, and toggles workspace scope for owners/admins", async () => {
    renderTab();
    const auditTab = await screen.findByRole("tab", { name: /Audit log/i });
    expect(auditTab).toHaveTextContent("2");

    fireEvent.click(auditTab);

    expect(await screen.findByText("OpenCode")).toBeInTheDocument();
    expect(screen.getByText("list_issues")).toBeInTheDocument();
    expect(screen.getByText("create_issue")).toBeInTheDocument();

    // Expand the scope_denied row
    fireEvent.click(screen.getByText("create_issue"));
    expect(
      screen.getByText('tool "create_issue" requires mcp:write scope'),
    ).toBeInTheDocument();
    expect(
      screen.getByText("Request and response payloads are not persisted."),
    ).toBeInTheDocument();

    // Toggle to workspace scope
    fireEvent.click(screen.getByRole("button", { name: "Workspace" }));
    await waitFor(() => {
      expect(apiMocks.listMcpAuditLogs).toHaveBeenCalledWith(
        expect.objectContaining({ scope: "workspace" }),
      );
    });
  });

  it("hides workspace scope toggle when user is not an owner or admin", async () => {
    apiMocks.listMcpAuditLogs.mockResolvedValueOnce({
      items: [],
      total: 0,
      has_more: false,
      next_cursor: null,
      clients: [],
      can_view_workspace: false,
      retention_days: 30,
    });

    renderTab();
    const auditTab = await screen.findByRole("tab", { name: /Audit log/i });
    fireEvent.click(auditTab);

    expect(
      await screen.findByText("No MCP invocations recorded yet."),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Workspace" }),
    ).not.toBeInTheDocument();
  });
});

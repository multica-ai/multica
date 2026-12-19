import type { ReactNode } from "react";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";

const apiMocks = vi.hoisted(() => ({
  getBaseUrl: vi.fn(() => "https://api.multica.ai"),
  listMcpOAuthGrants: vi.fn(),
  revokeMcpOAuthGrant: vi.fn(),
  listMcpCallLogs: vi.fn(),
  listPersonalAccessTokens: vi.fn(),
  createPersonalAccessToken: vi.fn(),
  revokePersonalAccessToken: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({
  api: apiMocks,
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useCurrentWorkspace: () => ({ id: "ws-1", name: "Acme", slug: "acme" }),
  };
});

vi.mock("../../navigation", () => ({
  AppLink: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
  useOptionalNavigation: () => null,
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
    apiMocks.listMcpCallLogs.mockResolvedValue({
      logs: [],
      clients: [],
      has_more: false,
    });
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
  });

  it("pins the universal MCP endpoint URL, defaults quick setup to Generic JSON, and merges OAuth + MCP PAT connections", async () => {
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

    fireEvent.click(screen.getByRole("tab", { name: "Claude Code" }));
    expect(
      screen.getByText(
        "claude mcp add --transport http multica https://api.multica.ai/w/acme/mcp",
      ),
    ).toBeInTheDocument();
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

  it("provisions a static PAT when the headless fallback is expanded", async () => {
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

  it("switches to the Logs view, filters writes/failures, and expands comment log details", async () => {
    apiMocks.listMcpCallLogs.mockResolvedValue({
      logs: [
        {
          id: "log-1",
          workspace_id: "ws-1",
          user_id: "u-1",
          auth_type: "pat",
          token_name: "Claude Code · Acme",
          token_prefix: "mul_9f2a",
          client_name: "Claude Code",
          tool_name: "add_comment",
          action_kind: "write",
          status: "ok",
          duration_ms: 42,
          target_type: "comment",
          target_id: "comment-uuid-1",
          issue_id: "issue-uuid-1",
          issue_identifier: "ACM-42",
          summary: "Posted from Claude Code via MCP",
          idempotency_key: "idem-1",
          created_at: "2026-04-10T10:00:00Z",
        },
        {
          id: "log-2",
          workspace_id: "ws-1",
          user_id: "u-1",
          auth_type: "pat",
          token_name: "Cursor · Acme",
          token_prefix: "mul_ro01",
          client_name: "Cursor",
          tool_name: "add_comment",
          action_kind: "write",
          status: "denied",
          error_message: 'tool "add_comment" requires mcp:write scope; this token is read-only',
          duration_ms: 3,
          target_type: "comment",
          issue_identifier: "ACM-42",
          created_at: "2026-04-10T09:50:00Z",
        },
      ],
      clients: ["Claude Code · Acme", "Cursor · Acme"],
      has_more: false,
    });

    renderTab();
    await screen.findByText("Cursor");

    fireEvent.click(screen.getByRole("tab", { name: "Logs" }));

    expect(await screen.findByText("Posted from Claude Code via MCP")).toBeInTheDocument();
    expect(
      screen.getByText(/requires mcp:write scope; this token is read-only/),
    ).toBeInTheDocument();

    const targetLinks = screen.getAllByRole("link", { name: /ACM-42/ });
    expect(targetLinks[0]).toHaveAttribute("href", "/acme/issues/ACM-42#comment-comment-uuid-1");

    // Expand the first log row and verify idempotency key & token prefix details appear.
    fireEvent.click(screen.getByText("Posted from Claude Code via MCP"));
    expect(screen.getByText("idem-1")).toBeInTheDocument();
    expect(screen.getByText("mul_9f2a…")).toBeInTheDocument();

    // Filter by Writes and verify API receives action="write".
    fireEvent.click(screen.getByRole("button", { name: "Writes" }));
    await waitFor(() => {
      expect(apiMocks.listMcpCallLogs).toHaveBeenCalledWith({
        limit: 50,
        action: "write",
      });
    });

    // Filter by Failed and verify API receives status="failed".
    fireEvent.click(screen.getByRole("button", { name: "Failed" }));
    await waitFor(() => {
      expect(apiMocks.listMcpCallLogs).toHaveBeenCalledWith({
        limit: 50,
        status: "failed",
      });
    });

    // Regular member does not see the workspace scope toggle.
    expect(screen.queryByRole("button", { name: "Workspace" })).not.toBeInTheDocument();
  });

  it("keeps client options while paging and reloads them on refresh", async () => {
    const log = {
      id: "first",
      client_name: "Editor",
      tool_name: "get_issue",
      action_kind: "read",
      status: "ok",
      summary: "First call",
      created_at: "2026-04-10T10:00:00Z",
    };
    apiMocks.listMcpCallLogs
      .mockResolvedValueOnce({ logs: [log], clients: ["Editor"], has_more: true, next_cursor: "older" })
      .mockResolvedValueOnce({
        logs: [{ ...log, id: "second", summary: "Older call" }],
        clients: [],
        has_more: false,
      });

    renderTab();
    await screen.findByText("Cursor");
    fireEvent.click(screen.getByRole("tab", { name: "Logs" }));
    fireEvent.click(await screen.findByRole("button", { name: "Load more" }));
    expect(await screen.findByText("Older call")).toBeInTheDocument();
    expect(screen.getByText("First call")).toBeInTheDocument();
    expect(apiMocks.listMcpCallLogs).toHaveBeenLastCalledWith({
      limit: 50,
      before: "older",
      include_clients: false,
    });
    expect(screen.getByLabelText("Filter by client")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => expect(screen.queryByLabelText("Filter by client")).not.toBeInTheDocument());
    expect(apiMocks.listMcpCallLogs).toHaveBeenLastCalledWith({ limit: 50 });
  });

  it("ignores late workspace options after switching back to Mine", async () => {
    const mine = { logs: [], clients: [], has_more: false, can_view_workspace: true };
    let finishWorkspace!: () => void;
    const pending = new Promise((resolve) => {
      finishWorkspace = () => resolve({ ...mine, clients: ["Team editor"] });
    });
    apiMocks.listMcpCallLogs
      .mockResolvedValueOnce(mine)
      .mockReturnValueOnce(pending)
      .mockResolvedValueOnce(mine);

    renderTab();
    await screen.findByText("Cursor");
    fireEvent.click(screen.getByRole("tab", { name: "Logs" }));
    fireEvent.click(await screen.findByRole("button", { name: "Workspace" }));
    expect(apiMocks.listMcpCallLogs).toHaveBeenLastCalledWith({ limit: 50, scope: "workspace" });
    fireEvent.click(screen.getByRole("button", { name: "Mine" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Refresh" })).toBeEnabled());
    await act(async () => {
      finishWorkspace();
      await pending;
    });
    expect(screen.queryByLabelText("Filter by client")).not.toBeInTheDocument();
  });

  it("shows workspace scope toggle for owners/admins and renders resource reads with caller names", async () => {
    apiMocks.listMcpCallLogs.mockResolvedValue({
      logs: [
        {
          id: "log-res-1",
          workspace_id: "ws-1",
          user_id: "u-2",
          user_name: "Alice",
          auth_type: "oauth",
          token_name: "",
          token_prefix: "moa_1234",
          client_name: "Claude Code",
          tool_name: "resources/read",
          action_kind: "read",
          status: "ok",
          duration_ms: 12,
          target_type: "resource",
          target_id: "multica://issues/ACM-42",
          created_at: "2026-04-10T10:05:00Z",
        },
      ],
      clients: ["Claude Code"],
      has_more: false,
      can_view_workspace: true,
    });

    renderTab();
    await screen.findByText("Cursor");

    fireEvent.click(screen.getByRole("tab", { name: "Logs" }));

    expect(await screen.findByText("Read resource")).toBeInTheDocument();
    expect(screen.getByText("multica://issues/ACM-42")).toBeInTheDocument();

    const workspaceBtn = screen.getByRole("button", { name: "Workspace" });
    fireEvent.click(workspaceBtn);

    await waitFor(() => {
      expect(apiMocks.listMcpCallLogs).toHaveBeenCalledWith({
        limit: 50,
        scope: "workspace",
      });
    });
    expect(screen.getByText("Alice")).toBeInTheDocument();
  });
});

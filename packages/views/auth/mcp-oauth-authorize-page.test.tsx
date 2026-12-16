import type { ReactNode } from "react";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../test/i18n";

const apiMocks = vi.hoisted(() => ({
  getMcpOAuthClientInfo: vi.fn(),
  authorizeMcpOAuth: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({
  api: apiMocks,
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

import {
  McpOAuthAuthorizePage,
  buildDenyRedirectUrl,
  type McpOAuthAuthorizeParams,
} from "./mcp-oauth-authorize-page";

const BASE_PARAMS: McpOAuthAuthorizeParams = {
  clientId: "moc_test_client",
  redirectUri: "http://127.0.0.1:54321/callback",
  responseType: "code",
  codeChallenge: "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM",
  codeChallengeMethod: "S256",
  state: "state-xyz",
  scope: "mcp:read mcp:write",
  resource: "https://api.multica.ai/w/acme/mcp",
};

function renderPage(
  overrides: Partial<McpOAuthAuthorizeParams> = {},
  onRedirect = vi.fn(),
  onSwitchAccount = vi.fn(),
) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const Wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  );
  renderWithI18n(
    <Wrapper>
      <McpOAuthAuthorizePage
        email="user@example.com"
        params={{ ...BASE_PARAMS, ...overrides }}
        onSwitchAccount={onSwitchAccount}
        onRedirect={onRedirect}
      />
    </Wrapper>,
  );
  return { onRedirect, onSwitchAccount };
}

describe("McpOAuthAuthorizePage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMocks.getMcpOAuthClientInfo.mockResolvedValue({
      client_id: "moc_test_client",
      client_name: "Cursor",
      client_uri: "",
      redirect_uri: "http://127.0.0.1:54321/callback",
      redirect_host: "http://127.0.0.1:54321/callback",
      locked_workspace_slug: "acme",
      requested_scopes: ["mcp:read", "mcp:write"],
    });
  });

  it("locks workspace when endpoint is workspace-scoped and approves with chosen access", async () => {
    apiMocks.authorizeMcpOAuth.mockResolvedValueOnce({
      redirect_to: "http://127.0.0.1:54321/callback?code=mocd_123&state=state-xyz",
    });

    const { onRedirect } = renderPage();

    expect(
      await screen.findByText("Authorize Cursor to access Multica"),
    ).toBeInTheDocument();
    expect(screen.getByTestId("oauth-locked-workspace")).toHaveTextContent("Acme");
    expect(screen.getByTestId("oauth-redirect-host")).toHaveTextContent(
      "http://127.0.0.1:54321/callback",
    );

    fireEvent.click(screen.getByRole("radio", { name: /Read-only/i }));
    fireEvent.click(screen.getByRole("button", { name: "Allow access" }));

    await waitFor(() => {
      expect(apiMocks.authorizeMcpOAuth).toHaveBeenCalledWith({
        client_id: "moc_test_client",
        redirect_uri: "http://127.0.0.1:54321/callback",
        code_challenge: BASE_PARAMS.codeChallenge,
        code_challenge_method: "S256",
        state: "state-xyz",
        workspace_id: "ws-1",
        access: "ro",
        resource: BASE_PARAMS.resource,
      });
    });
    expect(onRedirect).toHaveBeenCalledWith(
      "http://127.0.0.1:54321/callback?code=mocd_123&state=state-xyz",
    );
  });

  it("redirects with access_denied when cancelled", async () => {
    const { onRedirect } = renderPage();
    await screen.findByText("Authorize Cursor to access Multica");

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

    expect(onRedirect).toHaveBeenCalledWith(
      buildDenyRedirectUrl(BASE_PARAMS.redirectUri, BASE_PARAMS.state),
    );
  });

  it("submits the selected workspace for the global MCP endpoint", async () => {
    apiMocks.getMcpOAuthClientInfo.mockResolvedValueOnce({
      client_id: "moc_test_client",
      client_name: "Gemini",
      client_uri: "",
      redirect_uri: BASE_PARAMS.redirectUri,
      redirect_host: BASE_PARAMS.redirectUri,
      locked_workspace_slug: "",
      requested_scopes: ["mcp:read"],
    });
    apiMocks.authorizeMcpOAuth.mockResolvedValueOnce({ redirect_to: "https://callback.test/?code=ok" });

    renderPage({ resource: "https://api.multica.ai/mcp" });
    await screen.findByText("Authorize Gemini to access Multica");

    const user = userEvent.setup();
    await user.click(screen.getByRole("combobox", { name: "Workspace" }));
    await user.click(await screen.findByRole("option", { name: "Beta" }));
    await waitFor(() =>
      expect(screen.getByRole("combobox", { name: "Workspace" })).toHaveTextContent("Beta"),
    );
    fireEvent.click(screen.getByRole("button", { name: "Allow access" }));

    await waitFor(() => {
      expect(apiMocks.authorizeMcpOAuth).toHaveBeenCalledWith(expect.objectContaining({
        workspace_ids: ["ws-2"],
        all_workspaces: false,
      }));
    });
  });

  it("shows an error without fetching when PKCE S256 is missing", async () => {
    renderPage({ codeChallenge: "", codeChallengeMethod: "plain" });

    expect(await screen.findByText("Unable to authorize client")).toBeInTheDocument();
    expect(apiMocks.getMcpOAuthClientInfo).not.toHaveBeenCalled();
  });
});

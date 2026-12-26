import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { PersonalAccessToken } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";

const apiMock = vi.hoisted(() => ({
  listPersonalAccessTokens: vi.fn(),
  createPersonalAccessToken: vi.fn(),
  revokePersonalAccessToken: vi.fn(),
}));
const copyTextMock = vi.hoisted(() => vi.fn());
const toastMock = vi.hoisted(() => ({
  success: vi.fn(),
  error: vi.fn(),
}));

let reducedMotion = false;
vi.mock("@multica/core/appearance", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/appearance")>()),
  useReducedMotion: () => reducedMotion,
}));

vi.mock("@multica/core/api", () => ({
  api: apiMock,
}));

vi.mock("@multica/ui/lib/clipboard", () => ({
  copyText: copyTextMock,
}));

vi.mock("sonner", () => ({
  toast: toastMock,
}));

// react-qr-code renders an <svg> that jsdom does not need; a stub keeps the
// assertion on "the QR is showing" rather than on its pixels.
vi.mock("react-qr-code", () => ({
  QRCode: ({ value }: { value: string }) => (
    <div data-testid="token-qr" data-value={value} />
  ),
}));

// The signed-in account, in the auth store's callable-plus-getState shape.
const authState: { user: { id: string; email: string } | null } = {
  user: { id: "user-a", email: "hazem@example.com" },
};
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector: (s: typeof authState) => unknown) => selector(authState),
    { getState: () => authState },
  ),
}));

import { TokensTab, isMcpOnlyToken } from "./tokens-tab";

const EXISTING_TOKEN: PersonalAccessToken = {
  id: "tok-1",
  name: "Existing CLI",
  token_prefix: "mul_abc1",
  expires_at: null,
  last_used_at: null,
  created_at: "2026-10-01T00:00:00Z",
};

const CREATED_TOKEN = {
  id: "tok-2",
  name: "Deploy Bot",
  token_prefix: "mul_new2",
  expires_at: "2027-01-01T00:00:00Z",
  last_used_at: null,
  created_at: "2026-12-01T00:00:00Z",
  token: "mul_new2_secret_plaintext_value",
};

describe("TokensTab inline creation & convergence flow", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    reducedMotion = false;
    copyTextMock.mockResolvedValue(true);
    apiMock.listPersonalAccessTokens.mockResolvedValue([EXISTING_TOKEN]);
    apiMock.createPersonalAccessToken.mockResolvedValue(CREATED_TOKEN);
    apiMock.revokePersonalAccessToken.mockResolvedValue(undefined);
  });

  it("expands Usage help via Collapsible instead of native details", async () => {
    const user = userEvent.setup();
    const { container } = renderWithI18n(<TokensTab />);

    expect(container.querySelector("details")).toBeNull();
    const trigger = screen.getByRole("button", { name: "Usage" });
    expect(trigger).toHaveAttribute("aria-expanded", "false");

    await user.click(trigger);
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText(/Personal access tokens allow the CLI/)).toBeInTheDocument();
  });

  it("reveals a newly created token inline, copies it, and collapses into a masked row on Done", async () => {
    const user = userEvent.setup();
    apiMock.listPersonalAccessTokens
      .mockResolvedValueOnce([EXISTING_TOKEN])
      .mockResolvedValueOnce([
        {
          id: CREATED_TOKEN.id,
          name: CREATED_TOKEN.name,
          token_prefix: CREATED_TOKEN.token_prefix,
          expires_at: CREATED_TOKEN.expires_at,
          last_used_at: CREATED_TOKEN.last_used_at,
          created_at: CREATED_TOKEN.created_at,
        },
        EXISTING_TOKEN,
      ]);

    const { container } = renderWithI18n(<TokensTab />);
    expect(await screen.findByText("Existing CLI")).toBeInTheDocument();

    await user.type(screen.getByLabelText(/Token name/i), "Deploy Bot");
    await user.click(screen.getByRole("button", { name: "Create" }));

    // Revealed inline inside the token's own card (no modal dialog).
    expect(await screen.findByText(CREATED_TOKEN.token)).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    const revealedRow = container.querySelector("[data-slot='token-row'][data-revealed='true']");
    expect(revealedRow).not.toBeNull();

    // Copy token triggers clipboard and success border feedback.
    await user.click(screen.getByRole("button", { name: "Copy token" }));
    expect(copyTextMock).toHaveBeenCalledWith(CREATED_TOKEN.token);
    expect(container.querySelector("[data-slot='token-plaintext']")).toHaveClass("border-success/50");

    // Done stays disabled until the user confirms they stored the token.
    const doneButton = screen.getByRole("button", { name: "Done" });
    expect(doneButton).toBeDisabled();
    await user.click(screen.getByRole("checkbox"));
    expect(doneButton).toBeEnabled();

    await user.click(doneButton);

    // Inline reveal collapses and the row settles as a masked row with Revoke action.
    await waitFor(() => {
      expect(screen.queryByText(CREATED_TOKEN.token)).not.toBeInTheDocument();
    });
    expect(screen.getByText("Deploy Bot")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Revoke Deploy Bot" })).toBeInTheDocument();
  });

  it("collapses immediately under reduced motion and removes revoked rows cleanly", async () => {
    reducedMotion = true;
    const user = userEvent.setup();
    apiMock.listPersonalAccessTokens
      .mockResolvedValueOnce([EXISTING_TOKEN])
      .mockResolvedValueOnce([]);

    renderWithI18n(<TokensTab />);
    expect(await screen.findByText("Existing CLI")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Revoke Existing CLI" }));
    const confirmBtn = await screen.findByRole("button", { name: "Revoke" });
    await user.click(confirmBtn);

    await waitFor(() => {
      expect(apiMock.revokePersonalAccessToken).toHaveBeenCalledWith("tok-1");
      expect(screen.queryByText("Existing CLI")).not.toBeInTheDocument();
    });
    expect(screen.getByText("No API tokens yet.")).toBeInTheDocument();
  });

  it("identifies MCP-only tokens accurately and hides them from the API tokens list", async () => {
    expect(isMcpOnlyToken({ scopes: ["mcp:read"] })).toBe(true);
    expect(isMcpOnlyToken({ scopes: ["mcp:read", "mcp:write"] })).toBe(true);
    expect(isMcpOnlyToken({ scopes: ["full"] })).toBe(false);
    expect(isMcpOnlyToken({ scopes: undefined })).toBe(false);
    expect(isMcpOnlyToken({ scopes: [] })).toBe(false);

    apiMock.listPersonalAccessTokens.mockResolvedValueOnce([
      EXISTING_TOKEN,
      {
        id: "tok-mcp",
        name: "Claude Code · Acme",
        token_prefix: "mul_mcp1",
        scopes: ["mcp:read", "mcp:write"],
        workspace_id: "ws-1",
        expires_at: null,
        last_used_at: null,
        created_at: "2026-10-02T00:00:00Z",
      },
    ]);

    renderWithI18n(<TokensTab />);
    expect(await screen.findByText("Existing CLI")).toBeInTheDocument();
    expect(screen.queryByText("Claude Code · Acme")).not.toBeInTheDocument();
  });

  it("shows a scannable QR encoding the account and the one-time token, hidden after dismissal", async () => {
    const user = userEvent.setup();
    apiMock.listPersonalAccessTokens
      .mockResolvedValueOnce([EXISTING_TOKEN])
      .mockResolvedValueOnce([
        {
          id: CREATED_TOKEN.id,
          name: CREATED_TOKEN.name,
          token_prefix: CREATED_TOKEN.token_prefix,
          expires_at: CREATED_TOKEN.expires_at,
          last_used_at: CREATED_TOKEN.last_used_at,
          created_at: CREATED_TOKEN.created_at,
        },
        EXISTING_TOKEN,
      ]);

    const { container } = renderWithI18n(<TokensTab />);
    expect(await screen.findByText("Existing CLI")).toBeInTheDocument();

    await user.type(screen.getByLabelText(/Token name/i), "Deploy Bot");
    await user.click(screen.getByRole("button", { name: "Create" }));

    // The reveal panel now carries a scannable QR next to the plaintext.
    const qr = await screen.findByTestId("token-qr");
    expect(JSON.parse(qr.getAttribute("data-value") ?? "{}")).toEqual({
      username: "hazem@example.com",
      token: CREATED_TOKEN.token,
    });

    // The plain-text fallback and the copy affordances stay in place.
    expect(screen.getByText(CREATED_TOKEN.token)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Copy token" })).toBeInTheDocument();

    // Dismissing the reveal unmounts the QR — the secret is never re-displayed.
    const doneButton = screen.getByRole("button", { name: "Done" });
    await user.click(screen.getByRole("checkbox"));
    await user.click(doneButton);
    await waitFor(() => {
      expect(container.querySelector('[data-slot="token-qr-code"]')).toBeNull();
    });
    expect(screen.queryByTestId("token-qr")).not.toBeInTheDocument();
  });
});

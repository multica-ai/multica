import { fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import type { InstanceSSOSettings } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { SSOTab } from "./sso-tab";

vi.mock("@multica/core/api", () => ({
  api: { getInstanceSSO: vi.fn(), updateInstanceSSO: vi.fn(), testInstanceSSO: vi.fn() },
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

const stored: InstanceSSOSettings = {
  enabled: true,
  display_name: "Progbu SSO",
  issuer_url: "https://sso.example.com",
  client_id: "multica",
  has_client_secret: true,
  scopes: "openid email profile",
  oidc_only: false,
  callback_url: "https://app.example.com/auth/oidc/callback",
  secret_key_configured: true,
};

function renderTab() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <SSOTab />
    </QueryClientProvider>,
  );
}

describe("SSOTab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.getInstanceSSO).mockResolvedValue(stored);
    vi.mocked(api.updateInstanceSSO).mockImplementation(async (data) => ({ ...stored, ...data, has_client_secret: true }));
  });

  it("saves the form without resending the stored secret", async () => {
    renderTab();
    const name = await screen.findByLabelText("Button name");
    expect(screen.getByDisplayValue(stored.callback_url)).toBeInTheDocument();
    fireEvent.change(name, { target: { value: "Company SSO" } });
    fireEvent.click(screen.getByRole("switch", { name: "Single sign-on only" }));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Single sign-on settings saved"));
    expect(api.updateInstanceSSO).toHaveBeenCalledWith(
      expect.objectContaining({ display_name: "Company SSO", client_secret: "", oidc_only: true }),
    );
  });

  it("locks the form until the server has a secret key", async () => {
    vi.mocked(api.getInstanceSSO).mockResolvedValue({ ...stored, secret_key_configured: false });
    renderTab();
    expect(await screen.findByText(/MULTICA_AUTH_SECRET_KEY/)).toBeInTheDocument();
    expect(screen.getByLabelText("Button name")).toBeDisabled();
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
  });

  it("reports an unreachable issuer from the connection test", async () => {
    vi.mocked(api.testInstanceSSO).mockRejectedValue(new Error("discovery failed"));
    renderTab();
    fireEvent.click(await screen.findByRole("button", { name: "Test connection" }));
    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith("The identity provider could not be reached", {
        description: "discovery failed",
      }),
    );
  });
});

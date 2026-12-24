import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { SecurityAuditEvent } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";

const apiMocks = vi.hoisted(() => ({ listMySecurityEvents: vi.fn() }));

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: apiMocks,
}));

import { ApiError } from "@multica/core/api";
import { AccountSecurityTab } from "./account-security-tab";

function event(id: string, overrides: Partial<SecurityAuditEvent>): SecurityAuditEvent {
  return {
    id,
    occurred_at: "2026-12-17T10:35:00Z",
    workspace_id: null,
    actor_type: "member",
    actor_id: "user-1",
    actor_email: "ada@acme.dev",
    credential_type: null,
    credential_ref: null,
    action: "auth.login.succeeded",
    target_type: "user",
    target_id: "user-1",
    target_label: null,
    outcome: "success",
    severity: "info",
    client_ip: "203.0.113.8",
    user_agent: null,
    client_platform: "desktop",
    client_version: "1.4.2",
    request_id: null,
    details: { method: "google" },
    ...overrides,
  };
}

function renderTab() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <AccountSecurityTab />
    </QueryClientProvider>,
  );
}

describe("AccountSecurityTab", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("splits sign-ins, failed sign-ins and credential events, and pages with the cursor", async () => {
    const user = userEvent.setup();
    apiMocks.listMySecurityEvents
      .mockResolvedValueOnce({
        events: [
          event("s1", { details: { method: "google", country: "US" } }),
          event("s2", {
            client_platform: "cli",
            client_version: "0.9.12",
            client_ip: "198.51.100.23",
            details: { method: "cli_code", new_ip: true, country: "CN" },
          }),
          event("s3", {
            client_platform: "web",
            client_version: null,
            client_ip: "203.0.113.9",
            details: { method: "email_code", country: "CN" },
          }),
          event("f1", {
            action: "auth.login.failed",
            outcome: "failure",
            client_platform: "web",
            client_version: null,
            client_ip: "192.0.2.150",
            details: { method: "email_code", reason: "invalid_code" },
          }),
          event("c1", { action: "credential.pat.created", severity: "medium", target_label: "laptop-cli" }),
        ],
        next_cursor: "cursor-2",
      })
      .mockResolvedValueOnce({
        events: [event("c2", { action: "credential.pat.revoked", target_label: "old-desktop" })],
        next_cursor: null,
      });
    renderTab();

    expect(await screen.findByText("Desktop 1.4.2")).toBeInTheDocument();
    expect(screen.getByText("Google · 203.0.113.8 · United States")).toBeInTheDocument();
    expect(screen.getByText("CLI login code · 198.51.100.23 · China")).toBeInTheDocument();
    // Only the sign-in whose country differs from the one before it.
    const rows = [...document.querySelectorAll("[data-slot='account-sign-in']")];
    expect(rows.map((row) => row.textContent?.includes("New country"))).toEqual([true, false, false, false]);
    expect(screen.getByText("CLI 0.9.12")).toBeInTheDocument();
    expect(screen.getByText("New IP")).toBeInTheDocument();
    expect(screen.getByText("Email code · Wrong code · 192.0.2.150")).toBeInTheDocument();
    expect(document.querySelectorAll("[data-slot='account-sign-in']")).toHaveLength(4);
    expect(screen.getByText("Created a personal access token")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Load more" }));
    expect(await screen.findByText("Revoked a personal access token")).toBeInTheDocument();
    expect(apiMocks.listMySecurityEvents).toHaveBeenLastCalledWith("cursor-2");
    await waitFor(() => expect(screen.queryByRole("button", { name: "Load more" })).toBeNull());
  });

  it("names passkeys, second factors and two-step verification changes", async () => {
    apiMocks.listMySecurityEvents.mockResolvedValue({
      events: [
        event("s1", { client_ip: null, details: { method: "passkey" } }),
        event("s2", { client_ip: null, details: { method: "email_code", second_factor: "totp" } }),
        event("f1", {
          action: "auth.login.failed",
          outcome: "failure",
          client_ip: null,
          details: { method: "google", reason: "second_factor_rejected" },
        }),
        event("c1", { action: "credential.two_factor.disabled", severity: "medium" }),
        event("c2", { action: "credential.two_factor.changed", details: { change: "passkey_added" } }),
        event("c3", { action: "credential.two_factor.changed", details: { change: "future_change" } }),
        event("c4", { action: "credential.future.action" }),
      ],
      next_cursor: null,
    });
    renderTab();
    expect(await screen.findByText("Passkey")).toBeInTheDocument();
    expect(screen.getByText("Email code + Authenticator app")).toBeInTheDocument();
    expect(screen.getByText("Google · Second step failed")).toBeInTheDocument();
    expect(screen.getByText("Turned off two-step verification")).toBeInTheDocument();
    expect(screen.getByText("Added a passkey")).toBeInTheDocument();
    expect(screen.getByText("Changed two-step verification")).toBeInTheDocument();
    expect(screen.getByText("credential.future.action")).toBeInTheDocument();
  });

  it("shows empty sections when nothing is recorded", async () => {
    apiMocks.listMySecurityEvents.mockResolvedValue({ events: [], next_cursor: null });
    renderTab();
    expect(await screen.findByText("No sign-ins recorded yet.")).toBeInTheDocument();
    expect(screen.getByText("No failed sign-ins.")).toBeInTheDocument();
    expect(screen.getByText("No account security events.")).toBeInTheDocument();
  });

  it("explains a refusal for non-session credentials", async () => {
    apiMocks.listMySecurityEvents.mockRejectedValue(new ApiError("forbidden", 403, "Forbidden"));
    renderTab();
    expect(await screen.findByText("Only available in a web browser you signed in to")).toBeInTheDocument();
  });
});

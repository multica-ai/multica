// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import { AppConfigSchema } from "./schemas";

afterEach(() => vi.unstubAllGlobals());

function respondWith(body: unknown) {
  vi.stubGlobal("fetch", vi.fn().mockImplementation(async () =>
    new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } }),
  ));
  return new ApiClient("https://api.example.test");
}

describe("single sign-on response boundaries", () => {
  it("reads the public SSO config and defaults it for older servers", () => {
    expect(AppConfigSchema.parse({ sso: { display_name: "Progbu SSO" }, email_login_enabled: false }))
      .toMatchObject({ sso: { display_name: "Progbu SSO" }, email_login_enabled: false });
    expect(AppConfigSchema.parse({})).toMatchObject({ email_login_enabled: true });
    expect(AppConfigSchema.parse({ sso: "garbage" }).sso).toBeNull();
  });

  it("falls back to locked settings on a malformed instance response", async () => {
    const settings = await respondWith({ enabled: "yes", secret_key_configured: 1 }).getInstanceSSO();
    expect(settings).toMatchObject({ enabled: false, secret_key_configured: false, scopes: "openid email profile" });
  });

  it("never sends a stored secret back, only what the admin typed", async () => {
    const client = respondWith({ enabled: true, has_client_secret: true });
    await client.updateInstanceSSO({
      enabled: true, display_name: "SSO", issuer_url: "https://idp", client_id: "c",
      client_secret: "", scopes: "openid", oidc_only: false,
    });
    const [, init] = vi.mocked(fetch).mock.calls[0]!;
    expect(JSON.parse(String((init as RequestInit).body))).toMatchObject({ client_secret: "" });
  });
});

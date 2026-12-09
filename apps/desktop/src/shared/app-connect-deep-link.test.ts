import { describe, expect, it } from "vitest";
import { parseAppConnectDeepLink } from "./app-connect-deep-link";

describe("parseAppConnectDeepLink", () => {
  it("parses a connected callback and extracts workspaceSlug from return_to", () => {
    expect(
      parseAppConnectDeepLink(
        "multica://apps/callback?app_connected=Gmail&return_to=%2Facme%2Fissues%2FMUL-10830%3Ftab%3Dcomments",
      ),
    ).toEqual({
      kind: "connected",
      appSlug: "gmail",
      reason: null,
      returnTo: "/acme/issues/MUL-10830?tab=comments",
      workspaceSlug: "acme",
    });
  });

  it("parses an error callback with feature_locked reason", () => {
    expect(
      parseAppConnectDeepLink(
        "multica://apps/callback?app_connect_error=mobbin&app_connect_error_reason=feature_locked&return_to=%2Facme%2Fapps",
      ),
    ).toEqual({
      kind: "error",
      appSlug: "mobbin",
      reason: "feature_locked",
      returnTo: "/acme/apps",
      workspaceSlug: "acme",
    });
  });

  it("parses a generic composio_connect_failed error and ignores unknown reasons", () => {
    expect(
      parseAppConnectDeepLink(
        "multica://apps/callback?error=composio_connect_failed&app_connect_error_reason=other",
      ),
    ).toEqual({
      kind: "error",
      appSlug: null,
      reason: null,
      returnTo: null,
      workspaceSlug: null,
    });
  });

  it("drops unsafe return_to values without rejecting a valid connect callback", () => {
    expect(
      parseAppConnectDeepLink(
        "multica://apps/callback?app_connected=notion&return_to=%2F%2Fevil.example%2Fx",
      ),
    ).toEqual({
      kind: "connected",
      appSlug: "notion",
      reason: null,
      returnTo: null,
      workspaceSlug: null,
    });
  });

  it.each([
    "https://apps/callback?app_connected=gmail",
    "multica://apps/other?app_connected=gmail",
    "multica://auth/callback?token=secret",
    "multica://apps/callback",
    "multica://apps/callback?app_connected=bad%20slug",
    "multica://apps/callback?error=other",
    "not a url",
  ])("returns null for unrelated or malformed link: %s", (url) => {
    expect(parseAppConnectDeepLink(url)).toBeNull();
  });
});

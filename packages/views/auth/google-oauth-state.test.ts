import { describe, it, expect, beforeEach } from "vitest";
import {
  createGoogleOAuthState,
  peekGoogleOAuthState,
  consumeGoogleOAuthState,
  buildDesktopCallbackUrl,
  GOOGLE_OAUTH_STATE_TTL_MS,
} from "./google-oauth-state";

describe("google-oauth-state", () => {
  beforeEach(() => {
    window.sessionStorage.clear();
  });

  it("generates an opaque random state and binds metadata in sessionStorage", () => {
    const state = createGoogleOAuthState({
      next: "/invite/abc",
      cliCallback: "http://127.0.0.1:46233/callback",
      cliState: "cli-xyz",
    });

    expect(state).toMatch(/^[0-9a-f]{48}$/);
    expect(state).not.toContain("cli_callback");
    expect(state).not.toContain("invite");

    const peeked = peekGoogleOAuthState(state);
    expect(peeked).toMatchObject({
      state,
      next: "/invite/abc",
      cliCallback: "http://127.0.0.1:46233/callback",
      cliState: "cli-xyz",
    });

    const consumed = consumeGoogleOAuthState(state);
    expect(consumed).toMatchObject({
      state,
      next: "/invite/abc",
      cliCallback: "http://127.0.0.1:46233/callback",
      cliState: "cli-xyz",
    });

    // Single-use: second consume fails.
    expect(consumeGoogleOAuthState(state)).toBeNull();
  });

  it("rejects missing, empty, or mismatched state tokens", () => {
    createGoogleOAuthState({ next: "/invite/abc" });
    expect(consumeGoogleOAuthState(null)).toBeNull();
    expect(consumeGoogleOAuthState(undefined)).toBeNull();
    expect(consumeGoogleOAuthState("")).toBeNull();
    expect(consumeGoogleOAuthState("cli_callback:http://10.evil.com/")).toBeNull();
    expect(consumeGoogleOAuthState("0".repeat(48))).toBeNull();
  });

  it("rejects expired state tokens", () => {
    const t0 = 1_700_000_000_000;
    const state = createGoogleOAuthState({ platform: "desktop" }, { now: t0 });
    expect(
      consumeGoogleOAuthState(state, { now: t0 + GOOGLE_OAUTH_STATE_TTL_MS + 1 }),
    ).toBeNull();
  });

  it("supports multiple pending states concurrently without clobbering", () => {
    const s1 = createGoogleOAuthState({ next: "/first" });
    const s2 = createGoogleOAuthState({ next: "/second" });
    expect(s1).not.toBe(s2);
    expect(consumeGoogleOAuthState(s1)?.next).toBe("/first");
    expect(consumeGoogleOAuthState(s2)?.next).toBe("/second");
  });

  it("carries a Desktop passkey sign-in through the round trip", () => {
    const state = createGoogleOAuthState({
      platform: "desktop",
      desktopNonce: "nonce-42",
      desktopMethod: "passkey",
    });

    expect(consumeGoogleOAuthState(state)).toMatchObject({
      platform: "desktop",
      desktopNonce: "nonce-42",
      desktopMethod: "passkey",
    });
  });

  it("rejects a stored state naming a sign-in method it does not know", () => {
    const state = createGoogleOAuthState({
      platform: "desktop",
      desktopMethod: "passkey",
    });
    const key = Object.keys(window.sessionStorage).find((candidate) =>
      window.sessionStorage.getItem(candidate)?.includes(state),
    );
    expect(key).toBeDefined();
    window.sessionStorage.setItem(
      key!,
      window.sessionStorage
        .getItem(key!)!
        .replace('"desktopMethod":"passkey"', '"desktopMethod":"password"'),
    );

    expect(consumeGoogleOAuthState(state)).toBeNull();
  });

  it("builds Desktop callback URLs with optional nonce", () => {
    expect(buildDesktopCallbackUrl("jwt-1")).toBe(
      "multica://auth/callback?token=jwt-1",
    );
    expect(buildDesktopCallbackUrl("jwt-1", "nonce-42")).toBe(
      "multica://auth/callback?token=jwt-1&nonce=nonce-42",
    );
  });
});

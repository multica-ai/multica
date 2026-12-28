import { describe, it, expect } from "vitest";
import {
  PendingDesktopAuthManager,
  DESKTOP_AUTH_NONCE_TTL_MS,
  parseDesktopLoginRequest,
} from "./auth-deep-link";

describe("PendingDesktopAuthManager", () => {
  it("generates a login URL with a random desktop_nonce and accepts only the matching callback once", () => {
    let seq = 0;
    const manager = new PendingDesktopAuthManager({
      generateNonce: () => `nonce-${++seq}`,
    });

    const { url, nonce } = manager.beginLogin("https://multica.ai/");
    expect(nonce).toBe("nonce-1");
    expect(url).toBe(
      "https://multica.ai/login?platform=desktop&desktop_nonce=nonce-1",
    );
    expect(manager.hasPending()).toBe(true);

    // Matching nonce consumes the pending login and returns the token.
    expect(manager.consumeCallback("jwt-token-1", "nonce-1")).toBe("jwt-token-1");
    expect(manager.hasPending()).toBe(false);

    // Replay of the same nonce is rejected.
    expect(manager.consumeCallback("jwt-token-1", "nonce-1")).toBeNull();
  });

  it("tells the sign-in page when the person chose a passkey", () => {
    const manager = new PendingDesktopAuthManager({ generateNonce: () => "nonce-p" });

    expect(manager.beginLogin("https://multica.ai", { method: "passkey" }).url).toBe(
      "https://multica.ai/login?platform=desktop&desktop_nonce=nonce-p&method=passkey",
    );
    // The nonce guards the callback the same way whatever the method.
    expect(manager.consumeCallback("jwt", "nonce-p")).toBe("jwt");
  });

  it("keeps only a method it knows from a request that came over IPC", () => {
    expect(parseDesktopLoginRequest({ method: "passkey" })).toEqual({ method: "passkey" });
    for (const raw of [undefined, null, "passkey", 1, {}, { method: "password" }, { method: ["passkey"] }]) {
      expect(parseDesktopLoginRequest(raw)).toEqual({});
    }
  });

  it("rejects auth deep links when no login is pending", () => {
    const manager = new PendingDesktopAuthManager();
    expect(manager.consumeCallback("attacker-jwt", "any-nonce")).toBeNull();
    expect(manager.consumeCallback("attacker-jwt", null)).toBeNull();
  });

  it("rejects missing or mismatched nonce without cancelling an active login", () => {
    const manager = new PendingDesktopAuthManager({
      generateNonce: () => "expected-nonce",
    });
    manager.beginLogin("https://multica.ai");

    expect(manager.consumeCallback("attacker-jwt", null)).toBeNull();
    expect(manager.consumeCallback("attacker-jwt", "")).toBeNull();
    expect(manager.consumeCallback("attacker-jwt", "wrong-nonce")).toBeNull();
    expect(manager.consumeCallback("", "expected-nonce")).toBeNull();

    // Legitimate callback still succeeds after rejected probes.
    expect(manager.hasPending()).toBe(true);
    expect(manager.consumeCallback("real-jwt", "expected-nonce")).toBe("real-jwt");
  });

  it("rejects expired pending logins", () => {
    let now = 1_700_000_000_000;
    const manager = new PendingDesktopAuthManager({
      now: () => now,
      generateNonce: () => "nonce-exp",
    });
    manager.beginLogin("https://multica.ai");

    now += DESKTOP_AUTH_NONCE_TTL_MS + 1;
    expect(manager.hasPending()).toBe(false);
    expect(manager.consumeCallback("jwt-late", "nonce-exp")).toBeNull();
  });

  it("replaces an older pending nonce when a new login starts", () => {
    let seq = 0;
    const manager = new PendingDesktopAuthManager({
      generateNonce: () => `nonce-${++seq}`,
    });
    manager.beginLogin("https://multica.ai");
    manager.beginLogin("https://multica.ai");

    expect(manager.consumeCallback("jwt-old", "nonce-1")).toBeNull();
    expect(manager.consumeCallback("jwt-new", "nonce-2")).toBe("jwt-new");
  });

  it("reports why a callback was refused", () => {
    let now = 1_700_000_000_000;
    const manager = new PendingDesktopAuthManager({
      now: () => now,
      generateNonce: () => "nonce-r",
    });

    expect(manager.verifyCallback("jwt", "nonce-r")).toEqual({ ok: false, reason: "stale" });

    manager.beginLogin("https://multica.ai");
    expect(manager.verifyCallback("jwt", null)).toEqual({ ok: false, reason: "missing_nonce" });
    expect(manager.verifyCallback("jwt", "other")).toEqual({ ok: false, reason: "mismatch" });
    expect(manager.verifyCallback(null, "nonce-r")).toEqual({ ok: false, reason: "mismatch" });

    now += DESKTOP_AUTH_NONCE_TTL_MS + 1;
    expect(manager.verifyCallback("jwt", "nonce-r")).toEqual({ ok: false, reason: "stale" });
  });

  it("clears pending login on clear()", () => {
    const manager = new PendingDesktopAuthManager({
      generateNonce: () => "nonce-clear",
    });
    manager.beginLogin("https://multica.ai");
    manager.clear();
    expect(manager.hasPending()).toBe(false);
    expect(manager.consumeCallback("jwt", "nonce-clear")).toBeNull();
  });
});

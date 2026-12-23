// @vitest-environment node
import { describe, expect, it } from "vitest";
import { ApiError } from "../api/client";
import { classifyTwoFactorError, twoFactorChallengeFromError } from "./errors";

function apiError(status: number, body: unknown, retryAfterMs?: number) {
  const message =
    body && typeof body === "object" && typeof (body as { error?: unknown }).error === "string"
      ? (body as { error: string }).error
      : "";
  return new ApiError(message, status, "", body, retryAfterMs);
}

describe("twoFactorChallengeFromError", () => {
  it("reads the challenge off the refusal of a first step", () => {
    expect(
      twoFactorChallengeFromError(
        apiError(403, {
          code: "two_factor_required",
          challenge: "challenge-1",
          methods: ["totp", "recovery_code"],
          expires_in: 600,
        }),
      ),
    ).toEqual({ challenge: "challenge-1", methods: ["totp", "recovery_code"], expiresIn: 600 });
  });

  it("is null for every other failure", () => {
    expect(twoFactorChallengeFromError(apiError(403, { code: "access_not_allowed" }))).toBeNull();
    expect(twoFactorChallengeFromError(apiError(400, { code: "invalid_code" }))).toBeNull();
    // The code alone is not enough: a session is only withheld by a 403.
    expect(
      twoFactorChallengeFromError(apiError(500, { code: "two_factor_required", challenge: "c" })),
    ).toBeNull();
    expect(twoFactorChallengeFromError(new Error("network"))).toBeNull();
    expect(twoFactorChallengeFromError(undefined)).toBeNull();
  });
});

describe("classifyTwoFactorError", () => {
  it.each([
    ["invalid_code", 400, { kind: "invalid_code" }],
    ["two_factor_challenge_expired", 400, { kind: "challenge_expired" }],
    ["two_factor_setup_expired", 400, { kind: "setup_expired" }],
    ["two_factor_already_enabled", 409, { kind: "already_enabled" }],
    ["two_factor_not_enabled", 409, { kind: "not_enabled" }],
  ])("maps %s", (code, status, expected) => {
    expect(classifyTwoFactorError(apiError(status, { code, error: "nope" }))).toEqual(expected);
  });

  it("carries how long a lockout or a resend wait lasts", () => {
    expect(classifyTwoFactorError(apiError(429, { code: "two_factor_locked" }, 90_000))).toEqual({
      kind: "rate_limited",
      retryAfterMs: 90_000,
    });
    expect(classifyTwoFactorError(apiError(429, { error: "slow down" }))).toEqual({
      kind: "rate_limited",
      retryAfterMs: null,
    });
  });

  it("keeps the server's text for an unknown client error only", () => {
    expect(classifyTwoFactorError(apiError(403, { error: "session required", code: "future_code" }))).toEqual({
      kind: "other",
      message: "session required",
    });
    expect(classifyTwoFactorError(apiError(400, {}))).toEqual({ kind: "other", message: null });
  });

  it("never reads a failing server or a network error as a wrong code", () => {
    expect(classifyTwoFactorError(apiError(500, { code: "invalid_code", error: "boom" }))).toEqual({
      kind: "other",
      message: null,
    });
    expect(classifyTwoFactorError(new Error("network"))).toEqual({ kind: "other", message: null });
  });
});

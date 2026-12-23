import { ApiError, errorCode } from "../api/errors";
import { parseTwoFactorRequired } from "../api/schemas";
import type { TwoFactorChallenge } from "../types";

/**
 * The second step an account asks for, read from what `verifyCode` or
 * `googleLogin` rejected with (through the auth store or called directly).
 * The first step passed, but no session exists until `challenge` is answered.
 * Null for every other failure.
 */
export function twoFactorChallengeFromError(err: unknown): TwoFactorChallenge | null {
  if (!(err instanceof ApiError) || err.status !== 403) return null;
  return parseTwoFactorRequired(err.body);
}

/**
 * Why a two-step verification request failed, in the terms its screens act
 * on.
 *
 * - `invalid_code`: the code is wrong; the same step can be tried again.
 * - `challenge_expired`: the sign-in challenge is unknown, expired or out of
 *   attempts; sign-in starts over.
 * - `setup_expired`: the authenticator setup timed out; setup starts over.
 * - `rate_limited`: too many wrong codes, or an email code was requested
 *   within the last minute. `retryAfterMs` comes from `Retry-After`.
 * - `already_enabled` / `not_enabled`: the status on screen is out of date.
 * - `other`: anything else; `message` is the server's text for a 4xx only.
 */
export type TwoFactorFailure =
  | { kind: "invalid_code" }
  | { kind: "challenge_expired" }
  | { kind: "setup_expired" }
  | { kind: "rate_limited"; retryAfterMs: number | null }
  | { kind: "already_enabled" }
  | { kind: "not_enabled" }
  | { kind: "other"; message: string | null };

export function classifyTwoFactorError(err: unknown): TwoFactorFailure {
  if (!(err instanceof ApiError)) return { kind: "other", message: null };
  if (err.status === 429) return { kind: "rate_limited", retryAfterMs: err.retryAfterMs ?? null };
  // A code is meaningful only on a client error; a failing server must not
  // read as a wrong code.
  if (err.status < 400 || err.status >= 500) return { kind: "other", message: null };
  switch (errorCode(err)) {
    case "invalid_code":
      return { kind: "invalid_code" };
    case "two_factor_challenge_expired":
      return { kind: "challenge_expired" };
    case "two_factor_setup_expired":
      return { kind: "setup_expired" };
    case "two_factor_already_enabled":
      return { kind: "already_enabled" };
    case "two_factor_not_enabled":
      return { kind: "not_enabled" };
    default:
      return { kind: "other", message: err.message || null };
  }
}

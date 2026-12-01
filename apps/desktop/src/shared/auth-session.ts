export const AUTH_SESSION_STATE_CHANNEL = "auth:session-state";

export type AuthSessionUserId = string | null;

/**
 * Why a `multica://auth/callback` link was not accepted, so the renderer can
 * tell the user what to do instead of the sign-in silently doing nothing.
 * - `stale`: no sign-in is pending (never started, already used, expired, or
 *   Desktop restarted since it began).
 * - `missing_nonce`: a sign-in is pending but the link carries no nonce — the
 *   web app that produced it predates nonce-bound Desktop sign-in.
 * - `mismatch`: a sign-in is pending but the link belongs to another attempt.
 */
export type DesktopAuthCallbackRejection = "stale" | "missing_nonce" | "mismatch";

export function parseAuthSessionUserId(
  value: unknown,
): AuthSessionUserId | undefined {
  if (value === null) return null;
  if (typeof value !== "string") return undefined;
  const userId = value.trim();
  if (!userId || userId.length > 256) return undefined;
  return userId;
}

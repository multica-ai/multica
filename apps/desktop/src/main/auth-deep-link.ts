import { randomBytes, timingSafeEqual } from "crypto";
import type { DesktopAuthCallbackRejection } from "../shared/auth-session";

export const DESKTOP_AUTH_NONCE_TTL_MS = 15 * 60 * 1000;

export type DesktopAuthCallbackResult =
  | { ok: true; token: string }
  | { ok: false; reason: DesktopAuthCallbackRejection };

/**
 * How the person asked to sign in. "passkey" is the one that says something:
 * the web sign-in page then does not hand over a session the browser already
 * has without asking, because the passkey may belong to another account.
 */
export interface DesktopLoginRequest {
  method?: "passkey";
}

/** Reads a login request that came over IPC, keeping only what is known. */
export function parseDesktopLoginRequest(raw: unknown): DesktopLoginRequest {
  if (typeof raw !== "object" || raw === null) return {};
  return (raw as { method?: unknown }).method === "passkey"
    ? { method: "passkey" }
    : {};
}

export interface PendingDesktopAuthOptions {
  ttlMs?: number;
  now?: () => number;
  generateNonce?: () => string;
}

function defaultGenerateNonce(): string {
  return randomBytes(24).toString("hex");
}

function safeNonceEquals(expected: string, actual: string): boolean {
  const expectedBuf = Buffer.from(expected, "utf8");
  const actualBuf = Buffer.from(actual, "utf8");
  if (expectedBuf.length !== actualBuf.length) return false;
  return timingSafeEqual(expectedBuf, actualBuf);
}

/**
 * Tracks a single in-flight browser sign-in initiated by Desktop.
 *
 * Security invariants:
 * - Main generates the one-time nonce and appends it to the login URL.
 * - `multica://auth/callback` is accepted only when a login is pending,
 *   unexpired, and carries the exact matching nonce.
 * - Matching consumes the nonce (single-use; replays are rejected).
 * - A mismatched nonce does NOT clear a legitimate in-flight login, preventing
 *   a third-party page from cancelling the user's own sign-in attempt.
 */
export class PendingDesktopAuthManager {
  private pending: { nonce: string; createdAt: number } | null = null;
  private readonly ttlMs: number;
  private readonly now: () => number;
  private readonly generateNonce: () => string;

  constructor(options?: PendingDesktopAuthOptions) {
    this.ttlMs = options?.ttlMs ?? DESKTOP_AUTH_NONCE_TTL_MS;
    this.now = options?.now ?? (() => Date.now());
    this.generateNonce = options?.generateNonce ?? defaultGenerateNonce;
  }

  beginLogin(
    appUrl: string,
    request: DesktopLoginRequest = {},
  ): { url: string; nonce: string } {
    const nonce = this.generateNonce();
    this.pending = { nonce, createdAt: this.now() };
    const base = appUrl.replace(/\/+$/, "");
    const params = new URLSearchParams({
      platform: "desktop",
      desktop_nonce: nonce,
    });
    if (request.method) params.set("method", request.method);
    return {
      nonce,
      url: `${base}/login?${params.toString()}`,
    };
  }

  consumeCallback(token: string | null, nonce: string | null): string | null {
    const result = this.verifyCallback(token, nonce);
    return result.ok ? result.token : null;
  }

  verifyCallback(
    token: string | null,
    nonce: string | null,
  ): DesktopAuthCallbackResult {
    if (!this.pending) return { ok: false, reason: "stale" };
    const age = this.now() - this.pending.createdAt;
    if (age < 0 || age > this.ttlMs) {
      this.pending = null;
      return { ok: false, reason: "stale" };
    }
    if (!nonce) return { ok: false, reason: "missing_nonce" };
    if (!token || !safeNonceEquals(this.pending.nonce, nonce)) {
      return { ok: false, reason: "mismatch" };
    }
    this.pending = null;
    return { ok: true, token };
  }

  clear(): void {
    this.pending = null;
  }

  hasPending(): boolean {
    if (!this.pending) return false;
    const age = this.now() - this.pending.createdAt;
    if (age < 0 || age > this.ttlMs) {
      this.pending = null;
      return false;
    }
    return true;
  }
}

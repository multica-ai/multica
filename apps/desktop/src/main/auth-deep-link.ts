import { randomBytes, timingSafeEqual } from "crypto";
import type { DesktopAuthCallbackRejection } from "../shared/auth-session";

export const DESKTOP_AUTH_NONCE_TTL_MS = 15 * 60 * 1000;

export type DesktopAuthCallbackResult =
  | { ok: true; token: string }
  | { ok: false; reason: DesktopAuthCallbackRejection };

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

  beginLogin(appUrl: string): { url: string; nonce: string } {
    const nonce = this.generateNonce();
    this.pending = { nonce, createdAt: this.now() };
    const base = appUrl.replace(/\/+$/, "");
    const params = new URLSearchParams({
      platform: "desktop",
      desktop_nonce: nonce,
    });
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

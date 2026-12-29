import { randomBytes, timingSafeEqual } from "crypto";
import { readFileSync, rmSync, writeFileSync } from "node:fs";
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
  /**
   * File that keeps the pending login across a Desktop restart. Resolved on
   * use, because Electron's userData path is not known at import time. Without
   * it the login lives in memory only.
   */
  storagePath?: () => string;
}

interface PendingLogin {
  nonce: string;
  createdAt: number;
}

function parsePendingLogin(raw: string): PendingLogin | null {
  const value: unknown = JSON.parse(raw);
  if (typeof value !== "object" || value === null) return null;
  const { nonce, createdAt } = value as Partial<PendingLogin>;
  if (typeof nonce !== "string" || !nonce) return null;
  if (typeof createdAt !== "number" || !Number.isFinite(createdAt)) return null;
  return { nonce, createdAt };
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
 * - A login restored from disk follows the same rules, including its original
 *   expiry. Persistence is best effort: if the file cannot be used, the login
 *   simply does not survive a restart.
 */
export class PendingDesktopAuthManager {
  /** `undefined` until the stored login, if any, has been read. */
  private current: PendingLogin | null | undefined;
  private readonly ttlMs: number;
  private readonly now: () => number;
  private readonly generateNonce: () => string;
  private readonly storagePath?: () => string;

  constructor(options?: PendingDesktopAuthOptions) {
    this.ttlMs = options?.ttlMs ?? DESKTOP_AUTH_NONCE_TTL_MS;
    this.now = options?.now ?? (() => Date.now());
    this.generateNonce = options?.generateNonce ?? defaultGenerateNonce;
    this.storagePath = options?.storagePath;
  }

  private get pending(): PendingLogin | null {
    if (this.current === undefined) {
      this.current = null;
      if (this.storagePath) {
        try {
          this.current = parsePendingLogin(readFileSync(this.storagePath(), "utf8"));
        } catch {
          // No stored login, or an unreadable one: nothing is pending.
        }
      }
    }
    return this.current;
  }

  private set pending(login: PendingLogin | null) {
    this.current = login;
    if (!this.storagePath) return;
    try {
      const file = this.storagePath();
      // Remove first: `mode` only applies when the file is created.
      rmSync(file, { force: true });
      if (login) {
        writeFileSync(file, JSON.stringify(login), { encoding: "utf8", mode: 0o600 });
      }
    } catch {
      // Disk full / permissions: the in-memory login still works.
    }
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

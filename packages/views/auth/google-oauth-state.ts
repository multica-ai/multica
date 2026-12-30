export interface GoogleOAuthStateMetadata {
  platform?: "desktop";
  desktopNonce?: string;
  /**
   * Set when Desktop sent the person to the browser for a sign-in that needs
   * a passkey. It rides along so the sign-in page still knows after a round
   * trip through Google.
   */
  desktopMethod?: "passkey";
  next?: string;
  cliCallback?: string;
  cliState?: string;
}

export interface StoredGoogleOAuthState extends GoogleOAuthStateMetadata {
  state: string;
  createdAt: number;
}

const STORAGE_KEY = "multica_google_oauth_states";
const MAX_PENDING_STATES = 5;
export const GOOGLE_OAUTH_STATE_TTL_MS = 15 * 60 * 1000;

function defaultStorage(): Storage | null {
  try {
    return typeof window !== "undefined" ? window.sessionStorage : null;
  } catch {
    return null;
  }
}

function generateRandomState(): string {
  const bytes = new Uint8Array(24);
  globalThis.crypto.getRandomValues(bytes);
  return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}

function constantTimeEqual(a: string, b: string): boolean {
  if (a.length !== b.length) return false;
  let diff = 0;
  for (let i = 0; i < a.length; i++) {
    diff |= a.charCodeAt(i) ^ b.charCodeAt(i);
  }
  return diff === 0;
}

function isStoredState(value: unknown): value is StoredGoogleOAuthState {
  if (!value || typeof value !== "object") return false;
  const candidate = value as Record<string, unknown>;
  if (typeof candidate.state !== "string" || candidate.state.length === 0) {
    return false;
  }
  if (typeof candidate.createdAt !== "number" || !Number.isFinite(candidate.createdAt)) {
    return false;
  }
  if (candidate.platform !== undefined && candidate.platform !== "desktop") {
    return false;
  }
  if (candidate.desktopNonce !== undefined && typeof candidate.desktopNonce !== "string") {
    return false;
  }
  if (candidate.desktopMethod !== undefined && candidate.desktopMethod !== "passkey") {
    return false;
  }
  if (candidate.next !== undefined && typeof candidate.next !== "string") {
    return false;
  }
  if (candidate.cliCallback !== undefined && typeof candidate.cliCallback !== "string") {
    return false;
  }
  if (candidate.cliState !== undefined && typeof candidate.cliState !== "string") {
    return false;
  }
  return true;
}

function readValidEntries(storage: Storage, now: number): StoredGoogleOAuthState[] {
  try {
    const raw = storage.getItem(STORAGE_KEY);
    if (!raw) return [];
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(
      (entry): entry is StoredGoogleOAuthState =>
        isStoredState(entry) &&
        now - entry.createdAt >= 0 &&
        now - entry.createdAt <= GOOGLE_OAUTH_STATE_TTL_MS,
    );
  } catch {
    return [];
  }
}

function writeEntries(storage: Storage, entries: StoredGoogleOAuthState[]): void {
  try {
    if (entries.length === 0) {
      storage.removeItem(STORAGE_KEY);
    } else {
      storage.setItem(STORAGE_KEY, JSON.stringify(entries.slice(-MAX_PENDING_STATES)));
    }
  } catch {
    // Storage full or unavailable
  }
}

/**
 * Create a cryptographically random CSRF state token for Google OAuth and bind
 * the flow's sensitive metadata (`cliCallback`, `next`, `platform`,
 * `desktopNonce`) to it inside browser `sessionStorage`. Only the opaque random
 * token goes into the OAuth `state` query parameter.
 */
export function createGoogleOAuthState(
  metadata: GoogleOAuthStateMetadata = {},
  options?: { now?: number; storage?: Storage | null },
): string {
  const storage = options?.storage !== undefined ? options.storage : defaultStorage();
  const now = options?.now ?? Date.now();
  const state = generateRandomState();
  const entry: StoredGoogleOAuthState = {
    state,
    createdAt: now,
    ...(metadata.platform !== undefined ? { platform: metadata.platform } : {}),
    ...(metadata.desktopNonce !== undefined
      ? { desktopNonce: metadata.desktopNonce }
      : {}),
    ...(metadata.desktopMethod !== undefined
      ? { desktopMethod: metadata.desktopMethod }
      : {}),
    ...(metadata.next !== undefined ? { next: metadata.next } : {}),
    ...(metadata.cliCallback !== undefined
      ? { cliCallback: metadata.cliCallback }
      : {}),
    ...(metadata.cliState !== undefined ? { cliState: metadata.cliState } : {}),
  };

  if (storage) {
    const existing = readValidEntries(storage, now);
    writeEntries(storage, [...existing, entry]);
  }
  return state;
}

/**
 * Non-destructively look up an unexpired OAuth state bound to this tab.
 */
export function peekGoogleOAuthState(
  state: string | null | undefined,
  options?: { now?: number; storage?: Storage | null },
): StoredGoogleOAuthState | null {
  if (!state) return null;
  const storage = options?.storage !== undefined ? options.storage : defaultStorage();
  if (!storage) return null;
  const now = options?.now ?? Date.now();
  const entries = readValidEntries(storage, now);
  return entries.find((entry) => constantTimeEqual(entry.state, state)) ?? null;
}

/**
 * Verify and consume (single-use) an OAuth state token from `sessionStorage`.
 * Returns null if the token is missing, unknown, expired, or already used.
 */
export function consumeGoogleOAuthState(
  state: string | null | undefined,
  options?: { now?: number; storage?: Storage | null },
): StoredGoogleOAuthState | null {
  if (!state) return null;
  const storage = options?.storage !== undefined ? options.storage : defaultStorage();
  if (!storage) return null;
  const now = options?.now ?? Date.now();
  const entries = readValidEntries(storage, now);
  const idx = entries.findIndex((entry) => constantTimeEqual(entry.state, state));
  if (idx === -1) {
    writeEntries(storage, entries);
    return null;
  }
  const matched = entries[idx]!;
  const remaining = entries.filter((_, i) => i !== idx);
  writeEntries(storage, remaining);
  return matched;
}

/**
 * Build the `multica://auth/callback` deep link for Desktop sign-in handoff.
 * Includes the one-time `nonce` when the Desktop app supplied `desktop_nonce`.
 */
export function buildDesktopCallbackUrl(token: string, nonce?: string): string {
  const params = new URLSearchParams({ token });
  if (nonce) params.set("nonce", nonce);
  return `multica://auth/callback?${params.toString()}`;
}

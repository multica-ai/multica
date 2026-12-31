/**
 * Lightweight, zero-dependency holder for the active mobile Bearer token.
 *
 * Kept separate from `data/api.ts` so UI leaves (`MarkdownImage`,
 * `LightboxProvider`) can read and subscribe to the current credential without
 * pulling Expo native modules (`expo-secure-store`) into pure rendering paths
 * or unit tests.
 */

let currentToken: string | null = null;
const listeners = new Set<() => void>();

export function getApiToken(): string | null {
  return currentToken;
}

export function setApiToken(token: string | null): void {
  if (currentToken === token) return;
  currentToken = token;
  for (const listener of listeners) {
    listener();
  }
}

export function subscribeApiToken(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

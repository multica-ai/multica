import type { ApiClient } from "@multica/core/api";
import { createAuthStore, registerAuthStore } from "@multica/core/auth";
import { setCurrentWorkspace } from "@multica/core/platform";
import type { User } from "@multica/core/types";

/**
 * Signs a user in to a workspace the way the app shell does: a registered auth
 * store holding the user, and the current workspace set. Returns the store so
 * a test can end the session with `logout()` or `sessionExpired()`.
 */
export function signInForTest({
  userId = "user-1",
  workspaceId = "workspace-1",
  slug = "acme",
  cookieAuth = false,
}: {
  userId?: string;
  workspaceId?: string;
  slug?: string;
  cookieAuth?: boolean;
} = {}) {
  const store = createAuthStore({
    cookieAuth,
    api: {
      setToken: () => {},
      logout: () => Promise.resolve(),
    } as unknown as ApiClient,
    storage: {
      getItem: () => null,
      setItem: () => {},
      removeItem: () => {},
    },
  });
  registerAuthStore(store);
  store.getState().setUser({ id: userId } as User);
  setCurrentWorkspace(slug, workspaceId);
  return store;
}

/** Leaves the workspace set by `signInForTest`. */
export function signOutForTest() {
  setCurrentWorkspace(null, null);
}

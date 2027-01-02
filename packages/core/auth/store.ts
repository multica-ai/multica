import { create } from "zustand";
import type { PasskeySignInAnswer, User, StorageAdapter, TwoFactorVerification } from "../types";
import { identify as identifyAnalytics, resetAnalytics } from "../analytics";
import type { ApiClient, LoginResponse, SendCodeResponse, SessionEndReason } from "../api/client";
import { setCurrentWorkspace } from "../platform/workspace-storage";

export interface AuthStoreOptions {
  api: ApiClient;
  storage: StorageAdapter;
  onLogin?: () => void;
  onLogout?: () => void;
  /**
   * Cleanup for a session the server ended, as opposed to one the user did.
   * Defaults to `onLogout` — a shell only needs its own handler when some of
   * its logout teardown is too destructive for an expiry it did not ask for.
   */
  onSessionExpired?: () => void;
  /** When true, rely on HttpOnly cookies instead of localStorage for auth tokens. */
  cookieAuth?: boolean;
}

export type AuthStatus =
  | "authenticating"
  | "authenticated"
  | "unauthenticated"
  | "recovering";

export interface AuthState {
  user: User | null;
  isLoading: boolean;
  status: AuthStatus;
  retryGeneration: number;
  /**
   * The last transition to `unauthenticated` was an explicit `logout()` call
   * (user clicked Sign out, deleted account, or switched account). Workspace
   * layouts use this to avoid carrying `?next=` into `/login`, so signing in as
   * another user does not return to the previous person's page.
   */
  loggedOut: boolean;
  /**
   * The last transition to `unauthenticated` was the server rejecting our
   * credential, not the user asking to leave. Purely presentational — the
   * login page uses it to say why the session ended. Cleared by any
   * successful login and by an explicit logout.
   */
  expired: boolean;
  /**
   * The server ended the session because the instance's access allowlist
   * excludes this account. Presentational like `expired`, which it refines:
   * the login page says the account is not allowed rather than that the
   * session expired. Cleared together with `expired`.
   */
  accessNotAllowed: boolean;

  retryAuthentication: () => void;
  sendCode: (email: string) => Promise<SendCodeResponse>;
  /**
   * `verifyCode` and `loginWithGoogle` reject without signing anyone in when
   * the account has two-step verification on. Read the challenge off that
   * rejection with `twoFactorChallengeFromError` (`@multica/core/two-factor`)
   * and finish with `completeTwoFactor`.
   */
  verifyCode: (email: string, code: string) => Promise<User>;
  loginWithGoogle: (code: string, redirectUri: string) => Promise<User>;
  /** Answers the second step and signs in exactly as the first step would have. */
  completeTwoFactor: (challenge: string, proof: TwoFactorVerification) => Promise<User>;
  /** Signs in with a passkey's answer alone; it takes no second step. */
  loginWithPasskey: (answer: PasskeySignInAnswer) => Promise<User>;
  loginWithToken: (token: string) => Promise<User>;
  logout: () => void;
  sessionExpired: (reason?: SessionEndReason) => void;
  setUser: (user: User) => void;
  refreshMe: () => Promise<void>;
}

export function createAuthStore(options: AuthStoreOptions) {
  const { api, storage, onLogin, onLogout, onSessionExpired, cookieAuth } =
    options;

  // Every way of signing in with fresh credentials ends the same way.
  function startSession({ token, user }: LoginResponse): User {
    if (!cookieAuth) {
      // Token mode: persist for Electron / legacy.
      storage.setItem("multica_token", token);
      api.setToken(token);
    }
    onLogin?.();
    identifyAnalytics(user.id, { email: user.email, name: user.name });
    store.setState({ user, isLoading: false, status: "authenticated", expired: false, accessNotAllowed: false, loggedOut: false });
    return user;
  }

  const store = create<AuthState>((set, get) => ({
    user: null,
    isLoading: true,
    status: "authenticating",
    retryGeneration: 0,
    expired: false,
    accessNotAllowed: false,
    loggedOut: false,

    retryAuthentication: () => {
      set((state) => ({
        isLoading: true,
        status: "authenticating",
        retryGeneration: state.retryGeneration + 1,
      }));
    },

    sendCode: (email: string) => api.sendCode(email),

    verifyCode: async (email: string, code: string) =>
      startSession(await api.verifyCode(email, code)),

    loginWithGoogle: async (code: string, redirectUri: string) =>
      startSession(await api.googleLogin(code, redirectUri)),

    completeTwoFactor: async (challenge: string, proof: TwoFactorVerification) =>
      startSession(await api.verifyTwoFactorLogin({ challenge, ...proof })),

    loginWithPasskey: async (answer: PasskeySignInAnswer) =>
      startSession(await api.completePasskeyLogin(answer)),

    loginWithToken: async (token: string) => {
      storage.setItem("multica_token", token);
      api.setToken(token);
      const user = await api.getMe();
      onLogin?.();
      identifyAnalytics(user.id, { email: user.email, name: user.name });
      set({ user, isLoading: false, status: "authenticated", expired: false, accessNotAllowed: false, loggedOut: false });
      return user;
    },

    logout: () => {
      if (cookieAuth) {
        // Clear server-side HttpOnly cookie.
        api.logout().catch(() => {});
      }
      storage.removeItem("multica_token");
      api.setToken(null);
      setCurrentWorkspace(null, null);
      resetAnalytics();
      onLogout?.();
      set({
        user: null,
        isLoading: false,
        status: "unauthenticated",
        expired: false,
        accessNotAllowed: false,
        loggedOut: true,
      });
    },

    /**
     * The server rejected our credential (401). Tears the session down to
     * exactly the state a cold boot with a dead token lands in, so the shell
     * unmounts and the app shows the login page instead of staying up while
     * every request fails with an auth error the user cannot act on
     * (MUL-7028).
     *
     * No server round-trip: the credential is already dead, and `/auth/logout`
     * would be one more request to answer a 401 with. Idempotent, because a
     * session dies once but a screen full of in-flight requests all learn
     * about it separately.
     */
    sessionExpired: (reason?: SessionEndReason) => {
      // "Expired" is a claim about the user's own history, so only make it
      // when this client really did present a credential the server then
      // rejected: a live session, or a stored token left by an earlier one.
      // A first visit to /login 401s on the identity probe too, and telling
      // that person their session expired would be a lie. Read before the
      // teardown below removes the evidence.
      const hadCredential =
        get().status === "authenticated" ||
        storage.getItem("multica_token") !== null;

      // Dropping the rejected credential happens before the idempotence
      // guard, and unconditionally. A login attempt that 401s never leaves
      // `unauthenticated` — Desktop's deep link writes the token, calls
      // getMe, and gets rejected — so a guard placed first would return with
      // that invalid token still sitting in storage, to be replayed at the
      // next launch. Nothing below this point is safe to repeat; this is.
      storage.removeItem("multica_token");
      api.setToken(null);

      // Past here we are ending a session, which happens once no matter how
      // many in-flight requests learn the credential is dead — and does not
      // happen at all when there was no session to end.
      if (get().status === "unauthenticated") return;

      const accessNotAllowed = reason === "access_not_allowed";
      // The refused cookie is still a valid credential, so a reload would
      // present it again only to be refused again. Clearing it is safe here
      // where it would not be for an expiry: the server answered, and
      // `/auth/logout` needs no authentication.
      if (cookieAuth && accessNotAllowed) api.logout().catch(() => {});

      // Cookie mode leaves the workspace singleton alone: there the URL owns
      // workspace identity and the login route overwrites it on the next
      // entry. Mirrors AuthInitializer's boot-time rejection.
      if (!cookieAuth) setCurrentWorkspace(null, null);
      // Only reset PostHog when this browser actually held an identified
      // session (live, stored token, or persisted PostHog identity). A first
      // anonymous visit to marketing pages gets a 401 on `/api/me` too —
      // resetting there would rotate its anonymous distinct_id and drop
      // buffered `$pageview` events before signup can merge them.
      resetAnalytics({ onlyIfIdentified: !(hadCredential || accessNotAllowed) });
      (onSessionExpired ?? onLogout)?.();
      set({
        user: null,
        isLoading: false,
        status: "unauthenticated",
        // The server only says "not allowed" about a credential it accepted,
        // so that answer is about this user even when nothing was stored
        // client-side (a cookie session at boot).
        expired: hadCredential || accessNotAllowed,
        accessNotAllowed,
        loggedOut: false,
      });
    },

    setUser: (user: User) => {
      set({ user, isLoading: false, status: "authenticated", expired: false, accessNotAllowed: false, loggedOut: false });
    },

    refreshMe: async () => {
      const user = await api.getMe();
      set({ user, isLoading: false, status: "authenticated", expired: false, accessNotAllowed: false, loggedOut: false });
    },
  }));

  return store;
}

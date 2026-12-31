import { describe, expect, it, vi } from "vitest";
import { ApiError, type ApiClient } from "../api/client";
import type { StorageAdapter, User } from "../types";
import { twoFactorChallengeFromError } from "../two-factor/errors";
import * as analytics from "../analytics";
import { createAuthStore } from "./store";

const fakeUser: User = {
  id: "u1",
  name: "Alice",
  email: "alice@example.com",
  avatar_url: null,
} as User;

function makeStorage(initial: Record<string, string> = {}): StorageAdapter & {
  snapshot: () => Record<string, string>;
} {
  const data = { ...initial };
  return {
    getItem: (k) => data[k] ?? null,
    setItem: (k, v) => {
      data[k] = v;
    },
    removeItem: (k) => {
      delete data[k];
    },
    snapshot: () => ({ ...data }),
  };
}

function makeApi(): ApiClient {
  return {
    setToken: vi.fn(),
  } as unknown as ApiClient;
}

describe("authStore", () => {
  it("returns the local login code without saving it in auth state or storage", async () => {
    const storage = makeStorage();
    const response = { local_verification_code: "012345" };
    const api = {
      setToken: vi.fn(),
      sendCode: vi.fn().mockResolvedValue(response),
    } as unknown as ApiClient;
    const store = createAuthStore({ api, storage });

    await expect(store.getState().sendCode("login@example.test")).resolves.toEqual(response);
    expect(storage.snapshot()).toEqual({});
    expect(JSON.stringify(store.getState())).not.toContain("012345");
  });

  it("publishes a retry request instead of silently ignoring it", () => {
    const storage = makeStorage({ multica_token: "t" });
    const api = makeApi();
    const store = createAuthStore({ api, storage });

    store.setState({ isLoading: true, status: "recovering" });
    store.getState().retryAuthentication();

    expect(store.getState().status).toBe("authenticating");
    expect(store.getState().retryGeneration).toBe(1);
  });

  it("explicit logout still clears credentials and publishes unauthenticated state", () => {
    const storage = makeStorage({ multica_token: "t" });
    const api = makeApi();
    const onLogout = vi.fn();
    const store = createAuthStore({ api, storage, onLogout });

    store.setState({ user: fakeUser, status: "authenticated", isLoading: false });
    store.getState().logout();

    expect(storage.snapshot().multica_token).toBeUndefined();
    expect(api.setToken).toHaveBeenCalledWith(null);
    expect(onLogout).toHaveBeenCalledOnce();
    expect(store.getState().user).toBeNull();
    expect(store.getState().status).toBe("unauthenticated");
    expect(store.getState().expired).toBe(false);
    expect(store.getState().loggedOut).toBe(true);
  });

  it("ends the session when the server rejects the credential", () => {
    const storage = makeStorage({ multica_token: "t" });
    const api = makeApi();
    const onLogout = vi.fn();
    const store = createAuthStore({ api, storage, onLogout });

    store.setState({ user: fakeUser, status: "authenticated", isLoading: false });
    store.getState().sessionExpired();

    expect(storage.snapshot().multica_token).toBeUndefined();
    expect(api.setToken).toHaveBeenCalledWith(null);
    expect(onLogout).toHaveBeenCalledOnce();
    expect(store.getState().user).toBeNull();
    expect(store.getState().isLoading).toBe(false);
    expect(store.getState().status).toBe("unauthenticated");
    expect(store.getState().expired).toBe(true);
    expect(store.getState().loggedOut).toBe(false);
  });

  // Desktop's deep link writes the token, then verifies it. A rejected token
  // never leaves "unauthenticated", so an idempotence guard placed before the
  // credential teardown would return with the invalid token still in storage,
  // to be replayed at the next launch. The old 401 handler always removed it.
  it("drops a rejected token even when there was no session to end", async () => {
    const storage = makeStorage();
    const api = {
      setToken: vi.fn(),
      getMe: vi.fn().mockRejectedValue(new Error("unauthorized")),
    } as unknown as ApiClient;
    const store = createAuthStore({ api, storage });
    store.setState({ user: null, status: "unauthenticated", isLoading: false });

    await expect(
      store.getState().loginWithToken("stale-deep-link-token"),
    ).rejects.toThrow();
    // Stands in for the api client's 401 hook, which fires inside getMe.
    store.getState().sessionExpired();

    expect(storage.snapshot().multica_token).toBeUndefined();
    expect(api.setToken).toHaveBeenLastCalledWith(null);
  });

  it("does not claim a session expired for a client that never had one", () => {
    const storage = makeStorage();
    const api = makeApi();
    const store = createAuthStore({ api, storage, cookieAuth: true });

    // Boot-time identity probe on a first visit: still "authenticating",
    // no stored credential.
    store.getState().sessionExpired();

    expect(store.getState().status).toBe("unauthenticated");
    expect(store.getState().expired).toBe(false);
  });

  it("flags expiry when a stored token is rejected at boot", () => {
    const storage = makeStorage({ multica_token: "stale" });
    const api = makeApi();
    const store = createAuthStore({ api, storage });

    store.getState().sessionExpired();

    expect(store.getState().expired).toBe(true);
    expect(storage.snapshot().multica_token).toBeUndefined();
  });

  // Cookie mode at boot has nothing stored client-side, yet a 403 from the
  // access allowlist is about a credential the server accepted, so the login
  // page must still say why, and the refused cookie is cleared.
  it("says the account is not allowed when the access allowlist ends a cookie session at boot", () => {
    const storage = makeStorage();
    const api = {
      setToken: vi.fn(),
      logout: vi.fn().mockResolvedValue(undefined),
    } as unknown as ApiClient;
    const store = createAuthStore({ api, storage, cookieAuth: true });

    store.getState().sessionExpired("access_not_allowed");

    expect(store.getState().status).toBe("unauthenticated");
    expect(store.getState().expired).toBe(true);
    expect(store.getState().accessNotAllowed).toBe(true);
    expect(api.logout).toHaveBeenCalledOnce();
  });

  it("does not flag an ordinary expiry as an access refusal", () => {
    const storage = makeStorage({ multica_token: "t" });
    const api = makeApi();
    const store = createAuthStore({ api, storage });
    store.setState({ user: fakeUser, status: "authenticated", isLoading: false });

    store.getState().sessionExpired();

    expect(store.getState().expired).toBe(true);
    expect(store.getState().accessNotAllowed).toBe(false);
  });

  it("runs the expiry handler instead of the logout one when given both", () => {
    const storage = makeStorage({ multica_token: "t" });
    const api = makeApi();
    const onLogout = vi.fn();
    const onSessionExpired = vi.fn();
    const store = createAuthStore({ api, storage, onLogout, onSessionExpired });

    store.setState({ user: fakeUser, status: "authenticated", isLoading: false });
    store.getState().sessionExpired();

    // Desktop's logout teardown stops the local daemon, which is the wrong
    // answer for a session the user did not choose to end (MUL-7028).
    expect(onSessionExpired).toHaveBeenCalledOnce();
    expect(onLogout).not.toHaveBeenCalled();
  });

  it("still runs the logout teardown for an explicit logout", () => {
    const storage = makeStorage({ multica_token: "t" });
    const api = makeApi();
    const onLogout = vi.fn();
    const onSessionExpired = vi.fn();
    const store = createAuthStore({ api, storage, onLogout, onSessionExpired });

    store.setState({ user: fakeUser, status: "authenticated", isLoading: false });
    store.getState().logout();

    expect(onLogout).toHaveBeenCalledOnce();
    expect(onSessionExpired).not.toHaveBeenCalled();
  });

  it("treats a burst of parallel 401s as the one expiry it is", () => {
    const storage = makeStorage({ multica_token: "t" });
    const api = makeApi();
    const onLogout = vi.fn();
    const store = createAuthStore({ api, storage, onLogout });

    store.setState({ user: fakeUser, status: "authenticated", isLoading: false });
    store.getState().sessionExpired();
    store.getState().sessionExpired();
    store.getState().sessionExpired();

    expect(onLogout).toHaveBeenCalledOnce();
  });

  it("clears the expired notice once the user signs back in", async () => {
    const storage = makeStorage();
    const api = {
      setToken: vi.fn(),
      getMe: vi.fn().mockResolvedValue(fakeUser),
    } as unknown as ApiClient;
    const store = createAuthStore({ api, storage });

    store.setState({ user: fakeUser, status: "authenticated", isLoading: false });
    store.getState().sessionExpired();
    expect(store.getState().expired).toBe(true);

    await store.getState().loginWithToken("fresh-token");

    expect(store.getState().status).toBe("authenticated");
    expect(store.getState().expired).toBe(false);
  });

  describe("two-step verification", () => {
    const required = new ApiError("two-step verification required", 403, "", {
      code: "two_factor_required",
      challenge: "challenge-1",
      methods: ["totp", "recovery_code"],
      expires_in: 600,
    });

    it.each([
      ["an email code", (store: ReturnType<typeof createAuthStore>) => store.getState().verifyCode("alice@example.com", "123456")],
      ["Google", (store: ReturnType<typeof createAuthStore>) => store.getState().loginWithGoogle("oauth-code", "https://app.example.test/auth/callback")],
    ])("signs nobody in when %s is answered with a challenge, and hands the challenge on", async (_name, login) => {
      const storage = makeStorage();
      const onLogin = vi.fn();
      const api = {
        setToken: vi.fn(),
        verifyCode: vi.fn().mockRejectedValue(required),
        googleLogin: vi.fn().mockRejectedValue(required),
      } as unknown as ApiClient;
      const store = createAuthStore({ api, storage, onLogin });
      store.setState({ isLoading: false, status: "unauthenticated" });

      const err = await login(store).catch((e: unknown) => e);

      expect(twoFactorChallengeFromError(err)).toEqual({
        challenge: "challenge-1",
        methods: ["totp", "recovery_code"],
        expiresIn: 600,
      });
      expect(store.getState().user).toBeNull();
      expect(store.getState().status).toBe("unauthenticated");
      expect(storage.snapshot().multica_token).toBeUndefined();
      expect(api.setToken).not.toHaveBeenCalled();
      expect(onLogin).not.toHaveBeenCalled();
    });

    it("finishes the second step like a first-step sign-in in token mode", async () => {
      const storage = makeStorage();
      const onLogin = vi.fn();
      const api = {
        setToken: vi.fn(),
        verifyTwoFactorLogin: vi.fn().mockResolvedValue({ token: "jwt-2fa", user: fakeUser }),
      } as unknown as ApiClient;
      const store = createAuthStore({ api, storage, onLogin });
      store.setState({ isLoading: false, status: "unauthenticated", expired: true });

      const user = await store.getState().completeTwoFactor("challenge-1", { method: "totp", code: "123456" });

      expect(api.verifyTwoFactorLogin).toHaveBeenCalledWith({
        challenge: "challenge-1",
        method: "totp",
        code: "123456",
      });
      expect(user).toBe(fakeUser);
      expect(storage.snapshot().multica_token).toBe("jwt-2fa");
      expect(api.setToken).toHaveBeenCalledWith("jwt-2fa");
      expect(onLogin).toHaveBeenCalledOnce();
      expect(store.getState()).toMatchObject({
        user: fakeUser,
        status: "authenticated",
        isLoading: false,
        expired: false,
      });
    });

    it("answers the challenge with a passkey the same way", async () => {
      const api = {
        setToken: vi.fn(),
        verifyTwoFactorLogin: vi.fn().mockResolvedValue({ token: "jwt-2fa", user: fakeUser }),
      } as unknown as ApiClient;
      const store = createAuthStore({ api, storage: makeStorage() });
      const credential = { id: "credential-1", type: "public-key" };

      await store
        .getState()
        .completeTwoFactor("challenge-1", { method: "passkey", ceremony: "ceremony-1", credential });

      expect(api.verifyTwoFactorLogin).toHaveBeenCalledWith({
        challenge: "challenge-1",
        method: "passkey",
        ceremony: "ceremony-1",
        credential,
      });
      expect(store.getState().status).toBe("authenticated");
    });

    it("keeps the token out of storage in cookie mode", async () => {
      const storage = makeStorage();
      const api = {
        setToken: vi.fn(),
        verifyTwoFactorLogin: vi.fn().mockResolvedValue({ token: "jwt-2fa", user: fakeUser }),
      } as unknown as ApiClient;
      const store = createAuthStore({ api, storage, cookieAuth: true });

      await store.getState().completeTwoFactor("challenge-1", { method: "recovery_code", code: "AAAA-BBBB-CCCC-DDDD" });

      expect(storage.snapshot().multica_token).toBeUndefined();
      expect(api.setToken).not.toHaveBeenCalled();
      expect(store.getState().status).toBe("authenticated");
    });

    it("stays signed out when the second step is refused", async () => {
      const storage = makeStorage();
      const onLogin = vi.fn();
      const api = {
        setToken: vi.fn(),
        verifyTwoFactorLogin: vi
          .fn()
          .mockRejectedValue(new ApiError("invalid code", 400, "", { code: "invalid_code" })),
      } as unknown as ApiClient;
      const store = createAuthStore({ api, storage, onLogin });
      store.setState({ isLoading: false, status: "unauthenticated" });

      await expect(store.getState().completeTwoFactor("challenge-1", { method: "totp", code: "000000" })).rejects.toBeInstanceOf(
        ApiError,
      );

      expect(store.getState().user).toBeNull();
      expect(store.getState().status).toBe("unauthenticated");
      expect(storage.snapshot().multica_token).toBeUndefined();
      expect(onLogin).not.toHaveBeenCalled();
    });
  });

  describe("signing in with a passkey alone", () => {
    const answer = { ceremony: "ceremony-1", credential: { id: "credential-1", type: "public-key" } };

    it("starts the session from the passkey's answer, like any other sign-in", async () => {
      const storage = makeStorage();
      const onLogin = vi.fn();
      const api = {
        setToken: vi.fn(),
        completePasskeyLogin: vi.fn().mockResolvedValue({ token: "jwt-passkey", user: fakeUser }),
      } as unknown as ApiClient;
      const store = createAuthStore({ api, storage, onLogin });
      store.setState({ isLoading: false, status: "unauthenticated", expired: true });

      const user = await store.getState().loginWithPasskey(answer);

      expect(api.completePasskeyLogin).toHaveBeenCalledWith(answer);
      expect(user).toBe(fakeUser);
      expect(storage.snapshot().multica_token).toBe("jwt-passkey");
      expect(api.setToken).toHaveBeenCalledWith("jwt-passkey");
      expect(onLogin).toHaveBeenCalledOnce();
      expect(store.getState()).toMatchObject({
        user: fakeUser,
        status: "authenticated",
        isLoading: false,
        expired: false,
      });
    });

    it("keeps the token out of storage in cookie mode", async () => {
      const storage = makeStorage();
      const api = {
        setToken: vi.fn(),
        completePasskeyLogin: vi.fn().mockResolvedValue({ token: "jwt-passkey", user: fakeUser }),
      } as unknown as ApiClient;
      const store = createAuthStore({ api, storage, cookieAuth: true });

      await store.getState().loginWithPasskey(answer);

      expect(storage.snapshot().multica_token).toBeUndefined();
      expect(api.setToken).not.toHaveBeenCalled();
      expect(store.getState().status).toBe("authenticated");
    });

    it("stays signed out when the passkey is refused", async () => {
      const storage = makeStorage();
      const onLogin = vi.fn();
      const api = {
        setToken: vi.fn(),
        completePasskeyLogin: vi
          .fn()
          .mockRejectedValue(new ApiError("passkey failed", 400, "", { code: "passkey_failed" })),
      } as unknown as ApiClient;
      const store = createAuthStore({ api, storage, onLogin });
      store.setState({ isLoading: false, status: "unauthenticated" });

      await expect(store.getState().loginWithPasskey(answer)).rejects.toBeInstanceOf(ApiError);

      expect(store.getState().user).toBeNull();
      expect(store.getState().status).toBe("unauthenticated");
      expect(storage.snapshot().multica_token).toBeUndefined();
      expect(onLogin).not.toHaveBeenCalled();
    });
  });

  describe("analytics reset on sessionExpired", () => {
    it("passes onlyIfIdentified: true for an anonymous cold-boot 401", () => {
      const resetSpy = vi.spyOn(analytics, "resetAnalytics").mockImplementation(() => {});
      const storage = makeStorage();
      const api = makeApi();
      const store = createAuthStore({ api, storage, cookieAuth: true });

      store.getState().sessionExpired();

      expect(resetSpy).toHaveBeenCalledWith({ onlyIfIdentified: true });
      resetSpy.mockRestore();
    });

    it("forces reset (onlyIfIdentified: false) when a live session or stored token expires", () => {
      const resetSpy = vi.spyOn(analytics, "resetAnalytics").mockImplementation(() => {});
      const storage = makeStorage({ multica_token: "stale-token" });
      const api = makeApi();
      const store = createAuthStore({ api, storage, cookieAuth: false });

      store.getState().sessionExpired();

      expect(resetSpy).toHaveBeenCalledWith({ onlyIfIdentified: false });
      resetSpy.mockRestore();
    });
  });
});

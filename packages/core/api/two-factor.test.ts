// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient, ApiError } from "./client";
import { TWO_FACTOR_UNAVAILABLE, parseTwoFactorRequired } from "./schemas";

afterEach(() => vi.unstubAllGlobals());

function respond(body: unknown, status = 200, headers: Record<string, string> = {}) {
  const fetchMock = vi.fn().mockImplementation(async () =>
    new Response(JSON.stringify(body), {
      status,
      headers: { "Content-Type": "application/json", ...headers },
    }),
  );
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

const client = () => new ApiClient("https://api.example.test");
const user = { id: "user-1", name: "Ada", email: "ada@example.com" };
const codes = ["AAAA-BBBB-CCCC-DDDD", "EEEE-FFFF-GGGG-HHHH"];
const passkey = {
  id: "passkey-1",
  name: "Laptop",
  created_at: "2026-06-01T10:00:00Z",
  last_used_at: null,
};
// What the browser hands back; passed on to the server untouched.
const credential = { id: "credential-1", rawId: "credential-1", type: "public-key", response: { x: "y" } };
const passkeyProof = { method: "passkey" as const, ceremony: "ceremony-1", credential };
const ceremony = {
  ceremony: "ceremony-1",
  options: { challenge: "abc", rpId: "example.test", userVerification: "required" },
  expires_in: 300,
};

describe("two-step verification sign-in", () => {
  it("reads the challenge a first step is refused with", async () => {
    respond(
      {
        error: "two-step verification required",
        code: "two_factor_required",
        challenge: "challenge-1",
        methods: ["totp", "recovery_code"],
        expires_in: 600,
      },
      403,
    );
    const err = await client()
      .verifyCode("ada@example.com", "123456")
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(parseTwoFactorRequired((err as ApiError).body)).toEqual({
      challenge: "challenge-1",
      methods: ["totp", "recovery_code"],
      expiresIn: 600,
    });
  });

  it("keeps methods it does not know and offers both when the list is unreadable", () => {
    expect(
      parseTwoFactorRequired({ code: "two_factor_required", challenge: "c", methods: ["passkey"] }),
    ).toEqual({ challenge: "c", methods: ["passkey"], expiresIn: null });
    expect(
      parseTwoFactorRequired({ code: "two_factor_required", challenge: "c", methods: "totp", expires_in: "soon" }),
    ).toEqual({ challenge: "c", methods: ["totp", "recovery_code"], expiresIn: null });
    expect(parseTwoFactorRequired({ code: "two_factor_required", challenge: "c" })).toEqual({
      challenge: "c",
      methods: ["totp", "recovery_code"],
      expiresIn: null,
    });
  });

  it("is not a challenge without a challenge to answer, or for another error", () => {
    expect(parseTwoFactorRequired({ code: "two_factor_required" })).toBeNull();
    expect(parseTwoFactorRequired({ code: "two_factor_required", challenge: "" })).toBeNull();
    expect(parseTwoFactorRequired({ code: "invalid_code", challenge: "c" })).toBeNull();
    expect(parseTwoFactorRequired("oops")).toBeNull();
    expect(parseTwoFactorRequired(undefined)).toBeNull();
  });

  it("sends the challenge, the method and the code as typed", async () => {
    const fetchMock = respond({ token: "jwt-1", user });
    const session = await client().verifyTwoFactorLogin({
      challenge: "challenge-1",
      method: "recovery_code",
      code: "aaaa-bbbb-cccc-dddd",
    });
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(String(url)).toBe("https://api.example.test/auth/two-factor");
    expect(init.method).toBe("POST");
    expect(JSON.parse(init.body)).toEqual({
      challenge: "challenge-1",
      method: "recovery_code",
      code: "aaaa-bbbb-cccc-dddd",
    });
    expect(session.token).toBe("jwt-1");
    expect(session.user).toMatchObject(user);
  });

  it("sends a passkey's answer with the ceremony it belongs to", async () => {
    const fetchMock = respond({ token: "jwt-1", user });
    await client().verifyTwoFactorLogin({ challenge: "challenge-1", ...passkeyProof });
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(String(url)).toBe("https://api.example.test/auth/two-factor");
    expect(JSON.parse(init.body)).toEqual({
      challenge: "challenge-1",
      method: "passkey",
      ceremony: "ceremony-1",
      credential,
    });
  });

  it("starts the passkey ceremony for a challenge and keeps its options as sent", async () => {
    const fetchMock = respond(ceremony);
    expect(await client().beginTwoFactorLoginPasskey("challenge-1")).toEqual(ceremony);
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(String(url)).toBe("https://api.example.test/auth/two-factor/passkey");
    expect(init.method).toBe("POST");
    expect(JSON.parse(init.body)).toEqual({ challenge: "challenge-1" });
  });

  it.each([
    ["no ceremony", { options: ceremony.options }],
    ["no options", { ceremony: "ceremony-1" }],
    ["options without a challenge", { ceremony: "ceremony-1", options: { rpId: "example.test" } }],
    ["not an object", "ok"],
  ])("fails on a passkey ceremony with %s instead of prompting with it", async (_name, body) => {
    respond(body);
    await expect(client().beginTwoFactorLoginPasskey("challenge-1")).rejects.toThrow(
      "Invalid passkey response",
    );
  });

  it("assumes the usual lifetime for a ceremony that does not say", async () => {
    respond({ ceremony: "ceremony-1", options: ceremony.options, expires_in: "soon" });
    expect((await client().beginTwoFactorLoginPasskey("challenge-1")).expires_in).toBe(300);
  });

  it.each([
    ["no user", { token: "jwt-1" }],
    ["a user without an id", { token: "jwt-1", user: { id: "", email: "ada@example.com" } }],
    ["no token", { user }],
    ["not an object", "ok"],
  ])("signs nobody in on an answer with %s", async (_name, body) => {
    respond(body);
    await expect(
      client().verifyTwoFactorLogin({ challenge: "c", method: "totp", code: "123456" }),
    ).rejects.toThrow("Invalid sign-in response");
  });

  it("keeps the lockout's wait on the error and does not end a session over it", async () => {
    const onUnauthorized = vi.fn();
    respond({ error: "too many attempts", code: "two_factor_locked" }, 429, { "Retry-After": "120" });
    const err = await new ApiClient("https://api.example.test", { onUnauthorized })
      .verifyTwoFactorLogin({ challenge: "c", method: "totp", code: "000000" })
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).retryAfterMs).toBe(120_000);
    expect(onUnauthorized).not.toHaveBeenCalled();
  });
});

describe("signing in with a passkey alone", () => {
  it("starts a ceremony that names no account", async () => {
    const fetchMock = respond(ceremony);
    expect(await client().beginPasskeyLogin()).toEqual(ceremony);
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(String(url)).toBe("https://api.example.test/auth/passkey/begin");
    expect(init.method).toBe("POST");
    expect(init.body).toBeUndefined();
  });

  it("fails on a ceremony it cannot read instead of prompting with it", async () => {
    respond({ ceremony: "ceremony-1", options: { rpId: "example.test" } });
    await expect(client().beginPasskeyLogin()).rejects.toThrow("Invalid passkey response");
  });

  it("sends the passkey's answer with its ceremony and gets the session back", async () => {
    const fetchMock = respond({ token: "jwt-1", user });
    const session = await client().completePasskeyLogin({ ceremony: "ceremony-1", credential });
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(String(url)).toBe("https://api.example.test/auth/passkey/finish");
    expect(init.method).toBe("POST");
    expect(JSON.parse(init.body)).toEqual({ ceremony: "ceremony-1", credential });
    expect(session.token).toBe("jwt-1");
    expect(session.user).toMatchObject(user);
  });

  it.each([
    ["no user", { token: "jwt-1" }],
    ["a user without an id", { token: "jwt-1", user: { id: "", email: "ada@example.com" } }],
    ["no token", { user }],
    ["not an object", "ok"],
  ])("signs nobody in on an answer with %s", async (_name, body) => {
    respond(body);
    await expect(
      client().completePasskeyLogin({ ceremony: "ceremony-1", credential }),
    ).rejects.toThrow("Invalid sign-in response");
  });

  it("reports a refused passkey as an error with its code, and ends no session over it", async () => {
    const onUnauthorized = vi.fn();
    respond({ error: "the passkey could not be verified", code: "passkey_failed" }, 400);
    const err = await new ApiClient("https://api.example.test", { onUnauthorized })
      .completePasskeyLogin({ ceremony: "ceremony-1", credential })
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).status).toBe(400);
    expect(onUnauthorized).not.toHaveBeenCalled();
  });
});

describe("two-step verification settings", () => {
  it("parses the status", async () => {
    respond({
      available: true,
      enabled: true,
      enabled_at: "2026-05-01T10:00:00Z",
      recovery_codes_remaining: 8,
    });
    expect(await client().getTwoFactorStatus()).toMatchObject({
      available: true,
      enabled: true,
      enabled_at: "2026-05-01T10:00:00Z",
      recovery_codes_remaining: 8,
    });
  });

  it("parses the methods and the passkeys", async () => {
    respond({
      available: true,
      enabled: true,
      enabled_at: "2026-05-01T10:00:00Z",
      recovery_codes_remaining: 8,
      totp_available: true,
      totp_enabled: false,
      totp_enabled_at: null,
      passkeys_available: true,
      passkeys: [passkey, { ...passkey, id: "passkey-2", last_used_at: "2026-06-03T08:00:00Z" }],
    });
    expect(await client().getTwoFactorStatus()).toMatchObject({
      enabled: true,
      totp_available: true,
      totp_enabled: false,
      totp_enabled_at: null,
      passkeys_available: true,
      passkeys: [passkey, { ...passkey, id: "passkey-2", last_used_at: "2026-06-03T08:00:00Z" }],
    });
  });

  it("reads a status from before passkeys as an authenticator app and nothing else", async () => {
    respond({
      available: true,
      enabled: true,
      enabled_at: "2026-05-01T10:00:00Z",
      recovery_codes_remaining: 8,
    });
    expect(await client().getTwoFactorStatus()).toMatchObject({
      totp_available: true,
      totp_enabled: true,
      totp_enabled_at: "2026-05-01T10:00:00Z",
      passkeys_available: false,
      passkeys: [],
    });
  });

  it.each([
    ["not a list", "none"],
    ["one without an id", [passkey, { name: "Phone" }]],
  ])("shows no passkeys for a list that is %s", async (_name, passkeys) => {
    respond({ available: true, enabled: true, passkeys_available: "yes", passkeys });
    expect(await client().getTwoFactorStatus()).toMatchObject({
      available: true,
      enabled: true,
      passkeys_available: false,
      passkeys: [],
    });
  });

  it("fills in what an available-but-off status leaves out", async () => {
    respond({ available: true });
    expect(await client().getTwoFactorStatus()).toMatchObject({
      available: true,
      enabled: false,
      enabled_at: null,
      recovery_codes_remaining: 0,
      totp_available: true,
      totp_enabled: false,
      totp_enabled_at: null,
      passkeys_available: false,
      passkeys: [],
    });
  });

  it("reads a server without the feature as not available", async () => {
    respond({ error: "not found" }, 404);
    expect(await client().getTwoFactorStatus()).toEqual(TWO_FACTOR_UNAVAILABLE);
  });

  it.each([
    ["a non-boolean flag", { available: "yes", enabled: true }],
    ["a non-boolean state", { available: true, enabled: "on" }],
    ["no flag", { enabled: true }],
    ["not an object", null],
  ])("falls back to not available on a status with %s", async (_name, body) => {
    respond(body);
    expect(await client().getTwoFactorStatus()).toEqual(TWO_FACTOR_UNAVAILABLE);
    expect(TWO_FACTOR_UNAVAILABLE).toMatchObject({ available: false, enabled: false, passkeys: [] });
  });

  it("still fails on errors that say nothing about availability", async () => {
    respond({ error: "boom" }, 500);
    await expect(client().getTwoFactorStatus()).rejects.toBeInstanceOf(ApiError);
  });

  it("asks for the email code with no body", async () => {
    const fetchMock = respond({ message: "sent" });
    await client().sendTwoFactorEmailCode();
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(String(url)).toBe("https://api.example.test/api/me/two-factor/email-code");
    expect(init.method).toBe("POST");
    expect(init.body).toBeUndefined();
  });

  it("trades the email code for the authenticator secret", async () => {
    const fetchMock = respond({
      secret: "JBSWY3DPEHPK3PXP",
      otpauth_url: "otpauth://totp/Multica:ada@example.com?secret=JBSWY3DPEHPK3PXP",
      expires_in: 900,
    });
    const setup = await client().setupTwoFactorTotp({ emailCode: "123456" });
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(String(url)).toBe("https://api.example.test/api/me/two-factor/totp/setup");
    expect(JSON.parse(init.body)).toEqual({ email_code: "123456" });
    expect(setup).toMatchObject({
      secret: "JBSWY3DPEHPK3PXP",
      otpauth_url: "otpauth://totp/Multica:ada@example.com?secret=JBSWY3DPEHPK3PXP",
      expires_in: 900,
    });
  });

  it.each([
    ["no secret", { otpauth_url: "otpauth://totp/x" }],
    ["an empty link", { secret: "JBSWY3DPEHPK3PXP", otpauth_url: "" }],
    ["not an object", []],
  ])("fails on a setup answer with %s instead of showing an empty code", async (_name, body) => {
    respond(body);
    await expect(client().setupTwoFactorTotp({ emailCode: "123456" })).rejects.toThrow(
      "Invalid two-step verification setup response",
    );
  });

  it("authorizes an authenticator app with a second step once it is on", async () => {
    const fetchMock = respond({ secret: "JBSWY3DPEHPK3PXP", otpauth_url: "otpauth://totp/x" });
    const api = client();
    await api.setupTwoFactorTotp(passkeyProof);
    await api.setupTwoFactorTotp({ method: "recovery_code", code: "AAAA-BBBB-CCCC-DDDD" });
    expect(JSON.parse(fetchMock.mock.calls[0]![1].body)).toEqual(passkeyProof);
    expect(JSON.parse(fetchMock.mock.calls[1]![1].body)).toEqual({
      method: "recovery_code",
      code: "AAAA-BBBB-CCCC-DDDD",
    });
  });

  it("returns the recovery codes when setup is confirmed or the codes are replaced", async () => {
    const fetchMock = respond({ recovery_codes: codes });
    const api = client();
    expect(await api.confirmTwoFactorTotp("654321")).toEqual(codes);
    expect(await api.regenerateTwoFactorRecoveryCodes({ method: "totp", code: "654321" })).toEqual(codes);
    const [confirmUrl, confirmInit] = fetchMock.mock.calls[0]!;
    const [regenerateUrl, regenerateInit] = fetchMock.mock.calls[1]!;
    expect(String(confirmUrl)).toBe("https://api.example.test/api/me/two-factor/totp/confirm");
    expect(JSON.parse(confirmInit.body)).toEqual({ code: "654321" });
    expect(String(regenerateUrl)).toBe("https://api.example.test/api/me/two-factor/recovery-codes");
    expect(JSON.parse(regenerateInit.body)).toEqual({ method: "totp", code: "654321" });
  });

  it.each([
    ["no list", {}],
    ["an empty list", { recovery_codes: [] }],
    ["codes that are not text", { recovery_codes: [1, 2] }],
  ])("fails on replaced recovery codes with %s instead of showing none", async (_name, body) => {
    respond(body);
    await expect(
      client().regenerateTwoFactorRecoveryCodes({ method: "totp", code: "654321" }),
    ).rejects.toThrow("Invalid recovery codes response");
  });

  it("reads no recovery codes as a method added to an account that already had it on", async () => {
    respond({});
    expect(await client().confirmTwoFactorTotp("654321")).toEqual([]);
    respond({ recovery_codes: [] });
    expect(await client().confirmTwoFactorTotp("654321")).toEqual([]);
    // Codes that are there but unreadable are still an error: they are shown once.
    respond({ recovery_codes: [1, 2] });
    await expect(client().confirmTwoFactorTotp("654321")).rejects.toThrow(
      "Invalid recovery codes response",
    );
  });

  it("starts adding a passkey with the emailed code, or with a second step once it is on", async () => {
    const fetchMock = respond(ceremony);
    const api = client();
    expect(await api.beginTwoFactorPasskeyRegistration({ emailCode: "123456" })).toEqual(ceremony);
    await api.beginTwoFactorPasskeyRegistration({ method: "totp", code: "654321" });
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(String(url)).toBe("https://api.example.test/api/me/two-factor/passkeys/register/begin");
    expect(init.method).toBe("POST");
    expect(JSON.parse(init.body)).toEqual({ email_code: "123456" });
    expect(JSON.parse(fetchMock.mock.calls[1]![1].body)).toEqual({ method: "totp", code: "654321" });
  });

  it("stores the passkey the browser created and returns it with any new recovery codes", async () => {
    const fetchMock = respond({ passkey, recovery_codes: codes });
    const api = client();
    expect(
      await api.finishTwoFactorPasskeyRegistration({ ceremony: "ceremony-1", credential, name: "Laptop" }),
    ).toMatchObject({ passkey, recovery_codes: codes });
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(String(url)).toBe("https://api.example.test/api/me/two-factor/passkeys/register/finish");
    expect(JSON.parse(init.body)).toEqual({ ceremony: "ceremony-1", credential, name: "Laptop" });

    // Added to an account that already had it on: no new codes.
    respond({ passkey });
    expect(
      await api.finishTwoFactorPasskeyRegistration({ ceremony: "ceremony-1", credential }),
    ).toMatchObject({ passkey, recovery_codes: [] });
  });

  it.each([
    ["no passkey", { recovery_codes: codes }],
    ["a passkey without an id", { passkey: { name: "Laptop" } }],
    ["codes that are not text", { passkey, recovery_codes: [1, 2] }],
  ])("fails on a stored-passkey answer with %s", async (_name, body) => {
    respond(body);
    await expect(
      client().finishTwoFactorPasskeyRegistration({ ceremony: "ceremony-1", credential }),
    ).rejects.toThrow("Invalid passkey response");
  });

  it("starts the passkey ceremony that proves a settings change, with no body", async () => {
    const fetchMock = respond(ceremony);
    expect(await client().beginTwoFactorPasskeyVerification()).toEqual(ceremony);
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(String(url)).toBe("https://api.example.test/api/me/two-factor/passkeys/verify/begin");
    expect(init.method).toBe("POST");
    expect(init.body).toBeUndefined();
  });

  it("renames a passkey", async () => {
    const fetchMock = respond({ ...passkey, name: "Office" });
    expect(await client().renameTwoFactorPasskey("passkey/1", "Office")).toMatchObject({
      id: "passkey-1",
      name: "Office",
    });
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(String(url)).toBe("https://api.example.test/api/me/two-factor/passkeys/passkey%2F1");
    expect(init.method).toBe("PATCH");
    expect(JSON.parse(init.body)).toEqual({ name: "Office" });
  });

  it("removes a method with a second step and returns the status it leaves", async () => {
    const left = { available: true, enabled: true, totp_enabled: false, passkeys: [passkey] };
    const fetchMock = respond(left);
    const api = client();
    expect(await api.removeTwoFactorPasskey("passkey-2", passkeyProof)).toMatchObject(left);
    expect(await api.removeTwoFactorTotp({ method: "totp", code: "654321" })).toMatchObject(left);
    const [passkeyUrl, passkeyInit] = fetchMock.mock.calls[0]!;
    const [totpUrl, totpInit] = fetchMock.mock.calls[1]!;
    expect(String(passkeyUrl)).toBe(
      "https://api.example.test/api/me/two-factor/passkeys/passkey-2/remove",
    );
    expect(passkeyInit.method).toBe("POST");
    expect(JSON.parse(passkeyInit.body)).toEqual(passkeyProof);
    expect(String(totpUrl)).toBe("https://api.example.test/api/me/two-factor/totp/remove");
    expect(JSON.parse(totpInit.body)).toEqual({ method: "totp", code: "654321" });

    // Removed, but the answer says nothing readable: the caller reads the status again.
    respond("ok");
    expect(await api.removeTwoFactorPasskey("passkey-2", passkeyProof)).toBeNull();
    expect(await api.removeTwoFactorTotp(passkeyProof)).toBeNull();
  });

  it("keeps the last method's refusal as the server's error", async () => {
    respond({ error: "last method", code: "two_factor_last_method" }, 409);
    const err = await client()
      .removeTwoFactorPasskey("passkey-1", passkeyProof)
      .catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).status).toBe(409);
  });

  it("turns it off and reads an unreadable answer as off", async () => {
    const fetchMock = respond({
      available: true,
      enabled: false,
      enabled_at: null,
      recovery_codes_remaining: 0,
    });
    const api = client();
    expect(await api.disableTwoFactor({ method: "recovery_code", code: "AAAA-BBBB-CCCC-DDDD" })).toMatchObject({
      available: true,
      enabled: false,
    });
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(String(url)).toBe("https://api.example.test/api/me/two-factor/disable");
    expect(JSON.parse(init.body)).toEqual({ method: "recovery_code", code: "AAAA-BBBB-CCCC-DDDD" });

    respond("ok");
    expect(await api.disableTwoFactor(passkeyProof)).toMatchObject({
      available: true,
      enabled: false,
      enabled_at: null,
      recovery_codes_remaining: 0,
      totp_enabled: false,
      passkeys: [],
    });
  });
});

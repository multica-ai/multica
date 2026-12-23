// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient, ApiError } from "./client";
import { parseTwoFactorRequired } from "./schemas";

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

  it("fills in what an available-but-off status leaves out", async () => {
    respond({ available: true });
    expect(await client().getTwoFactorStatus()).toMatchObject({
      available: true,
      enabled: false,
      enabled_at: null,
      recovery_codes_remaining: 0,
    });
  });

  it("reads a server without the feature as not available", async () => {
    respond({ error: "not found" }, 404);
    expect(await client().getTwoFactorStatus()).toEqual({
      available: false,
      enabled: false,
      enabled_at: null,
      recovery_codes_remaining: 0,
    });
  });

  it.each([
    ["a non-boolean flag", { available: "yes", enabled: true }],
    ["a non-boolean state", { available: true, enabled: "on" }],
    ["no flag", { enabled: true }],
    ["not an object", null],
  ])("falls back to not available on a status with %s", async (_name, body) => {
    respond(body);
    expect(await client().getTwoFactorStatus()).toEqual({
      available: false,
      enabled: false,
      enabled_at: null,
      recovery_codes_remaining: 0,
    });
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
    const setup = await client().setupTwoFactorTotp("123456");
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
    await expect(client().setupTwoFactorTotp("123456")).rejects.toThrow(
      "Invalid two-step verification setup response",
    );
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
  ])("fails on a recovery-code answer with %s instead of showing none", async (_name, body) => {
    respond(body);
    await expect(client().confirmTwoFactorTotp("654321")).rejects.toThrow(
      "Invalid recovery codes response",
    );
    await expect(
      client().regenerateTwoFactorRecoveryCodes({ method: "totp", code: "654321" }),
    ).rejects.toThrow("Invalid recovery codes response");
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
    expect(await api.disableTwoFactor({ method: "totp", code: "654321" })).toEqual({
      available: true,
      enabled: false,
      enabled_at: null,
      recovery_codes_remaining: 0,
    });
  });
});

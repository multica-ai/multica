// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient, ApiError } from "./client";
import { setSchemaLogger } from "./schema";
import { noopLogger } from "../logger";

const logger = { debug: vi.fn(), info: vi.fn(), warn: vi.fn(), error: vi.fn() };

function respond(body: unknown, status = 200) {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  })));
}

beforeEach(() => {
  vi.clearAllMocks();
  vi.stubGlobal("window", { location: { href: "http://localhost:3000/login" } });
  setSchemaLogger(logger);
});

afterEach(() => {
  setSchemaLogger(noopLogger);
  vi.unstubAllGlobals();
});

describe("sendCode", () => {
  it.each([
    ["http://127.0.0.1:3000", "", true],
    ["http://[::1]:3000", "http://[::1]:8080", true],
    ["https://app.example.test", "http://localhost:8080", false],
    ["http://localhost:3000", "https://api.example.test", false],
    ["http://127.0.0.1.example.test", "", false],
    ["http://localhost.example.test", "", false],
    ["http://192.168.1.2:3000", "", false],
    ["http://localhost:3000", "//192.168.1.2", false],
    ["http://0.0.0.0:3000", "", false],
    ["file:///login", "http://localhost:8080", false],
  ] as const)("checks browser %s and API %s before showing a code", async (href, baseUrl, allowed) => {
    vi.stubGlobal("window", { location: { href } });
    respond({ local_verification_code: "012345" });
    const result = await new ApiClient(baseUrl).sendCode("login@example.test");
    expect(Boolean(result.local_verification_code)).toBe(allowed);
  });

  it("discards codes outside a browser", async () => {
    vi.stubGlobal("window", undefined);
    respond({ local_verification_code: "012345" });
    await expect(new ApiClient("http://localhost:8080").sendCode("login@example.test")).resolves.toEqual({});
  });

  it("returns only a valid local code and preserves leading zeros without logging it", async () => {
    respond({ message: "Verification code sent", local_verification_code: "012345", extra: "ignored" });
    const client = new ApiClient("http://localhost:8080", { logger });

    await expect(client.sendCode("login@example.test")).resolves.toEqual({ local_verification_code: "012345" });
    expect(fetch).toHaveBeenCalledWith("http://localhost:8080/auth/send-code", expect.objectContaining({
      method: "POST", body: JSON.stringify({ email: "login@example.test" }),
    }));
    expect(JSON.stringify(Object.values(logger).map((fn) => fn.mock.calls))).not.toContain("012345");
  });

  it("keeps existing server responses compatible without exposing a code", async () => {
    respond({ message: "Verification code sent" });
    await expect(new ApiClient("").sendCode("login@example.test")).resolves.toEqual({});
  });

  it.each([
    null, 42, "012345", ["012345"],
    { local_verification_code: null },
    { local_verification_code: 123456 },
    { local_verification_code: "12345" },
    { local_verification_code: "1234567" },
    { local_verification_code: " 012345" },
    { local_verification_code: "012345\n" },
    { local_verification_code: "１２３４５６" },
    { local_verification_code: { code: "012345" } },
  ])("ignores malformed optional code payloads without logging their values (%j)", async (body) => {
    respond(body);
    const response = await new ApiClient("", { logger }).sendCode("login@example.test");
    expect(response.local_verification_code).toBeUndefined();
    expect(logger.warn).not.toHaveBeenCalled();
    expect(JSON.stringify(Object.values(logger).map((fn) => fn.mock.calls))).not.toContain("012345");
  });

  it("preserves rate-limit errors instead of presenting a local code", async () => {
    respond({ error: "Too many requests" }, 429);
    await expect(new ApiClient("").sendCode("login@example.test")).rejects.toMatchObject({
      name: ApiError.name, status: 429,
    });
  });
});

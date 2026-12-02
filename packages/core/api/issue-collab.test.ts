// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

afterEach(() => vi.unstubAllGlobals());

describe("issue collaboration tickets", () => {
  it("requests and parses saved state only when asked", async () => {
    const fetchMock = vi.fn().mockImplementation(() => Promise.resolve(new Response(JSON.stringify({
      enabled: true, token: "t", document: "issue:i1", expires_at: "2026-11-21T00:00:00Z", state: "AAE=",
    }), { headers: { "Content-Type": "application/json" } })));
    vi.stubGlobal("fetch", fetchMock);
    const client = new ApiClient("https://api.example.test");
    expect(await client.createIssueCollabTicket("i1", { state: true })).toEqual({
      enabled: true, token: "t", document: "issue:i1", expiresAt: "2026-11-21T00:00:00Z", state: "AAE=",
    });
    expect(fetchMock.mock.calls[0]![0]).toBe("https://api.example.test/api/issues/i1/collab-ticket");
    expect(fetchMock.mock.calls[0]![1].body).toBe(JSON.stringify({ state: true }));
    await client.createIssueCollabTicket("i1");
    expect(fetchMock.mock.calls[1]![1].body).toBeUndefined();
  });

  it("falls back to disabled for malformed or incomplete tickets", async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ enabled: "yes", state: 42 })))
      .mockResolvedValueOnce(new Response(JSON.stringify({ enabled: true, document: "issue:i1" })));
    vi.stubGlobal("fetch", fetchMock);
    const client = new ApiClient("https://api.example.test");
    expect(await client.createIssueCollabTicket("i1", { state: true })).toEqual({ enabled: false });
    expect(await client.createIssueCollabTicket("i1")).toEqual({ enabled: false });
  });
});

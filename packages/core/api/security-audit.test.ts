import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import { EMPTY_SECURITY_AUDIT_PAGE } from "../security-audit/schemas";

afterEach(() => {
  vi.unstubAllGlobals();
});

function respondWith(body: unknown, init: ResponseInit = {}) {
  const fetchMock = vi.fn().mockResolvedValue(
    new Response(typeof body === "string" ? body : JSON.stringify(body), {
      status: 200,
      headers: { "Content-Type": "application/json" },
      ...init,
    }),
  );
  vi.stubGlobal("fetch", fetchMock);
  return { client: new ApiClient("https://api.example.test"), fetchMock };
}

const event = {
  id: "e1",
  occurred_at: "2026-12-17T10:42:08Z",
  workspace_id: "ws-1",
  actor_type: "member",
  actor_id: "u1",
  actor_email: "zhou@example.com",
  credential_type: "pat",
  credential_ref: "mul_8f3c",
  action: "agent.env.revealed",
  target_type: "agent",
  target_id: "a1",
  target_label: "deploy-bot",
  outcome: "success",
  severity: "high",
  client_ip: "198.51.100.23",
  user_agent: "multica-cli/0.9.12",
  client_platform: "cli",
  client_version: "0.9.12",
  request_id: "req_1",
  details: { revealed_keys: ["AWS_ACCESS_KEY_ID"], key_count: 1 },
};

describe("personal security events parsing", () => {
  it("sends the cursor and reads a page", async () => {
    const { client, fetchMock } = respondWith({ events: [event], next_cursor: "next" });
    const page = await client.listMySecurityEvents("c1");
    expect(page.next_cursor).toBe("next");
    expect(page.events[0]?.details).toEqual({ revealed_keys: ["AWS_ACCESS_KEY_ID"], key_count: 1 });
    const url = new URL(String(fetchMock.mock.calls[0]?.[0]));
    expect(url.pathname).toBe("/api/me/security-events");
    expect(Object.fromEntries(url.searchParams)).toEqual({ cursor: "c1" });
  });

  it("fills defaults for missing optional fields and unknown enums", async () => {
    const { client } = respondWith({
      events: [{ id: "e2", action: "future.action", severity: 7, details: null }],
    });
    const page = await client.listMySecurityEvents();
    expect(page.next_cursor).toBeNull();
    expect(page.events[0]).toMatchObject({
      id: "e2",
      action: "future.action",
      severity: "info",
      outcome: "success",
      actor_type: "anonymous",
      actor_id: null,
      client_ip: null,
      details: {},
    });
  });

  it("falls back to an empty page when the response is malformed", async () => {
    let { client } = respondWith({ events: "nope" });
    expect(await client.listMySecurityEvents()).toEqual(EMPTY_SECURITY_AUDIT_PAGE);
    ({ client } = respondWith({ events: [{ action: "auth.logout" }] }));
    expect(await client.listMySecurityEvents()).toEqual(EMPTY_SECURITY_AUDIT_PAGE);
  });
});

import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import { EMPTY_APPS_OVERVIEW, EMPTY_LARK_DOMAINS_RESPONSE } from "./schemas";

afterEach(() => {
  vi.unstubAllGlobals();
});

function respondWith(body: unknown) {
  const fetchMock = vi.fn().mockResolvedValue(
    new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } }),
  );
  vi.stubGlobal("fetch", fetchMock);
  return { client: new ApiClient("https://api.example.test"), fetchMock };
}

const request = {
  id: "r1",
  kind: "action",
  status: "pending",
  agent_id: "a1",
  issue_id: "i1",
  approver_user_id: "u1",
  account_scope: "personal",
  toolkit_slug: "gmail",
  tool_slug: "GMAIL_SEND_EMAIL",
  action_class: "send",
  summary: "Send the report",
  arguments: { to: "x@example.com" },
  error: null,
  reason: null,
  redacted: false,
  expires_at: "2026-11-05T00:00:00Z",
  decided_by: null,
  decided_at: null,
  created_at: "2026-11-04T00:00:00Z",
};

describe("Connected Apps API parsing", () => {
  it("reads the overview and falls back to empty when it is malformed", async () => {
    let { client } = respondWith({
      catalog_mode: "custom",
      allowed_toolkits: ["gmail"],
      can_manage: true,
      team: [],
      personal: [{ id: "c1", toolkit_slug: "gmail", status: "active", connected_at: "t", last_used_at: null }],
      agent_apps: [{ agent_id: "a1", toolkit_slug: "gmail", account_scope: "personal", level: "write" }],
    });
    const overview = await client.getAppsOverview();
    expect(overview.catalog_mode).toBe("custom");
    expect(overview.personal[0]?.connected_by).toBeNull();
    expect(overview.personal[0]?.actions_blocked).toBe(false);
    expect(overview.agent_apps[0]?.level).toBe("write");

    ({ client } = respondWith({ team: "nope" }));
    expect(await client.getAppsOverview()).toEqual(EMPTY_APPS_OVERVIEW);
  });

  it("reads saved account restrictions and tolerates malformed optional flags", async () => {
    const { client } = respondWith({
      catalog_mode: "all", team: [], agent_apps: [],
      personal: [
        { id: "c1", toolkit_slug: "gmail", actions_blocked: true },
        { id: "c2", toolkit_slug: "notion", actions_blocked: "yes" },
      ],
    });
    const overview = await client.getAppsOverview();
    expect(overview.personal.map((c) => c.actions_blocked)).toEqual([true, false]);
  });

  it("maps enum values this client does not know to the cautious ones", async () => {
    const { client } = respondWith({
      catalog_mode: "future_mode",
      team: [],
      personal: [],
      agent_apps: [{ agent_id: "a1", toolkit_slug: "gmail", account_scope: "org", level: "admin" }],
    });
    const overview = await client.getAppsOverview();
    expect(overview.catalog_mode).toBe("curated");
    expect(overview.can_manage).toBe(false);
    expect(overview.agent_apps[0]).toMatchObject({ account_scope: "personal", level: "confirm_writes" });
  });

  it("keeps request details hidden unless the server says otherwise", async () => {
    const { redacted: _redacted, arguments: _args, ...rest } = request;
    const { client } = respondWith({ requests: [{ ...rest, action_class: "transfer_funds" }], next_before: "2026-11-01T00:00:00Z" });
    const page = await client.listAppRequests({ issueId: "i1" });
    expect(page.next_before).toBe("2026-11-01T00:00:00Z");
    expect(page.requests[0]).toMatchObject({ redacted: true, action_class: "send", chat_session_id: null });
  });

  it("sends the history cursor and tolerates a malformed list", async () => {
    const { client, fetchMock } = respondWith({ requests: [{ id: 1 }] });
    const page = await client.listAppRequests({ issueId: "i1", before: "2026-11-01T00:00:00Z" });
    expect(String(fetchMock.mock.calls[0]?.[0])).toContain("before=2026-11-01T00%3A00%3A00Z");
    expect(page).toEqual({ requests: [], next_before: null });
  });

  it("returns null from writes whose response is malformed, so callers refetch", async () => {
    let { client } = respondWith({ id: "r1" });
    expect(await client.approveAppRequest("r1")).toBeNull();
    ({ client } = respondWith({ apps: [{ toolkit_slug: 5 }] }));
    expect(await client.updateAgentApps("a1", { apps: [] })).toBeNull();
    ({ client } = respondWith({ rules: "x" }));
    expect(await client.updateAppRules("gmail", "personal", [])).toBeNull();
    ({ client } = respondWith(request));
    expect(await client.rejectAppRequest("r1")).toMatchObject({ id: "r1", redacted: false });
  });

  it("refuses to redirect without a connect URL", async () => {
    let { client } = respondWith({});
    await expect(client.connectApp("personal", "gmail", "/ws/issues/1")).rejects.toThrow(/malformed/i);
    const ok = respondWith({ redirect_url: "https://connect.example.test" });
    client = ok.client;
    expect(await client.connectApp("personal", "gmail", "/ws/issues/1")).toEqual({ redirect_url: "https://connect.example.test" });
    expect(JSON.parse(String(ok.fetchMock.mock.calls[0]?.[1]?.body))).toEqual({ toolkit_slug: "gmail", return_to: "/ws/issues/1" });

    const desktopOk = respondWith({ redirect_url: "https://connect.example.test/desktop" });
    expect(await desktopOk.client.connectApp("personal", "gmail", "/ws/apps", { desktop: true })).toEqual({
      redirect_url: "https://connect.example.test/desktop",
    });
    expect(JSON.parse(String(desktopOk.fetchMock.mock.calls[0]?.[1]?.body))).toEqual({
      toolkit_slug: "gmail",
      return_to: "/ws/apps",
      desktop: true,
    });
  });

  it("parses issue calls, dropping malformed pages", async () => {
    let { client } = respondWith({
      calls: [{
        id: "c1", agent_id: "a1", account_scope: "team", toolkit_slug: "gmail", tool_slug: "GMAIL_SEND_EMAIL",
        action_class: "send", outcome: "rate_limited", created_at: "t",
      }],
    });
    expect((await client.listIssueAppCalls("i1")).calls[0]).toMatchObject({ task_id: null, error: null, outcome: "rate_limited" });
    ({ client } = respondWith("oops"));
    expect(await client.listIssueAppCalls("i1")).toEqual({ calls: [] });
  });

  it("validates Feishu / Lark CLI app endpoints via parseWithFallback", async () => {
    let { client } = respondWith({
      domains: [{ key: "docs", recommended: true, scopes: ["docx:document"] }],
      existing_app: { brand: "feishu", app_id: "cli_1", status: "active", granted_domains: ["docs"] },
    });
    expect(await client.getLarkAppDomains()).toMatchObject({
      domains: [{ key: "docs", recommended: true }],
      existing_app: { app_id: "cli_1", brand: "feishu" },
    });
    ({ client } = respondWith("bad-payload"));
    expect(await client.getLarkAppDomains()).toEqual(EMPTY_LARK_DOMAINS_RESPONSE);

    ({ client } = respondWith({ session_token: "s1", verification_url: "https://open.feishu.cn/qr", expires_in: 600, interval: 5, brand: "feishu" }));
    expect(await client.beginLarkAppRegister("personal", "feishu")).toMatchObject({ session_token: "s1" });
    ({ client } = respondWith({}));
    await expect(client.beginLarkAppRegister("personal", "feishu")).rejects.toThrow(/malformed/i);

    ({ client } = respondWith({ status: "ready", app_id: "cli_1", brand: "lark" }));
    expect(await client.pollLarkAppRegister("personal", "s1")).toMatchObject({ status: "ready", app_id: "cli_1" });
    ({ client } = respondWith({ status: "bogus" }));
    await expect(client.pollLarkAppRegister("personal", "s1")).rejects.toThrow(/malformed/i);

    ({ client } = respondWith({ status: "ready", app_id: "cli_m", brand: "feishu" }));
    expect(await client.saveLarkManualApp("personal", "feishu", "cli_m", "sec_m")).toMatchObject({ app_id: "cli_m" });
    ({ client } = respondWith({ status: "ready" }));
    await expect(client.saveLarkManualApp("personal", "feishu", "cli_m", "sec_m")).rejects.toThrow(/malformed/i);

    ({ client } = respondWith({ session_token: "a1", verification_url: "https://accounts.feishu.cn/device", expires_in: 240, interval: 5, brand: "feishu", app_id: "cli_1" }));
    expect(await client.beginLarkAppAuth("personal", { domains: ["docs"], replaceScopes: true })).toMatchObject({ session_token: "a1", app_id: "cli_1" });
    ({ client } = respondWith({ session_token: "a1" }));
    await expect(client.beginLarkAppAuth("personal")).rejects.toThrow(/malformed/i);

    ({ client } = respondWith({ status: "connected", app_id: "cli_1", account_name: "Jiayuan" }));
    expect(await client.pollLarkAppAuth("personal", "a1")).toMatchObject({ status: "connected", account_name: "Jiayuan" });
    ({ client } = respondWith({ status: "unknown" }));
    await expect(client.pollLarkAppAuth("personal", "a1")).rejects.toThrow(/malformed/i);
  });
});

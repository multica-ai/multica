import { describe, expect, it, vi } from "vitest";
import {
  isPosthogProxyEnabled,
  proxyPosthog,
  resolvePosthogUpstream,
} from "./posthog-proxy";

describe("isPosthogProxyEnabled", () => {
  it("is disabled by default on self-hosted domains without PostHog config", () => {
    expect(isPosthogProxyEnabled({}, "multica.internal.example")).toBe(false);
    expect(isPosthogProxyEnabled({}, "localhost:3000")).toBe(false);
  });

  it("is enabled automatically on official Multica Cloud hosts", () => {
    expect(isPosthogProxyEnabled({}, "multica.ai")).toBe(true);
    expect(isPosthogProxyEnabled({}, "www.multica.ai")).toBe(true);
    expect(isPosthogProxyEnabled({}, "app.multica.ai")).toBe(true);
  });

  it("is enabled when POSTHOG_API_KEY or POSTHOG_PROXY_ENABLED=true is set", () => {
    expect(isPosthogProxyEnabled({ POSTHOG_API_KEY: "phc_123" }, "selfhost.example")).toBe(true);
    expect(isPosthogProxyEnabled({ POSTHOG_PROXY_ENABLED: "true" }, "selfhost.example")).toBe(true);
  });

  it("honors ANALYTICS_DISABLED=true and POSTHOG_PROXY_ENABLED=false", () => {
    expect(isPosthogProxyEnabled({ ANALYTICS_DISABLED: "true" }, "multica.ai")).toBe(false);
    expect(isPosthogProxyEnabled({ POSTHOG_PROXY_ENABLED: "false" }, "multica.ai")).toBe(false);
  });
});

describe("resolvePosthogUpstream", () => {
  it("maps US and EU ingest hosts to their matching assets hosts", () => {
    expect(resolvePosthogUpstream({})).toEqual({
      apiOrigin: "https://us.i.posthog.com",
      assetsOrigin: "https://us-assets.i.posthog.com",
    });
    expect(resolvePosthogUpstream({ POSTHOG_HOST: "https://eu.i.posthog.com" })).toEqual({
      apiOrigin: "https://eu.i.posthog.com",
      assetsOrigin: "https://eu-assets.i.posthog.com",
    });
  });

  it("keeps custom HTTPS PostHog hosts on the same origin", () => {
    expect(resolvePosthogUpstream({ POSTHOG_HOST: "https://posthog.corp.example/" })).toEqual({
      apiOrigin: "https://posthog.corp.example",
      assetsOrigin: "https://posthog.corp.example",
    });
  });

  it("rejects non-HTTPS upstreams outside test/localhost", () => {
    expect(resolvePosthogUpstream({ POSTHOG_HOST: "http://evil.example", NODE_ENV: "production" })).toBeNull();
  });
});

describe("proxyPosthog", () => {
  it("returns 404 on self-hosted hosts with no PostHog config without calling fetch", async () => {
    const fetchMock = vi.fn();
    const req = new Request("https://selfhost.example/api/relay/e/", {
      method: "POST",
      headers: { host: "selfhost.example" },
      body: JSON.stringify({ event: "$pageview" }),
    });

    const res = await proxyPosthog(req, ["e"], {}, fetchMock);
    expect(res.status).toBe(404);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("forwards ingest events to apiOrigin and strips cookies and auth headers", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ status: 1 }), {
        status: 200,
        headers: {
          "content-type": "application/json",
          "set-cookie": "ph_session=leak; Path=/",
        },
      }),
    );

    const req = new Request("https://multica.ai/api/relay/e/?ip=1&ver=1.176.1", {
      method: "POST",
      headers: {
        host: "multica.ai",
        "content-type": "application/json",
        cookie: "multica_auth=secret-jwt; multica_csrf=secret-csrf",
        authorization: "Bearer secret-pat",
        "x-csrf-token": "secret-csrf",
        "user-agent": "Mozilla/5.0",
        "x-forwarded-for": "203.0.113.5",
      },
      body: JSON.stringify({ event: "$pageview" }),
    });

    const res = await proxyPosthog(req, ["e"], {}, fetchMock);
    expect(res.status).toBe(200);
    expect(res.headers.get("set-cookie")).toBeNull();

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [targetUrl, init] = fetchMock.mock.calls[0] as [URL, RequestInit];
    expect(targetUrl.toString()).toBe("https://us.i.posthog.com/e/?ip=1&ver=1.176.1");

    const forwarded = init.headers as Headers;
    expect(forwarded.get("cookie")).toBeNull();
    expect(forwarded.get("authorization")).toBeNull();
    expect(forwarded.get("x-csrf-token")).toBeNull();
    expect(forwarded.get("content-type")).toBe("application/json");
    expect(forwarded.get("x-forwarded-for")).toBe("203.0.113.5");
  });

  it("routes /static/* paths to the PostHog assets host", async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response("// js", { status: 200 }));
    const req = new Request("https://multica.ai/api/relay/static/array.js", {
      method: "GET",
      headers: { host: "multica.ai" },
    });

    const res = await proxyPosthog(req, ["static", "array.js"], {}, fetchMock);
    expect(res.status).toBe(200);
    const [targetUrl] = fetchMock.mock.calls[0] as [URL];
    expect(targetUrl.toString()).toBe("https://us-assets.i.posthog.com/static/array.js");
  });

  it("rejects path traversal and disallowed methods", async () => {
    const fetchMock = vi.fn();
    const traversal = new Request("https://multica.ai/api/relay/../etc/passwd", {
      method: "GET",
      headers: { host: "multica.ai" },
    });
    expect((await proxyPosthog(traversal, ["..", "etc", "passwd"], {}, fetchMock)).status).toBe(400);

    const del = new Request("https://multica.ai/api/relay/e/", {
      method: "DELETE",
      headers: { host: "multica.ai" },
    });
    expect((await proxyPosthog(del, ["e"], {}, fetchMock)).status).toBe(405);
    expect(fetchMock).not.toHaveBeenCalled();
  });
});

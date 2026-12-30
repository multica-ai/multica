// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { hasLocalMatch } from "next/dist/shared/lib/match-local-pattern";
import {
  getRedirectUrl,
  unstable_getResponseFromNextConfig as getResponseFromNextConfig,
} from "next/experimental/testing/server";

vi.mock("dotenv", () => ({ config: vi.fn() }));
vi.mock("fumadocs-mdx/next", () => ({
  createMDX: () => (config: unknown) => config,
}));

import nextConfig from "./next.config";

describe("image optimization paths", () => {
  it.each([
    "/uploads/workspaces/workspace/attachment.png",
    "/api/attachments/attachment/download",
    "/api/attachments/attachment/signed-download?exp=1&sig=signature",
    "/images/hero.png?url=/uploads/workspaces/workspace/attachment.png",
  ])("rejects private or unexpected sources: %s", (url) => {
    expect(hasLocalMatch(nextConfig.images?.localPatterns, url)).toBe(false);
  });

  it.each(["/images/hero.png", "/usecases/team/screenshot.webp"])(
    "keeps landing images available: %s",
    (url) => {
      expect(hasLocalMatch(nextConfig.images?.localPatterns, url)).toBe(true);
    },
  );
});

describe("daemon requests sent to the website", () => {
  const respond = (url: string) => getResponseFromNextConfig({ url, nextConfig });

  it("are redirected to the API origin on the hosted production site", async () => {
    const response = await respond("https://multica.ai/api/daemon/runtimes/r1/tasks?limit=5");
    // 307 keeps the method and body of a POST.
    expect(response.status).toBe(307);
    expect(getRedirectUrl(response)).toBe(
      "https://api.multica.ai/api/daemon/runtimes/r1/tasks?limit=5",
    );
  });

  it.each([
    "https://staging.multica.ai/api/daemon/heartbeat",
    "https://preview.vercel.app/api/daemon/heartbeat",
    "https://multica.example.com/api/daemon/heartbeat",
    "https://multica.ai.example.com/api/daemon/heartbeat",
    "https://multicaxai/api/daemon/heartbeat",
    "http://localhost:3000/api/daemon/heartbeat",
    "https://multica.ai/api/issues",
    "https://multica.ai/api/daemons",
  ])("leaves other deployments and other routes alone: %s", async (url) => {
    expect(getRedirectUrl(await respond(url))).toBeNull();
  });
});

describe("security response headers", () => {
  it("does not name the framework", () => {
    expect(nextConfig.poweredByHeader).toBe(false);
  });

  it("covers the pages of this app and leaves proxied paths to their server", async () => {
    const entries = (await nextConfig.headers?.()) ?? [];
    expect(entries).toHaveLength(1);
    const { source, headers } = entries[0]!;
    expect(Object.fromEntries(headers.map(({ key, value }) => [key, value]))).toEqual({
      "X-Content-Type-Options": "nosniff",
      "X-Frame-Options": "SAMEORIGIN",
      "Referrer-Policy": "strict-origin-when-cross-origin",
      "Permissions-Policy": "camera=(), geolocation=(), microphone=()",
    });

    // Next anchors a header source and allows a trailing slash.
    const matches = (pathname: string) => new RegExp(`^${source}(?:/)?$`, "i").test(pathname);
    for (const page of [
      "/",
      "/login",
      "/acme/issues",
      "/oauth/authorize",
      "/auth/callback",
      "/apiary/issues",
      "/docs-team/issues",
      "/mcp/issues",
    ]) {
      expect(matches(page), page).toBe(true);
    }
    for (const proxied of [
      "/api",
      "/api/tasks",
      "/v1/events",
      "/ws",
      "/collab",
      "/health",
      "/mcp",
      "/docs/cli",
      "/.well-known/openid-configuration",
    ]) {
      expect(matches(proxied), proxied).toBe(false);
    }
  });
});

describe("NEXT_SKIP_TYPECHECK", () => {
  it("keeps Next.js build typechecking enabled by default", () => {
    expect(nextConfig.typescript?.ignoreBuildErrors).toBeUndefined();
  });

  it("enables typescript.ignoreBuildErrors only when NEXT_SKIP_TYPECHECK=1", async () => {
    const prev = process.env.NEXT_SKIP_TYPECHECK;
    try {
      process.env.NEXT_SKIP_TYPECHECK = "1";
      vi.resetModules();
      const { default: skippedConfig } = await import("./next.config");
      expect(skippedConfig.typescript?.ignoreBuildErrors).toBe(true);

      process.env.NEXT_SKIP_TYPECHECK = "0";
      vi.resetModules();
      const { default: strictConfig } = await import("./next.config");
      expect(strictConfig.typescript?.ignoreBuildErrors).toBeUndefined();
    } finally {
      if (prev === undefined) {
        delete process.env.NEXT_SKIP_TYPECHECK;
      } else {
        process.env.NEXT_SKIP_TYPECHECK = prev;
      }
      vi.resetModules();
    }
  });
});

describe("API rewrites with REMOTE_API_URL configured", () => {
  it("excludes /api/relay/* from backend API rewrites while keeping other API routes proxied", async () => {
    const prevRemote = process.env.REMOTE_API_URL;
    try {
      process.env.REMOTE_API_URL = "https://api.example.test";
      vi.resetModules();
      const { default: proxiedConfig } = await import("./next.config");
      const respond = (url: string) =>
        getResponseFromNextConfig({ url, nextConfig: proxiedConfig });

      for (const path of [
        "/api/relay",
        "/api/relay/",
        "/api/relay/e",
        "/api/relay/e/",
        "/api/relay/static/array.js",
      ]) {
        const res = await respond(`https://multica.ai${path}`);
        expect(res.headers.get("x-middleware-rewrite"), path).toBeNull();
      }

      for (const [path, want] of [
        ["/api", "https://api.example.test/api"],
        ["/api/config", "https://api.example.test/api/config"],
        ["/api/issues/123", "https://api.example.test/api/issues/123"],
        ["/api/relay-extra", "https://api.example.test/api/relay-extra"],
      ] as const) {
        const res = await respond(`https://multica.ai${path}`);
        expect(res.headers.get("x-middleware-rewrite"), path).toBe(want);
      }
    } finally {
      if (prevRemote === undefined) {
        delete process.env.REMOTE_API_URL;
      } else {
        process.env.REMOTE_API_URL = prevRemote;
      }
      vi.resetModules();
    }
  });
});

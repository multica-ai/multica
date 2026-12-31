import type { NextConfig } from "next";
import { config } from "dotenv";
import { resolve } from "path";
import {
  resolveDevDocsUrl,
  resolveDevRemoteApiUrl,
  resolveDocsUrl,
  resolveRemoteApiUrl,
} from "./config/runtime-urls";
import { createMDX } from "fumadocs-mdx/next";

// Load root .env so local next.config.ts rewrites see REMOTE_API_URL / DOCS_URL.
// Production requests use proxy.ts runtime rewrites, which read process.env
// when the Next.js server runs instead of baking these URLs at build time.
config({ path: resolve(__dirname, "../../.env") });

// `next dev` falls back to the conventional localhost upstreams; builds use
// the strict resolvers so prebuilt images keep unset upstreams unproxied.
const isDev = process.env.NODE_ENV === "development";
const remoteApiUrl = isDev
  ? resolveDevRemoteApiUrl(process.env)
  : resolveRemoteApiUrl(process.env);
const docsUrl = isDev
  ? resolveDevDocsUrl(process.env)
  : resolveDocsUrl(process.env);

// Parse hostnames from CORS_ALLOWED_ORIGINS so that Next.js dev server
// allows cross-origin HMR / webpack requests (e.g. from Tailscale IPs).
const allowedDevOrigins = process.env.CORS_ALLOWED_ORIGINS
  ? process.env.CORS_ALLOWED_ORIGINS.split(",")
      .map((origin) => {
        try {
          return new URL(origin.trim()).host;
        } catch {
          return origin.trim();
        }
      })
      .filter(Boolean)
  : undefined;

// Paths that proxy.ts forwards (see config/runtime-urls.ts
// `runtimeRewriteDestination`): the API server and the docs app set their own
// headers. `/oauth`, `/auth` and `/w` are not here because they also hold pages
// of this app; a proxied path below them may get these headers twice with the
// same value, which is harmless.
const proxiedPrefixes = ["api", "v1", "docs", "\\.well-known"];
// Forwarded only as the exact path. `mcp` is a valid workspace slug, so
// /mcp/issues is a page.
const proxiedPaths = ["ws", "collab", "health", "mcp"];

// Whole segments only, so a workspace named /apiary still matches.
const pageSource = `/((?!(?:${proxiedPrefixes.join("|")})(?:/|$)|(?:${proxiedPaths.join("|")})$).*)`;

const securityHeaders = [
  { key: "X-Content-Type-Options", value: "nosniff" },
  { key: "X-Frame-Options", value: "SAMEORIGIN" },
  { key: "Referrer-Policy", value: "strict-origin-when-cross-origin" },
  { key: "Permissions-Policy", value: "camera=(), geolocation=(), microphone=()" },
];

const nextConfig: NextConfig = {
  // Serving under a URL path prefix (reverse-proxy mount). Next.js needs this at
  // build time: it prefixes the router, next/link, and the /_next/ asset URLs.
  // Raw fetch("/api/...") is NOT prefixed, so the deployment must also set
  // NEXT_PUBLIC_API_URL to the prefixed origin.
  ...(process.env.NEXT_PUBLIC_BASE_PATH
    ? {
        basePath: process.env.NEXT_PUBLIC_BASE_PATH,
        assetPrefix: process.env.NEXT_PUBLIC_BASE_PATH,
      }
    : {}),
  ...(process.env.STANDALONE === "true" ? { output: "standalone" as const } : {}),
  // Opt-in for CI jobs where `turbo typecheck` (TypeScript 7) already checks
  // @multica/web after `next typegen`, avoiding a duplicate TypeScript 6 pass
  // inside `next build`. Local and release builds keep typechecking enabled.
  ...(process.env.NEXT_SKIP_TYPECHECK === "1"
    ? { typescript: { ignoreBuildErrors: true } }
    : {}),
  // Otherwise `next dev` writes a generic apps/web/AGENTS.md; agent guidance
  // lives in the root AGENTS.md.
  agentRules: false,
  poweredByHeader: false,
  transpilePackages: ["@multica/core", "@multica/ui", "@multica/views", "@multica/ee"],
  experimental: {
    // Workspace pages are client components over TanStack Query, so a route's
    // RSC payload is the same on every visit. Reusing a visited or prefetched
    // one for 30s lets a click (an Inbox notification, back to an issue just
    // read) render without a server round trip first (MUL-9538).
    staleTimes: { dynamic: 30 },
  },
  ...(allowedDevOrigins && allowedDevOrigins.length > 0
    ? { allowedDevOrigins }
    : {}),
  images: {
    formats: ["image/avif", "image/webp"],
    qualities: [75, 80, 85],
    localPatterns: [
      { pathname: "/images/**", search: "" },
      { pathname: "/usecases/**", search: "" },
    ],
  },
  async headers() {
    return [{ source: pageSource, headers: securityHeaders }];
  },
  async redirects() {
    return [
      {
        // Some daemons were set up with the website as their server URL. Send
        // them to the API origin at the edge instead of proxying every
        // heartbeat and poll. Only the hosted production site matches; other
        // deployments keep the rewrites below, with their own API origin.
        // Temporary, so clients never cache it.
        source: "/api/daemon/:path*",
        has: [{ type: "host", value: "multica\\.ai" }],
        destination: "https://api.multica.ai/api/daemon/:path*",
        permanent: false,
      },
    ];
  },
  async rewrites() {
    return {
      // Run before file-system routes so /docs isn't shadowed by the
      // [workspaceSlug] dynamic segment.
      beforeFiles: docsUrl
        ? [
            {
              source: "/docs",
              destination: `${docsUrl}/docs`,
            },
            {
              source: "/docs/:path*",
              destination: `${docsUrl}/docs/:path*`,
            },
          ]
        : [],
      afterFiles: remoteApiUrl
        ? [
            {
              source: "/v1/:path*",
              destination: `${remoteApiUrl}/v1/:path*`,
            },
            {
              source: "/api",
              destination: `${remoteApiUrl}/api`,
            },
            {
              // Exclude `/api/relay` so the first-party PostHog reverse proxy
              // App Router catch-all runs even when REMOTE_API_URL is set at build time.
              source: "/api/:path((?!relay(?:/|$)).*)",
              destination: `${remoteApiUrl}/api/:path`,
            },
            {
              source: "/ws",
              destination: `${remoteApiUrl}/ws`,
            },
            {
              source: "/collab",
              destination: `${remoteApiUrl}/collab`,
            },
            {
              source: "/health",
              destination: `${remoteApiUrl}/health`,
            },
            {
              source: "/mcp",
              destination: `${remoteApiUrl}/mcp`,
            },
            {
              source: "/w/:slug/mcp",
              destination: `${remoteApiUrl}/w/:slug/mcp`,
            },
            {
              source: "/.well-known/oauth-protected-resource",
              destination: `${remoteApiUrl}/.well-known/oauth-protected-resource`,
            },
            {
              source: "/.well-known/oauth-protected-resource/:path*",
              destination: `${remoteApiUrl}/.well-known/oauth-protected-resource/:path*`,
            },
            {
              source: "/.well-known/oauth-authorization-server",
              destination: `${remoteApiUrl}/.well-known/oauth-authorization-server`,
            },
            {
              source: "/.well-known/openid-configuration",
              destination: `${remoteApiUrl}/.well-known/openid-configuration`,
            },
            {
              source: "/oauth/register",
              destination: `${remoteApiUrl}/oauth/register`,
            },
            {
              source: "/oauth/token",
              destination: `${remoteApiUrl}/oauth/token`,
            },
            {
              source: "/oauth/revoke",
              destination: `${remoteApiUrl}/oauth/revoke`,
            },
            {
              source: "/auth/:path*",
              destination: `${remoteApiUrl}/auth/:path*`,
            },
          ]
        : [],
      fallback: [],
    };
  },
};

const withMDX = createMDX();

export default withMDX(nextConfig);

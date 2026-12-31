import { isOfficialMarketingHost } from "../lib/public-host";

type RuntimeEnv = Record<string, string | undefined>;
type FetchLike = (input: string | URL | Request, init?: RequestInit) => Promise<Response>;

export const POSTHOG_PROXY_PATH = "/api/relay";

const DEFAULT_POSTHOG_HOST = "https://us.i.posthog.com";
const MAX_BODY_BYTES = 2 * 1024 * 1024; // 2 MiB
const UPSTREAM_TIMEOUT_MS = 10_000;

const ALLOWED_METHODS = new Set(["GET", "POST", "HEAD", "OPTIONS"]);

// Strict allowlist of client headers forwarded to PostHog. Critically,
// `cookie`, `authorization`, and `x-csrf-token` are NEVER forwarded so
// Multica session credentials cannot leave the first-party origin.
const ALLOWED_REQUEST_HEADERS = [
  "accept",
  "accept-language",
  "content-encoding",
  "content-type",
  "user-agent",
  "x-forwarded-for",
  "x-real-ip",
] as const;

const RESPONSE_STRIP_HEADERS = new Set([
  "connection",
  "content-encoding",
  "content-length",
  "keep-alive",
  "proxy-authenticate",
  "proxy-authorization",
  "proxy-connection",
  "set-cookie",
  "te",
  "trailer",
  "transfer-encoding",
  "upgrade",
]);

function normalizeHost(raw: string | null | undefined): string {
  if (!raw) return "";
  return raw.split(",", 1)[0]?.trim().toLowerCase().replace(/:\d+$/, "").replace(/\.$/, "") ?? "";
}

function isOfficialCloudHost(hostname: string): boolean {
  const host = normalizeHost(hostname);
  return isOfficialMarketingHost(host) || host === "app.multica.ai";
}

function isTruthyEnv(value: string | undefined): boolean {
  const normalized = (value ?? "").trim().toLowerCase();
  return normalized === "true" || normalized === "1";
}

function isFalsyEnv(value: string | undefined): boolean {
  const normalized = (value ?? "").trim().toLowerCase();
  return normalized === "false" || normalized === "0";
}

/**
 * Enable the first-party PostHog reverse proxy on official Multica Cloud hosts
 * or whenever an operator explicitly configures PostHog on the web server.
 * Self-hosted instances without PostHog configuration stay off by default.
 */
export function isPosthogProxyEnabled(
  env: RuntimeEnv,
  requestHost?: string | null,
): boolean {
  if (isTruthyEnv(env.ANALYTICS_DISABLED)) return false;
  if (isFalsyEnv(env.POSTHOG_PROXY_ENABLED)) return false;
  if (isTruthyEnv(env.POSTHOG_PROXY_ENABLED)) return true;
  if ((env.POSTHOG_API_KEY ?? "").trim() !== "") return true;
  return Boolean(requestHost && isOfficialCloudHost(requestHost));
}

export interface PosthogUpstream {
  apiOrigin: string;
  assetsOrigin: string;
}

export function resolvePosthogUpstream(env: RuntimeEnv): PosthogUpstream | null {
  const raw = (env.POSTHOG_HOST ?? "").trim() || DEFAULT_POSTHOG_HOST;
  let parsed: URL;
  try {
    parsed = new URL(raw);
  } catch {
    return null;
  }
  const allowHttp = env.NODE_ENV === "test" || parsed.hostname === "localhost" || parsed.hostname === "127.0.0.1";
  if (parsed.protocol !== "https:" && !(allowHttp && parsed.protocol === "http:")) {
    return null;
  }
  const apiOrigin = parsed.origin;
  let assetsOrigin = apiOrigin;
  if (parsed.hostname === "us.i.posthog.com") {
    assetsOrigin = "https://us-assets.i.posthog.com";
  } else if (parsed.hostname === "eu.i.posthog.com") {
    assetsOrigin = "https://eu-assets.i.posthog.com";
  }
  return { apiOrigin, assetsOrigin };
}

function isValidPathSegment(segment: string): boolean {
  if (!segment || segment === "." || segment === "..") return false;
  if (segment.includes("/") || segment.includes("\\") || segment.includes("@")) return false;
  for (let i = 0; i < segment.length; i++) {
    const code = segment.charCodeAt(i);
    if (code < 0x20 || code === 0x7f) return false;
  }
  return true;
}

function sanitizeResponseHeaders(source: Headers): Headers {
  const out = new Headers();
  source.forEach((value, key) => {
    if (!RESPONSE_STRIP_HEADERS.has(key.toLowerCase())) {
      out.append(key, value);
    }
  });
  return out;
}

async function readBoundedBody(request: Request): Promise<ArrayBuffer | null | "too_large"> {
  if (request.method === "GET" || request.method === "HEAD" || request.method === "OPTIONS") {
    return null;
  }
  const contentLength = Number(request.headers.get("content-length") ?? "0");
  if (Number.isFinite(contentLength) && contentLength > MAX_BODY_BYTES) {
    return "too_large";
  }
  const body = await request.arrayBuffer();
  if (body.byteLength > MAX_BODY_BYTES) {
    return "too_large";
  }
  return body;
}

/**
 * Forward browser PostHog SDK requests through the first-party origin so
 * ad blockers do not drop paywall / marketing / crash telemetry, while
 * stripping all first-party credentials and keeping self-hosted installs inert.
 */
export async function proxyPosthog(
  request: Request,
  pathSegments: string[],
  env: RuntimeEnv = process.env,
  fetchImpl: FetchLike = fetch,
): Promise<Response> {
  const requestHost =
    request.headers.get("x-forwarded-host") ??
    request.headers.get("host") ??
    new URL(request.url).host;

  if (!isPosthogProxyEnabled(env, requestHost)) {
    return new Response("Not Found", { status: 404 });
  }

  if (!ALLOWED_METHODS.has(request.method)) {
    return new Response("Method Not Allowed", { status: 405 });
  }

  if (pathSegments.length === 0 || !pathSegments.every(isValidPathSegment)) {
    return new Response("Bad Request", { status: 400 });
  }

  const upstream = resolvePosthogUpstream(env);
  if (!upstream) {
    return new Response("Bad Gateway", { status: 502 });
  }

  const isStatic = pathSegments[0] === "static";
  const baseOrigin = isStatic ? upstream.assetsOrigin : upstream.apiOrigin;
  const incomingURL = new URL(request.url);
  const trailingSlash = incomingURL.pathname.endsWith("/") ? "/" : "";
  const targetURL = new URL(`/${pathSegments.join("/")}${trailingSlash}`, baseOrigin);
  targetURL.search = incomingURL.search;

  const headers = new Headers();
  for (const name of ALLOWED_REQUEST_HEADERS) {
    const val = request.headers.get(name);
    if (val) headers.set(name, val);
  }
  headers.set("accept-encoding", "identity");

  const body = await readBoundedBody(request);
  if (body === "too_large") {
    return new Response("Payload Too Large", { status: 413 });
  }

  const timeoutSignal = AbortSignal.timeout(UPSTREAM_TIMEOUT_MS);
  const signal = request.signal
    ? AbortSignal.any([request.signal, timeoutSignal])
    : timeoutSignal;

  try {
    const upstreamRes = await fetchImpl(targetURL, {
      method: request.method,
      headers,
      body: body ?? undefined,
      redirect: "manual",
      signal,
    });
    return new Response(upstreamRes.body, {
      status: upstreamRes.status,
      statusText: upstreamRes.statusText,
      headers: sanitizeResponseHeaders(upstreamRes.headers),
    });
  } catch (error) {
    if (request.signal?.aborted) throw error;
    return new Response("Bad Gateway", { status: 502 });
  }
}

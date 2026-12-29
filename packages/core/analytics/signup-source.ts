// First-touch acquisition attribution capture (zero PostHog dependency).
//
// Shared by apps/web (via packages/core/analytics and AuthInitializer),
// apps/docs (so visitors landing on /docs/* keep their original channel),
// and packages/core/api/client.ts (explicit request-body fallback during signup).

export const SIGNUP_SOURCE_COOKIE = "multica_signup_source";

// Per-value caps keep long UTM parameters or paths from blowing the cookie
// budget. Mirrors server/internal/handler/auth_acquisition.go.
const SIGNUP_SOURCE_VALUE_MAX_LEN = 96;
const SIGNUP_SOURCE_PATH_MAX_LEN = 128;
const SIGNUP_SOURCE_MAX_LEN = 768;

const UTM_KEYS = [
  "utm_source",
  "utm_medium",
  "utm_campaign",
  "utm_content",
  "utm_term",
] as const;

const THIRTY_DAYS_SECONDS = 60 * 60 * 24 * 30;

export function isInternalMulticaHostname(hostname: string): boolean {
  const normalized = hostname.trim().toLowerCase().replace(/\.$/, "");
  return normalized === "multica.ai" || normalized.endsWith(".multica.ai");
}

/**
 * Scope the attribution cookie to `.multica.ai` across official cloud
 * subdomains (www.multica.ai → multica.ai → api.multica.ai), while staying
 * host-only on localhost, IP literals, and self-hosted domains.
 */
export function signupSourceCookieDomain(hostname: string): string {
  return isInternalMulticaHostname(hostname) ? ".multica.ai" : "";
}

/**
 * Sanitize a landing pathname for first-touch attribution: keep only the
 * pathname (no query/hash) and redact capability-bearing invitation tokens.
 */
export function sanitizeLandingPath(rawPath: string | undefined | null): string {
  if (!rawPath) return "";
  const stripped = rawPath.split(/[?#]/, 1)[0]?.trim() ?? "";
  if (!stripped || !stripped.startsWith("/")) return "";
  const redacted = stripped.startsWith("/invite/") ? "/invite/[id]" : stripped;
  return redacted.length > SIGNUP_SOURCE_PATH_MAX_LEN
    ? redacted.slice(0, SIGNUP_SOURCE_PATH_MAX_LEN)
    : redacted;
}

/**
 * Extract only the external referrer origin (scheme + host), dropping raw
 * paths/queries that can carry OAuth `code`/`state` and ignoring internal
 * same-origin or cross-subdomain Multica navigations.
 */
export function safeReferrerOrigin(
  referrer: string,
  currentOrigin?: string,
  currentHostname?: string,
): string {
  if (!referrer) return "";
  try {
    const url = new URL(referrer);
    if (url.protocol !== "http:" && url.protocol !== "https:") return "";
    const curOrigin =
      currentOrigin ??
      (typeof window !== "undefined" ? window.location?.origin : undefined);
    if (curOrigin && url.origin === curOrigin) return "";
    const curHost =
      currentHostname ??
      (typeof window !== "undefined" ? window.location?.hostname : undefined);
    if (
      curHost &&
      isInternalMulticaHostname(curHost) &&
      isInternalMulticaHostname(url.hostname)
    ) {
      return "";
    }
    return url.origin;
  } catch {
    return "";
  }
}

/**
 * On the very first anonymous page load in a browser session, read UTM params,
 * external referrer origin, and sanitized landing path, then stash them in a
 * 30-day first-party cookie that the backend persists on signup.
 *
 * Write-once: if the cookie already exists, subsequent page loads never
 * overwrite the original first touch.
 */
export function captureSignupSource(): void {
  if (typeof window === "undefined" || typeof document === "undefined") return;
  if (readCookie(SIGNUP_SOURCE_COOKIE)) return;

  const source: Record<string, string> = {};
  const cap = (v: string) =>
    v.length > SIGNUP_SOURCE_VALUE_MAX_LEN
      ? v.slice(0, SIGNUP_SOURCE_VALUE_MAX_LEN)
      : v;

  try {
    const search = window.location?.search ?? "";
    if (search) {
      const params = new URLSearchParams(search);
      for (const key of UTM_KEYS) {
        const v = params.get(key)?.trim();
        if (v) source[key] = cap(v);
      }
    }
  } catch {
    // URL APIs unavailable — skip silently.
  }

  const refOrigin = safeReferrerOrigin(document.referrer);
  if (refOrigin) source.referrer_origin = cap(refOrigin);

  const landingPath = sanitizeLandingPath(window.location?.pathname);
  if (landingPath) source.landing_path = landingPath;

  if (Object.keys(source).length === 0) return;

  const payload = JSON.stringify(source);
  // Drop rather than mid-JSON truncate — a half-string would fail to parse
  // on the backend and the attribution would be worse than missing.
  if (payload.length > SIGNUP_SOURCE_MAX_LEN) return;

  const domain = signupSourceCookieDomain(window.location?.hostname ?? "");
  const domainAttr = domain ? `; domain=${domain}` : "";
  const secureAttr = window.location?.protocol === "https:" ? "; secure" : "";

  document.cookie = `${SIGNUP_SOURCE_COOKIE}=${encodeURIComponent(payload)}; path=/; max-age=${THIRTY_DAYS_SECONDS}; samesite=lax${domainAttr}${secureAttr}`;
}

/**
 * Return the stored first-touch attribution JSON string for explicit
 * request-body fallback during signup (covers split-origin setups where
 * cookies cannot cross hosts).
 */
export function getSignupSourcePayload(): string | undefined {
  const raw = readCookie(SIGNUP_SOURCE_COOKIE).trim();
  if (!raw || raw.length > SIGNUP_SOURCE_MAX_LEN) return undefined;
  return raw;
}

function readCookie(name: string): string {
  if (typeof document === "undefined") return "";
  const prefix = `${name}=`;
  const parts = document.cookie ? document.cookie.split("; ") : [];
  for (const part of parts) {
    if (part.startsWith(prefix)) {
      try {
        return decodeURIComponent(part.slice(prefix.length));
      } catch {
        return "";
      }
    }
  }
  return "";
}

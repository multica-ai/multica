import { FEATURE_LOCKED_CODE } from "@multica/core/billing";
import { GITHUB_GRANT_PARAM } from "@multica/core/github";

const APP_SLUG_PATTERN = /^[a-z0-9][a-z0-9_-]{0,127}$/i;
const CONNECT_FAILED = "composio_connect_failed";

export const OPEN_DESKTOP_FALLBACK_URL = "multica://open";

/** Same-origin relative app path (mirrors server composio.SafeReturnPath). */
export function isSafeReturnPath(value: string): boolean {
  if (!value || value.length > 512 || !value.startsWith("/")) return false;
  if (value.startsWith("//") || value.startsWith("/\\")) return false;
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code < 0x20 || code === 0x7f || value[i] === "\\") return false;
  }
  return true;
}

/**
 * Build the `multica://apps/callback` deep link from `/apps/return` query
 * params. Returns null when no recognized connect outcome is present so a
 * stray visit does not launch an empty callback.
 */
export function buildDesktopAppConnectCallbackUrl(
  searchParams: Pick<URLSearchParams, "get">,
): string | null {
  const connected = searchParams.get("app_connected")?.trim() ?? "";
  const connectError = searchParams.get("app_connect_error")?.trim() ?? "";
  const genericError = searchParams.get("error")?.trim() ?? "";
  const reason = searchParams.get("app_connect_error_reason")?.trim() ?? "";
  const returnTo = searchParams.get("return_to") ?? "";

  const params = new URLSearchParams();
  if (APP_SLUG_PATTERN.test(connected)) {
    params.set("app_connected", connected.toLowerCase());
  } else if (APP_SLUG_PATTERN.test(connectError)) {
    params.set("app_connect_error", connectError.toLowerCase());
    if (reason === FEATURE_LOCKED_CODE) {
      params.set("app_connect_error_reason", FEATURE_LOCKED_CODE);
    }
  } else if (genericError === CONNECT_FAILED) {
    params.set("error", CONNECT_FAILED);
    if (reason === FEATURE_LOCKED_CODE) {
      params.set("app_connect_error_reason", FEATURE_LOCKED_CODE);
    }
  } else {
    return null;
  }

  if (isSafeReturnPath(returnTo)) {
    params.set("return_to", returnTo);
  }

  return `multica://apps/callback?${params.toString()}`;
}

/**
 * The Settings path that confirms a GitHub connection started from Desktop, or
 * null when the visit carries no grant. Desktop opens it through
 * `multica://open/settings`; versions that do not know that link confirm at the
 * same path in the browser.
 */
export function buildGitHubConfirmPath(
  searchParams: Pick<URLSearchParams, "get">,
): string | null {
  const grant = searchParams.get(GITHUB_GRANT_PARAM);
  const returnTo = searchParams.get("return_to") ?? "";
  if (!grant || !isSafeReturnPath(returnTo)) return null;
  const url = new URL(returnTo, "https://web.multica.invalid");
  url.searchParams.set(GITHUB_GRANT_PARAM, grant);
  return url.pathname + url.search;
}

export function buildGitHubConfirmDeepLink(confirmPath: string): string {
  const origin = typeof window === "undefined" ? "" : window.location.origin;
  return `multica://open/settings?url=${encodeURIComponent(origin + confirmPath)}`;
}

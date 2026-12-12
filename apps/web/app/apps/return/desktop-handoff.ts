import { FEATURE_LOCKED_CODE } from "@multica/core/billing";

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

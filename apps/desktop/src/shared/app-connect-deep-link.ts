import { parseWorkspaceSlug } from "./workspace-window";

export const APP_CONNECT_CALLBACK_CHANNEL = "apps:connect-callback";

const APP_SLUG_PATTERN = /^[a-z0-9][a-z0-9_-]{0,127}$/i;
const CONNECT_FAILED = "composio_connect_failed";
const FEATURE_LOCKED_CODE = "feature_locked";

export interface AppConnectDeepLink {
  kind: "connected" | "error";
  appSlug: string | null;
  reason: typeof FEATURE_LOCKED_CODE | null;
  returnTo: string | null;
  workspaceSlug: string | null;
}

function isSafeReturnPath(value: string): boolean {
  if (!value || value.length > 512 || !value.startsWith("/")) return false;
  if (value.startsWith("//") || value.startsWith("/\\")) return false;
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code < 0x20 || code === 0x7f || value[i] === "\\") return false;
  }
  return true;
}

function extractWorkspaceSlug(returnTo: string | null): string | null {
  if (!returnTo) return null;
  const pathname = returnTo.split("?")[0] ?? "";
  const firstSegment = pathname.split("/")[1] ?? "";
  if (!firstSegment) return null;
  try {
    return parseWorkspaceSlug(decodeURIComponent(firstSegment));
  } catch {
    return null;
  }
}

/**
 * Parse `multica://apps/callback?...`, delivered by `/apps/return` after a
 * browser-based Connect App OAuth flow started from Desktop finishes.
 */
export function parseAppConnectDeepLink(
  value: string,
): AppConnectDeepLink | null {
  try {
    const link = new URL(value);
    if (
      link.protocol !== "multica:" ||
      link.host !== "apps" ||
      link.pathname !== "/callback"
    ) {
      return null;
    }

    const connected = link.searchParams.get("app_connected")?.trim() ?? "";
    const connectError =
      link.searchParams.get("app_connect_error")?.trim() ?? "";
    const genericError = link.searchParams.get("error")?.trim() ?? "";
    const rawReason =
      link.searchParams.get("app_connect_error_reason")?.trim() ?? "";
    const rawReturnTo = link.searchParams.get("return_to") ?? "";
    const returnTo = isSafeReturnPath(rawReturnTo) ? rawReturnTo : null;
    const workspaceSlug = extractWorkspaceSlug(returnTo);
    const reason =
      rawReason === FEATURE_LOCKED_CODE ? FEATURE_LOCKED_CODE : null;

    if (APP_SLUG_PATTERN.test(connected)) {
      return {
        kind: "connected",
        appSlug: connected.toLowerCase(),
        reason: null,
        returnTo,
        workspaceSlug,
      };
    }

    if (APP_SLUG_PATTERN.test(connectError)) {
      return {
        kind: "error",
        appSlug: connectError.toLowerCase(),
        reason,
        returnTo,
        workspaceSlug,
      };
    }

    if (genericError === CONNECT_FAILED) {
      return {
        kind: "error",
        appSlug: null,
        reason,
        returnTo,
        workspaceSlug,
      };
    }

    return null;
  } catch {
    return null;
  }
}

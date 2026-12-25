const IN_APP_WEBVIEW_RE =
  /Lark|Feishu|MicroMessenger|wxwork|DingTalk|Slack|Electron|Line\/|FBAN|FBAV|Instagram/i;
const FIREFOX_RE = /Firefox\/|FxiOS\//i;
const CHROMIUM_DESKTOP_RE = /(?:Chrome|Chromium|Edg)\//i;

/**
 * Whether this browser silently ignores an unregistered `multica://` protocol
 * launch without turning the page into an error screen or showing an OS/browser
 * error alert every time.
 *
 * Standalone desktop Chromium browsers (Chrome, Edge, Arc, Brave, Opera,
 * Vivaldi) fail silently when no handler is registered. Safari pops a native
 * "cannot open the page because the address is invalid" alert; Firefox replaces
 * the tab with an error page on top-level navigation; IM WebViews (Feishu/Lark,
 * WeCom, DingTalk, etc.) vary and cannot be relied on to fail silently. Those
 * browsers only auto-open once this browser has confirmed Desktop is installed.
 */
export function canSilentlyAttemptUnconfirmedAutoOpen(
  userAgent: string = typeof navigator === "undefined"
    ? ""
    : navigator.userAgent,
): boolean {
  if (!userAgent) return false;
  if (IN_APP_WEBVIEW_RE.test(userAgent)) return false;
  if (FIREFOX_RE.test(userAgent)) return false;
  return CHROMIUM_DESKTOP_RE.test(userAgent);
}

export function isFirefoxBrowser(
  userAgent: string = typeof navigator === "undefined"
    ? ""
    : navigator.userAgent,
): boolean {
  return FIREFOX_RE.test(userAgent);
}

/**
 * Launch a `multica://` deep link safely.
 *
 * - On Firefox, dispatch via a temporary hidden iframe so an unregistered
 *   protocol never replaces the active web page with Firefox's error screen.
 * - On Chromium/Safari and other browsers, use `window.location.href` (Chrome
 *   blocks hidden-iframe protocol launches without user activation, and keeps
 *   the page intact when a scheme has no handler).
 */
export function launchDesktopDeepLink(
  deepLinkUrl: string,
  options?: { userAgent?: string },
): void {
  if (typeof window === "undefined") return;
  if (!deepLinkUrl.startsWith("multica://")) return;

  const ua = options?.userAgent ?? navigator.userAgent;
  if (isFirefoxBrowser(ua) && typeof document !== "undefined" && document.body) {
    const iframe = document.createElement("iframe");
    iframe.style.display = "none";
    iframe.setAttribute("aria-hidden", "true");
    iframe.src = deepLinkUrl;
    document.body.appendChild(iframe);
    window.setTimeout(() => {
      iframe.remove();
    }, 1000);
    return;
  }

  // eslint-disable-next-line no-restricted-syntax -- deliberate multica:// custom-protocol handoff from web to Multica Desktop
  window.location.href = deepLinkUrl;
}

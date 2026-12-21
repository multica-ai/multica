/**
 * Operator-configurable public links and entry-point switches, delivered by
 * `/api/config` on self-hosted deployments. The server validates every value;
 * the client re-checks the shapes it renders into `href`s so a
 * malformed or hostile value degrades to the official default instead of
 * reaching the DOM.
 */

export const OFFICIAL_DOCS_URL = "https://multica.ai/docs";
export const OFFICIAL_SUPPORT_EMAIL = "support@multica.ai";
export const OFFICIAL_FEEDBACK_URL = "https://github.com/multica-ai/multica/issues";
export interface PublicLinks {
  /** Configured docs root: an absolute http(s) URL or a same-origin path. Empty = official docs. */
  docsUrl: string;
  /** Empty = official support address. */
  supportEmail: string;
  /** Empty = official issue tracker. */
  feedbackUrl: string;
  feedbackDisabled: boolean;
  officialLinksHidden: boolean;
  githubStarsDisabled: boolean;
}

export const DEFAULT_PUBLIC_LINKS: PublicLinks = {
  docsUrl: "",
  supportEmail: "",
  feedbackUrl: "",
  feedbackDisabled: false,
  officialLinksHidden: false,
  githubStarsDisabled: false,
};

const EMAIL_RE = /^[A-Za-z0-9._%+-]{1,64}@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}$/;

function trimTrailingSlash(value: string): string {
  return value.trim().replace(/\/+$/, "");
}

// Whitespace and control characters. `new URL()` silently strips tabs and
// newlines, so a value carrying them would not round-trip as written.
// eslint-disable-next-line no-control-regex
const UNSAFE_URL_CHARS_RE = /[\s\u0000-\u001f\u007f]/;

/** Absolute http(s) URL without credentials, normalized; otherwise "". */
export function cleanHttpUrl(raw: string | undefined): string {
  if (!raw) return "";
  const value = trimTrailingSlash(raw);
  if (UNSAFE_URL_CHARS_RE.test(value)) return "";
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    return "";
  }
  const schemeOk = url.protocol === "http:" || url.protocol === "https:";
  if (!schemeOk || !url.host || url.username || url.password) return "";
  return value;
}

/** A clean same-origin absolute path ("/docs"); protocol-relative and dot segments are rejected. */
function cleanSameOriginPath(raw: string): string {
  const value = trimTrailingSlash(raw);
  if (
    !value.startsWith("/") ||
    value.startsWith("//") ||
    /[\\?#]/.test(value) ||
    UNSAFE_URL_CHARS_RE.test(value) ||
    value.includes("..")
  ) {
    return "";
  }
  return value;
}

function cleanDocsUrl(raw: string | undefined): string {
  if (!raw) return "";
  return cleanHttpUrl(raw) || cleanSameOriginPath(raw);
}

/** Normalizes the `/api/config` fields into the shape the store keeps. */
export function publicLinksFromConfig(cfg: {
  docs_url?: string;
  support_email?: string;
  feedback_url?: string;
  feedback_disabled?: boolean;
  official_links_hidden?: boolean;
  github_stars_disabled?: boolean;
}): PublicLinks {
  const supportEmail = cfg.support_email?.trim() ?? "";
  return {
    docsUrl: cleanDocsUrl(cfg.docs_url),
    supportEmail: EMAIL_RE.test(supportEmail) ? supportEmail : "",
    feedbackUrl: cleanHttpUrl(cfg.feedback_url),
    feedbackDisabled: cfg.feedback_disabled === true,
    officialLinksHidden: cfg.official_links_hidden === true,
    githubStarsDisabled: cfg.github_stars_disabled === true,
  };
}

/**
 * The docs root links should use. A same-origin path resolves against the
 * app origin (the web origin, or the configured app URL on desktop); without a
 * usable http(s) origin it falls back to the official docs.
 */
export function resolveDocsBaseUrl(docsUrl: string, appOrigin: string | null | undefined): string {
  if (!docsUrl) return OFFICIAL_DOCS_URL;
  if (!docsUrl.startsWith("/")) return docsUrl;
  const origin = cleanHttpUrl(appOrigin ?? undefined);
  if (!origin) return OFFICIAL_DOCS_URL;
  try {
    return `${new URL(origin).origin}${docsUrl}`;
  } catch {
    return OFFICIAL_DOCS_URL;
  }
}

import { isIssueUuid } from "../issues/canonical-id";
import { isGlobalPath } from "../paths";

export const OPEN_IN_WEB_QUERY_PARAM = "open_in_web";

export type DesktopDeepLinkKind = "issue" | "chat" | "project" | "doc";

export interface DesktopHandoffTarget {
  kind: DesktopDeepLinkKind;
  workspaceSlug: string;
  /** Canonical app-relative path (preserving query without open_in_web and hash). */
  path: string;
  /** Human-readable identifier when available (e.g. "MUL-123" for non-UUID issues). */
  displayIdentifier: string | null;
}

const WORKSPACE_SLUG_PATTERN = /^[a-z0-9][a-z0-9-]{0,62}$/;
const ENTITY_REF_PATTERN = /^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$/;
const CHAT_SESSION_PATTERN = /^[0-9A-Za-z][0-9A-Za-z-]{0,63}$/;
const MAX_HANDOFF_PATH_LENGTH = 2_048;

const ISSUE_MIN_VERSION = "0.8.2";
const CHAT_MIN_VERSION = "0.13.0";
// Project and doc deep links were added after v0.17.4. Clients on or below
// 0.17.4 ignore open/project and open/doc links, so auto-open requires a
// strictly newer release.
export const PROJECT_DOC_MIN_EXCLUSIVE_VERSION = "0.17.4";

interface ParsedSemver {
  major: number;
  minor: number;
  patch: number;
  prerelease: string[];
}

const SEMVER_PATTERN =
  /^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z.-]+)?$/;

function parseSemver(raw: string): ParsedSemver | null {
  const match = SEMVER_PATTERN.exec(raw.trim());
  if (!match) return null;
  const major = Number(match[1]);
  const minor = Number(match[2]);
  const patch = Number(match[3]);
  if (
    !Number.isSafeInteger(major) ||
    !Number.isSafeInteger(minor) ||
    !Number.isSafeInteger(patch)
  ) {
    return null;
  }
  const prerelease = match[4] ? match[4].split(".") : [];
  return { major, minor, patch, prerelease };
}

function comparePrereleaseIdentifiers(a: string, b: string): number {
  const aNum = /^\d+$/.test(a);
  const bNum = /^\d+$/.test(b);
  if (aNum && bNum) return Number(a) - Number(b);
  if (aNum) return -1;
  if (bNum) return 1;
  return a < b ? -1 : a > b ? 1 : 0;
}

/**
 * Compare two SemVer strings. Returns negative if a < b, 0 if equal,
 * positive if a > b, or null if either string is not valid SemVer.
 */
export function compareSemver(a: string, b: string): number | null {
  const pa = parseSemver(a);
  const pb = parseSemver(b);
  if (!pa || !pb) return null;
  if (pa.major !== pb.major) return pa.major - pb.major;
  if (pa.minor !== pb.minor) return pa.minor - pb.minor;
  if (pa.patch !== pb.patch) return pa.patch - pb.patch;

  if (pa.prerelease.length === 0 && pb.prerelease.length === 0) return 0;
  if (pa.prerelease.length === 0) return 1;
  if (pb.prerelease.length === 0) return -1;

  const len = Math.max(pa.prerelease.length, pb.prerelease.length);
  for (let i = 0; i < len; i++) {
    const ai = pa.prerelease[i];
    const bi = pb.prerelease[i];
    if (ai === undefined) return -1;
    if (bi === undefined) return 1;
    const cmp = comparePrereleaseIdentifiers(ai, bi);
    if (cmp !== 0) return cmp;
  }
  return 0;
}

/**
 * Whether a Desktop client of `version` handles `multica://open/<kind>`.
 * Unknown or unparseable versions always return false.
 */
export function supportsDesktopDeepLinkKind(
  version: string | null | undefined,
  kind: DesktopDeepLinkKind,
): boolean {
  if (!version) return false;
  switch (kind) {
    case "issue": {
      const cmp = compareSemver(version, ISSUE_MIN_VERSION);
      return cmp !== null && cmp >= 0;
    }
    case "chat": {
      const cmp = compareSemver(version, CHAT_MIN_VERSION);
      return cmp !== null && cmp >= 0;
    }
    case "project":
    case "doc": {
      const cmp = compareSemver(version, PROJECT_DOC_MIN_EXCLUSIVE_VERSION);
      return cmp !== null && cmp > 0;
    }
  }
}

function parseRelativeUrl(raw: string): URL | null {
  if (!raw || !raw.startsWith("/") || raw.startsWith("//")) return null;
  if (raw.length > MAX_HANDOFF_PATH_LENGTH) return null;
  // eslint-disable-next-line no-control-regex -- reject control chars and backslashes
  if (/[\x00-\x1f\\]/.test(raw)) return null;
  try {
    const url = new URL(raw, "https://web.multica.invalid");
    if (url.origin !== "https://web.multica.invalid") return null;
    return url;
  } catch {
    return null;
  }
}

/**
 * Remove the one-time `open_in_web` query param from an app-relative path,
 * preserving all other query parameters and any `#hash` fragment.
 */
export function stripOpenInWebParam(rawPath: string): {
  path: string;
  hadParam: boolean;
} {
  const url = parseRelativeUrl(rawPath);
  if (!url) return { path: rawPath, hadParam: false };
  const hadParam = url.searchParams.has(OPEN_IN_WEB_QUERY_PARAM);
  if (!hadParam) return { path: rawPath, hadParam: false };
  url.searchParams.delete(OPEN_IN_WEB_QUERY_PARAM);
  const query = url.searchParams.toString();
  const clean = `${url.pathname}${query ? `?${query}` : ""}${url.hash}`;
  return { path: clean, hadParam: true };
}

/**
 * Parse an app-relative path into a supported Desktop deep-link target
 * (issue detail, chat session, project detail, or doc detail/history).
 * Collection pages, global routes, and unsupported paths return null.
 */
export function parseDesktopHandoffTarget(
  rawPath: string,
): DesktopHandoffTarget | null {
  const { path: cleanPath } = stripOpenInWebParam(rawPath);
  const url = parseRelativeUrl(cleanPath);
  if (!url) return null;
  if (isGlobalPath(url.pathname)) return null;

  const segments = url.pathname.split("/");
  if (segments.length < 3 || segments[0] !== "") return null;

  let workspaceSlug: string;
  try {
    workspaceSlug = decodeURIComponent(segments[1] ?? "");
  } catch {
    return null;
  }
  if (!WORKSPACE_SLUG_PATTERN.test(workspaceSlug)) return null;

  const section = segments[2];
  if (section === "issues" && segments.length === 4) {
    let ref: string;
    try {
      ref = decodeURIComponent(segments[3] ?? "");
    } catch {
      return null;
    }
    if (!ENTITY_REF_PATTERN.test(ref)) return null;
    const path = `/${workspaceSlug}/issues/${encodeURIComponent(ref)}${url.search}${url.hash}`;
    if (path.length > MAX_HANDOFF_PATH_LENGTH) return null;
    return {
      kind: "issue",
      workspaceSlug,
      path,
      displayIdentifier: isIssueUuid(ref) ? null : ref,
    };
  }

  if (section === "chat" && segments.length === 3) {
    const session = url.searchParams.get("session");
    if (!session || !CHAT_SESSION_PATTERN.test(session)) return null;
    const path = `/${workspaceSlug}/chat?session=${session}`;
    return {
      kind: "chat",
      workspaceSlug,
      path,
      displayIdentifier: null,
    };
  }

  if (section === "projects" && segments.length === 4) {
    let projectId: string;
    try {
      projectId = decodeURIComponent(segments[3] ?? "");
    } catch {
      return null;
    }
    if (!ENTITY_REF_PATTERN.test(projectId)) return null;
    const path = `/${workspaceSlug}/projects/${encodeURIComponent(projectId)}${url.search}${url.hash}`;
    if (path.length > MAX_HANDOFF_PATH_LENGTH) return null;
    return {
      kind: "project",
      workspaceSlug,
      path,
      displayIdentifier: null,
    };
  }

  if (section === "docs") {
    const isDetail = segments.length === 4;
    const isHistory = segments.length === 5 && segments[4] === "history";
    if (!isDetail && !isHistory) return null;
    let docId: string;
    try {
      docId = decodeURIComponent(segments[3] ?? "");
    } catch {
      return null;
    }
    if (docId === "folders" || !ENTITY_REF_PATTERN.test(docId)) return null;
    const suffix = isHistory ? "/history" : "";
    const path = `/${workspaceSlug}/docs/${encodeURIComponent(docId)}${suffix}${url.search}${url.hash}`;
    if (path.length > MAX_HANDOFF_PATH_LENGTH) return null;
    return {
      kind: "doc",
      workspaceSlug,
      path,
      displayIdentifier: null,
    };
  }

  return null;
}

/**
 * Build a `multica://open/<kind>?url=...` deep link for a supported path, or
 * return null for unsupported paths or invalid origins.
 */
export function buildDesktopDeepLinkUrl(
  pathOrTarget: string | DesktopHandoffTarget,
  origin: string,
): string | null {
  const target =
    typeof pathOrTarget === "string"
      ? parseDesktopHandoffTarget(pathOrTarget)
      : pathOrTarget;
  if (!target) return null;
  let normalizedOrigin: string;
  try {
    const parsedOrigin = new URL(origin);
    if (!["http:", "https:"].includes(parsedOrigin.protocol)) return null;
    normalizedOrigin = parsedOrigin.origin;
  } catch {
    return null;
  }
  const fullUrl = normalizedOrigin + target.path;
  return `multica://open/${target.kind}?url=${encodeURIComponent(fullUrl)}`;
}

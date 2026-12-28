import { parseDocWindowPath, parseIssueWindowPath } from "./entity-window";
import { parseWorkspaceSlug } from "./workspace-window";

/**
 * `multica://open/issue?url=…`, `multica://open/chat?url=…`,
 * `multica://open/project?url=…`, and `multica://open/doc?url=…`, the links
 * another app uses to open an issue, chat session, project, or doc in the
 * desktop app.
 */
export type IssueDeepLinkKind = "issue" | "chat" | "project" | "doc";

export type IssueDeepLink =
  | { kind: IssueDeepLinkKind; workspaceSlug: string; path: string }
  | { kind: "other-instance" };

const CHAT_SESSION_PATTERN = /^[0-9A-Za-z][0-9A-Za-z-]{0,63}$/;
const PROJECT_ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$/;
const MAX_DEEP_LINK_PATH_LENGTH = 2_048;

const PATHNAME_TO_KIND: Readonly<Record<string, IssueDeepLinkKind>> = {
  "/issue": "issue",
  "/chat": "chat",
  "/project": "project",
  "/doc": "doc",
};

/** Never interpret a workspace entity or chat session against a different server. */
export function parseIssueDeepLink(
  value: string,
  appUrl: string,
): IssueDeepLink | null {
  try {
    const link = new URL(value);
    if (link.protocol !== "multica:" || link.host !== "open") return null;
    const kind = PATHNAME_TO_KIND[link.pathname] ?? null;
    if (!kind) return null;
    const url = new URL(link.searchParams.get("url") ?? "");
    if (
      !["http:", "https:"].includes(url.protocol) ||
      url.username ||
      url.password
    ) return null;
    const app = new URL(appUrl);
    const basePath = app.pathname.replace(/\/+$/, "");
    if (url.origin !== app.origin || !url.pathname.startsWith(`${basePath}/`)) {
      return { kind: "other-instance" };
    }
    const appPath = url.pathname.slice(basePath.length) + url.search + url.hash;
    const target = parseTargetPath(kind, appPath);
    if (!target) return null;
    return { kind, workspaceSlug: target.workspaceSlug, path: target.path };
  } catch {
    return null;
  }
}

function parseTargetPath(
  kind: IssueDeepLinkKind,
  appPath: string,
): { workspaceSlug: string; path: string } | null {
  switch (kind) {
    case "issue":
      return parseIssueWindowPath(appPath);
    case "chat":
      return parseChatPath(appPath);
    case "project":
      return parseProjectPath(appPath);
    case "doc":
      return parseDocWindowPath(appPath);
  }
}

/**
 * `/<workspace>/projects/<id>`, keeping query params (e.g. `?tab=activity`)
 * and fragment intact. Rejects the `/projects` collection route.
 */
function parseProjectPath(
  value: string,
): { workspaceSlug: string; path: string } | null {
  if (!value.startsWith("/") || value.startsWith("//")) return null;
  if (value.length > MAX_DEEP_LINK_PATH_LENGTH) return null;
  const url = new URL(value, "https://desktop.multica.invalid");
  if (url.origin !== "https://desktop.multica.invalid") return null;
  const segments = url.pathname.split("/");
  if (segments.length !== 4 || segments[0] !== "" || segments[2] !== "projects") {
    return null;
  }
  let workspaceSlug: string;
  let projectId: string;
  try {
    workspaceSlug = decodeURIComponent(segments[1] ?? "");
    projectId = decodeURIComponent(segments[3] ?? "");
  } catch {
    return null;
  }
  if (!parseWorkspaceSlug(workspaceSlug)) return null;
  if (!PROJECT_ID_PATTERN.test(projectId)) return null;
  const path = `/${workspaceSlug}/projects/${encodeURIComponent(projectId)}${url.search}${url.hash}`;
  if (path.length > MAX_DEEP_LINK_PATH_LENGTH) return null;
  return { workspaceSlug, path };
}

/**
 * `/<workspace>/chat`, optionally with `?session=<id>`. Only the session is
 * carried over: the chat page reads nothing else from its address.
 */
function parseChatPath(value: string): { workspaceSlug: string; path: string } | null {
  const url = new URL(value, "https://desktop.multica.invalid");
  if (url.origin !== "https://desktop.multica.invalid") return null;
  const segments = url.pathname.split("/");
  if (segments.length !== 3 || segments[0] !== "" || segments[2] !== "chat") return null;
  let workspaceSlug: string;
  try {
    workspaceSlug = decodeURIComponent(segments[1] ?? "");
  } catch {
    return null;
  }
  if (!parseWorkspaceSlug(workspaceSlug)) return null;
  const session = url.searchParams.get("session");
  if (session === null) return { workspaceSlug, path: `/${workspaceSlug}/chat` };
  if (!CHAT_SESSION_PATTERN.test(session)) return null;
  return { workspaceSlug, path: `/${workspaceSlug}/chat?session=${session}` };
}

import {
  parseWorkspaceSlug,
  parseWorkspaceWindowPath,
  readWorkspaceWindowSlug,
} from "./workspace-window";

export const ENTITY_WINDOW_ARGUMENT_PREFIX = "--multica-entity-window=";
export const ISSUE_WINDOW_ARGUMENT_PREFIX = "--multica-issue-window=";

export const OPEN_ENTITY_WINDOW_CHANNEL = "window:open-entity";
export const OPEN_IN_MAIN_WINDOW_CHANNEL = "window:open-in-main";
export const REPORT_ENTITY_WINDOW_PATH_CHANNEL = "window:report-entity-path";
export const NAVIGATE_ENTITY_WINDOW_CHANNEL = "window:entity-navigate";

const MAX_ENTITY_WINDOW_PATH_LENGTH = 2_048;
const MAX_ENTITY_WINDOW_TITLE_LENGTH = 256;
const ENTITY_REF_PATTERN = /^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$/;

export type EntityWindowKind = "issue" | "doc";

export type EntityWindowRequest = {
  path: string;
  title: string;
};

export type IssueWindowRequest = EntityWindowRequest;

export type IssueWindowContext = EntityWindowRequest & {
  kind: "issue";
  workspaceSlug: string;
  issueId: string;
};

export type DocWindowContext = EntityWindowRequest & {
  kind: "doc";
  workspaceSlug: string;
  docId: string;
  subroute?: "history";
};

export type EntityWindowContext = IssueWindowContext | DocWindowContext;

/**
 * A tabbed main window. `workspaceSlug` is the workspace it was opened or
 * restored for; without it the window resumes the persisted active workspace.
 */
export type MainWindowContext = { kind: "main"; workspaceSlug?: string };

export type DesktopWindowContext = MainWindowContext | EntityWindowContext;

export function isEntityWindowContext(
  context: DesktopWindowContext | undefined | null,
): context is EntityWindowContext {
  return context?.kind === "issue" || context?.kind === "doc";
}

function parseDesktopRelativeUrl(value: unknown): URL | null {
  if (typeof value !== "string") return null;
  if (!value.startsWith("/") || value.startsWith("//")) return null;
  if (value.length > MAX_ENTITY_WINDOW_PATH_LENGTH) return null;

  let url: URL;
  try {
    url = new URL(value, "https://desktop.multica.invalid");
  } catch {
    return null;
  }
  if (url.origin !== "https://desktop.multica.invalid") return null;
  return url;
}

/** Return a canonical issue-detail path, or null for every other URL shape. */
export function parseIssueWindowPath(
  value: unknown,
): Pick<IssueWindowContext, "path" | "workspaceSlug" | "issueId"> | null {
  const url = parseDesktopRelativeUrl(value);
  if (!url) return null;

  const segments = url.pathname.split("/");
  if (segments.length !== 4 || segments[0] !== "" || segments[2] !== "issues") {
    return null;
  }

  let workspaceSlug: string;
  let issueId: string;
  try {
    workspaceSlug = decodeURIComponent(segments[1] ?? "");
    issueId = decodeURIComponent(segments[3] ?? "");
  } catch {
    return null;
  }

  if (!parseWorkspaceSlug(workspaceSlug)) return null;
  if (!ENTITY_REF_PATTERN.test(issueId)) return null;

  const path = `/${workspaceSlug}/issues/${encodeURIComponent(issueId)}${url.search}${url.hash}`;
  if (path.length > MAX_ENTITY_WINDOW_PATH_LENGTH) return null;

  return { path, workspaceSlug, issueId };
}

/**
 * Return a canonical doc-detail (or doc-history) path, or null for every other
 * URL shape (including `/docs` home and `/docs/folders/:id`).
 */
export function parseDocWindowPath(
  value: unknown,
): Pick<DocWindowContext, "path" | "workspaceSlug" | "docId" | "subroute"> | null {
  const url = parseDesktopRelativeUrl(value);
  if (!url) return null;

  const segments = url.pathname.split("/");
  if (segments[0] !== "" || segments[2] !== "docs") return null;
  const isDetail = segments.length === 4;
  const isHistory = segments.length === 5 && segments[4] === "history";
  if (!isDetail && !isHistory) return null;

  let workspaceSlug: string;
  let docId: string;
  try {
    workspaceSlug = decodeURIComponent(segments[1] ?? "");
    docId = decodeURIComponent(segments[3] ?? "");
  } catch {
    return null;
  }

  if (!parseWorkspaceSlug(workspaceSlug)) return null;
  // `folders` is a reserved collection segment (`/:ws/docs/folders/:id`).
  if (docId === "folders" || !ENTITY_REF_PATTERN.test(docId)) return null;

  const suffix = isHistory ? "/history" : "";
  const path = `/${workspaceSlug}/docs/${encodeURIComponent(docId)}${suffix}${url.search}${url.hash}`;
  if (path.length > MAX_ENTITY_WINDOW_PATH_LENGTH) return null;

  return isHistory
    ? { path, workspaceSlug, docId, subroute: "history" }
    : { path, workspaceSlug, docId };
}

export type ParsedEntityWindowPath =
  | ({ kind: "issue" } & Pick<IssueWindowContext, "path" | "workspaceSlug" | "issueId">)
  | ({ kind: "doc" } & Pick<DocWindowContext, "path" | "workspaceSlug" | "docId" | "subroute">);

/** Return a canonical issue or doc entity-window path, or null for other routes. */
export function parseEntityWindowPath(
  value: unknown,
): ParsedEntityWindowPath | null {
  const issue = parseIssueWindowPath(value);
  if (issue) return { kind: "issue", ...issue };

  const doc = parseDocWindowPath(value);
  if (doc) return { kind: "doc", ...doc };

  return null;
}

/**
 * Validate renderer-controlled input before it can become a BrowserWindow
 * launch argument. Dedicated windows host workspace-scoped issue-detail or
 * doc-detail/history routes; every other app route stays in a main window.
 */
export function parseEntityWindowRequest(
  value: unknown,
): EntityWindowContext | null {
  if (!value || typeof value !== "object") return null;

  const input = value as Record<string, unknown>;
  if (typeof input.path !== "string") return null;
  if (input.path.length === 0 || input.path.length > MAX_ENTITY_WINDOW_PATH_LENGTH) {
    return null;
  }

  const parsedPath = parseEntityWindowPath(input.path);
  if (!parsedPath) return null;

  const rawTitle = typeof input.title === "string" ? input.title.trim() : "";
  const fallbackTitle = parsedPath.kind === "doc" ? "Document" : "Issue";
  const title = rawTitle.slice(0, MAX_ENTITY_WINDOW_TITLE_LENGTH) || fallbackTitle;

  if (parsedPath.kind === "doc") {
    return {
      kind: "doc",
      path: parsedPath.path,
      title,
      workspaceSlug: parsedPath.workspaceSlug,
      docId: parsedPath.docId,
      ...(parsedPath.subroute ? { subroute: parsedPath.subroute } : {}),
    };
  }

  return {
    kind: "issue",
    path: parsedPath.path,
    title,
    workspaceSlug: parsedPath.workspaceSlug,
    issueId: parsedPath.issueId,
  };
}

export function parseIssueWindowRequest(
  value: unknown,
): IssueWindowContext | null {
  const context = parseEntityWindowRequest(value);
  return context?.kind === "issue" ? context : null;
}

/**
 * Stable deduplication identity for dedicated windows. Docs reuse an existing
 * window showing the same `(workspaceSlug, docId)` to avoid stacking duplicate
 * editors; issues retain their existing multi-window behavior.
 */
export function entityWindowDedupeKey(
  target: Pick<ParsedEntityWindowPath, "kind" | "workspaceSlug"> & {
    docId?: string;
  },
): string | null {
  if (target.kind === "doc" && target.docId) {
    return `${target.workspaceSlug}:doc:${target.docId}`;
  }
  return null;
}

/**
 * Validate an in-app workspace path handed from a dedicated entity window back
 * to a tabbed main window (e.g. clicking a doc breadcrumb folder or settings).
 */
export function parseInAppWorkspacePath(
  value: unknown,
): { workspaceSlug: string; path: string } | null {
  const url = parseDesktopRelativeUrl(value);
  if (!url) return null;

  const segments = url.pathname.split("/");
  if (segments.length < 2 || segments[0] !== "") return null;

  let workspaceSlug: string;
  try {
    workspaceSlug = decodeURIComponent(segments[1] ?? "");
  } catch {
    return null;
  }
  if (!parseWorkspaceSlug(workspaceSlug)) return null;

  const validated = parseWorkspaceWindowPath(workspaceSlug, value as string);
  if (!validated) return null;
  return { workspaceSlug, path: validated };
}

export function encodeEntityWindowArgument(request: EntityWindowRequest): string {
  const context = parseEntityWindowRequest(request);
  if (!context) {
    throw new Error("Invalid entity window request");
  }
  return `${ENTITY_WINDOW_ARGUMENT_PREFIX}${encodeURIComponent(
    JSON.stringify({ path: context.path, title: context.title }),
  )}`;
}

export function encodeIssueWindowArgument(request: IssueWindowRequest): string {
  const context = parseIssueWindowRequest(request);
  if (!context) {
    throw new Error("Invalid issue window request");
  }
  return `${ISSUE_WINDOW_ARGUMENT_PREFIX}${encodeURIComponent(
    JSON.stringify({ path: context.path, title: context.title }),
  )}`;
}

export function readDesktopWindowContext(
  argv: readonly string[],
): DesktopWindowContext {
  const workspaceSlug = readWorkspaceWindowSlug(argv);
  const main: MainWindowContext = workspaceSlug
    ? { kind: "main", workspaceSlug }
    : { kind: "main" };

  const entityArg = argv.find((item) =>
    item.startsWith(ENTITY_WINDOW_ARGUMENT_PREFIX),
  );
  if (entityArg) {
    try {
      const encoded = entityArg.slice(ENTITY_WINDOW_ARGUMENT_PREFIX.length);
      const decoded = JSON.parse(decodeURIComponent(encoded)) as unknown;
      return parseEntityWindowRequest(decoded) ?? main;
    } catch {
      return main;
    }
  }

  const legacyIssueArg = argv.find((item) =>
    item.startsWith(ISSUE_WINDOW_ARGUMENT_PREFIX),
  );
  if (!legacyIssueArg) return main;

  try {
    const encoded = legacyIssueArg.slice(ISSUE_WINDOW_ARGUMENT_PREFIX.length);
    const decoded = JSON.parse(decodeURIComponent(encoded)) as unknown;
    return parseIssueWindowRequest(decoded) ?? main;
  } catch {
    return main;
  }
}

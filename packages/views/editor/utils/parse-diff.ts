/**
 * Unified diff / git patch parser for `.diff` and `.patch` attachment previews.
 *
 * Tracks each hunk's declared old/new line counts (`@@ -a,b +c,d @@`) so
 * multi-file `diff -u` patches without `diff --git` separators, pure renames,
 * and `git format-patch` trailers (`-- `) never bleed into diff line counts.
 */

export type DiffLineKind = "hunk" | "add" | "del" | "context" | "meta";

export interface DiffLine {
  kind: DiffLineKind;
  content: string;
  oldLine: number | null;
  newLine: number | null;
}

export interface DiffFile {
  oldPath: string;
  newPath: string;
  displayPath: string;
  status: "modified" | "added" | "deleted" | "renamed";
  binary: boolean;
  additions: number;
  deletions: number;
  lines: DiffLine[];
}

export interface ParsedDiff {
  files: DiffFile[];
  totalAdditions: number;
  totalDeletions: number;
}

const HUNK_HEADER_RE = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(.*)$/;
const GIT_DIFF_PREFIX = "diff --git ";
const DEFAULT_PATH_PREFIX_RE = /^[ab]\//;
// Every prefix git writes: a/ b/ by default, the rest with `diff.mnemonicPrefix`.
const GIT_PATH_PREFIX_RE = /^[abciwo12]\//;
const C_ESCAPES: Record<string, number> = { a: 7, b: 8, t: 9, n: 10, v: 11, f: 12, r: 13 };

/**
 * Decodes a path git wrote as a C string. By default git quotes every path
 * with a non-ASCII character and writes its UTF-8 bytes as octal escapes.
 */
function unquoteGitPath(raw: string): string {
  if (raw.length < 2 || !raw.startsWith('"') || !raw.endsWith('"')) return raw;
  let hasUtf8Bytes = false;
  const text = raw.slice(1, -1).replace(/\\([0-7]{3}|.)/g, (_, escape: string) => {
    if (escape.length === 1) return String.fromCharCode(C_ESCAPES[escape] ?? escape.charCodeAt(0));
    const byte = Number.parseInt(escape, 8);
    if (byte >= 0x80) hasUtf8Bytes = true;
    return String.fromCharCode(byte);
  });
  if (!hasUtf8Bytes) return text;
  return new TextDecoder("utf-8").decode(Uint8Array.from(text, (ch) => ch.charCodeAt(0)));
}

/**
 * Splits the two paths of a `diff --git` line, prefixes included. Returns null
 * when the line alone is ambiguous (a rename without prefixes); the rename or
 * `---` / `+++` lines that follow name the file then.
 */
function splitGitHeaderPaths(header: string): [string, string] | null {
  const quoted =
    /^("(?:[^"\\]|\\.)*") (.+)$/.exec(header) ?? /^(.+) ("(?:[^"\\]|\\.)*")$/.exec(header);
  if (quoted) return [unquoteGitPath(quoted[1]!), unquoteGitPath(quoted[2]!)];

  // Unless the file was renamed both halves name the same path, which also
  // settles paths that contain spaces.
  const middle = (header.length - 1) / 2;
  if (header[middle] === " ") {
    const left = header.slice(0, middle);
    const right = header.slice(middle + 1);
    if (left.replace(GIT_PATH_PREFIX_RE, "") === right.replace(GIT_PATH_PREFIX_RE, "")) {
      return [left, right];
    }
  }
  const renamed = /^([abciwo12]\/.+) ([abciwo12]\/.+)$/.exec(header);
  return renamed ? [renamed[1]!, renamed[2]!] : null;
}

function stripPathPrefix(path: string, prefix: RegExp | null): string {
  if (path === "/dev/null" || !prefix) return path;
  return path.replace(prefix, "");
}

/**
 * Reads the path of a `---` / `+++` line. A tab ends the path (a timestamp may
 * follow); git writes a tab inside a path as `\t` in a quoted path, so the
 * split happens before decoding.
 */
function parseFileLinePath(raw: string, prefix: RegExp | null): string {
  const field = raw.split("\t", 1)[0]!.trim();
  return stripPathPrefix(unquoteGitPath(field), prefix);
}

function createEmptyFile(oldPath = "", newPath = ""): DiffFile {
  return {
    oldPath,
    newPath,
    displayPath: newPath && newPath !== "/dev/null" ? newPath : oldPath,
    status: "modified",
    binary: false,
    additions: 0,
    deletions: 0,
    lines: [],
  };
}

export function parseUnifiedDiff(text: string): ParsedDiff {
  const rawLines = text.replace(/\r\n/g, "\n").split("\n");
  // Drop a single trailing empty line produced by final newline.
  if (rawLines.length > 0 && rawLines[rawLines.length - 1] === "") {
    rawLines.pop();
  }

  const files: DiffFile[] = [];
  let current: DiffFile | null = null;
  // Leading path segment to drop for the current file; null when it has none.
  let pathPrefix: RegExp | null = DEFAULT_PATH_PREFIX_RE;
  // Set once `rename from` / `rename to` name the current file. Those lines
  // carry no prefix, so the `---` / `+++` lines must not overwrite them.
  let hasRenamePaths = false;
  let oldLine = 0;
  let newLine = 0;
  let oldRemaining = 0;
  let newRemaining = 0;
  let inHunk = false;

  const finalizeFile = (file: DiffFile | null) => {
    if (!file) return;
    if (file.oldPath === "/dev/null" || file.status === "added") {
      file.status = "added";
      file.displayPath = file.newPath || file.oldPath;
    } else if (file.newPath === "/dev/null" || file.status === "deleted") {
      file.status = "deleted";
      file.displayPath = file.oldPath || file.newPath;
    } else if (file.oldPath && file.newPath && file.oldPath !== file.newPath) {
      file.status = "renamed";
      file.displayPath = `${file.oldPath} → ${file.newPath}`;
    } else {
      file.displayPath = file.newPath || file.oldPath || "patch";
    }

    const hasMetadataChange =
      (file.status === "renamed" || file.status === "added" || file.status === "deleted") &&
      Boolean(file.oldPath || file.newPath);

    if (file.lines.length > 0 || file.binary || hasMetadataChange) {
      files.push(file);
    }
  };

  for (let i = 0; i < rawLines.length; i++) {
    const line = rawLines[i]!;

    // Leave hunk state once all declared old and new lines have been consumed
    // (unless followed by `\ No newline at end of file`), or if a line cannot
    // possibly belong to a hunk body (e.g. a subsequent `diff --git` or `@@`).
    const isHunkBodyLine =
      line.startsWith("+") ||
      line.startsWith("-") ||
      line.startsWith(" ") ||
      line === "" ||
      line.startsWith("\\");
    if (
      inHunk &&
      (!isHunkBodyLine || (oldRemaining <= 0 && newRemaining <= 0 && !line.startsWith("\\")))
    ) {
      inHunk = false;
      oldRemaining = 0;
      newRemaining = 0;
    }

    // Always starts a new file, even when its paths cannot be read here:
    // otherwise this file's changes would be shown under the previous one.
    if (!inHunk && line.startsWith(GIT_DIFF_PREFIX)) {
      finalizeFile(current);
      const paths = splitGitHeaderPaths(line.slice(GIT_DIFF_PREFIX.length).trim());
      pathPrefix = DEFAULT_PATH_PREFIX_RE;
      if (paths) {
        // Identical paths carry no prefix (`diff.noprefix`).
        pathPrefix = paths[0] === paths[1] ? null : GIT_PATH_PREFIX_RE;
      }
      const [oldPath, newPath] = paths ?? ["", ""];
      current = createEmptyFile(
        stripPathPrefix(oldPath, pathPrefix),
        stripPathPrefix(newPath, pathPrefix),
      );
      hasRenamePaths = false;
      inHunk = false;
      oldRemaining = 0;
      newRemaining = 0;
      continue;
    }

    // Only recognize `--- ` / `+++ ` as file headers OUTSIDE an active hunk:
    // inside a hunk, removing `-- removed` followed by adding `++ added`
    // renders literally as `--- removed` and `+++ added`.
    if (!inHunk && line.startsWith("--- ")) {
      const oldPath = parseFileLinePath(line.slice(4), pathPrefix);
      if (!current || current.lines.length > 0 || current.binary || current.newPath) {
        const currentIsFreshGitHeader =
          current !== null && current.lines.length === 0 && !current.binary && current.oldPath !== "";
        if (currentIsFreshGitHeader && current) {
          if (!hasRenamePaths) current.oldPath = oldPath;
        } else {
          finalizeFile(current);
          current = createEmptyFile(oldPath, "");
          hasRenamePaths = false;
        }
      } else if (!hasRenamePaths) {
        current.oldPath = oldPath;
      }
      continue;
    }

    if (!inHunk && line.startsWith("+++ ")) {
      const newPath = parseFileLinePath(line.slice(4), pathPrefix);
      if (!current) {
        current = createEmptyFile("", newPath);
      } else if (!hasRenamePaths) {
        current.newPath = newPath;
      }
      continue;
    }

    if (!inHunk && current) {
      if (line === "-- ") {
        // `git format-patch` signature separator ends the current patch, NOT
        // the entire multi-commit stream (more `From ...` / `diff --git`
        // patches may follow).
        finalizeFile(current);
        current = null;
        pathPrefix = DEFAULT_PATH_PREFIX_RE;
        hasRenamePaths = false;
        oldRemaining = 0;
        newRemaining = 0;
        continue;
      }
      if (line.startsWith("new file mode")) {
        current.status = "added";
        continue;
      }
      if (line.startsWith("deleted file mode")) {
        current.status = "deleted";
        continue;
      }
      if (line.startsWith("rename from ")) {
        current.oldPath = unquoteGitPath(line.slice("rename from ".length).trim());
        current.status = "renamed";
        hasRenamePaths = true;
        continue;
      }
      if (line.startsWith("rename to ")) {
        current.newPath = unquoteGitPath(line.slice("rename to ".length).trim());
        current.status = "renamed";
        hasRenamePaths = true;
        continue;
      }
      if (line.startsWith("Binary files ") || line === "GIT binary patch") {
        current.binary = true;
        current.lines.push({ kind: "meta", content: line, oldLine: null, newLine: null });
        continue;
      }
    }

    const hunkMatch = HUNK_HEADER_RE.exec(line);
    if (hunkMatch) {
      if (!current) {
        current = createEmptyFile("", "");
      }
      oldLine = Number.parseInt(hunkMatch[1]!, 10);
      oldRemaining = hunkMatch[2] !== undefined ? Number.parseInt(hunkMatch[2], 10) : 1;
      newLine = Number.parseInt(hunkMatch[3]!, 10);
      newRemaining = hunkMatch[4] !== undefined ? Number.parseInt(hunkMatch[4], 10) : 1;
      inHunk = true;
      current.lines.push({
        kind: "hunk",
        content: line,
        oldLine: null,
        newLine: null,
      });
      continue;
    }

    if (inHunk && current) {
      if (line.startsWith("+")) {
        current.additions++;
        newRemaining = Math.max(0, newRemaining - 1);
        current.lines.push({
          kind: "add",
          content: line.slice(1),
          oldLine: null,
          newLine: newLine++,
        });
      } else if (line.startsWith("-")) {
        current.deletions++;
        oldRemaining = Math.max(0, oldRemaining - 1);
        current.lines.push({
          kind: "del",
          content: line.slice(1),
          oldLine: oldLine++,
          newLine: null,
        });
      } else if (line.startsWith("\\")) {
        current.lines.push({
          kind: "meta",
          content: line,
          oldLine: null,
          newLine: null,
        });
      } else if (line.startsWith(" ") || line === "") {
        oldRemaining = Math.max(0, oldRemaining - 1);
        newRemaining = Math.max(0, newRemaining - 1);
        current.lines.push({
          kind: "context",
          content: line.startsWith(" ") ? line.slice(1) : "",
          oldLine: oldLine++,
          newLine: newLine++,
        });
      } else {
        inHunk = false;
        oldRemaining = 0;
        newRemaining = 0;
      }
    }
  }

  finalizeFile(current);

  let totalAdditions = 0;
  let totalDeletions = 0;
  for (const file of files) {
    totalAdditions += file.additions;
    totalDeletions += file.deletions;
  }

  return { files, totalAdditions, totalDeletions };
}

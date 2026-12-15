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
const GIT_DIFF_RE = /^diff --git a\/(.+) b\/(.+)$/;

function stripDiffPrefix(raw: string): string {
  const trimmed = raw.trim().replace(/^"(.*)"$/, "$1");
  const tab = trimmed.indexOf("\t");
  const withoutTimestamp = tab >= 0 ? trimmed.slice(0, tab) : trimmed;
  if (withoutTimestamp === "/dev/null") return "/dev/null";
  return withoutTimestamp.replace(/^[ab]\//, "");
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

    const gitMatch = !inHunk ? GIT_DIFF_RE.exec(line) : null;
    if (gitMatch) {
      finalizeFile(current);
      current = createEmptyFile(gitMatch[1]!, gitMatch[2]!);
      inHunk = false;
      oldRemaining = 0;
      newRemaining = 0;
      continue;
    }

    // Only recognize `--- ` / `+++ ` as file headers OUTSIDE an active hunk:
    // inside a hunk, removing `-- removed` followed by adding `++ added`
    // renders literally as `--- removed` and `+++ added`.
    if (!inHunk && line.startsWith("--- ")) {
      const oldPath = stripDiffPrefix(line.slice(4));
      if (!current || current.lines.length > 0 || current.binary || current.newPath) {
        const currentIsFreshGitHeader =
          current !== null && current.lines.length === 0 && !current.binary && current.oldPath !== "";
        if (currentIsFreshGitHeader && current) {
          current.oldPath = oldPath;
        } else {
          finalizeFile(current);
          current = createEmptyFile(oldPath, "");
        }
      } else {
        current.oldPath = oldPath;
      }
      continue;
    }

    if (!inHunk && line.startsWith("+++ ")) {
      const newPath = stripDiffPrefix(line.slice(4));
      if (!current) {
        current = createEmptyFile("", newPath);
      } else {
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
        current.oldPath = line.slice("rename from ".length).trim();
        current.status = "renamed";
        continue;
      }
      if (line.startsWith("rename to ")) {
        current.newPath = line.slice("rename to ".length).trim();
        current.status = "renamed";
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

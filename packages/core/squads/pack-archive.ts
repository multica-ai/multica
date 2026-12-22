import { parseFrontmatter } from "../skills/frontmatter";
import {
  isIgnoredArchiveEntry,
  isLikelyBinaryFilePath,
  packStoreZip,
} from "../skills/pack-archive";

export const MAX_SQUAD_ARCHIVE_BYTES = 16 << 20; // 16 MiB
export const MAX_SQUAD_FILE_BYTES = 1 << 20; // 1 MiB
export const MAX_SQUAD_FILE_COUNT = 512;

const SQUAD_MD = "squad.md";

export type PreparedSquadArchiveError =
  | "missing_squad_md"
  | "empty"
  | "too_large"
  | "too_many_files"
  | "invalid_extension"
  | "unreadable";

export type PreparedSquadArchive =
  | {
      ok: true;
      file: File;
      preview: {
        squadName: string;
        filename: string;
        sizeBytes: number;
        fileCount: number | null;
        source: "archive" | "folder";
      };
    }
  | { ok: false; error: PreparedSquadArchiveError };

export function isSquadArchiveFilename(name: string): boolean {
  const lower = name.toLowerCase();
  return lower.endsWith(".squad") || lower.endsWith(".zip");
}

export function wrapExistingSquadArchive(file: File): PreparedSquadArchive {
  const base = file.name.replace(/\\/g, "/").split("/").pop() ?? file.name;
  if (!isSquadArchiveFilename(base)) {
    return { ok: false, error: "invalid_extension" };
  }
  if (file.size === 0) {
    return { ok: false, error: "empty" };
  }
  if (file.size > MAX_SQUAD_ARCHIVE_BYTES) {
    return { ok: false, error: "too_large" };
  }
  const squadName = stripSquadArchiveExtension(base) || "squad";
  return {
    ok: true,
    file,
    preview: {
      squadName,
      filename: base,
      sizeBytes: file.size,
      fileCount: null,
      source: "archive",
    },
  };
}

function normalizeRelPath(p: string): string {
  return p.replace(/\\/g, "/").replace(/^\/+/, "");
}

function isSquadMdPath(path: string): boolean {
  const base = path.split("/").pop() ?? "";
  return base.toLowerCase() === SQUAD_MD;
}

function entryPrefix(cleanName: string): string {
  const i = cleanName.lastIndexOf("/");
  if (i <= 0) return "";
  return cleanName.slice(0, i + 1);
}

function wrapperName(prefix: string): string {
  const trimmed = prefix.replace(/\/+$/, "");
  if (!trimmed) return "";
  const base = trimmed.split("/").pop() ?? "";
  if (base === "." || base === "..") return "";
  return base;
}

function stripSquadArchiveExtension(name: string): string {
  return name.replace(/\.(squad|zip)$/i, "");
}

function sanitizeArchiveBasename(name: string): string {
  const cleaned = name
    .toLowerCase()
    .replace(/[^a-z0-9-_]+/g, "-")
    .replace(/^-+|-+$/g, "");
  return cleaned || "squad";
}

function uint8ToArrayBuffer(bytes: Uint8Array): ArrayBuffer {
  const copy = new ArrayBuffer(bytes.byteLength);
  new Uint8Array(copy).set(bytes);
  return copy;
}

export type SquadFolderEntry = {
  relativePath: string;
  data: Uint8Array;
};

/**
 * Pack an in-memory directory tree containing SQUAD.md (plus agents/*.md and
 * optional skills/*) into a portable .squad ZIP archive ready to attach to an
 * import issue.
 */
export function prepareSquadArchiveFromEntries(
  entries: SquadFolderEntry[],
): PreparedSquadArchive {
  if (entries.length === 0) return { ok: false, error: "empty" };

  const normalized: SquadFolderEntry[] = [];
  for (const entry of entries) {
    const path = normalizeRelPath(entry.relativePath);
    if (!path || isIgnoredArchiveEntry(path)) continue;
    normalized.push({ relativePath: path, data: entry.data });
  }
  if (normalized.length === 0) return { ok: false, error: "empty" };

  // Find the shallowest SQUAD.md root.
  let squadMd: (SquadFolderEntry & { prefix: string }) | null = null;
  for (const entry of normalized) {
    if (!isSquadMdPath(entry.relativePath)) continue;
    const prefix = entryPrefix(entry.relativePath);
    if (!squadMd || prefix.length < squadMd.prefix.length) {
      squadMd = { ...entry, prefix };
    }
  }
  if (!squadMd) return { ok: false, error: "missing_squad_md" };
  if (squadMd.data.byteLength > MAX_SQUAD_FILE_BYTES) {
    return { ok: false, error: "too_large" };
  }

  const content = new TextDecoder("utf-8").decode(squadMd.data);
  const { frontmatter } = parseFrontmatter(content);
  const rootName = wrapperName(squadMd.prefix);
  const squadName = frontmatter?.name?.trim() || rootName || "squad";
  const slug = sanitizeArchiveBasename(squadName);

  const packed: { path: string; data: Uint8Array }[] = [];
  let totalBytes = 0;

  for (const entry of normalized) {
    if (squadMd.prefix && !entry.relativePath.startsWith(squadMd.prefix)) continue;
    const rel = squadMd.prefix
      ? entry.relativePath.slice(squadMd.prefix.length)
      : entry.relativePath;
    if (!rel || rel.endsWith("/")) continue;
    if (!isSquadMdPath(rel) && isLikelyBinaryFilePath(rel)) continue;
    if (entry.data.byteLength > MAX_SQUAD_FILE_BYTES) {
      return { ok: false, error: "too_large" };
    }
    if (packed.length >= MAX_SQUAD_FILE_COUNT) {
      return { ok: false, error: "too_many_files" };
    }
    totalBytes += entry.data.byteLength;
    if (totalBytes > MAX_SQUAD_ARCHIVE_BYTES) {
      return { ok: false, error: "too_large" };
    }
    packed.push({ path: `${slug}/${rel}`, data: entry.data });
  }

  const zip = packStoreZip(packed);
  if (zip.byteLength > MAX_SQUAD_ARCHIVE_BYTES) {
    return { ok: false, error: "too_large" };
  }

  const filename = `${slug}.squad`;
  const file = new File([uint8ToArrayBuffer(zip)], filename, {
    type: "application/zip",
  });
  return {
    ok: true,
    file,
    preview: {
      squadName,
      filename,
      sizeBytes: file.size,
      fileCount: packed.length,
      source: "folder",
    },
  };
}

/**
 * Pack a browser directory picker result (files with webkitRelativePath) into
 * a single .squad File.
 */
export async function prepareSquadArchiveFromPickerFiles(
  files: File[],
): Promise<PreparedSquadArchive> {
  if (files.length === 0) return { ok: false, error: "empty" };
  const entries: SquadFolderEntry[] = [];
  for (const file of files) {
    const rel =
      typeof file.webkitRelativePath === "string" && file.webkitRelativePath
        ? file.webkitRelativePath
        : file.name;
    const path = normalizeRelPath(rel);
    if (!path || isIgnoredArchiveEntry(path)) continue;
    if (!isSquadMdPath(path) && isLikelyBinaryFilePath(path)) continue;
    if (file.size > MAX_SQUAD_FILE_BYTES) {
      return { ok: false, error: "too_large" };
    }
    try {
      entries.push({
        relativePath: path,
        data: new Uint8Array(await file.arrayBuffer()),
      });
    } catch {
      return { ok: false, error: "unreadable" };
    }
  }
  return prepareSquadArchiveFromEntries(entries);
}

export interface DroppedFileSystemEntry {
  isFile: boolean;
  isDirectory: boolean;
  name: string;
  fullPath?: string;
  file?: (
    success: (file: File) => void,
    error?: (err: unknown) => void,
  ) => void;
  createReader?: () => {
    readEntries: (
      success: (entries: DroppedFileSystemEntry[]) => void,
      error?: (err: unknown) => void,
    ) => void;
  };
}

export interface SquadDropDataTransferLike {
  items?: ArrayLike<{
    kind?: string;
    webkitGetAsEntry?: () => DroppedFileSystemEntry | null;
    getAsFile?: () => File | null;
  }>;
  files?: ArrayLike<File>;
}

function readAllDirectoryEntries(
  dir: DroppedFileSystemEntry,
): Promise<DroppedFileSystemEntry[]> {
  return new Promise((resolve, reject) => {
    const reader = dir.createReader?.();
    if (!reader) {
      resolve([]);
      return;
    }
    const collected: DroppedFileSystemEntry[] = [];
    const readBatch = () => {
      reader.readEntries(
        (batch) => {
          if (batch.length === 0) {
            resolve(collected);
            return;
          }
          collected.push(...batch);
          readBatch();
        },
        (err) => reject(err),
      );
    };
    readBatch();
  });
}

function readEntryFile(entry: DroppedFileSystemEntry): Promise<File> {
  return new Promise((resolve, reject) => {
    if (!entry.file) {
      reject(new Error("Entry has no file reader"));
      return;
    }
    entry.file(resolve, reject);
  });
}

/**
 * Accepts a browser drag-and-drop DataTransfer containing either a `.squad`/`.zip`
 * archive, a dragged directory (`FileSystemDirectoryEntry`), or multiple files,
 * and feeds folders through the exact same packing pipeline as the folder picker.
 */
export async function prepareSquadArchiveFromDataTransfer(
  dataTransfer: SquadDropDataTransferLike | null | undefined,
): Promise<PreparedSquadArchive | null> {
  if (!dataTransfer) return null;

  const rawItems = dataTransfer.items ? Array.from(dataTransfer.items) : [];
  const fsEntries: DroppedFileSystemEntry[] = [];
  for (const item of rawItems) {
    if (item.kind && item.kind !== "file") continue;
    if (typeof item.webkitGetAsEntry === "function") {
      const entry = item.webkitGetAsEntry();
      if (entry) fsEntries.push(entry);
    }
  }

  const hasDirectory = fsEntries.some((entry) => entry.isDirectory);
  if (hasDirectory || fsEntries.length > 1) {
    const collected: SquadFolderEntry[] = [];
    let totalBytes = 0;

    const visit = async (
      entry: DroppedFileSystemEntry,
      parentPrefix: string,
    ): Promise<PreparedSquadArchiveError | null> => {
      const relPath = normalizeRelPath(
        parentPrefix ? `${parentPrefix}/${entry.name}` : entry.name,
      );
      if (!relPath || isIgnoredArchiveEntry(relPath)) return null;

      if (entry.isDirectory) {
        let children: DroppedFileSystemEntry[];
        try {
          children = await readAllDirectoryEntries(entry);
        } catch {
          return "unreadable";
        }
        for (const child of children) {
          const err = await visit(child, relPath);
          if (err) return err;
        }
        return null;
      }

      if (!entry.isFile) return null;
      if (!isSquadMdPath(relPath) && isLikelyBinaryFilePath(relPath)) return null;

      let file: File;
      try {
        file = await readEntryFile(entry);
      } catch {
        return "unreadable";
      }
      if (file.size > MAX_SQUAD_FILE_BYTES) return "too_large";
      if (collected.length >= MAX_SQUAD_FILE_COUNT) return "too_many_files";
      totalBytes += file.size;
      if (totalBytes > MAX_SQUAD_ARCHIVE_BYTES) return "too_large";

      try {
        collected.push({
          relativePath: relPath,
          data: new Uint8Array(await file.arrayBuffer()),
        });
      } catch {
        return "unreadable";
      }
      return null;
    };

    for (const root of fsEntries) {
      const err = await visit(root, "");
      if (err) return { ok: false, error: err };
    }
    return prepareSquadArchiveFromEntries(collected);
  }

  if (fsEntries.length === 1 && fsEntries[0]?.isFile) {
    try {
      const file = await readEntryFile(fsEntries[0]);
      return wrapExistingSquadArchive(file);
    } catch {
      return { ok: false, error: "unreadable" };
    }
  }

  const files = dataTransfer.files ? Array.from(dataTransfer.files) : [];
  if (files.length === 0) return null;
  if (
    files.length > 1 ||
    files.some((f) => typeof f.webkitRelativePath === "string" && f.webkitRelativePath.includes("/"))
  ) {
    return prepareSquadArchiveFromPickerFiles(files);
  }
  return wrapExistingSquadArchive(files[0]!);
}

const EMBEDDED_TOKEN_RE =
  /\b(?:(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,}|(?:mat|mul|mdt|mcn)_[0-9a-fA-F]{32,}|sk-[A-Za-z0-9_-]{20,})\b/i;

export type ParsedGitHubSquadUrl =
  | { ok: true; normalizedUrl: string; displayName: string }
  | { ok: false; reason: "empty" | "credentials" | "invalid" };

/**
 * Validates a GitHub repository or tree/directory URL pointing at a SQUAD.md
 * package (e.g. https://github.com/owner/repo or .../tree/main/squads/jsquad).
 * Rejects URLs containing embedded credentials, query strings, fragments, or
 * sensitive tokens so tokens are never written into an Import Issue.
 */
export function parseGitHubSquadUrl(raw: string): ParsedGitHubSquadUrl {
  const trimmed = raw.trim();
  if (!trimmed) return { ok: false, reason: "empty" };
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return { ok: false, reason: "invalid" };
  }
  if (parsed.protocol !== "https:" && parsed.protocol !== "http:") {
    return { ok: false, reason: "invalid" };
  }
  const host = parsed.hostname.toLowerCase();
  if (host !== "github.com" && host !== "www.github.com") {
    return { ok: false, reason: "invalid" };
  }
  if (
    parsed.username !== "" ||
    parsed.password !== "" ||
    parsed.search !== "" ||
    parsed.hash !== "" ||
    EMBEDDED_TOKEN_RE.test(trimmed)
  ) {
    return { ok: false, reason: "credentials" };
  }
  const segments = parsed.pathname
    .replace(/\.git$/i, "")
    .split("/")
    .filter(Boolean);
  if (segments.length < 2) return { ok: false, reason: "invalid" };

  const last = segments[segments.length - 1] ?? segments[1]!;
  const displayName =
    last.toLowerCase() === "squad.md" && segments.length >= 3
      ? segments[segments.length - 2]!
      : last;
  return {
    ok: true,
    normalizedUrl: `https://github.com/${segments.join("/")}`,
    displayName,
  };
}

export interface SquadImportIssueInput {
  squadName: string;
  source:
    | {
        kind: "attachment";
        filename: string;
        attachmentId: string;
        attachmentUrl: string;
      }
    | {
        kind: "github";
        url: string;
      };
  sourceWorkspaceName?: string;
  customization?: string;
  titlePrefix: string;
}

/**
 * Builds the standardized issue title and Markdown body that kicks off an
 * agent-driven squad reconstruction and customization workflow.
 */
export function buildSquadImportIssuePayload(input: SquadImportIssueInput): {
  title: string;
  description: string;
} {
  const cleanName = input.squadName.trim() || "Squad";
  const prefix = input.titlePrefix.trim().replace(/[:：]\s*$/, "");
  const title = prefix ? `${prefix}: ${cleanName}` : cleanName;

  const lines: string[] = [];

  if (input.source.kind === "attachment") {
    lines.push(
      `!file[${input.source.filename}](${input.source.attachmentUrl})`,
      "",
      `Import and reconstruct the squad from the attached \`.squad\` blueprint (\`${input.source.filename}\`, attachment ID \`${input.source.attachmentId}\`).`,
    );
    if (input.sourceWorkspaceName) {
      lines.push(`Source workspace: ${input.sourceWorkspaceName}`);
    }
  } else {
    const validated = parseGitHubSquadUrl(input.source.url);
    if (!validated.ok) {
      throw new Error(
        validated.reason === "credentials"
          ? "GitHub URL must not contain credentials, tokens, or query parameters."
          : "Invalid GitHub squad URL.",
      );
    }
    lines.push(
      `Import and reconstruct the squad from this GitHub \`SQUAD.md\` blueprint:`,
      "",
      validated.normalizedUrl,
    );
  }

  const custom = input.customization?.trim();
  if (custom) {
    lines.push("", "## Customization requests", "", custom);
  }

  lines.push(
    "",
    "## Instructions for the assigned agent",
    "",
    "Load the `multica-platform` skill (`references/squads.md`, section *Exporting and importing squads*) and follow its workflow:",
    "1. Download and unpack the attached `.squad` archive (or clone/fetch the GitHub repository directory) inside your working directory, then read `SQUAD.md`, `agents/*.md`, and any bundled `skills/`.",
    "2. Inspect this workspace's runtimes, agents, skills, members, and squads before writing.",
    "3. Check who will own what you create. If runtime selection, existing-agent reuse, human role mapping, skill conflicts, or access to new agents need confirmation, ask with interactive question cards (`multica issue question ask`, at most four questions per card) with recommended defaults, and wait for the answers before creating anything.",
    "4. Reconstruct skills, agents, and the squad in dependency order, apply any customization requests above, backfill portable `@handle` mentions to real workspace member/agent mentions in both newly created agent instructions (after all member IDs exist, then verify via `multica agent get`) and squad rules, verify with `multica squad briefs`, and post a concise summary comment with a clickable link to the new squad.",
  );

  return { title, description: lines.join("\n") };
}

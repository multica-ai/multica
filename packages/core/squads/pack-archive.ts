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

export type ParsedGitHubSquadUrl =
  | { ok: true; normalizedUrl: string; displayName: string }
  | { ok: false };

/**
 * Validates a GitHub repository or tree/directory URL pointing at a SQUAD.md
 * package (e.g. https://github.com/owner/repo or .../tree/main/squads/jsquad).
 */
export function parseGitHubSquadUrl(raw: string): ParsedGitHubSquadUrl {
  const trimmed = raw.trim();
  if (!trimmed) return { ok: false };
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return { ok: false };
  }
  if (parsed.protocol !== "https:" && parsed.protocol !== "http:") {
    return { ok: false };
  }
  const host = parsed.hostname.toLowerCase();
  if (host !== "github.com" && host !== "www.github.com") {
    return { ok: false };
  }
  const segments = parsed.pathname
    .replace(/\.git$/i, "")
    .split("/")
    .filter(Boolean);
  if (segments.length < 2) return { ok: false };

  const last = segments[segments.length - 1] ?? segments[1]!;
  const displayName =
    last.toLowerCase() === "squad.md" && segments.length >= 3
      ? segments[segments.length - 2]!
      : last;
  return {
    ok: true,
    normalizedUrl: trimmed,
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
    lines.push(
      `Import and reconstruct the squad from this GitHub \`SQUAD.md\` blueprint:`,
      "",
      input.source.url,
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
    "3. If runtime selection, existing-agent reuse, human role mapping, or skill conflicts need confirmation, ask in one interactive question card (`multica issue question ask`) with recommended defaults and wait for the answer.",
    "4. Reconstruct skills, agents, and the squad in dependency order, apply any customization requests above, rewrite portable `@handle` mentions to real workspace member/agent mentions, verify with `multica squad briefs`, and post a concise summary comment with the new squad.",
  );

  return { title, description: lines.join("\n") };
}

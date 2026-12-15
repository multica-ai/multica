/**
 * Safe client-side archive inspector for `.zip`, `.tar`, `.tar.gz`, and `.tgz`.
 *
 * Zip-bomb & DoS defenses:
 *   - ZIP files are indexed without decompressing any file body (`filter: () => false`),
 *     and individual files are inflated on demand only when the user selects them
 *     and their declared/actual size fits within MAX_ENTRY_EXTRACT_BYTES.
 *   - `.tar.gz` / `.tgz` streams abort immediately if inflated bytes exceed
 *     MAX_TAR_INFLATE_BYTES.
 *   - Entry paths are normalized to drop traversal segments (`..`), leading
 *     slashes, and macOS `__MACOSX/` metadata clutter.
 */

import type { ArchiveFormat } from "./preview";

export const MAX_ARCHIVE_ENTRIES = 2_000;
export const MAX_TAR_INFLATE_BYTES = 64 * 1024 * 1024;
export const MAX_ENTRY_EXTRACT_BYTES = 16 * 1024 * 1024;
export const MAX_TEXT_ENTRY_PREVIEW_BYTES = 2 * 1024 * 1024;
export const MAX_IMAGE_ENTRY_PREVIEW_BYTES = 10 * 1024 * 1024;

export interface ArchiveEntry {
  /** Normalized slash-separated path without leading slash. */
  path: string;
  /** Basename of the entry. */
  name: string;
  /** Uncompressed size in bytes. */
  size: number;
  /** Loads raw bytes for this entry on demand. */
  readBytes: () => Promise<Uint8Array>;
}

export interface ParsedArchive {
  entries: ArchiveEntry[];
  truncated: boolean;
  totalBytes: number;
}

export interface ArchiveTreeNode {
  name: string;
  path: string;
  kind: "dir" | "file";
  entry?: ArchiveEntry;
  children: ArchiveTreeNode[];
}

export function normalizeArchivePath(rawPath: string): string | null {
  const parts = rawPath.replace(/\\/g, "/").split("/");
  const clean: string[] = [];
  for (const part of parts) {
    if (!part || part === ".") continue;
    if (part === "..") continue;
    clean.push(part);
  }
  if (clean.length === 0) return null;
  if (clean[0] === "__MACOSX") return null;
  if (clean[clean.length - 1] === ".DS_Store") return null;
  return clean.join("/");
}

function parseOctal(bytes: Uint8Array, offset: number, length: number): number {
  let raw = "";
  for (let i = offset; i < offset + length; i++) {
    const ch = bytes[i]!;
    if (ch === 0) break;
    raw += String.fromCharCode(ch);
  }
  const trimmed = raw.trim();
  if (!trimmed) return 0;
  const value = Number.parseInt(trimmed, 8);
  return Number.isFinite(value) && value >= 0 ? value : 0;
}

function readTarString(bytes: Uint8Array, offset: number, length: number): string {
  let end = offset;
  const max = offset + length;
  while (end < max && bytes[end] !== 0) end++;
  return new TextDecoder("utf-8").decode(bytes.subarray(offset, end));
}

function parsePaxHeader(payload: Uint8Array): Record<string, string> {
  const text = new TextDecoder("utf-8").decode(payload);
  const out: Record<string, string> = {};
  let cursor = 0;
  while (cursor < text.length) {
    const space = text.indexOf(" ", cursor);
    if (space < 0) break;
    const len = Number.parseInt(text.slice(cursor, space), 10);
    if (!Number.isFinite(len) || len <= 0) break;
    const record = text.slice(space + 1, cursor + len).replace(/\n$/, "");
    const eq = record.indexOf("=");
    if (eq > 0) {
      out[record.slice(0, eq)] = record.slice(eq + 1);
    }
    cursor += len;
  }
  return out;
}

export function parseTarBytes(bytes: Uint8Array): ParsedArchive {
  const entries: ArchiveEntry[] = [];
  let truncated = false;
  let totalBytes = 0;
  let offset = 0;
  let nextLongName: string | null = null;
  let nextPaxPath: string | null = null;
  let nextPaxSize: number | null = null;

  while (offset + 512 <= bytes.length) {
    let allZero = true;
    for (let i = offset; i < offset + 512; i++) {
      if (bytes[i] !== 0) {
        allZero = false;
        break;
      }
    }
    if (allZero) break;

    const nameField = readTarString(bytes, offset, 100);
    const prefixField = readTarString(bytes, offset + 345, 155);
    const typeFlag = String.fromCharCode(bytes[offset + 156]!);
    const size = nextPaxSize ?? parseOctal(bytes, offset + 124, 12);

    const dataStart = offset + 512;
    const dataEnd = dataStart + size;
    if (dataEnd > bytes.length) break;

    const nextOffset = dataStart + Math.ceil(size / 512) * 512;

    if (typeFlag === "L") {
      // GNU LongLink filename
      nextLongName = readTarString(bytes, dataStart, size);
      offset = nextOffset;
      continue;
    }
    if (typeFlag === "x") {
      // PAX extended header for the next entry
      const pax = parsePaxHeader(bytes.subarray(dataStart, dataEnd));
      if (pax.path) nextPaxPath = pax.path;
      if (pax.size) {
        const parsed = Number.parseInt(pax.size, 10);
        if (Number.isFinite(parsed) && parsed >= 0) nextPaxSize = parsed;
      }
      offset = nextOffset;
      continue;
    }

    const rawPath =
      nextPaxPath ??
      nextLongName ??
      (prefixField ? `${prefixField}/${nameField}` : nameField);
    nextLongName = null;
    nextPaxPath = null;
    nextPaxSize = null;

    // Regular file ('0' or '\0')
    if (typeFlag === "0" || typeFlag === "\0") {
      const normalized = normalizeArchivePath(rawPath);
      if (normalized) {
        if (entries.length >= MAX_ARCHIVE_ENTRIES) {
          truncated = true;
          break;
        }
        const slice = bytes.subarray(dataStart, dataEnd);
        entries.push({
          path: normalized,
          name: normalized.split("/").pop() ?? normalized,
          size,
          readBytes: async () => slice,
        });
        totalBytes += size;
      }
    }

    offset = nextOffset;
  }

  return { entries, truncated, totalBytes };
}

async function gunzipBounded(compressed: Uint8Array, maxBytes: number): Promise<Uint8Array> {
  const { Gunzip } = await import("fflate");
  const chunks: Uint8Array[] = [];
  let total = 0;
  let overflow = false;

  const gunzip = new Gunzip((chunk) => {
    total += chunk.length;
    if (total > maxBytes) {
      overflow = true;
      throw new Error("Archive exceeds safe decompression limit");
    }
    chunks.push(chunk);
  });

  gunzip.push(compressed, true);
  if (overflow) {
    throw new Error("Archive exceeds safe decompression limit");
  }

  const out = new Uint8Array(total);
  let pos = 0;
  for (const chunk of chunks) {
    out.set(chunk, pos);
    pos += chunk.length;
  }
  return out;
}

export async function parseArchive(
  data: ArrayBuffer,
  format: ArchiveFormat,
): Promise<ParsedArchive> {
  const bytes = new Uint8Array(data);

  if (format === "tar") {
    return parseTarBytes(bytes);
  }

  if (format === "targz") {
    const tarBytes = await gunzipBounded(bytes, MAX_TAR_INFLATE_BYTES);
    return parseTarBytes(tarBytes);
  }

  // ZIP: index metadata without inflating payloads.
  const { unzipSync } = await import("fflate");
  const entries: ArchiveEntry[] = [];
  let truncated = false;
  let totalBytes = 0;

  unzipSync(bytes, {
    filter(file) {
      if (file.name.endsWith("/")) return false;
      const normalized = normalizeArchivePath(file.name);
      if (!normalized) return false;
      if (entries.length >= MAX_ARCHIVE_ENTRIES) {
        truncated = true;
        return false;
      }
      const rawName = file.name;
      const declaredSize = file.originalSize;
      entries.push({
        path: normalized,
        name: normalized.split("/").pop() ?? normalized,
        size: declaredSize,
        readBytes: async () => {
          if (declaredSize > MAX_ENTRY_EXTRACT_BYTES) {
            throw new Error("Entry exceeds safe decompression limit");
          }
          const extracted = unzipSync(bytes, {
            filter: (candidate) => candidate.name === rawName,
          });
          const content = extracted[rawName];
          if (!content) throw new Error("Archive entry not found");
          if (content.byteLength > MAX_ENTRY_EXTRACT_BYTES) {
            throw new Error("Entry exceeds safe decompression limit");
          }
          return content;
        },
      });
      totalBytes += declaredSize;
      return false;
    },
  });

  return { entries, truncated, totalBytes };
}

export function buildArchiveTree(entries: readonly ArchiveEntry[]): ArchiveTreeNode[] {
  const root: ArchiveTreeNode = { name: "", path: "", kind: "dir", children: [] };

  for (const entry of entries) {
    const segments = entry.path.split("/");
    let current = root;
    for (let i = 0; i < segments.length; i++) {
      const seg = segments[i]!;
      const isLast = i === segments.length - 1;
      const fullPath = segments.slice(0, i + 1).join("/");
      let child = current.children.find(
        (node) => node.name === seg && node.kind === (isLast ? "file" : "dir"),
      );
      if (!child) {
        child = isLast
          ? { name: seg, path: fullPath, kind: "file", entry, children: [] }
          : { name: seg, path: fullPath, kind: "dir", children: [] };
        current.children.push(child);
      }
      current = child;
    }
  }

  const sortTree = (nodes: ArchiveTreeNode[]) => {
    nodes.sort((a, b) => {
      if (a.kind !== b.kind) return a.kind === "dir" ? -1 : 1;
      return a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: "base" });
    });
    for (const node of nodes) {
      if (node.children.length > 0) sortTree(node.children);
    }
  };
  sortTree(root.children);
  return root.children;
}

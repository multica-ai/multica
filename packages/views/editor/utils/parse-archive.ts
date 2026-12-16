/**
 * Safe client-side archive inspector for `.zip`, `.tar`, `.tar.gz`, and `.tgz`.
 *
 * Zip-bomb & DoS defenses:
 *   - ZIP files are indexed without decompressing any file body (`filter: () => false`),
 *     and individual files are inflated on demand only when the user selects them
 *     and their declared/actual size fits within MAX_ENTRY_EXTRACT_BYTES.
 *   - `.tar.gz` / `.tgz` streams are fed in fixed 64 KiB chunks and abort
 *     immediately if cumulative inflated bytes exceed MAX_TAR_INFLATE_BYTES.
 *   - PAX extended headers slice record lengths in UTF-8 bytes (per POSIX spec)
 *     so multi-byte CJK/Unicode filenames never bleed into adjacent headers.
 *   - Entry paths are normalized to drop traversal segments (`..`), leading
 *     slashes, and macOS metadata clutter (`__MACOSX/`, `._*`, `.DS_Store`).
 */

import type { ArchiveFormat } from "./preview";
import { PreviewBudgetExceededError } from "./zip-budget";

export const MAX_ARCHIVE_ENTRIES = 2_000;
export const MAX_TAR_INFLATE_BYTES = 64 * 1024 * 1024;
export const MAX_ENTRY_EXTRACT_BYTES = 16 * 1024 * 1024;
export const MAX_TEXT_ENTRY_PREVIEW_BYTES = 2 * 1024 * 1024;
export const MAX_IMAGE_ENTRY_PREVIEW_BYTES = 10 * 1024 * 1024;
const GUNZIP_INPUT_CHUNK_BYTES = 64 * 1024;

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
  const name = clean[clean.length - 1]!;
  // `._name` holds the macOS metadata of `name`; macOS `tar` adds one per file.
  if (name === ".DS_Store" || name.startsWith("._")) return null;
  return clean.join("/");
}

/**
 * `ditto` and `zip` on macOS write UTF-8 entry names without setting the ZIP
 * UTF-8 flag, and fflate returns the names of unflagged entries with one
 * character per byte. Names that are not valid UTF-8 stay as they are.
 */
function decodeZipEntryName(name: string): string {
  // eslint-disable-next-line no-control-regex
  if (!/^[\x00-\xff]*[\x80-\xff][\x00-\xff]*$/.test(name)) return name;
  try {
    return new TextDecoder("utf-8", { fatal: true }).decode(
      Uint8Array.from(name, (ch) => ch.charCodeAt(0)),
    );
  } catch {
    return name;
  }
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

/**
 * Parses POSIX PAX extended header records strictly by UTF-8 byte length.
 * Each record has the form `<byteLen> <key>=<value>\n` where `<byteLen>`
 * counts raw bytes (including the length digits, space, and trailing newline).
 */
export function parsePaxHeader(payload: Uint8Array): Record<string, string> {
  const decoder = new TextDecoder("utf-8");
  const out: Record<string, string> = {};
  let cursor = 0;

  while (cursor < payload.length) {
    let space = cursor;
    while (space < payload.length && payload[space] !== 0x20) {
      space += 1;
    }
    if (space >= payload.length) break;

    let lenStr = "";
    for (let i = cursor; i < space; i++) {
      lenStr += String.fromCharCode(payload[i]!);
    }
    const byteLen = Number.parseInt(lenStr, 10);
    if (!Number.isFinite(byteLen) || byteLen <= space - cursor + 1) break;
    const recordEnd = cursor + byteLen;
    if (recordEnd > payload.length) break;

    let contentEnd = recordEnd;
    if (contentEnd > space + 1 && payload[contentEnd - 1] === 0x0a) {
      contentEnd -= 1;
    }
    const recordText = decoder.decode(payload.subarray(space + 1, contentEnd));
    const eq = recordText.indexOf("=");
    if (eq > 0) {
      out[recordText.slice(0, eq)] = recordText.slice(eq + 1);
    }
    cursor = recordEnd;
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

/**
 * Streams compressed bytes into fflate's `Gunzip` in fixed 64 KiB chunks so
 * decompression aborts as soon as cumulative output crosses `maxBytes`,
 * preventing full-member memory spikes on gzip bombs.
 */
export async function gunzipBounded(
  compressed: Uint8Array,
  maxBytes: number,
): Promise<Uint8Array> {
  const { Gunzip } = await import("fflate");
  const chunks: Uint8Array[] = [];
  let total = 0;

  const gunzip = new Gunzip((chunk) => {
    total += chunk.length;
    if (total > maxBytes) {
      chunks.length = 0;
      throw new PreviewBudgetExceededError("Archive exceeds safe decompression limit");
    }
    chunks.push(chunk);
  });

  for (let offset = 0; offset < compressed.length; offset += GUNZIP_INPUT_CHUNK_BYTES) {
    const end = Math.min(offset + GUNZIP_INPUT_CHUNK_BYTES, compressed.length);
    const isFinal = end >= compressed.length;
    gunzip.push(compressed.subarray(offset, end), isFinal);
  }
  if (compressed.length === 0) {
    gunzip.push(compressed, true);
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
      const normalized = normalizeArchivePath(decodeZipEntryName(file.name));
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
            throw new PreviewBudgetExceededError("Entry exceeds safe decompression limit");
          }
          const extracted = unzipSync(bytes, {
            filter: (candidate) => candidate.name === rawName,
          });
          const content = extracted[rawName];
          if (!content) throw new Error("Archive entry not found");
          if (content.byteLength > MAX_ENTRY_EXTRACT_BYTES) {
            throw new PreviewBudgetExceededError("Entry exceeds safe decompression limit");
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

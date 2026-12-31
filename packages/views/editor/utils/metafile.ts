import {
  DEFAULT_OFFICE_MAX_ENTRY_BYTES,
  DEFAULT_OFFICE_MAX_UNCOMPRESSED_BYTES,
  PreviewBudgetExceededError,
} from "./zip-budget";

/** Conversion budgets shared with the ZIP preview limits. */
export const METAFILE_MAX_ENTRY_BYTES = DEFAULT_OFFICE_MAX_ENTRY_BYTES;
export const METAFILE_MAX_TOTAL_BYTES = DEFAULT_OFFICE_MAX_UNCOMPRESSED_BYTES;
export const METAFILE_PER_IMAGE_TIMEOUT_MS = 5_000;
export const METAFILE_TOTAL_TIMEOUT_MS = 15_000;

const METAFILE_MIMES = new Set([
  "image/x-emf",
  "image/emf",
  "image/x-wmf",
  "image/wmf",
  "image/x-emz",
  "image/x-wmz",
]);

const HEADER_BYTES = 48;
const INFLATE_CHUNK_BYTES = 4 * 1024;

export interface MetafileWorkerRequest {
  id: number;
  bytes: Uint8Array;
  maxBytes: number;
}

export type MetafileWorkerResponse =
  | { id: number; ok: true; svg: string | null; inflatedBytes: number }
  | { id: number; ok: false; reason: "budget" | "error"; inflatedBytes?: number };

export interface MetafileWorkerLike {
  postMessage(message: MetafileWorkerRequest, transfer?: Transferable[]): void;
  addEventListener(type: "message", listener: (event: MessageEvent<MetafileWorkerResponse>) => void): void;
  addEventListener(type: "error", listener: (event: Event) => void): void;
  terminate(): void;
}

export function isMetafileMime(mime: string): boolean {
  return METAFILE_MIMES.has(mime);
}

export function isGenericImageMime(mime: string): boolean {
  return mime === "" || mime === "application/octet-stream";
}

export function parseBase64DataUrl(src: string): { mime: string; payload: string } | null {
  const match = /^data:([^;,]*)(;base64)?,(.*)$/s.exec(src);
  if (!match || !match[2]) return null;
  return { mime: (match[1] ?? "").toLowerCase(), payload: match[3] ?? "" };
}

/** Decodes only the start of a base64 data URL, enough to inspect a header. */
export function decodeBase64Prefix(payload: string, maxBytes = HEADER_BYTES): Uint8Array | null {
  if (maxBytes <= 0) return new Uint8Array(0);
  const chars = Math.min(payload.length, Math.ceil(maxBytes / 3) * 4);
  let prefix = payload.slice(0, chars);
  const padding = prefix.indexOf("=");
  if (padding >= 0) prefix = prefix.slice(0, padding);
  const remainder = prefix.length % 4;
  if (remainder === 1) prefix = prefix.slice(0, -1);
  const padded = prefix + (remainder === 2 ? "==" : remainder === 3 ? "=" : "");
  try {
    const binary = atob(padded);
    const length = Math.min(binary.length, maxBytes);
    const bytes = new Uint8Array(length);
    for (let i = 0; i < length; i++) bytes[i] = binary.charCodeAt(i);
    return bytes;
  } catch {
    return null;
  }
}

export function decodeBase64Bytes(payload: string): Uint8Array | null {
  try {
    const binary = atob(payload);
    const bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
    return bytes;
  } catch {
    return null;
  }
}

function isEmfHeader(bytes: Uint8Array): boolean {
  if (bytes.length < 44) return false;
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  return (
    view.getUint32(0, true) === 1 &&
    bytes[40] === 0x20 &&
    bytes[41] === 0x45 &&
    bytes[42] === 0x4d &&
    bytes[43] === 0x46
  );
}

export function isGzipHeader(bytes: Uint8Array): boolean {
  return bytes.length >= 2 && bytes[0] === 0x1f && bytes[1] === 0x8b;
}

/**
 * Standard WMF headers are 18 bytes (9 words): type 1/2, header size 9 words,
 * and version 0x0100 or 0x0300. A placeable header adds 22 bytes before it.
 */
export function isWmfHeader(bytes: Uint8Array): boolean {
  let offset = 0;
  if (
    bytes.length >= 4 &&
    bytes[0] === 0xd7 &&
    bytes[1] === 0xcd &&
    bytes[2] === 0xc6 &&
    bytes[3] === 0x9a
  ) {
    offset = 22;
  }
  if (bytes.length < offset + 18) return false;
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const type = view.getUint16(offset, true);
  const headerSize = view.getUint16(offset + 2, true);
  const version = view.getUint16(offset + 4, true);
  return (
    (type === 1 || type === 2) &&
    headerSize === 9 &&
    (version === 0x0100 || version === 0x0300)
  );
}

export function isRawMetafileHeader(bytes: Uint8Array): boolean {
  return isEmfHeader(bytes) || isWmfHeader(bytes);
}

export function isMetafileHeader(bytes: Uint8Array): boolean {
  return isRawMetafileHeader(bytes) || isGzipHeader(bytes);
}

/**
 * True when a data URL holds a Windows metafile we should convert. MIME types
 * that browsers support are rejected before reading any image payload; generic
 * content types only decode the first header bytes.
 */
export function isMetafileDataUrl(src: string): boolean {
  const parsed = parseBase64DataUrl(src);
  if (!parsed) return false;
  if (!isMetafileMime(parsed.mime) && !isGenericImageMime(parsed.mime)) return false;
  const header = decodeBase64Prefix(parsed.payload);
  return !!header && isMetafileHeader(header);
}

export function base64DecodedLength(payload: string): number {
  const padding = payload.endsWith("==") ? 2 : payload.endsWith("=") ? 1 : 0;
  return Math.max(0, Math.floor((payload.length * 3) / 4) - padding);
}

function concatChunks(chunks: Uint8Array[], total: number): Uint8Array {
  const out = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    out.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return out;
}

/**
 * Inflates a gzip-compressed metafile (.emz/.wmz) while counting streamed
 * output, so a small compressed image cannot expand to hundreds of MiB.
 */
export async function inflateMetafileBytes(
  bytes: Uint8Array,
  maxBytes = METAFILE_MAX_ENTRY_BYTES,
): Promise<{ bytes: Uint8Array; inflatedBytes: number }> {
  if (!isGzipHeader(bytes)) {
    if (bytes.byteLength > maxBytes) {
      throw new PreviewBudgetExceededError("Metafile exceeds preview size limit");
    }
    return { bytes, inflatedBytes: bytes.byteLength };
  }

  if (typeof DecompressionStream !== "undefined" && typeof ReadableStream !== "undefined") {
    let offset = 0;
    const source = new ReadableStream<Uint8Array>({
      pull(controller) {
        if (offset >= bytes.byteLength) {
          controller.close();
          return;
        }
        const end = Math.min(offset + INFLATE_CHUNK_BYTES, bytes.byteLength);
        controller.enqueue(bytes.subarray(offset, end));
        offset = end;
      },
    });
    const stream = source.pipeThrough(
      new DecompressionStream("gzip") as ReadableWritablePair<Uint8Array, Uint8Array>,
    );
    const reader = stream.getReader();
    const chunks: Uint8Array[] = [];
    let total = 0;
    try {
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        if (!value) continue;
        total += value.byteLength;
        if (total > maxBytes) {
          await reader.cancel().catch(() => {});
          throw new PreviewBudgetExceededError("Metafile expands beyond preview size limit");
        }
        chunks.push(value);
      }
    } finally {
      reader.releaseLock();
    }
    return { bytes: concatChunks(chunks, total), inflatedBytes: total };
  }

  const { Gunzip } = await import("fflate");
  const chunks: Uint8Array[] = [];
  let total = 0;
  const gunzip = new Gunzip((chunk) => {
    total += chunk.byteLength;
    if (total > maxBytes) {
      throw new PreviewBudgetExceededError("Metafile expands beyond preview size limit");
    }
    chunks.push(chunk);
  });
  for (let offset = 0; offset < bytes.byteLength; offset += INFLATE_CHUNK_BYTES) {
    const end = Math.min(offset + INFLATE_CHUNK_BYTES, bytes.byteLength);
    gunzip.push(bytes.subarray(offset, end), end === bytes.byteLength);
  }
  return { bytes: concatChunks(chunks, total), inflatedBytes: total };
}

/**
 * Pure RFC 7578 `multipart/form-data` encoder for mobile file uploads.
 *
 * Why we encode to `Uint8Array` instead of passing React Native's legacy
 * `{ uri, name, type }` object in `FormData`:
 *   - Expo SDK 57 replaces `globalThis.fetch` with `expo/fetch`, whose
 *     `convertFormDataAsync` throws `Unsupported FormDataPart implementation`
 *     for `{ uri, name, type }` objects.
 *   - Encoding directly to `Uint8Array` passes through `expo/fetch`'s
 *     `normalizeBodyInitAsync` (`ArrayBuffer.isView`) straight into native
 *     `Data`, works identically across iOS, Web, and Node tests, and preserves
 *     UTF-8 / space filenames verbatim without `encodeURIComponent` mangling.
 */

export interface MultipartFilePart {
  fieldName: string;
  filename: string;
  contentType: string;
  bytes: Uint8Array;
}

export interface MultipartTextField {
  name: string;
  value: string;
}

export interface EncodedMultipartBody {
  body: Uint8Array<ArrayBuffer>;
  contentType: string;
  boundary: string;
}

const BOUNDARY_CHARS =
  "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789";

function createBoundary(): string {
  let suffix = "";
  for (let i = 0; i < 24; i++) {
    suffix += BOUNDARY_CHARS.charAt(
      Math.floor(Math.random() * BOUNDARY_CHARS.length),
    );
  }
  return `----MulticaUploadBoundary${suffix}`;
}

function sanitizeHeaderValue(value: string): string {
  return value.replace(/[\r\n]/g, " ").trim();
}

function escapeQuotedFilename(filename: string): string {
  const cleaned = filename
    .replace(/[\r\n]/g, "")
    .replace(/[/\\]/g, "_")
    .trim();
  const safe = cleaned || "upload";
  return safe.replace(/"/g, '\\"');
}

export function encodeMultipartFormData(
  file: MultipartFilePart,
  fields: readonly MultipartTextField[] = [],
  boundary: string = createBoundary(),
): EncodedMultipartBody {
  const encoder = new TextEncoder();
  const chunks: Uint8Array[] = [];

  const fileHeader =
    `--${boundary}\r\n` +
    `Content-Disposition: form-data; name="${sanitizeHeaderValue(file.fieldName)}"; filename="${escapeQuotedFilename(file.filename)}"\r\n` +
    `Content-Type: ${sanitizeHeaderValue(file.contentType) || "application/octet-stream"}\r\n` +
    `\r\n`;
  chunks.push(encoder.encode(fileHeader));
  chunks.push(file.bytes);
  chunks.push(encoder.encode("\r\n"));

  for (const field of fields) {
    if (!field.value) continue;
    const textPart =
      `--${boundary}\r\n` +
      `Content-Disposition: form-data; name="${sanitizeHeaderValue(field.name)}"\r\n` +
      `\r\n` +
      `${field.value}\r\n`;
    chunks.push(encoder.encode(textPart));
  }

  chunks.push(encoder.encode(`--${boundary}--\r\n`));

  let totalLength = 0;
  for (const chunk of chunks) {
    totalLength += chunk.byteLength;
  }
  const body = new Uint8Array(totalLength);
  let offset = 0;
  for (const chunk of chunks) {
    body.set(chunk, offset);
    offset += chunk.byteLength;
  }

  return {
    body,
    contentType: `multipart/form-data; boundary=${boundary}`,
    boundary,
  };
}

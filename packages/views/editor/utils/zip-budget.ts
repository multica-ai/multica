/**
 * Zero-decompression ZIP budget preflight for OOXML containers (`.xlsx`,
 * `.docx`) and archives.
 *
 * Inspects only the ZIP central directory (`filter: () => false`) before any
 * parser library inflates a single entry, rejecting zip bombs and oversized
 * workbooks/documents early so the browser never allocates unbounded memory.
 */

export const DEFAULT_OFFICE_MAX_ENTRIES = 5_000;
export const DEFAULT_OFFICE_MAX_UNCOMPRESSED_BYTES = 64 * 1024 * 1024;
export const DEFAULT_OFFICE_MAX_ENTRY_BYTES = 32 * 1024 * 1024;

export class PreviewBudgetExceededError extends Error {
  constructor(message = "File exceeds safe in-browser preview budget") {
    super(message);
    this.name = "PreviewBudgetExceededError";
  }
}

export interface ZipBudgetOptions {
  maxEntries?: number;
  maxTotalBytes?: number;
  maxSingleEntryBytes?: number;
}

export async function assertZipUnpackBudget(
  data: ArrayBuffer,
  options: ZipBudgetOptions = {},
): Promise<void> {
  const maxEntries = options.maxEntries ?? DEFAULT_OFFICE_MAX_ENTRIES;
  const maxTotalBytes = options.maxTotalBytes ?? DEFAULT_OFFICE_MAX_UNCOMPRESSED_BYTES;
  const maxSingleEntryBytes = options.maxSingleEntryBytes ?? DEFAULT_OFFICE_MAX_ENTRY_BYTES;

  const { unzipSync } = await import("fflate");
  const bytes = new Uint8Array(data);
  let entryCount = 0;
  let totalBytes = 0;

  unzipSync(bytes, {
    filter(file) {
      entryCount += 1;
      if (entryCount > maxEntries) {
        throw new PreviewBudgetExceededError("ZIP entry count exceeds preview limit");
      }
      if (file.originalSize > maxSingleEntryBytes) {
        throw new PreviewBudgetExceededError("ZIP entry size exceeds preview limit");
      }
      totalBytes += file.originalSize;
      if (totalBytes > maxTotalBytes) {
        throw new PreviewBudgetExceededError("Total uncompressed size exceeds preview limit");
      }
      return false;
    },
  });
}

/**
 * Extracts a single small metadata entry (such as `xl/workbook.xml`) from a
 * ZIP container without decompressing the rest of the archive.
 */
export async function readSmallZipEntry(
  data: ArrayBuffer,
  targetPath: string,
  maxBytes = 2 * 1024 * 1024,
): Promise<Uint8Array | null> {
  const { unzipSync } = await import("fflate");
  const bytes = new Uint8Array(data);
  const lowerTarget = targetPath.toLowerCase();
  let matchedName: string | null = null;

  const extracted = unzipSync(bytes, {
    filter(file) {
      if (file.name.toLowerCase() !== lowerTarget) return false;
      if (file.originalSize > maxBytes) {
        throw new PreviewBudgetExceededError("ZIP metadata entry exceeds preview limit");
      }
      matchedName = file.name;
      return true;
    },
  });

  if (!matchedName) return null;
  const out = extracted[matchedName];
  if (!out) return null;
  if (out.byteLength > maxBytes) {
    throw new PreviewBudgetExceededError("ZIP metadata entry exceeds preview limit");
  }
  return out;
}

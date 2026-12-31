// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { gzipSync } from "fflate";
import {
  decodeBase64Prefix,
  inflateMetafileBytes,
  isMetafileDataUrl,
  isMetafileHeader,
  isRawMetafileHeader,
  isWmfHeader,
  METAFILE_MAX_ENTRY_BYTES,
  METAFILE_MAX_TOTAL_BYTES,
} from "./metafile";
import { PreviewBudgetExceededError } from "./zip-budget";

function buildEmf(): Uint8Array {
  const bytes = new Uint8Array(88 + 24 + 20);
  const view = new DataView(bytes.buffer);
  view.setUint32(0, 1, true);
  view.setUint32(4, 88, true);
  view.setInt32(16, 100, true);
  view.setInt32(20, 50, true);
  view.setInt32(32, 2646, true);
  view.setInt32(36, 1323, true);
  view.setUint32(40, 0x464d4520, true);
  view.setUint32(44, 0x00010000, true);
  view.setUint32(48, bytes.byteLength, true);
  view.setUint32(52, 3, true);
  view.setUint16(56, 1, true);
  view.setInt32(72, 100, true);
  view.setInt32(76, 50, true);
  view.setInt32(80, 2646, true);
  view.setInt32(84, 1323, true);
  view.setUint32(88, 43, true);
  view.setUint32(92, 24, true);
  view.setInt32(104, 100, true);
  view.setInt32(108, 50, true);
  view.setUint32(112, 14, true);
  view.setUint32(116, 20, true);
  view.setUint32(128, 20, true);
  return bytes;
}

function buildWmf({
  version = 0x0300,
  headerSize = 9,
  placeable = false,
}: { version?: number; headerSize?: number; placeable?: boolean } = {}): Uint8Array {
  const bytes = new Uint8Array((placeable ? 22 : 0) + 18 + 14 + 6);
  const view = new DataView(bytes.buffer);
  if (placeable) {
    view.setUint32(0, 0x9ac6cdd7, true);
    view.setInt16(10, 100, true);
    view.setInt16(12, 50, true);
    view.setUint16(14, 1440, true);
  }
  const offset = placeable ? 22 : 0;
  view.setUint16(offset, 1, true);
  view.setUint16(offset + 2, headerSize, true);
  view.setUint16(offset + 4, version, true);
  view.setUint32(offset + 6, 19, true);
  view.setUint32(offset + 12, 7, true);
  const record = offset + 18;
  view.setUint32(record, 7, true);
  view.setUint16(record + 4, 0x041b, true);
  view.setInt16(record + 6, 50, true);
  view.setInt16(record + 8, 100, true);
  view.setUint32(record + 14, 3, true);
  view.setUint16(record + 18, 0, true);
  return bytes;
}

function dataUrl(mime: string, bytes: Uint8Array): string {
  return `data:${mime};base64,${Buffer.from(bytes).toString("base64")}`;
}

describe("metafile header detection", () => {
  it("recognizes valid EMF and standard WMF headers", () => {
    expect(isMetafileHeader(buildEmf())).toBe(true);
    expect(isWmfHeader(buildWmf({ version: 0x0300 }))).toBe(true);
    expect(isWmfHeader(buildWmf({ version: 0x0100 }))).toBe(true);
    expect(isWmfHeader(buildWmf({ version: 0x0100, placeable: true }))).toBe(true);
    expect(isWmfHeader(buildWmf({ version: 0x0300, placeable: true }))).toBe(true);
  });

  it("distinguishes raw EMF/WMF headers from gzip-compressed metafiles", () => {
    expect(isRawMetafileHeader(buildEmf())).toBe(true);
    expect(isRawMetafileHeader(buildWmf())).toBe(true);
    expect(isRawMetafileHeader(gzipSync(buildEmf()))).toBe(false);
    expect(isMetafileHeader(gzipSync(buildEmf()))).toBe(true);
  });

  it("rejects malformed WMF header size, version, or type", () => {
    expect(isWmfHeader(buildWmf({ headerSize: 8 }))).toBe(false);
    expect(isWmfHeader(buildWmf({ headerSize: 10 }))).toBe(false);
    expect(isWmfHeader(buildWmf({ version: 0x0400 }))).toBe(false);
    expect(isWmfHeader(buildWmf().slice(0, 17))).toBe(false);
    const badType = buildWmf();
    new DataView(badType.buffer).setUint16(0, 3, true);
    expect(isWmfHeader(badType)).toBe(false);
  });

  it("checks the MIME type before decoding a full image payload", () => {
    const png = new Uint8Array(1024);
    png.set([137, 80, 78, 71, 13, 10, 26, 10]);
    const atob = vi.spyOn(globalThis, "atob");
    expect(isMetafileDataUrl(dataUrl("image/png", png))).toBe(false);
    expect(atob).not.toHaveBeenCalled();
    atob.mockRestore();
  });

  it("reads only the header bytes of a generic content type", () => {
    const png = new Uint8Array(4096);
    png.set([137, 80, 78, 71, 13, 10, 26, 10]);
    const payload = Buffer.from(png).toString("base64");
    const atob = vi.spyOn(globalThis, "atob");
    expect(isMetafileDataUrl(`data:application/octet-stream;base64,${payload}`)).toBe(false);
    expect(atob).toHaveBeenCalledTimes(1);
    expect(atob.mock.calls[0]![0]!.length).toBeLessThanOrEqual(64);
    atob.mockRestore();
  });

  it("accepts generic content types when the header is a metafile", () => {
    expect(isMetafileDataUrl(dataUrl("application/octet-stream", buildEmf()))).toBe(true);
    expect(isMetafileDataUrl(dataUrl("image/x-emf", buildEmf()))).toBe(true);
    expect(isMetafileDataUrl(dataUrl("image/x-wmf", buildWmf()))).toBe(true);
  });

  it("decodes only the requested base64 prefix", () => {
    const bytes = new Uint8Array(100).map((_, index) => index);
    const prefix = decodeBase64Prefix(Buffer.from(bytes).toString("base64"), 8);
    expect(prefix).toEqual(bytes.slice(0, 8));
  });
});

describe("metafile inflation budgets", () => {
  it("keeps the preview limits at 32 MiB per entry and 64 MiB total", () => {
    expect(METAFILE_MAX_ENTRY_BYTES).toBe(32 * 1024 * 1024);
    expect(METAFILE_MAX_TOTAL_BYTES).toBe(64 * 1024 * 1024);
  });

  it("returns plain bytes and counts their size", async () => {
    const bytes = buildEmf();
    const result = await inflateMetafileBytes(bytes, 1024);
    expect(result.bytes).toBe(bytes);
    expect(result.inflatedBytes).toBe(bytes.byteLength);
    await expect(inflateMetafileBytes(bytes, 10)).rejects.toBeInstanceOf(PreviewBudgetExceededError);
  });

  it("inflates gzip-compressed metafiles and reports the inflated size", async () => {
    const original = buildEmf();
    const compressed = gzipSync(original);
    const result = await inflateMetafileBytes(compressed, 1024);
    expect(result.bytes).toEqual(original);
    expect(result.inflatedBytes).toBe(original.byteLength);
  });

  it("stops streaming when the inflated size exceeds the limit", async () => {
    const compressed = gzipSync(new Uint8Array(4 * 1024 * 1024));
    await expect(inflateMetafileBytes(compressed, 64 * 1024)).rejects.toBeInstanceOf(
      PreviewBudgetExceededError,
    );
  });

  it("stops feeding compressed input as soon as the output limit is crossed", async () => {
    const source = new Uint8Array(128 * 1024);
    let state = 123456789;
    for (let i = 0; i < source.length; i += 1) {
      state = (Math.imul(state, 1664525) + 1013904223) >>> 0;
      source[i] = state >>> 24;
    }
    const compressed = gzipSync(source);
    const track = (input: Uint8Array) => {
      const bytes = new Uint8Array(input);
      const original = bytes.subarray.bind(bytes);
      let readEnd = 0;
      bytes.subarray = ((start?: number, end?: number) => {
        readEnd = Math.max(readEnd, end ?? bytes.byteLength);
        return original(start, end);
      }) as typeof bytes.subarray;
      return { bytes, readEnd: () => readEnd };
    };

    const native = track(compressed);
    await expect(inflateMetafileBytes(native.bytes, 8 * 1024)).rejects.toBeInstanceOf(
      PreviewBudgetExceededError,
    );
    expect(native.readEnd()).toBeLessThan(compressed.byteLength);

    vi.stubGlobal("DecompressionStream", undefined);
    try {
      const fallback = track(compressed);
      await expect(inflateMetafileBytes(fallback.bytes, 8 * 1024)).rejects.toBeInstanceOf(
        PreviewBudgetExceededError,
      );
      expect(fallback.readEnd()).toBeLessThan(compressed.byteLength);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("falls back to streaming fflate inflation when DecompressionStream is unavailable", async () => {
    const original = buildEmf();
    const compressed = gzipSync(original);
    vi.stubGlobal("DecompressionStream", undefined);
    try {
      const result = await inflateMetafileBytes(compressed, 1024);
      expect(result.bytes).toEqual(original);
      expect(result.inflatedBytes).toBe(original.byteLength);
      await expect(inflateMetafileBytes(gzipSync(new Uint8Array(128 * 1024)), 1024)).rejects.toBeInstanceOf(
        PreviewBudgetExceededError,
      );
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("accepts a gzip entry exactly at the 32 MiB entry limit and rejects one byte over", async () => {
    const exact = gzipSync(new Uint8Array(METAFILE_MAX_ENTRY_BYTES));
    const result = await inflateMetafileBytes(exact);
    expect(result.inflatedBytes).toBe(METAFILE_MAX_ENTRY_BYTES);

    const over = gzipSync(new Uint8Array(METAFILE_MAX_ENTRY_BYTES + 1));
    await expect(inflateMetafileBytes(over)).rejects.toBeInstanceOf(PreviewBudgetExceededError);
  });
});

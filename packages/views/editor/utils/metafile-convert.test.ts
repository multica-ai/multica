// @vitest-environment node
import { describe, expect, it } from "vitest";
import { gzipSync } from "fflate";
import { convertMetafileBytes } from "./metafile-convert";
import { PreviewBudgetExceededError } from "./zip-budget";

// Fixture from emf-converter's Windows-verified GDI/EMF+ test suite
// (Apache-2.0): src/__fixtures__/gdi/textx-plus-systemdefault.emf.
const EMF_PLUS_FIXTURE = "AQAAAGwAAAAAAAAAAAAAAMkAAABlAAAAAAAAAAAAAAC0IAAAqwwAACBFTUYAAAEAHAMAAAkAAAABAAAAAAAAAAAAAAAAAAAAAAoAAKAFAABVAgAAUAEAAAAAAAAAAAAAAAAAAAgcCQCAIAUARgAAACwAAAAgAAAARU1GKwFAAAAcAAAAEAAAAAIQwNsBAAAAYAAAAGAAAABGAAAA0AEAAMQBAABFTUYrMEACABAAAAAEAAAAAACAPwlAAAAQAAAABAAAAP////8IQAAGMAAAACQAAAACEMDbAACAQQIAAAAAAAAAAAAAAAUAAABBAFIASQBBAEwAAAAcQACAWAAAAEwAAAAAAAD//////xcAAAAAAMBAAADAQAAAAAAAAAAARwBEAEkAKwAgAEQAcgBhAHcAUwB0AHIAaQBuAGcAIABBAGcAIAAwADEAMgAzAAAACEABBkQAAAA4AAAAAhDA2wAAsEECAAAAAgAAAAAAAAAPAAAAVABJAE0ARQBTACAATgBFAFcAIABSAE8ATQBBAE4AAAAcQAGASAAAADwAAACgQCD//////w8AAAAAAMBAAAAgQgAAAAAAAAAASQB0AGEAbABpAGMAIABUAGkAbQBlAHMAIAAyADIAAAAIQAIGNAAAACgAAAACEMDbAABAQQIAAAAFAAAAAAAAAAgAAABTAEUARwBPAEUAIABVAEkAHEACgFgAAABMAAAAAAAA//////8XAAAAAADAQAAAqEIAAAAAAAAAAEIAbwBsAGQAIAB1AG4AZABlAHIAbABpAG4AZQAgAFMAZQBnAG8AZQAgADEAMgAAACEAAAAIAAAAYgAAAAwAAAABAAAATAAAAGQAAAAAAAAAAAAAAMkAAABlAAAAAAAAAAAAAADKAAAAZgAAACkAqgAAAAAAAAAAAAAAgD8AAAAAAAAAAAAAgD8AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAACIAAAAMAAAA/////0YAAAAcAAAAEAAAAEVNRisCQAAADAAAAAAAAAAOAAAAFAAAAAAAAAAQAAAAFAAAAA==";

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

function buildWmf(version: number, placeable: boolean): Uint8Array {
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
  view.setUint16(offset + 2, 9, true);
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

describe("real metafile conversion", () => {
  it("converts a valid EMF file to an SVG data URL", async () => {
    const emf = buildEmf();
    const result = await convertMetafileBytes(emf);
    expect(result.inflatedBytes).toBe(emf.byteLength);
    expect(result.svg).toMatch(/^data:image\/svg\+xml;base64,/);
  });

  it.each([
    [0x0100, false],
    [0x0100, true],
    [0x0300, false],
    [0x0300, true],
  ])("converts a valid WMF file (version 0x%s, placeable %s)", async (version, placeable) => {
    const wmf = buildWmf(version, placeable);
    const result = await convertMetafileBytes(wmf);
    expect(result.inflatedBytes).toBe(wmf.byteLength);
    expect(result.svg).toMatch(/^data:image\/svg\+xml;base64,/);
  });

  it("converts an EMF+ image with text", async () => {
    const bytes = Uint8Array.from(Buffer.from(EMF_PLUS_FIXTURE, "base64"));
    const result = await convertMetafileBytes(bytes);
    expect(result.svg).toMatch(/^data:image\/svg\+xml;base64,/);
  });

  it("converts a gzip-compressed .emz file and reports its inflated size", async () => {
    const emf = buildEmf();
    const compressed = gzipSync(emf);
    const result = await convertMetafileBytes(compressed);
    expect(result.inflatedBytes).toBe(emf.byteLength);
    expect(result.svg).toMatch(/^data:image\/svg\+xml;base64,/);
  });

  it("rejects a gzip file containing another gzip layer", async () => {
    const innerGzip = gzipSync(buildEmf());
    const doubleCompressed = gzipSync(innerGzip);
    const result = await convertMetafileBytes(doubleCompressed);
    expect(result.svg).toBeNull();
    expect(result.inflatedBytes).toBe(innerGzip.byteLength);
  });

  it("rejects a compressed image that expands beyond the budget", async () => {
    const compressed = gzipSync(new Uint8Array(2 * 1024 * 1024));
    await expect(convertMetafileBytes(compressed, 64 * 1024)).rejects.toBeInstanceOf(
      PreviewBudgetExceededError,
    );
  });
});

// @vitest-environment node
import { describe, expect, it } from "vitest";
import { isOle2Container, openXlsWorkbook, parseXlsWorkbook } from "./parse-xls";
import type { SpreadsheetBudget } from "./spreadsheet-budget";
import { PreviewBudgetExceededError } from "./zip-budget";

function u16(v: number): number[] {
  return [v & 0xff, (v >> 8) & 0xff];
}
function u32(v: number): number[] {
  return [v & 0xff, (v >> 8) & 0xff, (v >> 16) & 0xff, (v >>> 24) & 0xff];
}
function f64(v: number): number[] {
  const buf = new ArrayBuffer(8);
  new DataView(buf).setFloat64(0, v, true);
  return Array.from(new Uint8Array(buf));
}
function record(opcode: number, payload: number[]): number[] {
  return [...u16(opcode), ...u16(payload.length), ...payload];
}
function biffString(text: string, oneByteLen = false): number[] {
  const hasHigh = Array.from(text).some((ch) => ch.charCodeAt(0) > 0xff);
  const lenBytes = oneByteLen ? [text.length] : u16(text.length);
  const flag = hasHigh ? 0x01 : 0x00;
  const chars: number[] = [];
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    if (hasHigh) {
      chars.push(code & 0xff, (code >> 8) & 0xff);
    } else {
      chars.push(code & 0xff);
    }
  }
  return [...lenBytes, flag, ...chars];
}

/**
 * Wraps a raw BIFF8 Workbook byte stream inside a valid MS-CFB (OLE2)
 * container with 512-byte sectors (FAT + Directory + Workbook stream).
 */
export function wrapInOle2Workbook(workbookBytes: Uint8Array): ArrayBuffer {
  const sectorSize = 512;
  // Pad Workbook stream to >= 4096 so it sits cleanly in regular FAT sectors.
  const paddedStreamLen = Math.max(4096, Math.ceil(workbookBytes.length / sectorSize) * sectorSize);
  const streamSectors = paddedStreamLen / sectorSize;

  // Sector 0 = FAT, Sector 1 = Directory, Sectors 2..(2+streamSectors-1) = Workbook
  const totalSectors = 2 + streamSectors;
  const file = new Uint8Array((1 + totalSectors) * sectorSize);
  const dv = new DataView(file.buffer);

  // OLE2 Header (512 bytes)
  file.set([0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1], 0);
  dv.setUint16(24, 0x003e, true); // minor version
  dv.setUint16(26, 0x0003, true); // major version 3
  dv.setUint16(28, 0xfffe, true); // little-endian BOM
  dv.setUint16(30, 9, true); // sector shift (512B)
  dv.setUint16(32, 6, true); // mini sector shift (64B)
  dv.setUint32(44, 1, true); // 1 FAT sector
  dv.setUint32(48, 1, true); // first dir sector = 1
  dv.setUint32(56, 4096, true); // mini stream cutoff
  dv.setUint32(60, 0xfffffffe, true); // no miniFAT
  dv.setUint32(64, 0, true);
  dv.setUint32(68, 0xfffffffe, true); // no extra DIFAT
  dv.setUint32(72, 0, true);
  // DIFAT[0] = sector 0 (FAT), rest = FREESECT
  dv.setUint32(76, 0, true);
  for (let i = 1; i < 109; i++) dv.setUint32(76 + i * 4, 0xffffffff, true);

  // Sector 0: FAT
  const fatOff = sectorSize;
  for (let i = 0; i < sectorSize / 4; i++) dv.setUint32(fatOff + i * 4, 0xffffffff, true);
  dv.setUint32(fatOff + 0 * 4, 0xfffffffd, true); // FATSECT
  dv.setUint32(fatOff + 1 * 4, 0xfffffffe, true); // Dir ENDOFCHAIN
  for (let s = 0; s < streamSectors; s++) {
    const next = s + 1 < streamSectors ? 2 + s + 1 : 0xfffffffe;
    dv.setUint32(fatOff + (2 + s) * 4, next, true);
  }

  // Sector 1: Directory (Root Entry + Workbook stream)
  const dirOff = 2 * sectorSize;
  const writeDirName = (entryOff: number, name: string) => {
    for (let i = 0; i < name.length; i++) {
      dv.setUint16(entryOff + i * 2, name.charCodeAt(i), true);
    }
    dv.setUint16(entryOff + name.length * 2, 0, true);
    dv.setUint16(entryOff + 64, (name.length + 1) * 2, true);
  };
  writeDirName(dirOff, "Root Entry");
  file[dirOff + 66] = 5; // root storage
  dv.setUint32(dirOff + 116, 0xfffffffe, true);
  dv.setUint32(dirOff + 120, 0, true);

  const wbDirOff = dirOff + 128;
  writeDirName(wbDirOff, "Workbook");
  file[wbDirOff + 66] = 2; // stream
  dv.setUint32(wbDirOff + 116, 2, true); // start sector = 2
  dv.setUint32(wbDirOff + 120, workbookBytes.length, true);

  // Sectors 2..: Workbook stream
  file.set(workbookBytes, 3 * sectorSize);
  return file.buffer;
}

export function buildSampleBiff8Xls(): ArrayBuffer {
  const bofGlobals = record(0x0809, [...u16(0x0600), ...u16(0x0005), ...u16(0), ...u16(0), ...u32(0), ...u32(0)]);
  const dateMode1900 = record(0x0022, u16(0));
  // XF 0: general (fmt 0), XF 1: date (built-in fmt 14)
  const xfGeneral = record(0x00e0, [...u16(0), ...u16(0), ...new Array<number>(16).fill(0)]);
  const xfDate = record(0x00e0, [...u16(0), ...u16(14), ...new Array<number>(16).fill(0)]);

  const sstStrings = ["Metric", "Revenue", "日期", "OK"];
  const sstPayload = [
    ...u32(sstStrings.length),
    ...u32(sstStrings.length),
    ...sstStrings.flatMap((s) => biffString(s, false)),
  ];
  const sstRec = record(0x00fc, sstPayload);
  const eofRec = record(0x000a, []);

  // Build sheets first so we can compute exact BOUNDSHEET byte offsets.
  const bofSheet = record(0x0809, [...u16(0x0600), ...u16(0x0010), ...u16(0), ...u16(0), ...u32(0), ...u32(0)]);
  const sheet1Recs = [
    ...bofSheet,
    // Row 0: "Metric", "Revenue", "日期"
    ...record(0x00fd, [...u16(0), ...u16(0), ...u16(0), ...u32(0)]),
    ...record(0x00fd, [...u16(0), ...u16(1), ...u16(0), ...u32(1)]),
    ...record(0x00fd, [...u16(0), ...u16(2), ...u16(0), ...u32(2)]),
    // Row 1: "OK", RK int 4200 (4200 << 2 | 2), NUMBER date 46000 (2025-12-09) with XF 1
    ...record(0x00fd, [...u16(1), ...u16(0), ...u16(0), ...u32(3)]),
    ...record(0x027e, [...u16(1), ...u16(1), ...u16(0), ...u32((4200 << 2) | 0x02)]),
    ...record(0x0203, [...u16(1), ...u16(2), ...u16(1), ...f64(46000)]),
    // Row 2: BOOLERR TRUE, FORMULA cached number 99.5, FORMULA cached string "sum"
    ...record(0x0205, [...u16(2), ...u16(0), ...u16(0), 1, 0]),
    ...record(0x0006, [...u16(2), ...u16(1), ...u16(0), ...f64(99.5), ...u16(0), ...u32(0), ...u16(0)]),
    ...record(0x0006, [...u16(2), ...u16(2), ...u16(0), 0, 0, 0, 0, 0, 0, 0xff, 0xff, ...u16(0), ...u32(0), ...u16(0)]),
    ...record(0x0207, biffString("sum", false)),
    ...eofRec,
  ];

  const sheet2Recs = [
    ...bofSheet,
    // Row 0: inline LABEL "Region"
    ...record(0x0204, [...u16(0), ...u16(0), ...u16(0), ...biffString("Region", false)]),
    // Row 1: MULRK (col 0 = 12.34 via 1234 / 100, col 1 = 500)
    ...record(0x00bd, [
      ...u16(1),
      ...u16(0),
      ...u16(0),
      ...u32((1234 << 2) | 0x03),
      ...u16(0),
      ...u32((500 << 2) | 0x02),
      ...u16(1),
    ]),
    ...eofRec,
  ];

  const bs1Template = record(0x0085, [...u32(0), 0, 0, ...biffString("Summary", true)]);
  const bs2Template = record(0x0085, [...u32(0), 0, 0, ...biffString("中文表", true)]);

  const globalsLen =
    bofGlobals.length +
    dateMode1900.length +
    xfGeneral.length +
    xfDate.length +
    bs1Template.length +
    bs2Template.length +
    sstRec.length +
    eofRec.length;

  const sheet1Offset = globalsLen;
  const sheet2Offset = globalsLen + sheet1Recs.length;

  const bs1 = record(0x0085, [...u32(sheet1Offset), 0, 0, ...biffString("Summary", true)]);
  const bs2 = record(0x0085, [...u32(sheet2Offset), 0, 0, ...biffString("中文表", true)]);

  const stream = new Uint8Array([
    ...bofGlobals,
    ...dateMode1900,
    ...xfGeneral,
    ...xfDate,
    ...bs1,
    ...bs2,
    ...sstRec,
    ...eofRec,
    ...sheet1Recs,
    ...sheet2Recs,
  ]);

  return wrapInOle2Workbook(stream);
}

describe("parseXlsWorkbook (BIFF8 .xls)", () => {
  it("detects OLE2 containers and parses multi-sheet BIFF8 workbooks", () => {
    const xls = buildSampleBiff8Xls();
    expect(isOle2Container(new Uint8Array(xls))).toBe(true);

    const sheets = parseXlsWorkbook(xls);
    expect(sheets).toHaveLength(2);

    expect(sheets[0]?.name).toBe("Summary");
    expect(sheets[0]?.rows).toEqual([
      ["Metric", "Revenue", "日期"],
      ["OK", "4200", "2025-12-09"],
      ["TRUE", "99.5", "sum"],
    ]);

    expect(sheets[1]?.name).toBe("中文表");
    expect(sheets[1]?.rows).toEqual([
      ["Region", ""],
      ["12.34", "500"],
    ]);
  });

  it("rejects non-OLE2 byte buffers cleanly", () => {
    expect(isOle2Container(new Uint8Array([1, 2, 3, 4]))).toBe(false);
    expect(() => parseXlsWorkbook(new Uint8Array([1, 2, 3, 4]).buffer)).toThrow();
  });

  it("opens sheets lazily and rejects sparse or cumulative-budget-exceeding sheets before allocation", () => {
    const sparseXls = buildSparseTwoSheetXls();
    const smallBudget: SpreadsheetBudget = {
      maxRows: 500,
      maxCols: 20,
      maxSheetCells: 500,
      maxTotalCells: 700,
    };

    // Opening the workbook must NOT expand sheet 2 (which spans 1000 x 50).
    const handle = openXlsWorkbook(sparseXls, smallBudget);
    expect(handle.sheetNames).toEqual(["Compact", "SparseInactive"]);

    // Sheet 1 (2x2 = 4 cells) parses cleanly.
    const sheet1 = handle.readSheet(0);
    expect(sheet1.rows).toEqual([
      ["Key", "Val"],
      ["ok", "1"],
    ]);

    // Sheet 2 has only 2 cells ((0,0) and (999,49)) but would expand to 50,000 dense positions;
    // must abort with PreviewBudgetExceededError before dense allocation.
    expect(() => handle.readSheet(1)).toThrow(PreviewBudgetExceededError);

    // Cumulative multi-sheet cell budget: two sheets of 10x5 = 50 cells each, maxTotalCells = 80.
    const twoSmallXls = buildTwoSheetGridXls(10, 5, 10, 5);
    const tightCumulative: SpreadsheetBudget = {
      maxRows: 100,
      maxCols: 20,
      maxSheetCells: 60,
      maxTotalCells: 80,
    };
    const handle2 = openXlsWorkbook(twoSmallXls, tightCumulative);
    expect(handle2.readSheet(0).rows).toHaveLength(10);
    expect(() => handle2.readSheet(1)).toThrow(PreviewBudgetExceededError);
  });
});

export function buildSparseTwoSheetXls(): ArrayBuffer {
  const bofGlobals = record(0x0809, [...u16(0x0600), ...u16(0x0005), ...u16(0), ...u16(0), ...u32(0), ...u32(0)]);
  const eofRec = record(0x000a, []);
  const bofSheet = record(0x0809, [...u16(0x0600), ...u16(0x0010), ...u16(0), ...u16(0), ...u32(0), ...u32(0)]);

  const sheet1Recs = [
    ...bofSheet,
    ...record(0x0204, [...u16(0), ...u16(0), ...u16(0), ...biffString("Key", false)]),
    ...record(0x0204, [...u16(0), ...u16(1), ...u16(0), ...biffString("Val", false)]),
    ...record(0x0204, [...u16(1), ...u16(0), ...u16(0), ...biffString("ok", false)]),
    ...record(0x027e, [...u16(1), ...u16(1), ...u16(0), ...u32((1 << 2) | 0x02)]),
    ...eofRec,
  ];

  // Only 2 populated cells: (0,0) and (999,49) -> 1,000 x 50 dense positions.
  const sheet2Recs = [
    ...bofSheet,
    ...record(0x0204, [...u16(0), ...u16(0), ...u16(0), ...biffString("start", false)]),
    ...record(0x0204, [...u16(999), ...u16(49), ...u16(0), ...biffString("far", false)]),
    ...eofRec,
  ];

  const bs1Template = record(0x0085, [...u32(0), 0, 0, ...biffString("Compact", true)]);
  const bs2Template = record(0x0085, [...u32(0), 0, 0, ...biffString("SparseInactive", true)]);
  const globalsLen = bofGlobals.length + bs1Template.length + bs2Template.length + eofRec.length;

  const bs1 = record(0x0085, [...u32(globalsLen), 0, 0, ...biffString("Compact", true)]);
  const bs2 = record(0x0085, [
    ...u32(globalsLen + sheet1Recs.length),
    0,
    0,
    ...biffString("SparseInactive", true),
  ]);

  return wrapInOle2Workbook(
    new Uint8Array([...bofGlobals, ...bs1, ...bs2, ...eofRec, ...sheet1Recs, ...sheet2Recs]),
  );
}

export function buildTwoSheetGridXls(
  rows1: number,
  cols1: number,
  rows2: number,
  cols2: number,
): ArrayBuffer {
  const bofGlobals = record(0x0809, [...u16(0x0600), ...u16(0x0005), ...u16(0), ...u16(0), ...u32(0), ...u32(0)]);
  const eofRec = record(0x000a, []);
  const bofSheet = record(0x0809, [...u16(0x0600), ...u16(0x0010), ...u16(0), ...u16(0), ...u32(0), ...u32(0)]);

  const sheet1Recs = [
    ...bofSheet,
    ...record(0x0204, [...u16(0), ...u16(0), ...u16(0), ...biffString("First", false)]),
    ...record(0x0204, [...u16(rows1 - 1), ...u16(cols1 - 1), ...u16(0), ...biffString("End1", false)]),
    ...eofRec,
  ];
  const sheet2Recs = [
    ...bofSheet,
    ...record(0x0204, [...u16(0), ...u16(0), ...u16(0), ...biffString("Second", false)]),
    ...record(0x0204, [...u16(rows2 - 1), ...u16(cols2 - 1), ...u16(0), ...biffString("End2", false)]),
    ...eofRec,
  ];

  const bs1Template = record(0x0085, [...u32(0), 0, 0, ...biffString("SheetA", true)]);
  const bs2Template = record(0x0085, [...u32(0), 0, 0, ...biffString("SheetB", true)]);
  const globalsLen = bofGlobals.length + bs1Template.length + bs2Template.length + eofRec.length;

  const bs1 = record(0x0085, [...u32(globalsLen), 0, 0, ...biffString("SheetA", true)]);
  const bs2 = record(0x0085, [
    ...u32(globalsLen + sheet1Recs.length),
    0,
    0,
    ...biffString("SheetB", true),
  ]);

  return wrapInOle2Workbook(
    new Uint8Array([...bofGlobals, ...bs1, ...bs2, ...eofRec, ...sheet1Recs, ...sheet2Recs]),
  );
}

/**
 * Pure TypeScript read-only OLE2 (MS-CFB) + BIFF8 (Excel 97-2003 `.xls`)
 * workbook parser.
 *
 * Avoids vulnerable legacy npm packages while supporting real multi-sheet
 * `.xls` files (shared strings including UTF-16LE/CJK, inline labels, numbers,
 * RK/MULRK integers & floats, Excel dates, booleans, errors, and cached
 * formula results) with strict cycle detection and memory ceilings.
 */

import { PreviewBudgetExceededError } from "./zip-budget";
import {
  assertSheetSpanBudget,
  DEFAULT_SPREADSHEET_BUDGET,
  type SpreadsheetBudget,
} from "./spreadsheet-budget";

const CFB_MAGIC = [0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1];
const ENDOFCHAIN = 0xfffffffe;
const FREESECT = 0xffffffff;
const MAX_XLS_STREAM_BYTES = 32 * 1024 * 1024;
const MAX_SST_STRINGS = 500_000;

export interface ParsedXlsSheet {
  name: string;
  rows: string[][];
  truncated: boolean;
}

export interface XlsWorkbookHandle {
  sheetNames: string[];
  readSheet: (index: number) => ParsedXlsSheet;
}

const EXCEL_ERRORS: Record<number, string> = {
  0x00: "#NULL!",
  0x07: "#DIV/0!",
  0x0f: "#VALUE!",
  0x17: "#REF!",
  0x1d: "#NAME?",
  0x24: "#NUM!",
  0x2a: "#N/A",
};

const BUILTIN_DATE_FORMATS = new Set([
  14, 15, 16, 17, 18, 19, 20, 21, 22, 45, 46, 47,
]);

export function isOle2Container(bytes: Uint8Array): boolean {
  if (bytes.length < 512) return false;
  for (let i = 0; i < CFB_MAGIC.length; i++) {
    if (bytes[i] !== CFB_MAGIC[i]) return false;
  }
  return true;
}

function readU16(bytes: Uint8Array, offset: number): number {
  return bytes[offset]! | (bytes[offset + 1]! << 8);
}

function readU32(bytes: Uint8Array, offset: number): number {
  return (
    (bytes[offset]! |
      (bytes[offset + 1]! << 8) |
      (bytes[offset + 2]! << 16) |
      (bytes[offset + 3]! << 24)) >>>
    0
  );
}

function readF64(bytes: Uint8Array, offset: number): number {
  const view = new DataView(bytes.buffer, bytes.byteOffset + offset, 8);
  return view.getFloat64(0, true);
}

function decodeUtf16Le(bytes: Uint8Array, offset: number, charCount: number): string {
  const end = Math.min(bytes.length, offset + charCount * 2);
  let out = "";
  for (let i = offset; i + 1 < end; i += 2) {
    out += String.fromCharCode(bytes[i]! | (bytes[i + 1]! << 8));
  }
  return out;
}

function decodeLatin1(bytes: Uint8Array, offset: number, charCount: number): string {
  const end = Math.min(bytes.length, offset + charCount);
  let out = "";
  for (let i = offset; i < end; i++) {
    out += String.fromCharCode(bytes[i]!);
  }
  return out;
}

/**
 * Extracts the `"Workbook"` (or BIFF5 `"Book"`) stream from an OLE2 / CFB file.
 */
function extractWorkbookStream(bytes: Uint8Array): Uint8Array {
  if (!isOle2Container(bytes)) {
    throw new Error("Not a valid OLE2 .xls container");
  }

  const sectorShift = readU16(bytes, 30);
  if (sectorShift !== 9 && sectorShift !== 12) {
    throw new Error(`Unsupported OLE2 sector shift: ${sectorShift}`);
  }
  const sectorSize = 1 << sectorShift;
  const miniSectorShift = readU16(bytes, 32);
  const miniSectorSize = miniSectorShift >= 4 && miniSectorShift <= 9 ? 1 << miniSectorShift : 64;

  const firstDirSector = readU32(bytes, 48);
  const miniStreamCutoff = readU32(bytes, 56) || 4096;
  const firstMiniFatSector = readU32(bytes, 60);
  const numMiniFatSectors = readU32(bytes, 64);
  const firstDifatSector = readU32(bytes, 68);
  const numDifatSectors = readU32(bytes, 72);

  const sectorOffset = (sectorId: number) => (sectorId + 1) * sectorSize;
  const maxSectors = Math.floor(Math.max(0, bytes.length - sectorSize) / sectorSize);

  // Collect FAT sector IDs from header DIFAT (109 entries) + chained DIFAT sectors.
  const fatSectors: number[] = [];
  for (let i = 0; i < 109; i++) {
    const sid = readU32(bytes, 76 + i * 4);
    if (sid !== FREESECT && sid !== ENDOFCHAIN && sid < maxSectors) {
      fatSectors.push(sid);
    }
  }
  let difatSid = firstDifatSector;
  const seenDifat = new Set<number>();
  const entriesPerDifat = sectorSize / 4 - 1;
  for (let d = 0; d < numDifatSectors && difatSid !== ENDOFCHAIN && difatSid !== FREESECT; d++) {
    if (seenDifat.has(difatSid) || difatSid >= maxSectors) break;
    seenDifat.add(difatSid);
    const off = sectorOffset(difatSid);
    if (off + sectorSize > bytes.length) break;
    for (let i = 0; i < entriesPerDifat; i++) {
      const sid = readU32(bytes, off + i * 4);
      if (sid !== FREESECT && sid !== ENDOFCHAIN && sid < maxSectors) {
        fatSectors.push(sid);
      }
    }
    difatSid = readU32(bytes, off + entriesPerDifat * 4);
  }

  // Build FAT table.
  const entriesPerSector = sectorSize / 4;
  const fat = new Uint32Array(fatSectors.length * entriesPerSector);
  for (let s = 0; s < fatSectors.length; s++) {
    const off = sectorOffset(fatSectors[s]!);
    if (off + sectorSize > bytes.length) break;
    for (let i = 0; i < entriesPerSector; i++) {
      fat[s * entriesPerSector + i] = readU32(bytes, off + i * 4);
    }
  }

  const readRegularChain = (startSector: number, expectedSize?: number): Uint8Array => {
    if (expectedSize !== undefined && expectedSize > MAX_XLS_STREAM_BYTES) {
      throw new PreviewBudgetExceededError("Workbook stream exceeds preview limit");
    }
    const chunks: Uint8Array[] = [];
    const visited = new Set<number>();
    let sid = startSector;
    let total = 0;
    while (sid !== ENDOFCHAIN && sid !== FREESECT && sid < maxSectors) {
      if (visited.has(sid)) break;
      visited.add(sid);
      const off = sectorOffset(sid);
      if (off >= bytes.length) break;
      const chunk = bytes.subarray(off, Math.min(off + sectorSize, bytes.length));
      chunks.push(chunk);
      total += chunk.length;
      if (total > MAX_XLS_STREAM_BYTES) {
        throw new PreviewBudgetExceededError("Workbook stream exceeds preview limit");
      }
      if (expectedSize !== undefined && total >= expectedSize) break;
      sid = sid < fat.length ? fat[sid]! : ENDOFCHAIN;
    }
    const finalLen = expectedSize !== undefined ? Math.min(expectedSize, total) : total;
    const out = new Uint8Array(finalLen);
    let pos = 0;
    for (const chunk of chunks) {
      const remaining = finalLen - pos;
      if (remaining <= 0) break;
      const slice = chunk.length > remaining ? chunk.subarray(0, remaining) : chunk;
      out.set(slice, pos);
      pos += slice.length;
    }
    return out;
  };

  // Read Directory stream (128 bytes per entry).
  const dirBytes = readRegularChain(firstDirSector);
  interface DirEntry {
    name: string;
    objType: number;
    startSector: number;
    size: number;
  }
  const dirEntries: DirEntry[] = [];
  for (let off = 0; off + 128 <= dirBytes.length; off += 128) {
    const nameLenBytes = readU16(dirBytes, off + 64);
    const objType = dirBytes[off + 66]!;
    if (objType === 0) continue;
    const charCount = Math.max(0, Math.min(32, Math.floor(nameLenBytes / 2) - 1));
    const name = decodeUtf16Le(dirBytes, off, charCount);
    const startSector = readU32(dirBytes, off + 116);
    const size = readU32(dirBytes, off + 120);
    dirEntries.push({ name, objType, startSector, size });
  }

  const root = dirEntries.find((e) => e.objType === 5);
  const workbook = dirEntries.find((e) => {
    const lower = e.name.toLowerCase();
    return e.objType === 2 && (lower === "workbook" || lower === "book");
  });
  if (!workbook) {
    throw new Error("Workbook stream not found in .xls file");
  }
  if (workbook.size > MAX_XLS_STREAM_BYTES) {
    throw new PreviewBudgetExceededError("Workbook stream exceeds preview limit");
  }

  // Regular stream vs mini-stream.
  if (workbook.size >= miniStreamCutoff || !root || numMiniFatSectors === 0 || firstMiniFatSector === ENDOFCHAIN) {
    return readRegularChain(workbook.startSector, workbook.size);
  }

  const miniFatBytes = readRegularChain(firstMiniFatSector, numMiniFatSectors * sectorSize);
  const miniFat = new Uint32Array(Math.floor(miniFatBytes.length / 4));
  for (let i = 0; i < miniFat.length; i++) {
    miniFat[i] = readU32(miniFatBytes, i * 4);
  }
  const miniStream = readRegularChain(root.startSector, root.size);

  const out = new Uint8Array(workbook.size);
  const visited = new Set<number>();
  let sid = workbook.startSector;
  let pos = 0;
  while (sid !== ENDOFCHAIN && sid !== FREESECT && pos < workbook.size) {
    if (visited.has(sid)) break;
    visited.add(sid);
    const off = sid * miniSectorSize;
    if (off >= miniStream.length) break;
    const take = Math.min(miniSectorSize, workbook.size - pos, miniStream.length - off);
    out.set(miniStream.subarray(off, off + take), pos);
    pos += take;
    sid = sid < miniFat.length ? miniFat[sid]! : ENDOFCHAIN;
  }
  return out;
}

function isCustomDateFormat(fmt: string): boolean {
  const cleaned = fmt
    .replace(/"[^"]*"/g, "")
    .replace(/\[[^\]]*\]/g, "")
    .replace(/\\./g, "");
  return /[ymdhs]/i.test(cleaned);
}

function formatExcelDate(serial: number, date1904: boolean): string {
  if (!Number.isFinite(serial)) return "";
  // Excel 1900 system includes the historical Feb 29, 1900 leap-year bug.
  const baseEpochMs = date1904
    ? Date.UTC(1904, 0, 1)
    : Date.UTC(1899, 11, 30);
  const ms = baseEpochMs + Math.round(serial * 86_400_000);
  const d = new Date(ms);
  if (Number.isNaN(d.getTime())) return String(serial);
  const iso = d.toISOString();
  return iso.endsWith("T00:00:00.000Z") ? iso.slice(0, 10) : iso.slice(0, 19).replace("T", " ");
}

function formatNumericCell(value: number, xfIndex: number, xfIsDate: boolean[], date1904: boolean): string {
  if (xfIsDate[xfIndex]) {
    return formatExcelDate(value, date1904);
  }
  if (Object.is(value, -0)) return "0";
  return String(value);
}

function decodeRk(rk: number): number {
  const div100 = (rk & 0x01) !== 0;
  const isInt = (rk & 0x02) !== 0;
  let value: number;
  if (isInt) {
    // Signed 30-bit integer in bits 2..31.
    value = rk >> 2;
  } else {
    const buf = new ArrayBuffer(8);
    const view = new DataView(buf);
    view.setUint32(0, 0, true);
    view.setUint32(4, rk & 0xfffffffc, true);
    value = view.getFloat64(0, true);
  }
  return div100 ? value / 100 : value;
}

function readBiff8String(
  bytes: Uint8Array,
  offset: number,
  end: number,
  oneByteLength: boolean,
): string {
  if (offset + (oneByteLength ? 2 : 3) > end) return "";
  const charCount = oneByteLength ? bytes[offset]! : readU16(bytes, offset);
  let pos = offset + (oneByteLength ? 1 : 2);
  const flags = bytes[pos++]!;
  const highByte = (flags & 0x01) !== 0;
  const hasExtended = (flags & 0x04) !== 0;
  const hasRichText = (flags & 0x08) !== 0;
  if (hasRichText) pos += 2;
  if (hasExtended) pos += 4;
  return highByte ? decodeUtf16Le(bytes, pos, charCount) : decodeLatin1(bytes, pos, charCount);
}

/**
 * Parses a BIFF8 SST record plus any immediately following CONTINUE records,
 * handling strings split across CONTINUE record boundaries.
 */
function parseSstRecords(chunks: Uint8Array[]): string[] {
  if (chunks.length === 0 || chunks[0]!.length < 8) return [];
  const uniqueCount = Math.min(readU32(chunks[0]!, 4), MAX_SST_STRINGS);

  let chunkIdx = 0;
  let pos = 8;

  const ensureBytes = (n: number): boolean => {
    while (chunkIdx < chunks.length && pos >= chunks[chunkIdx]!.length) {
      chunkIdx += 1;
      pos = 0;
    }
    return chunkIdx < chunks.length && pos + n <= chunks[chunkIdx]!.length;
  };

  const readByte = (): number => {
    while (chunkIdx < chunks.length && pos >= chunks[chunkIdx]!.length) {
      chunkIdx += 1;
      pos = 0;
    }
    if (chunkIdx >= chunks.length) return 0;
    return chunks[chunkIdx]![pos++]!;
  };

  const readUint16Cross = (): number => {
    const lo = readByte();
    const hi = readByte();
    return lo | (hi << 8);
  };

  const readUint32Cross = (): number => {
    const b0 = readByte();
    const b1 = readByte();
    const b2 = readByte();
    const b3 = readByte();
    return (b0 | (b1 << 8) | (b2 << 16) | (b3 << 24)) >>> 0;
  };

  const skipBytes = (count: number) => {
    let left = count;
    while (left > 0 && chunkIdx < chunks.length) {
      const avail = chunks[chunkIdx]!.length - pos;
      if (avail <= 0) {
        chunkIdx += 1;
        pos = 0;
        continue;
      }
      const step = Math.min(left, avail);
      pos += step;
      left -= step;
    }
  };

  const strings: string[] = [];
  for (let s = 0; s < uniqueCount; s++) {
    if (!ensureBytes(1)) break;
    const charCount = readUint16Cross();
    const flags = readByte();
    let highByte = (flags & 0x01) !== 0;
    const hasExtended = (flags & 0x04) !== 0;
    const hasRichText = (flags & 0x08) !== 0;
    const rtRuns = hasRichText ? readUint16Cross() : 0;
    const extBytes = hasExtended ? readUint32Cross() : 0;

    let remaining = charCount;
    let str = "";
    while (remaining > 0 && chunkIdx < chunks.length) {
      const chunk = chunks[chunkIdx]!;
      const availBytes = chunk.length - pos;
      if (availBytes <= 0) {
        chunkIdx += 1;
        pos = 0;
        if (chunkIdx < chunks.length && chunks[chunkIdx]!.length > 0) {
          // Every CONTINUE record continuing string characters begins with a
          // 1-byte compression flag for the resumed segment.
          const contFlag = chunks[chunkIdx]![pos++]!;
          highByte = (contFlag & 0x01) !== 0;
        }
        continue;
      }
      const bytesPerChar = highByte ? 2 : 1;
      const charsHere = Math.min(remaining, Math.floor(availBytes / bytesPerChar));
      if (charsHere === 0) {
        chunkIdx += 1;
        pos = 0;
        continue;
      }
      str += highByte
        ? decodeUtf16Le(chunk, pos, charsHere)
        : decodeLatin1(chunk, pos, charsHere);
      pos += charsHere * bytesPerChar;
      remaining -= charsHere;
    }

    if (rtRuns > 0) skipBytes(rtRuns * 4);
    if (extBytes > 0) skipBytes(extBytes);
    strings.push(str);
  }

  return strings;
}

/**
 * Opens an OLE2 / BIFF8 `.xls` workbook lazily: parses ONLY the Workbook
 * Globals substream (`BOUNDSHEET` names/offsets, `SST`, `XF`, `DATEMODE`)
 * without expanding any worksheet. Individual sheets are decoded on demand via
 * `readSheet(index)` with pre-allocation row/col span and cumulative cell
 * budget enforcement.
 */
export function openXlsWorkbook(
  data: ArrayBuffer,
  budget: SpreadsheetBudget = DEFAULT_SPREADSHEET_BUDGET,
): XlsWorkbookHandle {
  const bytes = new Uint8Array(data);
  const stream = extractWorkbookStream(bytes);

  interface BoundSheet {
    offset: number;
    name: string;
    sheetType: number;
  }

  let date1904 = false;
  const customDateFormats = new Set<number>();
  const xfIsDate: boolean[] = [];
  const boundSheets: BoundSheet[] = [];
  let sst: string[] = [];

  // Pass 1: Workbook globals substream only.
  let offset = 0;
  let depth = 0;
  while (offset + 4 <= stream.length) {
    const opcode = readU16(stream, offset);
    const length = readU16(stream, offset + 2);
    const dataStart = offset + 4;
    const dataEnd = dataStart + length;
    if (dataEnd > stream.length) break;

    if (opcode === 0x0809) {
      depth += 1;
    } else if (opcode === 0x000a) {
      depth -= 1;
      if (depth <= 0) break;
    } else if (depth === 1) {
      if (opcode === 0x0022 && length >= 2) {
        date1904 = readU16(stream, dataStart) === 1;
      } else if (opcode === 0x041e && length >= 5) {
        const fmtId = readU16(stream, dataStart);
        const fmtStr = readBiff8String(stream, dataStart + 2, dataEnd, false);
        if (isCustomDateFormat(fmtStr)) customDateFormats.add(fmtId);
      } else if (opcode === 0x00e0 && length >= 4) {
        const numFmtId = readU16(stream, dataStart + 2);
        xfIsDate.push(BUILTIN_DATE_FORMATS.has(numFmtId) || customDateFormats.has(numFmtId));
      } else if (opcode === 0x0085 && length >= 8) {
        const sheetOffset = readU32(stream, dataStart);
        const sheetType = stream[dataStart + 5]!;
        const name = readBiff8String(stream, dataStart + 6, dataEnd, true) || `Sheet${boundSheets.length + 1}`;
        boundSheets.push({ offset: sheetOffset, name, sheetType });
      } else if (opcode === 0x00fc) {
        const sstChunks: Uint8Array[] = [stream.subarray(dataStart, dataEnd)];
        let next = dataEnd;
        while (next + 4 <= stream.length && readU16(stream, next) === 0x003c) {
          const contLen = readU16(stream, next + 2);
          if (next + 4 + contLen > stream.length) break;
          sstChunks.push(stream.subarray(next + 4, next + 4 + contLen));
          next += 4 + contLen;
        }
        sst = parseSstRecords(sstChunks);
        offset = next;
        continue;
      }
    }

    offset = dataEnd;
  }

  // Only keep worksheet substreams (sheetType 0x00) with in-bounds offsets.
  const worksheets = boundSheets.filter(
    (s) => s.sheetType === 0x00 && s.offset < stream.length,
  );

  const cache = new Map<number, ParsedXlsSheet>();
  let cumulativeCells = 0;

  const readSheet = (index: number): ParsedXlsSheet => {
    const cached = cache.get(index);
    if (cached) return cached;

    const sheet = worksheets[index];
    if (!sheet) {
      throw new Error(`Worksheet index ${index} out of bounds`);
    }

    const rowMap = new Map<number, Map<number, string>>();
    let maxRow = -1;
    let maxCol = -1;
    let pendingFormulaCell: { row: number; col: number } | null = null;

    const setCell = (row: number, col: number, value: string) => {
      // Enforce row/col span and dense grid budget BEFORE allocation.
      if (row + 1 > budget.maxRows || col + 1 > budget.maxCols) {
        throw new PreviewBudgetExceededError("Spreadsheet dimensions exceed preview limit");
      }
      const nextMaxRow = row > maxRow ? row : maxRow;
      const nextMaxCol = col > maxCol ? col : maxCol;
      assertSheetSpanBudget(nextMaxRow + 1, nextMaxCol + 1, cumulativeCells, budget);

      let cols = rowMap.get(row);
      if (!cols) {
        cols = new Map<number, string>();
        rowMap.set(row, cols);
      }
      cols.set(col, value);
      maxRow = nextMaxRow;
      maxCol = nextMaxCol;
    };

    let pos = sheet.offset;
    let sheetDepth = 0;
    while (pos + 4 <= stream.length) {
      const opcode = readU16(stream, pos);
      const length = readU16(stream, pos + 2);
      const dataStart = pos + 4;
      const dataEnd = dataStart + length;
      if (dataEnd > stream.length) break;

      if (opcode === 0x0809) {
        sheetDepth += 1;
      } else if (opcode === 0x000a) {
        sheetDepth -= 1;
        if (sheetDepth <= 0) break;
      } else if (sheetDepth === 1) {
        if (opcode === 0x0207 && pendingFormulaCell) {
          // STRING record carrying cached string result of preceding FORMULA.
          const strVal = readBiff8String(stream, dataStart, dataEnd, false);
          setCell(pendingFormulaCell.row, pendingFormulaCell.col, strVal);
          pendingFormulaCell = null;
        } else {
          pendingFormulaCell = null;

          if (opcode === 0x00fd && length >= 10) {
            // LABELSST
            const row = readU16(stream, dataStart);
            const col = readU16(stream, dataStart + 2);
            const sstIdx = readU32(stream, dataStart + 6);
            setCell(row, col, sst[sstIdx] ?? "");
          } else if ((opcode === 0x0204 || opcode === 0x00d6) && length >= 9) {
            // LABEL / RSTRING
            const row = readU16(stream, dataStart);
            const col = readU16(stream, dataStart + 2);
            setCell(row, col, readBiff8String(stream, dataStart + 6, dataEnd, false));
          } else if (opcode === 0x0203 && length >= 14) {
            // NUMBER
            const row = readU16(stream, dataStart);
            const col = readU16(stream, dataStart + 2);
            const xf = readU16(stream, dataStart + 4);
            const val = readF64(stream, dataStart + 6);
            setCell(row, col, formatNumericCell(val, xf, xfIsDate, date1904));
          } else if (opcode === 0x027e && length >= 10) {
            // RK
            const row = readU16(stream, dataStart);
            const col = readU16(stream, dataStart + 2);
            const xf = readU16(stream, dataStart + 4);
            const rk = readU32(stream, dataStart + 6);
            setCell(row, col, formatNumericCell(decodeRk(rk), xf, xfIsDate, date1904));
          } else if (opcode === 0x00bd && length >= 12) {
            // MULRK
            const row = readU16(stream, dataStart);
            const firstCol = readU16(stream, dataStart + 2);
            const lastCol = readU16(stream, dataEnd - 2);
            let p = dataStart + 4;
            for (let col = firstCol; col <= lastCol && p + 6 <= dataEnd - 2; col++, p += 6) {
              const xf = readU16(stream, p);
              const rk = readU32(stream, p + 2);
              setCell(row, col, formatNumericCell(decodeRk(rk), xf, xfIsDate, date1904));
            }
          } else if (opcode === 0x0205 && length >= 8) {
            // BOOLERR
            const row = readU16(stream, dataStart);
            const col = readU16(stream, dataStart + 2);
            const val = stream[dataStart + 6]!;
            const isErr = stream[dataStart + 7]! !== 0;
            setCell(
              row,
              col,
              isErr ? (EXCEL_ERRORS[val] ?? "#ERROR!") : val !== 0 ? "TRUE" : "FALSE",
            );
          } else if (opcode === 0x0006 && length >= 14) {
            // FORMULA — read cached value.
            const row = readU16(stream, dataStart);
            const col = readU16(stream, dataStart + 2);
            const xf = readU16(stream, dataStart + 4);
            if (stream[dataStart + 12] === 0xff && stream[dataStart + 13] === 0xff) {
              const kind = stream[dataStart + 6]!;
              if (kind === 0) {
                pendingFormulaCell = { row, col };
              } else if (kind === 1) {
                setCell(row, col, stream[dataStart + 8]! !== 0 ? "TRUE" : "FALSE");
              } else if (kind === 2) {
                const errCode = stream[dataStart + 8]!;
                setCell(row, col, EXCEL_ERRORS[errCode] ?? "#ERROR!");
              } else if (kind === 3) {
                setCell(row, col, "");
              }
            } else {
              const val = readF64(stream, dataStart + 6);
              setCell(row, col, formatNumericCell(val, xf, xfIsDate, date1904));
            }
          }
        }
      }

      pos = dataEnd;
    }

    const rows: string[][] = [];
    if (maxRow >= 0 && maxCol >= 0) {
      cumulativeCells = assertSheetSpanBudget(
        maxRow + 1,
        maxCol + 1,
        cumulativeCells,
        budget,
      );
      for (let r = 0; r <= maxRow; r++) {
        const cols = rowMap.get(r);
        const rowArr = new Array<string>(maxCol + 1).fill("");
        if (cols) {
          for (const [c, v] of cols) {
            rowArr[c] = v;
          }
        }
        rows.push(rowArr);
      }
    }

    const parsed: ParsedXlsSheet = { name: sheet.name, rows, truncated: false };
    cache.set(index, parsed);
    return parsed;
  };

  return {
    sheetNames: worksheets.map((s) => s.name),
    readSheet,
  };
}

export function parseXlsWorkbook(
  data: ArrayBuffer,
  budget: SpreadsheetBudget = DEFAULT_SPREADSHEET_BUDGET,
): ParsedXlsSheet[] {
  const handle = openXlsWorkbook(data, budget);
  return handle.sheetNames.map((_, index) => handle.readSheet(index));
}
